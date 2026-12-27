package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"deepgo/internal/llm"
)

// Search is the web search service the user chose.
type Search struct {
	Service string `json:"service"` // tavily, brave or searxng
	Key     string `json:"key,omitempty"`
	URL     string `json:"url,omitempty"` // searxng
	HasKey  bool   `json:"hasKey,omitempty"`
}

var searchTool = llm.Tool{Name: "web_search", Description: "Search the web. Returns titles, addresses and short extracts; read a page with web_fetch.",
	Parameters: map[string]any{"type": "object", "required": []string{"query"}, "properties": map[string]any{
		"query": map[string]any{"type": "string"}}}}

var searchBase = map[string]string{"tavily": "https://api.tavily.com/search", "brave": "https://api.search.brave.com/res/v1/web/search"}

// SearchSettings returns the settings without the key.
func (a *App) SearchSettings() Search {
	a.mu.Lock()
	defer a.mu.Unlock()
	s := a.search
	s.HasKey, s.Key = s.Key != "", ""
	return s
}

// SaveSearch stores the settings; an empty key keeps the one for the same service.
func (a *App) SaveSearch(s Search) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	s.Key, s.URL, s.HasKey = strings.TrimSpace(s.Key), strings.TrimRight(strings.TrimSpace(s.URL), "/"), false
	switch s.Service {
	case "":
		s = Search{}
	case "tavily", "brave":
		s.URL = ""
		if s.Key == "" && a.search.Service == s.Service {
			s.Key = a.search.Key
		}
		if s.Key == "" {
			return errors.New("enter the API key of the search service")
		}
	case "searxng":
		s.Key = ""
		if u, err := url.Parse(s.URL); err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
			return errors.New("enter the address of your SearXNG server")
		}
	default:
		return errors.New("unknown search service")
	}
	a.search = s
	a.writeFile("search.json", s)
	return nil
}

func webSearch(ctx context.Context, cfg Search, raw string) (string, error) {
	var in struct {
		Query string `json:"query"`
	}
	if err := json.Unmarshal([]byte(raw), &in); err != nil || strings.TrimSpace(in.Query) == "" {
		return "", errors.New("a query is required")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	method, target, body := "GET", searchBase[cfg.Service], io.Reader(nil)
	switch cfg.Service {
	case "tavily":
		data, _ := json.Marshal(M{"query": in.Query, "max_results": 8})
		method, body = "POST", strings.NewReader(string(data))
	case "brave":
		target += "?count=8&q=" + url.QueryEscape(in.Query)
	case "searxng":
		target = cfg.URL + "/search?format=json&q=" + url.QueryEscape(in.Query)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	switch cfg.Service {
	case "tavily":
		req.Header.Set("Authorization", "Bearer "+cfg.Key)
	case "brave":
		req.Header.Set("X-Subscription-Token", cfg.Key)
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", fmt.Errorf("the search service returned %s", resp.Status)
	}
	type hit struct{ Title, URL, Content, Description string }
	var out struct {
		Results []hit
		Web     struct{ Results []hit }
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&out); err != nil {
		return "", fmt.Errorf("unexpected search reply: %w", err)
	}
	hits := append(out.Results, out.Web.Results...)
	var b strings.Builder
	for i, h := range hits[:min(len(hits), 8)] {
		fmt.Fprintf(&b, "%d. %s\n%s\n%s\n\n", i+1, h.Title, h.URL, clip(h.Content+h.Description, 600))
	}
	if b.Len() == 0 {
		return "No results.", nil
	}
	return b.String(), nil
}
