package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	gateway "ssh-gateway"
	"ssh-gateway/updater"
)

func main() {
	var (
		serverURL    = flag.String("server", os.Getenv("SSH_GATEWAY_TUNNEL_SERVER"), "SSH Gateway 地址，例如 https://ssh.example.com")
		token        = flag.String("token", os.Getenv("SSH_GATEWAY_TUNNEL_TOKEN"), "反连通道令牌（建议通过环境变量 SSH_GATEWAY_TUNNEL_TOKEN 传入）")
		tokenFile    = flag.String("token-file", os.Getenv("SSH_GATEWAY_TUNNEL_TOKEN_FILE"), "包含反连通道令牌的文件路径")
		allowAll     = flag.Bool("allow-all", envBool("SSH_GATEWAY_TUNNEL_ALLOW_ALL"), "允许转发到任意目标地址（默认仅允许本机和局域网地址）")
		allowCIDRs   = flag.String("allow-cidrs", os.Getenv("SSH_GATEWAY_TUNNEL_ALLOW_CIDRS"), "额外允许转发的目标网段或 IP，逗号分隔")
		insecureTLS  = flag.Bool("insecure", envBool("SSH_GATEWAY_TUNNEL_INSECURE"), "跳过 HTTPS 证书校验（仅建议自签名测试环境使用）")
		dialTimeout  = flag.Duration("dial-timeout", 10*time.Second, "连接与拨号超时")
		showVersion  = flag.Bool("version", false, "显示版本信息")
	)
	flag.Parse()

	if *showVersion {
		fmt.Println(updater.Version)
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
		fmt.Fprintln(os.Stderr, "或设置环境变量 SSH_GATEWAY_TUNNEL_SERVER 与 SSH_GATEWAY_TUNNEL_TOKEN。")
		os.Exit(2)
	}

	var cidrs []string
	if strings.TrimSpace(*allowCIDRs) != "" {
		for _, part := range strings.Split(*allowCIDRs, ",") {
			if p := strings.TrimSpace(part); p != "" {
				cidrs = append(cidrs, p)
			}
		}
	}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	slog.Info("正在启动 SSH Gateway 反连通道程序", "版本", updater.Version, "允许全部目标", *allowAll)
	err := gateway.RunTunnelAgent(ctx, gateway.TunnelAgentConfig{
		ServerURL:          *serverURL,
		Token:              resolvedToken,
		Version:            updater.Version,
		AllowAll:           *allowAll,
		AllowCIDRs:         cidrs,
		InsecureSkipVerify: *insecureTLS,
		DialTimeout:        *dialTimeout,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "启动失败：%v\n", err)
		os.Exit(1)
	}
}

func envBool(key string) bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv(key)))
	return v == "1" || v == "true" || v == "yes"
}
