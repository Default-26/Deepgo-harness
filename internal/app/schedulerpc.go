package app

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
)

const maxTasks = 100

type targetInput struct {
	Kind      string `json:"kind"`
	SessionID string `json:"sessionId"`
	Create    struct {
		WorkspaceID string `json:"workspaceId"`
		Cwd         string `json:"cwd"`
	} `json:"create"`
}

type taskPatch struct {
	Title  *string      `json:"title"`
	Prompt *string      `json:"prompt"`
	Timing *timingInput `json:"timing"`
	Target *targetInput `json:"target"`
	Active *bool        `json:"active"`
}

func (a *App) entry(x *Schedule) M {
	x.upgrade()
	var m M
	convert(x.Timing, &m)
	m["id"], m["title"], m["prompt"], m["scheduledAt"] = x.ID, x.Title, x.Prompt, rfc(x.Next)
	create := M{"cwd": x.Cwd}
	for _, w := range a.saved.Workspaces {
		if w.Path == x.Cwd {
			create = M{"workspaceId": w.ID}
		}
	}
	switch x.Target {
	case "new":
		m["target"] = M{"kind": "new", "create": create}
	case "new_once":
		// The page expects an id even before the first run opens the session.
		id := x.Session
		if id == "" {
			id = "pending-" + x.ID
		}
		m["target"] = M{"kind": "new_once", "sessionId": id, "create": create}
	default:
		m["target"] = M{"kind": "session", "sessionId": x.Session}
	}
	involved := []string{}
	if x.Session != "" {
		involved = append(involved, x.Session)
	}
	for _, d := range x.Deliveries {
		if !slices.Contains(involved, d.Session) {
			involved = append(involved, d.Session)
		}
	}
	m["involvedSessionIds"] = involved
	switch {
	case x.Ended:
		m["status"] = "ended"
	case x.Paused:
		m["status"] = "paused"
	default:
		m["status"] = "active"
	}
	if x.Created != 0 {
		m["createdAt"], m["updatedAt"] = rfc(x.Created), rfc(x.Updated)
	}
	if n := len(x.Deliveries); n > 0 {
		d := x.Deliveries[n-1]
		m["lastDelivery"] = M{"scheduledAt": d.ScheduledAt, "deliveredAt": d.DeliveredAt, "messageId": d.MessageID, "targetSessionId": d.Session}
	}
	return m
}

// retarget applies where a task's runs go.
func (a *App) retarget(x *Schedule, in targetInput) error {
	switch in.Kind {
	case "session":
		if _, err := a.find(in.SessionID); err != nil {
			return err
		}
		x.Target, x.Session = "session", in.SessionID
		return nil
	case "new", "new_once":
		if in.Kind == "new_once" && x.Target == "new_once" && x.Session != "" && in.Create.WorkspaceID == "" && in.Create.Cwd == "" {
			return nil
		}
		cwd := in.Create.Cwd
		if in.Create.WorkspaceID != "" {
			w, err := a.workspace(in.Create.WorkspaceID)
			if err != nil {
				return err
			}
			cwd = w.Path
		}
		if cwd == "" && len(a.saved.Workspaces) > 0 {
			cwd = a.saved.Workspaces[0].Path
		}
		x.Target, x.Session, x.Cwd = in.Kind, "", cwd
		return nil
	}
	return errors.New("unknown schedule target")
}

func (a *App) retime(x *Schedule, in timingInput) error {
	t, next, err := parseTiming(in, time.Now())
	if err != nil {
		return err
	}
	x.Timing, x.Next, x.Ended = t, next.UnixMilli(), false
	return nil
}

func checkTask(x *Schedule) error {
	if strings.TrimSpace(x.Title) == "" || len(x.Title) > 500 || strings.TrimSpace(x.Prompt) == "" || len(x.Prompt) > 100_000 {
		return errors.New("a title and a prompt are required")
	}
	often := x.Kind == "every" && x.EverySeconds < newSessionInterval
	if x.Kind == "rrule" || x.Kind == "cron" {
		first := time.UnixMilli(x.Next)
		second, err := nextRun(x.Timing, first)
		often = err == nil && second.Sub(first) < newSessionInterval*time.Second
	}
	if x.Target == "new" && often {
		return errors.New("tasks that open a new session each time run at most every 5 minutes")
	}
	return nil
}

// scheduleCall serves the Automation tasks page. Callers hold mu.
func (a *App) scheduleCall(method string, raw json.RawMessage) (any, error) {
	var in struct {
		Request struct {
			ID                string       `json:"id"`
			Action            string       `json:"action"`
			Title             string       `json:"title"`
			Prompt            string       `json:"prompt"`
			Timing            *timingInput `json:"timing"`
			Target            *targetInput `json:"target"`
			Patch             taskPatch    `json:"patch"`
			ExpectedUpdatedAt *string      `json:"expectedUpdatedAt"`
			Limit             int          `json:"limit"`
			Offset            int          `json:"offset"`
			Before            string       `json:"before"`
			Active            *bool        `json:"active"`
		} `json:"request"`
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &in); err != nil {
			return nil, err
		}
	}
	r := in.Request
	i := slices.IndexFunc(a.saved.Schedules, func(x *Schedule) bool { return x.ID == r.ID })
	missing := M{"id": r.ID, "code": "schedule_not_found"}
	switch method {
	case "schedule/deliveryLimits":
		return M{"newSessionIntervalSeconds": newSessionInterval}, nil
	case "schedule/catalog":
		out := []M{}
		for _, x := range a.saved.Schedules {
			out = append(out, a.entry(x))
		}
		return out, nil
	case "schedule/list":
		all := []M{}
		for _, x := range a.saved.Schedules {
			if r.Active == nil || *r.Active == !(x.Paused || x.Ended) {
				all = append(all, a.entry(x))
			}
		}
		limit := r.Limit
		if limit <= 0 || limit > maxTasks {
			limit = maxTasks
		}
		from := min(max(r.Offset, 0), len(all))
		items := all[from:min(from+limit, len(all))]
		return M{"items": items, "shown": len(items), "total": len(all), "limit": limit, "offset": from}, nil
	case "schedule/create":
		if len(a.saved.Schedules) >= maxTasks {
			return nil, errors.New("there are too many tasks; delete one")
		}
		if r.Timing == nil {
			return nil, errors.New("a time is required")
		}
		x := &Schedule{ID: "sch-" + UUID()[:8], Title: r.Title, Prompt: r.Prompt, Created: now(), Updated: now()}
		target := targetInput{Kind: "new"}
		if r.Target != nil {
			target = *r.Target
		}
		if err := a.retarget(x, target); err != nil {
			return nil, err
		}
		if err := a.retime(x, *r.Timing); err != nil {
			return nil, err
		}
		if err := checkTask(x); err != nil {
			return nil, err
		}
		a.saved.Schedules = append(a.saved.Schedules, x)
		a.changedSchedules()
		return a.entry(x), nil
	case "schedule/view":
		if i < 0 {
			return missing, nil
		}
		return a.entry(a.saved.Schedules[i]), nil
	case "schedule/deleteInactive":
		n := len(a.saved.Schedules)
		a.saved.Schedules = slices.DeleteFunc(a.saved.Schedules, func(x *Schedule) bool { return x.Ended })
		a.changedSchedules()
		return M{"deleted": n - len(a.saved.Schedules)}, nil
	case "schedule/history":
		if i < 0 {
			return missing, nil
		}
		x := a.saved.Schedules[i]
		records := slices.Clone(x.Deliveries)
		slices.Reverse(records) // newest first
		if r.Before != "" {
			at := slices.IndexFunc(records, func(d Delivery) bool { return d.MessageID == r.Before })
			if at < 0 {
				return M{"id": r.ID, "code": "delivery_cursor_not_found"}, nil
			}
			records = records[at+1:]
		}
		out := M{"id": r.ID, "earlierRecordsUnavailable": false, "earlierRecordsPruned": x.Pruned,
			"retention": M{"days": 3650, "records": keptDeliveries}}
		if limit := max(r.Limit, 1); len(records) > limit {
			records = records[:limit]
			out["nextBefore"] = records[limit-1].MessageID
		}
		out["records"] = append([]Delivery{}, records...)
		return out, nil
	case "schedule/run":
		if i < 0 {
			return missing, nil
		}
		x := a.saved.Schedules[i]
		x.upgrade()
		if !a.deliver(x, now()) {
			return M{"id": r.ID, "code": "schedule_execution_pending"}, nil
		}
		a.changedSchedules()
		return a.entry(x), nil
	case "schedule/edit":
		if i < 0 {
			return missing, nil
		}
		x := a.saved.Schedules[i]
		x.upgrade()
		if r.ExpectedUpdatedAt != nil && *r.ExpectedUpdatedAt != rfc(x.Updated) {
			return M{"id": r.ID, "code": "schedule_conflict"}, nil
		}
		if r.Action == "delete" {
			a.saved.Schedules = slices.Delete(a.saved.Schedules, i, i+1)
			a.changedSchedules()
			return M{"id": r.ID, "deleted": true}, nil
		}
		next := *x // a refused edit changes nothing
		p := r.Patch
		if p.Title != nil {
			next.Title = *p.Title
		}
		if p.Prompt != nil {
			next.Prompt = *p.Prompt
		}
		if p.Target != nil {
			if err := a.retarget(&next, *p.Target); err != nil {
				return nil, err
			}
		}
		if p.Timing != nil {
			if err := a.retime(&next, *p.Timing); err != nil {
				return nil, err
			}
		}
		if p.Active != nil {
			next.Paused = !*p.Active
			if *p.Active && next.Kind != "after" && next.Kind != "at" {
				t, err := nextRun(next.Timing, time.Now())
				if err != nil {
					return nil, err
				}
				next.Next, next.Ended = t.UnixMilli(), false
			}
		}
		if err := checkTask(&next); err != nil {
			return nil, err
		}
		next.Updated = max(now(), x.Updated+1)
		*x = next
		a.changedSchedules()
		return a.entry(x), nil
	}
	return nil, ErrUnsupported
}
