package app

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"time"

	"deepgo/internal/tools"
)

// settingsData is what the UI's settings pages are drawn from: every namespace
// with its schema and default values.
//
//go:embed data/settings.describe.json
var settingsData []byte

const settingsFile = "settings.json"

// section is what the user changed in one namespace.
type section struct {
	Revision int            `json:"revision"`
	User     map[string]any `json:"user"`
}

type settingsOp struct {
	Op    string   `json:"op"`
	Path  []string `json:"path"`
	Value any      `json:"value"`
}

// overlay returns base with the fields of top laid over it, object by object.
func overlay(base, top map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range base {
		out[k] = v
	}
	for k, v := range top {
		below, a := out[k].(map[string]any)
		above, b := v.(map[string]any)
		if a && b {
			out[k] = overlay(below, above)
		} else {
			out[k] = v
		}
	}
	return out
}

// describeSettings returns the described namespaces with the user's changes.
func (a *App) describeSettings() (map[string]any, []any, error) {
	var doc map[string]any
	if err := json.Unmarshal(settingsData, &doc); err != nil {
		return nil, nil, err
	}
	list, _ := doc["namespaces"].([]any)
	for _, item := range list {
		view, _ := item.(map[string]any)
		name, _ := view["ns"].(string)
		if s := a.prefs[name]; s != nil {
			base, _ := view["value"].(map[string]any)
			view["value"], view["user"], view["revision"] = overlay(base, s.User), s.User, s.Revision
		}
	}
	return doc, list, nil
}

func (a *App) settingsView(name string) (map[string]any, error) {
	_, list, err := a.describeSettings()
	if err != nil {
		return nil, err
	}
	for _, item := range list {
		if view, _ := item.(map[string]any); view["ns"] == name {
			return view, nil
		}
	}
	return nil, fmt.Errorf("unknown settings namespace %q", name)
}

// settingsCall serves the settings/ methods. Callers hold mu.
func (a *App) settingsCall(method string, raw json.RawMessage) (any, error) {
	switch method {
	case "settings/describe":
		doc, _, err := a.describeSettings()
		return doc, err
	case "settings/openSettingsDocument":
		if a.cfg.Open == nil {
			return nil, ErrUnsupported
		}
		path := filepath.Join(a.cfg.Dir, settingsFile)
		if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
			a.writeFile(settingsFile, a.prefs)
		}
		if err := a.cfg.Open(path); err != nil {
			return nil, err
		}
		return M{"opened": true}, nil
	}
	var in struct {
		NS       string         `json:"ns"`
		Patch    map[string]any `json:"patch"`
		Section  map[string]any `json:"section"`
		Ops      []settingsOp   `json:"ops"`
		Expected *int           `json:"expectedRevision"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, fmt.Errorf("bad arguments: %w", err)
	}
	if _, err := a.settingsView(in.NS); err != nil {
		return nil, err
	}
	s := a.prefs[in.NS]
	if s == nil {
		s = &section{}
	}
	if in.Expected != nil && *in.Expected != s.Revision {
		return nil, errors.New("these settings changed elsewhere; reload and try again")
	}
	next := overlay(s.User, nil)
	switch method {
	case "settings/update":
		next = overlay(next, in.Patch)
	case "settings/replace":
		next = overlay(in.Section, nil)
	case "settings/mutate":
		for _, op := range in.Ops {
			if len(op.Path) == 0 || (op.Op != "set" && op.Op != "unset") {
				return nil, errors.New("invalid settings edit")
			}
			at := next
			for _, key := range op.Path[:len(op.Path)-1] {
				child, _ := at[key].(map[string]any)
				// Copied, so a later invalid edit leaves the stored section alone.
				child = overlay(child, nil)
				at[key], at = child, child
			}
			if last := op.Path[len(op.Path)-1]; op.Op == "set" {
				at[last] = op.Value
			} else {
				delete(at, last)
			}
		}
	default:
		return nil, ErrUnsupported
	}
	if in.NS == piNS {
		// Refuse a provider DeepGo could not call, rather than hide it later.
		added, _ := next["providers"].(map[string]any)
		for id, p := range added {
			if reflect.DeepEqual(a.uiProviderSettings()[id], p) {
				continue
			}
			if _, err := a.uiProvider(id, p); err != nil {
				return nil, err
			}
		}
		defer a.emit("llm/adapters-updated")
	}
	a.prefs[in.NS] = &section{Revision: s.Revision + 1, User: next}
	a.writeFile(settingsFile, a.prefs)
	a.emit("settings/document-updated", in.NS)
	return a.settingsView(in.NS)
}

// pref returns what the user set at a dotted path, or nil.
func (a *App) pref(ns, path string) any {
	s := a.prefs[ns]
	if s == nil {
		return nil
	}
	var v any = s.User
	for _, key := range strings.Split(path, ".") {
		m, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = m[key]
	}
	return v
}

// prefInt returns the user's number within [1, most], or def.
func (a *App) prefInt(ns, path string, def, most int) int {
	if n, ok := a.pref(ns, path).(float64); ok && n >= 1 {
		return int(min(n, float64(most)))
	}
	return def
}

func (a *App) prefString(ns, path string) string {
	s, _ := a.pref(ns, path).(string)
	return s
}

// defaultMode is the permission mode new sessions start in.
func (a *App) defaultMode() string {
	if m := a.prefString("permission", "defaultPreset"); tools.ValidMode(m) {
		return m
	}
	return tools.WorkspaceWrite
}

func (a *App) prefMillis(ns, path string) time.Duration {
	return time.Duration(a.prefInt(ns, path, 0, 24*60*60*1000)) * time.Millisecond
}
