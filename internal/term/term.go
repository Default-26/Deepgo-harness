// Package term runs the user's own terminals for the UI's terminal panel.
package term

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	MaxCols, MaxRows = 500, 200
	MaxInput         = 64 << 10
	maxPerSession    = 8
	history          = 256 << 10 // output kept to redraw a reconnecting window
)

type process interface {
	io.ReadWriter
	Resize(cols, rows int) error
	Wait() int
	Kill()
}

type Shell struct {
	Path string   `json:"path"`
	Args []string `json:"args"`
	Name string   `json:"name"`
}

type Info struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Shell    Shell  `json:"shell"`
	Cwd      string `json:"cwd"`
	Cols     int    `json:"cols"`
	Rows     int    `json:"rows"`
	State    string `json:"state"` // running or exited
	ExitCode *int   `json:"exitCode"`
	Origin   string `json:"origin"`
	Control  string `json:"control"`
}

// Command is one input item of an attachment.
type Command struct {
	Type     string `json:"type"` // write or resize
	Sequence int    `json:"sequence"`
	Data     string `json:"data"`
	Cols     int    `json:"cols"`
	Rows     int    `json:"rows"`
}

type M = map[string]any

type terminal struct {
	mu       sync.Mutex
	info     Info
	proc     process
	screen   []byte
	sequence int
	// The newest attachment may type; older ones only watch.
	controller *Attachment
	followers  map[*Attachment]bool
	changed    func()
}

// Attachment is one window showing a terminal.
type Attachment struct {
	t     *terminal
	send  func(any)
	input chan Command
	seq   int
	stop  chan struct{}
}

type Manager struct {
	mu       sync.Mutex
	sessions map[string][]*terminal
	watchers map[string]map[*func([]Info)]bool
}

func New() *Manager {
	return &Manager{sessions: map[string][]*terminal{}, watchers: map[string]map[*func([]Info)]bool{}}
}

// Shells lists the installed shells, the preferred one first.
func Shells() []Shell {
	names := []string{os.Getenv("SHELL"), "zsh", "bash", "fish", "sh"}
	if os.PathSeparator == '\\' {
		names = []string{"pwsh.exe", "powershell.exe", "cmd.exe"}
	}
	out := []Shell{}
	for _, name := range names {
		if name == "" {
			continue
		}
		path, err := exec.LookPath(name)
		if err != nil {
			continue
		}
		base := filepath.Base(path)
		short := strings.TrimSuffix(strings.ToLower(base), ".exe")
		if slices.ContainsFunc(out, func(s Shell) bool { return strings.TrimSuffix(strings.ToLower(s.Name), ".exe") == short }) {
			continue
		}
		args := []string{"-i"}
		switch short {
		case "cmd":
			args = []string{}
		case "pwsh", "powershell":
			args = []string{"-NoLogo"}
		}
		out = append(out, Shell{Path: path, Args: args, Name: base})
	}
	return out
}

var validID = regexp.MustCompile(`^[\w-]{1,128}$`)

// Create starts a shell, or returns the terminal that already has this id.
func (m *Manager) Create(session, id, shellPath, cwd string, cols, rows int) (Info, error) {
	if !validID.MatchString(id) || cols < 2 || cols > MaxCols || rows < 1 || rows > MaxRows {
		return Info{}, errors.New("invalid terminal id or size")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if t := m.find(session, id); t != nil {
		return t.snapshot(), nil
	}
	if len(m.sessions[session]) >= maxPerSession {
		return Info{}, errors.New("terminal limit reached; close one first")
	}
	shells := Shells()
	i := 0
	if shellPath != "" {
		i = slices.IndexFunc(shells, func(s Shell) bool { return s.Path == shellPath })
	}
	if i < 0 || len(shells) == 0 {
		return Info{}, errors.New("that shell is not available")
	}
	shell := shells[i]
	proc, err := startPTY(shell.Path, shell.Args, cwd, os.Environ(), cols, rows)
	if err != nil {
		return Info{}, err
	}
	t := &terminal{proc: proc, followers: map[*Attachment]bool{}, changed: func() { m.notify(session) },
		info: Info{ID: id, Title: shell.Name, Shell: shell, Cwd: cwd, Cols: cols, Rows: rows, State: "running", Origin: "user", Control: "user"}}
	m.sessions[session] = append(m.sessions[session], t)
	drained := make(chan struct{})
	go t.read(drained)
	go t.wait(drained)
	m.publish(session)
	return t.snapshot(), nil
}

// find, publish and list are called with m.mu held.
func (m *Manager) find(session, id string) *terminal {
	for _, t := range m.sessions[session] {
		if t.snapshot().ID == id {
			return t
		}
	}
	return nil
}

func (m *Manager) list(session string) []Info {
	out := []Info{}
	for _, t := range m.sessions[session] {
		out = append(out, t.snapshot())
	}
	return out
}

func (m *Manager) publish(session string) {
	list := m.list(session)
	for f := range m.watchers[session] {
		(*f)(list)
	}
}

func (m *Manager) notify(session string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.publish(session)
}

func (m *Manager) List(session string) []Info {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.list(session)
}

// Watch sends the session's terminals now and after every change. send must not
// block.
func (m *Manager) Watch(session string, send func([]Info)) func() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.watchers[session] == nil {
		m.watchers[session] = map[*func([]Info)]bool{}
	}
	m.watchers[session][&send] = true
	send(m.list(session))
	return func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		delete(m.watchers[session], &send)
	}
}

func (m *Manager) lookup(session, id string) (*terminal, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if t := m.find(session, id); t != nil {
		return t, nil
	}
	return nil, errors.New("terminal is unavailable")
}

// Exists reports whether the terminal is still there.
func (m *Manager) Exists(session, id string) error {
	_, err := m.lookup(session, id)
	return err
}

func (m *Manager) Rename(session, id, title string) error {
	title = strings.TrimSpace(title)
	if title == "" || len(title) > 120 {
		return errors.New("the title needs 1 to 120 characters")
	}
	t, err := m.lookup(session, id)
	if err != nil {
		return err
	}
	t.mu.Lock()
	t.info.Title = title
	t.broadcastState()
	t.mu.Unlock()
	m.notify(session)
	return nil
}

// Close kills the shell and forgets the terminal.
func (m *Manager) Close(session, id string) {
	m.mu.Lock()
	t := m.find(session, id)
	if t != nil {
		m.sessions[session] = slices.DeleteFunc(m.sessions[session], func(x *terminal) bool { return x == t })
		m.publish(session)
	}
	m.mu.Unlock()
	if t != nil {
		t.proc.Kill()
	}
}

// Shutdown kills every shell.
func (m *Manager) Shutdown() {
	m.mu.Lock()
	all := m.sessions
	m.sessions = map[string][]*terminal{}
	m.mu.Unlock()
	for _, list := range all {
		for _, t := range list {
			t.proc.Kill()
		}
	}
}

// Attach sends a snapshot and then output to send, which must not block.
func (m *Manager) Attach(session, id string, send func(any)) (*Attachment, error) {
	t, err := m.lookup(session, id)
	if err != nil {
		return nil, err
	}
	a := &Attachment{t: t, send: send, input: make(chan Command, 1024), stop: make(chan struct{})}
	t.mu.Lock()
	t.controller = a
	t.broadcastState()
	send(M{"type": "snapshot", "sequence": t.sequence, "screen": string(t.screen), "info": t.info, "writable": t.writable(a)})
	t.followers[a] = true
	t.mu.Unlock()
	go a.run()
	return a, nil
}

// Input queues a command; false means the window sends faster than the shell reads.
func (a *Attachment) Input(c Command) bool {
	select {
	case a.input <- c:
		return true
	default:
		return false
	}
}

func (a *Attachment) Detach() {
	t := a.t
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.followers[a] {
		return
	}
	delete(t.followers, a)
	close(a.stop)
	if t.controller == a {
		t.controller = nil
		t.broadcastState()
	}
}

// run applies input in order, so a shell that stops reading blocks only this
// goroutine.
func (a *Attachment) run() {
	t := a.t
	for {
		var c Command
		select {
		case <-a.stop:
			return
		case c = <-a.input:
		}
		t.mu.Lock()
		refusal := ""
		switch {
		case c.Sequence != a.seq+1:
			t.mu.Unlock()
			return // a gap: the window reattaches
		case t.info.State != "running":
			refusal = "not-running"
		case t.controller != a:
			refusal = "read-only"
		}
		a.seq = c.Sequence
		resized := false
		if refusal == "" && c.Type == "resize" && c.Cols >= 2 && c.Cols <= MaxCols && c.Rows >= 1 && c.Rows <= MaxRows {
			if t.proc.Resize(c.Cols, c.Rows) == nil {
				t.info.Cols, t.info.Rows, resized = c.Cols, c.Rows, true
				t.broadcastState()
			}
		}
		t.mu.Unlock()
		if refusal == "" && c.Type == "write" && len(c.Data) <= MaxInput {
			if _, err := io.WriteString(t.proc, c.Data); err != nil {
				refusal = "not-running"
			}
		}
		if resized {
			t.changed()
		}
		ack := M{"type": "ack", "sequence": c.Sequence}
		if refusal != "" {
			ack["refusal"] = refusal
		}
		a.send(ack)
	}
}

func (t *terminal) snapshot() Info {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.info
}

// writable and broadcastState are called with t.mu held.
func (t *terminal) writable(a *Attachment) bool {
	return t.info.State == "running" && t.controller == a
}

func (t *terminal) broadcastState() {
	for a := range t.followers {
		a.send(M{"type": "state", "info": t.info, "writable": t.writable(a)})
	}
}

// complete returns how much of b can be sent without splitting a character.
func complete(b []byte) int {
	for i := len(b) - 1; i >= 0 && i >= len(b)-utf8.UTFMax; i-- {
		if utf8.RuneStart(b[i]) {
			if !utf8.FullRune(b[i:]) {
				return i
			}
			break
		}
	}
	return len(b)
}

func (t *terminal) read(drained chan<- struct{}) {
	defer close(drained)
	buf := make([]byte, 16<<10)
	held := 0
	for {
		n, err := t.proc.Read(buf[held:])
		n += held
		cut := complete(buf[:n])
		if err != nil {
			cut = n
		}
		if cut > 0 {
			t.output(buf[:cut])
		}
		held = copy(buf, buf[cut:n])
		if err != nil {
			return
		}
	}
}

func (t *terminal) output(p []byte) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.screen = append(t.screen, p...)
	if len(t.screen) > history {
		start := len(t.screen) - history*3/4
		for start < len(t.screen) && !utf8.RuneStart(t.screen[start]) {
			start++
		}
		t.screen = append([]byte(nil), t.screen[start:]...)
	}
	t.sequence++
	data := string(p)
	for a := range t.followers {
		a.send(M{"type": "output", "sequence": t.sequence, "data": data})
	}
}

func (t *terminal) wait(drained <-chan struct{}) {
	code := t.proc.Wait()
	// Let the last output arrive; a background child can keep the pipe open.
	select {
	case <-drained:
	case <-timeout():
	}
	t.mu.Lock()
	t.info.State, t.info.ExitCode = "exited", &code
	t.broadcastState()
	t.mu.Unlock()
	t.changed()
}

func timeout() <-chan time.Time { return time.After(time.Second) }
