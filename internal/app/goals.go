package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"deepgo/internal/llm"
	"deepgo/internal/tools"
)

const maxGoalRounds = 20

// Goal is work the agent keeps returning to until it is done.
type Goal struct {
	Objective string `json:"objective"`
	Status    string `json:"status"` // active, paused, complete, blocked
	Rounds    int    `json:"rounds"`
	ID        string `json:"id"`
	Revision  int    `json:"revision"`
	Created   int64  `json:"createdAt"`
	Updated   int64  `json:"updatedAt"`
}

var goalTools = []llm.Tool{
	{Name: "create_goal", Description: "Set a goal you keep working on over several turns. Only when the user asks for that.",
		Parameters: map[string]any{"type": "object", "required": []string{"objective"}, "properties": map[string]any{"objective": map[string]any{"type": "string"}}}},
	{Name: "get_goal", Description: "Read the current goal.", Parameters: map[string]any{"type": "object", "properties": map[string]any{}}},
	{Name: "update_goal", Description: "Mark the goal complete once verified, or blocked when you cannot go on.",
		Parameters: map[string]any{"type": "object", "required": []string{"status"}, "properties": map[string]any{
			"status": map[string]any{"type": "string", "enum": []string{"complete", "blocked"}}}}},
}

var exitPlanTool = llm.Tool{Name: "exit_plan_mode", Description: "Show your finished plan to the user and ask to start carrying it out.",
	Parameters: map[string]any{"type": "object", "required": []string{"plan"}, "properties": map[string]any{
		"plan": map[string]any{"type": "string", "description": "The plan in Markdown."}}}}

func (a *App) setGoal(id string, g *Goal) {
	if a.saved.Goals == nil {
		a.saved.Goals = map[string]*Goal{}
	}
	if g == nil {
		delete(a.saved.Goals, id)
	} else {
		if g.ID == "" {
			g.ID, g.Revision, g.Created, g.Updated = UUID(), 1, now(), now()
		}
		a.saved.Goals[id] = g
	}
	a.save()
	if s := a.sessions[id]; s != nil {
		a.noteGoal(s)
	}
}

// goalTool is called with mu held.
func (a *App) goalTool(s *session, name, raw string) (string, error) {
	var in struct{ Objective, Status string }
	if err := json.Unmarshal([]byte(raw), &in); err != nil {
		return "", err
	}
	g := a.saved.Goals[s.ID]
	switch name {
	case "create_goal":
		if strings.TrimSpace(in.Objective) == "" {
			return "", errors.New("an objective is required")
		}
		if g != nil && g.Status == "active" {
			return "", errors.New("there is already an active goal")
		}
		a.setGoal(s.ID, &Goal{Objective: in.Objective, Status: "active"})
		return "Goal set.", nil
	case "update_goal":
		if g == nil || (in.Status != "complete" && in.Status != "blocked") {
			return "", errors.New("there is no goal to update, or the status is unknown")
		}
		g.Status = in.Status
		a.touchGoal(s, g)
		return "Goal marked " + in.Status + ".", nil
	}
	if g == nil {
		return "No goal is set.", nil
	}
	return fmt.Sprintf("Goal (%s, round %d of %d): %s", g.Status, g.Rounds, maxGoalRounds, g.Objective), nil
}

// continueGoal queues another turn while a goal is active. Callers hold mu.
func (a *App) continueGoal(s *session, reason M) {
	g := a.saved.Goals[s.ID]
	if g == nil || g.Status != "active" || len(s.queue["next-turn"]) > 0 {
		return
	}
	// A stopped or failed turn must not restart by itself.
	if reason["kind"] != "completed" || g.Rounds >= maxGoalRounds {
		g.Status = "paused"
		a.touchGoal(s, g)
		return
	}
	g.Rounds++
	a.save()
	a.publishProjections(s)
	a.splice(s, "next-turn", []M{{"role": "user", "id": UUID(), "source": M{"kind": "goal"},
		"content": []M{{"type": "text", "text": "Continue working toward the goal: " + g.Objective +
			"\nWhen it is done and verified, call update_goal with complete; if you cannot go on, with blocked."}}}}, 0)
}

func (a *App) setMode(s *session, preset string) {
	a.append(s, "permission/preset", M{"preset": preset})
	a.append(s, "sandbox/mode", M{"mode": preset})
}

// startPlan makes the session read-only until the plan is approved.
func (a *App) startPlan(s *session) {
	if a.saved.Plans == nil {
		a.saved.Plans = map[string]string{}
	}
	if _, ok := a.saved.Plans[s.ID]; !ok {
		a.saved.Plans[s.ID] = mode(s)
		a.save()
	}
	a.setMode(s, tools.ReadOnly)
}

func (a *App) endPlan(s *session) {
	if previous, ok := a.saved.Plans[s.ID]; ok {
		delete(a.saved.Plans, s.ID)
		a.save()
		a.setMode(s, previous)
	}
}

// exitPlan asks the user to approve a plan. It is called without mu.
func (a *App) exitPlan(ctx context.Context, s *session, raw string) (string, error) {
	var in struct{ Plan string }
	if err := json.Unmarshal([]byte(raw), &in); err != nil || strings.TrimSpace(in.Plan) == "" {
		return "", errors.New("a plan is required")
	}
	const approve = "Approve and start"
	ask, _ := json.Marshal(M{"questions": []M{{"id": "plan", "header": "Plan", "question": in.Plan,
		"options": []M{{"label": approve}, {"label": "Keep planning"}}}}})
	answer, err := a.askUser(ctx, s, string(ask))
	if err != nil {
		return "", err
	}
	var got struct {
		Answers []struct {
			Selected []string
			Custom   string
		}
	}
	json.Unmarshal([]byte(answer), &got)
	if len(got.Answers) == 0 || !slices.Contains(got.Answers[0].Selected, approve) {
		if len(got.Answers) > 0 && got.Answers[0].Custom != "" {
			return "The user wants changes: " + got.Answers[0].Custom, nil
		}
		return "The user did not approve the plan. Stay in plan mode.", nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.endPlan(s)
	return "Approved. Plan mode is off; carry out the plan.", nil
}
