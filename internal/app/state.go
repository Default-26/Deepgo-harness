// Package app holds sessions and workspaces, runs the agent loop and publishes
// changes to subscribers in the shapes the web UI expects.
package app

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"deepgo/internal/llm"
	"deepgo/internal/tools"
)

// M is a JSON object.
type M = map[string]any

// Event is one entry of a session log.
type Event struct {
	Type            string `json:"type"`
	Seq             int    `json:"seq"`
	Time            int64  `json:"time"`
	Data            M      `json:"data"`
	SurfaceOp       any    `json:"surfaceOp,omitempty"` // "append" or a replace range
	SourceEventSeqs []int  `json:"sourceEventSeqs,omitempty"`
	Ignorable       bool   `json:"ignorable,omitempty"`
}

type header struct {
	ID          string `json:"id"`
	CreatedAt   int64  `json:"createdAt"`
	Cwd         string `json:"cwd"`
	WorkspaceID string `json:"workspaceId,omitempty"`
	// ParentID and Label are set on the log of a helper agent.
	ParentID string `json:"parentSessionId,omitempty"`
	Label    string `json:"label,omitempty"`
}

type session struct {
	header
	events []Event
	file   *os.File

	running  bool
	cancel   context.CancelFunc
	queue    map[string][]M // next-turn, next-step
	revision int
	attempt  M // the assistant stream in progress
	sent     M // projections last published

	files tools.Files // what the model has read
	jobs  tools.Jobs  // background commands

	agents map[string]*background
}

type workspace struct {
	ID         string   `json:"workspaceId"`
	EnvID      string   `json:"defaultEnvironmentId"`
	Path       string   `json:"path"`
	Title      string   `json:"title"`
	SessionIDs []string `json:"sessionIds"`
	CreatedAt  int64    `json:"createdAt"`
	UpdatedAt  int64    `json:"updatedAt"`
}

type saved struct {
	Workspaces []*workspace         `json:"workspaces"`
	Archived   []string             `json:"archivedSessionIds"`
	Pinned     []string             `json:"pinnedSessionIds"`
	ReadTurn   map[string]int       `json:"readTurn"`
	Selection  map[string]Selection `json:"selection"`
	Goals      map[string]*Goal     `json:"goals,omitempty"`
	Plans      map[string]string    `json:"plans,omitempty"` // mode to restore
	Schedules  []*Schedule          `json:"schedules,omitempty"`
}

// Selection is the model a session uses next.
type Selection struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
	Effort   string `json:"reasoningEffort,omitempty"`
}

// Config configures an App.
type Config struct {
	ContextWindow int    // tokens; 0 means the default
	Dir           string // private state directory
	UserHome      string
	BaseURL       string
	APIKey        string // from the environment; overrides a stored key
	DefaultModel  string
	MaxSteps      int
	// Open shows a local file in the system's default program.
	Open func(path string) error
}

type approval struct {
	sessionID string
	request   M
	answer    chan string
}

// App is the whole backend state. All fields are guarded by mu.
type App struct {
	cfg       Config
	mu        sync.Mutex
	saved     saved
	sessions  map[string]*session
	approvals map[string]*approval
	subs      map[*Sub]bool
	storedKey string
	keys      map[string]string // other named credentials
	providers []Provider
	search    Search
	closed    bool
	authMu    sync.Mutex // the sign-in token file
	stop      chan struct{}
	receipts  map[string]M // uploads not yet named by a message
	questions map[string]*question
	mcpConfig mcpConfig
	prefs     map[string]*section
	mcp       map[string]*mcpState
}

// Sub is one open stream. Send must not block.
type Sub struct {
	Topic     string
	SessionID string
	Send      func(any)
}

// UUID returns a random version 4 UUID.
func UUID() string {
	var b [16]byte
	rand.Read(b[:])
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

func now() int64 { return time.Now().UnixMilli() }

// New loads state from cfg.Dir.
func New(cfg Config) (*App, error) {
	a := &App{cfg: cfg, sessions: map[string]*session{}, approvals: map[string]*approval{}, questions: map[string]*question{}, subs: map[*Sub]bool{}}
	if err := os.MkdirAll(filepath.Join(cfg.Dir, "sessions"), 0o700); err != nil {
		return nil, err
	}
	for name, v := range map[string]any{"state.json": &a.saved, "credentials.json": &a.storedKey, "providers.json": &a.providers, "mcp.json": &a.mcpConfig, "search.json": &a.search, settingsFile: &a.prefs, "keys.json": &a.keys} {
		data, err := os.ReadFile(filepath.Join(cfg.Dir, name))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err == nil {
			err = json.Unmarshal(data, v)
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
	}
	if a.prefs == nil {
		a.prefs = map[string]*section{}
	}
	if a.keys == nil {
		a.keys = map[string]string{}
	}
	if a.saved.ReadTurn == nil {
		a.saved.ReadTurn = map[string]int{}
	}
	if a.saved.Selection == nil {
		a.saved.Selection = map[string]Selection{}
	}
	files, err := filepath.Glob(filepath.Join(cfg.Dir, "sessions", "*.jsonl"))
	if err != nil {
		return nil, err
	}
	for _, f := range files {
		if err := a.load(f); err != nil {
			log.Printf("skipping session %s: %v", f, err)
		}
	}
	a.mu.Lock()
	a.connectMCP()
	a.mu.Unlock()
	a.stop = make(chan struct{})
	go a.scheduler(a.stop)
	return a, nil
}

func (a *App) load(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 64<<20)
	s := &session{queue: map[string][]M{}}
	if !sc.Scan() || json.Unmarshal(sc.Bytes(), &s.header) != nil || s.ID == "" {
		return errors.New("missing header")
	}
	for sc.Scan() {
		var e Event
		if json.Unmarshal(sc.Bytes(), &e) != nil || e.Seq != len(s.events) {
			break // a torn last line after a crash
		}
		s.events = append(s.events, e)
	}
	if err := sc.Err(); err != nil {
		return err
	}
	// Rewrite so later appends follow the last good line.
	out, err := os.OpenFile(path+".tmp", os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(out)
	if err = enc.Encode(s.header); err == nil {
		for _, e := range s.events {
			if err = enc.Encode(e); err != nil {
				break
			}
		}
	}
	if err == nil {
		err = os.Rename(path+".tmp", path)
	}
	if err != nil {
		out.Close()
		return err
	}
	s.file = out
	a.sessions[s.ID] = s
	a.repair(s)
	s.sent = a.projections(s)
	return nil
}

// repair closes a turn that was cut off by the process exiting.
func (a *App) repair(s *session) {
	open, step, turn := false, 0, 0
	calls := map[string]int{}
	var order []string
	for _, e := range s.events {
		switch e.Type {
		case "turn/start":
			open, turn = true, num(e.Data["turn"])
		case "turn/end":
			open = false
		case "step/start":
			step = num(e.Data["step"])
		case "assistant/message":
			for _, b := range blocks(e.Data["message"]) {
				if b.Type == "tool-call" {
					calls[b.ID] = e.Seq
					order = append(order, b.ID)
				}
			}
		case "tool/result":
			m, _ := e.Data["message"].(M)
			delete(calls, fmt.Sprint(m["toolCallId"]))
		}
	}
	for _, id := range order {
		if seq, ok := calls[id]; ok {
			a.appendResult(s, turn, step, id, seq, "Interrupted: the harness stopped before this call finished.", true)
		}
	}
	if open {
		a.append(s, "turn/end", M{"turn": turn, "reason": M{"kind": "interrupted"}})
	}
}

func num(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case float64:
		return int(n)
	}
	return 0
}

// convert round-trips v through JSON into out.
func convert(v, out any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, out)
}

func blocks(message any) []llm.Block {
	var m struct{ Content []llm.Block }
	convert(message, &m)
	return m.Content
}

func (a *App) writeFile(name string, v any) {
	data, err := json.Marshal(v)
	if err == nil {
		path := filepath.Join(a.cfg.Dir, name)
		if err = os.WriteFile(path+".tmp", data, 0o600); err == nil {
			err = os.Rename(path+".tmp", path)
		}
	}
	if err != nil {
		log.Printf("saving %s: %v", name, err)
	}
}

func (a *App) save() { a.writeFile("state.json", a.saved) }

func (a *App) publish(topic, sessionID string, v any) {
	for s := range a.subs {
		if s.Topic == topic && (s.SessionID == "" || s.SessionID == sessionID) {
			s.Send(v)
		}
	}
}

func (a *App) emit(event string, args ...any) {
	a.publish("$events", "", M{"type": "emit", "event": event, "args": args})
}

// add appends an event and notifies everyone. Callers hold mu.
func (a *App) add(s *session, e Event) int {
	// Store and publish exactly what a reload would read back.
	var data M
	if err := convert(e.Data, &data); err != nil {
		log.Printf("event %s: %v", e.Type, err)
	}
	e.Data, e.Seq, e.Time = data, len(s.events), now()
	s.events = append(s.events, e)
	if line, err := json.Marshal(e); err == nil && s.file != nil {
		if _, err := s.file.Write(append(line, '\n')); err != nil {
			log.Printf("writing session %s: %v", s.ID, err)
		}
	}
	a.publish("session", s.ID, M{"type": "event", "event": e})
	a.publishProjections(s)
	return e.Seq
}

func (a *App) append(s *session, typ string, data M) int {
	return a.add(s, Event{Type: typ, Data: data})
}

func (a *App) appendSurface(s *session, typ string, data M) int {
	return a.add(s, Event{Type: typ, Data: data, SurfaceOp: "append"})
}

func (a *App) appendResult(s *session, turn, step int, callID string, source int, text string, isError bool, images ...M) {
	content := []M{{"type": "text", "text": text}}
	for _, ref := range images {
		if ref != nil {
			content = append(content, M{"type": "image", "attachment": ref})
		}
	}
	a.add(s, Event{Type: "tool/result", SurfaceOp: "append", SourceEventSeqs: []int{source}, Data: M{
		"turn": turn, "step": step,
		"message": M{"role": "tool", "id": UUID(), "toolCallId": callID, "isError": isError,
			"source":  M{"kind": "tool", "callId": callID},
			"content": content},
		"meta": M{"cwd": s.Cwd},
	}})
}

func (a *App) publishProjections(s *session) {
	p := a.projections(s)
	if s.sent == nil {
		s.sent = M{}
	}
	var changes []M
	keys := make([]string, 0, len(p))
	for k := range p {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if !reflect.DeepEqual(p[k], s.sent[k]) {
			changes = append(changes, M{"key": k, "val": p[k]})
		}
	}
	s.sent = p
	if len(changes) > 0 {
		a.publish("control", s.ID, M{"type": "projection", "sessionId": s.ID, "seq": len(s.events) - 1, "changes": changes})
	}
}

func (a *App) selection(s *session) Selection {
	if sel, ok := a.saved.Selection[s.ID]; ok && a.knownProvider(sel.Provider) {
		return sel
	}
	return a.defaultSelection()
}

func mode(s *session) string {
	m := tools.WorkspaceWrite
	for _, e := range s.events {
		if e.Type == "permission/preset" {
			m, _ = e.Data["preset"].(string)
		}
	}
	return m
}

// projections folds a session log into the values the UI reads.
func (a *App) projections(s *session) M {
	var title any
	var lastPrompt, lastUsed any
	outline := []M{}
	blank := true
	turns, steps := 0, 0
	var todos any
	usage := llm.Usage{}
	for _, e := range s.events {
		switch e.Type {
		case "session/title":
			title = e.Data["title"]
		case "todo/write":
			todos = e.Data["todos"]
		case "turn/start":
			todos = nil
			turns++
			blank = false
			outline = append(outline, M{"turn": e.Data["turn"], "seq": e.Seq, "prompt": "", "response": ""})
		case "step/start":
			steps++
		case "user/message":
			if src, _ := e.Data["source"].(M); src["kind"] == "user" {
				lastPrompt = e.Time
				blank = false
				if n := len(outline); n > 0 && outline[n-1]["prompt"] == "" {
					outline[n-1]["prompt"] = clip(text(e.Data), 200)
				}
			}
		case "assistant/message":
			m, _ := e.Data["message"].(M)
			if src, _ := m["source"].(M); src != nil {
				lastUsed = M{"provider": src["provider"], "model": src["model"]}
			}
			if n := len(outline); n > 0 {
				if t := text(m); t != "" {
					outline[n-1]["response"] = clip(t, 200)
				}
			}
			var u llm.Usage
			if convert(e.Data["usage"], &u) == nil {
				usage.InputTokens += u.InputTokens
				usage.OutputTokens += u.OutputTokens
				usage.CacheReadTokens += u.CacheReadTokens
			}
		}
	}
	sel := a.selection(s)
	queue := func(k string) []M { return append([]M{}, s.queue[k]...) }
	p := M{
		"title":                 title,
		"agentPreset":           "standard",
		"agentPresetSelectable": false,
		"userQuestions":         M{"active": []any{}, "settled": []any{}},
		"sessionListMetadata":   M{"blank": blank, "lastPromptAt": lastPrompt},
		"tokenUsage": M{"uncachedInputTokens": usage.InputTokens, "outputTokens": usage.OutputTokens,
			"cacheReadTokens": usage.CacheReadTokens, "cacheWriteTokens": 0},
		"goal":             goalProjection(a.saved.Goals[s.ID]),
		"todos":            todos,
		"workingDirectory": s.Cwd,
		"modelSelection":   M{"lastUsed": lastUsed, "next": sel},
		"sessionStats":     M{"turns": turns, "steps": steps, "llmMs": 0, "toolMs": 0, "ttftMs": 0, "ttftSteps": 0, "decodeMs": 0, "decodeTokens": 0},
		"turnOutline":      outline,
		"permissions":      M{"currentValue": mode(s)},
		"inbox":            M{"next-turn": queue("next-turn"), "next-step": queue("next-step")},
		"actionCards":      []any{},
		"contextPressure":  M{},
		"imageLimits":      imageLimits(),
	}
	a.childProjections(s, p)
	// Normalise to plain JSON values so changes can be compared.
	var out M
	convert(p, &out)
	return out
}

func text(message M) string {
	var parts []string
	for _, b := range blocks(message) {
		if b.Type == "text" {
			parts = append(parts, b.Text)
		}
	}
	return strings.Join(parts, "\n")
}

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

func (a *App) summary(s *session) M {
	p := a.projections(s)
	updated := s.CreatedAt
	if n := len(s.events); n > 0 {
		updated = s.events[n-1].Time
	}
	meta := p["sessionListMetadata"].(M)
	out := M{"sessionId": s.ID, "updatedAt": updated, "agentAvailable": true, "formatStatus": "current",
		"running": s.running, "blank": meta["blank"], "cwd": s.Cwd,
		"projections": M{"kind": "sequenced", "asOfSeq": len(s.events) - 1, "values": p}}
	if s.ParentID != "" {
		out["parentSessionId"], out["origin"] = s.ParentID, originSubagent
	}
	return out
}

func (a *App) find(id string) (*session, error) {
	if s, ok := a.sessions[id]; ok {
		return s, nil
	}
	return nil, errors.New("session not found: " + id)
}

func (a *App) workspace(id string) (*workspace, error) {
	i := slices.IndexFunc(a.saved.Workspaces, func(w *workspace) bool { return w.ID == id })
	if i < 0 {
		return nil, errors.New("workspace not found: " + id)
	}
	return a.saved.Workspaces[i], nil
}

// Close stops background commands. Sessions are already on disk.
func (a *App) Close() {
	a.mu.Lock()
	var all []*session
	for _, s := range a.sessions {
		if s.cancel != nil {
			s.cancel()
		}
		all = append(all, s)
	}
	for _, st := range a.mcp {
		if st.client != nil {
			st.client.Close()
		}
	}
	if !a.closed && a.stop != nil {
		close(a.stop)
	}
	a.mcp, a.closed = nil, true
	for _, s := range all {
		for _, x := range s.agents {
			x.cancel()
		}
	}
	a.mu.Unlock()
	for _, s := range all {
		s.jobs.Close()
	}
}

// SessionCwd returns the working directory of a session.
func (a *App) SessionCwd(id string) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	s, err := a.find(id)
	if err != nil {
		return "", err
	}
	return s.Cwd, nil
}
