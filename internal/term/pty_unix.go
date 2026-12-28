//go:build !windows

package term

import (
	"os"
	"os/exec"
	"syscall"
	"time"

	"github.com/creack/pty"
)

type unixPTY struct {
	*os.File
	cmd  *exec.Cmd
	done chan struct{}
}

func startPTY(path string, args []string, dir string, env []string, cols, rows int) (process, error) {
	cmd := exec.Command(path, args...)
	cmd.Dir, cmd.Env = dir, append(env, "TERM=xterm-256color")
	f, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows)})
	if err != nil {
		return nil, err
	}
	return &unixPTY{File: f, cmd: cmd, done: make(chan struct{})}, nil
}

func (p *unixPTY) Resize(cols, rows int) error {
	return pty.Setsize(p.File, &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows)})
}

func (p *unixPTY) Wait() int {
	p.cmd.Wait()
	close(p.done)
	return p.cmd.ProcessState.ExitCode()
}

// Kill ends the shell's process group: first politely, then by force.
func (p *unixPTY) Kill() {
	select {
	case <-p.done:
	default:
		syscall.Kill(-p.cmd.Process.Pid, syscall.SIGHUP)
		select {
		case <-p.done:
		case <-time.After(time.Second):
			syscall.Kill(-p.cmd.Process.Pid, syscall.SIGKILL)
		}
	}
	p.File.Close()
}
