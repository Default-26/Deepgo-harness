package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"deepgo/internal/llm"
	"deepgo/internal/mcp"
)

type mcpConfig struct {
	Servers map[string]mcp.Server `json:"mcpServers"`
}

type mcpState struct {
	server mcp.Server
	client *mcp.Client
	tools  []mcp.Tool
	err    string
	auth   bool // the server wants a sign-in
}

// MCPStatus is what the panel shows for one server.
type MCPStatus struct {
	Name  string `json:"name"`
	State string `json:"state"` // connecting, connected, failed, sign-in, disabled
	Tools int    `json:"tools"`
	Error string `json:"error,omitempty"`
}

var notToolName = regexp.MustCompile(`[^A-Za-z0-9_-]+`)

// toolName is how a server's tool is offered to the model.
func toolName(server, tool string) string {
	n := "mcp__" + notToolName.ReplaceAllString(server, "_") + "__" + notToolName.ReplaceAllString(tool, "_")
	return n[:min(len(n), 64)]
}

// connectMCP (re)connects every configured server in the background. Callers
// hold mu.
func (a *App) connectMCP() {
	for _, st := range a.mcp {
		if st.client != nil {
			st.client.Close()
		}
	}
	a.mcp = map[string]*mcpState{}
	for name, server := range a.mcpConfig.Servers {
		st := &mcpState{server: server}
		a.mcp[name] = st
		if !server.Disabled {
			go a.dial(name, st)
		}
	}
}

func (a *App) dial(name string, st *mcpState) {
	// npx and uvx may download the server on first use.
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	server := st.server
	if server.URL != "" {
		server.Auth = a.tokenSource(server.URL)
	}
	client, err := mcp.Connect(ctx, server)
	var list []mcp.Tool
	if err == nil {
		if list, err = client.Tools(ctx); err != nil {
			client.Close()
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.mcp[name] != st { // the configuration changed meanwhile
		if err == nil {
			client.Close()
		}
		return
	}
	if err != nil {
		st.err, st.auth = err.Error(), errors.Is(err, mcp.ErrAuth)
		return
	}
	st.client, st.tools, st.err = client, list, ""
}

// mcpTools lists the tools of the connected servers. Callers hold mu.
func (a *App) mcpTools() (out []llm.Tool) {
	seen := map[string]bool{}
	for _, name := range slices.Sorted(maps.Keys(a.mcp)) {
		for _, t := range a.mcp[name].tools {
			full := toolName(name, t.Name)
			if seen[full] {
				continue
			}
			seen[full] = true
			schema := t.InputSchema
			if schema == nil {
				schema = map[string]any{"type": "object", "properties": map[string]any{}}
			}
			out = append(out, llm.Tool{Name: full, Description: clip(t.Description, 4000), Parameters: schema})
		}
	}
	return out
}

// callMCP runs one MCP tool. It is called without mu.
func (a *App) callMCP(ctx context.Context, full, raw string, approve func(context.Context, string, string) (bool, error)) (string, error) {
	var args map[string]any
	if err := json.Unmarshal([]byte(raw), &args); err != nil {
		return "", fmt.Errorf("invalid arguments: %w", err)
	}
	a.mu.Lock()
	var name, tool string
	var st *mcpState
	for n, s := range a.mcp {
		for _, t := range s.tools {
			if toolName(n, t.Name) == full {
				name, tool, st = n, t.Name, s
			}
		}
	}
	var client *mcp.Client
	if st != nil {
		client = st.client
	}
	a.mu.Unlock()
	if client == nil {
		return "", errors.New("this MCP tool is not connected")
	}
	if approve != nil {
		ok, err := approve(ctx, "run "+tool+" on the MCP server "+name, clip(raw, 2000))
		if err != nil {
			return "", err
		}
		if !ok {
			return "", errors.New("the user rejected this operation")
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	out, err := client.Call(ctx, tool, args)
	// A lost or half-read connection cannot be used again. The call is not
	// repeated, since it may already have run.
	if errors.Is(err, mcp.ErrBroken) || ctx.Err() != nil {
		a.mu.Lock()
		if a.mcp[name] == st {
			client.Close()
			next := &mcpState{server: st.server, tools: st.tools}
			a.mcp[name] = next
			go a.dial(name, next)
		}
		a.mu.Unlock()
	}
	return clip(out, 60000), err
}

func mask(m map[string]string) map[string]string {
	if m == nil {
		return nil
	}
	out := map[string]string{}
	for k := range m {
		out[k] = hidden
	}
	return out
}

// MCP returns the configuration with secrets hidden, and each server's state.
func (a *App) MCP() (string, []MCPStatus) {
	a.mu.Lock()
	defer a.mu.Unlock()
	cfg := mcpConfig{Servers: map[string]mcp.Server{}}
	list := []MCPStatus{}
	for _, name := range slices.Sorted(maps.Keys(a.mcpConfig.Servers)) {
		s := a.mcpConfig.Servers[name]
		s.Env, s.Headers = mask(s.Env), mask(s.Headers)
		cfg.Servers[name] = s
		status := MCPStatus{Name: name, State: "connecting"}
		if st := a.mcp[name]; st != nil {
			status.Tools, status.Error = len(st.tools), st.err
			switch {
			case s.Disabled:
				status.State = "disabled"
			case st.auth:
				status.State = "sign-in"
			case st.err != "":
				status.State = "failed"
			case st.client != nil:
				status.State = "connected"
			}
		}
		list = append(list, status)
	}
	text := ""
	if len(cfg.Servers) > 0 {
		b, _ := json.MarshalIndent(cfg, "", "  ")
		text = string(b)
	}
	return text, list
}

// SaveMCP replaces the MCP configuration and reconnects.
func (a *App) SaveMCP(text string) error {
	var cfg mcpConfig
	if strings.TrimSpace(text) != "" {
		if err := json.Unmarshal([]byte(text), &cfg); err != nil {
			return fmt.Errorf("invalid JSON: %w", err)
		}
		if cfg.Servers == nil {
			return errors.New(`the JSON needs an "mcpServers" object`)
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for name, s := range cfg.Servers {
		old := a.mcpConfig.Servers[name]
		// Stored secrets stay with the program or address they were entered for.
		same := old.URL == s.URL && old.Command == s.Command && slices.Equal(old.Args, s.Args)
		for _, pair := range [][2]map[string]string{{s.Env, old.Env}, {s.Headers, old.Headers}} {
			for k, v := range pair[0] {
				if v != hidden {
					continue
				}
				if !same || pair[1][k] == "" {
					return fmt.Errorf("%s: enter the value of %s again", name, k)
				}
				pair[0][k] = pair[1][k]
			}
		}
		if s.Command == "" && s.URL == "" {
			return fmt.Errorf(`%s: set "command" or "url"`, name)
		}
	}
	a.mcpConfig = cfg
	a.writeFile("mcp.json", a.mcpConfig)
	a.connectMCP()
	return nil
}

var resourceTools = []llm.Tool{
	{Name: "list_mcp_resources", Description: "List the resources of the connected MCP servers.",
		Parameters: map[string]any{"type": "object", "properties": map[string]any{}}},
	{Name: "read_mcp_resource", Description: "Read one resource of an MCP server.",
		Parameters: map[string]any{"type": "object", "required": []string{"server", "uri"}, "properties": map[string]any{
			"server": map[string]any{"type": "string"}, "uri": map[string]any{"type": "string"}}}},
}

// resource serves the two MCP resource tools. It is called without mu.
func (a *App) resource(ctx context.Context, name, raw string, approve func(context.Context, string, string) (bool, error)) (string, error) {
	var in struct{ Server, URI string }
	if err := json.Unmarshal([]byte(raw), &in); err != nil {
		return "", err
	}
	a.mu.Lock()
	clients := map[string]*mcp.Client{}
	for n, st := range a.mcp {
		if st.client != nil {
			clients[n] = st.client
		}
	}
	a.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	if name == "list_mcp_resources" {
		var b strings.Builder
		for _, n := range slices.Sorted(maps.Keys(clients)) {
			list, err := clients[n].Resources(ctx)
			if err != nil {
				list = err.Error() // many servers have no resources
			}
			b.WriteString(n + ": " + list + "\n")
		}
		return clip(b.String(), 30000), nil
	}
	client := clients[in.Server]
	if client == nil {
		return "", errors.New("no connected MCP server named " + in.Server)
	}
	if approve != nil {
		ok, err := approve(ctx, "read a resource of the MCP server "+in.Server, clip(in.URI, 1000))
		if err != nil {
			return "", err
		}
		if !ok {
			return "", errors.New("the user rejected this operation")
		}
	}
	out, err := client.Read(ctx, in.URI)
	return clip(out, 60000), err
}
