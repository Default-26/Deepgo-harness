package lsp

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

// The test binary doubles as a small language server.
func TestMain(m *testing.M) {
	if os.Getenv("FAKE_LSP") != "1" {
		os.Exit(m.Run())
	}
	msgs := make(chan message)
	go read(bufio.NewReader(os.Stdin), msgs, nil)
	c := &client{in: os.Stdout}
	for msg := range msgs {
		var p struct {
			TextDocument struct{ URI string }
		}
		json.Unmarshal(msg.Params, &p)
		uri := p.TextDocument.URI
		switch msg.Method {
		case "initialize":
			// A server request the client has to answer on the way.
			c.send(map[string]any{"id": 900, "method": "workspace/configuration", "params": map[string]any{"items": []any{1}}})
			c.send(map[string]any{"id": msg.ID, "result": map[string]any{}})
		case "textDocument/didOpen":
			c.send(map[string]any{"method": "textDocument/publishDiagnostics", "params": map[string]any{"uri": uri,
				"diagnostics": []any{map[string]any{"severity": 1, "message": "broken", "range": map[string]any{"start": position{2, 4}}}}}})
		case "textDocument/definition":
			c.send(map[string]any{"id": msg.ID, "result": []any{map[string]any{"uri": uri, "range": map[string]any{"start": position{6, 0}}}}})
		}
	}
}

func TestQuery(t *testing.T) {
	t.Setenv("FAKE_LSP", "1")
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	ask := func(op string) string {
		out, err := Query(ctx, Server{Command: []string{self}, Language: "go"}, dir, dir+"/a b.go", "package a", op, 1, 1)
		if err != nil {
			t.Fatal(op, err)
		}
		return out
	}
	if got := ask("diagnostics"); !strings.Contains(got, "3:5 error: broken") {
		t.Fatal(got)
	}
	if got := ask("definition"); !strings.Contains(got, "a b.go:7:1") {
		t.Fatal(got)
	}
}
