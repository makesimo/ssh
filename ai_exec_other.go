//go:build !windows

package gateway

import "os/exec"

func configureHiddenCmd(_ *exec.Cmd) {}
