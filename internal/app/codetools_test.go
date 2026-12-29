package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"deepgo/internal/tools"
)

func TestWorktree(t *testing.T) {
	dir := t.TempDir()
	for _, args := range [][]string{{"init", "-q"}, {"-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "--allow-empty", "-m", "x"}} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Skip(string(out))
		}
	}
	env := tools.Env{Workspace: dir, Mode: tools.FullAccess}
	run := func(env tools.Env, raw string) error {
		_, err := worktree(context.Background(), env, nil, raw)
		return err
	}
	if run(tools.Env{Workspace: dir, Mode: tools.ReadOnly}, `{"action":"create","name":"a"}`) == nil {
		t.Fatal("created in read-only mode")
	}
	if run(env, `{"action":"create","name":"../a"}`) == nil {
		t.Fatal("bad name accepted")
	}
	if err := run(env, `{"action":"create","name":"a"}`); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, ".deepgo", "worktrees", "a", "new")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if run(env, `{"action":"remove","name":"a"}`) == nil {
		t.Fatal("threw away uncommitted work")
	}
	os.Remove(file)
	if err := run(env, `{"action":"remove","name":"a"}`); err != nil {
		t.Fatal(err)
	}
}

// A server that wants OAuth is shown as such, signed in to, and connected.
func TestMCPSignIn(t *testing.T) {
	var base string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reply := func(v any) { json.NewEncoder(w).Encode(v) }
		switch r.URL.Path {
		case "/.well-known/oauth-authorization-server":
			reply(M{"authorization_endpoint": base + "/authorize", "token_endpoint": base + "/token", "registration_endpoint": base + "/register"})
		case "/register":
			reply(M{"client_id": "c"})
		case "/token":
			reply(M{"access_token": "good", "expires_in": 3600})
		case "/mcp":
			if r.Header.Get("Authorization") != "Bearer good" {
				w.WriteHeader(401)
				return
			}
			var m struct {
				ID     any
				Method string
			}
			json.NewDecoder(r.Body).Decode(&m)
			if m.ID == nil {
				w.WriteHeader(202)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			reply(M{"jsonrpc": "2.0", "id": m.ID, "result": M{"tools": []M{{"name": "hi"}}}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	base = srv.URL
	a, err := New(Config{Dir: t.TempDir(), UserHome: t.TempDir(), MaxSteps: 5})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if err := a.SaveMCP(`{"mcpServers":{"s":{"url":"` + base + `/mcp"}}}`); err != nil {
		t.Fatal(err)
	}
	wait := func(state string) {
		for range 500 {
			if _, list := a.MCP(); list[0].State == state {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		_, list := a.MCP()
		t.Fatal("waiting for", state, list)
	}
	wait("sign-in")
	address, err := a.MCPLogin("s")
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(address)
	resp, err := http.Get(u.Query().Get("redirect_uri") + "?code=x&state=" + u.Query().Get("state"))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	wait("connected")
}
