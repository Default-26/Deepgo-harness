package llm

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
)

// asStream returns the reply as server-sent events. Some services ignore
// "stream": true and answer with one JSON object; convert turns that into the
// events the parser expects.
func asStream(resp *http.Response, convert func([]byte) ([]any, error)) (io.Reader, error) {
	if kind, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type")); kind != "application/json" {
		return resp.Body, nil
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return nil, err
	}
	events, err := convert(raw)
	if err != nil {
		return nil, fmt.Errorf("unexpected reply: %w", err)
	}
	var out bytes.Buffer
	for _, e := range events {
		data, err := json.Marshal(e)
		if err != nil {
			return nil, err
		}
		fmt.Fprintf(&out, "data: %s\n\n", data)
	}
	return &out, nil
}

type object = map[string]any

func chatEvents(raw []byte) ([]any, error) {
	var in struct {
		Choices []struct {
			Message      object `json:"message"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
		Usage json.RawMessage `json:"usage"`
		Error json.RawMessage `json:"error"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, err
	}
	if len(in.Choices) == 0 {
		if len(in.Error) == 0 {
			return nil, fmt.Errorf("no choices in it")
		}
		return []any{object{"error": in.Error}}, nil
	}
	c := in.Choices[0]
	if calls, ok := c.Message["tool_calls"].([]any); ok {
		for i, call := range calls {
			if m, ok := call.(object); ok {
				m["index"] = i
			}
		}
	}
	if c.FinishReason == "" {
		c.FinishReason = "stop"
	}
	return []any{object{"choices": []any{object{"delta": c.Message, "finish_reason": c.FinishReason}}, "usage": in.Usage}}, nil
}

func messageEvents(raw []byte) ([]any, error) {
	var in struct {
		Content []object `json:"content"`
		Stop    string   `json:"stop_reason"`
		Usage   object   `json:"usage"`
		Error   object   `json:"error"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, err
	}
	if in.Error != nil {
		return []any{object{"type": "error", "error": in.Error}}, nil
	}
	if in.Content == nil {
		return nil, fmt.Errorf("no content in it")
	}
	events := []any{object{"type": "message_start", "message": object{"usage": in.Usage}}}
	for i, block := range in.Content {
		start, delta := block, object(nil)
		if block["type"] == "tool_use" {
			args, _ := json.Marshal(block["input"])
			delta = object{"type": "input_json_delta", "partial_json": string(args)}
		}
		events = append(events, object{"type": "content_block_start", "index": i, "content_block": start})
		// Text and thinking travel in the start event; show them as deltas too.
		if t, ok := block["text"].(string); ok {
			start["text"], delta = "", object{"type": "text_delta", "text": t}
		}
		if t, ok := block["thinking"].(string); ok {
			start["thinking"], delta = "", object{"type": "thinking_delta", "thinking": t}
		}
		if delta != nil {
			// The start event is encoded later, so it no longer holds the text.
			events = append(events, object{"type": "content_block_delta", "index": i, "delta": delta})
		}
		events = append(events, object{"type": "content_block_stop", "index": i})
	}
	return append(events, object{"type": "message_delta", "delta": object{"stop_reason": in.Stop}},
		object{"type": "message_stop"}), nil
}

func responseEvents(raw []byte) ([]any, error) {
	var in struct {
		Status string          `json:"status"`
		Output []object        `json:"output"`
		Usage  json.RawMessage `json:"usage"`
		Error  object          `json:"error"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, err
	}
	if in.Error != nil {
		return []any{object{"type": "response.failed", "response": object{"error": in.Error}}}, nil
	}
	if in.Output == nil {
		return nil, fmt.Errorf("no output in it")
	}
	var events []any
	for i, item := range in.Output {
		events = append(events, object{"type": "response.output_item.added", "output_index": i, "item": item},
			object{"type": "response.output_item.done", "output_index": i, "item": item})
		parts, _ := item["content"].([]any)
		for _, part := range parts {
			if m, ok := part.(object); ok && m["type"] == "output_text" {
				events = append(events, object{"type": "response.output_text.delta", "output_index": i, "delta": m["text"]})
			}
		}
	}
	end := "response.completed"
	if in.Status == "incomplete" {
		end = "response.incomplete"
	}
	return append(events, object{"type": end, "response": object{"usage": in.Usage}}), nil
}
