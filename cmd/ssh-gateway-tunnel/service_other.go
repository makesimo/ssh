//go:build !windows

package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"syscall"
)

func runAsWindowsServiceIfNeeded(_ string, _ func(ctx context.Context) error) (bool, error) {
	return false, nil
}

func installWindowsService(_, _ string) error {
	return fmt.Errorf("-service-install 仅在 Windows 平台受支持")
}

func uninstallWindowsService(_ string) error {
	return fmt.Errorf("-service-uninstall 仅在 Windows 平台受支持")
}

var safeSystemdUnitPattern = regexp.MustCompile(`^[A-Za-z0-9._@-]+\.service$`)

// triggerPlatformSelfUninstall 在 Linux 以 root 运行于 systemd 托管服务时，自动停用并移除对应的
// ssh-gateway-tunnel systemd 单元与环境文件，防止 Restart=always 在进程退出后重新拉起；
// 非 systemd 前台进程或测试进程无需额外文件清理，由主循环直接以退出码 0 结束。
func triggerPlatformSelfUninstall(_, envFile string, _ bool) {
	if runtime.GOOS != "linux" || os.Geteuid() != 0 || os.Getenv("INVOCATION_ID") == "" {
		return
	}
	unitName := detectLinuxSystemdServiceUnit()
	if unitName == "" && strings.TrimSpace(envFile) != "" {
		base := filepath.Base(strings.TrimSpace(envFile))
		if strings.HasSuffix(base, ".env") {
			candidate := strings.TrimSuffix(base, ".env") + ".service"
			if safeSystemdUnitPattern.MatchString(candidate) {
				unitName = candidate
			}
		}
	}
	if unitName == "" || !strings.Contains(unitName, "ssh-gateway-tunnel") {
		return
	}
	baseName := strings.TrimSuffix(unitName, ".service")
	unitPath := filepath.Join("/etc/systemd/system", unitName)
	envPath := filepath.Join("/etc/ssh-gateway-tunnel", baseName+".env")
	script := fmt.Sprintf(
		"sleep 1; systemctl disable --now '%s' >/dev/null 2>&1 || true; rm -f '%s' '%s'; systemctl daemon-reload >/dev/null 2>&1 || true",
		strings.ReplaceAll(unitName, "'", ""),
		strings.ReplaceAll(unitPath, "'", ""),
		strings.ReplaceAll(envPath, "'", ""),
	)
	cmd := exec.Command("/bin/sh", "-c", script)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	_ = cmd.Start()
}

func detectLinuxSystemdServiceUnit() string {
	raw, err := os.ReadFile("/proc/self/cgroup")
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(raw), "\n") {
		for _, seg := range strings.Split(strings.TrimSpace(line), "/") {
			if strings.HasSuffix(seg, ".service") && safeSystemdUnitPattern.MatchString(seg) {
				return seg
			}
		}
	}
	return ""
}
