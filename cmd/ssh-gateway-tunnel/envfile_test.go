package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestExtractAndLoadEnvFile(t *testing.T) {
	if got := extractEnvFileArg([]string{"-server", "https://a", "-env-file", "/tmp/a.env"}); got != "/tmp/a.env" {
		t.Fatalf("extractEnvFileArg 失败：%q", got)
	}
	if got := extractEnvFileArg([]string{"--env-file=/tmp/b.env"}); got != "/tmp/b.env" {
		t.Fatalf("extractEnvFileArg 等号形式失败：%q", got)
	}

	envPath := filepath.Join(t.TempDir(), "agent.env")
	content := "\uFEFF# comment\nSSH_GATEWAY_TUNNEL_TEST_A=hello\nSSH_GATEWAY_TUNNEL_TEST_B=\"quoted value\"\nSSH_GATEWAY_TUNNEL_TEST_EXIST=from-file\n"
	if err := os.WriteFile(envPath, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SSH_GATEWAY_TUNNEL_TEST_EXIST", "from-env")
	t.Cleanup(func() {
		_ = os.Unsetenv("SSH_GATEWAY_TUNNEL_TEST_A")
		_ = os.Unsetenv("SSH_GATEWAY_TUNNEL_TEST_B")
	})

	if err := loadEnvFile(envPath); err != nil {
		t.Fatalf("loadEnvFile 失败：%v", err)
	}
	if got := os.Getenv("SSH_GATEWAY_TUNNEL_TEST_A"); got != "hello" {
		t.Fatalf("TEST_A 不匹配：%q", got)
	}
	if got := os.Getenv("SSH_GATEWAY_TUNNEL_TEST_B"); got != "quoted value" {
		t.Fatalf("TEST_B 不匹配：%q", got)
	}
	if got := os.Getenv("SSH_GATEWAY_TUNNEL_TEST_EXIST"); got != "from-env" {
		t.Fatalf("已有环境变量不应被 env-file 覆盖：%q", got)
	}
}
