package mcp

import (
	"os/exec"
	"strconv"
	"syscall"
)

const noWindow = 0x08000000 // CREATE_NO_WINDOW

func hide(c *exec.Cmd) { c.SysProcAttr = &syscall.SysProcAttr{CreationFlags: noWindow} }

// kill ends the server and what it started.
func kill(c *exec.Cmd) {
	k := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(c.Process.Pid))
	hide(k)
	k.Run()
	c.Process.Kill()
}
