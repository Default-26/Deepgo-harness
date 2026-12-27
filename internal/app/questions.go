package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"deepgo/internal/llm"
)

var askTool = llm.Tool{Name: "ask_user_question", Description: "Ask the user when you need a decision, a preference or missing information before going on. " +
	"Offer options when you can and put the recommended one first.",
	Parameters: map[string]any{"type": "object", "required": []string{"questions"}, "properties": map[string]any{
		"questions": map[string]any{"type": "array", "items": map[string]any{"type": "object", "required": []string{"id", "question"}, "properties": map[string]any{
			"id":       map[string]any{"type": "string"},
			"question": map[string]any{"type": "string"},
			"header":   map[string]any{"type": "string", "description": "Short heading."},
			"options": map[string]any{"type": "array", "items": map[string]any{"type": "object", "required": []string{"label"}, "properties": map[string]any{
				"label": map[string]any{"type": "string"}, "description": map[string]any{"type": "string"}}}},
			"multi_select": map[string]any{"type": "boolean"},
		}}}}}}

type question struct {
	sessionID string
	request   M
	answer    chan any
}

func questionWaterfall(id string, q *question) M {
	return M{"type": "waterfall", "event": "user-questions/request", "eventId": id, "agentId": q.sessionID, "request": q.request}
}

// askUser shows the questions and waits for the answers. It is called without
// mu.
func (a *App) askUser(ctx context.Context, s *session, raw string) (string, error) {
	var in struct {
		Questions []map[string]any `json:"questions"`
	}
	if err := json.Unmarshal([]byte(raw), &in); err != nil || len(in.Questions) == 0 {
		return "", errors.New("at least one question is required")
	}
	for i, q := range in.Questions {
		if text, _ := q["question"].(string); strings.TrimSpace(text) == "" {
			return "", errors.New("each question needs a text")
		}
		if id, _ := q["id"].(string); id == "" {
			q["id"] = fmt.Sprintf("q%d", i+1)
		}
		if multi, ok := q["multi_select"]; ok {
			q["multiSelect"] = multi
			delete(q, "multi_select")
		}
	}
	a.mu.Lock()
	id := UUID()
	q := &question{sessionID: s.ID, request: M{"questions": in.Questions}, answer: make(chan any, 1)}
	a.questions[id] = q
	a.publish("$events", "", questionWaterfall(id, q))
	a.mu.Unlock()

	var value any
	var err error
	select {
	case value = <-q.answer:
	case <-ctx.Done():
		err = ctx.Err()
	}
	a.mu.Lock()
	delete(a.questions, id)
	a.publish("$events", "", M{"type": "cancel", "eventId": id})
	a.mu.Unlock()
	if err != nil {
		return "", err
	}
	if value == nil {
		return "The user dismissed the question without answering.", nil
	}
	out, err := json.Marshal(value)
	return string(out), err
}
