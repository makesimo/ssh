//go:build !windows && !linux

package gateway

import (
	"context"
	"os"
	"os/exec"
	"strings"
)

func defaultAgentShell(override string) string {
	if s := strings.TrimSpace(override); s != "" {
		return s
	}
	if env := strings.TrimSpace(os.Getenv("SHELL")); env != "" {
		return env
	}
	return "/bin/sh"
}

func buildAgentExecCommand(ctx context.Context, shellOverride, command string) *exec.Cmd {
	shell := defaultAgentShell(shellOverride)
	return exec.CommandContext(ctx, shell, "-c", command)
}

func startAgentPTYSession(ctx context.Context, shellOverride string, _ bool, _ string, _, _ uint32, extraEnv []string) (agentPTYSession, error) {
	return startPipeAgentSession(ctx, defaultAgentShell(shellOverride), nil, extraEnv)
}
