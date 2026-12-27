package llm

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
)

func openAIMessages(system string, msgs []Message) []map[string]any {
	var out []map[string]any
	if system != "" {
		out = append(out, map[string]any{"role": "system", "content": system})
	}
	var seen []string // images of tool results; tool messages cannot carry them
	flush := func() {
		if len(seen) > 0 {
			out = append(out, map[string]any{"role": "user", "content": imageParts("Images returned by the tools:", seen)})
			seen = nil
		}
	}
	for _, m := range msgs {
		if m.Role != "tool" {
			flush()
		}
		text, reasoning := "", ""
		var calls []map[string]any
		for _, b := range m.Blocks {
			switch b.Type {
			case "text":
				text += b.Text
			case "reasoning":
				reasoning += b.Text
			case "tool-call":
				args := b.Arguments
				if !json.Valid([]byte(args)) {
					args = "{}"
				}
				call := map[string]any{"id": b.ID, "type": "function",
					"function": map[string]any{"name": b.Name, "arguments": args}}
				if len(b.Extra) > 0 {
					call["extra_content"] = b.Extra
				}
				calls = append(calls, call)
			}
		}
		switch {
		case m.Role == "tool":
			seen = append(seen, imageURLs(m.Blocks)...)
			out = append(out, map[string]any{"role": "tool", "tool_call_id": m.ToolCallID, "content": text})
		case m.Role == "assistant":
			if text == "" && len(calls) == 0 {
				continue
			}
			msg := map[string]any{"role": "assistant", "content": text}
			if len(calls) > 0 {
				msg["tool_calls"] = calls
				// Reasoning models behind some gateways want it back with tool calls.
				if reasoning != "" {
					msg["reasoning_content"] = reasoning
				}
			}
			out = append(out, msg)
		default:
			var content any = text
			if images := imageURLs(m.Blocks); len(images) > 0 {
				content = imageParts(text, images)
			}
			out = append(out, map[string]any{"role": m.Role, "content": content})
		}
	}
	flush()
	return out
}

func imageParts(text string, images []string) []map[string]any {
	parts := []map[string]any{}
	if text != "" {
		parts = append(parts, map[string]any{"type": "text", "text": text})
	}
	for _, u := range images {
		parts = append(parts, map[string]any{"type": "image_url", "image_url": map[string]any{"url": u}})
	}
	return parts
}

func (c *Client) onceOpenAI(ctx context.Context, r Request, emit func(map[string]any)) (Result, error) {
	// No output limit or effort setting is sent: providers disagree on their
	// names and allowed values, and each model has a sensible default.
	body := map[string]any{"model": r.Model, "stream": true, "messages": openAIMessages(r.System, r.Messages),
		"stream_options": map[string]any{"include_usage": true}}
	if len(r.Tools) > 0 {
		var tools []map[string]any
		for _, t := range r.Tools {
			tools = append(tools, map[string]any{"type": "function",
				"function": map[string]any{"name": t.Name, "description": t.Description, "parameters": t.Parameters}})
		}
		body["tools"] = tools
	}
	headers := map[string]string{}
	if c.APIKey != "" {
		headers["Authorization"] = "Bearer " + c.APIKey
	}
	url := c.target("/chat/completions")
	resp, err := c.post(ctx, url, headers, body)
	var api *apiError
	if errors.As(err, &api) && (api.status == 400 || api.status == 422) && strings.Contains(api.body, "stream_options") {
		delete(body, "stream_options")
		resp, err = c.post(ctx, url, headers, body)
	}
	if err != nil {
		return Result{}, err
	}
	defer resp.Body.Close()
	stream, err := asStream(resp, chatEvents)
	if err != nil {
		return Result{}, err
	}
	return parseOpenAI(stream, emit)
}

type openAIChunk struct {
	Choices []struct {
		Delta struct {
			Content          string `json:"content"`
			Reasoning        string `json:"reasoning"`
			ReasoningContent string `json:"reasoning_content"`
			ToolCalls        []struct {
				Index    int             `json:"index"`
				ID       string          `json:"id"`
				Extra    json.RawMessage `json:"extra_content"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"delta"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage *struct {
		Prompt     int `json:"prompt_tokens"`
		Completion int `json:"completion_tokens"`
		Details    struct {
			Cached int `json:"cached_tokens"`
		} `json:"prompt_tokens_details"`
	} `json:"usage"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

func parseOpenAI(r io.Reader, emit func(map[string]any)) (Result, error) {
	var res Result
	text, reasoning := -1, -1 // positions in res.Blocks
	type call struct {
		block int
		id    string
	}
	calls := map[int]call{}
	open := func(b Block) int {
		i := len(res.Blocks)
		res.Blocks = append(res.Blocks, b)
		emit(map[string]any{"type": "block-start", "index": i, "blockType": b.Type})
		return i
	}
	append_ := func(at *int, kind, delta string) {
		if *at < 0 {
			*at = open(Block{Type: kind})
		}
		res.Blocks[*at].Text += delta
		emit(map[string]any{"type": kind + "-delta", "index": *at, "text": delta})
	}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 16<<20)
	done := false
	for sc.Scan() {
		data, ok := strings.CutPrefix(sc.Text(), "data:")
		if !ok {
			continue
		}
		data = strings.TrimSpace(data)
		if data == "[DONE]" {
			done = true
			break
		}
		var e openAIChunk
		if err := json.Unmarshal([]byte(data), &e); err != nil {
			return res, fmt.Errorf("bad stream event: %w", err)
		}
		if e.Error != nil {
			return res, errors.New("model API: " + e.Error.Message)
		}
		if u := e.Usage; u != nil {
			res.Usage = Usage{InputTokens: u.Prompt - u.Details.Cached, CacheReadTokens: u.Details.Cached,
				OutputTokens: u.Completion, TotalTokens: u.Prompt + u.Completion}
		}
		if len(e.Choices) == 0 {
			continue
		}
		c := e.Choices[0]
		if t := c.Delta.ReasoningContent + c.Delta.Reasoning; t != "" {
			append_(&reasoning, "reasoning", t)
		}
		if c.Delta.Content != "" {
			append_(&text, "text", c.Delta.Content)
		}
		for _, t := range c.Delta.ToolCalls {
			cur, ok := calls[t.Index]
			// Some servers reuse one index; a new id means a new call.
			if !ok || t.ID != "" && t.ID != cur.id {
				id := t.ID
				if id == "" {
					id = fmt.Sprintf("call_%d_%d", t.Index, len(res.Blocks))
				}
				cur = call{open(Block{Type: "tool-call", ID: id, Name: t.Function.Name}), id}
				calls[t.Index] = cur
				emit(map[string]any{"type": "tool-call-delta", "index": cur.block, "id": id, "name": t.Function.Name, "argumentsDelta": ""})
			}
			if len(t.Extra) > 0 {
				res.Blocks[cur.block].Extra = t.Extra
			}
			if t.Function.Arguments != "" {
				res.Blocks[cur.block].Arguments += t.Function.Arguments
				emit(map[string]any{"type": "tool-call-delta", "index": cur.block, "id": cur.id, "argumentsDelta": t.Function.Arguments})
			}
		}
		switch c.FinishReason {
		case "":
		case "length":
			res.Finish = "max-tokens"
		default:
			res.Finish = "stop"
		}
	}
	if err := sc.Err(); err != nil {
		return res, err
	}
	// Not every server sends [DONE]; a finish reason also ends the reply.
	if !done && res.Finish == "" {
		return res, errCut
	}
	if slices.ContainsFunc(res.Blocks, func(b Block) bool { return b.Type == "tool-call" }) && res.Finish != "max-tokens" {
		res.Finish = "tool-calls"
	}
	for i := range res.Blocks {
		if b := &res.Blocks[i]; b.Type == "tool-call" && b.Arguments == "" {
			b.Arguments = "{}"
		}
		public := res.Blocks[i]
		public.Extra = nil
		emit(map[string]any{"type": "block-end", "index": i, "block": public})
	}
	emit(map[string]any{"type": "usage", "usage": res.Usage})
	return res, nil
}
