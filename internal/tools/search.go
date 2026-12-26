package tools

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
)

const (
	maxFiles   = 100 // glob results
	maxMatches = 250 // grep lines
)

// globRegexp turns a glob with ** and {a,b} into an anchored expression.
func globRegexp(g string) (*regexp.Regexp, error) {
	var b strings.Builder
	b.WriteString("^")
	braces := 0
	for i := 0; i < len(g); i++ {
		switch c := g[i]; {
		case c == '*':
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
		case c == '?':
			b.WriteString("[^/]")
		case c == '{':
			braces++
			b.WriteString("(?:")
		case c == '}' && braces > 0:
			braces--
			b.WriteString(")")
		case c == ',' && braces > 0:
			b.WriteString("|")
		default:
			// Quote byte by byte: multi-byte runes pass through unchanged.
			if c < 0x80 {
				b.WriteString(regexp.QuoteMeta(string(rune(c))))
			} else {
				b.WriteByte(c)
			}
		}
	}
	b.WriteString("$")
	return regexp.Compile(b.String())
}

type ignoreRule struct {
	base            string // directory of the .gitignore, slash separated, relative to the walk root
	re              *regexp.Regexp
	negate, dirOnly bool
}

func ignoreRules(dir, base string) (rules []ignoreRule) {
	file := filepath.Join(dir, ".gitignore")
	if info, err := os.Lstat(file); err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return nil
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return nil
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimRight(line, " \r")
		if line == "" || line[0] == '#' {
			continue
		}
		r := ignoreRule{base: base}
		line, r.negate = strings.CutPrefix(line, "!")
		line, r.dirOnly = strings.CutSuffix(line, "/")
		if !strings.Contains(line, "/") {
			line = "**/" + line
		}
		if r.re, err = globRegexp(strings.TrimPrefix(line, "/")); err == nil {
			rules = append(rules, r)
		}
	}
	return rules
}

func ignored(rules []ignoreRule, rel string, dir bool) (out bool) {
	for _, r := range rules { // the last matching rule wins
		sub := rel
		if r.base != "" {
			var ok bool
			if sub, ok = strings.CutPrefix(rel, r.base+"/"); !ok {
				continue
			}
		}
		if (!r.dirOnly || dir) && r.re.MatchString(sub) {
			out = !r.negate
		}
	}
	return out
}

type found struct {
	path, rel string
	entry     fs.DirEntry
}

// walk lists the regular files under root that match filter.
func walk(ctx context.Context, env Env, root, filter string) ([]found, error) {
	var match *regexp.Regexp
	if filter != "" {
		var err error
		if match, err = globRegexp(filter); err != nil {
			return nil, err
		}
	}
	var out []found
	var rules []ignoreRule
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			if p == root {
				return err
			}
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		if rel == "." {
			rel = ""
		}
		if d.IsDir() {
			private := env.Private != "" && p == filepath.Clean(env.Private)
			if p != root && (d.Name() == ".git" || d.Name() == "node_modules" || private || ignored(rules, rel, true)) {
				return filepath.SkipDir
			}
			rules = append(rules, ignoreRules(p, rel)...)
			return nil
		}
		if !d.Type().IsRegular() { // symlinks could leave the tree
			return nil
		}
		if rel == "" { // root is a single file
			rel = d.Name()
		} else if ignored(rules, rel, false) {
			return nil
		}
		if match != nil {
			subject := rel
			if !strings.Contains(filter, "/") {
				subject = path.Base(rel)
			}
			if !match.MatchString(subject) {
				return nil
			}
		}
		out = append(out, found{p, rel, d})
		return nil
	})
	return out, err
}

func search(ctx context.Context, env Env, name string, a args) (string, error) {
	if a.Pattern == "" {
		return "", errors.New("pattern is required")
	}
	root, err := env.target(a.Path)
	if err != nil {
		return "", err
	}
	if name == "glob" {
		files, err := walk(ctx, env, root, a.Pattern)
		if err != nil {
			return "", err
		}
		return newest(files), nil
	}
	re, err := regexp.Compile(a.Pattern)
	if err != nil {
		return "", err
	}
	files, err := walk(ctx, env, root, a.Include)
	if err != nil {
		return "", err
	}
	return grep(ctx, re, files)
}

func newest(files []found) string {
	type stamped struct {
		path string
		at   int64
	}
	list := make([]stamped, 0, len(files))
	for _, f := range files {
		if info, err := f.entry.Info(); err == nil {
			list = append(list, stamped{f.path, info.ModTime().UnixNano()})
		}
	}
	slices.SortFunc(list, func(a, b stamped) int {
		if a.at != b.at {
			if a.at > b.at {
				return -1
			}
			return 1
		}
		return strings.Compare(a.path, b.path)
	})
	if len(list) == 0 {
		return "No files found"
	}
	var out strings.Builder
	for _, f := range list[:min(len(list), maxFiles)] {
		out.WriteString(f.path + "\n")
	}
	if len(list) > maxFiles {
		fmt.Fprintf(&out, "... (%d more; use a narrower pattern or path)\n", len(list)-maxFiles)
	}
	return out.String()
}

// grep searches files on all cores and reports them in walk order.
func grep(ctx context.Context, re *regexp.Regexp, files []found) (string, error) {
	results := make([][]string, len(files))
	var next, total atomic.Int64
	var wg sync.WaitGroup
	for range min(runtime.NumCPU(), 16) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			// Files are claimed in order, so stopping early keeps the first matches.
			for ctx.Err() == nil && total.Load() <= maxMatches {
				i := int(next.Add(1) - 1)
				if i >= len(files) {
					return
				}
				results[i] = matches(re, files[i])
				total.Add(int64(len(results[i])))
			}
		}()
	}
	wg.Wait()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	var out strings.Builder
	n := 0
	for i, lines := range results {
		if len(lines) == 0 {
			continue
		}
		if n >= maxMatches || out.Len() > maxOutput {
			out.WriteString("... (more matches; narrow the pattern, path or include)\n")
			break
		}
		out.WriteString(files[i].path + "\n")
		for _, line := range lines {
			if n >= maxMatches || out.Len() > maxOutput {
				break
			}
			out.WriteString(line)
			n++
		}
	}
	if n == 0 {
		return "No matches found", nil
	}
	return out.String(), nil
}

func matches(re *regexp.Regexp, f found) (out []string) {
	info, err := f.entry.Info()
	if err != nil || info.Size() > 4<<20 {
		return nil
	}
	data, err := os.ReadFile(f.path)
	if err != nil || binary(data[:min(len(data), 8192)]) {
		return nil
	}
	for n := 1; len(data) > 0 && len(out) <= maxMatches; n++ {
		line, rest, _ := bytes.Cut(data, []byte("\n"))
		data = rest
		line = bytes.TrimSuffix(line, []byte("\r"))
		if re.Match(line) {
			out = append(out, fmt.Sprintf("  %d: %s\n", n, clipBytes(line, 300)))
		}
	}
	return out
}

func clipBytes(b []byte, n int) string {
	if len(b) <= n {
		return string(b)
	}
	return strings.ToValidUTF8(string(b[:n]), "") + "…"
}
