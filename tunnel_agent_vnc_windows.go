//go:build windows

package gateway

import (
	"os"
	"path/filepath"
	"strings"
)

func resolveDefaultVNCBinary(configured string) (string, []string) {
	bin := strings.TrimSpace(configured)
	if bin != "" {
		if strings.EqualFold(filepath.Base(bin), "tvnserver.exe") {
			return bin, []string{"-run"}
		}
		return bin, nil
	}

	candidates := []string{}
	if exe, err := os.Executable(); err == nil {
		candidates = append(candidates, filepath.Join(filepath.Dir(exe), "tvnserver.exe"))
	}
	candidates = append(candidates,
		`C:\Program Files\TightVNC\tvnserver.exe`,
		`C:\Program Files (x86)\TightVNC\tvnserver.exe`,
	)
	for _, path := range candidates {
		if info, err := os.Stat(path); err == nil && !info.IsDir() {
			return path, []string{"-run"}
		}
	}
	return "", nil
}
