package app

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func finish(t *testing.T, a *App, prompts ...string) {
	t.Helper()
	if _, err := a.Call("session/create", []byte(`{"request":{"sessionId":"s1","workspaceId":"`+a.saved.Workspaces[0].ID+`"}}`)); err != nil {
		t.Fatal(err)
	}
	for i, p := range prompts {
		body := fmt.Sprintf(`{"request":{"sessionId":"s1","requestId":"r%d","mode":"queue","content":[{"type":"text","text":%q}]}}`, i, p)
		if _, err := a.Call("session/prompt", []byte(body)); err != nil {
			t.Fatal(err)
		}
		for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			a.mu.Lock()
			running := a.sessions["s1"].running
			a.mu.Unlock()
			if !running {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("turn did not finish")
			}
		}
	}
}

func TestRetryTodosAndCompaction(t *testing.T) {
	var mu sync.Mutex
	var bodies []string
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(raw))
		n := len(bodies)
		mu.Unlock()
		if n == 1 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(529)
			return
		}
		ev := func(s string) { fmt.Fprintf(w, "data: %s\n\n", s) }
		ev(`{"type":"message_start","message":{"usage":{"input_tokens":900}}}`)
		if n == 2 {
			ev(`{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"t1","name":"todo_write"}}`)
			ev(`{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"todos\":[{\"content\":\"one\",\"status\":\"in_progress\"}]}"}}`)
			ev(`{"type":"content_block_stop","index":0}`)
			ev(`{"type":"message_delta","delta":{"stop_reason":"tool_use"}}`)
		} else {
			ev(`{"type":"content_block_start","index":0,"content_block":{"type":"text"}}`)
			ev(fmt.Sprintf(`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"reply-%d"}}`, n))
			ev(`{"type":"content_block_stop","index":0}`)
			ev(`{"type":"message_delta","delta":{"stop_reason":"end_turn"}}`)
		}
		ev(`{"type":"message_stop"}`)
	}))
	defer api.Close()
	cfg := Config{Dir: t.TempDir(), UserHome: t.TempDir(), DefaultModel: "m", MaxSteps: 5, BaseURL: api.URL, APIKey: "k", ContextWindow: 1000}
	a, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if err := a.EnsureWorkspace(t.TempDir(), true); err != nil {
		t.Fatal(err)
	}
	finish(t, a, "first request", "second request")

	a.mu.Lock()
	defer a.mu.Unlock()
	s := a.sessions["s1"]
	var types []string
	for _, e := range s.events {
		types = append(types, e.Type)
	}
	all := strings.Join(types, " ")
	for _, want := range []string{"todo/write", "compaction/start", "compaction/summary", "compaction/end"} {
		if !strings.Contains(all, want) {
			t.Fatalf("no %s in %s", want, all)
		}
	}
	// 900 of 1000 tokens: the next request is built from the summary alone.
	msgs := history(s)
	if first := msgs[0].Blocks[0].Text; msgs[0].Role != "user" || !strings.Contains(first, "compacted-summary") || !strings.Contains(first, "first request") {
		t.Fatalf("history starts with %+v", msgs[0])
	}
}
