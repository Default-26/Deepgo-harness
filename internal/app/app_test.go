package app

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// model is a fake Messages endpoint: it asks for one file write, then answers.
func model() *httptest.Server {
	var calls atomic.Int32
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		ev := func(s string) { fmt.Fprintf(w, "data: %s\n\n", s) }
		ev(`{"type":"message_start","message":{"usage":{"input_tokens":1}}}`)
		if calls.Add(1) == 1 {
			ev(`{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"c1","name":"write"}}`)
			ev(`{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"file_path\":\"f\",\"content\":\"hi\"}"}}`)
			ev(`{"type":"content_block_stop","index":0}`)
			ev(`{"type":"message_delta","delta":{"stop_reason":"tool_use"}}`)
		} else {
			ev(`{"type":"content_block_start","index":0,"content_block":{"type":"text"}}`)
			ev(`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"done"}}`)
			ev(`{"type":"content_block_stop","index":0}`)
			ev(`{"type":"message_delta","delta":{"stop_reason":"end_turn"}}`)
		}
		ev(`{"type":"message_stop"}`)
	}))
}

func TestTurnAndReload(t *testing.T) {
	api := model()
	defer api.Close()
	cfg := Config{Dir: t.TempDir(), UserHome: t.TempDir(), DefaultModel: "m", MaxSteps: 5, BaseURL: api.URL, APIKey: "k"}
	a, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ws := t.TempDir()
	if err := a.EnsureWorkspace(ws, true); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Call("session/create", []byte(`{"request":{"sessionId":"s1","workspaceId":"`+a.saved.Workspaces[0].ID+`"}}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Call("session/prompt", []byte(`{"request":{"sessionId":"s1","requestId":"r","mode":"queue","content":[{"type":"text","text":"go"}]}}`)); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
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
	types := func(a *App) (out []string) {
		for _, e := range a.sessions["s1"].events {
			out = append(out, e.Type)
		}
		return
	}
	got := types(a)
	if got[len(got)-1] != "turn/end" {
		t.Fatalf("events: %v", got)
	}
	msgs := history(a.sessions["s1"])
	if len(msgs) != 4 || msgs[2].Role != "tool" || msgs[2].IsError || msgs[3].Blocks[0].Text != "done" {
		t.Fatalf("history: %+v", msgs)
	}
	b, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(types(b)) != len(got) {
		t.Fatalf("reload: %d events, want %d", len(types(b)), len(got))
	}
}

func TestCancelKeepsPartialText(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for _, s := range []string{`{"type":"message_start","message":{}}`,
			`{"type":"content_block_start","index":0,"content_block":{"type":"text"}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"partial"}}`} {
			fmt.Fprintf(w, "data: %s\n\n", s)
		}
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer api.Close()
	a, err := New(Config{Dir: t.TempDir(), UserHome: t.TempDir(), DefaultModel: "m", MaxSteps: 5, BaseURL: api.URL, APIKey: "k"})
	if err != nil {
		t.Fatal(err)
	}
	call := func(method, body string) {
		if _, err := a.Call(method, []byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	wait := func(done func(*session) bool) {
		for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			a.mu.Lock()
			ok := done(a.sessions["s1"])
			a.mu.Unlock()
			if ok {
				return
			}
			if time.Now().After(deadline) {
				t.Fatal("timed out")
			}
		}
	}
	call("session/create", `{"request":{"sessionId":"s1"}}`)
	call("session/prompt", `{"request":{"sessionId":"s1","requestId":"r","mode":"queue","content":[{"type":"text","text":"go"}]}}`)
	wait(func(s *session) bool { return s.attempt != nil && s.attempt["nextIndex"].(int) >= 2 })
	call("session/cancel", `{"request":{"sessionId":"s1"}}`)
	wait(func(s *session) bool { return !s.running })
	s := a.sessions["s1"]
	end := s.events[len(s.events)-1]
	reason, _ := end.Data["reason"].(M)
	msgs := history(s)
	if end.Type != "turn/end" || reason["kind"] != "aborted" || msgs[len(msgs)-1].Blocks[0].Text != "partial" {
		t.Fatalf("end = %+v, history = %+v", end, msgs)
	}
}
