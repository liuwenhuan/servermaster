//go:build !windows

package actions

import (
	"os/exec"
	"syscall"
)

// fssLeader starts a fake server's command in a process group of its own, as sshd does (a cancelled command's whole
// group is killed).
func fssLeader(c *exec.Cmd) { c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} }
