package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"deepgo/internal/document"
	"deepgo/internal/llm"
	"deepgo/internal/tools"
)

const maxPresented = 8

var presentTool = llm.Tool{Name: "present", Description: "Hand finished files in the workspace to the user: they appear as cards under your reply. " +
	"Call it once the files are final, for documents, spreadsheets, slide decks and other files the user asked for.",
	Parameters: map[string]any{"type": "object", "required": []string{"files"}, "properties": map[string]any{
		"files": map[string]any{"type": "array", "items": map[string]any{"type": "object", "required": []string{"path"}, "properties": map[string]any{
			"path":        map[string]any{"type": "string"},
			"description": map[string]any{"type": "string", "description": "A short note for the user."}}}}}}}

var writeDocumentTool = llm.Tool{Name: "write_document", Description: "Create or replace a Word, Excel or PowerPoint file. " +
	".docx takes Markdown headings, \"- \" lists, \"|\" tables, **bold** and paragraphs. " +
	".xlsx takes CSV rows, with \"## Name\" lines between sheets; a cell starting with = is a formula. " +
	".pptx takes a \"# Title\" line per slide followed by its bullet lines. Pictures and custom styling are not supported.",
	Parameters: map[string]any{"type": "object", "required": []string{"file_path", "content"}, "properties": map[string]any{
		"file_path": map[string]any{"type": "string"}, "content": map[string]any{"type": "string"}}}}

func writeDocument(env tools.Env, raw string) (string, error) {
	var in struct {
		Path    string `json:"file_path"`
		Content string `json:"content"`
	}
	if err := json.Unmarshal([]byte(raw), &in); err != nil {
		return "", err
	}
	data, err := document.Build(in.Path, in.Content)
	if err != nil {
		return "", err
	}
	full, err := env.WriteBytes(in.Path, data)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("wrote %s (%d bytes)", full, len(data)), nil
}

// present records the files for the UI to show. Callers hold mu.
func (a *App) present(s *session, env tools.Env, turn int, call llm.Block) (string, error) {
	var in struct {
		Files []struct {
			Path        string `json:"path"`
			Description string `json:"description"`
		} `json:"files"`
	}
	if err := json.Unmarshal([]byte(call.Arguments), &in); err != nil {
		return "", err
	}
	if len(in.Files) == 0 || len(in.Files) > maxPresented {
		return "", fmt.Errorf("present takes 1 to %d files", maxPresented)
	}
	files := []M{}
	var names []string
	for _, f := range in.Files {
		full, err := env.Regular(f.Path)
		if err != nil {
			return "", fmt.Errorf("cannot present %s: %w", f.Path, err)
		}
		file := M{"path": full}
		if f.Description != "" {
			file["description"] = f.Description
		}
		files, names = append(files, file), append(names, "Presented "+full)
	}
	a.append(s, "deliverables/presented", M{"turn": turn, "callId": call.ID, "files": files})
	return strings.Join(names, "\n"), nil
}

// safeToOpen lists the kinds of file whose default program only displays
// them. Anything else could run code, so only its folder is shown.
var safeToOpen = []string{".txt", ".md", ".log", ".json", ".csv", ".pdf", ".docx", ".xlsx", ".pptx",
	".png", ".jpg", ".jpeg", ".gif", ".webp"}

// DesktopHost describes this computer to the file cards.
func (a *App) DesktopHost() map[string]any {
	name, err := os.Hostname()
	if err != nil {
		name = "this computer"
	}
	manager := map[string]string{"windows": "explorer", "darwin": "finder"}[runtime.GOOS]
	if manager == "" {
		manager = "directory"
	}
	return M{"name": name, "available": a.cfg.Open != nil, "fileManager": manager}
}

// OpenPresented opens, or shows the folder of, a file a session presented.
// The path comes from the session log, never from the request.
func (a *App) OpenPresented(sessionID string, seq, index int, reveal bool) error {
	a.mu.Lock()
	s, err := a.find(sessionID)
	var path, cwd string
	if err == nil {
		cwd = s.Cwd
		if seq >= 0 && seq < len(s.events) && s.events[seq].Type == "deliverables/presented" {
			files, _ := s.events[seq].Data["files"].([]any)
			if index >= 0 && index < len(files) {
				file, _ := files[index].(map[string]any)
				path, _ = file["path"].(string)
			}
		}
	}
	a.mu.Unlock()
	if err != nil {
		return err
	}
	if path == "" || a.cfg.Open == nil {
		return errors.New("there is no such presented file")
	}
	full, err := tools.Env{Workspace: cwd, Private: a.cfg.Dir}.Regular(path)
	if err != nil {
		return err
	}
	if reveal || !slices.Contains(safeToOpen, strings.ToLower(filepath.Ext(full))) {
		full = filepath.Dir(full)
	}
	return a.cfg.Open(full)
}
