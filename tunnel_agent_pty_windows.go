//go:build windows

package gateway

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	modKernel32                   = windows.NewLazySystemDLL("kernel32.dll")
	procCreatePseudoConsole       = modKernel32.NewProc("CreatePseudoConsole")
	procResizePseudoConsole       = modKernel32.NewProc("ResizePseudoConsole")
	procClosePseudoConsole        = modKernel32.NewProc("ClosePseudoConsole")
	procUpdateProcThreadAttribute = modKernel32.NewProc("UpdateProcThreadAttribute")
)

func defaultAgentShell(override string) string {
	if s := strings.TrimSpace(override); s != "" {
		return s
	}
	if ps, err := exec.LookPath("powershell.exe"); err == nil && ps != "" {
		return ps
	}
	if comspec := strings.TrimSpace(os.Getenv("COMSPEC")); comspec != "" {
		return comspec
	}
	return "cmd.exe"
}

func buildAgentExecCommand(ctx context.Context, shellOverride, command string) *exec.Cmd {
	shell := strings.TrimSpace(shellOverride)
	base := strings.ToLower(filepath.Base(shell))
	if base == "powershell.exe" || base == "powershell" || base == "pwsh.exe" || base == "pwsh" {
		return exec.CommandContext(ctx, shell, "-NoProfile", "-NonInteractive", "-Command", command)
	}
	comspec := shell
	if comspec == "" {
		if env := strings.TrimSpace(os.Getenv("COMSPEC")); env != "" {
			comspec = env
		} else {
			comspec = "cmd.exe"
		}
	}
	cmd := exec.CommandContext(ctx, comspec)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CmdLine: fmt.Sprintf(`"%s" /c %s`, comspec, command),
	}
	return cmd
}

type windowsConPTYSession struct {
	hPC        windows.Handle
	inPipe     *os.File
	outPipe    *os.File
	procHandle windows.Handle
	stopCancel func() bool
	closeOnce  sync.Once
	waitOnce   sync.Once
	exitCode   int
}

func packCoord(cols, rows uint32) uintptr {
	if cols == 0 {
		cols = 80
	}
	if rows == 0 {
		rows = 24
	}
	if cols > 32767 {
		cols = 32767
	}
	if rows > 32767 {
		rows = 32767
	}
	return uintptr(uint16(cols)) | (uintptr(uint16(rows)) << 16)
}

func conPTYAvailable() bool {
	return procCreatePseudoConsole.Find() == nil &&
		procResizePseudoConsole.Find() == nil &&
		procClosePseudoConsole.Find() == nil &&
		procUpdateProcThreadAttribute.Find() == nil
}

func startAgentPTYSession(ctx context.Context, shellOverride string, wantPTY bool, term string, cols, rows uint32, extraEnv []string) (agentPTYSession, error) {
	shell := defaultAgentShell(shellOverride)
	if !wantPTY || !conPTYAvailable() {
		return startPipeAgentSession(ctx, shell, nil, extraEnv)
	}

	var ptyInRead, ptyInWrite windows.Handle
	if err := windows.CreatePipe(&ptyInRead, &ptyInWrite, nil, 0); err != nil {
		return startPipeAgentSession(ctx, shell, nil, extraEnv)
	}
	var ptyOutRead, ptyOutWrite windows.Handle
	if err := windows.CreatePipe(&ptyOutRead, &ptyOutWrite, nil, 0); err != nil {
		_ = windows.CloseHandle(ptyInRead)
		_ = windows.CloseHandle(ptyInWrite)
		return startPipeAgentSession(ctx, shell, nil, extraEnv)
	}

	var hPC windows.Handle
	hr, _, _ := procCreatePseudoConsole.Call(
		packCoord(cols, rows),
		uintptr(ptyInRead),
		uintptr(ptyOutWrite),
		0,
		uintptr(unsafe.Pointer(&hPC)),
	)
	if hr != 0 {
		_ = windows.CloseHandle(ptyInRead)
		_ = windows.CloseHandle(ptyInWrite)
		_ = windows.CloseHandle(ptyOutRead)
		_ = windows.CloseHandle(ptyOutWrite)
		return startPipeAgentSession(ctx, shell, nil, extraEnv)
	}

	// 子进程端句柄已交由 ConPTY 持有，父进程可关闭。
	_ = windows.CloseHandle(ptyInRead)
	_ = windows.CloseHandle(ptyOutWrite)

	attrList, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		_, _, _ = procClosePseudoConsole.Call(uintptr(hPC))
		_ = windows.CloseHandle(ptyInWrite)
		_ = windows.CloseHandle(ptyOutRead)
		return nil, err
	}
	defer attrList.Delete()

	ok, _, updateErr := procUpdateProcThreadAttribute.Call(
		uintptr(unsafe.Pointer(attrList.List())),
		0,
		windows.PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE,
		uintptr(hPC),
		unsafe.Sizeof(hPC),
		0,
		0,
	)
	if ok == 0 {
		_, _, _ = procClosePseudoConsole.Call(uintptr(hPC))
		_ = windows.CloseHandle(ptyInWrite)
		_ = windows.CloseHandle(ptyOutRead)
		return nil, fmt.Errorf("UpdateProcThreadAttribute 失败：%w", updateErr)
	}

	cmdLine, err := windows.UTF16PtrFromString(shell)
	if err != nil {
		_, _, _ = procClosePseudoConsole.Call(uintptr(hPC))
		_ = windows.CloseHandle(ptyInWrite)
		_ = windows.CloseHandle(ptyOutRead)
		return nil, err
	}

	var siEx windows.StartupInfoEx
	siEx.StartupInfo.Cb = uint32(unsafe.Sizeof(siEx))
	siEx.ProcThreadAttributeList = attrList.List()

	var pi windows.ProcessInformation
	flags := uint32(windows.EXTENDED_STARTUPINFO_PRESENT | windows.CREATE_UNICODE_ENVIRONMENT)
	envBlock, err := buildWindowsEnvBlock(term, extraEnv)
	if err != nil {
		_, _, _ = procClosePseudoConsole.Call(uintptr(hPC))
		_ = windows.CloseHandle(ptyInWrite)
		_ = windows.CloseHandle(ptyOutRead)
		return nil, err
	}

	err = windows.CreateProcess(
		nil,
		cmdLine,
		nil,
		nil,
		false,
		flags,
		envBlock,
		nil,
		&siEx.StartupInfo,
		&pi,
	)
	if err != nil {
		_, _, _ = procClosePseudoConsole.Call(uintptr(hPC))
		_ = windows.CloseHandle(ptyInWrite)
		_ = windows.CloseHandle(ptyOutRead)
		return nil, fmt.Errorf("启动 Windows ConPTY 进程失败：%w", err)
	}
	_ = windows.CloseHandle(pi.Thread)

	sess := &windowsConPTYSession{
		hPC:        hPC,
		inPipe:     os.NewFile(uintptr(ptyInWrite), "conpty-in"),
		outPipe:    os.NewFile(uintptr(ptyOutRead), "conpty-out"),
		procHandle: pi.Process,
	}
	sess.stopCancel = context.AfterFunc(ctx, func() {
		_ = sess.Close()
	})
	return sess, nil
}

func buildWindowsEnvBlock(term string, extraEnv []string) (*uint16, error) {
	env := append(os.Environ(), extraEnv...)
	if strings.TrimSpace(term) != "" {
		env = append(env, "TERM="+term)
	}
	var utf16Block []uint16
	for _, entry := range env {
		if entry == "" {
			continue
		}
		u, err := windows.UTF16FromString(entry)
		if err != nil {
			return nil, err
		}
		utf16Block = append(utf16Block, u...)
	}
	utf16Block = append(utf16Block, 0)
	return &utf16Block[0], nil
}

func (s *windowsConPTYSession) Read(p []byte) (int, error) {
	return s.outPipe.Read(p)
}

func (s *windowsConPTYSession) Write(p []byte) (int, error) {
	return s.inPipe.Write(p)
}

func (s *windowsConPTYSession) Resize(cols, rows uint32) error {
	hr, _, _ := procResizePseudoConsole.Call(uintptr(s.hPC), packCoord(cols, rows))
	if hr != 0 {
		return fmt.Errorf("ResizePseudoConsole failed: 0x%x", hr)
	}
	return nil
}

func (s *windowsConPTYSession) Wait() int {
	s.waitOnce.Do(func() {
		_, _ = windows.WaitForSingleObject(s.procHandle, windows.INFINITE)
		var code uint32
		if err := windows.GetExitCodeProcess(s.procHandle, &code); err == nil {
			s.exitCode = int(code)
		} else {
			s.exitCode = 1
		}
		_ = windows.CloseHandle(s.procHandle)
	})
	return s.exitCode
}

func (s *windowsConPTYSession) Close() error {
	s.closeOnce.Do(func() {
		if s.stopCancel != nil {
			s.stopCancel()
		}
		_ = windows.TerminateProcess(s.procHandle, 1)
		if s.hPC != 0 {
			_, _, _ = procClosePseudoConsole.Call(uintptr(s.hPC))
		}
		_ = s.inPipe.Close()
		_ = s.outPipe.Close()
	})
	return nil
}
