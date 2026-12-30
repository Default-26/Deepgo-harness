package app

import (
	"context"
	"strings"

	"deepgo/internal/llm"
)

// Every helper is kept as a child session of the conversation that started it,
// so the Subagents panel can list it and open its log.

const originSubagent = "subagent"

// child records one helper. A nil child records nothing.
type child struct {
	a    *App
	s    *session
	step int
	seqs map[string]int // tool call id to the seq of its tool/call
}

// startChild opens the log for a helper. It is called without mu, and returns
// a context that the Stop button of the child's view cancels.
func (a *App) startChild(ctx context.Context, parentID, label, prompt string) (context.Context, *child) {
	a.mu.Lock()
	defer a.mu.Unlock()
	parent := a.sessions[parentID]
	if parent == nil || a.closed {
		return ctx, nil
	}
	s, err := a.newSession(header{ID: "session-" + UUID(), CreatedAt: now(), Cwd: parent.Cwd,
		ParentID: parent.ID, Label: label})
	if err != nil {
		return ctx, nil
	}
	ctx, s.cancel = context.WithCancel(ctx)
	s.running = true
	a.append(s, "permission/preset", M{"preset": mode(parent)})
	a.append(s, "subagent/descriptor", M{"version": 1, "mode": "one-shot", "label": label})
	a.emit("api-session/added", a.summary(s))
	a.append(parent, "subagent/catalog", M{"version": 1, "childId": s.ID, "childCreatedAt": s.CreatedAt,
		"mode": "one-shot", "label": label})
	a.emit("api-session/status", s.ID, true)
	a.append(s, "turn/start", M{"turn": 1})
	c := &child{a: a, s: s, seqs: map[string]int{}}
	c.open()
	c.user(prompt)
	a.append(s, "session/title", M{"title": label, "messageSeqs": []int{}, "source": M{"kind": "fallback"}})
	return ctx, c
}

func (c *child) open() {
	c.step++
	c.a.append(c.s, "step/start", M{"turn": 1, "step": c.step})
}

func (c *child) user(text string) {
	c.a.appendSurface(c.s, "user/message", M{"role": "user", "id": UUID(), "source": M{"kind": "user"},
		"content": []M{{"type": "text", "text": text}}})
}

// assistant records one model reply, opening a new step after the first.
func (c *child) assistant(step int, sel Selection, res llm.Result) {
	if c == nil {
		return
	}
	c.a.mu.Lock()
	defer c.a.mu.Unlock()
	for c.step < step {
		c.a.append(c.s, "step/end", M{"turn": 1, "step": c.step})
		c.open()
	}
	c.a.appendSurface(c.s, "assistant/message", M{"turn": 1, "step": c.step, "usage": res.Usage, "stream": []any{},
		"message": M{"role": "assistant", "id": UUID(), "content": res.Blocks,
			"source": M{"kind": "model", "provider": sel.Provider, "model": sel.Model}}})
}

func (c *child) calls(calls []llm.Block) {
	if c == nil {
		return
	}
	c.a.mu.Lock()
	defer c.a.mu.Unlock()
	for _, call := range calls {
		c.seqs[call.ID] = c.a.append(c.s, "tool/call", M{"turn": 1, "step": c.step, "callId": call.ID, "name": call.Name, "arguments": call.Arguments})
	}
}

func (c *child) results(results []llm.Message) {
	if c == nil {
		return
	}
	c.a.mu.Lock()
	defer c.a.mu.Unlock()
	for _, m := range results {
		var text []string
		for _, b := range m.Blocks {
			text = append(text, b.Text)
		}
		c.a.appendResult(c.s, 1, c.step, m.ToolCallID, c.seqs[m.ToolCallID], strings.Join(text, "\n"), m.IsError)
	}
}

func (c *child) mail(mail []llm.Message) {
	if c == nil {
		return
	}
	c.a.mu.Lock()
	defer c.a.mu.Unlock()
	for _, m := range mail {
		c.user(m.Blocks[0].Text)
	}
}

// finish closes the child's turn. ctx is the one startChild returned.
func (c *child) finish(ctx context.Context, err error) {
	if c == nil {
		return
	}
	c.a.mu.Lock()
	defer c.a.mu.Unlock()
	reason := M{"kind": "completed"}
	switch {
	case ctx.Err() != nil:
		reason = M{"kind": "aborted", "reason": M{"kind": "user"}}
	case err != nil:
		reason = M{"kind": "error", "error": M{"code": "SUBAGENT_ERROR", "message": err.Error()}}
	}
	c.s.cancel()
	c.s.running = false
	c.a.append(c.s, "step/end", M{"turn": 1, "step": c.step})
	c.a.append(c.s, "turn/end", M{"turn": 1, "reason": reason})
	c.a.emit("api-session/status", c.s.ID, false)
	c.a.publishStatus(c.s)
}

// childProjections are the values the Subagents panel reads from a session.
func (a *App) childProjections(s *session, p M) {
	catalog := []M{}
	var identity, timing any
	var since, ended, settled int64
	completed := false
	for _, e := range s.events {
		switch e.Type {
		case "subagent/catalog":
			// A fork copies these events but does not own the children.
			id, _ := e.Data["childId"].(string)
			if c := a.sessions[id]; c != nil && c.ParentID == s.ID {
				catalog = append(catalog, M{"id": id, "createdAt": e.Data["childCreatedAt"], "mode": e.Data["mode"], "label": e.Data["label"]})
			}
		case "subagent/descriptor":
			identity = M{"mode": e.Data["mode"], "label": e.Data["label"], "seq": e.Seq}
		case "turn/start":
			since, ended = e.Time, 0
		case "turn/end":
			if since != 0 {
				settled, ended, since = settled+e.Time-since, e.Time, 0
				reason, _ := e.Data["reason"].(M)
				completed = reason["kind"] == "completed"
			}
		}
	}
	if identity != nil {
		t := M{"settledMs": settled}
		if since != 0 {
			t["active"] = M{"since": since, "through": s.events[len(s.events)-1].Time}
		} else if ended != 0 {
			t["lastTurnCompleted"], t["lastTurnEndedAt"] = completed, ended
		}
		timing = t
	}
	p["subagentCatalog"], p["subagent"], p["subagentTiming"] = catalog, identity, timing
	if s.ParentID == "" {
		p["agentTeam"] = teamProjection(s)
	}
}
