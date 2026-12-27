package app

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"strings"
	"time"

	"deepgo/internal/llm"
)

const (
	official      = "deepseek-official"
	customPrefix  = "custom-"
	defaultCustom = 128000 // context window of a provider that does not say
)

var (
	//go:embed data/models.catalog.json
	catalogData []byte
	//go:embed data/llm.listProviders.json
	providerData []byte
)

// Provider is a model API the user added.
type Provider struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	Format        string   `json:"format"` // openai or anthropic
	BaseURL       string   `json:"baseURL"`
	APIKey        string   `json:"apiKey,omitempty"`
	HasKey        bool     `json:"hasKey,omitempty"` // only in listings
	Models        []string `json:"models"`
	ContextWindow int      `json:"contextWindow,omitempty"`
}

type endpoint struct {
	client *llm.Client
	window int
}

func (e endpoint) maxTokens() int {
	limit := 64000
	if e.client.Format == llm.Anthropic {
		limit = 32000
	}
	return min(limit, e.window/4)
}

func (a *App) provider(id string) *Provider {
	for i := range a.providers {
		if a.providers[i].ID == id {
			return &a.providers[i]
		}
	}
	return nil
}

func (a *App) knownProvider(id string) bool { return id == official || a.provider(id) != nil }

// endpoint returns the client for a selection.
func (a *App) endpoint(sel Selection) (endpoint, error) {
	if p := a.provider(sel.Provider); p != nil {
		window := p.ContextWindow
		if window <= 0 {
			window = defaultCustom
		}
		return endpoint{&llm.Client{Format: p.Format, BaseURL: p.BaseURL, APIKey: p.APIKey}, window}, nil
	}
	key, _ := a.apiKey()
	if key == "" {
		return endpoint{}, errors.New("no API key: add a provider with the APIs button, or add a DeepSeek key in Settings")
	}
	window := a.cfg.ContextWindow
	if window <= 0 {
		window = defaultWindow
	}
	return endpoint{&llm.Client{BaseURL: a.cfg.BaseURL, APIKey: key}, window}, nil
}

// defaultSelection prefers DeepSeek when it has a key, else the first provider
// the user added.
func (a *App) defaultSelection() Selection {
	if key, _ := a.apiKey(); key == "" && len(a.providers) > 0 {
		return Selection{Provider: a.providers[0].ID, Model: a.providers[0].Models[0]}
	}
	return Selection{Provider: official, Model: a.cfg.DefaultModel}
}

// catalog is the model picker's content.
func (a *App) catalog() M {
	var out M
	json.Unmarshal(catalogData, &out)
	groups, _ := out["groups"].([]any)
	routable := []string{official}
	for _, p := range a.providers {
		models := []M{}
		for _, m := range p.Models {
			models = append(models, M{"id": m, "name": m})
		}
		groups = append(groups, M{"id": p.ID, "name": p.Name, "models": models})
		routable = append(routable, p.ID)
	}
	sel := a.defaultSelection()
	def := M{"provider": sel.Provider, "model": sel.Model}
	out["groups"], out["routableProviders"], out["default"], out["auxiliaryAutomatic"] = groups, routable, def, def
	return out
}

func (a *App) providerNames() []M {
	var out []M
	json.Unmarshal(providerData, &out)
	for _, p := range a.providers {
		out = append(out, M{"id": p.ID, "name": p.Name})
	}
	return out
}

// Providers lists the added providers without their keys.
func (a *App) Providers() []Provider {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := []Provider{}
	for _, p := range a.providers {
		p.HasKey, p.APIKey = p.APIKey != "", ""
		out = append(out, p)
	}
	return out
}

// complete validates p and, for a saved provider, fills in the stored key. The
// key is only reused for the address it was entered for.
func (a *App) complete(p Provider) (Provider, error) {
	p.Name, p.BaseURL, p.APIKey = strings.TrimSpace(p.Name), strings.TrimSpace(p.BaseURL), strings.TrimSpace(p.APIKey)
	u, err := url.Parse(p.BaseURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return p, errors.New("the base URL must start with http:// or https://")
	}
	if p.Format != llm.OpenAI && p.Format != llm.Anthropic {
		return p, errors.New("choose the API format")
	}
	if p.Name == "" {
		p.Name = u.Host
	}
	if old := a.provider(p.ID); old != nil && p.APIKey == "" && old.BaseURL == p.BaseURL {
		p.APIKey = old.APIKey
	}
	return p, nil
}

// SaveProvider adds p, or replaces the provider with the same id.
func (a *App) SaveProvider(p Provider) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	p, err := a.complete(p)
	if err != nil {
		return err
	}
	models := []string{}
	for _, m := range p.Models {
		if m = strings.TrimSpace(m); m != "" && !slices.Contains(models, m) {
			models = append(models, m)
		}
	}
	if len(models) == 0 {
		return errors.New("add at least one model name")
	}
	p.Models, p.HasKey = models, false
	if old := a.provider(p.ID); old != nil {
		*old = p
	} else {
		p.ID = customPrefix + UUID()
		a.providers = append(a.providers, p)
	}
	a.writeFile("providers.json", a.providers)
	return nil
}

// DeleteProvider removes a provider and its key.
func (a *App) DeleteProvider(id string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.providers = slices.DeleteFunc(a.providers, func(p Provider) bool { return p.ID == id })
	a.writeFile("providers.json", a.providers)
}

// FetchModels asks the provider which models it has.
func (a *App) FetchModels(ctx context.Context, p Provider) ([]string, error) {
	a.mu.Lock()
	p, err := a.complete(p)
	a.mu.Unlock()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	return (&llm.Client{Format: p.Format, BaseURL: p.BaseURL, APIKey: p.APIKey}).Models(ctx)
}
