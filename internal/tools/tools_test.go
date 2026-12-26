package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func env(t *testing.T, mode string, allow bool) (Env, *[]string) {
	t.Helper()
	var asked []string
	return Env{Workspace: t.TempDir(), Private: t.TempDir(), Mode: mode,
		Approve: func(_ context.Context, reason, _ string) (bool, error) {
			asked = append(asked, reason)
			return allow, nil
		}}, &asked
}

func run(e Env, name, args string) (string, error) {
	return Run(context.Background(), e, name, args)
}

func TestWriteReadEdit(t *testing.T) {
	e, _ := env(t, WorkspaceWrite, false)
	for _, call := range [][2]string{
		{"write", `{"file_path":"a/b.txt","content":"one two"}`},
		{"edit", `{"file_path":"a/b.txt","old_string":"two","new_string":"three"}`},
	} {
		if _, err := run(e, call[0], call[1]); err != nil {
			t.Fatalf("%s: %v", call[0], err)
		}
	}
	out, err := run(e, "read", `{"file_path":"a/b.txt"}`)
	if err != nil || out != "1\tone three\n" {
		t.Fatalf("read = %q, %v", out, err)
	}
}

func TestWritesStayInWorkspace(t *testing.T) {
	outside := t.TempDir()
	e, _ := env(t, WorkspaceWrite, false)
	if err := os.Symlink(outside, filepath.Join(e.Workspace, "link")); err != nil {
		t.Skip(err)
	}
	if err := os.Symlink(filepath.Join(outside, "new"), filepath.Join(e.Workspace, "dangling")); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{filepath.Join(outside, "x"), "../x", "link/x", "dangling"} {
		if _, err := run(e, "write", `{"file_path":"`+p+`","content":"x"}`); err == nil {
			t.Errorf("write to %s was allowed", p)
		}
	}
	if left, _ := os.ReadDir(outside); len(left) != 0 {
		t.Errorf("files written outside: %v", left)
	}
}

func TestReadOnlyDeniesAndEscalationAsks(t *testing.T) {
	e, asked := env(t, ReadOnly, false)
	if _, err := run(e, "write", `{"file_path":"x","content":"x"}`); err == nil {
		t.Fatal("write allowed in read-only mode")
	}
	_, err := run(e, "write", `{"file_path":"x","content":"x","sandbox_permissions":"workspace-write","justification":"test"}`)
	if err == nil || !strings.Contains(err.Error(), "rejected") || len(*asked) != 1 {
		t.Fatalf("err = %v, asked = %v", err, *asked)
	}
}

func TestCredentialsDirectoryIsHidden(t *testing.T) {
	e, _ := env(t, FullAccess, true)
	secret := filepath.Join(e.Private, "credentials.json")
	if err := os.WriteFile(secret, []byte("sk-secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := run(e, "read", `{"file_path":"`+secret+`"}`); err == nil {
		t.Fatal("credentials were readable")
	}
}

func TestBashHidesKeys(t *testing.T) {
	t.Setenv("DEEPSEEK_API_KEY", "sk-secret")
	e, _ := env(t, FullAccess, true)
	out, err := run(e, "bash", `{"command":"echo [$DEEPSEEK_API_KEY]"}`)
	if err != nil || out != "[]\n" {
		t.Fatalf("out = %q, %v", out, err)
	}
}

func TestSearch(t *testing.T) {
	e, _ := env(t, ReadOnly, false)
	os.MkdirAll(filepath.Join(e.Workspace, "src", "deep"), 0o755)
	os.WriteFile(filepath.Join(e.Workspace, "src", "deep", "m.go"), []byte("package m\nfunc Needle() {}\n"), 0o644)
	for _, call := range [][2]string{{"glob", `{"pattern":"src/**/*.go"}`}, {"glob", `{"pattern":"*.go"}`}, {"grep", `{"pattern":"Need.e","include":"*.go"}`}} {
		if out, err := run(e, call[0], call[1]); err != nil || !strings.Contains(out, "m.go") {
			t.Errorf("%s %s = %q, %v", call[0], call[1], out, err)
		}
	}
}
