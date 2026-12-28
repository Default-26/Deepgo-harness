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
)

type mockCall struct{ name, args string }

// A model that answers each request with the next scripted step.
func scripted(t *testing.T, steps []mockCall) (*httptest.Server, *[]string) {
	var seen []string
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		seen = append(seen, string(body))
		delta := M{"content": "ok"}
		if n < len(steps) && steps[n].name != "" {
			delta = M{"tool_calls": []M{{"index": 0, "id": UUID(), "function": M{"name": steps[n].name, "arguments": steps[n].args}}}}
		}
		n++
		data, _ := json.Marshal(M{"choices": []M{{"delta": delta, "finish_reason": "stop"}}})
		io.WriteString(w, "data: "+string(data)+"\n\n")
	}))
	t.Cleanup(srv.Close)
	return srv, &seen
}

func TestGoalPlanForkExport(t *testing.T) {
	api, seen := scripted(t, []mockCall{
		{"bash", `{"command":"cat","run_in_background":true,"interactive":true}`},
		{"job_input", `{"job_id":"job-1","input":"typed-line\n"}`},
		{},
		{"update_goal", `{"status":"complete"}`},
		{},
	})
	a, err := New(Config{Dir: t.TempDir(), UserHome: t.TempDir(), MaxSteps: 20})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if err := a.SaveProvider(Provider{Format: llm.OpenAI, BaseURL: api.URL, Models: []string{"m"}}); err != nil {
		t.Fatal(err)
	}
	ws := t.TempDir()
	out, err := a.create(params{Cwd: ws})
	if err != nil {
		t.Fatal(err)
	}
	id := out.(M)["sessionId"].(string)
	command := func(line string) M {
		a.mu.Lock()
		defer a.mu.Unlock()
		r, err := a.command(id, line)
		if err != nil {
			t.Fatal(err)
		}
		return r.(M)["result"].(M)
	}
	command("/permission danger-full-access")
	command("/plan")
	a.mu.Lock()
	s := a.sessions[id]
	if mode(s) != "read-only" {
		t.Fatal("plan mode is not read-only")
	}
	a.mu.Unlock()
	command("/plan off")
	command("/goal ship it")
	for range 500 {
		a.mu.Lock()
		idle := !s.running
		a.mu.Unlock()
		if idle {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	a.mu.Lock()
	goal := a.saved.Goals[id]
	a.mu.Unlock()
	if goal == nil || goal.Status != "complete" || goal.Rounds != 1 {
		for _, e := range s.events {
			if e.Type == "turn/end" {
				t.Log(e.Data)
			}
		}
		t.Fatalf("%+v after %d requests", goal, len(*seen))
	}
	if !strings.Contains((*seen)[2], "typed-line") {
		t.Fatal("the job did not echo its input")
	}
	if r := command("/save"); r["kind"] != "success" {
		t.Fatal(r)
	}
	files, _ := filepath.Glob(filepath.Join(ws, "deepgo-*.md"))
	if data, _ := os.ReadFile(files[0]); !strings.Contains(string(data), "ship it") {
		t.Fatal(string(data))
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	forked, err := a.fork(id, nil)
	if err != nil {
		t.Fatal(err)
	}
	copied := a.sessions[forked.(M)["sessionId"].(string)]
	n := len(copied.events)
	if n == 0 || copied.events[n-1].Type != "turn/end" || len(history(copied)) != len(history(s)) {
		t.Fatal("bad fork", n)
	}
	a.append(copied, "session/title", M{"title": "after"})
	data, _ := os.ReadFile(filepath.Join(a.cfg.Dir, "sessions", copied.ID+".jsonl"))
	if lines := strings.Count(string(data), "\n"); lines != n+2 {
		t.Fatal("file has", lines, "lines for", n, "events")
	}
}

func TestSchedule(t *testing.T) {
	a, err := New(Config{Dir: t.TempDir(), UserHome: t.TempDir(), MaxSteps: 5})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	api, seen := scripted(t, nil)
	if err := a.SaveProvider(Provider{Format: llm.OpenAI, BaseURL: api.URL, Models: []string{"m"}}); err != nil {
		t.Fatal(err)
	}
	out, err := a.create(params{Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	s := a.sessions[out.(M)["sessionId"].(string)]
	no := func(context.Context, string, string) (bool, error) { return false, nil }
	if _, err := a.scheduleTool(context.Background(), s, "schedule_create", `{"prompt":"check","in_minutes":1}`, no); err == nil {
		t.Fatal("scheduled without approval")
	}
	for _, args := range []string{`{"prompt":"once","in_minutes":1}`, `{"prompt":"often","in_minutes":1,"every_minutes":5}`} {
		if _, err := a.scheduleTool(context.Background(), s, "schedule_create", args, nil); err != nil {
			t.Fatal(err)
		}
	}
	a.mu.Lock()
	a.runDue(now() + 120_000)
	left := len(a.saved.Schedules)
	a.mu.Unlock()
	for range 500 {
		a.mu.Lock()
		idle := !s.running
		a.mu.Unlock()
		if idle {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if left != 1 || len(*seen) == 0 || !strings.Contains((*seen)[0], "Scheduled task: once") {
		t.Fatal(left, *seen)
	}
}

func TestGoalBar(t *testing.T) {
	a, err := New(Config{Dir: t.TempDir(), UserHome: t.TempDir(), MaxSteps: 5})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	out, err := a.create(params{Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	id := out.(M)["sessionId"].(string)
	a.mu.Lock()
	a.setGoal(id, &Goal{Objective: "one", Status: "active"})
	g := *a.saved.Goals[id]
	a.mu.Unlock()
	call := func(method string, revision int) error {
		raw, _ := json.Marshal(M{"sessionId": id, "ref": M{"id": g.ID, "revision": revision}, "request": M{"objective": "two"}})
		_, err := a.Call(method, raw)
		return err
	}
	if err := call("goals/pause", 1); err != nil {
		t.Fatal(err)
	}
	if call("goals/edit", 1) == nil {
		t.Fatal("a stale change was accepted")
	}
	if err := call("goals/edit", 2); err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	got := *a.saved.Goals[id]
	a.mu.Unlock()
	if got.Status != "paused" || got.Objective != "two" {
		t.Fatal(got)
	}
	if err := call("goals/clear", 3); err != nil {
		t.Fatal(err)
	}
}
