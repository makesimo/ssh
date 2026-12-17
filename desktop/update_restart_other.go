//go:build !windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
)

func relaunchUpdatedExecutable(exePath, _ string) error {
	script := `pid="$SSH_GATEWAY_WAIT_PID"
i=0
while kill -0 "$pid" 2>/dev/null && [ "$i" -lt 30 ]; do
  sleep 0.5
  i=$((i + 1))
done
exec "$SSH_GATEWAY_RESTART_EXE"`
	cmd := exec.Command("sh", "-c", script)
	cmd.Env = append(os.Environ(),
		"SSH_GATEWAY_WAIT_PID="+strconv.Itoa(os.Getpid()),
		"SSH_GATEWAY_RESTART_EXE="+exePath,
	)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("启动新版本失败：%w", err)
	}
	return nil
}
