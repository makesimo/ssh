package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	gateway "ssh-gateway"
	"ssh-gateway/updater"
)

func main() {
	if envPath := extractEnvFileArg(os.Args[1:]); envPath != "" {
		if err := loadEnvFile(envPath); err != nil {
			fmt.Fprintf(os.Stderr, "%v\n", err)
			os.Exit(1)
		}
	}

	var (
		envFile          = flag.String("env-file", os.Getenv("SSH_GATEWAY_TUNNEL_ENV_FILE"), "KEY=VALUE 配置文件路径（推荐用于 Windows Service 避免命令行暴露令牌）")
		serviceName      = flag.String("service-name", envDefault("SSH_GATEWAY_TUNNEL_SERVICE_NAME", "ssh-ai-agent"), "Windows 服务名称")
		serviceInstall   = flag.Bool("service-install", false, "注册并启动 Windows Service（仅 Windows）")
		serviceUninstall = flag.Bool("service-uninstall", false, "停止并卸载 Windows Service（仅 Windows）")
		serverURL        = flag.String("server", os.Getenv("SSH_GATEWAY_TUNNEL_SERVER"), "SSH Gateway 地址，例如 https://ssh.example.com")
		token            = flag.String("token", os.Getenv("SSH_GATEWAY_TUNNEL_TOKEN"), "反连通道令牌（建议通过环境变量 SSH_GATEWAY_TUNNEL_TOKEN 传入）")
		clientID         = flag.String("client-id", os.Getenv("SSH_GATEWAY_TUNNEL_CLIENT_ID"), "客户端唯一标识（留空自动基于本机机器 ID 生成，用于通道首次绑定防重复接入）")
		tokenFile        = flag.String("token-file", os.Getenv("SSH_GATEWAY_TUNNEL_TOKEN_FILE"), "包含反连通道令牌的文件路径")
		allowAll         = flag.Bool("allow-all", envBool("SSH_GATEWAY_TUNNEL_ALLOW_ALL"), "允许转发到任意目标地址（默认仅允许本机和局域网地址）")
		allowCIDRs       = flag.String("allow-cidrs", os.Getenv("SSH_GATEWAY_TUNNEL_ALLOW_CIDRS"), "额外允许转发的目标网段或 IP，逗号分隔")
		enableSSH        = flag.Bool("enable-ssh", envBool("SSH_GATEWAY_TUNNEL_ENABLE_SSH"), "启用 Agent 内置 Go SSH 服务（虚拟目标 agent.internal:22，支持 Exec/PTY/SFTP）")
		sshUser          = flag.String("ssh-user", os.Getenv("SSH_GATEWAY_TUNNEL_SSH_USER"), "内置 SSH 限定登录用户名（留空表示不限制用户名）")
		sshPassword      = flag.String("ssh-password", os.Getenv("SSH_GATEWAY_TUNNEL_SSH_PASSWORD"), "内置 SSH 密码（留空且未配公钥时默认使用反连通道令牌）")
		sshPasswordFile  = flag.String("ssh-password-file", os.Getenv("SSH_GATEWAY_TUNNEL_SSH_PASSWORD_FILE"), "包含内置 SSH 密码的文件路径")
		sshAuthKeysFile  = flag.String("ssh-authorized-keys-file", os.Getenv("SSH_GATEWAY_TUNNEL_SSH_AUTHORIZED_KEYS_FILE"), "内置 SSH 允许的 OpenSSH 公钥文件路径")
		sshHostKeyFile   = flag.String("ssh-host-key-file", os.Getenv("SSH_GATEWAY_TUNNEL_SSH_HOST_KEY_FILE"), "内置 SSH 持久化主机密钥文件路径（不存在时自动生成）")
		sshShell         = flag.String("ssh-shell", os.Getenv("SSH_GATEWAY_TUNNEL_SSH_SHELL"), "内置 SSH 使用的 Shell 路径（例如 powershell.exe、cmd.exe 或 /bin/bash）")
		enableVNC        = flag.Bool("enable-vnc", envBool("SSH_GATEWAY_TUNNEL_ENABLE_VNC"), "启用本机回环 VNC 转发与托管（虚拟目标 agent.internal:5900 -> 127.0.0.1:<port>）")
		vncPort          = flag.Int("vnc-port", envInt("SSH_GATEWAY_TUNNEL_VNC_PORT", gateway.TunnelAgentVNCPort), "本机 VNC 回环监听端口（默认 5900）")
		vncBinary        = flag.String("vnc-bin", os.Getenv("SSH_GATEWAY_TUNNEL_VNC_BIN"), "本机 VNC 可执行文件路径（Windows 留空时自动检测 TightVNC tvnserver.exe）")
		insecureTLS      = flag.Bool("insecure", envBool("SSH_GATEWAY_TUNNEL_INSECURE"), "跳过 HTTPS 证书校验（仅建议自签名测试环境使用）")
		dialTimeout      = flag.Duration("dial-timeout", 10*time.Second, "连接与拨号超时")
		showVersion      = flag.Bool("version", false, "显示版本信息")
	)
	flag.Parse()

	if *showVersion {
		fmt.Println(updater.Version)
		return
	}
	if *serviceUninstall {
		if err := uninstallWindowsService(*serviceName); err != nil {
			fmt.Fprintf(os.Stderr, "%v\n", err)
			os.Exit(1)
		}
		fmt.Printf("已卸载 Windows 服务：%s\n", *serviceName)
		return
	}
	if *serviceInstall {
		if err := installWindowsService(*serviceName, *envFile); err != nil {
			fmt.Fprintf(os.Stderr, "%v\n", err)
			os.Exit(1)
		}
		fmt.Printf("已安装并启动 Windows 服务：%s\n", *serviceName)
		return
	}

	resolvedToken := strings.TrimSpace(*token)
	if resolvedToken == "" && strings.TrimSpace(*tokenFile) != "" {
		raw, err := os.ReadFile(strings.TrimSpace(*tokenFile))
		if err != nil {
			fmt.Fprintf(os.Stderr, "读取令牌文件失败：%v\n", err)
			os.Exit(1)
		}
		resolvedToken = strings.TrimSpace(string(raw))
	}
	if strings.TrimSpace(*serverURL) == "" || resolvedToken == "" {
		fmt.Fprintln(os.Stderr, "用法：ssh-gateway-tunnel -server <网关地址> -token <通道令牌>")
		fmt.Fprintln(os.Stderr, "或设置环境变量 SSH_GATEWAY_TUNNEL_SERVER 与 SSH_GATEWAY_TUNNEL_TOKEN（或使用 -env-file）。")
		os.Exit(2)
	}

	resolvedSSHPassword := *sshPassword
	if resolvedSSHPassword == "" && strings.TrimSpace(*sshPasswordFile) != "" {
		raw, err := os.ReadFile(strings.TrimSpace(*sshPasswordFile))
		if err != nil {
			fmt.Fprintf(os.Stderr, "读取内置 SSH 密码文件失败：%v\n", err)
			os.Exit(1)
		}
		resolvedSSHPassword = strings.TrimSpace(string(raw))
	}
	resolvedAuthKeys := ""
	if strings.TrimSpace(*sshAuthKeysFile) != "" {
		raw, err := os.ReadFile(strings.TrimSpace(*sshAuthKeysFile))
		if err != nil {
			fmt.Fprintf(os.Stderr, "读取内置 SSH 公钥文件失败：%v\n", err)
			os.Exit(1)
		}
		resolvedAuthKeys = string(raw)
	}

	var cidrs []string
	if strings.TrimSpace(*allowCIDRs) != "" {
		for _, part := range strings.Split(*allowCIDRs, ",") {
			if p := strings.TrimSpace(part); p != "" {
				cidrs = append(cidrs, p)
			}
		}
	}

	agentCfg := gateway.TunnelAgentConfig{
		ServerURL:          *serverURL,
		Token:              resolvedToken,
		ClientID:           *clientID,
		Version:            updater.Version,
		AllowAll:           *allowAll,
		AllowCIDRs:         cidrs,
		EnableSSH:          *enableSSH,
		SSHUser:            *sshUser,
		SSHPassword:        resolvedSSHPassword,
		SSHAuthorizedKeys:  resolvedAuthKeys,
		SSHHostKeyFile:     *sshHostKeyFile,
		SSHShell:           *sshShell,
		EnableVNC:          *enableVNC,
		VNCPort:            *vncPort,
		VNCBinary:          *vncBinary,
		InsecureSkipVerify: *insecureTLS,
		DialTimeout:        *dialTimeout,
		OnUninstallWithOptions: func(opts gateway.TunnelAgentUninstallOptions) {
			triggerPlatformSelfUninstall(*serviceName, *envFile, opts.UninstallVNC)
		},
	}

	run := func(ctx context.Context) error {
		slog.Info("正在启动 SSH Gateway 反连通道程序", "版本", updater.Version, "允许全部目标", *allowAll, "内置SSH", *enableSSH, "VNC托管", *enableVNC)
		return gateway.RunTunnelAgent(ctx, agentCfg)
	}

	if handled, err := runAsWindowsServiceIfNeeded(*serviceName, run); handled {
		if err != nil {
			os.Exit(1)
		}
		return
	}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	if err := run(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "启动失败：%v\n", err)
		os.Exit(1)
	}
}

func envBool(key string) bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv(key)))
	return v == "1" || v == "true" || v == "yes"
}

func envDefault(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func envInt(key string, fallback int) int {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return fallback
	}
	return n
}
