//go:build unix

package service

import (
	"os/exec"
	"syscall"
)

// detach starts cmd in its own session, so it outlives the terminal.
func detach(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }

// Hide keeps a command from opening a window, as Windows would.
func Hide(*exec.Cmd) {}
