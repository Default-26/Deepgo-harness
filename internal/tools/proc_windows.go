package tools

import "os/exec"

// killTree keeps the default, which kills only the shell itself.
func killTree(*exec.Cmd) {}
