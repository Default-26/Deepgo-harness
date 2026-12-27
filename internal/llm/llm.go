// Package llm is a streaming client for model APIs: the Messages format
// (DeepSeek, Anthropic) and OpenAI-compatible chat completions.
package llm

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// DefaultBaseURL is the public DeepSeek Messages endpoint.
const DefaultBaseURL = "https://api.deepseek.com/anthropic"

// Block is one piece of message content, in the shape the web UI renders.
type Block struct {
	Type      string `json:"type"` // text, reasoning, tool-call
	Text      string `json:"text,omitempty"`
	ID        string `json:"id,omitempty"`
	Name      string `json:"name,omitempty"`
	Arguments string `json:"arguments,omitempty"`
	// Signature is required to replay reasoning to the provider.
	Signature string `json:"signature,omitempty"`
}

// Message is one conversation turn. Role is user, assistant or tool.
type Message struct {
	Role       string
	Blocks     []Block
	ToolCallID string
	IsError    bool
}

// Tool describes a callable tool.
type Tool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Parameters  map[string]any `json:"parameters"`
}

// Request is one model call.
type Request struct {
	Model     string
	System    string
	Messages  []Message
	Tools     []Tool
	Effort    string // off, low, high, max
	MaxTokens int
}

// Usage counts tokens for one model call.
type Usage struct {
	InputTokens     int `json:"inputTokens"`
	OutputTokens    int `json:"outputTokens"`
	CacheReadTokens int `json:"cacheReadTokens,omitempty"`
	TotalTokens     int `json:"totalTokens"`
}

// Result is the assembled response.
type Result struct {
	Blocks []Block
	Usage  Usage
	Finish string // stop, tool-calls, max-tokens
}

// API formats. The empty format is DeepSeek's Messages API.
const (
	OpenAI    = "openai"
	Anthropic = "anthropic"
)

// Client talks to one endpoint.
type Client struct {
	Format  string
	BaseURL string
	APIKey  string
	HTTP    *http.Client
}

func wireMessages(msgs []Message) []map[string]any {
	var out []map[string]any
	push := func(role string, content []map[string]any) {
		if len(content) == 0 {
			return
		}
		// The API requires alternating roles, so merge neighbours.
		if n := len(out); n > 0 && out[n-1]["role"] == role {
			out[n-1]["content"] = append(out[n-1]["content"].([]map[string]any), content...)
			return
		}
		out = append(out, map[string]any{"role": role, "content": content})
	}
	for _, m := range msgs {
		var c []map[string]any
		if m.Role == "tool" {
			text := ""
			for _, b := range m.Blocks {
				text += b.Text
			}
			push("user", []map[string]any{{"type": "tool_result", "tool_use_id": m.ToolCallID, "content": text, "is_error": m.IsError}})
			continue
		}
		for _, b := range m.Blocks {
			switch b.Type {
			case "text":
				if b.Text != "" {
					c = append(c, map[string]any{"type": "text", "text": b.Text})
				}
			case "reasoning":
				t := map[string]any{"type": "thinking", "thinking": b.Text}
				if b.Signature != "" {
					t["signature"] = b.Signature
				}
				c = append(c, t)
			case "tool-call":
				var in map[string]any
				if json.Unmarshal([]byte(b.Arguments), &in) != nil || in == nil {
					in = map[string]any{}
				}
				c = append(c, map[string]any{"type": "tool_use", "id": b.ID, "name": b.Name, "input": in})
			}
		}
		push(m.Role, c)
	}
	return out
}

// apiError is a refusal from the model API.
type apiError struct {
	status int
	body   string
	after  time.Duration // from Retry-After
}

func (e *apiError) Error() string { return fmt.Sprintf("model API returned %d: %s", e.status, e.body) }

// ContextExceeded reports whether the conversation was too long for the model.
func ContextExceeded(err error) bool {
	var e *apiError
	if !errors.As(err, &e) || (e.status != 400 && e.status != 413) {
		return false
	}
	body := strings.ToLower(e.body)
	return e.status == 413 || strings.Contains(body, "context") && (strings.Contains(body, "length") ||
		strings.Contains(body, "window") || strings.Contains(body, "maximum")) || strings.Contains(body, "prompt is too long")
}

// retryDelay is the first backoff step. Tests shorten it.
var retryDelay = time.Second

const attempts = 5

// Stream performs one call, reporting UI stream chunks through emit. Rate
// limits, overload and dropped connections are retried while nothing has been
// shown. On error the partial result gathered so far is returned with it.
func (c *Client) Stream(ctx context.Context, r Request, emit func(map[string]any)) (Result, error) {
	shown := false
	wrapped := func(chunk map[string]any) {
		shown = true
		emit(chunk)
	}
	for try := 1; ; try++ {
		once := c.once
		if c.Format == OpenAI {
			once = c.onceOpenAI
		}
		res, err := once(ctx, r, wrapped)
		if err == nil || shown || try == attempts || ctx.Err() != nil {
			return res, err
		}
		wait := retryDelay << (try - 1)
		var api *apiError
		var network net.Error
		switch {
		case errors.As(err, &api):
			if api.status != 408 && api.status != 429 && api.status < 500 {
				return res, err
			}
			wait = max(wait, api.after)
		case !errors.As(err, &network) && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, errCut):
			return res, err
		}
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return res, ctx.Err()
		}
	}
}

var errCut = errors.New("model stream ended early")

func (c *Client) once(ctx context.Context, r Request, emit func(map[string]any)) (Result, error) {
	var res Result
	body := map[string]any{
		"model": r.Model, "stream": true, "max_tokens": r.MaxTokens,
		"messages": wireMessages(r.Messages),
	}
	if r.System != "" {
		body["system"] = r.System
	}
	// Other Messages providers reject DeepSeek's reasoning fields, and
	// unsigned reasoning from another model.
	if c.Format == Anthropic {
		body["messages"] = wireMessages(signedOnly(r.Messages))
	} else if r.Effort == "off" {
		body["thinking"] = map[string]any{"type": "disabled"}
	} else {
		body["thinking"] = map[string]any{"type": "enabled"}
		body["output_config"] = map[string]any{"effort": r.Effort}
	}
	if len(r.Tools) > 0 {
		var tools []map[string]any
		for _, t := range r.Tools {
			tools = append(tools, map[string]any{"name": t.Name, "description": t.Description, "input_schema": t.Parameters})
		}
		body["tools"] = tools
	}
	headers := map[string]string{"Anthropic-Version": "2023-06-01", "X-Api-Key": c.APIKey}
	// Gateways expect a bearer token; Anthropic itself refuses both at once.
	if u, err := url.Parse(c.BaseURL); err != nil || u.Hostname() != "api.anthropic.com" {
		headers["Authorization"] = "Bearer " + c.APIKey
	}
	target := strings.TrimSuffix(strings.TrimRight(c.BaseURL, "/"), "/v1") + "/v1/messages"
	resp, err := c.post(ctx, target, headers, body)
	var api *apiError
	if errors.As(err, &api) && api.status == 400 && c.Format == Anthropic && strings.Contains(api.body, "max_tokens") && r.MaxTokens > 4096 {
		body["max_tokens"] = 4096 // older models allow less output
		resp, err = c.post(ctx, target, headers, body)
	}
	if err != nil {
		return res, err
	}
	defer resp.Body.Close()
	return parse(resp.Body, emit)
}

// post sends a JSON request and returns the response if it succeeded.
func (c *Client) post(ctx context.Context, target string, headers map[string]string, body any) (*http.Response, error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", target, bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := c.client().Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != 200 {
		defer resp.Body.Close()
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 2000))
		secs, _ := strconv.Atoi(resp.Header.Get("Retry-After"))
		return nil, &apiError{resp.StatusCode, strings.TrimSpace(string(msg)), min(time.Duration(max(secs, 0))*time.Second, time.Minute)}
	}
	return resp, nil
}

func (c *Client) client() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	// A redirect could carry the key to another host.
	return &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// endpoint accepts a base URL with or without its version path.
func endpoint(base string) string {
	base = strings.TrimSuffix(strings.TrimRight(base, "/"), "/chat/completions")
	if u, err := url.Parse(base); err == nil && u.Path == "" {
		return base + "/v1"
	}
	return base
}

// Models lists the model ids an endpoint offers.
func (c *Client) Models(ctx context.Context) ([]string, error) {
	target := endpoint(c.BaseURL) + "/models"
	if c.Format == Anthropic {
		target = strings.TrimSuffix(strings.TrimRight(c.BaseURL, "/"), "/v1") + "/v1/models?limit=1000"
	}
	req, err := http.NewRequestWithContext(ctx, "GET", target, nil)
	if err != nil {
		return nil, err
	}
	if c.APIKey != "" {
		if c.Format == Anthropic {
			req.Header.Set("X-Api-Key", c.APIKey)
			req.Header.Set("Anthropic-Version", "2023-06-01")
		}
		if req.URL.Hostname() != "api.anthropic.com" {
			req.Header.Set("Authorization", "Bearer "+c.APIKey)
		}
	}
	resp, err := c.client().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("the model list request returned %s", resp.Status)
	}
	var out struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&out); err != nil {
		return nil, fmt.Errorf("unexpected model list: %w", err)
	}
	var ids []string
	for _, m := range out.Data {
		ids = append(ids, m.ID)
	}
	return ids, nil
}

func signedOnly(msgs []Message) []Message {
	out := slices.Clone(msgs)
	for i := range out {
		out[i].Blocks = slices.DeleteFunc(slices.Clone(out[i].Blocks), func(b Block) bool { return b.Type == "reasoning" && b.Signature == "" })
	}
	return out
}

type sseEvent struct {
	Type    string `json:"type"`
	Index   int    `json:"index"`
	Message struct {
		Usage wireUsage `json:"usage"`
	} `json:"message"`
	Block struct {
		Type, Text, Thinking, Signature, ID, Name string
		Input                                     json.RawMessage
	} `json:"content_block"`
	Delta struct {
		Type       string `json:"type"`
		Text       string `json:"text"`
		Thinking   string `json:"thinking"`
		Signature  string `json:"signature"`
		Partial    string `json:"partial_json"`
		StopReason string `json:"stop_reason"`
	} `json:"delta"`
	Usage wireUsage `json:"usage"`
	Error struct{ Message string }
}

type wireUsage struct {
	Input     int `json:"input_tokens"`
	Output    int `json:"output_tokens"`
	CacheRead int `json:"cache_read_input_tokens"`
}

func (u *Usage) merge(w wireUsage) {
	u.InputTokens = max(u.InputTokens, w.Input)
	u.OutputTokens = max(u.OutputTokens, w.Output)
	u.CacheReadTokens = max(u.CacheReadTokens, w.CacheRead)
	u.TotalTokens = u.InputTokens + u.CacheReadTokens + u.OutputTokens
}

func parse(r io.Reader, emit func(map[string]any)) (Result, error) {
	var res Result
	at := map[int]int{} // provider index -> position in res.Blocks
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 16<<20)
	done := false
	for sc.Scan() {
		data, ok := strings.CutPrefix(sc.Text(), "data:")
		if !ok {
			continue
		}
		var e sseEvent
		if err := json.Unmarshal([]byte(strings.TrimSpace(data)), &e); err != nil {
			return res, fmt.Errorf("bad stream event: %w", err)
		}
		switch e.Type {
		case "message_start":
			res.Usage.merge(e.Message.Usage)
		case "content_block_start":
			b := Block{}
			switch e.Block.Type {
			case "text":
				b = Block{Type: "text", Text: e.Block.Text}
			case "thinking":
				b = Block{Type: "reasoning", Text: e.Block.Thinking, Signature: e.Block.Signature}
			case "tool_use":
				b = Block{Type: "tool-call", ID: e.Block.ID, Name: e.Block.Name}
			default:
				continue
			}
			i := len(res.Blocks)
			at[e.Index] = i
			res.Blocks = append(res.Blocks, b)
			emit(map[string]any{"type": "block-start", "index": i, "blockType": b.Type})
			if b.Type == "tool-call" {
				emit(map[string]any{"type": "tool-call-delta", "index": i, "id": b.ID, "name": b.Name, "argumentsDelta": ""})
			}
		case "content_block_delta":
			i, ok := at[e.Index]
			if !ok {
				continue
			}
			b := &res.Blocks[i]
			switch e.Delta.Type {
			case "text_delta":
				b.Text += e.Delta.Text
				emit(map[string]any{"type": "text-delta", "index": i, "text": e.Delta.Text})
			case "thinking_delta":
				b.Text += e.Delta.Thinking
				emit(map[string]any{"type": "reasoning-delta", "index": i, "text": e.Delta.Thinking})
			case "signature_delta":
				b.Signature += e.Delta.Signature
			case "input_json_delta":
				b.Arguments += e.Delta.Partial
				emit(map[string]any{"type": "tool-call-delta", "index": i, "id": b.ID, "argumentsDelta": e.Delta.Partial})
			}
		case "content_block_stop":
			i, ok := at[e.Index]
			if !ok {
				continue
			}
			if b := &res.Blocks[i]; b.Type == "tool-call" && b.Arguments == "" {
				b.Arguments = "{}"
			}
			public := res.Blocks[i]
			public.Signature = ""
			emit(map[string]any{"type": "block-end", "index": i, "block": public})
		case "message_delta":
			res.Usage.merge(e.Usage)
			switch e.Delta.StopReason {
			case "tool_use":
				res.Finish = "tool-calls"
			case "max_tokens":
				res.Finish = "max-tokens"
			case "":
			default:
				res.Finish = "stop"
			}
		case "message_stop":
			done = true
		case "error":
			return res, errors.New("model API: " + e.Error.Message)
		}
		if done {
			break
		}
	}
	if err := sc.Err(); err != nil {
		return res, err
	}
	if !done {
		return res, errCut
	}
	emit(map[string]any{"type": "usage", "usage": res.Usage})
	return res, nil
}
