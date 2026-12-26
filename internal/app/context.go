package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"deepgo/internal/llm"
	"deepgo/internal/tools"
)

const (
	checkpointSource = "compact-checkpoint"
	compactPrompt    = "Stop working and write a handoff summary of this conversation for a model that will continue it " +
		"without seeing it. Include the user's requests and preferences in their own words, what was done, " +
		"the files that matter with what changed in them, errors still open, and the exact next steps. " +
		"Reply with the summary only. Do not call tools."
)

func (a *App) maxTokens() int { return min(64000, a.window()/4) }

func isCheckpoint(e Event) bool {
	src, _ := e.Data["source"].(M)
	return e.Type == "user/message" && src["kind"] == checkpointSource
}

// full reports whether the last request came close to the context window.
func (a *App) full(s *session) bool {
	for i := len(s.events) - 1; i >= 0; i-- {
		e := s.events[i]
		if isCheckpoint(e) {
			return false
		}
		if e.Type == "assistant/message" {
			var u llm.Usage
			return convert(e.Data["usage"], &u) == nil && u.TotalTokens > a.window()/100*compactAt
		}
	}
	return false
}

// surface lists the events whose messages are still sent to the model.
func surface(s *session) (seqs []int) {
	for _, e := range s.events {
		switch {
		case isCheckpoint(e):
			seqs = []int{e.Seq}
		case e.Type == "user/message" || e.Type == "assistant/message" || e.Type == "tool/result":
			seqs = append(seqs, e.Seq)
		}
	}
	return seqs
}

// compact replaces the conversation with a summary written by the model. It is
// entered and left with mu held, and reports whether it succeeded.
func (a *App) compact(ctx context.Context, s *session, turn int) bool {
	shadowed := surface(s)
	if len(shadowed) < 2 {
		return false
	}
	id := UUID()
	start := a.append(s, "compaction/start", M{"compactionId": id, "turn": turn})
	sel := a.selection(s)
	key, _ := a.apiKey()
	msgs := append(history(s), llm.Message{Role: "user", Blocks: []llm.Block{{Type: "text", Text: compactPrompt}}})
	req := llm.Request{Model: sel.Model, System: a.systemPrompt(s), Messages: msgs, Tools: tools.Definitions(), Effort: "low", MaxTokens: min(16000, a.maxTokens())}
	client := &llm.Client{BaseURL: a.cfg.BaseURL, APIKey: key}

	a.mu.Unlock()
	// If the conversation no longer fits, drop its oldest part and try again.
	var res llm.Result
	var err error
	for range 4 {
		res, err = client.Stream(ctx, req, func(map[string]any) {})
		if err == nil || !llm.ContextExceeded(err) {
			break
		}
		req.Messages = dropOldest(req.Messages)
	}
	a.mu.Lock()

	var summary []string
	for _, b := range res.Blocks {
		if b.Type == "text" {
			summary = append(summary, b.Text)
		}
	}
	written := strings.TrimSpace(strings.Join(summary, "\n"))
	if err == nil && written == "" {
		err = errors.New("the model returned no summary")
	}
	if err != nil {
		a.append(s, "compaction/end", M{"compactionId": id, "turn": turn, "error": err.Error()})
		return false
	}
	// Quote the latest requests, so the exact wording survives the summary.
	var asked []string
	for _, e := range s.events {
		if src, _ := e.Data["source"].(M); e.Type == "user/message" && src["kind"] == "user" {
			asked = append(asked, clip(text(e.Data), 2000))
		}
	}
	asked = asked[max(0, len(asked)-3):]
	framed := "This conversation was compacted. Summary of the work so far:\n<compacted-summary>\n" + written +
		"\n</compacted-summary>\n\nThe latest user messages, quoted:\n- " + strings.Join(asked, "\n- ") +
		"\n\nContinue from here."
	record := a.append(s, "compaction/summary", M{"compactionId": id, "summary": []M{{"type": "text", "text": written}},
		"shadowedRange": M{"start": shadowed[0], "end": shadowed[len(shadowed)-1]}, "shadowedSeqs": shadowed,
		"shadowedTokenCount": res.Usage.InputTokens + res.Usage.CacheReadTokens,
		"provider":           sel.Provider, "model": sel.Model, "usage": res.Usage})
	a.add(s, Event{Type: "user/message",
		SurfaceOp:       M{"op": "replace", "startSeq": shadowed[0], "endSeq": shadowed[len(shadowed)-1]},
		SourceEventSeqs: append([]int{start, record}, shadowed...),
		Data: M{"role": "user", "id": UUID(), "content": []M{{"type": "text", "text": framed}},
			"source": M{"kind": checkpointSource, "compactionId": id}}})
	a.append(s, "compaction/end", M{"compactionId": id, "turn": turn})
	s.files.Forget() // the model no longer remembers file contents
	return true
}

// dropOldest removes about a third of the messages, keeping tool results with
// their calls and the final instruction.
func dropOldest(msgs []llm.Message) []llm.Message {
	i := max(1, len(msgs)/3)
	for i < len(msgs)-1 && msgs[i].Role != "user" && msgs[i].Role != "assistant" {
		i++
	}
	rest := slices.Clone(msgs[min(i, len(msgs)-1):])
	if rest[0].Role != "user" { // a conversation starts with the user
		note := llm.Message{Role: "user", Blocks: []llm.Block{{Type: "text", Text: "(earlier messages were left out)"}}}
		rest = append([]llm.Message{note}, rest...)
	}
	return rest
}

// logHeader records the request settings when they change.
func (a *App) logHeader(s *session, header M) {
	var plain M
	if convert(header, &plain) != nil {
		return
	}
	for i := len(s.events) - 1; i >= 0; i-- {
		if s.events[i].Type == "request/header" {
			if reflect.DeepEqual(s.events[i].Data["header"], any(plain)) {
				return
			}
			break
		}
	}
	a.append(s, "request/header", M{"header": plain})
}

func (a *App) writeTodos(s *session, raw string) (string, error) {
	var in struct {
		Todos []struct {
			Content string `json:"content"`
			Status  string `json:"status"`
		} `json:"todos"`
	}
	if err := json.Unmarshal([]byte(raw), &in); err != nil {
		return "", fmt.Errorf("invalid arguments: %w", err)
	}
	seen := map[string]bool{}
	count := map[string]int{}
	list := []M{}
	for _, t := range in.Todos {
		content := strings.TrimSpace(t.Content)
		if content == "" || seen[content] {
			return "", errors.New("each task needs its own non-empty content")
		}
		if t.Status != "pending" && t.Status != "in_progress" && t.Status != "completed" {
			return "", fmt.Errorf("unknown status %q", t.Status)
		}
		seen[content] = true
		count[t.Status]++
		list = append(list, M{"content": content, "status": t.Status})
	}
	a.append(s, "todo/write", M{"todos": list})
	return fmt.Sprintf("Todo list updated: %d pending, %d in progress, %d completed.",
		count["pending"], count["in_progress"], count["completed"]), nil
}
