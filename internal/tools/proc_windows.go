package tools

import (
	"os/exec"
	"syscall"
)

// killTree keeps the default, which kills only the shell itself. Commands get
// no console window of their own when DeepGo runs as a windowed app.
func killTree(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x08000000} // CREATE_NO_WINDOW
}
