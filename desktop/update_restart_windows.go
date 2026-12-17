//go:build windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"syscall"
)

func relaunchUpdatedExecutable(exePath, oldPath string) error {
	script, err := os.CreateTemp("", "ssh-gateway-restart-*.cmd")
	if err != nil {
		return fmt.Errorf("创建重启脚本失败：%w", err)
	}
	scriptPath := script.Name()
	content := "@echo off\r\n" +
		"chcp 65001 >nul\r\n" +
		"set \"PID=%SSH_GATEWAY_WAIT_PID%\"\r\n" +
		"set \"EXE=%SSH_GATEWAY_RESTART_EXE%\"\r\n" +
		"set \"OLD=%SSH_GATEWAY_OLD_EXE%\"\r\n" +
		"set /a COUNT=0\r\n" +
		":wait\r\n" +
		"tasklist /FI \"PID eq %PID%\" 2>nul | find \"%PID%\" >nul\r\n" +
		"if errorlevel 1 goto launch\r\n" +
		"set /a COUNT+=1\r\n" +
		"if %COUNT% GEQ 30 goto launch\r\n" +
		"ping -n 2 127.0.0.1 >nul\r\n" +
		"goto wait\r\n" +
		":launch\r\n" +
		"if exist \"%OLD%\" del /f /q \"%OLD%\" >nul 2>nul\r\n" +
		"start \"\" \"%EXE%\"\r\n" +
		"del /f /q \"%~f0\" >nul 2>nul\r\n"
	if _, err := script.WriteString(content); err != nil {
		script.Close()
		_ = os.Remove(scriptPath)
		return fmt.Errorf("写入重启脚本失败：%w", err)
	}
	if err := script.Close(); err != nil {
		_ = os.Remove(scriptPath)
		return fmt.Errorf("保存重启脚本失败：%w", err)
	}

	cmd := exec.Command("cmd.exe", "/C", scriptPath)
	cmd.Env = append(os.Environ(),
		"SSH_GATEWAY_WAIT_PID="+strconv.Itoa(os.Getpid()),
		"SSH_GATEWAY_RESTART_EXE="+exePath,
		"SSH_GATEWAY_OLD_EXE="+oldPath,
	)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if err := cmd.Start(); err != nil {
		_ = os.Remove(scriptPath)
		return fmt.Errorf("启动重启脚本失败：%w", err)
	}
	return nil
}
