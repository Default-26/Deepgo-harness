//go:build !windows

package tools

import (
	"os/exec"
	"syscall"
)

// killTree makes cancellation kill the whole process group, not only bash.
func killTree(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
}
