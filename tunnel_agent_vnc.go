package gateway

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// TunnelAgentVNCPort 是经由反连通道访问 Agent 本机回环 VNC 服务的约定虚拟端口（agent.internal:5900）。
const TunnelAgentVNCPort = 5900

func probeLocalVNCInstalled(cfg TunnelAgentConfig, agentVNC *agentVNCManager) bool {
	if agentVNC != nil {
		return agentVNC.isListening(250 * time.Millisecond)
	}
	if runtime.GOOS != "windows" {
		return false
	}
	port := cfg.VNCPort
	if port <= 0 || port > 65535 {
		port = TunnelAgentVNCPort
	}
	conn, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), 250*time.Millisecond)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

type agentVNCManager struct {
	port       int
	binary     string
	args       []string
	restartMin time.Duration
	restartMax time.Duration

	cancel context.CancelFunc
	wg     sync.WaitGroup
}

func newAgentVNCManager(cfg TunnelAgentConfig) (*agentVNCManager, error) {
	if !cfg.EnableVNC {
		return nil, nil
	}
	port := cfg.VNCPort
	if port == 0 {
		port = TunnelAgentVNCPort
	}
	if port < 1 || port > 65535 {
		return nil, fmt.Errorf("无效的 VNC 端口：%d", port)
	}
	bin, defaultArgs := resolveDefaultVNCBinary(cfg.VNCBinary)
	args := cfg.VNCArgs
	if len(args) == 0 {
		args = defaultArgs
	}
	restartMin := cfg.ReconnectMin
	if restartMin <= 0 {
		restartMin = 1 * time.Second
	}
	restartMax := cfg.ReconnectMax
	if restartMax <= 0 {
		restartMax = 30 * time.Second
	}
	if restartMax < restartMin {
		restartMax = restartMin
	}
	return &agentVNCManager{
		port:       port,
		binary:     bin,
		args:       args,
		restartMin: restartMin,
		restartMax: restartMax,
	}, nil
}

func (m *agentVNCManager) loopbackAddr() string {
	return net.JoinHostPort("127.0.0.1", strconv.Itoa(m.port))
}

func (m *agentVNCManager) isListening(timeout time.Duration) bool {
	conn, err := net.DialTimeout("tcp", m.loopbackAddr(), timeout)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// Start 启动本机 VNC 守护循环（仅在配置了可执行程序且本机端口尚未被外部 VNC 服务占用时拉起子进程）。
func (m *agentVNCManager) Start(parent context.Context) {
	if m == nil {
		return
	}
	ctx, cancel := context.WithCancel(parent)
	m.cancel = cancel
	if strings.TrimSpace(m.binary) == "" {
		slog.Info("Agent VNC 转发已启用（复用本机已有回环 VNC 服务）", "本地地址", m.loopbackAddr())
		return
	}
	slog.Info("Agent VNC 托管已启用", "程序", m.binary, "本地地址", m.loopbackAddr())
	m.wg.Add(1)
	go m.superviseLoop(ctx)
}

func (m *agentVNCManager) superviseLoop(ctx context.Context) {
	defer m.wg.Done()
	backoff := m.restartMin
	for {
		if ctx.Err() != nil {
			return
		}
		// 若已有本机 VNC 服务（例如 TightVNC Windows Service）正在监听，则不重复拉起。
		if m.isListening(300 * time.Millisecond) {
			timer := time.NewTimer(2 * time.Second)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
				continue
			}
		}

		started := time.Now()
		cmd := exec.CommandContext(ctx, m.binary, m.args...)
		if err := cmd.Start(); err != nil {
			slog.Warn("启动本机 VNC 进程失败", "程序", m.binary, "错误", err)
		} else {
			slog.Info("本机 VNC 进程已启动", "程序", m.binary, "PID", cmd.Process.Pid, "本地地址", m.loopbackAddr())
			err = cmd.Wait()
			if ctx.Err() != nil {
				return
			}
			slog.Warn("本机 VNC 进程已退出，准备重启", "程序", m.binary, "错误", err)
		}

		if time.Since(started) >= 5*time.Second {
			backoff = m.restartMin
		}
		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		backoff *= 2
		if backoff > m.restartMax {
			backoff = m.restartMax
		}
	}
}

func (m *agentVNCManager) Dial(ctx context.Context, timeout time.Duration) (net.Conn, error) {
	if m == nil {
		return nil, fmt.Errorf("agent VNC is not enabled")
	}
	if timeout <= 0 {
		timeout = defaultAgentDialTimeout
	}
	dialCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	dialer := &net.Dialer{Timeout: timeout}
	return dialer.DialContext(dialCtx, "tcp", m.loopbackAddr())
}

func (m *agentVNCManager) Close() {
	if m == nil {
		return
	}
	if m.cancel != nil {
		m.cancel()
	}
	m.wg.Wait()
}
