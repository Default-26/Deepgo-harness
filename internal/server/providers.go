package server

import (
	_ "embed"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"deepgo/internal/app"
)

var (
	//go:embed providers.html
	providersPage []byte
	//go:embed providers.js
	providersScript []byte
	//go:embed button.js
	buttonScript []byte
)

// local serves DeepGo's own pages, which the original UI does not have. It
// reports whether it handled the request.
func (s *Server) local(w http.ResponseWriter, r *http.Request) bool {
	static := map[string]struct {
		kind string
		data []byte
	}{
		"/providers":    {"text/html; charset=utf-8", providersPage},
		"/providers.js": {"text/javascript; charset=utf-8", providersScript},
		"/deepgo.js":    {"text/javascript; charset=utf-8", buttonScript},
	}
	if f, ok := static[r.URL.Path]; ok {
		w.Header().Set("Content-Type", f.kind)
		w.Header().Set("Cache-Control", "no-cache")
		if r.URL.Path == "/providers" {
			w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'unsafe-inline'; frame-ancestors 'self'")
		}
		w.Write(f.data)
		return true
	}
	if r.URL.Path != "/providers/api" {
		return false
	}
	// A JSON content type cannot be sent cross-site without a preflight.
	if r.Method != http.MethodPost || !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		http.Error(w, "POST application/json required", http.StatusMethodNotAllowed)
		return true
	}
	var in struct {
		Action   string       `json:"action"`
		Provider app.Provider `json:"provider"`
		Config   string       `json:"config"`
		Name     string       `json:"name"`
		Search   app.Search   `json:"search"`
	}
	out := map[string]any{}
	err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&in)
	if err == nil {
		switch in.Action {
		case "list":
			out["providers"] = s.App.Providers()
		case "save":
			err = s.App.SaveProvider(in.Provider)
		case "delete":
			s.App.DeleteProvider(in.Provider.ID)
		case "models":
			out["models"], err = s.App.FetchModels(r.Context(), in.Provider)
		case "mcp":
			out["config"], out["servers"] = s.App.MCP()
		case "mcp-login":
			out["url"], err = s.App.MCPLogin(in.Name)
		case "mcp-save":
			err = s.App.SaveMCP(in.Config)
		case "search":
			out["search"] = s.App.SearchSettings()
		case "search-save":
			err = s.App.SaveSearch(in.Search)
		default:
			http.Error(w, "unknown action", http.StatusBadRequest)
			return true
		}
	}
	if err != nil {
		out = map[string]any{"error": err.Error()}
	}
	writeJSON(w, out)
	return true
}
