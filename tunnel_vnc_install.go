package gateway

import (
	"context"
	"crypto/des"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/google/uuid"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

type tunnelInstallVNCRequest struct {
	Port     int    `json:"port"`
	Password string `json:"password"`
}

type tunnelInstallVNCResponse struct {
	OK        bool   `json:"ok"`
	Installer string `json:"installer"`
	Port      int    `json:"port"`
	VNCReady  bool   `json:"vnc_ready"`
	Message   string `json:"message"`
	Output    string `json:"output,omitempty"`
}

func (web *Web) installTunnelVNC(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	tunnel, err := web.store.GetTunnel(r.Context(), id)
	if err != nil {
		machineFailure(w, err)
		return
	}
	if tunnel.OSType != "windows" && !strings.EqualFold(tunnel.OS, "windows") {
		apiError(w, 400, "仅 Windows 通道支持远程安装 TightVNC")
		return
	}
	if web.store.tunnelHub().get(id) == nil {
		apiError(w, 409, "通道当前未在线，请先确保目标 Windows 客户端已连接")
		return
	}

	var req tunnelInstallVNCRequest
	if r.Body != nil && r.ContentLength != 0 {
		if err := decodeJSON(w, r, &req); err != nil {
			apiError(w, 400, err.Error())
			return
		}
	}
	port := req.Port
	if port == 0 {
		port = TunnelAgentVNCPort
	}
	if port < 1 || port > 65535 {
		apiError(w, 400, "VNC 端口必须在 1 到 65535 之间")
		return
	}
	if len(req.Password) > 64 {
		apiError(w, 400, "VNC 密码长度不能超过 64 位")
		return
	}
	vncPassword := strings.TrimSpace(req.Password)
	if vncPassword == "" {
		managedPwd, pwdErr := web.store.EnsureTunnelVNCPassword(r.Context(), id)
		if pwdErr != nil {
			apiError(w, 500, "生成通道托管 VNC 密码失败："+pwdErr.Error())
			return
		}
		vncPassword = managedPwd
	} else {
		if pwdErr := web.store.SetTunnelVNCPassword(r.Context(), id, vncPassword); pwdErr != nil {
			apiError(w, 500, "保存通道托管 VNC 密码失败："+pwdErr.Error())
			return
		}
	}

	arch := "amd64"
	if strings.Contains(strings.ToLower(tunnel.Arch), "arm64") {
		arch = "arm64"
	}
	msiPath, msiName, ok := web.findTunnelVNCInstaller(arch)
	if !ok {
		apiError(w, 404, "服务端未放置 TightVNC 安装包（请将 tightvnc-*-64bit.msi 放入 agents/ 目录）")
		return
	}

	token, err := web.store.RevealTunnelToken(r.Context(), id)
	if err != nil {
		machineFailure(w, err)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()

	// 1. 通过现有反连通道直连内置 Go SSH（agent.internal:22），使用通道令牌自动认证。
	sshAddr := net.JoinHostPort(TunnelAgentSSHHost, strconv.Itoa(TunnelAgentSSHPort))
	rawConn, err := web.store.dialTunnelTCP(ctx, id, sshAddr)
	if err != nil {
		apiError(w, 502, "无法连接通道内置 SSH（agent.internal:22），请确认客户端已启用内置 SSH："+err.Error())
		return
	}
	stopDial := context.AfterFunc(ctx, func() { _ = rawConn.Close() })
	defer stopDial()

	clientCfg := &ssh.ClientConfig{
		User:            "windows",
		Auth:            []ssh.AuthMethod{ssh.Password(token)},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         15 * time.Second,
	}
	cc, chans, reqs, err := ssh.NewClientConn(rawConn, sshAddr, clientCfg)
	if err != nil {
		_ = rawConn.Close()
		apiError(w, 502, "连接通道内置 SSH 认证失败："+err.Error())
		return
	}
	sshClient := ssh.NewClient(cc, chans, reqs)
	defer sshClient.Close()

	// 2. 通过内置 SFTP 直接推送网关本地的 MSI 到目标机，不依赖外网或 HTTPS 证书。
	remoteSFTPPath, remoteWinPath, msiSHA, err := pushTunnelVNCMsiViaSFTP(sshClient, msiPath)
	if err != nil {
		apiError(w, 502, "通过通道推送 TightVNC 安装包失败："+err.Error())
		return
	}

	// 3. 在目标 Windows 上静默安装 TightVNC 服务并加固为仅 127.0.0.1 回环访问（同时写入加密托管 VNC 密码）。
	psScript := buildRemoteInstallTightVNCScript(remoteWinPath, msiSHA, port, vncPassword)
	execCmd := "powershell.exe -NoProfile -NonInteractive -ExecutionPolicy Bypass -EncodedCommand " + encodePowerShellUTF16LE(psScript)

	session, err := sshClient.NewSession()
	if err != nil {
		_ = removeRemoteFileQuietly(sshClient, remoteSFTPPath)
		apiError(w, 502, "创建远程执行会话失败："+err.Error())
		return
	}
	defer session.Close()

	outBytes, execErr := session.CombinedOutput(execCmd)
	output := strings.TrimSpace(string(outBytes))
	if len(output) > 4000 {
		output = output[len(output)-4000:]
	}
	if execErr != nil {
		_ = removeRemoteFileQuietly(sshClient, remoteSFTPPath)
		web.store.logEvent(id, sourceIP(r), "远程安装 TightVNC 失败："+tunnel.Name)
		detail := execErr.Error()
		if output != "" {
			detail = output
		}
		apiError(w, 502, "远程安装 TightVNC 失败："+detail)
		return
	}

	// 4. 探测 VNC 端口（优先 agent.internal:<port>，回退 127.0.0.1:<port>）。
	vncReady := web.probeTunnelVNCReady(ctx, id, port)
	web.store.SetTunnelVNCInstalled(r.Context(), id, true)
	web.store.logEvent(id, sourceIP(r), fmt.Sprintf("已通过通道远程安装 TightVNC：%s（端口 %d，就绪=%v）", tunnel.Name, port, vncReady))

	msg := fmt.Sprintf("TightVNC 已安装并加固为仅本机回环（127.0.0.1:%d），已自动设置并加密托管 VNC 密码，VNC 服务已就绪", port)
	if !vncReady {
		msg = fmt.Sprintf("TightVNC 安装完成并已加密托管 VNC 密码，但暂未探测到 %d 端口就绪，请稍后重试或检查 tvnserver 服务状态", port)
	}
	jsonResponse(w, 200, tunnelInstallVNCResponse{
		OK:        true,
		Installer: msiName,
		Port:      port,
		VNCReady:  vncReady,
		Message:   msg,
		Output:    output,
	})
}

func (web *Web) uninstallTunnelVNC(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	tunnel, err := web.store.GetTunnel(r.Context(), id)
	if err != nil {
		machineFailure(w, err)
		return
	}
	if tunnel.OSType != "windows" && !strings.EqualFold(tunnel.OS, "windows") {
		apiError(w, 400, "仅 Windows 通道支持远程卸载 TightVNC")
		return
	}
	if web.store.tunnelHub().get(id) == nil {
		apiError(w, 409, "通道当前未在线，请先确保目标 Windows 客户端已连接")
		return
	}

	token, err := web.store.RevealTunnelToken(r.Context(), id)
	if err != nil {
		machineFailure(w, err)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()

	sshAddr := net.JoinHostPort(TunnelAgentSSHHost, strconv.Itoa(TunnelAgentSSHPort))
	rawConn, err := web.store.dialTunnelTCP(ctx, id, sshAddr)
	if err != nil {
		apiError(w, 502, "无法连接通道内置 SSH（agent.internal:22），请确认客户端已启用内置 SSH："+err.Error())
		return
	}
	stopDial := context.AfterFunc(ctx, func() { _ = rawConn.Close() })
	defer stopDial()

	clientCfg := &ssh.ClientConfig{
		User:            "windows",
		Auth:            []ssh.AuthMethod{ssh.Password(token)},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         15 * time.Second,
	}
	cc, chans, reqs, err := ssh.NewClientConn(rawConn, sshAddr, clientCfg)
	if err != nil {
		_ = rawConn.Close()
		apiError(w, 502, "连接通道内置 SSH 认证失败："+err.Error())
		return
	}
	sshClient := ssh.NewClient(cc, chans, reqs)
	defer sshClient.Close()

	psScript := buildRemoteUninstallTightVNCScript()
	execCmd := "powershell.exe -NoProfile -NonInteractive -ExecutionPolicy Bypass -EncodedCommand " + encodePowerShellUTF16LE(psScript)

	session, err := sshClient.NewSession()
	if err != nil {
		apiError(w, 502, "创建远程执行会话失败："+err.Error())
		return
	}
	defer session.Close()

	outBytes, execErr := session.CombinedOutput(execCmd)
	output := strings.TrimSpace(string(outBytes))
	if len(output) > 4000 {
		output = output[len(output)-4000:]
	}
	if execErr != nil {
		web.store.logEvent(id, sourceIP(r), "远程卸载 TightVNC 失败："+tunnel.Name)
		detail := execErr.Error()
		if output != "" {
			detail = output
		}
		apiError(w, 502, "远程卸载 TightVNC 失败："+detail)
		return
	}

	_ = web.store.SetTunnelVNCPassword(r.Context(), id, "")
	web.store.SetTunnelVNCInstalled(r.Context(), id, false)
	web.store.logEvent(id, sourceIP(r), "已通过通道远程卸载 TightVNC："+tunnel.Name)
	jsonResponse(w, 200, tunnelInstallVNCResponse{
		OK:       true,
		Port:     TunnelAgentVNCPort,
		VNCReady: false,
		Message:  "TightVNC 已卸载，并已清除通道托管的 VNC 密码",
		Output:   output,
	})
}

func buildRemoteUninstallTightVNCScript() string {
	return `$ErrorActionPreference = "Stop"
$svc = Get-Service -Name "tvnserver" -ErrorAction SilentlyContinue
if ($svc) {
  try { Stop-Service -Name "tvnserver" -Force -ErrorAction SilentlyContinue } catch {}
}
$uninstalled = $false
$roots = @(
  "HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\*",
  "HKLM:\SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall\*"
)
foreach ($root in $roots) {
  $items = Get-ItemProperty -Path $root -ErrorAction SilentlyContinue | Where-Object { $_.DisplayName -like "*TightVNC*" }
  foreach ($item in $items) {
    $code = $item.PSChildName
    if ($code -match '^\{[0-9A-Fa-f-]+\}$') {
      $proc = Start-Process -FilePath "msiexec.exe" -ArgumentList @("/x", $code, "/qn", "/norestart") -Wait -PassThru
      if ($proc.ExitCode -eq 0 -or $proc.ExitCode -eq 3010 -or $proc.ExitCode -eq 1605) {
        $uninstalled = $true
        Write-Output "Uninstalled TightVNC MSI ($code)"
      }
    }
  }
}
if (Get-Service -Name "tvnserver" -ErrorAction SilentlyContinue) {
  & sc.exe stop tvnserver 2>$null | Out-Null
  & sc.exe delete tvnserver 2>$null | Out-Null
  Write-Output "Removed tvnserver service"
}
if (Test-Path "HKLM:\SOFTWARE\TightVNC") {
  Remove-Item -Path "HKLM:\SOFTWARE\TightVNC" -Recurse -Force -ErrorAction SilentlyContinue
}
if ($uninstalled) {
  Write-Output "TightVNC uninstalled cleanly"
} else {
  Write-Output "TightVNC removed or not installed"
}
`
}

func pushTunnelVNCMsiViaSFTP(sshClient *ssh.Client, localPath string) (remoteSFTPPath, remoteWinPath, shaHex string, err error) {
	sftpClient, err := sftp.NewClient(sshClient)
	if err != nil {
		return "", "", "", err
	}
	defer sftpClient.Close()

	src, err := os.Open(localPath)
	if err != nil {
		return "", "", "", err
	}
	defer src.Close()

	fileName := fmt.Sprintf("ssh-gateway-tightvnc-%s.msi", uuid.NewString()[:8])
	wd, _ := sftpClient.Getwd()

	var dst *sftp.File
	// Windows 上优先写入 C:\Windows\Temp（SYSTEM 服务一定可写且不依赖用户目录）。
	if drive := extractSFTPWindowsDrive(wd); drive != "" {
		candidateSFTP := fmt.Sprintf("/%s:/Windows/Temp/%s", drive, fileName)
		if f, createErr := sftpClient.Create(candidateSFTP); createErr == nil {
			dst = f
			remoteSFTPPath = candidateSFTP
			remoteWinPath = fmt.Sprintf(`%s:\Windows\Temp\%s`, drive, fileName)
		}
	}
	if dst == nil {
		if wd == "" {
			wd = "."
		}
		remoteSFTPPath = path.Join(wd, fileName)
		dst, err = sftpClient.Create(remoteSFTPPath)
		if err != nil {
			return "", "", "", err
		}
		remoteWinPath = sftpPathToWindowsPath(remoteSFTPPath)
	}

	hasher := sha256.New()
	if _, err := io.Copy(dst, io.TeeReader(src, hasher)); err != nil {
		_ = dst.Close()
		_ = sftpClient.Remove(remoteSFTPPath)
		return "", "", "", err
	}
	if err := dst.Close(); err != nil {
		_ = sftpClient.Remove(remoteSFTPPath)
		return "", "", "", err
	}
	return remoteSFTPPath, remoteWinPath, hex.EncodeToString(hasher.Sum(nil)), nil
}

func extractSFTPWindowsDrive(sftpPath string) string {
	// pkg/sftp 在 Windows 上返回类似 "/C:/Windows/system32"
	if len(sftpPath) >= 3 && sftpPath[0] == '/' && sftpPath[2] == ':' {
		d := sftpPath[1]
		if (d >= 'A' && d <= 'Z') || (d >= 'a' && d <= 'z') {
			return strings.ToUpper(string(d))
		}
	}
	return ""
}

func sftpPathToWindowsPath(sftpPath string) string {
	if extractSFTPWindowsDrive(sftpPath) != "" {
		return strings.ReplaceAll(sftpPath[1:], "/", `\`)
	}
	return sftpPath
}

func removeRemoteFileQuietly(sshClient *ssh.Client, remoteSFTPPath string) error {
	if remoteSFTPPath == "" {
		return nil
	}
	sftpClient, err := sftp.NewClient(sshClient)
	if err != nil {
		return err
	}
	defer sftpClient.Close()
	return sftpClient.Remove(remoteSFTPPath)
}

func (web *Web) probeTunnelVNCReady(ctx context.Context, tunnelID string, port int) bool {
	probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	for _, host := range []string{TunnelAgentSSHHost, "127.0.0.1"} {
		conn, err := web.store.dialTunnelTCP(probeCtx, tunnelID, net.JoinHostPort(host, strconv.Itoa(port)))
		if err == nil {
			_ = conn.Close()
			return true
		}
	}
	return false
}

func encodePowerShellUTF16LE(script string) string {
	encoded := utf16.Encode([]rune(script))
	buf := make([]byte, len(encoded)*2)
	for i, v := range encoded {
		buf[i*2] = byte(v)
		buf[i*2+1] = byte(v >> 8)
	}
	return base64.StdEncoding.EncodeToString(buf)
}

func psSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

// encryptTightVNCRegistryPassword 使用 TightVNC/RFB 标准固定 DES 密钥加密 8 字节注册表 Password（REG_BINARY）。
func encryptTightVNCRegistryPassword(password string) ([]byte, error) {
	// 标准 VNC 固定密钥（{23,82,107,6,35,78,88,7} 按位反转后的 FIPS-46 DES 密钥）。
	key := []byte{0xe8, 0x4a, 0xd6, 0x60, 0xc4, 0x72, 0x1a, 0xe0}
	block, err := des.NewCipher(key)
	if err != nil {
		return nil, err
	}
	var plain [8]byte
	copy(plain[:], []byte(password))
	out := make([]byte, 8)
	block.Encrypt(out, plain[:])
	return out, nil
}

func formatPSByteArray(data []byte) string {
	parts := make([]string, len(data))
	for i, b := range data {
		parts[i] = fmt.Sprintf("0x%02x", b)
	}
	return "@(" + strings.Join(parts, ", ") + ")"
}

func buildRemoteInstallTightVNCScript(msiWinPath, expectedSHA string, port int, password string) string {
	var authLines string
	var regPasswordLine string
	regAuthValue := 0
	if strings.TrimSpace(password) != "" {
		regAuthValue = 1
		authLines = fmt.Sprintf(`$msiArgs += @("SET_USEVNCAUTHENTICATION=1", "VALUE_OF_USEVNCAUTHENTICATION=1", "SET_PASSWORD=1", "VALUE_OF_PASSWORD=" + %s)`, psSingleQuote(password))
		if enc, err := encryptTightVNCRegistryPassword(password); err == nil {
			regPasswordLine = fmt.Sprintf(`New-ItemProperty -Path $regPath -Name "Password" -Value ([byte[]]%s) -PropertyType Binary -Force | Out-Null`, formatPSByteArray(enc))
		}
	} else {
		authLines = `$msiArgs += @("SET_USEVNCAUTHENTICATION=1", "VALUE_OF_USEVNCAUTHENTICATION=0")`
	}

	return fmt.Sprintf(`$ErrorActionPreference = "Stop"
$msiPath = %s
$expectedSha = %s
$vncPort = %d
try {
  $existingSvc = Get-Service -Name "tvnserver" -ErrorAction SilentlyContinue
  if (-not $existingSvc) {
    if (-not (Test-Path -LiteralPath $msiPath)) {
      throw "Uploaded MSI not found: $msiPath"
    }
    $actualSha = (Get-FileHash -LiteralPath $msiPath -Algorithm SHA256).Hash.Trim().ToLowerInvariant()
    if ($actualSha -ne $expectedSha) {
      throw "MSI SHA256 mismatch (expected $expectedSha, got $actualSha)"
    }
    $msiArgs = @(
      "/i", $msiPath, "/qn", "/norestart",
      "ADDLOCAL=Server",
      "SERVER_REGISTER_AS_SERVICE=1",
      "SERVER_ADD_FIREWALL_EXCEPTION=0",
      "SET_ALLOWLOOPBACK=1", "VALUE_OF_ALLOWLOOPBACK=1",
      "SET_LOOPBACKONLY=1", "VALUE_OF_LOOPBACKONLY=1",
      "SET_ACCEPTHTTPCONNECTIONS=1", "VALUE_OF_ACCEPTHTTPCONNECTIONS=0",
      "SET_RFBPORT=1", "VALUE_OF_RFBPORT=$vncPort"
    )
    %s
    $proc = Start-Process -FilePath "msiexec.exe" -ArgumentList $msiArgs -Wait -PassThru
    if ($proc.ExitCode -ne 0 -and $proc.ExitCode -ne 3010) {
      throw "msiexec failed with exit code $($proc.ExitCode)"
    }
  } else {
    Write-Output "TightVNC service (tvnserver) already installed; applying loopback-only policy and managed VNC password..."
  }
  $regPath = "HKLM:\SOFTWARE\TightVNC\Server"
  New-Item -Path $regPath -Force | Out-Null
  New-ItemProperty -Path $regPath -Name "AllowLoopback" -Value 1 -PropertyType DWord -Force | Out-Null
  New-ItemProperty -Path $regPath -Name "LoopbackOnly" -Value 1 -PropertyType DWord -Force | Out-Null
  New-ItemProperty -Path $regPath -Name "RfbPort" -Value $vncPort -PropertyType DWord -Force | Out-Null
  New-ItemProperty -Path $regPath -Name "AcceptHttpConnections" -Value 0 -PropertyType DWord -Force | Out-Null
  New-ItemProperty -Path $regPath -Name "UseVncAuthentication" -Value %d -PropertyType DWord -Force | Out-Null
  %s
  $svc = Get-Service -Name "tvnserver" -ErrorAction SilentlyContinue
  if (-not $svc) {
    throw "TightVNC service (tvnserver) not found after installation"
  }
  Restart-Service -Name "tvnserver" -Force -ErrorAction Stop
  $ready = $false
  for ($i = 0; $i -lt 20; $i++) {
    try {
      $tcp = New-Object System.Net.Sockets.TcpClient
      $iar = $tcp.BeginConnect("127.0.0.1", $vncPort, $null, $null)
      if ($iar.AsyncWaitHandle.WaitOne(500, $false) -and $tcp.Connected) {
        $tcp.EndConnect($iar)
        $tcp.Close()
        $ready = $true
        break
      }
      $tcp.Close()
    } catch {}
    Start-Sleep -Milliseconds 500
  }
  if ($ready) {
    Write-Output "TightVNC installed and listening on 127.0.0.1:$vncPort"
  } else {
    Write-Output "TightVNC installed; tvnserver running (port $vncPort still starting)"
  }
} finally {
  Remove-Item -LiteralPath $msiPath -Force -ErrorAction SilentlyContinue
}
`, psSingleQuote(msiWinPath), psSingleQuote(strings.ToLower(expectedSHA)), port, authLines, regAuthValue, regPasswordLine)
}
