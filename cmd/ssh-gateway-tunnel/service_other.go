//go:build !windows

package main

import (
	"context"
	"fmt"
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
