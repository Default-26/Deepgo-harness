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

func responsesInput(msgs []Message) []map[string]any {
	out := []map[string]any{}
	var seen []string
	parts := func(text string, images []string) any {
		list := []map[string]any{{"type": "input_text", "text": text}}
		for _, u := range images {
			list = append(list, map[string]any{"type": "input_image", "image_url": u})
		}
		return list
	}
	flush := func() {
		if len(seen) > 0 {
			out = append(out, map[string]any{"role": "user", "content": parts("Images returned by the tools:", seen)})
			seen = nil
		}
	}
	for _, m := range msgs {
		if m.Role != "tool" {
			flush()
		}
		text := ""
		var calls []map[string]any
		for _, b := range m.Blocks {
			switch b.Type {
			case "text":
				text += b.Text
			case "tool-call":
				args := b.Arguments
				if !json.Valid([]byte(args)) {
					args = "{}"
				}
				calls = append(calls, map[string]any{"type": "function_call", "call_id": b.ID, "name": b.Name, "arguments": args})
			}
		}
		if m.Role == "tool" {
			out = append(out, map[string]any{"type": "function_call_output", "call_id": m.ToolCallID, "output": text})
			seen = append(seen, imageURLs(m.Blocks)...)
			continue
		}
		if images := imageURLs(m.Blocks); len(images) > 0 {
			out = append(out, map[string]any{"role": m.Role, "content": parts(text, images)})
		} else if text != "" {
			out = append(out, map[string]any{"role": m.Role, "content": text})
		}
		out = append(out, calls...)
	}
	flush()
	return out
}

func (c *Client) onceResponses(ctx context.Context, r Request, emit func(map[string]any)) (Result, error) {
	body := map[string]any{"model": r.Model, "stream": true, "store": false, "input": responsesInput(r.Messages)}
	if r.System != "" {
		body["instructions"] = r.System
	}
	if len(r.Tools) > 0 {
		var tools []map[string]any
		for _, t := range r.Tools {
			// Strict schemas would reject the tools' optional parameters.
			tools = append(tools, map[string]any{"type": "function", "name": t.Name,
				"description": t.Description, "parameters": t.Parameters, "strict": false})
		}
		body["tools"] = tools
	}
	headers := map[string]string{}
	if c.APIKey != "" {
		headers["Authorization"] = "Bearer " + c.APIKey
	}
	resp, err := c.post(ctx, c.target("/responses"), headers, body)
	if err != nil {
		return Result{}, err
	}
	defer resp.Body.Close()
	stream, err := asStream(resp, responseEvents)
	if err != nil {
		return Result{}, err
	}
	return parseResponses(stream, emit)
}

type responsesEvent struct {
	Type    string `json:"type"`
	Index   int    `json:"output_index"`
	Delta   string `json:"delta"`
	Message string `json:"message"`
	Item    struct {
		Type      string `json:"type"`
		CallID    string `json:"call_id"`
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"item"`
	Response struct {
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
		Usage struct {
			Input   int `json:"input_tokens"`
			Output  int `json:"output_tokens"`
			Details struct {
				Cached int `json:"cached_tokens"`
			} `json:"input_tokens_details"`
		} `json:"usage"`
	} `json:"response"`
}

func parseResponses(r io.Reader, emit func(map[string]any)) (Result, error) {
	var res Result
	at := map[string]int{} // kind and output index -> position in res.Blocks
	block := func(key string, b Block) int {
		i, ok := at[key]
		if !ok {
			i = len(res.Blocks)
			at[key] = i
			res.Blocks = append(res.Blocks, b)
			emit(map[string]any{"type": "block-start", "index": i, "blockType": b.Type})
		}
		return i
	}
	text := func(kind string, e responsesEvent) {
		i := block(fmt.Sprint(kind, e.Index), Block{Type: kind})
		res.Blocks[i].Text += e.Delta
		emit(map[string]any{"type": kind + "-delta", "index": i, "text": e.Delta})
	}
	arguments := func(i int, delta string) {
		res.Blocks[i].Arguments += delta
		emit(map[string]any{"type": "tool-call-delta", "index": i, "id": res.Blocks[i].ID, "argumentsDelta": delta})
	}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 16<<20)
	for sc.Scan() {
		data, ok := strings.CutPrefix(sc.Text(), "data:")
		if !ok || strings.TrimSpace(data) == "[DONE]" {
			continue
		}
		var e responsesEvent
		if err := json.Unmarshal([]byte(strings.TrimSpace(data)), &e); err != nil {
			return res, fmt.Errorf("bad stream event: %w", err)
		}
		key := fmt.Sprint("call", e.Index)
		switch e.Type {
		case "response.output_text.delta", "response.refusal.delta":
			text("text", e)
		case "response.reasoning_summary_text.delta", "response.reasoning_text.delta":
			text("reasoning", e)
		case "response.output_item.added":
			if e.Item.Type == "function_call" {
				i := block(key, Block{Type: "tool-call", ID: e.Item.CallID, Name: e.Item.Name})
				emit(map[string]any{"type": "tool-call-delta", "index": i, "id": e.Item.CallID, "name": e.Item.Name, "argumentsDelta": ""})
			}
		case "response.function_call_arguments.delta":
			if i, ok := at[key]; ok {
				arguments(i, e.Delta)
			}
		case "response.output_item.done":
			// Some servers send the arguments only here.
			if i, ok := at[key]; ok && res.Blocks[i].Arguments == "" && e.Item.Arguments != "" {
				arguments(i, e.Item.Arguments)
			}
		case "response.completed", "response.incomplete":
			u := e.Response.Usage
			res.Usage = Usage{InputTokens: u.Input - u.Details.Cached, CacheReadTokens: u.Details.Cached,
				OutputTokens: u.Output, TotalTokens: u.Input + u.Output}
			switch {
			case e.Type == "response.incomplete":
				res.Finish = "max-tokens"
			case slices.ContainsFunc(res.Blocks, func(b Block) bool { return b.Type == "tool-call" }):
				res.Finish = "tool-calls"
			default:
				res.Finish = "stop"
			}
			for i := range res.Blocks {
				if b := &res.Blocks[i]; b.Type == "tool-call" && b.Arguments == "" {
					b.Arguments = "{}"
				}
				emit(map[string]any{"type": "block-end", "index": i, "block": res.Blocks[i]})
			}
			emit(map[string]any{"type": "usage", "usage": res.Usage})
			return res, nil
		case "response.failed", "error":
			msg := e.Message
			if e.Response.Error != nil {
				msg = e.Response.Error.Message
			}
			return res, errors.New("model API: " + msg)
		}
	}
	if err := sc.Err(); err != nil {
		return res, err
	}
	return res, errCut
}
