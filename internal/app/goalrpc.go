package app

import (
	"encoding/json"
	"errors"
	"strings"
)

// goalSnapshot is the shape the goal bar above the message box reads.
func goalSnapshot(g *Goal) M {
	m := M{"id": g.ID, "revision": g.Revision, "objective": g.Objective, "phase": g.Status, "maxGoalRounds": maxGoalRounds}
	if g.Status == "blocked" {
		m["blockedReason"] = M{"code": "blocked", "message": "The agent could not go on."}
	}
	return m
}

func goalProjection(g *Goal) any {
	if g == nil {
		return nil
	}
	return M{"goal": goalSnapshot(g), "roundsStarted": g.Rounds, "createdAt": g.Created, "updatedAt": g.Updated}
}

func goalView(g *Goal) M {
	m := goalSnapshot(g)
	m["roundsStarted"], m["createdAt"], m["updatedAt"] = g.Rounds, g.Created, g.Updated
	m["activation"] = "disarmed"
	if g.Status == "active" {
		m["activation"] = "armed"
	}
	return m
}

// touchGoal records a change and shows it. Callers hold mu.
func (a *App) touchGoal(s *session, g *Goal) {
	g.Revision++
	g.Updated = now()
	a.save()
	a.noteGoal(s)
}

// noteGoal logs a goal change. The window takes a new projection value only
// with a later event number, so a change needs an event of its own.
func (a *App) noteGoal(s *session) {
	a.append(s, "goal/change", M{"goal": goalProjection(a.saved.Goals[s.ID])})
}

// goalCall serves the goal bar's buttons. Callers hold mu.
func (a *App) goalCall(method string, raw json.RawMessage) (any, error) {
	var in struct {
		AgentID   string `json:"agentId"`
		SessionID string `json:"sessionId"`
		Ref       struct {
			ID       string `json:"id"`
			Revision int    `json:"revision"`
		} `json:"ref"`
		Request struct {
			Objective string `json:"objective"`
		} `json:"request"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, err
	}
	id := in.AgentID
	if id == "" {
		id = in.SessionID
	}
	s, err := a.find(id)
	if err != nil {
		return nil, err
	}
	g := a.saved.Goals[s.ID]
	if method == "goals/get" {
		if g == nil {
			return nil, nil
		}
		return goalView(g), nil
	}
	if g == nil || g.ID != in.Ref.ID || g.Revision != in.Ref.Revision {
		return nil, errors.New("the goal has changed; try again")
	}
	switch method {
	case "goals/edit":
		if strings.TrimSpace(in.Request.Objective) == "" {
			return nil, errors.New("an objective is required")
		}
		g.Objective = in.Request.Objective
	case "goals/pause":
		g.Status = "paused"
	case "goals/resume":
		g.Status, g.Rounds = "active", 0
		a.touchGoal(s, g)
		if !s.running {
			a.continueGoal(s, M{"kind": "completed"})
			a.start(s)
		}
		return goalView(g), nil
	case "goals/clear":
		a.setGoal(s.ID, nil)
		return M{"id": g.ID, "revision": g.Revision + 1}, nil
	default:
		return nil, ErrUnsupported
	}
	a.touchGoal(s, g)
	return goalView(g), nil
}
