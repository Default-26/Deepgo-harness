package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"encoding/json"

	"deepgo/internal/mcp"
)

func (a *App) tokenFile() string { return filepath.Join(a.cfg.Dir, "mcp-tokens.json") }

// Tokens are kept by server URL, so a changed URL never receives an old one.
// Both are called with authMu held.
func (a *App) readTokens() map[string]*mcp.Token {
	out := map[string]*mcp.Token{}
	if data, err := os.ReadFile(a.tokenFile()); err == nil {
		json.Unmarshal(data, &out)
	}
	return out
}

func (a *App) writeTokens(tokens map[string]*mcp.Token) error {
	data, err := json.MarshalIndent(tokens, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(a.tokenFile(), data, 0o600)
}

func (a *App) tokenSource(url string) func(context.Context, bool) (string, error) {
	return func(ctx context.Context, renew bool) (string, error) {
		a.authMu.Lock()
		defer a.authMu.Unlock()
		tokens := a.readTokens()
		t := tokens[url]
		if t == nil {
			return "", nil
		}
		if renew || !t.Expiry.IsZero() && time.Until(t.Expiry) < time.Minute {
			if err := t.Renew(ctx); err != nil {
				return "", mcp.ErrAuth
			}
			if err := a.writeTokens(tokens); err != nil {
				return "", err
			}
		}
		return t.Access, nil
	}
}

// MCPLogin starts signing in to a configured server and returns the address
// the user has to open. The connection is made again once they have.
func (a *App) MCPLogin(name string) (string, error) {
	a.mu.Lock()
	server, ok := a.mcpConfig.Servers[name]
	a.mu.Unlock()
	if !ok || server.URL == "" {
		return "", errors.New("only servers with a url can be signed in to")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	address, wait, err := mcp.Login(ctx, server.URL)
	if err != nil {
		cancel()
		return "", err
	}
	go func() {
		defer cancel()
		token, err := wait(ctx)
		if err == nil {
			a.authMu.Lock()
			tokens := a.readTokens()
			tokens[server.URL] = token
			err = a.writeTokens(tokens)
			a.authMu.Unlock()
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.closed {
			return
		}
		if err != nil {
			if st := a.mcp[name]; st != nil {
				st.err = err.Error()
			}
			return
		}
		a.connectMCP()
	}()
	return address, nil
}
