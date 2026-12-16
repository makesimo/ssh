package gateway

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"runtime"
	"strings"
)

func resolveAgentClientID(configured, hostname string) string {
	if id := cleanTunnelHeaderField(configured, 64); id != "" {
		return id
	}
	raw := strings.TrimSpace(detectOSMachineID())
	if raw == "" {
		if strings.TrimSpace(hostname) == "" {
			hostname, _ = os.Hostname()
		}
		raw = runtime.GOOS + ":" + runtime.GOARCH + ":" + strings.TrimSpace(hostname)
	}
	sum := sha256.Sum256([]byte("ssh-gateway-tunnel-client:" + raw))
	return "cid_" + hex.EncodeToString(sum[:8])
}
