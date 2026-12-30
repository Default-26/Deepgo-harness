package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"deepgo/internal/llm"
)

// Agent Teams: a task board kept in the root session's log, shared by the main
// agent and its helpers, and messages between them.

const (
	mainAgent    = "main"
	maxTeamTasks = 256
	maxNote      = 16 << 10
)

type teamTask struct {
	ID          string   `json:"id"`
	Revision    int      `json:"revision"`
	Subject     string   `json:"subject"`
	Description string   `json:"description"`
	Status      string   `json:"status"` // pending, in_progress, completed or deleted
	OwnerID     string   `json:"ownerId,omitempty"`
	OwnerName   string   `json:"ownerName,omitempty"`
	BlockedBy   []string `json:"blockedBy"`
	WriteScopes []string `json:"writeScopes"`
	// Ready and Warnings are computed for views, never stored.
	Ready    bool     `json:"ready"`
	Warnings []string `json:"writeScopeWarnings"`
}

func teamEnabled(s *session) bool {
	on := false
	for _, e := range s.events {
		if e.Type == "team/mode" {
			on, _ = e.Data["enabled"].(bool)
		}
	}
	return on
}

// board folds the root session's log into its tasks, oldest first.
func board(s *session) []teamTask {
	tasks := []teamTask{}
	for _, e := range s.events {
		var t teamTask
		if e.Type != "team/task" || convert(e.Data["task"], &t) != nil {
			continue
		}
		if i := slices.IndexFunc(tasks, func(x teamTask) bool { return x.ID == t.ID }); i >= 0 {
			tasks[i] = t
		} else {
			tasks = append(tasks, t)
		}
	}
	done := map[string]bool{}
	for _, t := range tasks {
		done[t.ID] = t.Status == "completed"
	}
	for i := range tasks {
		t := &tasks[i]
		t.Ready, t.Warnings = true, []string{}
		for _, id := range t.BlockedBy {
			t.Ready = t.Ready && done[id]
		}
		for _, other := range tasks {
			if other.ID == t.ID || other.Status != "in_progress" || t.Status == "completed" || t.Status == "deleted" {
				continue
			}
			for _, a := range t.WriteScopes {
				for _, b := range other.WriteScopes {
					if a == b || strings.HasPrefix(a+"/", b+"/") || strings.HasPrefix(b+"/", a+"/") {
						t.Warnings = append(t.Warnings, fmt.Sprintf("%s overlaps task %s", a, other.ID))
					}
				}
			}
		}
	}
	return tasks
}

// teamProjection is what the UI's team toggle and task list read.
func teamProjection(s *session) M {
	visible := slices.DeleteFunc(board(s), func(t teamTask) bool { return t.Status == "deleted" })
	return M{"enabled": teamEnabled(s), "tasks": visible}
}

func stringList(description string) map[string]any {
	return map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": description}
}

func object(required []string, props map[string]any) map[string]any {
	return map[string]any{"type": "object", "required": required, "properties": props}
}

var str = map[string]any{"type": "string"}

var teamTools = []llm.Tool{
	{Name: "team_task_create", Description: "Add a pending task to the shared team task board.",
		Parameters: object([]string{"subject", "description"}, map[string]any{"subject": str, "description": str,
			"blocked_by": stringList("Task ids that must complete first."), "write_scopes": stringList("Workspace paths the task will change.")})},
	{Name: "team_task_list", Description: "List the shared tasks with their status, owner, revision and readiness.",
		Parameters: object([]string{}, map[string]any{})},
	{Name: "team_task_update", Description: "Change a shared task. expected_revision must be its current revision.",
		Parameters: object([]string{"task_id", "expected_revision", "action"}, map[string]any{"task_id": str,
			"expected_revision": map[string]any{"type": "integer"},
			"action":            map[string]any{"type": "string", "enum": []string{"claim", "release", "complete", "reopen", "edit", "set_dependencies", "reassign", "delete"}},
			"subject":           str, "description": str, "blocked_by": stringList("For set_dependencies."),
			"write_scopes": stringList("For edit."), "owner": map[string]any{"type": "string", "description": "For reassign (main agent only)."}})},
}

// The tools a helper uses to talk to the rest of its team.
var memberTools = []llm.Tool{
	{Name: "list_agents", Description: "List the other members of this team.", Parameters: object([]string{}, map[string]any{})},
	{Name: agentSendTool.Name, Description: "Send a message to \"main\" or to another running team member.", Parameters: agentSendTool.Parameters},
}

func isTeamTool(name string) bool {
	return strings.HasPrefix(name, "team_task_") || name == "list_agents"
}

type taskArgs struct {
	ID          string   `json:"task_id"`
	Revision    int      `json:"expected_revision"`
	Action      string   `json:"action"`
	Subject     *string  `json:"subject"`
	Description *string  `json:"description"`
	BlockedBy   []string `json:"blocked_by"`
	WriteScopes []string `json:"write_scopes"`
	Owner       string   `json:"owner"`
}

// teamTool runs a team tool for one member of root's team. Callers hold mu.
func (a *App) teamTool(root *session, member, memberID, tool, raw string) (string, error) {
	if !teamEnabled(root) {
		return "", errors.New("Agent Teams is off for this session")
	}
	if tool == "list_agents" {
		out := []string{mainAgent}
		for id, x := range root.agents {
			state := "running"
			select {
			case <-x.done:
				state = "finished"
			default:
			}
			out = append(out, id+" ("+state+")")
		}
		slices.Sort(out[1:])
		return strings.Join(out, "\n"), nil
	}
	tasks := board(root)
	if tool == "team_task_list" {
		visible := slices.DeleteFunc(tasks, func(t teamTask) bool { return t.Status == "deleted" })
		data, err := json.Marshal(visible)
		return string(data), err
	}
	var in taskArgs
	if err := json.Unmarshal([]byte(raw), &in); err != nil {
		return "", err
	}
	for _, p := range []*string{in.Subject, in.Description} {
		if p != nil && len(*p) > maxNote {
			return "", errors.New("the text is too long")
		}
	}
	var t teamTask
	switch tool {
	case "team_task_create":
		if in.Subject == nil || strings.TrimSpace(*in.Subject) == "" || in.Description == nil {
			return "", errors.New("subject and description are required")
		}
		if len(tasks) >= maxTeamTasks {
			return "", errors.New("the task board is full")
		}
		t = teamTask{ID: strconv.Itoa(len(tasks) + 1), Subject: *in.Subject, Description: *in.Description,
			Status: "pending", BlockedBy: in.BlockedBy, WriteScopes: in.WriteScopes}
	case "team_task_update":
		i := slices.IndexFunc(tasks, func(x teamTask) bool { return x.ID == in.ID && x.Status != "deleted" })
		if i < 0 {
			return "", errors.New("no task " + in.ID)
		}
		t = tasks[i]
		if t.Revision != in.Revision {
			return "", fmt.Errorf("task %s is at revision %d; read it again", t.ID, t.Revision)
		}
		mine := t.OwnerID == memberID
		if t.OwnerID != "" && !mine && member != mainAgent {
			return "", fmt.Errorf("task %s belongs to %s", t.ID, t.OwnerName)
		}
		switch in.Action {
		case "claim":
			if t.Status != "pending" || !t.Ready || t.OwnerID != "" && !mine {
				return "", errors.New("the task is not free to claim: it is owned, not pending, or blocked")
			}
			t.Status, t.OwnerID, t.OwnerName = "in_progress", memberID, member
		case "release":
			t.Status, t.OwnerID, t.OwnerName = "pending", "", ""
		case "complete":
			if t.Status != "in_progress" {
				return "", errors.New("claim the task before completing it")
			}
			t.Status = "completed"
		case "reopen":
			t.Status, t.OwnerID, t.OwnerName = "pending", "", ""
		case "edit":
			if in.Subject != nil {
				t.Subject = *in.Subject
			}
			if in.Description != nil {
				t.Description = *in.Description
			}
			if in.WriteScopes != nil {
				t.WriteScopes = in.WriteScopes
			}
		case "set_dependencies":
			t.BlockedBy = in.BlockedBy
		case "reassign":
			if member != mainAgent {
				return "", errors.New("only the main agent can reassign tasks")
			}
			switch x := root.agents[in.Owner]; {
			case in.Owner == "":
				t.OwnerID, t.OwnerName = "", ""
			case in.Owner == mainAgent:
				t.OwnerID, t.OwnerName = root.ID, mainAgent
			case x != nil:
				t.OwnerID, t.OwnerName = in.Owner, in.Owner
			default:
				return "", errors.New("no member named " + in.Owner)
			}
		case "delete":
			t.Status = "deleted"
		default:
			return "", errors.New("unknown action " + in.Action)
		}
	default:
		return "", errors.New("unknown tool " + tool)
	}
	if err := checkBlockers(tasks, t); err != nil {
		return "", err
	}
	t.Revision++
	if t.BlockedBy == nil {
		t.BlockedBy = []string{}
	}
	if t.WriteScopes == nil {
		t.WriteScopes = []string{}
	}
	a.append(root, "team/task", M{"task": t})
	return fmt.Sprintf("task %s is %s (revision %d)", t.ID, t.Status, t.Revision), nil
}

// checkBlockers rejects unknown blockers and dependency cycles.
func checkBlockers(tasks []teamTask, t teamTask) error {
	edges := map[string][]string{}
	for _, x := range tasks {
		edges[x.ID] = x.BlockedBy
	}
	for _, id := range t.BlockedBy {
		if _, ok := edges[id]; !ok {
			return errors.New("there is no task " + id + " to depend on")
		}
	}
	edges[t.ID] = t.BlockedBy
	seen := map[string]bool{}
	next := slices.Clone(t.BlockedBy)
	for len(next) > 0 {
		id := next[len(next)-1]
		next = next[:len(next)-1]
		if id == t.ID {
			return errors.New("these dependencies form a cycle")
		}
		if !seen[id] {
			seen[id] = true
			next = append(next, edges[id]...)
		}
	}
	return nil
}

// teamMessage hands a member's message to the main agent or to a running helper.
// Callers hold mu.
func (a *App) teamMessage(root *session, from, to, text string) (string, error) {
	if strings.TrimSpace(text) == "" || len(text) > maxNote {
		return "", errors.New("a message of reasonable length is required")
	}
	if to == mainAgent {
		if len(root.queue["next-step"]) >= 16 {
			return "", errors.New("the main agent has too many unread messages")
		}
		a.splice(root, "next-step", []M{{"role": "user", "id": UUID(), "source": M{"kind": "user"},
			"content": []M{{"type": "text", "text": "Message from team member " + from + " (not from the user): " + text}}}}, 0)
		return "Sent to main", nil
	}
	x := root.agents[to]
	if x == nil {
		return "", errors.New("no member named " + to)
	}
	select {
	case <-x.done:
		return "", errors.New(to + " has already finished")
	default:
	}
	select {
	case x.inbox <- from + ": " + text:
		return "Sent to " + to, nil
	default:
		return "", errors.New(to + " has too many unread messages")
	}
}

// setTeam answers the UI's "Use Agent Teams" switch.
func (a *App) setTeam(raw json.RawMessage) (any, error) {
	var in struct {
		SessionID string `json:"sessionId"`
		AgentID   string `json:"agentId"`
		Enabled   bool   `json:"enabled"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	id := in.SessionID
	if id == "" {
		id = in.AgentID
	}
	s, err := a.find(id)
	if err != nil {
		return nil, err
	}
	if s.ParentID != "" {
		return nil, errors.New("change Team mode from the main session")
	}
	if teamEnabled(s) != in.Enabled {
		a.append(s, "team/mode", M{"enabled": in.Enabled})
	}
	return nil, nil
}
