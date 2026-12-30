package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"deepgo/internal/llm"
	"deepgo/internal/tools"
)

func TestWriteAndPresent(t *testing.T) {
	var opened []string
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a, err := New(Config{Dir: t.TempDir(), UserHome: home, Open: func(p string) error { opened = append(opened, p); return nil }})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	created, err := a.Call("session/create", json.RawMessage(`{"request":{}}`))
	if err != nil {
		t.Fatal(err)
	}
	id := created.(M)["sessionId"].(string)
	env := tools.Env{Workspace: home, Private: a.cfg.Dir, Mode: tools.WorkspaceWrite}
	if _, err := writeDocument(env, `{"file_path":"r.docx","content":"# Report"}`); err != nil {
		t.Fatal(err)
	}
	if _, err := writeDocument(env, `{"file_path":"../out.docx","content":"x"}`); err == nil {
		t.Fatal("wrote outside the workspace")
	}
	os.WriteFile(filepath.Join(home, "run.bat"), []byte("echo"), 0o644)

	a.mu.Lock()
	s := a.sessions[id]
	_, err = a.present(s, env, 1, llm.Block{ID: "c", Arguments: `{"files":[{"path":"r.docx"},{"path":"run.bat"}]}`})
	seq := len(s.events) - 1
	_, outside := a.present(s, env, 1, llm.Block{ID: "d", Arguments: `{"files":[{"path":"/etc/hostname"}]}`})
	a.mu.Unlock()
	if err != nil || outside == nil {
		t.Fatal(err, outside)
	}
	for i := range 2 {
		if err := a.OpenPresented(id, seq, i, false); err != nil {
			t.Fatal(err)
		}
	}
	// A document opens; something that could run only has its folder shown.
	if len(opened) != 2 || opened[0] != filepath.Join(home, "r.docx") || opened[1] != home {
		t.Fatalf("opened %v", opened)
	}
	if a.OpenPresented(id, seq, 9, false) == nil || a.OpenPresented(id, 0, 0, false) == nil {
		t.Fatal("opened something that was not presented")
	}
}
