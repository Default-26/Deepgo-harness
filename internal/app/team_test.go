package app

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestTeamBoard(t *testing.T) {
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
	if _, err := a.Call("agentTeams/setEnabled", json.RawMessage(`{"agentId":"`+id+`","enabled":true}`)); err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	s := a.sessions[id]
	do := func(member, tool, args string) error {
		_, err := a.teamTool(s, member, member, tool, args)
		return err
	}
	must := func(member, tool, args string) {
		t.Helper()
		if err := do(member, tool, args); err != nil {
			t.Fatal(args, err)
		}
	}
	refuse := func(member, tool, args string) {
		t.Helper()
		if do(member, tool, args) == nil {
			t.Fatal("accepted", args)
		}
	}
	must(mainAgent, "team_task_create", `{"subject":"a","description":"","write_scopes":["src"]}`)
	must(mainAgent, "team_task_create", `{"subject":"b","description":"","blocked_by":["1"],"write_scopes":["src/x"]}`)
	refuse("agent-1", "team_task_update", `{"task_id":"2","expected_revision":1,"action":"claim"}`) // blocked
	refuse(mainAgent, "team_task_update", `{"task_id":"1","expected_revision":1,"action":"set_dependencies","blocked_by":["2"]}`)
	must("agent-1", "team_task_update", `{"task_id":"1","expected_revision":1,"action":"claim"}`)
	refuse("agent-2", "team_task_update", `{"task_id":"1","expected_revision":2,"action":"complete"}`) // not its task
	refuse("agent-1", "team_task_update", `{"task_id":"1","expected_revision":1,"action":"complete"}`) // stale
	if w := board(s)[1].Warnings; len(w) != 1 || !strings.Contains(w[0], "task 1") {
		t.Fatal("overlap not reported", w)
	}
	must("agent-1", "team_task_update", `{"task_id":"1","expected_revision":2,"action":"complete"}`)
	must("agent-2", "team_task_update", `{"task_id":"2","expected_revision":1,"action":"claim"}`)
	p := a.projections(s)["agentTeam"].(map[string]any)
	if p["enabled"] != true || len(p["tasks"].([]any)) != 2 {
		t.Fatal(p)
	}
	if _, err := a.teamMessage(s, "agent-2", mainAgent, "done"); err != nil || len(s.queue["next-step"]) != 1 {
		t.Fatal("message not queued", err)
	}
}
