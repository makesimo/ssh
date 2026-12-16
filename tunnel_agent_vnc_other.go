//go:build !windows

package gateway

import "strings"

func resolveDefaultVNCBinary(configured string) (string, []string) {
	return strings.TrimSpace(configured), nil
}
