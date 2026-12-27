package app

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"deepgo/internal/llm"
)

type skill struct{ name, description, dir, body string }

// skills finds SKILL.md folders in the project and in the user's home. A
// project skill wins over a personal one of the same name.
func (a *App) skills(cwd string) (out []skill) {
	seen := map[string]bool{}
	for _, root := range []string{
		filepath.Join(cwd, ".agents", "skills"), filepath.Join(cwd, ".claude", "skills"), filepath.Join(cwd, ".dsh", "skills"),
		filepath.Join(a.cfg.UserHome, ".agents", "skills"), filepath.Join(a.cfg.UserHome, ".claude", "skills"),
	} {
		entries, _ := os.ReadDir(root)
		for _, e := range entries {
			dir := filepath.Join(root, e.Name())
			path := filepath.Join(dir, "SKILL.md")
			// Only a regular file: a symlink could pull private data in.
			info, err := os.Lstat(path)
			if err != nil || !info.Mode().IsRegular() || info.Size() > 128<<10 {
				continue
			}
			data, err := os.ReadFile(path)
			if err != nil {
				continue
			}
			s := skill{name: e.Name(), dir: dir, body: string(data)}
			if front, _, ok := strings.Cut(strings.TrimPrefix(strings.ReplaceAll(s.body, "\r\n", "\n"), "---\n"), "\n---"); ok &&
				strings.HasPrefix(s.body, "---") {
				for _, line := range strings.Split(front, "\n") {
					k, v, _ := strings.Cut(line, ":")
					switch k {
					case "name":
						s.name = strings.Trim(strings.TrimSpace(v), `"'`)
					case "description":
						s.description = strings.Trim(strings.TrimSpace(v), `"'>|`)
					}
				}
			}
			if !seen[s.name] && len(out) < 100 {
				seen[s.name] = true
				out = append(out, s)
			}
		}
	}
	return out
}

var skillTool = llm.Tool{Name: "skill", Description: "Load the instructions of one of the listed skills before doing a task it covers.",
	Parameters: map[string]any{"type": "object", "required": []string{"name"},
		"properties": map[string]any{"name": map[string]any{"type": "string", "description": "Skill name."}}}}

func (a *App) loadSkill(cwd, raw string) (string, error) {
	var in struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal([]byte(raw), &in); err != nil {
		return "", err
	}
	for _, s := range a.skills(cwd) {
		if s.name == in.Name {
			return "Skill folder: " + s.dir + "\n\n" + s.body, nil
		}
	}
	return "", errors.New("no skill named " + in.Name)
}
