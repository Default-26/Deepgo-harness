package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"deepgo/internal/llm"
)

const maxSchedules = 20

// Schedule is a message sent to a session later, while DeepGo is running.
type Schedule struct {
	ID      string `json:"id"`
	Session string `json:"sessionId"`
	Prompt  string `json:"prompt"`
	Every   int    `json:"everyMinutes,omitempty"` // 0: once
	Next    int64  `json:"next"`                   // Unix milliseconds
}

var scheduleTools = []llm.Tool{
	{Name: "schedule_create", Description: "Send yourself a prompt later or repeatedly in this conversation. Runs only while DeepGo is open.",
		Parameters: map[string]any{"type": "object", "required": []string{"prompt", "in_minutes"}, "properties": map[string]any{
			"prompt":        map[string]any{"type": "string"},
			"in_minutes":    map[string]any{"type": "number", "description": "Delay before the first run."},
			"every_minutes": map[string]any{"type": "number", "description": "Repeat interval, at least 5. Omit to run once."}}}},
	{Name: "schedule_list", Description: "List the scheduled prompts of this conversation.", Parameters: map[string]any{"type": "object", "properties": map[string]any{}}},
	{Name: "schedule_delete", Description: "Delete a scheduled prompt.", Parameters: map[string]any{"type": "object", "required": []string{"id"},
		"properties": map[string]any{"id": map[string]any{"type": "string"}}}},
}

func isScheduleTool(name string) bool { return strings.HasPrefix(name, "schedule_") }

// scheduleTool is called without mu.
func (a *App) scheduleTool(ctx context.Context, s *session, name, raw string, approve func(context.Context, string, string) (bool, error)) (string, error) {
	var in struct {
		Prompt string  `json:"prompt"`
		In     float64 `json:"in_minutes"`
		Every  float64 `json:"every_minutes"`
		ID     string  `json:"id"`
	}
	if err := json.Unmarshal([]byte(raw), &in); err != nil {
		return "", err
	}
	if name == "schedule_create" {
		if strings.TrimSpace(in.Prompt) == "" || in.In < 0 || in.In > 525600 || (in.Every != 0 && (in.Every < 5 || in.Every > 525600)) {
			return "", errors.New("give a prompt, in_minutes, and every_minutes of at least 5 or none")
		}
		// It will run unattended, so the user agrees first.
		if approve != nil {
			ok, err := approve(ctx, "schedule a prompt", fmt.Sprintf("in %v min, every %v min: %s", in.In, in.Every, clip(in.Prompt, 1000)))
			if err != nil {
				return "", err
			}
			if !ok {
				return "", errors.New("the user rejected this operation")
			}
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	switch name {
	case "schedule_create":
		if len(a.saved.Schedules) >= maxSchedules {
			return "", errors.New("there are too many schedules; delete one")
		}
		x := &Schedule{ID: "sch-" + UUID()[:8], Session: s.ID, Prompt: in.Prompt, Every: int(in.Every),
			Next: now() + int64(in.In*float64(time.Minute/time.Millisecond))}
		a.saved.Schedules = append(a.saved.Schedules, x)
		a.save()
		return "Scheduled " + x.ID, nil
	case "schedule_delete":
		n := len(a.saved.Schedules)
		a.saved.Schedules = slices.DeleteFunc(a.saved.Schedules, func(x *Schedule) bool { return x.ID == in.ID && x.Session == s.ID })
		if len(a.saved.Schedules) == n {
			return "", errors.New("no schedule " + in.ID)
		}
		a.save()
		return "Deleted " + in.ID, nil
	}
	var b strings.Builder
	for _, x := range a.saved.Schedules {
		if x.Session == s.ID {
			fmt.Fprintf(&b, "%s: next %s, every %d min: %s\n", x.ID, time.UnixMilli(x.Next).Format(time.DateTime), x.Every, x.Prompt)
		}
	}
	if b.Len() == 0 {
		return "Nothing is scheduled.", nil
	}
	return b.String(), nil
}

// runDue sends the prompts whose time has come. Callers hold mu.
func (a *App) runDue(at int64) {
	changed := false
	a.saved.Schedules = slices.DeleteFunc(a.saved.Schedules, func(x *Schedule) bool {
		if x.Next > at {
			return false
		}
		changed = true
		s := a.sessions[x.Session]
		if s == nil || slices.Contains(a.saved.Archived, x.Session) {
			return true
		}
		// Runs missed while closed, or behind a busy turn, are not piled up.
		if len(s.queue["next-turn"]) == 0 {
			a.splice(s, "next-turn", []M{{"role": "user", "id": UUID(), "source": M{"kind": "user"},
				"content": []M{{"type": "text", "text": "Scheduled task: " + x.Prompt}}}}, 0)
			a.start(s)
		}
		if x.Every == 0 {
			return true
		}
		x.Next = at + int64(x.Every)*60_000
		return false
	})
	if changed {
		a.save()
	}
}

func (a *App) scheduler(stop <-chan struct{}) {
	tick := time.NewTicker(15 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-stop:
			return
		case <-tick.C:
			a.mu.Lock()
			if !a.closed {
				a.runDue(now())
			}
			a.mu.Unlock()
		}
	}
}
