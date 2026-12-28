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
	Timing
	ID      string `json:"id"`
	Title   string `json:"title,omitempty"`
	Prompt  string `json:"prompt"`
	Target  string `json:"target,omitempty"` // session, new_once or new
	Session string `json:"sessionId,omitempty"`
	Cwd     string `json:"cwd,omitempty"`
	Next    int64  `json:"next"` // Unix milliseconds
	Paused  bool   `json:"paused,omitempty"`
	Ended   bool   `json:"ended,omitempty"`
	Created int64  `json:"createdAt,omitempty"`
	Updated int64  `json:"updatedAt,omitempty"`
	// Deliveries are the latest runs, oldest first.
	Deliveries []Delivery `json:"deliveries,omitempty"`
	Pruned     bool       `json:"pruned,omitempty"`
	OldEvery   int        `json:"everyMinutes,omitempty"` // earlier format
}

type Delivery struct {
	ScheduledAt string `json:"scheduledAt"`
	DeliveredAt string `json:"deliveredAt"`
	MessageID   string `json:"messageId"`
	Session     string `json:"targetSessionId"`
	Prompt      string `json:"prompt,omitempty"`
}

const (
	keptDeliveries     = 50
	newSessionInterval = 300 // seconds between runs that each open a session
)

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
		x := &Schedule{ID: "sch-" + UUID()[:8], Target: "session", Session: s.ID, Prompt: in.Prompt, Title: clip(in.Prompt, 60),
			Next: now() + int64(in.In*float64(time.Minute/time.Millisecond)), Created: now(), Updated: now()}
		if in.Every > 0 {
			x.Timing = Timing{Kind: "every", EverySeconds: int64(in.Every * 60)}
		} else {
			x.Timing = Timing{Kind: "after", AfterSeconds: int64(in.In * 60)}
		}
		a.saved.Schedules = append(a.saved.Schedules, x)
		a.changedSchedules()
		return "Scheduled " + x.ID, nil
	case "schedule_delete":
		n := len(a.saved.Schedules)
		a.saved.Schedules = slices.DeleteFunc(a.saved.Schedules, func(x *Schedule) bool { return x.ID == in.ID && x.Session == s.ID })
		if len(a.saved.Schedules) == n {
			return "", errors.New("no schedule " + in.ID)
		}
		a.changedSchedules()
		return "Deleted " + in.ID, nil
	}
	var b strings.Builder
	for _, x := range a.saved.Schedules {
		if x.Session == s.ID && !x.Ended {
			state := "next " + time.UnixMilli(x.Next).Format(time.DateTime)
			if x.Paused {
				state = "paused"
			}
			fmt.Fprintf(&b, "%s: %s, %s: %s\n", x.ID, x.Kind, state, x.Prompt)
		}
	}
	if b.Len() == 0 {
		return "Nothing is scheduled.", nil
	}
	return b.String(), nil
}

func (a *App) changedSchedules() {
	a.save()
	a.publish("$events", "", M{"type": "emit", "event": "schedule/changed", "args": []any{}})
}

// upgrade fills in what schedules saved by an earlier version lack.
func (x *Schedule) upgrade() {
	if x.Kind != "" {
		return
	}
	x.Target, x.Title = "session", clip(x.Prompt, 60)
	x.Kind, x.AfterSeconds = "after", 60
	if x.OldEvery > 0 {
		x.Timing, x.OldEvery = Timing{Kind: "every", EverySeconds: int64(x.OldEvery) * 60}, 0
	}
}

func rfc(ms int64) string { return time.UnixMilli(ms).UTC().Format("2006-01-02T15:04:05.000Z") }

// deliver sends the prompt once. It reports false when the session is busy and
// the run should be tried again. Callers hold mu.
func (a *App) deliver(x *Schedule, due int64) bool {
	var s *session
	if x.Target != "new" && x.Session != "" {
		s = a.sessions[x.Session]
		if s == nil || slices.Contains(a.saved.Archived, x.Session) {
			x.Ended = true
			return true
		}
		if len(s.queue["next-turn"]) > 0 {
			return false
		}
	} else {
		out, err := a.create(params{Cwd: x.Cwd})
		if err != nil {
			x.Ended = true
			return true
		}
		id, _ := out.(M)["sessionId"].(string)
		if s = a.sessions[id]; s == nil {
			x.Ended = true
			return true
		}
		if x.Target == "new_once" {
			x.Session = s.ID
		}
	}
	id := UUID()
	a.splice(s, "next-turn", []M{{"role": "user", "id": id, "source": M{"kind": "user"},
		"content": []M{{"type": "text", "text": "Scheduled task: " + x.Prompt}}}}, 0)
	a.start(s)
	x.Deliveries = append(x.Deliveries, Delivery{ScheduledAt: rfc(due), DeliveredAt: rfc(now()), MessageID: id, Session: s.ID, Prompt: x.Prompt})
	if n := len(x.Deliveries) - keptDeliveries; n > 0 {
		x.Deliveries, x.Pruned = x.Deliveries[n:], true
	}
	return true
}

// runDue sends the prompts whose time has come. Callers hold mu.
func (a *App) runDue(at int64) {
	changed := false
	for _, x := range a.saved.Schedules {
		x.upgrade()
		if x.Ended || x.Paused || x.Next > at || !a.deliver(x, x.Next) {
			continue
		}
		changed = true
		// Runs missed while closed are not piled up.
		switch x.Kind {
		case "after", "at":
			x.Ended = true
		default:
			next, err := nextRun(x.Timing, time.UnixMilli(at))
			if err != nil {
				x.Ended = true
				continue
			}
			x.Next = next.UnixMilli()
		}
	}
	if changed {
		a.changedSchedules()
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
