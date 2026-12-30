package app

import (
	"context"
	"encoding/json"
	"fmt"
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
	if left != 2 || len(*seen) == 0 || !strings.Contains((*seen)[0], "Scheduled task: once") {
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

func TestTiming(t *testing.T) {
	from := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC) // a Monday
	for _, c := range []struct{ in, want string }{
		{`{"kind":"daily","daily":{"time":"09:00","time_zone":"UTC"}}`, "2026-12-29T09:00:00Z"},
		{`{"kind":"daily","daily":{"time":"13:30","time_zone":"Asia/Tehran"}}`, "2026-12-29T10:00:00Z"},
		{`{"kind":"weekly","weekly":{"time":"09:00","time_zone":"UTC","weekdays":[5,1]}}`, "2027-01-01T09:00:00Z"},
		{`{"kind":"cron","cron":{"expression":"*/15 10-11 * * *","time_zone":"UTC"}}`, "2026-12-28T10:15:00Z"},
		{`{"kind":"cron","cron":{"expression":"0 0 1 * 0","time_zone":"UTC"}}`, "2027-01-01T00:00:00Z"},
		{`{"kind":"at","at":{"date":"2027-01-02","time":"08:00","time_zone":"UTC"}}`, "2027-01-02T08:00:00Z"},
		{`{"kind":"rrule","rrule":"DTSTART;TZID=Asia/Tehran:20261228T150000\nRRULE:FREQ=DAILY;INTERVAL=1;BYHOUR=15;BYMINUTE=0"}`, "2026-12-28T11:30:00Z"},
		{`{"kind":"rrule","rrule":"DTSTART;TZID=UTC:20261201T080000\nRRULE:FREQ=MONTHLY;INTERVAL=1;BYMONTHDAY=31,-1;BYSETPOS=1"}`, "2026-12-31T08:00:00Z"},
		{`{"kind":"rrule","rrule":"DTSTART;TZID=UTC:20200101T000000\nRRULE:FREQ=DAILY;COUNT=1"}`, ""},
		{`{"kind":"rrule","rrule":"DTSTART;TZID=UTC:20261228T000000\nRRULE:FREQ=SECONDLY"}`, ""},
		{`{"kind":"every","every_seconds":90}`, "2026-12-28T10:01:30Z"},
		{`{"kind":"cron","cron":{"expression":"61 * * * *","time_zone":"UTC"}}`, ""},
		{`{"kind":"cron","cron":{"expression":"0 0 30 2 *","time_zone":"UTC"}}`, ""},
		{`{"kind":"at","at":"2020-01-01T00:00:00Z"}`, ""},
	} {
		var in timingInput
		if err := json.Unmarshal([]byte(c.in), &in); err != nil {
			t.Fatal(err)
		}
		_, next, err := parseTiming(in, from)
		got := ""
		if err == nil {
			got = next.UTC().Format(time.RFC3339)
		}
		if got != c.want {
			t.Error(c.in, got, err)
		}
	}
}

func TestAgentSend(t *testing.T) {
	a, err := New(Config{Dir: t.TempDir(), UserHome: t.TempDir(), MaxSteps: 5})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	inbox := make(chan string, 16)
	s := &session{agents: map[string]*background{"agent-1": {done: make(chan struct{}), inbox: inbox}}}
	if _, err := a.agentControl(context.Background(), s, "agent_send", `{"agent_id":"agent-1","message":"look in docs"}`); err != nil {
		t.Fatal(err)
	}
	api, seen := scripted(t, nil)
	out, err := a.runSubagent(context.Background(), helper{client: &llm.Client{BaseURL: api.URL, Format: llm.OpenAI},
		request: llm.Request{Model: "m"}, inbox: inbox}, `{"prompt":"start"}`)
	if err != nil || !strings.Contains(strings.Join(*seen, "\n"), "look in docs") {
		t.Fatal(out, err, *seen)
	}
}

// A helper shows up in the parent's catalog with its own readable log.
func TestSubagentChildSession(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"done\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer api.Close()
	a, err := New(Config{Dir: t.TempDir(), UserHome: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	created, err := a.Call("session/create", json.RawMessage(`{"request":{}}`))
	if err != nil {
		t.Fatal(err)
	}
	id := created.(M)["sessionId"].(string)
	out, err := a.runSubagent(context.Background(), helper{parent: id, client: &llm.Client{BaseURL: api.URL, Format: llm.OpenAI},
		request: llm.Request{Model: "m"}}, `{"description":"look around","prompt":"look"}`)
	if err != nil || out != "done" {
		t.Fatal(out, err)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	catalog := a.projections(a.sessions[id])["subagentCatalog"].([]any)
	if len(catalog) != 1 {
		t.Fatalf("catalog %v", catalog)
	}
	kid := a.sessions[catalog[0].(map[string]any)["id"].(string)]
	summary := a.summary(kid)
	p := summary["projections"].(M)["values"].(M)
	timing := p["subagentTiming"].(map[string]any)
	if summary["parentSessionId"] != id || summary["origin"] != "subagent" || kid.running ||
		timing["lastTurnCompleted"] != true || p["subagent"].(map[string]any)["label"] != "look around" {
		t.Fatalf("summary %v", summary)
	}
}
