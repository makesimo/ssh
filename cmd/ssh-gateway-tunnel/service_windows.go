//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	gateway "ssh-gateway"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

type tunnelWindowsService struct {
	runner func(ctx context.Context) error
}

func (s *tunnelWindowsService) Execute(_ []string, r <-chan svc.ChangeRequest, status chan<- svc.Status) (bool, uint32) {
	const accepted = svc.AcceptStop | svc.AcceptShutdown
	status <- svc.Status{State: svc.StartPending}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan error, 1)
	go func() {
		done <- s.runner(ctx)
	}()

	status <- svc.Status{State: svc.Running, Accepts: accepted}

	for {
		select {
		case err := <-done:
			status <- svc.Status{State: svc.StopPending}
			if err != nil {
				return false, 1
			}
			return false, 0
		case req := <-r:
			switch req.Cmd {
			case svc.Interrogate:
				status <- req.CurrentStatus
			case svc.Stop, svc.Shutdown:
				status <- svc.Status{State: svc.StopPending}
				cancel()
				select {
				case <-done:
				case <-time.After(10 * time.Second):
				}
				return false, 0
			}
		}
	}
}

func runAsWindowsServiceIfNeeded(serviceName string, runner func(ctx context.Context) error) (bool, error) {
	isService, err := svc.IsWindowsService()
	if err != nil || !isService {
		return false, err
	}
	if strings.TrimSpace(serviceName) == "" {
		serviceName = "ssh-ai-agent"
	}
	return true, svc.Run(serviceName, &tunnelWindowsService{runner: runner})
}

func serviceBinaryMatchesTunnelAgent(binaryPathName, currentExe string) bool {
	lower := strings.ToLower(strings.TrimSpace(binaryPathName))
	if lower == "" {
		return false
	}
	if strings.Contains(lower, "ssh-ai-agent") || strings.Contains(lower, "sshgatewaytunnel") {
		return true
	}
	if currentExe != "" && strings.Contains(lower, strings.ToLower(currentExe)) {
		return true
	}
	return false
}

func clearServiceRecoveryAndDisable(s *mgr.Service) {
	_ = s.ResetRecoveryActions()
	_ = s.SetRecoveryActionsOnNonCrashFailures(false)
	if cfg, err := s.Config(); err == nil {
		cfg.StartType = mgr.StartDisabled
		_ = s.UpdateConfig(cfg)
	}
}

func terminateProcessByPID(pid uint32) {
	if pid == 0 || pid == uint32(os.Getpid()) {
		return
	}
	h, err := windows.OpenProcess(windows.PROCESS_TERMINATE|windows.SYNCHRONIZE, false, pid)
	if err != nil {
		return
	}
	defer windows.CloseHandle(h)
	_ = windows.TerminateProcess(h, 0)
	_, _ = windows.WaitForSingleObject(h, 2000)
}

func disableStopAndDeleteService(s *mgr.Service, forceKill bool) error {
	clearServiceRecoveryAndDisable(s)
	stopServiceBestEffort(s, forceKill)
	err := s.Delete()
	if err != nil &&
		!errors.Is(err, windows.ERROR_SERVICE_MARKED_FOR_DELETE) &&
		!errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		return err
	}
	return nil
}

func installWindowsService(serviceName, envFile string) error {
	serviceName = strings.TrimSpace(serviceName)
	if serviceName == "" {
		serviceName = "ssh-ai-agent"
	}
	exePath, err := os.Executable()
	if err != nil {
		return fmt.Errorf("获取当前程序路径失败：%w", err)
	}
	exePath, err = filepath.Abs(exePath)
	if err != nil {
		return err
	}

	args := []string{}
	if strings.TrimSpace(envFile) != "" {
		absEnv, err := filepath.Abs(strings.TrimSpace(envFile))
		if err != nil {
			return err
		}
		args = append(args, "-service-name", serviceName, "-env-file", absEnv)
	} else {
		args = append(args, "-service-name", serviceName)
	}

	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("连接 Windows 服务管理器失败（请使用管理员权限运行）：%w", err)
	}
	defer m.Disconnect()

	// 若存在历史遗留的 ssh-gateway-tunnel 服务指向同一通道程序，先一并停用清理，避免双服务冲突拉起。
	for _, legacyName := range []string{"ssh-gateway-tunnel", "ssh-ai-agent"} {
		if strings.EqualFold(legacyName, serviceName) {
			continue
		}
		if legacySvc, openErr := m.OpenService(legacyName); openErr == nil {
			if cfg, cfgErr := legacySvc.Config(); cfgErr == nil && serviceBinaryMatchesTunnelAgent(cfg.BinaryPathName, exePath) {
				_ = disableStopAndDeleteService(legacySvc, true)
			}
			_ = legacySvc.Close()
		}
	}

	if existing, err := m.OpenService(serviceName); err == nil {
		_ = disableStopAndDeleteService(existing, true)
		_ = existing.Close()
		time.Sleep(500 * time.Millisecond)
	}

	s, err := m.CreateService(serviceName, exePath, mgr.Config{
		StartType:   mgr.StartAutomatic,
		DisplayName: fmt.Sprintf("SSH Gateway Tunnel (%s)", serviceName),
		Description: "SSH Gateway reverse tunnel agent with built-in Go SSH and loopback VNC forwarding.",
	}, args...)
	if err != nil {
		return fmt.Errorf("注册 Windows 服务失败：%w", err)
	}
	defer s.Close()

	_ = s.SetRecoveryActions([]mgr.RecoveryAction{
		{Type: mgr.ServiceRestart, Delay: 5 * time.Second},
		{Type: mgr.ServiceRestart, Delay: 15 * time.Second},
		{Type: mgr.ServiceRestart, Delay: 30 * time.Second},
	}, 86400)

	if err := s.Start(); err != nil {
		return fmt.Errorf("启动 Windows 服务失败：%w", err)
	}
	return nil
}

func uninstallWindowsService(serviceName string) error {
	serviceName = strings.TrimSpace(serviceName)
	if serviceName == "" {
		serviceName = "ssh-ai-agent"
	}
	exePath, _ := os.Executable()
	if exePath != "" {
		if abs, err := filepath.Abs(exePath); err == nil {
			exePath = abs
		}
	}

	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("连接 Windows 服务管理器失败（请使用管理员权限运行）：%w", err)
	}
	defer m.Disconnect()

	seen := map[string]bool{}
	candidates := []string{}
	addCandidate := func(name string) {
		n := strings.TrimSpace(name)
		if n == "" {
			return
		}
		key := strings.ToLower(n)
		if seen[key] {
			return
		}
		seen[key] = true
		candidates = append(candidates, n)
	}

	addCandidate(serviceName)
	addCandidate("ssh-ai-agent")
	addCandidate("ssh-gateway-tunnel")

	if allNames, listErr := m.ListServices(); listErr == nil {
		for _, name := range allNames {
			if seen[strings.ToLower(name)] {
				continue
			}
			s, openErr := m.OpenService(name)
			if openErr != nil {
				continue
			}
			cfg, cfgErr := s.Config()
			_ = s.Close()
			if cfgErr == nil && serviceBinaryMatchesTunnelAgent(cfg.BinaryPathName, exePath) {
				addCandidate(name)
			}
		}
	}

	var firstErr error
	for _, name := range candidates {
		s, openErr := m.OpenService(name)
		if openErr != nil {
			continue
		}
		if !strings.EqualFold(name, serviceName) {
			if cfg, cfgErr := s.Config(); cfgErr == nil && !serviceBinaryMatchesTunnelAgent(cfg.BinaryPathName, exePath) {
				_ = s.Close()
				continue
			}
		}
		if delErr := disableStopAndDeleteService(s, true); delErr != nil && firstErr == nil && strings.EqualFold(name, serviceName) {
			firstErr = fmt.Errorf("删除 Windows 服务失败：%w", delErr)
		}
		_ = s.Close()
	}
	return firstErr
}

func stopServiceBestEffort(s *mgr.Service, forceKill bool) {
	var lastPID uint32
	status, err := s.Query()
	if err == nil {
		if status.ProcessId != 0 {
			lastPID = status.ProcessId
		}
		if status.State == svc.Stopped {
			return
		}
	}
	if st, ctrlErr := s.Control(svc.Stop); ctrlErr == nil {
		status = st
		if st.ProcessId != 0 {
			lastPID = st.ProcessId
		}
	}
	deadline := time.Now().Add(6 * time.Second)
	for status.State != svc.Stopped && time.Now().Before(deadline) {
		time.Sleep(250 * time.Millisecond)
		next, qErr := s.Query()
		if qErr != nil {
			break
		}
		status = next
		if next.ProcessId != 0 {
			lastPID = next.ProcessId
		}
	}
	if status.State != svc.Stopped && forceKill && lastPID != 0 {
		terminateProcessByPID(lastPID)
		waitEnd := time.Now().Add(2 * time.Second)
		for time.Now().Before(waitEnd) {
			next, qErr := s.Query()
			if qErr != nil || next.State == svc.Stopped {
				break
			}
			time.Sleep(150 * time.Millisecond)
		}
	}
}

// triggerPlatformSelfUninstall 在收到服务端远程删除通道指令时执行：
//  1. 立即通过 SCM 清空服务崩溃恢复动作并标记删除（防止进程退出后被 5s 自动拉起）；
//  2. 启动独立脱钩的隐藏 PowerShell 清理进程，待当前 PID 退出后彻底清理服务、托盘、残余进程与安装目录文件。
func triggerPlatformSelfUninstall(serviceName, envFile string, uninstallVNC bool) {
	serviceName = strings.TrimSpace(serviceName)
	if serviceName == "" {
		serviceName = "ssh-ai-agent"
	}
	exePath, _ := os.Executable()
	if exePath != "" {
		if abs, err := filepath.Abs(exePath); err == nil {
			exePath = abs
		}
	}

	if m, err := mgr.Connect(); err == nil {
		for _, name := range []string{serviceName, "ssh-ai-agent", "ssh-gateway-tunnel"} {
			s, openErr := m.OpenService(name)
			if openErr != nil {
				continue
			}
			if !strings.EqualFold(name, serviceName) {
				if cfg, cfgErr := s.Config(); cfgErr == nil && !serviceBinaryMatchesTunnelAgent(cfg.BinaryPathName, exePath) {
					_ = s.Close()
					continue
				}
			}
			clearServiceRecoveryAndDisable(s)
			_ = s.Delete()
			_ = s.Close()
		}
		_ = m.Disconnect()
	}

	installDir := ""
	targetExe := ""
	if exePath != "" {
		dir := filepath.Dir(exePath)
		lowerBase := strings.ToLower(filepath.Base(exePath))
		if strings.Contains(strings.ToLower(dir), "sshgatewaytunnel") {
			installDir = dir
			targetExe = exePath
		} else if strings.Contains(lowerBase, "ssh-ai-agent") || strings.Contains(lowerBase, "ssh-gateway-tunnel") {
			targetExe = exePath
		}
	}
	if installDir == "" && strings.TrimSpace(envFile) != "" {
		if absEnv, err := filepath.Abs(strings.TrimSpace(envFile)); err == nil {
			dir := filepath.Dir(absEnv)
			if strings.Contains(strings.ToLower(dir), "sshgatewaytunnel") {
				installDir = dir
			}
		}
	}

	batch := gateway.BuildWindowsTunnelCleanupBatchWithOptions(serviceName, installDir, targetExe, os.Getpid(), uninstallVNC)
	tmpFile, err := os.CreateTemp("", "sgt-uninstall-*.cmd")
	if err != nil {
		return
	}
	scriptPath := tmpFile.Name()
	if _, err := tmpFile.WriteString(batch); err != nil {
		_ = tmpFile.Close()
		_ = os.Remove(scriptPath)
		return
	}
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(scriptPath)
		return
	}

	comspec := strings.TrimSpace(os.Getenv("COMSPEC"))
	if comspec == "" {
		if resolved, lookErr := exec.LookPath("cmd.exe"); lookErr == nil && resolved != "" {
			comspec = resolved
		} else {
			comspec = "cmd.exe"
		}
	}

	// 注意：Win32 CreateProcessW 中 DETACHED_PROCESS 与 CREATE_NO_WINDOW 互斥，同时设置会返回 ERROR_INVALID_PARAMETER (87)。
	flagCandidates := []uint32{
		windows.CREATE_BREAKAWAY_FROM_JOB | windows.CREATE_NEW_PROCESS_GROUP | windows.CREATE_NO_WINDOW,
		windows.CREATE_NEW_PROCESS_GROUP | windows.CREATE_NO_WINDOW,
		0,
	}
	started := false
	for _, flags := range flagCandidates {
		cmd := exec.Command(comspec, "/d", "/c", scriptPath)
		cmd.SysProcAttr = &syscall.SysProcAttr{
			HideWindow:    true,
			CreationFlags: flags,
		}
		if startErr := cmd.Start(); startErr == nil {
			started = true
			break
		}
	}
	if !started {
		_ = os.Remove(scriptPath)
	}
}
