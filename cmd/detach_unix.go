//go:build !windows

package cmd

import (
	"os/exec"
	"syscall"
)

// detach lets cmd outlive ssht and the terminal it was started from.
func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}
