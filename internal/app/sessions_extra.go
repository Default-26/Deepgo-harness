package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"deepgo/internal/llm"
)

var searchSessionsTool = llm.Tool{Name: "session_search", Description: "Search earlier conversations of this project for a word or phrase.",
	Parameters: map[string]any{"type": "object", "required": []string{"query"}, "properties": map[string]any{"query": map[string]any{"type": "string"}}}}

// searchSessions is called with mu held.
func (a *App) searchSessions(current *session, raw string) (string, error) {
	var in struct{ Query string }
	if err := json.Unmarshal([]byte(raw), &in); err != nil || strings.TrimSpace(in.Query) == "" {
		return "", errors.New("a query is required")
	}
	query := strings.ToLower(in.Query)
	var out []string
	for _, s := range a.sessions {
		if s == current || s.Cwd != current.Cwd {
			continue
		}
		for _, m := range history(s) {
			var t string
			for _, b := range m.Blocks {
				if b.Type == "text" {
					t += b.Text
				}
			}
			if i := strings.Index(strings.ToLower(t), query); i >= 0 {
				from, to := max(0, i-200), min(len(t), i+400)
				out = append(out, fmt.Sprintf("%s (%s): …%s…", s.ID, m.Role, strings.ToValidUTF8(t[min(from, len(t)):to], "")))
				break
			}
		}
		if len(out) == 10 {
			break
		}
	}
	if len(out) == 0 {
		return "Nothing found.", nil
	}
	slices.Sort(out)
	return strings.Join(out, "\n\n"), nil
}

// export writes the conversation as Markdown into the project.
func (a *App) export(s *session) (string, error) {
	var b strings.Builder
	b.WriteString("# DeepGo conversation\n")
	for _, m := range history(s) {
		for _, block := range m.Blocks {
			switch {
			case block.Type == "text" && m.Role != "tool":
				fmt.Fprintf(&b, "\n## %s\n\n%s\n", m.Role, block.Text)
			case block.Type == "tool-call":
				fmt.Fprintf(&b, "\n`%s` %s\n", block.Name, clip(block.Arguments, 500))
			}
		}
	}
	name := "deepgo-" + strings.TrimPrefix(s.ID, "session-")
	name = name[:min(len(name), 15)] + ".md"
	// O_EXCL: never overwrite, and never follow a planted link.
	f, err := os.OpenFile(filepath.Join(s.Cwd, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	defer f.Close()
	_, err = f.WriteString(b.String())
	return name, err
}

// fork copies a session up to the end of a turn into a new one.
func (a *App) fork(id string, atSeq *int) (any, error) {
	from, err := a.find(id)
	if err != nil {
		return nil, err
	}
	end := -1
	for _, e := range from.events {
		if atSeq != nil && e.Seq <= *atSeq {
			end = e.Seq
		}
		if atSeq == nil && e.Type == "turn/end" {
			end = e.Seq
		}
	}
	if end < 0 {
		return nil, errors.New("there is no finished turn to fork from")
	}
	wsID := from.WorkspaceID
	if _, err := a.workspace(wsID); err != nil {
		wsID = ""
	}
	out, err := a.create(params{Cwd: from.Cwd, WorkspaceID: wsID})
	if err != nil {
		return nil, err
	}
	newID, _ := out.(M)["sessionId"].(string)
	to := a.sessions[newID]
	// The copy keeps the original's sequence numbers, which events refer to.
	line, err := json.Marshal(to.header)
	if err != nil {
		return nil, err
	}
	data := append(line, '\n')
	for _, e := range from.events[:end+1] {
		if line, err = json.Marshal(e); err != nil {
			return nil, err
		}
		data = append(append(data, line...), '\n')
	}
	if err := to.file.Truncate(0); err != nil {
		return nil, err
	}
	if _, err := to.file.WriteAt(data, 0); err != nil {
		return nil, err
	}
	if _, err := to.file.Seek(0, 2); err != nil {
		return nil, err
	}
	to.events = slices.Clone(from.events[:end+1])
	to.queue = map[string][]M{} // waiting messages stay with the original
	a.publishStatus(to)
	a.emit("api-session/activity", to.ID, now())
	return M{"sessionId": to.ID}, nil
}
