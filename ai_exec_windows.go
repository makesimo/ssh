//go:build windows

package gateway

import (
	"os/exec"
	"syscall"
)

const windowsCreateNoWindow = 0x08000000

func configureHiddenCmd(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.HideWindow = true
	cmd.SysProcAttr.CreationFlags |= windowsCreateNoWindow
}
