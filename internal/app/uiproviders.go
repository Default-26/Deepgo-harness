package app

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"deepgo/internal/llm"
)

// The UI's own Models page stores a provider in the llm-pi-ai settings and its
// key as a named credential. This file turns those into providers DeepGo calls.

const piNS = "llm-pi-ai"

// configurableData names the catalog providers and their default addresses.
//
//go:embed data/llm.listConfigurableProviders.json
var configurableData []byte

type uiModel struct {
	ID            string `json:"id"`
	ContextWindow int    `json:"contextWindow"`
}

type uiProvider struct {
	DisplayName string    `json:"displayName"`
	APIKeyEnv   string    `json:"apiKeyEnv"`
	API         string    `json:"api"`
	BaseURL     string    `json:"baseURL"`
	Models      []uiModel `json:"models"`
}

// resolveEndpoint picks the wire format and address for a provider the UI
// describes; id is its catalog name or the one the user chose.
func resolveEndpoint(id, api, base string) (format, address string, err error) {
	if base == "" {
		var list []struct {
			Provider       string `json:"provider"`
			DefaultBaseURL string `json:"defaultBaseURL"`
		}
		if err := json.Unmarshal(configurableData, &list); err != nil {
			return "", "", err
		}
		for _, p := range list {
			if p.Provider == id {
				base = p.DefaultBaseURL
			}
		}
	}
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return "", "", fmt.Errorf("%s needs a base URL starting with http:// or https://", id)
	}
	if id == "openai-codex" || id == "github-copilot" {
		return "", "", fmt.Errorf("DeepGo cannot sign in to %s yet", id)
	}
	google := u.Host == "generativelanguage.googleapis.com"
	switch {
	case google:
		// Google's OpenAI-compatible route.
		if !strings.HasSuffix(u.Path, "/openai") {
			base = strings.TrimRight(base, "/") + "/openai"
		}
		format = llm.OpenAI
	case api == "openai-completions":
		format = llm.OpenAI
	case api == "openai-responses":
		format = llm.Responses
	case api == "anthropic-messages":
		format = llm.Anthropic
	case api != "":
		return "", "", fmt.Errorf("DeepGo does not speak the %s protocol; use an OpenAI or Anthropic compatible address", api)
	case slices.Contains([]string{"anthropic", "minimax", "minimax-cn", "fireworks", "kimi-coding"}, id):
		format = llm.Anthropic
	default:
		format = llm.OpenAI
	}
	return format, base, nil
}

// secret returns a named credential, stored here or set in the environment.
func (a *App) secret(ref string) string {
	if ref == "" {
		return ""
	}
	if strings.EqualFold(ref, officialRef) {
		key, _ := a.apiKey()
		return key
	}
	if v := a.keys[ref]; v != "" {
		return v
	}
	return os.Getenv(ref)
}

func (a *App) uiProvider(id string, raw any) (Provider, error) {
	var in uiProvider
	if err := convert(raw, &in); err != nil {
		return Provider{}, fmt.Errorf("%s: %w", id, err)
	}
	if id == official || id == "deepseek-account" {
		return Provider{}, fmt.Errorf("the provider id %q is taken", id)
	}
	format, base, err := resolveEndpoint(id, in.API, in.BaseURL)
	if err != nil {
		return Provider{}, err
	}
	p := Provider{ID: id, Name: in.DisplayName, Format: format, BaseURL: base, APIKey: a.secret(in.APIKeyEnv)}
	if p.Name == "" {
		p.Name = id
	}
	for _, m := range in.Models {
		if m.ID == "" {
			continue
		}
		p.Models = append(p.Models, m.ID)
		// The smallest declared window is safe for every model listed.
		if m.ContextWindow > 0 && (p.ContextWindow == 0 || m.ContextWindow < p.ContextWindow) {
			p.ContextWindow = m.ContextWindow
		}
	}
	if len(p.Models) == 0 {
		return Provider{}, fmt.Errorf("add at least one model to %s (or use Fetch available models)", p.Name)
	}
	return p, nil
}

func (a *App) uiProviderSettings() map[string]any {
	m, _ := a.pref(piNS, "providers").(map[string]any)
	return m
}

// allProviders lists those added with the APIs button, then those added on the
// UI's Models page. Callers hold mu.
func (a *App) allProviders() []Provider {
	out := slices.Clone(a.providers)
	settings := a.uiProviderSettings()
	for _, id := range slices.Sorted(maps.Keys(settings)) {
		if p, err := a.uiProvider(id, settings[id]); err == nil {
			out = append(out, p)
		}
	}
	return out
}

func (a *App) lookupProvider(id string) *Provider {
	for _, p := range a.allProviders() {
		if p.ID == id {
			return &p
		}
	}
	return nil
}

// discoverModels answers the Models page's "Fetch available models". It takes
// mu itself, and not while the provider is being asked.
func (a *App) discoverModels(raw json.RawMessage) (any, error) {
	var in struct {
		Request struct {
			Provider string `json:"provider"`
			BaseURL  string `json:"baseURL"`
			API      string `json:"api"`
			APIKey   string `json:"apiKey"`
		} `json:"request"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, fmt.Errorf("bad arguments: %w", err)
	}
	r := in.Request
	if r.Provider == "" && r.BaseURL == "" {
		return nil, errors.New("enter a base URL first")
	}
	a.mu.Lock()
	var saved uiProvider
	if s, ok := a.uiProviderSettings()[r.Provider]; ok {
		convert(s, &saved)
	}
	id := r.Provider
	if r.API == "" {
		r.API = saved.API
	}
	// A stored key only goes to the address it was saved with.
	if r.APIKey == "" && (r.BaseURL == "" || r.BaseURL == saved.BaseURL) {
		ref := saved.APIKeyEnv
		if ref == "" && r.BaseURL == "" {
			ref = strings.ToUpper(strings.ReplaceAll(id, "-", "_")) + "_API_KEY"
		}
		r.APIKey = a.secret(ref)
	}
	if r.BaseURL == "" {
		r.BaseURL = saved.BaseURL
	}
	a.mu.Unlock()
	format, base, err := resolveEndpoint(id, r.API, r.BaseURL)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	ids, err := Provider{Format: format, BaseURL: base, APIKey: strings.TrimSpace(r.APIKey)}.client().Models(ctx)
	if err != nil {
		return nil, err
	}
	out := []M{}
	for _, m := range ids {
		out = append(out, M{"id": m})
	}
	return out, nil
}

// configurable is the catalog plus the providers the user described by hand.
func (a *App) configurable() ([]any, error) {
	var out []any
	if err := json.Unmarshal(configurableData, &out); err != nil {
		return nil, err
	}
	listed := map[any]bool{}
	for _, item := range out {
		if p, ok := item.(map[string]any); ok {
			listed[p["provider"]] = true
		}
	}
	settings := a.uiProviderSettings()
	for _, id := range slices.Sorted(maps.Keys(settings)) {
		if listed[id] {
			continue
		}
		var p uiProvider
		convert(settings[id], &p)
		name := p.DisplayName
		if name == "" {
			name = id
		}
		out = append(out, M{"provider": id, "displayName": name, "settingsNs": piNS, "settingsPath": []string{"providers", id}, "declared": true})
	}
	return out, nil
}
