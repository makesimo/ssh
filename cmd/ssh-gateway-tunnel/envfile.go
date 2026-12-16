package main

import (
	"bufio"
	"fmt"
	"os"
	"strings"
)

func extractEnvFileArg(args []string) string {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "-env-file" || arg == "--env-file" {
			if i+1 < len(args) {
				return strings.TrimSpace(args[i+1])
			}
			return ""
		}
		if strings.HasPrefix(arg, "-env-file=") {
			return strings.TrimSpace(strings.TrimPrefix(arg, "-env-file="))
		}
		if strings.HasPrefix(arg, "--env-file=") {
			return strings.TrimSpace(strings.TrimPrefix(arg, "--env-file="))
		}
	}
	return strings.TrimSpace(os.Getenv("SSH_GATEWAY_TUNNEL_ENV_FILE"))
}

func loadEnvFile(path string) error {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("读取配置文件 %s 失败：%w", path, err)
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	firstLine := true
	for scanner.Scan() {
		line := scanner.Text()
		if firstLine {
			line = strings.TrimPrefix(line, "\uFEFF")
			firstLine = false
		}
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		val = strings.TrimSpace(val)
		if key == "" {
			continue
		}
		if len(val) >= 2 && ((val[0] == '"' && val[len(val)-1] == '"') || (val[0] == '\'' && val[len(val)-1] == '\'')) {
			val = val[1 : len(val)-1]
		}
		if _, exists := os.LookupEnv(key); !exists {
			_ = os.Setenv(key, val)
		}
	}
	if err := scanner.Err(); err != nil {
		return fmt.Errorf("解析配置文件 %s 失败：%w", path, err)
	}
	return nil
}
