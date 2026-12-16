//go:build linux

package gateway

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"

	"golang.org/x/sys/unix"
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

type linuxPTYSession struct {
	ptmx       *os.File
	cmd        *exec.Cmd
	stopCancel func() bool
	closeOnce  sync.Once
	waitOnce   sync.Once
	exitCode   int
}

func openLinuxPTY(cols, rows uint32) (*os.File, *os.File, error) {
	ptmx, err := os.OpenFile("/dev/ptmx", os.O_RDWR, 0)
	if err != nil {
		return nil, nil, err
	}
	if err := unix.IoctlSetPointerInt(int(ptmx.Fd()), unix.TIOCSPTLCK, 0); err != nil {
		_ = ptmx.Close()
		return nil, nil, err
	}
	n, err := unix.IoctlGetInt(int(ptmx.Fd()), unix.TIOCGPTN)
	if err != nil {
		_ = ptmx.Close()
		return nil, nil, err
	}
	pts, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", n), os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		_ = ptmx.Close()
		return nil, nil, err
	}
	if cols == 0 {
		cols = 80
	}
	if rows == 0 {
		rows = 24
	}
	_ = unix.IoctlSetWinsize(int(ptmx.Fd()), unix.TIOCSWINSZ, &unix.Winsize{
		Row: uint16(rows),
		Col: uint16(cols),
	})
	return ptmx, pts, nil
}

func startAgentPTYSession(ctx context.Context, shellOverride string, wantPTY bool, term string, cols, rows uint32, extraEnv []string) (agentPTYSession, error) {
	shell := defaultAgentShell(shellOverride)
	if !wantPTY {
		return startPipeAgentSession(ctx, shell, nil, extraEnv)
	}
	ptmx, pts, err := openLinuxPTY(cols, rows)
	if err != nil {
		return startPipeAgentSession(ctx, shell, nil, extraEnv)
	}

	cmd := exec.Command(shell)
	env := append(os.Environ(), extraEnv...)
	if strings.TrimSpace(term) != "" {
		env = append(env, "TERM="+term)
	}
	cmd.Env = env
	cmd.Stdin = pts
	cmd.Stdout = pts
	cmd.Stderr = pts
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setsid:  true,
		Setctty: true,
	}

	if err := cmd.Start(); err != nil {
		_ = pts.Close()
		_ = ptmx.Close()
		return nil, err
	}
	_ = pts.Close()

	sess := &linuxPTYSession{
		ptmx: ptmx,
		cmd:  cmd,
	}
	sess.stopCancel = context.AfterFunc(ctx, func() {
		_ = sess.Close()
	})
	return sess, nil
}

func (s *linuxPTYSession) Read(p []byte) (int, error) {
	return s.ptmx.Read(p)
}

func (s *linuxPTYSession) Write(p []byte) (int, error) {
	return s.ptmx.Write(p)
}

func (s *linuxPTYSession) Resize(cols, rows uint32) error {
	return unix.IoctlSetWinsize(int(s.ptmx.Fd()), unix.TIOCSWINSZ, &unix.Winsize{
		Row: uint16(rows),
		Col: uint16(cols),
	})
}

func (s *linuxPTYSession) Wait() int {
	s.waitOnce.Do(func() {
		err := s.cmd.Wait()
		if err == nil {
			s.exitCode = 0
			return
		}
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			s.exitCode = exitErr.ExitCode()
			return
		}
		s.exitCode = 1
	})
	return s.exitCode
}

func (s *linuxPTYSession) Close() error {
	s.closeOnce.Do(func() {
		if s.stopCancel != nil {
			s.stopCancel()
		}
		if s.cmd.Process != nil {
			_ = s.cmd.Process.Kill()
		}
		_ = s.ptmx.Close()
	})
	return nil
}
