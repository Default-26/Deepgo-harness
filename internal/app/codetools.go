package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"deepgo/internal/document"
	"deepgo/internal/llm"
	"deepgo/internal/lsp"
	"deepgo/internal/tools"
)

// readDocument is read for PDF and Office files.
func readDocument(env tools.Env, raw string) (string, error) {
	var in struct {
		Path   string `json:"file_path"`
		Offset int    `json:"offset"`
		Limit  int    `json:"limit"`
	}
	if err := json.Unmarshal([]byte(raw), &in); err != nil {
		return "", err
	}
	data, err := env.ReadBytes(in.Path, document.MaxBytes)
	if err != nil {
		return "", err
	}
	text, err := document.Text(in.Path, data)
	if err != nil {
		return "", err
	}
	lines := strings.Split(text, "\n")
	from := min(max(in.Offset-1, 0), len(lines))
	limit := in.Limit
	if limit <= 0 {
		limit = 2000
	}
	to := min(from+limit, len(lines))
	out := clip(strings.Join(lines[from:to], "\n"), 60_000)
	if to < len(lines) {
		out += fmt.Sprintf("\n[%d of %d lines; continue with offset %d]", to-from, len(lines), to+1)
	}
	return out, nil
}

var worktreeTool = llm.Tool{Name: "worktree", Description: "Work on a branch in a separate git worktree without touching the current checkout.",
	Parameters: map[string]any{"type": "object", "required": []string{"action"}, "properties": map[string]any{
		"action": map[string]any{"type": "string", "enum": []string{"create", "list", "remove"}},
		"name":   map[string]any{"type": "string", "description": "Branch and folder name for create and remove."}}}}

var worktreeName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,60}$`)

// permit asks before an action that runs programs or writes, outside Full Access.
func permit(ctx context.Context, env tools.Env, approve func(context.Context, string, string) (bool, error), reason, detail string) error {
	if env.Mode == tools.ReadOnly {
		return errors.New("not allowed in read-only mode")
	}
	if approve == nil {
		return nil
	}
	ok, err := approve(ctx, reason, detail)
	if err == nil && !ok {
		err = errors.New("the user rejected this operation")
	}
	return err
}

func worktree(ctx context.Context, env tools.Env, approve func(context.Context, string, string) (bool, error), raw string) (string, error) {
	var in struct{ Action, Name string }
	if err := json.Unmarshal([]byte(raw), &in); err != nil {
		return "", err
	}
	git := func(args ...string) (string, error) {
		ctx, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		out, err := exec.CommandContext(ctx, "git", append([]string{"-C", env.Workspace}, args...)...).CombinedOutput()
		if err != nil {
			return "", fmt.Errorf("git: %s", strings.TrimSpace(string(out)))
		}
		return string(out), nil
	}
	if in.Action == "list" {
		return git("worktree", "list")
	}
	if !worktreeName.MatchString(in.Name) || (in.Action != "create" && in.Action != "remove") {
		return "", errors.New("give create or remove and a simple name")
	}
	// Creating a worktree runs the repository's checkout hooks.
	if err := permit(ctx, env, approve, in.Action+" a git worktree", in.Name); err != nil {
		return "", err
	}
	rel := filepath.Join(".deepgo", "worktrees", in.Name)
	// A repository must not redirect this through a link to somewhere else.
	for _, part := range []string{".deepgo", filepath.Join(".deepgo", "worktrees")} {
		if info, err := os.Lstat(filepath.Join(env.Workspace, part)); err == nil && !info.IsDir() {
			return "", errors.New(part + " is not a plain folder")
		}
	}
	if in.Action == "remove" {
		// Without --force, so uncommitted work is never thrown away.
		if _, err := git("worktree", "remove", rel); err != nil {
			return "", err
		}
		return "Removed " + rel + "; its branch is kept.", nil
	}
	if _, err := git("worktree", "add", "-b", in.Name, rel); err != nil {
		return "", err
	}
	return "Created " + rel + " on a new branch " + in.Name + ". Use paths under it.", nil
}

var lspTool = llm.Tool{Name: "lsp", Description: "Ask a language server about code: errors in a file, where a symbol is defined or used, or its type. " +
	"Needs the server installed (gopls, typescript-language-server, pyright-langserver, rust-analyzer or clangd).",
	Parameters: map[string]any{"type": "object", "required": []string{"operation", "file_path"}, "properties": map[string]any{
		"operation": map[string]any{"type": "string", "enum": []string{"diagnostics", "definition", "references", "hover"}},
		"file_path": map[string]any{"type": "string"},
		"line":      map[string]any{"type": "number", "description": "1-based, for all but diagnostics."},
		"column":    map[string]any{"type": "number", "description": "1-based."}}}}

func codeIntel(ctx context.Context, env tools.Env, approve func(context.Context, string, string) (bool, error), raw string) (string, error) {
	var in struct {
		Operation string `json:"operation"`
		Path      string `json:"file_path"`
		Line      int    `json:"line"`
		Column    int    `json:"column"`
	}
	if err := json.Unmarshal([]byte(raw), &in); err != nil {
		return "", err
	}
	data, err := env.ReadBytes(in.Path, 2<<20)
	if err != nil {
		return "", err
	}
	path := in.Path
	if !filepath.IsAbs(path) {
		path = filepath.Join(env.Workspace, path)
	}
	server, err := lsp.ServerFor(path)
	if err != nil {
		return "", err
	}
	// Language servers can run code from the project while analysing it.
	if err := permit(ctx, env, approve, "start a language server", strings.Join(server.Command, " ")+" in "+env.Workspace); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	return lsp.Query(ctx, server, env.Workspace, path, string(data), in.Operation, in.Line, in.Column)
}
