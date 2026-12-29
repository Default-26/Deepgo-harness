// Package mcp is a small Model Context Protocol client: stdio and streamable
// HTTP transports, listing tools and calling them.
package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

const protocol = "2025-03-26"

// Server describes how to reach one server, in the usual mcpServers shape.
type Server struct {
	Command  string            `json:"command,omitempty"`
	Args     []string          `json:"args,omitempty"`
	Env      map[string]string `json:"env,omitempty"`
	URL      string            `json:"url,omitempty"`
	Headers  map[string]string `json:"headers,omitempty"`
	Disabled bool              `json:"disabled,omitempty"`
	// Auth supplies a sign-in token for HTTP servers; renew asks for a new one.
	Auth func(ctx context.Context, renew bool) (string, error) `json:"-"`
}

// Tool is a tool a server offers.
type Tool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

type message struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *struct {
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

// Client is one live connection.
type Client struct {
	server Server

	mu   sync.Mutex // one request at a time
	next int

	cmd    *exec.Cmd
	stdin  io.WriteCloser
	lines  chan []byte
	stderr tail

	session string // Mcp-Session-Id
}

// Connect starts the server and performs the handshake.
func Connect(ctx context.Context, s Server) (*Client, error) {
	c := &Client{server: s}
	if s.URL == "" {
		if s.Command == "" {
			return nil, errors.New(`set "command" or "url"`)
		}
		if err := c.start(); err != nil {
			return nil, err
		}
	}
	_, err := c.request(ctx, "initialize", map[string]any{"protocolVersion": protocol,
		"capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "DeepGo", "version": "0.2"}})
	if err == nil {
		err = c.send(ctx, map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"}, nil)
	}
	if err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}

func (c *Client) start() error {
	cmd := exec.Command(c.server.Command, c.server.Args...)
	for _, v := range os.Environ() {
		if !strings.HasPrefix(v, "DEEPSEEK_API_KEY=") {
			cmd.Env = append(cmd.Env, v)
		}
	}
	for k, v := range c.server.Env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	cmd.Stderr = &c.stderr
	cmd.WaitDelay = time.Second
	hide(cmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	c.cmd, c.stdin, c.lines = cmd, stdin, make(chan []byte, 64)
	go func() {
		defer close(c.lines)
		sc := bufio.NewScanner(stdout)
		sc.Buffer(make([]byte, 64<<10), 32<<20)
		for sc.Scan() {
			c.lines <- bytes.Clone(sc.Bytes())
		}
	}()
	return nil
}

// Close ends the connection and the server process.
func (c *Client) Close() {
	if c.cmd == nil {
		return
	}
	c.stdin.Close()
	kill(c.cmd)
	go func() {
		for range c.lines { // unblock the reader
		}
		c.cmd.Wait()
	}()
}

// ErrBroken marks a connection that must be opened again.
var ErrBroken = errors.New("the MCP connection was lost")

// send writes one message. With a non-nil want it waits for the reply with
// that id.
func (c *Client) send(ctx context.Context, body map[string]any, want *message) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	if c.cmd == nil {
		return c.post(ctx, raw, body["id"], want)
	}
	if _, err := c.stdin.Write(append(raw, '\n')); err != nil {
		return fmt.Errorf("%w: %s", ErrBroken, c.stderr.String())
	}
	if want == nil {
		return nil
	}
	for {
		select {
		case line, ok := <-c.lines:
			if !ok {
				return fmt.Errorf("%w: %s", ErrBroken, c.stderr.String())
			}
			var m message
			if json.Unmarshal(line, &m) != nil {
				continue // a server printing logs on stdout
			}
			if m.Method != "" {
				if len(m.ID) > 0 { // a request to us; nothing is supported
					reply, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": m.ID,
						"error": map[string]any{"code": -32601, "message": "not supported"}})
					c.stdin.Write(append(reply, '\n'))
				}
				continue
			}
			if string(m.ID) == fmt.Sprint(body["id"]) {
				*want = m
				return nil
			}
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (c *Client) post(ctx context.Context, raw []byte, id any, want *message) error {
	req, err := http.NewRequestWithContext(ctx, "POST", c.server.URL, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if c.server.Auth != nil {
		token, err := c.server.Auth(ctx, false)
		if err != nil {
			return err
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
	}
	for k, v := range c.server.Headers {
		req.Header.Set(k, v)
	}
	if c.session != "" {
		req.Header.Set("Mcp-Session-Id", c.session)
	}
	// A redirect could carry the headers to another host.
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized {
		if c.server.Auth != nil {
			// The next connection tries a fresh token.
			c.server.Auth(ctx, true)
		}
		return ErrAuth
	}
	if resp.StatusCode == http.StatusNotFound && c.session != "" {
		return ErrBroken
	}
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("the MCP server returned %s", resp.Status)
	}
	if s := resp.Header.Get("Mcp-Session-Id"); s != "" {
		c.session = s
	}
	if want == nil {
		return nil
	}
	body := io.LimitReader(resp.Body, 32<<20)
	if kind, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type")); kind != "text/event-stream" {
		return json.NewDecoder(body).Decode(want)
	}
	sc := bufio.NewScanner(body)
	sc.Buffer(make([]byte, 64<<10), 32<<20)
	for sc.Scan() {
		data, ok := strings.CutPrefix(sc.Text(), "data:")
		var m message
		if ok && json.Unmarshal([]byte(data), &m) == nil && m.Method == "" && string(m.ID) == fmt.Sprint(id) {
			*want = m
			return nil
		}
	}
	return errors.New("the MCP server closed the stream without a reply")
}

func (c *Client) request(ctx context.Context, method string, params any) (json.RawMessage, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.next++
	var reply message
	err := c.send(ctx, map[string]any{"jsonrpc": "2.0", "id": c.next, "method": method, "params": params}, &reply)
	if err != nil {
		return nil, err
	}
	if reply.Error != nil {
		return nil, errors.New("MCP: " + reply.Error.Message)
	}
	return reply.Result, nil
}

// Tools lists what the server offers.
func (c *Client) Tools(ctx context.Context) ([]Tool, error) {
	var all []Tool
	cursor := ""
	for range 20 {
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		raw, err := c.request(ctx, "tools/list", params)
		if err != nil {
			return nil, err
		}
		var page struct {
			Tools []Tool `json:"tools"`
			Next  string `json:"nextCursor"`
		}
		if err := json.Unmarshal(raw, &page); err != nil {
			return nil, err
		}
		all = append(all, page.Tools...)
		if cursor = page.Next; cursor == "" {
			break
		}
	}
	return all, nil
}

// Call runs a tool and returns its text. A tool that reports failure returns
// the text and an error.
func (c *Client) Call(ctx context.Context, name string, args map[string]any) (string, error) {
	raw, err := c.request(ctx, "tools/call", map[string]any{"name": name, "arguments": args})
	if err != nil {
		return "", err
	}
	var out struct {
		Content []struct {
			Type     string `json:"type"`
			Text     string `json:"text"`
			Resource struct {
				Text string `json:"text"`
			} `json:"resource"`
		} `json:"content"`
		Structured json.RawMessage `json:"structuredContent"`
		IsError    bool            `json:"isError"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", err
	}
	var parts []string
	for _, p := range out.Content {
		switch {
		case p.Type == "text":
			parts = append(parts, p.Text)
		case p.Resource.Text != "":
			parts = append(parts, p.Resource.Text)
		default:
			parts = append(parts, "["+p.Type+" content is not supported by DeepGo yet]")
		}
	}
	if len(parts) == 0 && len(out.Structured) > 0 {
		parts = append(parts, string(out.Structured))
	}
	text := strings.Join(parts, "\n")
	if out.IsError {
		return text, errors.New("the tool reported an error")
	}
	return text, nil
}

// tail keeps the end of a server's stderr for error messages.
type tail struct {
	mu   sync.Mutex
	data []byte
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.data = append(t.data, p...)
	t.data = t.data[max(0, len(t.data)-2000):]
	return len(p), nil
}

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.TrimSpace(string(t.data))
}

// Resources lists what the server lets a client read.
func (c *Client) Resources(ctx context.Context) (string, error) {
	raw, err := c.request(ctx, "resources/list", map[string]any{})
	return string(raw), err
}

// Read returns the text of one resource.
func (c *Client) Read(ctx context.Context, uri string) (string, error) {
	raw, err := c.request(ctx, "resources/read", map[string]any{"uri": uri})
	if err != nil {
		return "", err
	}
	var out struct {
		Contents []struct {
			Text string `json:"text"`
		} `json:"contents"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", err
	}
	var parts []string
	for _, p := range out.Contents {
		parts = append(parts, p.Text)
	}
	return strings.Join(parts, "\n"), nil
}
