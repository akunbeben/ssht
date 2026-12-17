//go:build windows

package cmd

import (
	"os/exec"
	"syscall"
)

// detach lets cmd outlive ssht and the console it was started from.
func detach(cmd *exec.Cmd) {
	const detachedProcess = 0x00000008
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP | detachedProcess}
}
