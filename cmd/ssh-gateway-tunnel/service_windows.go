//go:build windows

package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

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
		serviceName = "ssh-gateway-tunnel"
	}
	return true, svc.Run(serviceName, &tunnelWindowsService{runner: runner})
}

func installWindowsService(serviceName, envFile string) error {
	serviceName = strings.TrimSpace(serviceName)
	if serviceName == "" {
		serviceName = "ssh-gateway-tunnel"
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

	if existing, err := m.OpenService(serviceName); err == nil {
		stopServiceBestEffort(existing)
		_ = existing.Delete()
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
		serviceName = "ssh-gateway-tunnel"
	}
	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("连接 Windows 服务管理器失败（请使用管理员权限运行）：%w", err)
	}
	defer m.Disconnect()

	s, err := m.OpenService(serviceName)
	if err != nil {
		return nil
	}
	defer s.Close()

	stopServiceBestEffort(s)
	if err := s.Delete(); err != nil {
		return fmt.Errorf("删除 Windows 服务失败：%w", err)
	}
	return nil
}

func stopServiceBestEffort(s *mgr.Service) {
	status, err := s.Control(svc.Stop)
	if err != nil {
		return
	}
	deadline := time.Now().Add(10 * time.Second)
	for status.State != svc.Stopped && time.Now().Before(deadline) {
		time.Sleep(300 * time.Millisecond)
		next, err := s.Query()
		if err != nil {
			return
		}
		status = next
	}
}
