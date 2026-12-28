// Package lsp asks a language server one question at a time.
package lsp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/textproto"
	"net/url"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// Server is how to start the server for one language.
type Server struct {
	Command  []string
	Language string
}

var servers = map[string]Server{
	".go":  {[]string{"gopls"}, "go"},
	".ts":  {[]string{"typescript-language-server", "--stdio"}, "typescript"},
	".tsx": {[]string{"typescript-language-server", "--stdio"}, "typescriptreact"},
	".js":  {[]string{"typescript-language-server", "--stdio"}, "javascript"},
	".jsx": {[]string{"typescript-language-server", "--stdio"}, "javascriptreact"},
	".py":  {[]string{"pyright-langserver", "--stdio"}, "python"},
	".rs":  {[]string{"rust-analyzer"}, "rust"},
	".c":   {[]string{"clangd"}, "c"},
	".h":   {[]string{"clangd"}, "c"},
	".cpp": {[]string{"clangd"}, "cpp"},
}

// ServerFor picks the installed server for a file.
func ServerFor(path string) (Server, error) {
	s, ok := servers[strings.ToLower(filepath.Ext(path))]
	if !ok {
		return s, errors.New("no language server is known for this kind of file")
	}
	full, err := exec.LookPath(s.Command[0])
	if err != nil {
		return s, errors.New(s.Command[0] + " is not installed")
	}
	s.Command = append([]string{full}, s.Command[1:]...)
	return s, nil
}

func uri(path string) string {
	p := filepath.ToSlash(path)
	if runtime.GOOS == "windows" {
		p = "/" + p
	}
	return (&url.URL{Scheme: "file", Path: p}).String()
}

func fromURI(s string) string {
	u, err := url.Parse(s)
	if err != nil {
		return s
	}
	p := u.Path
	if runtime.GOOS == "windows" {
		p = strings.TrimPrefix(p, "/")
	}
	return filepath.FromSlash(p)
}

type message struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *struct {
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

type client struct {
	in   io.Writer
	msgs chan message
	next int
}

func (c *client) send(v map[string]any) error {
	v["jsonrpc"] = "2.0"
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(c.in, "Content-Length: %d\r\n\r\n%s", len(data), data)
	return err
}

func read(r *bufio.Reader, out chan<- message, done <-chan struct{}) {
	defer close(out)
	for {
		head, err := textproto.NewReader(r).ReadMIMEHeader()
		if err != nil {
			return
		}
		n, err := strconv.Atoi(head.Get("Content-Length"))
		if err != nil || n < 0 || n > 32<<20 {
			return
		}
		body := make([]byte, n)
		if _, err := io.ReadFull(r, body); err != nil {
			return
		}
		var m message
		if json.Unmarshal(body, &m) != nil {
			return
		}
		select {
		case out <- m:
		case <-done:
			return
		}
	}
}

// receive returns the next message, answering the server's own requests.
func (c *client) receive(ctx context.Context) (message, error) {
	for {
		select {
		case <-ctx.Done():
			return message{}, errors.New("the language server did not answer in time")
		case m, ok := <-c.msgs:
			if !ok {
				return m, errors.New("the language server stopped")
			}
			if m.ID != nil && m.Method != "" {
				var result any
				if m.Method == "workspace/configuration" {
					var p struct{ Items []any }
					json.Unmarshal(m.Params, &p)
					result = make([]any, len(p.Items))
				}
				c.send(map[string]any{"id": m.ID, "result": result})
				continue
			}
			return m, nil
		}
	}
}

func (c *client) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	c.next++
	id := strconv.Itoa(c.next)
	if err := c.send(map[string]any{"id": c.next, "method": method, "params": params}); err != nil {
		return nil, err
	}
	for {
		m, err := c.receive(ctx)
		if err != nil {
			return nil, err
		}
		if string(m.ID) == id {
			if m.Error != nil {
				return nil, errors.New(m.Error.Message)
			}
			return m.Result, nil
		}
	}
}

type position struct {
	Line      int `json:"line"`
	Character int `json:"character"`
}

type span struct {
	Start position `json:"start"`
}

// Query starts the server, opens the file and asks. line and column are
// 1-based; columns are counted as the protocol does, in UTF-16 units.
func Query(ctx context.Context, s Server, root, path, text, operation string, line, column int) (string, error) {
	cmd := exec.Command(s.Command[0], s.Command[1:]...)
	cmd.Dir = root
	in, err := cmd.StdinPipe()
	if err != nil {
		return "", err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return "", err
	}
	if err := cmd.Start(); err != nil {
		return "", err
	}
	done := make(chan struct{})
	defer func() {
		close(done)
		in.Close()
		cmd.Process.Kill()
		cmd.Wait()
	}()
	c := &client{in: in, msgs: make(chan message)}
	go read(bufio.NewReader(out), c.msgs, done)

	file := uri(path)
	if _, err := c.call(ctx, "initialize", map[string]any{"processId": nil, "rootUri": uri(root),
		"capabilities":     map[string]any{"textDocument": map[string]any{"publishDiagnostics": map[string]any{}}},
		"workspaceFolders": []any{map[string]any{"uri": uri(root), "name": filepath.Base(root)}}}); err != nil {
		return "", err
	}
	c.send(map[string]any{"method": "initialized", "params": map[string]any{}})
	c.send(map[string]any{"method": "textDocument/didOpen", "params": map[string]any{"textDocument": map[string]any{
		"uri": file, "languageId": s.Language, "version": 1, "text": text}}})

	if operation == "diagnostics" {
		return diagnostics(ctx, c, file)
	}
	if line < 1 || column < 1 {
		return "", errors.New("line and column are required")
	}
	params := map[string]any{"textDocument": map[string]any{"uri": file}, "position": position{line - 1, column - 1}}
	if operation == "references" {
		params["context"] = map[string]any{"includeDeclaration": true}
	}
	if operation != "definition" && operation != "references" && operation != "hover" {
		return "", errors.New("unknown operation")
	}
	result, err := c.call(ctx, "textDocument/"+operation, params)
	if err != nil {
		return "", err
	}
	if operation == "hover" {
		var h struct{ Contents json.RawMessage }
		json.Unmarshal(result, &h)
		if len(h.Contents) == 0 {
			return "Nothing is known about that position.", nil
		}
		var markup struct{ Value string }
		if json.Unmarshal(h.Contents, &markup) == nil && markup.Value != "" {
			return markup.Value, nil
		}
		return string(h.Contents), nil
	}
	return locations(result), nil
}

func locations(result json.RawMessage) string {
	type location struct {
		URI       string `json:"uri"`
		Range     span   `json:"range"`
		TargetURI string `json:"targetUri"`
		Target    span   `json:"targetSelectionRange"`
	}
	var list []location
	if json.Unmarshal(result, &list) != nil {
		var one location
		if json.Unmarshal(result, &one) == nil && one.URI != "" {
			list = []location{one}
		}
	}
	var b strings.Builder
	for i, l := range list {
		if i == 200 {
			fmt.Fprintf(&b, "and %d more\n", len(list)-i)
			break
		}
		if l.TargetURI != "" {
			l.URI, l.Range = l.TargetURI, l.Target
		}
		fmt.Fprintf(&b, "%s:%d:%d\n", fromURI(l.URI), l.Range.Start.Line+1, l.Range.Start.Character+1)
	}
	if b.Len() == 0 {
		return "Nothing found."
	}
	return b.String()
}

// diagnostics waits for the server to report on the file, then a little longer
// for later, fuller reports.
func diagnostics(ctx context.Context, c *client, file string) (string, error) {
	var latest []struct {
		Range    span   `json:"range"`
		Severity int    `json:"severity"`
		Message  string `json:"message"`
	}
	got := false
	wait := ctx
	for {
		m, err := c.receive(wait)
		if err != nil {
			if got {
				break
			}
			return "", err
		}
		if m.Method != "textDocument/publishDiagnostics" {
			continue
		}
		var p struct {
			URI         string          `json:"uri"`
			Diagnostics json.RawMessage `json:"diagnostics"`
		}
		if json.Unmarshal(m.Params, &p) != nil || !strings.EqualFold(fromURI(p.URI), fromURI(file)) {
			continue
		}
		latest = nil
		json.Unmarshal(p.Diagnostics, &latest)
		if !got {
			var cancel context.CancelFunc
			wait, cancel = context.WithTimeout(ctx, 3*time.Second)
			defer cancel()
			got = true
		}
	}
	if len(latest) == 0 {
		return "No problems reported.", nil
	}
	kinds := []string{"problem", "error", "warning", "info", "hint"}
	var b strings.Builder
	for i, d := range latest {
		if i == 100 {
			break
		}
		fmt.Fprintf(&b, "%d:%d %s: %s\n", d.Range.Start.Line+1, d.Range.Start.Character+1, kinds[min(max(d.Severity, 0), 4)], d.Message)
	}
	return b.String(), nil
}
