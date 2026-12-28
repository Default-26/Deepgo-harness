package app

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"deepgo/internal/tools"
)

func TestWorktree(t *testing.T) {
	dir := t.TempDir()
	for _, args := range [][]string{{"init", "-q"}, {"-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "--allow-empty", "-m", "x"}} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Skip(string(out))
		}
	}
	env := tools.Env{Workspace: dir, Mode: tools.FullAccess}
	run := func(env tools.Env, raw string) error {
		_, err := worktree(context.Background(), env, nil, raw)
		return err
	}
	if run(tools.Env{Workspace: dir, Mode: tools.ReadOnly}, `{"action":"create","name":"a"}`) == nil {
		t.Fatal("created in read-only mode")
	}
	if run(env, `{"action":"create","name":"../a"}`) == nil {
		t.Fatal("bad name accepted")
	}
	if err := run(env, `{"action":"create","name":"a"}`); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, ".deepgo", "worktrees", "a", "new")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if run(env, `{"action":"remove","name":"a"}`) == nil {
		t.Fatal("threw away uncommitted work")
	}
	os.Remove(file)
	if err := run(env, `{"action":"remove","name":"a"}`); err != nil {
		t.Fatal(err)
	}
}
