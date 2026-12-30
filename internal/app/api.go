package app

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"deepgo/internal/tools"
)

type params struct {
	SessionID       string `json:"sessionId"`
	WorkspaceID     string `json:"workspaceId"`
	BeforeID        string `json:"beforeWorkspaceId"`
	BeforeSessionID string `json:"beforeSessionId"`
	Cwd             string `json:"cwd"`
	Path            string `json:"path"`
	Title           string `json:"title"`
	RequestID       string `json:"requestId"`
	Mode            string `json:"mode"`
	ClientTimeZone  string `json:"clientTimeZone"`
	Content         []M    `json:"content"`
	Attachment      M      `json:"attachment"`
	AtSeq           *int   `json:"atSeq"`
	Provider        string `json:"provider"`
	Model           string `json:"model"`
	Effort          string `json:"reasoningEffort"`
	Address         struct {
		SessionID string `json:"sessionId"`
	} `json:"address"`
}

type args struct {
	Request params   `json:"request"`
	AgentID string   `json:"agentId"`
	Line    string   `json:"line"`
	Ref     string   `json:"ref"`
	Value   string   `json:"value"`
	Refs    []string `json:"refs"`
	Path    string   `json:"path"`
	Name    string   `json:"name"`
	// sessionStatus/mark
	SessionID string `json:"sessionId"`
	Action    struct {
		Type        string `json:"type"`
		ThroughTurn int    `json:"throughTurn"`
	} `json:"action"`
}

var credentialName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]{0,127}$`)

// officialRef is the credential the DeepSeek settings page writes.
const officialRef = "DEEPSEEK_API_KEY"

// ErrUnsupported marks a feature of the UI that DeepGo does not implement.
var ErrUnsupported = errors.New("not supported by DeepGo yet")

// Call serves one remote procedure call.
func (a *App) Call(method string, raw json.RawMessage) (any, error) {
	// The Automation tasks page and the goal bar send their own argument shapes.
	if strings.HasPrefix(method, "schedule/") {
		a.mu.Lock()
		defer a.mu.Unlock()
		return a.scheduleCall(method, raw)
	}
	if strings.HasPrefix(method, "goals/") {
		a.mu.Lock()
		defer a.mu.Unlock()
		return a.goalCall(method, raw)
	}
	if method == "agentTeams/setEnabled" {
		return a.setTeam(raw)
	}
	if method == "workspace/checkResources" {
		return checkResources(raw)
	}
	if method == "llm/discoverModels" {
		return a.discoverModels(raw)
	}
	if strings.HasPrefix(method, "settings/") {
		a.mu.Lock()
		defer a.mu.Unlock()
		return a.settingsCall(method, raw)
	}
	var in args
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &in); err != nil {
			return nil, fmt.Errorf("bad arguments: %w", err)
		}
	}
	r := in.Request
	a.mu.Lock()
	defer a.mu.Unlock()
	switch method {
	case "session/list":
		items := []M{}
		for _, s := range a.sessions {
			items = append(items, a.summary(s))
		}
		sort.Slice(items, func(i, j int) bool { return items[i]["updatedAt"].(int64) > items[j]["updatedAt"].(int64) })
		return M{"items": items}, nil
	case "session/projections":
		s, err := a.find(r.SessionID)
		if err != nil {
			return nil, nil
		}
		return M{"kind": "sequenced", "asOfSeq": len(s.events) - 1, "values": a.projections(s)}, nil
	case "session/fork":
		return a.fork(r.SessionID, r.AtSeq)
	case "session/create":
		return a.create(r)
	case "session/attachment":
		id, _ := r.Attachment["attachmentId"].(string)
		data, err := a.imageData(id)
		if err != nil {
			return nil, err
		}
		return M{"attachment": r.Attachment, "data": data}, nil
	case "session/prompt":
		return a.prompt(r)
	case "session/cancel":
		s, err := a.find(r.SessionID)
		if err != nil {
			return nil, err
		}
		if s.running {
			s.cancel()
		}
		return M{"accepted": true}, nil
	case "session/rename":
		s, err := a.find(r.SessionID)
		if err != nil {
			return nil, err
		}
		title := clip(strings.TrimSpace(r.Title), 200)
		if title == "" {
			return nil, errors.New("title must not be blank")
		}
		seq := a.append(s, "session/title", M{"title": title, "messageSeqs": []int{}, "source": M{"kind": "user"}})
		return M{"title": title, "seq": seq}, nil
	case "session/selectModel":
		s, err := a.find(r.SessionID)
		if err != nil {
			return nil, err
		}
		sel := Selection{Provider: r.Provider, Model: r.Model, Effort: r.Effort}
		if !a.knownProvider(sel.Provider) || sel.Model == "" {
			return nil, errors.New("unknown provider or model")
		}
		a.saved.Selection[s.ID] = sel
		a.save()
		a.publishProjections(s)
		return M{"selected": sel}, nil
	case "models/catalog":
		return a.catalog(), nil
	case "llm/listConfigurableProviders":
		return a.configurable()
	case "llm/listProviders":
		return a.providerNames(), nil
	case "commands/list":
		return []M{{"definitionId": "deepgo/compact", "name": "compact", "description": "Summarize the conversation to free up context"},
			{"definitionId": "deepgo/plan", "name": "plan", "description": "Plan first; changes need your approval", "input": M{"hint": "off"}},
			{"definitionId": "deepgo/goal", "name": "goal", "description": "Keep working until a goal is met", "input": M{"hint": "the goal, or off"}},
			{"definitionId": "deepgo/save", "name": "save", "description": "Save this conversation as Markdown"},
			{"definitionId": "deepgo/permission", "name": "permission", "description": "Set the permission preset",
				"input": M{"hint": "read-only | workspace-write | danger-full-access"}}}, nil
	case "commands/execute":
		return a.command(in.AgentID, in.Line)
	case "credentials/describe":
		out := M{}
		for _, ref := range in.Refs {
			info := M{"configured": false, "writable": true}
			if strings.EqualFold(ref, officialRef) {
				if key, source := a.apiKey(); key != "" {
					info = M{"configured": true, "writable": source != "env", "source": source}
				}
			} else if a.keys[ref] != "" {
				info = M{"configured": true, "writable": true, "source": "stored"}
			} else if os.Getenv(ref) != "" {
				info = M{"configured": true, "writable": true, "source": "env"}
			}
			out[ref] = info
		}
		return out, nil
	case "credentials/set", "credentials/unset":
		value := strings.TrimSpace(in.Value)
		if method == "credentials/unset" {
			value = ""
		}
		switch {
		case !credentialName.MatchString(in.Ref):
			return nil, errors.New("invalid credential name")
		case strings.EqualFold(in.Ref, officialRef):
			a.storedKey = value
			a.writeFile("credentials.json", a.storedKey)
		default:
			if value == "" {
				delete(a.keys, in.Ref)
			} else {
				a.keys[in.Ref] = value
			}
			a.writeFile("keys.json", a.keys)
		}
		a.emit("credentials/record-updated", in.Ref)
		a.emit("llm/adapters-updated")
		return nil, nil
	case "sessionStatus/mark":
		s, err := a.find(in.SessionID)
		if err != nil {
			return nil, err
		}
		if in.Action.Type == "acknowledge" {
			a.saved.ReadTurn[s.ID] = in.Action.ThroughTurn
			a.save()
			a.publishStatus(s)
		}
		return nil, nil
	case "workspace/initializeDefault":
		if len(a.saved.Workspaces) == 0 {
			return nil, nil
		}
		return M{"workspace": a.saved.Workspaces[0]}, nil
	case "workspace/create":
		w, created, err := a.addWorkspace(r.Path)
		if err != nil {
			return nil, err
		}
		return M{"workspace": w, "created": created}, nil
	case "workspace/rename":
		w, err := a.workspace(r.WorkspaceID)
		if err != nil {
			return nil, err
		}
		if strings.TrimSpace(r.Title) == "" {
			return nil, errors.New("title must not be blank")
		}
		w.Title, w.UpdatedAt = clip(strings.TrimSpace(r.Title), 200), now()
		a.save()
		a.publish("workspace", "", M{"type": "upsert", "workspace": w})
		return M{"workspace": w}, nil
	case "workspace/delete":
		w, err := a.workspace(r.WorkspaceID)
		if err != nil {
			return nil, err
		}
		a.saved.Workspaces = slices.DeleteFunc(a.saved.Workspaces, func(x *workspace) bool { return x == w })
		a.save()
		a.publish("workspace", "", M{"type": "remove", "workspaceId": w.ID})
		return M{"deleted": true}, nil
	case "workspace/insertBefore":
		w, err := a.workspace(r.WorkspaceID)
		if err != nil {
			return nil, err
		}
		list := slices.DeleteFunc(a.saved.Workspaces, func(x *workspace) bool { return x == w })
		i := slices.IndexFunc(list, func(x *workspace) bool { return x.ID == r.BeforeID })
		if i < 0 {
			i = len(list)
		}
		a.saved.Workspaces = slices.Insert(list, i, w)
		a.save()
		order := a.order()
		a.publish("workspace", "", M{"type": "order", "workspaceIds": order})
		return M{"workspaceIds": order}, nil
	case "workspace/archiveSession", "workspace/unarchiveSession", "workspace/pinSession", "workspace/unpinSession":
		s, err := a.find(r.SessionID)
		if err != nil {
			return nil, err
		}
		list, kind, field := &a.saved.Archived, "archived", "archivedSessionIds"
		if strings.Contains(method, "pin") {
			list, kind, field = &a.saved.Pinned, "pinned", "pinnedSessionIds"
		}
		*list = slices.DeleteFunc(*list, func(id string) bool { return id == s.ID })
		if method == "workspace/archiveSession" || method == "workspace/pinSession" {
			*list = append(*list, s.ID)
		}
		a.save()
		ids := append([]string{}, *list...)
		a.publish("workspace", "", M{"type": kind, field: ids})
		return M{field: ids}, nil
	case "directoryPicker/list":
		return a.listDirectory(in.Path)
	case "directoryPicker/createDirectory":
		if in.Name == "" || in.Name != filepath.Base(in.Name) || in.Name == ".." || in.Name == "." {
			return nil, errors.New("invalid folder name")
		}
		p := filepath.Join(in.Path, in.Name)
		if err := os.Mkdir(p, 0o755); err != nil {
			return nil, err
		}
		return p, nil
	}
	return nil, ErrUnsupported
}

func (a *App) create(r params) (any, error) {
	cwd, ws := r.Cwd, (*workspace)(nil)
	if r.WorkspaceID != "" {
		w, err := a.workspace(r.WorkspaceID)
		if err != nil {
			return nil, err
		}
		cwd, ws = w.Path, w
	}
	if cwd == "" {
		cwd = a.cfg.UserHome
	}
	id := r.SessionID
	if id == "" {
		id = "session-" + UUID()
	}
	if strings.ContainsAny(id, `/\.`) || len(id) > 100 {
		return nil, errors.New("invalid session id")
	}
	out := M{"sessionId": id, "agentPreset": "standard"}
	if _, ok := a.sessions[id]; ok {
		return out, nil
	}
	s, err := a.newSession(header{ID: id, CreatedAt: now(), Cwd: cwd, WorkspaceID: r.WorkspaceID})
	if err != nil {
		return nil, err
	}
	a.append(s, "permission/preset", M{"preset": a.defaultMode()})
	a.append(s, "sandbox/mode", M{"mode": a.defaultMode()})
	a.append(s, "approval/policy", M{"policy": "ask"})
	a.emit("api-session/added", a.summary(s))
	if ws != nil {
		ws.SessionIDs, ws.UpdatedAt = append([]string{id}, ws.SessionIDs...), now()
		a.save()
		a.publish("workspace", "", M{"type": "upsert", "workspace": ws})
	}
	return out, nil
}

// newSession creates the log file of a session. Callers hold mu.
func (a *App) newSession(h header) (*session, error) {
	s := &session{header: h, queue: map[string][]M{}}
	f, err := os.OpenFile(filepath.Join(a.cfg.Dir, "sessions", h.ID+".jsonl"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	line, err := json.Marshal(s.header)
	if err == nil {
		_, err = f.Write(append(line, '\n'))
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	s.file = f
	a.sessions[h.ID] = s
	return s, nil
}

func (a *App) prompt(r params) (any, error) {
	s, err := a.find(r.SessionID)
	if err != nil {
		return nil, err
	}
	if s.ParentID != "" {
		return nil, errors.New("a helper agent's log is read-only")
	}
	content := []M{}
	for _, c := range r.Content {
		switch c["type"] {
		case "text":
			content = append(content, M{"type": "text", "text": c["text"]})
		case "image", "file":
			if id, ok := c["receiptId"].(string); ok {
				part := a.receipts[s.ID+"/"+id]
				if part == nil {
					return nil, errors.New("the file was not uploaded for this session")
				}
				content = append(content, part)
				continue
			}
			if c["type"] != "image" {
				return nil, errors.New("the file was not uploaded")
			}
			encoded, _ := c["data"].(string)
			data, err := base64.StdEncoding.DecodeString(encoded)
			if err != nil || len(data) == 0 {
				return nil, errors.New("could not read the image")
			}
			name, _ := c["name"].(string)
			ref, err := a.saveImage(data, name)
			if err != nil {
				return nil, err
			}
			content = append(content, M{"type": "image", "attachment": ref})
		default:
			return nil, errors.New("only text and images are supported")
		}
	}
	if len(content) == 0 {
		return nil, errors.New("empty prompt")
	}
	source := M{"kind": "user", "rpcId": r.RequestID}
	if r.ClientTimeZone != "" {
		source["clientTimeZone"] = r.ClientTimeZone
	}
	target := "next-turn"
	if r.Mode == "steer" && s.running {
		target = "next-step"
	}
	a.splice(s, target, []M{{"role": "user", "id": UUID(), "content": content, "source": source}}, 0)
	a.start(s)
	a.emit("api-session/activity", s.ID, now())
	return M{"accepted": true}, nil
}

func (a *App) command(sessionID, line string) (any, error) {
	s, err := a.find(sessionID)
	if err != nil {
		return nil, err
	}
	name, rest, _ := strings.Cut(strings.TrimPrefix(line, "/"), " ")
	preset := strings.TrimSpace(rest)
	if name == "compact" && preset == "" {
		return a.compactNow(s), nil
	}
	switch name {
	case "goal":
		return a.commandResult(s, name, preset, func() (string, error) {
			switch preset {
			case "":
				return a.goalTool(s, "get_goal", "{}")
			case "off":
				a.setGoal(s.ID, nil)
				return "goal cleared", nil
			}
			a.setGoal(s.ID, &Goal{Objective: preset, Status: "active"})
			a.splice(s, "next-turn", []M{{"role": "user", "id": UUID(), "source": M{"kind": "user"},
				"content": []M{{"type": "text", "text": preset}}}}, 0)
			a.start(s)
			return "goal set; /goal off stops it", nil
		}), nil
	case "plan":
		return a.commandResult(s, name, preset, func() (string, error) {
			if preset == "off" {
				a.endPlan(s)
				return "plan mode off", nil
			}
			a.startPlan(s)
			return "plan mode on: read-only until you approve the plan", nil
		}), nil
	case "save":
		return a.commandResult(s, name, preset, func() (string, error) {
			file, err := a.export(s)
			return "saved " + file + " in the project folder", err
		}), nil
	}
	if name != "permission" || !tools.ValidMode(preset) {
		return nil, nil // not a command; the UI reports it
	}
	id := "cmd-" + UUID()[:8]
	a.append(s, "command/run", M{"commandId": id, "name": name, "args": " " + preset, "source": M{"kind": "user"}})
	a.append(s, "permission/preset", M{"preset": preset})
	a.append(s, "sandbox/mode", M{"mode": preset})
	result := M{"kind": "success", "text": "preset " + preset}
	a.append(s, "command/done", M{"commandId": id, "kind": "success", "text": result["text"]})
	return M{"commandId": id, "result": result}, nil
}

// compactNow starts a manual compaction. Messages sent meanwhile wait for it.
func (a *App) compactNow(s *session) M {
	id := "cmd-" + UUID()[:8]
	a.append(s, "command/run", M{"commandId": id, "name": "compact", "args": "", "source": M{"kind": "user"}})
	done := func(kind, text string) M {
		a.append(s, "command/done", M{"commandId": id, "kind": kind, "text": text})
		return M{"commandId": id, "result": M{"kind": kind, "text": text}}
	}
	if s.running {
		return done("error", "wait for the current turn to finish")
	}
	if len(surface(s)) < 2 {
		return done("error", "there is nothing to compact yet")
	}
	turn := 0
	for _, e := range s.events {
		if e.Type == "turn/start" {
			turn++
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.running, s.cancel = true, cancel
	a.emit("api-session/status", s.ID, true)
	go func() {
		a.mu.Lock()
		if a.compact(ctx, s, turn) {
			done("success", "conversation compacted")
		} else {
			done("error", "compaction failed")
		}
		a.mu.Unlock()
		a.run(ctx, s)
	}()
	return M{"commandId": id, "result": M{"kind": "success", "text": "compacting…"}}
}

func (a *App) commandResult(s *session, name, rest string, run func() (string, error)) M {
	id := "cmd-" + UUID()[:8]
	a.append(s, "command/run", M{"commandId": id, "name": name, "args": " " + rest, "source": M{"kind": "user"}})
	kind := "success"
	text, err := run()
	if err != nil {
		kind, text = "error", err.Error()
	}
	a.append(s, "command/done", M{"commandId": id, "kind": kind, "text": text})
	return M{"commandId": id, "result": M{"kind": kind, "text": text}}
}

func (a *App) addWorkspace(path string) (*workspace, bool, error) {
	if !filepath.IsAbs(path) {
		return nil, false, errors.New("workspace path must be absolute")
	}
	path = filepath.Clean(path)
	if info, err := os.Stat(path); err != nil || !info.IsDir() {
		return nil, false, errors.New("not a directory: " + path)
	}
	for _, w := range a.saved.Workspaces {
		if w.Path == path {
			return w, false, nil
		}
	}
	w := &workspace{ID: UUID(), EnvID: UUID(), Path: path, Title: filepath.Base(path), SessionIDs: []string{}, CreatedAt: now(), UpdatedAt: now()}
	a.saved.Workspaces = append(a.saved.Workspaces, w)
	a.save()
	a.publish("workspace", "", M{"type": "environment", "environment": environment(w)})
	a.publish("workspace", "", M{"type": "upsert", "workspace": w})
	a.publish("workspace", "", M{"type": "order", "workspaceIds": a.order()})
	return w, true, nil
}

func environment(w *workspace) M {
	return M{"environmentId": w.EnvID, "resources": []M{{"kind": "dir", "path": w.Path}}, "createdAt": w.CreatedAt, "updatedAt": w.CreatedAt}
}

func (a *App) order() []string {
	ids := []string{}
	for _, w := range a.saved.Workspaces {
		ids = append(ids, w.ID)
	}
	return ids
}

func (a *App) listDirectory(path string) (any, error) {
	if path == "" {
		path = a.cfg.UserHome
	}
	path = filepath.Clean(path)
	entries, err := os.ReadDir(path)
	if err != nil {
		return nil, err
	}
	dirs := []M{}
	for _, e := range entries {
		if e.IsDir() {
			dirs = append(dirs, M{"name": e.Name(), "path": filepath.Join(path, e.Name()), "hidden": strings.HasPrefix(e.Name(), ".")})
		}
	}
	// Breadcrumbs run from the filesystem root down to this directory.
	var crumbs []M
	for p := path; ; p = filepath.Dir(p) {
		name := filepath.Base(p)
		crumbs = append(crumbs, M{"name": name, "path": p, "hidden": false})
		if filepath.Dir(p) == p {
			break
		}
	}
	slices.Reverse(crumbs)
	return M{"path": path, "home": a.cfg.UserHome, "crumbs": crumbs, "entries": dirs, "truncated": false}, nil
}

func (a *App) status(s *session) M {
	completed, failed := 0, false
	for _, e := range s.events {
		if e.Type == "turn/end" {
			completed = num(e.Data["turn"])
			reason, _ := e.Data["reason"].(M)
			failed = reason["kind"] == "error"
		}
	}
	return M{"sessionId": s.ID, "completedTurn": completed, "failed": failed, "readTurn": a.saved.ReadTurn[s.ID], "manualUnread": false}
}

func (a *App) publishStatus(s *session) {
	a.publish("status", "", M{"type": "changed", "state": a.status(s)})
}

// Subscribe sends the current state of sub.Topic and then its changes.
// The returned function ends the subscription.
func (a *App) Subscribe(sub *Sub) (func(), error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	switch sub.Topic {
	case "session":
		s, err := a.find(sub.SessionID)
		if err != nil {
			return nil, err
		}
		records := []M{}
		for _, e := range s.events {
			records = append(records, M{"type": "event", "event": e})
		}
		stream := M{"revision": s.revision}
		if s.attempt != nil {
			stream["activeAttempt"] = s.attempt
		}
		var snapshot M
		convert(M{"type": "snapshot", "cursor": len(s.events) - 1, "records": records, "hasMore": false,
			"header":          M{"version": 4, "id": s.ID, "createdAt": s.CreatedAt, "cwd": s.Cwd, "isSeeded": false, "agentPreset": "standard"},
			"projections":     M{"asOfSeq": len(s.events) - 1, "values": a.projections(s)},
			"assistantStream": stream}, &snapshot)
		sub.Send(snapshot)
	case "control":
		all := M{}
		for id, s := range a.sessions {
			all[id] = M{"asOfSeq": len(s.events) - 1, "values": a.projections(s)}
		}
		sub.Send(M{"type": "baseline", "value": M{"projections": all}})
	case "workspace":
		envs := []M{}
		for _, w := range a.saved.Workspaces {
			envs = append(envs, environment(w))
		}
		sub.Send(M{"type": "baseline", "value": M{"items": append([]*workspace{}, a.saved.Workspaces...), "environments": envs,
			"archivedSessionIds": append([]string{}, a.saved.Archived...), "pinnedSessionIds": append([]string{}, a.saved.Pinned...)}})
	case "status":
		items := []M{}
		for _, s := range a.sessions {
			items = append(items, a.status(s))
		}
		sub.Send(M{"type": "baseline", "items": items})
	case "$events":
		sub.Send(M{"type": "ready", "clientId": UUID(), "host": M{"home": a.cfg.UserHome}})
		for id, p := range a.approvals {
			sub.Send(waterfall(id, p))
		}
		for id, q := range a.questions {
			sub.Send(questionWaterfall(id, q))
		}
	}
	a.subs[sub] = true
	return func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		delete(a.subs, sub)
	}, nil
}

// Answer delivers the user's reply to a pending approval or question.
func (a *App) Answer(eventID string, value any) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if q, ok := a.questions[eventID]; ok {
		select {
		case q.answer <- value:
		default:
		}
	}
	outcome, isText := value.(string)
	if p, ok := a.approvals[eventID]; ok && isText {
		select {
		case p.answer <- outcome:
		default:
		}
	}
}

// EnsureWorkspace registers path when asked to, or when there is no workspace yet.
func (a *App) EnsureWorkspace(path string, always bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !always && len(a.saved.Workspaces) > 0 {
		return nil
	}
	_, _, err := a.addWorkspace(path)
	return err
}

// checkResources reports which saved workspace directories are no longer there.
func checkResources(raw json.RawMessage) (any, error) {
	type resource struct {
		Kind string `json:"kind"`
		Path string `json:"path"`
	}
	var in struct {
		Request struct {
			Resources []resource `json:"resources"`
		} `json:"request"`
		Resources []resource `json:"resources"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, err
	}
	gone := []resource{}
	for _, r := range append(in.Request.Resources, in.Resources...) {
		if info, err := os.Stat(r.Path); err != nil || !info.IsDir() {
			gone = append(gone, r)
		}
	}
	return M{"unavailable": gone}, nil
}
