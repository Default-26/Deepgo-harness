package tools

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unicode/utf8"
)

const (
	maxLine     = 2000     // characters of one line shown by read
	maxEditable = 20 << 20 // largest file edit and the change check load
)

// Files records the content of each file the model has read or written.
type Files struct {
	mu   sync.Mutex
	seen map[string][sha256.Size]byte
}

func (f *Files) remember(path string, data []byte) {
	if f == nil {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.seen == nil {
		f.seen = map[string][sha256.Size]byte{}
	}
	f.seen[path] = sha256.Sum256(data)
}

// check refuses to change a file the model has not seen in its current form.
func (f *Files) check(path string, data []byte) error {
	if f == nil {
		return nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	sum, ok := f.seen[path]
	switch {
	case !ok:
		return errors.New("read the file before changing it")
	case sum != sha256.Sum256(data):
		return errors.New("the file changed since it was last read; read it again")
	}
	return nil
}

func regular(p string) (fs.FileInfo, error) {
	info, err := os.Stat(p)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("not a regular file")
	}
	return info, nil
}

func binary(head []byte) bool { return bytes.IndexByte(head, 0) >= 0 }

func read(env Env, a args) (string, error) {
	p, err := env.target(a.FilePath)
	if err != nil {
		return "", err
	}
	info, err := regular(p)
	if err != nil {
		return "", err
	}
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	var src io.Reader = f
	if info.Size() <= maxEditable {
		data, err := io.ReadAll(f)
		if err != nil {
			return "", err
		}
		env.Files.remember(p, data)
		src = bytes.NewReader(data)
	}
	r := bufio.NewReaderSize(src, 64<<10)
	if head, _ := r.Peek(8192); binary(head) {
		return "", errors.New("this is a binary file")
	}
	a.Offset = max(a.Offset, 1)
	if a.Limit < 1 {
		a.Limit = 2000
	}
	var out strings.Builder
	n := 0
	for {
		line, long, err := nextLine(r)
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", err
		}
		n++
		if n < a.Offset {
			continue
		}
		if n-a.Offset >= a.Limit || out.Len() > maxOutput {
			fmt.Fprintf(&out, "... (truncated, continue with offset %d)\n", n)
			break
		}
		if long {
			line += " ... (line truncated)"
		}
		fmt.Fprintf(&out, "%d\t%s\n", n, line)
	}
	switch {
	case n == 0:
		return "(the file is empty)", nil
	case out.Len() == 0:
		return "", fmt.Errorf("offset %d is past the end; the file has %d lines", a.Offset, n)
	}
	return out.String(), nil
}

// nextLine returns one line cut to maxLine bytes, however long it is.
func nextLine(r *bufio.Reader) (line string, long bool, err error) {
	var buf []byte
	for {
		part, more, err := r.ReadLine()
		if err != nil {
			return "", false, err
		}
		if room := maxLine - len(buf); len(part) > room {
			part, long = part[:room], true
		}
		buf = append(buf, part...)
		if !more {
			break
		}
	}
	for long && len(buf) > 0 && !utf8.Valid(buf) {
		buf = buf[:len(buf)-1]
	}
	return string(buf), long, nil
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

	var old []byte
	perm := fs.FileMode(0o644)
	info, err := regular(p)
	exists := err == nil
	switch {
	case exists:
		if info.Size() > maxEditable {
			return "", errors.New("file is too large to change with this tool")
		}
		perm = info.Mode().Perm()
		if old, err = os.ReadFile(p); err != nil {
			return "", err
		}
		if err := env.Files.check(p, old); err != nil {
			return "", err
		}
	case !errors.Is(err, fs.ErrNotExist) || name == "edit":
		return "", err
	}

	content := a.Content
	done := "created"
	if exists {
		done = "updated"
	}
	if name == "edit" {
		if content, err = replace(string(old), a); err != nil {
			return "", err
		}
	}
	if err := writeAtomic(p, []byte(content), perm); err != nil {
		return "", err
	}
	env.Files.remember(p, []byte(content))
	return fmt.Sprintf("The file %s has been %s successfully.", p, done), nil
}

func replace(text string, a args) (string, error) {
	from, to := a.OldString, a.NewString
	switch {
	case from == "":
		return "", errors.New("old_string must not be empty")
	case from == to:
		return "", errors.New("old_string and new_string must differ")
	}
	// Models write \n; keep the file's Windows line endings.
	if strings.Contains(text, "\r\n") && !strings.Contains(from, "\r\n") {
		from = strings.ReplaceAll(from, "\n", "\r\n")
		to = strings.ReplaceAll(strings.ReplaceAll(to, "\r\n", "\n"), "\n", "\r\n")
	}
	switch n := strings.Count(text, from); {
	case n == 0:
		if strings.Contains(squash(text), squash(from)) {
			return "", errors.New("old_string was not found: the text exists but its whitespace or indentation differs")
		}
		return "", errors.New("old_string was not found")
	case n > 1 && !a.ReplaceAll:
		return "", fmt.Errorf("old_string appears %d times; add context or set replace_all", n)
	}
	return strings.ReplaceAll(text, from, to), nil
}

func squash(s string) string { return strings.Join(strings.Fields(s), " ") }

// writeAtomic replaces p in one step, so a crash never leaves half a file.
func writeAtomic(p string, data []byte, perm fs.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(p), ".deepgo-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name()) // no-op after the rename
	_, err = f.Write(data)
	if err == nil {
		err = f.Chmod(perm)
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), p)
}

// Forget drops everything seen, so files must be read again.
func (f *Files) Forget() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.seen = nil
}
