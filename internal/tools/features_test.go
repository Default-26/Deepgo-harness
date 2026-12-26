package tools

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func put(t *testing.T, dir, name, content string) {
	t.Helper()
	p := filepath.Join(dir, name)
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestChangesNeedACurrentRead(t *testing.T) {
	e, _ := env(t, WorkspaceWrite, false)
	e.Files = &Files{}
	put(t, e.Workspace, "f", "a\r\nb\r\n")
	edit := `{"file_path":"f","old_string":"a\nb","new_string":"c\nd"}`
	if _, err := run(e, "edit", edit); err == nil || !strings.Contains(err.Error(), "read the file") {
		t.Fatalf("edit before read: %v", err)
	}
	if _, err := run(e, "read", `{"file_path":"f"}`); err != nil {
		t.Fatal(err)
	}
	put(t, e.Workspace, "f", "a\r\nb\r\nchanged\r\n")
	if _, err := run(e, "edit", edit); err == nil || !strings.Contains(err.Error(), "changed since") {
		t.Fatalf("stale edit: %v", err)
	}
	run(e, "read", `{"file_path":"f"}`)
	if _, err := run(e, "edit", edit); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(e.Workspace, "f")
	data, _ := os.ReadFile(p)
	info, _ := os.Stat(p)
	if string(data) != "c\r\nd\r\nchanged\r\n" || info.Mode().Perm()&0o100 == 0 {
		t.Fatalf("content %q, mode %v", data, info.Mode())
	}
}

func TestReadLimits(t *testing.T) {
	e, _ := env(t, ReadOnly, false)
	put(t, e.Workspace, "long", strings.Repeat("x", 5<<20)+"\nend\n")
	put(t, e.Workspace, "bin", "a\x00b")
	out, err := run(e, "read", `{"file_path":"long"}`)
	if err != nil || len(out) > 3000 || !strings.Contains(out, "2\tend") {
		t.Fatalf("len %d, %v", len(out), err)
	}
	for _, args := range []string{`{"file_path":"bin"}`, `{"file_path":"long","offset":9}`} {
		if _, err := run(e, "read", args); err == nil {
			t.Errorf("read %s succeeded", args)
		}
	}
}

func TestSearchHonoursGitignore(t *testing.T) {
	e, _ := env(t, ReadOnly, false)
	put(t, e.Workspace, ".gitignore", "build/\n*.log\n!keep.log\n")
	for _, f := range []string{"build/a.go", "x.log", "keep.log", "src/b.go", "src/y.log"} {
		put(t, e.Workspace, f, "needle\n")
	}
	for _, call := range [][2]string{{"grep", `{"pattern":"needle"}`}, {"glob", `{"pattern":"**/*"}`}} {
		out, err := run(e, call[0], call[1])
		if err != nil || !strings.Contains(out, "keep.log") || !strings.Contains(out, "b.go") ||
			strings.Contains(out, "a.go") || strings.Contains(out, "x.log") || strings.Contains(out, "y.log") {
			t.Errorf("%s = %q, %v", call[0], out, err)
		}
	}
}

func TestLongOutputKeepsTheEnd(t *testing.T) {
	e, _ := env(t, FullAccess, true)
	out, err := run(e, "bash", `{"command":"echo FIRST; head -c 300000 /dev/zero | tr '\\0' x; echo; echo LAST"}`)
	if err != nil || !strings.HasPrefix(out, "FIRST") || !strings.HasSuffix(out, "LAST\n") || len(out) > maxOutput+100 {
		t.Fatalf("len %d, %v", len(out), err)
	}
}

func TestBackgroundJob(t *testing.T) {
	e, _ := env(t, FullAccess, true)
	e.Jobs = &Jobs{}
	defer e.Jobs.Close()
	if _, err := run(e, "bash", `{"command":"echo ready; sleep 30","run_in_background":true}`); err != nil {
		t.Fatal(err)
	}
	out, err := run(e, "job_output", `{"job_id":"job-1","waitMs":500}`)
	if err != nil || out != "[running]\nready\n" {
		t.Fatalf("%q, %v", out, err)
	}
	if _, err := run(e, "job_kill", `{"job_id":"job-1"}`); err != nil {
		t.Fatal(err)
	}
	if out, _ := run(e, "job_output", `{"job_id":"job-1"}`); !strings.HasPrefix(out, "[finished") {
		t.Fatalf("after kill: %q", out)
	}
}

func TestWebFetch(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.Write([]byte(`<html><script>bad()</script><h1>Title &amp; more</h1><a href="https://example.com/x">link</a></html>`))
	}))
	defer srv.Close()
	e, asked := env(t, WorkspaceWrite, true)
	// Loopback is refused without asking anyone.
	if _, err := fetch(context.Background(), e, e.Mode, srv.URL); err == nil || len(*asked) != 0 {
		t.Fatalf("loopback fetch: %v, asked %v", err, *asked)
	}
	for _, bad := range []string{"file:///etc/passwd", "http://10.0.0.1/", "http://169.254.169.254/", "http://[::1]/"} {
		if _, err := fetch(context.Background(), e, FullAccess, bad); err == nil {
			t.Errorf("%s was allowed", bad)
		}
	}
	allowAddr = func(netip.Addr) bool { return true }
	defer func() { allowAddr = public }()
	out, err := run(e, "web_fetch", `{"url":"`+srv.URL+`"}`)
	if err != nil || out != "Title & more\nlink (https://example.com/x)" || len(*asked) != 1 {
		t.Fatalf("%q, %v, asked %v", out, err, *asked)
	}
}
