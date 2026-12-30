// Package tools implements the file and shell tools offered to the model.
package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"deepgo/internal/llm"
)

// Permission modes, ordered from narrowest to widest.
const (
	ReadOnly       = "read-only"
	WorkspaceWrite = "workspace-write"
	FullAccess     = "danger-full-access"
)

var rank = map[string]int{ReadOnly: 0, WorkspaceWrite: 1, FullAccess: 2}

// ValidMode reports whether m names a permission mode.
func ValidMode(m string) bool { _, ok := rank[m]; return ok }

const maxOutput = 64 << 10 // bytes of tool output given to the model

// Env is the context one tool call runs in.
type Env struct {
	Workspace string
	// Private is a directory the model must never read or write.
	Private string
	Mode    string
	// Approve asks the user and blocks until they answer.
	Approve func(ctx context.Context, reason, detail string) (bool, error)
	// Files remembers what the model has seen, so it cannot overwrite blind.
	Files *Files
	// Jobs holds background commands.
	Jobs *Jobs
	// Timeout and MaxTimeout bound a foreground command; zero means the
	// built-in 2 and 10 minutes.
	Timeout, MaxTimeout time.Duration
}

type args struct {
	Command     string  `json:"command"`
	Workdir     string  `json:"workdir"`
	TimeoutMs   float64 `json:"timeoutMs"`
	Interactive bool    `json:"interactive"`
	Input       string  `json:"input"`
	FilePath    string  `json:"file_path"`
	Content     string  `json:"content"`
	OldString   string  `json:"old_string"`
	NewString   string  `json:"new_string"`
	ReplaceAll  bool    `json:"replace_all"`
	Offset      int     `json:"offset"`
	Limit       int     `json:"limit"`
	Pattern     string  `json:"pattern"`
	Path        string  `json:"path"`
	Include     string  `json:"include"`
	Sandbox     string  `json:"sandbox_permissions"`
	Justify     string  `json:"justification"`
	Description string  `json:"description"`
	Background  bool    `json:"run_in_background"`
	JobID       string  `json:"job_id"`
	WaitMs      float64 `json:"waitMs"`
	URL         string  `json:"url"`
}

func obj(required []string, props map[string]any) map[string]any {
	return map[string]any{"type": "object", "properties": props, "required": required}
}

func str(d string) map[string]any { return map[string]any{"type": "string", "description": d} }
func num(d string) map[string]any { return map[string]any{"type": "number", "description": d} }

// Definitions lists the tools. Names and arguments match the harness the UI
// was built for, so it renders each call correctly.
func Definitions() []llm.Tool {
	escalate := func(p map[string]any) map[string]any {
		p["sandbox_permissions"] = map[string]any{"type": "string", "enum": []string{WorkspaceWrite, FullAccess},
			"description": "Wider access for a one-shot retry of an operation that was just denied; asks the user."}
		p["justification"] = str("Required with sandbox_permissions: one sentence telling the user why.")
		return p
	}
	boolean := func(d string) map[string]any { return map[string]any{"type": "boolean", "description": d} }
	return []llm.Tool{
		{Name: "bash", Description: "Run a bash command in the workspace. Each call is a new shell. Long output keeps its start and end.", Parameters: obj([]string{"command"}, escalate(map[string]any{
			"command": str("The command to run."), "description": str("What the command does, in 5-10 words."),
			"workdir": str("Working directory; defaults to the workspace."), "timeoutMs": num("Timeout in milliseconds, default 120000, max 600000."),
			"run_in_background": boolean("For servers and long tasks: return a job id at once. Read it with job_output, stop it with job_kill."),
			"interactive":       boolean("With run_in_background: keep input open, for a shell or REPL driven with job_input.")}))},
		{Name: "job_output", Description: "Read new output of a background job.", Parameters: obj([]string{"job_id"}, map[string]any{
			"job_id": str("Job id."), "waitMs": num("Wait up to this long for the job to finish, max 60000.")})},
		{Name: "job_input", Description: "Type into an interactive background job and read what it prints. End a line with \n.",
			Parameters: obj([]string{"job_id", "input"}, map[string]any{"job_id": str("Job id."), "input": str("Text to type."),
				"waitMs": num("Wait up to this long for it to finish, max 60000.")})},
		{Name: "job_kill", Description: "Stop a background job.", Parameters: obj([]string{"job_id"}, map[string]any{"job_id": str("Job id.")})},
		{Name: "read", Description: "Read a text file with line numbers.", Parameters: obj([]string{"file_path"}, map[string]any{
			"file_path": str("Path to read."), "offset": num("1-based first line."), "limit": num("Maximum lines, default 2000.")})},
		{Name: "write", Description: "Create or fully replace a text file. An existing file must be read first.", Parameters: obj([]string{"file_path", "content"}, escalate(map[string]any{
			"file_path": str("Path to write."), "content": str("Full file content.")}))},
		{Name: "edit", Description: "Replace literal text in a file. Read the file first. old_string must be unique unless replace_all is set.", Parameters: obj([]string{"file_path", "old_string", "new_string"}, escalate(map[string]any{
			"file_path": str("Path to edit."), "old_string": str("Text to replace, without line numbers."), "new_string": str("Replacement."),
			"replace_all": boolean("Replace every match.")}))},
		{Name: "glob", Description: "Find files by glob pattern (supports ** and {a,b}), newest first. Respects .gitignore.", Parameters: obj([]string{"pattern"}, map[string]any{
			"pattern": str("Glob pattern."), "path": str("Directory to search.")})},
		{Name: "grep", Description: "Search file contents with a regular expression (RE2). Results are grouped by file. Respects .gitignore.", Parameters: obj([]string{"pattern"}, map[string]any{
			"pattern": str("Regular expression."), "path": str("File or directory."), "include": str("Filename glob filter, e.g. *.go or *.{js,ts}.")})},
		{Name: "web_fetch", Description: "Fetch a public web page and return its text.", Parameters: obj([]string{"url"}, map[string]any{"url": str("http or https URL.")})},
		{Name: "todo_write", Description: "Record the task list for multi-step work and keep it current. Send the whole list each time.", Parameters: obj([]string{"todos"}, map[string]any{
			"todos": map[string]any{"type": "array", "items": obj([]string{"content", "status"}, map[string]any{
				"content": str("Short imperative task."), "status": map[string]any{"type": "string", "enum": []string{"pending", "in_progress", "completed"}}})}})},
	}
}

// Parallel reports whether calls to a tool may run at the same time.
func Parallel(name string) bool { return name == "read" || name == "glob" || name == "grep" }

// Run executes one tool call and returns its output.
func Run(ctx context.Context, env Env, name, raw string) (string, error) {
	var a args
	if err := json.Unmarshal([]byte(raw), &a); err != nil {
		return "", fmt.Errorf("invalid arguments: %w", err)
	}
	mode := env.Mode
	if a.Sandbox != "" && rank[a.Sandbox] > rank[mode] {
		if a.Justify == "" {
			return "", errors.New("justification is required with sandbox_permissions")
		}
		detail := a.Command
		if detail == "" {
			detail = a.FilePath
		}
		if err := ask(ctx, env, "escalate sandbox to "+a.Sandbox+": "+a.Justify, detail); err != nil {
			return "", err
		}
		mode = a.Sandbox
	}
	switch name {
	case "bash":
		return bash(ctx, env, mode, a)
	case "read":
		return read(env, a)
	case "write", "edit":
		return change(env, mode, name, a)
	case "glob", "grep":
		return search(ctx, env, name, a)
	case "job_output":
		return env.Jobs.output(ctx, a)
	case "job_input":
		return env.Jobs.input(ctx, env, mode, a)
	case "job_kill":
		return env.Jobs.kill(a.JobID)
	case "web_fetch":
		return fetch(ctx, env, mode, a.URL)
	}
	return "", fmt.Errorf("unknown tool %q", name)
}

func ask(ctx context.Context, env Env, reason, detail string) error {
	ok, err := env.Approve(ctx, reason, detail)
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("the user rejected this operation")
	}
	return nil
}

// within reports whether p is dir or lies below it.
func within(dir, p string) bool {
	rel, err := filepath.Rel(dir, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// resolve makes p absolute and follows symlinks, including for files that do
// not exist yet, so a link cannot point a write outside the workspace.
func resolve(base, p string) (string, error) {
	if p == "" {
		p = "."
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(base, p)
	}
	p = filepath.Clean(p)
	rest := ""
	for hops := 0; hops < 40; {
		real, err := filepath.EvalSymlinks(p)
		if err == nil {
			return filepath.Join(real, rest), nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		if target, lerr := os.Readlink(p); lerr == nil { // dangling link
			if !filepath.IsAbs(target) {
				target = filepath.Join(filepath.Dir(p), target)
			}
			p = filepath.Clean(target)
			hops++
			continue
		}
		rest = filepath.Join(filepath.Base(p), rest)
		p = filepath.Dir(p)
	}
	return "", errors.New("too many symbolic links")
}

func (env Env) target(p string) (string, error) {
	full, err := resolve(env.Workspace, p)
	if err != nil {
		return "", err
	}
	if env.Private != "" {
		if private, err := resolve("/", env.Private); err == nil && within(private, full) {
			return "", errors.New("this path holds harness credentials and is not accessible")
		}
	}
	return full, nil
}

// ReadBytes returns a whole file, with the same access rules as read.
func (env Env) ReadBytes(path string, limit int64) ([]byte, error) {
	full, err := env.target(path)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(full)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > limit {
		return nil, errors.New("not a regular file, or too large")
	}
	return os.ReadFile(full)
}

// Regular returns the real path of a regular file inside the workspace.
func (env Env) Regular(path string) (string, error) {
	full, err := env.target(path)
	if err != nil {
		return "", err
	}
	root, err := resolve("/", env.Workspace)
	if err != nil {
		return "", err
	}
	if !within(root, full) {
		return "", errors.New("the file is outside the workspace")
	}
	if _, err := regular(full); err != nil {
		return "", err
	}
	return full, nil
}

// WriteBytes replaces a binary file, with the same access rules as write.
func (env Env) WriteBytes(path string, data []byte) (string, error) {
	full, err := env.target(path)
	if err != nil {
		return "", err
	}
	root, err := resolve("/", env.Workspace)
	if err != nil {
		return "", err
	}
	switch {
	case env.Mode == ReadOnly:
		return "", errors.New("denied: the session is read-only")
	case env.Mode != FullAccess && !within(root, full):
		return "", errors.New("denied: path is outside the workspace")
	}
	perm := fs.FileMode(0o644)
	if info, err := regular(full); err == nil {
		perm = info.Mode().Perm()
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return "", err
	}
	return full, writeAtomic(full, data, perm)
}
