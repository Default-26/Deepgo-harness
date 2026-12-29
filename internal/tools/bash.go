package tools

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

const headOutput = 16 << 10

// capped keeps the start and the end of a stream: errors are usually last.
type capped struct {
	mu         sync.Mutex
	head, tail []byte
	dropped    int
}

func (c *capped) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := len(p)
	if room := headOutput - len(c.head); room > 0 {
		k := min(room, len(p))
		c.head, p = append(c.head, p[:k]...), p[k:]
	}
	c.tail = append(c.tail, p...)
	const keep = maxOutput - headOutput
	if len(c.tail) > 2*keep {
		c.dropped += len(c.tail) - keep
		c.tail = append(c.tail[:0], c.tail[len(c.tail)-keep:]...)
	}
	return n, nil
}

// take returns what was collected and starts over.
func (c *capped) take() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	tail, dropped := c.tail, c.dropped
	if over := len(tail) - (maxOutput - headOutput); over > 0 {
		tail, dropped = tail[over:], dropped+over
	}
	out := string(c.head)
	if dropped > 0 {
		out += fmt.Sprintf("\n... (%d bytes dropped) ...\n", dropped)
	}
	out += string(tail)
	c.head, c.tail, c.dropped = nil, nil, 0
	return strings.ToValidUTF8(out, "\uFFFD")
}

// sandbox returns a bubblewrap prefix for mode, or nil when unavailable.
func sandbox(env Env, mode string) []string {
	bw := bubblewrap()
	if bw == "" {
		return nil
	}
	cmd := []string{bw, "--die-with-parent", "--unshare-pid", "--ro-bind", "/", "/", "--dev", "/dev", "--proc", "/proc", "--tmpfs", "/tmp"}
	if mode == WorkspaceWrite {
		cmd = append(cmd, "--bind", env.Workspace, env.Workspace)
	}
	if env.Private != "" {
		cmd = append(cmd, "--tmpfs", env.Private)
	}
	return cmd
}

// bubblewrap probes once. Containers often forbid namespaces; then every
// command falls back to asking.
var bubblewrap = sync.OnceValue(func() string {
	bw, err := exec.LookPath("bwrap")
	if err != nil || exec.Command(bw, "--unshare-pid", "--ro-bind", "/", "/", "--proc", "/proc", "true").Run() != nil {
		return ""
	}
	return bw
})

func command(ctx context.Context, argv []string, dir string, out io.Writer) *exec.Cmd {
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
	cmd.Stdout, cmd.Stderr = out, out
	return cmd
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
	if a.Background {
		return env.Jobs.start(argv, dir, a.Interactive)
	}
	timeout := time.Duration(a.TimeoutMs) * time.Millisecond
	if timeout <= 0 {
		timeout = cmp.Or(env.Timeout, 2*time.Minute)
	}
	ctx, cancel := context.WithTimeout(ctx, min(timeout, cmp.Or(env.MaxTimeout, 10*time.Minute)))
	defer cancel()
	var out capped
	err = command(ctx, argv, dir, &out).Run()
	text := out.take()
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return text, errors.New("command timed out; use run_in_background for long tasks")
	case ctx.Err() != nil:
		return text, ctx.Err()
	case err != nil:
		return text, err
	case text == "":
		return "(no output)", nil
	}
	return text, nil
}

// Jobs runs background commands for one session.
type Jobs struct {
	mu     sync.Mutex
	list   map[string]*job
	next   int
	closed bool
}

type job struct {
	out    capped
	cancel context.CancelFunc
	done   chan struct{}
	err    error          // set before done closes
	stdin  io.WriteCloser // nil unless started as interactive
}

const maxJobs = 8

func (j *Jobs) start(argv []string, dir string, interactive bool) (string, error) {
	if j == nil {
		return "", errors.New("background jobs are not available")
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	running := 0
	for _, x := range j.list {
		select {
		case <-x.done:
		default:
			running++
		}
	}
	if j.closed || running >= maxJobs {
		return "", fmt.Errorf("cannot start: %d background jobs are already running", running)
	}
	// A job outlives the turn that started it, so it has its own context.
	ctx, cancel := context.WithCancel(context.Background())
	x := &job{cancel: cancel, done: make(chan struct{})}
	cmd := command(ctx, argv, dir, &x.out)
	if interactive {
		var err error
		if x.stdin, err = cmd.StdinPipe(); err != nil {
			cancel()
			return "", err
		}
	}
	if err := cmd.Start(); err != nil {
		cancel()
		return "", err
	}
	go func() {
		x.err = cmd.Wait()
		cancel()
		close(x.done)
	}()
	if j.list == nil {
		j.list = map[string]*job{}
	}
	j.next++
	id := "job-" + strconv.Itoa(j.next)
	j.list[id] = x
	return "Started background job " + id, nil
}

func (j *Jobs) get(id string) (*job, error) {
	if j != nil {
		j.mu.Lock()
		defer j.mu.Unlock()
		if x := j.list[id]; x != nil {
			return x, nil
		}
	}
	return nil, fmt.Errorf("no background job %q", id)
}

func (j *Jobs) output(ctx context.Context, a args) (string, error) {
	x, err := j.get(a.JobID)
	if err != nil {
		return "", err
	}
	if wait := min(time.Duration(a.WaitMs)*time.Millisecond, time.Minute); wait > 0 {
		select {
		case <-x.done:
		case <-time.After(wait):
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	status := "running"
	select {
	case <-x.done:
		status = "finished"
		if x.err != nil {
			status = "finished: " + x.err.Error()
		}
	default:
	}
	return "[" + status + "]\n" + x.out.take(), nil
}

// input types into an interactive job. Without Full Access every entry is
// approved, because a shell runs whatever it is given.
func (j *Jobs) input(ctx context.Context, env Env, mode string, a args) (string, error) {
	x, err := j.get(a.JobID)
	if err != nil {
		return "", err
	}
	if x.stdin == nil {
		return "", errors.New("that job was not started with interactive")
	}
	if mode != FullAccess {
		if err := ask(ctx, env, "typing into a running program", a.Input); err != nil {
			return "", err
		}
	}
	// A program that does not read would otherwise block the turn.
	sent := make(chan error, 1)
	go func() {
		_, err := io.WriteString(x.stdin, a.Input)
		sent <- err
	}()
	select {
	case err = <-sent:
	case <-time.After(5 * time.Second):
		err = errors.New("the program is not reading its input")
	case <-ctx.Done():
		err = ctx.Err()
	}
	if err != nil {
		return "", err
	}
	a.WaitMs = max(a.WaitMs, 1000)
	return j.output(ctx, a)
}

func (j *Jobs) kill(id string) (string, error) {
	x, err := j.get(id)
	if err != nil {
		return "", err
	}
	x.cancel()
	<-x.done
	return "Stopped " + id, nil
}

// Close stops every job.
func (j *Jobs) Close() {
	j.mu.Lock()
	j.closed = true
	list := j.list
	j.mu.Unlock()
	for _, x := range list {
		x.cancel()
		<-x.done
	}
}
