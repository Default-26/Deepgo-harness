package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"deepgo/internal/llm"
)

const maxAgents = 4

// background is a helper agent that runs beside the conversation.
type background struct {
	cancel context.CancelFunc
	done   chan struct{}
	out    string // set before done closes
	err    error
}

var agentOutputTool = llm.Tool{Name: "agent_output", Description: "Get the report of a background helper agent.",
	Parameters: map[string]any{"type": "object", "required": []string{"agent_id"}, "properties": map[string]any{
		"agent_id": map[string]any{"type": "string"},
		"wait_ms":  map[string]any{"type": "number", "description": "Wait up to this long for it to finish (at most 10 minutes)."}}}}

var agentStopTool = llm.Tool{Name: "agent_stop", Description: "Stop a background helper agent.",
	Parameters: map[string]any{"type": "object", "required": []string{"agent_id"}, "properties": map[string]any{
		"agent_id": map[string]any{"type": "string"}}}}

// startAgent runs a helper in the background. It is called without mu.
func (a *App) startAgent(s *session, h helper, raw string) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	running := 0
	for _, x := range s.agents {
		select {
		case <-x.done:
		default:
			running++
		}
	}
	if a.closed || running >= maxAgents {
		return "", fmt.Errorf("cannot start: %d helpers are already running", running)
	}
	ctx, cancel := context.WithCancel(context.Background())
	x := &background{cancel: cancel, done: make(chan struct{})}
	if s.agents == nil {
		s.agents = map[string]*background{}
	}
	id := fmt.Sprintf("agent-%d", len(s.agents)+1)
	s.agents[id] = x
	go func() {
		x.out, x.err = a.runSubagent(ctx, h, raw)
		cancel()
		close(x.done)
	}()
	return "Started " + id + ". Read its report with agent_output.", nil
}

func (a *App) agentControl(ctx context.Context, s *session, tool, raw string) (string, error) {
	var in struct {
		ID   string  `json:"agent_id"`
		Wait float64 `json:"wait_ms"`
	}
	if err := json.Unmarshal([]byte(raw), &in); err != nil {
		return "", err
	}
	a.mu.Lock()
	x := s.agents[in.ID]
	a.mu.Unlock()
	if x == nil {
		return "", errors.New("no helper named " + in.ID)
	}
	if tool == agentStopTool.Name {
		x.cancel()
		<-x.done
		return "Stopped " + in.ID, nil
	}
	if wait := min(time.Duration(in.Wait)*time.Millisecond, 10*time.Minute); wait > 0 {
		select {
		case <-x.done:
		case <-time.After(wait):
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	select {
	case <-x.done:
		return x.out, x.err
	default:
		return in.ID + " is still running.", nil
	}
}
