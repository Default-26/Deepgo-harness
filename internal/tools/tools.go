// Package tools implements the file and shell tools offered to the model.
package tools

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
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

const maxOutput = 64 << 10

// Env is the context one tool call runs in.
type Env struct {
	Workspace string
	// Private is a directory the model must never read or write.
	Private string
	Mode    string
	// Approve asks the user and blocks until they answer.
	Approve func(ctx context.Context, reason, detail string) (bool, error)
}

type args struct {
	Command     string  `json:"command"`
	Workdir     string  `json:"workdir"`
	TimeoutMs   float64 `json:"timeoutMs"`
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
	return []llm.Tool{
		{Name: "bash", Description: "Run a bash command in the workspace.", Parameters: obj([]string{"command"}, escalate(map[string]any{
			"command": str("The command to run."), "description": str("What the command does, in 5-10 words."),
			"workdir": str("Working directory; defaults to the workspace."), "timeoutMs": num("Timeout in milliseconds, default 120000, max 600000.")}))},
		{Name: "read", Description: "Read a text file with line numbers.", Parameters: obj([]string{"file_path"}, map[string]any{
			"file_path": str("Path to read."), "offset": num("1-based first line."), "limit": num("Maximum lines, default 2000.")})},
		{Name: "write", Description: "Create or overwrite a file.", Parameters: obj([]string{"file_path", "content"}, escalate(map[string]any{
			"file_path": str("Path to write."), "content": str("Full file content.")}))},
		{Name: "edit", Description: "Replace literal text in a file.", Parameters: obj([]string{"file_path", "old_string", "new_string"}, escalate(map[string]any{
			"file_path": str("Path to edit."), "old_string": str("Text to replace."), "new_string": str("Replacement."),
			"replace_all": map[string]any{"type": "boolean", "description": "Replace every match."}}))},
		{Name: "glob", Description: "Find files by glob pattern (supports **).", Parameters: obj([]string{"pattern"}, map[string]any{
			"pattern": str("Glob pattern."), "path": str("Directory to search.")})},
		{Name: "grep", Description: "Search file contents with a regular expression.", Parameters: obj([]string{"pattern"}, map[string]any{
			"pattern": str("Regular expression."), "path": str("File or directory."), "include": str("Filename glob filter.")})},
	}
}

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

func read(env Env, a args) (string, error) {
	p, err := env.target(a.FilePath)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(p)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("not a regular file")
	}
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if a.Offset < 1 {
		a.Offset = 1
	}
	if a.Limit < 1 {
		a.Limit = 2000
	}
	var out strings.Builder
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	for n := 1; sc.Scan(); n++ {
		if n < a.Offset {
			continue
		}
		if n >= a.Offset+a.Limit || out.Len() > maxOutput {
			fmt.Fprintf(&out, "... (truncated, continue with offset %d)\n", n)
			break
		}
		fmt.Fprintf(&out, "%d\t%s\n", n, sc.Text())
	}
	return out.String(), sc.Err()
}

func change(env Env, mode, name string, a args) (string, error) {
	p, err := env.target(a.FilePath)
	if err != nil {
		return "", err
	}
	root, err := resolve("/", env.Workspace)
	if err != nil {
		return "", err
	}
	switch {
	case mode == ReadOnly:
		return "", errors.New("denied: the session is read-only; retry with sandbox_permissions workspace-write")
	case mode == WorkspaceWrite && !within(root, p):
		return "", errors.New("denied: path is outside the workspace; retry with sandbox_permissions danger-full-access")
	}
	content := a.Content
	if name == "edit" {
		old, err := os.ReadFile(p)
		if err != nil {
			return "", err
		}
		n := strings.Count(string(old), a.OldString)
		switch {
		case a.OldString == "":
			return "", errors.New("old_string must not be empty")
		case n == 0:
			return "", errors.New("old_string was not found")
		case n > 1 && !a.ReplaceAll:
			return "", fmt.Errorf("old_string appears %d times; add context or set replace_all", n)
		}
		content = strings.ReplaceAll(string(old), a.OldString, a.NewString)
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		return "", err
	}
	return fmt.Sprintf("Wrote %d bytes to %s", len(content), p), nil
}

// sandbox returns a bubblewrap prefix for mode, or nil when unavailable.
func sandbox(env Env, mode string) []string {
	bw, err := exec.LookPath("bwrap")
	if err != nil {
		return nil
	}
	cmd := []string{bw, "--die-with-parent", "--unshare-pid", "--ro-bind", "/", "/", "--dev", "/dev", "--proc", "/proc", "--tmpfs", "/tmp"}
	if mode == WorkspaceWrite {
		cmd = append(cmd, "--bind", env.Workspace, env.Workspace)
	}
	if env.Private != "" {
		cmd = append(cmd, "--tmpfs", env.Private)
	}
	// Containers often forbid namespaces; fall back to approval in that case.
	probe := exec.Command(cmd[0], append(cmd[1:len(cmd):len(cmd)], "true")...)
	if probe.Run() != nil {
		return nil
	}
	return cmd
}

type capped struct {
	bytes.Buffer
	dropped int
}

func (c *capped) Write(p []byte) (int, error) {
	n := len(p)
	if room := maxOutput - c.Len(); n > room {
		c.dropped += n - room
		p = p[:room]
	}
	c.Buffer.Write(p)
	return n, nil
}

func bash(ctx context.Context, env Env, mode string, a args) (string, error) {
	if a.Command == "" {
		return "", errors.New("command is required")
	}
	dir, err := env.target(a.Workdir)
	if err != nil {
		return "", err
	}
	argv := []string{"bash", "-c", a.Command}
	if mode != FullAccess {
		if box := sandbox(env, mode); box != nil {
			argv = append(box, append([]string{"--chdir", dir}, argv...)...)
		} else if err := ask(ctx, env, "no OS sandbox is available, so this command would run unrestricted", a.Command); err != nil {
			// Without a sandbox nothing else can enforce the mode.
			return "", err
		}
	}
	timeout := time.Duration(a.TimeoutMs) * time.Millisecond
	if timeout <= 0 {
		timeout = 2 * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, min(timeout, 10*time.Minute))
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = dir
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if !strings.Contains(name, "API_KEY") && !strings.Contains(name, "TOKEN") && !strings.Contains(name, "SECRET") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	killTree(cmd)
	cmd.WaitDelay = 2 * time.Second
	var out capped
	cmd.Stdout, cmd.Stderr = &out, &out
	err = cmd.Run()
	text := out.String()
	if out.dropped > 0 {
		text += fmt.Sprintf("\n... (%d bytes dropped)", out.dropped)
	}
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return text, errors.New("command timed out")
	case ctx.Err() != nil:
		return text, ctx.Err()
	case err != nil:
		return text, err
	}
	return text, nil
}

// globRegexp turns a glob with ** into an anchored regular expression.
func globRegexp(g string) (*regexp.Regexp, error) {
	var b strings.Builder
	b.WriteString("^")
	for i := 0; i < len(g); i++ {
		switch c := g[i]; c {
		case '*':
			if i+1 < len(g) && g[i+1] == '*' {
				i++
				if i+1 < len(g) && g[i+1] == '/' {
					i++
					b.WriteString("(?:.*/)?")
				} else {
					b.WriteString(".*")
				}
			} else {
				b.WriteString("[^/]*")
			}
		case '?':
			b.WriteString("[^/]")
		case '{':
			b.WriteString("(?:")
		case '}':
			b.WriteString(")")
		case ',':
			b.WriteString("|")
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	b.WriteString("$")
	return regexp.Compile(b.String())
}

func search(ctx context.Context, env Env, name string, a args) (string, error) {
	root, err := env.target(a.Path)
	if err != nil {
		return "", err
	}
	filter := a.Include
	if name == "glob" {
		filter = a.Pattern
	}
	var match *regexp.Regexp
	if filter != "" {
		if match, err = globRegexp(filter); err != nil {
			return "", err
		}
	}
	var re *regexp.Regexp
	if name == "grep" {
		if re, err = regexp.Compile(a.Pattern); err != nil {
			return "", err
		}
	}
	var out strings.Builder
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return nil
		}
		if d.IsDir() {
			private := env.Private != "" && p == filepath.Clean(env.Private)
			if p != root && (d.Name() == ".git" || d.Name() == "node_modules" || private) {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() { // symlinks could leave the tree
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		if match != nil {
			subject := rel
			if !strings.Contains(filter, "/") {
				subject = path.Base(rel)
			}
			if !match.MatchString(subject) {
				return nil
			}
		}
		if name == "glob" {
			out.WriteString(p + "\n")
		} else {
			info, err := d.Info()
			if err != nil || info.Size() > 4<<20 {
				return nil
			}
			data, err := os.ReadFile(p)
			if err != nil || bytes.IndexByte(data, 0) >= 0 {
				return nil
			}
			for i, line := range strings.Split(string(data), "\n") {
				if re.MatchString(line) {
					fmt.Fprintf(&out, "%s:%d:%.300s\n", p, i+1, line)
					if out.Len() > maxOutput {
						break
					}
				}
			}
		}
		if out.Len() > maxOutput {
			out.WriteString("... (truncated)\n")
			return filepath.SkipAll
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	if out.Len() == 0 {
		return "No matches found", nil
	}
	return out.String(), nil
}
