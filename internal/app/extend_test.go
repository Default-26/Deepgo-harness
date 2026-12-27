package app

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"deepgo/internal/llm"
	"deepgo/internal/tools"
)

// An MCP server over HTTP, answering with an event stream.
func mcpServer(t *testing.T) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			ID     *int   `json:"id"`
			Method string `json:"method"`
		}
		json.NewDecoder(r.Body).Decode(&q)
		if r.Header.Get("Authorization") != "t0ken" {
			t.Error("header missing")
		}
		if q.ID == nil {
			w.WriteHeader(202)
			return
		}
		result := map[string]any{
			"initialize": map[string]any{},
			"tools/list": map[string]any{"tools": []M{{"name": "say.hi", "description": "hi"}}},
			"tools/call": map[string]any{"content": []M{{"type": "text", "text": "hi!"}}},
		}[q.Method]
		data, _ := json.Marshal(M{"jsonrpc": "2.0", "id": *q.ID, "result": result})
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: "+string(data)+"\n\n")
	}))
}

func TestMCP(t *testing.T) {
	srv := mcpServer(t)
	defer srv.Close()
	a, err := New(Config{Dir: t.TempDir(), UserHome: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if err := a.SaveMCP(`{"mcpServers":{"my server":{"url":"` + srv.URL + `","headers":{"Authorization":"t0ken"}}}}`); err != nil {
		t.Fatal(err)
	}
	var text string
	for range 200 {
		var states []MCPStatus
		if text, states = a.MCP(); states[0].State == "connected" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if strings.Contains(text, "t0ken") {
		t.Fatal("secret listed")
	}
	if err := a.SaveMCP(strings.Replace(text, srv.URL, "http://elsewhere.invalid", 1)); err == nil {
		t.Fatal("secret followed a changed address")
	}
	for range 200 {
		if _, states := a.MCP(); states[0].State == "connected" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	a.mu.Lock()
	list := a.mcpTools()
	a.mu.Unlock()
	if len(list) != 1 || list[0].Name != "mcp__my_server__say_hi" {
		t.Fatalf("%+v", list)
	}
	rejected := func(context.Context, string, string) (bool, error) { return false, nil }
	if _, err := a.callMCP(context.Background(), list[0].Name, "{}", rejected); err == nil {
		t.Fatal("ran without approval")
	}
	if out, err := a.callMCP(context.Background(), list[0].Name, "{}", nil); err != nil || out != "hi!" {
		t.Fatal(out, err)
	}
}

func TestSkillsAndSubagent(t *testing.T) {
	a, err := New(Config{Dir: t.TempDir(), UserHome: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	ws := t.TempDir()
	dir := filepath.Join(ws, ".claude", "skills", "release")
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("---\nname: release\ndescription: How to release\n---\nTag it."), 0o644)
	if s := a.skills(ws); len(s) != 1 || s[0].description != "How to release" {
		t.Fatalf("%+v", s)
	}
	if out, err := a.loadSkill(ws, `{"name":"release"}`); err != nil || !strings.Contains(out, "Tag it.") {
		t.Fatal(out, err)
	}

	calls := 0
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			io.WriteString(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"1","function":{"name":"skill","arguments":"{\"name\":\"release\"}"}}]},"finish_reason":"tool_calls"}]}`+"\n\n")
			return
		}
		body, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(body), "Tag it.") {
			t.Error("the tool result did not reach the helper")
		}
		io.WriteString(w, `data: {"choices":[{"delta":{"content":"report"},"finish_reason":"stop"}]}`+"\n\n")
	}))
	defer api.Close()
	out, err := a.runSubagent(context.Background(), helper{client: &llm.Client{Format: llm.OpenAI, BaseURL: api.URL},
		env: tools.Env{Workspace: ws, Mode: tools.ReadOnly}, cwd: ws, request: llm.Request{Model: "m"}}, `{"prompt":"read the skill"}`)
	if err != nil || out != "report" {
		t.Fatal(out, err)
	}
}
