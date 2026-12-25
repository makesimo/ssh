package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// EncodePowerShellUTF16LE 将 PowerShell 脚本编码为 -EncodedCommand 所需的 UTF-16LE Base64 字符串。
func EncodePowerShellUTF16LE(script string) string {
	return encodePowerShellUTF16LE(script)
}

func escapeWinBatchLiteral(raw string) string {
	s := strings.TrimSpace(raw)
	s = strings.ReplaceAll(s, "\r", "")
	s = strings.ReplaceAll(s, "\n", "")
	s = strings.ReplaceAll(s, `"`, "")
	s = strings.ReplaceAll(s, "%", "%%")
	return s
}

// BuildWindowsTunnelCleanupBatch 生成默认同时卸载 TightVNC 的 Windows .cmd 自删除卸载批处理。
func BuildWindowsTunnelCleanupBatch(serviceName, installDir, exePath string, waitAgentPID int) string {
	return BuildWindowsTunnelCleanupBatchWithOptions(serviceName, installDir, exePath, waitAgentPID, true)
}

// BuildWindowsTunnelCleanupBatchWithOptions 生成原生 Windows .cmd 自删除卸载批处理（CRLF 换行），
// 并支持通过 uninstallVNC 控制是否一并卸载本机 TightVNC 服务（tvnserver）。
func BuildWindowsTunnelCleanupBatchWithOptions(serviceName, installDir, exePath string, waitAgentPID int, uninstallVNC bool) string {
	svc := strings.TrimSpace(serviceName)
	if svc == "" {
		svc = "ssh-ai-agent"
	}
	svcEsc := escapeWinBatchLiteral(svc)

	instExpr := `%ProgramData%\SSHGatewayTunnel`
	if strings.TrimSpace(installDir) != "" {
		instExpr = escapeWinBatchLiteral(installDir)
	}
	exeEsc := escapeWinBatchLiteral(exePath)
	if waitAgentPID < 0 {
		waitAgentPID = 0
	}

	lines := []string{
		`@echo off`,
		`chcp 65001 >nul 2>&1`,
		fmt.Sprintf(`set "SVC=%s"`, svcEsc),
		fmt.Sprintf(`set "INST=%s"`, instExpr),
		`set "BIN=%INST%\ssh-ai-agent.exe"`,
		fmt.Sprintf(`set "EXE=%s"`, exeEsc),
		fmt.Sprintf(`set "WAIT_PID=%d"`, waitAgentPID),
		`set "PATHS_FILE=%TEMP%\sgt-paths-%RANDOM%-%RANDOM%.txt"`,
		``,
		`for %%S in ("%SVC%" "ssh-ai-agent" "ssh-gateway-tunnel") do (`,
		`  sc.exe failure "%%~S" reset= 0 actions= "" >nul 2>&1`,
		`  sc.exe failureflag "%%~S" 0 >nul 2>&1`,
		`  sc.exe config "%%~S" start= disabled >nul 2>&1`,
		`)`,
		``,
		`powershell.exe -NoProfile -NonInteractive -ExecutionPolicy Bypass -WindowStyle Hidden -Command "$ErrorActionPreference='SilentlyContinue'; $pf=$env:PATHS_FILE; $paths=@(Get-Process -Name 'ssh-ai-agent','ssh-ai-agent-arm64' | ForEach-Object { $_.Path } | Where-Object { $_ }); try { $paths += @(Get-CimInstance Win32_Process -Filter \"Name='ssh-ai-agent.exe' OR Name='ssh-ai-agent-arm64.exe'\" | ForEach-Object { $_.ExecutablePath } | Where-Object { $_ }) } catch {}; if ($paths.Count -gt 0) { [System.IO.File]::WriteAllLines($pf, ($paths | Select-Object -Unique), [System.Text.UTF8Encoding]::new($false)) }; Get-ItemProperty 'HKLM:\SYSTEM\CurrentControlSet\Services\*' -Name ImagePath | Where-Object { $_.ImagePath -match 'ssh-ai-agent|SSHGatewayTunnel' } | ForEach-Object { $n=$_.PSChildName; sc.exe failure $n reset= 0 actions= // >$null 2>&1; sc.exe config $n start= disabled >$null 2>&1; sc.exe stop $n >$null 2>&1; sc.exe delete $n >$null 2>&1 }; Get-CimInstance Win32_Process -Filter \"Name='wscript.exe' OR Name='powershell.exe' OR Name='pwsh.exe'\" | Where-Object { $_.ProcessId -ne $PID -and $_.CommandLine -match '\.tray\.(ps1|vbs)|SSHGatewayTunnel' } | ForEach-Object { taskkill.exe /F /PID $_.ProcessId >$null 2>&1; Stop-Process -Id $_.ProcessId -Force }" >nul 2>&1`,
		``,
		`ping -n 2 127.0.0.1 >nul 2>&1`,
		``,
		`for %%S in ("%SVC%" "ssh-ai-agent" "ssh-gateway-tunnel") do (`,
		`  sc.exe stop "%%~S" >nul 2>&1`,
		`  sc.exe delete "%%~S" >nul 2>&1`,
		`)`,
		``,
		`for /L %%I in (1,1,8) do (`,
		`  if "%WAIT_PID%" NEQ "0" taskkill.exe /F /PID %WAIT_PID% >nul 2>&1`,
		`  taskkill.exe /F /IM ssh-ai-agent.exe >nul 2>&1`,
		`  taskkill.exe /F /IM ssh-ai-agent-arm64.exe >nul 2>&1`,
		`  tasklist.exe /FI "IMAGENAME eq ssh-ai-agent.exe" /NH 2>nul | find /I "ssh-ai-agent.exe" >nul`,
		`  if errorlevel 1 goto :agents_stopped`,
		`  ping -n 2 127.0.0.1 >nul 2>&1`,
		`)`,
		`:agents_stopped`,
		``,
		`for %%S in ("%SVC%" "ssh-ai-agent" "ssh-gateway-tunnel") do (`,
		`  sc.exe delete "%%~S" >nul 2>&1`,
		`)`,
		``,
		`for %%K in ("HKLM\SOFTWARE\Microsoft\Windows\CurrentVersion\Run" "HKCU\SOFTWARE\Microsoft\Windows\CurrentVersion\Run") do (`,
		`  for %%V in ("%SVC%-Tray" "ssh-ai-agent-Tray" "ssh-gateway-tunnel-Tray") do (`,
		`    reg.exe delete "%%~K" /v "%%~V" /f >nul 2>&1`,
		`  )`,
		`)`,
		`del /f /q "%PUBLIC%\Desktop\SSH Gateway - *.lnk" >nul 2>&1`,
		`del /f /q "%USERPROFILE%\Desktop\SSH Gateway - *.lnk" >nul 2>&1`,
		``,
	}

	if uninstallVNC {
		lines = append(lines,
			`sc.exe failure tvnserver reset= 0 actions= "" >nul 2>&1`,
			`sc.exe stop tvnserver >nul 2>&1`,
			`powershell.exe -NoProfile -NonInteractive -ExecutionPolicy Bypass -WindowStyle Hidden -Command "$ErrorActionPreference='SilentlyContinue'; foreach($r in 'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\*','HKLM:\SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall\*'){ Get-ItemProperty $r | Where-Object { $_.DisplayName -like '*TightVNC*' -and $_.PSChildName -match '^\{[0-9A-Fa-f-]+\}$' } | ForEach-Object { Start-Process msiexec.exe -ArgumentList @('/x',$_.PSChildName,'/qn','/norestart') -Wait -WindowStyle Hidden } }" >nul 2>&1`,
			`sc.exe stop tvnserver >nul 2>&1`,
			`sc.exe delete tvnserver >nul 2>&1`,
			`taskkill.exe /F /IM tvnserver.exe >nul 2>&1`,
			`reg.exe delete "HKLM\SOFTWARE\TightVNC" /f >nul 2>&1`,
			``,
		)
	}

	lines = append(lines,
		`for /L %%R in (1,1,8) do (`,
		`  if exist "%BIN%" (`,
		`    attrib -r -s -h "%BIN%" >nul 2>&1`,
		`    del /f /q "%BIN%" >nul 2>&1`,
		`  )`,
		`  if "%EXE%" NEQ "" if exist "%EXE%" (`,
		`    attrib -r -s -h "%EXE%" >nul 2>&1`,
		`    del /f /q "%EXE%" >nul 2>&1`,
		`  )`,
		`  if exist "%PATHS_FILE%" (`,
		`    for /F "usebackq delims=" %%P in ("%PATHS_FILE%") do (`,
		`      if exist "%%~P" (`,
		`        attrib -r -s -h "%%~P" >nul 2>&1`,
		`        del /f /q "%%~P" >nul 2>&1`,
		`      )`,
		`    )`,
		`  )`,
		`  if exist "%INST%" (`,
		`    attrib -r -s -h "%INST%\*" >nul 2>&1`,
		`    del /f /q "%INST%\*" >nul 2>&1`,
		`    rmdir /s /q "%INST%" >nul 2>&1`,
		`  )`,
		`  if not exist "%BIN%" if not exist "%INST%" (`,
		`    if "%EXE%"=="" goto :files_cleaned`,
		`    if not exist "%EXE%" goto :files_cleaned`,
		`  )`,
		`  taskkill.exe /F /IM ssh-ai-agent.exe >nul 2>&1`,
		`  ping -n 2 127.0.0.1 >nul 2>&1`,
		`)`,
		`:files_cleaned`,
		`if exist "%PATHS_FILE%" del /f /q "%PATHS_FILE%" >nul 2>&1`,
		`del /f /q "%~f0" >nul 2>&1`,
		``,
	)
	return strings.Join(lines, "\r\n")
}

// BuildWindowsTunnelCleanupPowerShell 生成默认同时卸载 TightVNC 的自包含 PowerShell 清理脚本。
func BuildWindowsTunnelCleanupPowerShell(serviceName, installDir, binPath string, waitAgentPID int) string {
	return BuildWindowsTunnelCleanupPowerShellWithOptions(serviceName, installDir, binPath, waitAgentPID, true)
}

// BuildWindowsTunnelCleanupPowerShellWithOptions 生成自包含 PowerShell 清理脚本，可通过 uninstallVNC 控制是否卸载 TightVNC。
func BuildWindowsTunnelCleanupPowerShellWithOptions(serviceName, installDir, binPath string, waitAgentPID int, uninstallVNC bool) string {
	svc := strings.TrimSpace(serviceName)
	if svc == "" {
		svc = "ssh-ai-agent"
	}
	removeVncLiteral := "$false"
	if uninstallVNC {
		removeVncLiteral = "$true"
	}
	return fmt.Sprintf(`$ErrorActionPreference = 'SilentlyContinue'
$ProgressPreference = 'SilentlyContinue'
$svcName = %s
$customInstallDir = %s
$customBinPath = %s
$waitPid = %d
$removeVnc = %s

function Invoke-NativeTool {
  param([string]$FileName, [string]$Arguments, [int]$TimeoutMs = 10000)
  try {
    $psi = New-Object System.Diagnostics.ProcessStartInfo
    $psi.FileName = $FileName
    $psi.Arguments = $Arguments
    $psi.UseShellExecute = $false
    $psi.CreateNoWindow = $true
    $psi.RedirectStandardOutput = $true
    $psi.RedirectStandardError = $true
    $p = [System.Diagnostics.Process]::Start($psi)
    if ($null -ne $p) {
      if (-not $p.WaitForExit($TimeoutMs)) { try { $p.Kill() } catch {} }
      $p.Dispose()
    }
  } catch {}
}

$installDir = if (-not [string]::IsNullOrWhiteSpace($customInstallDir)) { $customInstallDir } else { Join-Path $env:ProgramData 'SSHGatewayTunnel' }
$binPath = if (-not [string]::IsNullOrWhiteSpace($customBinPath)) { $customBinPath } else { Join-Path $installDir 'ssh-ai-agent.exe' }

$discoveredBins = New-Object 'System.Collections.Generic.HashSet[string]' ([System.StringComparer]::OrdinalIgnoreCase)
if (-not [string]::IsNullOrWhiteSpace($binPath)) { [void]$discoveredBins.Add($binPath) }
Get-Process -Name 'ssh-ai-agent', 'ssh-ai-agent-arm64' -ErrorAction SilentlyContinue | ForEach-Object {
  if ($_.Path) { [void]$discoveredBins.Add([string]$_.Path) }
}
try {
  Get-CimInstance Win32_Process -Filter "Name='ssh-ai-agent.exe' OR Name='ssh-ai-agent-arm64.exe'" -ErrorAction SilentlyContinue | ForEach-Object {
    if ($_.ExecutablePath) { [void]$discoveredBins.Add([string]$_.ExecutablePath) }
  }
} catch {}

$svcSet = New-Object 'System.Collections.Generic.HashSet[string]' ([System.StringComparer]::OrdinalIgnoreCase)
foreach ($n in @($svcName, 'ssh-ai-agent', 'ssh-gateway-tunnel')) {
  if (-not [string]::IsNullOrWhiteSpace($n)) { [void]$svcSet.Add($n.Trim()) }
}
try {
  $svcRegItems = Get-ItemProperty -Path 'HKLM:\SYSTEM\CurrentControlSet\Services\*' -Name ImagePath -ErrorAction SilentlyContinue
  foreach ($item in $svcRegItems) {
    $img = [string]$item.ImagePath
    if ($img -and ($img.IndexOf('ssh-ai-agent', [System.StringComparison]::OrdinalIgnoreCase) -ge 0 -or $img.IndexOf('SSHGatewayTunnel', [System.StringComparison]::OrdinalIgnoreCase) -ge 0)) {
      if ($item.PSChildName) { [void]$svcSet.Add([string]$item.PSChildName) }
    }
  }
} catch {}
try {
  $wmiSvcs = Get-CimInstance Win32_Service -ErrorAction SilentlyContinue
  foreach ($ws in $wmiSvcs) {
    $pn = [string]$ws.PathName
    if ($pn -and ($pn.IndexOf('ssh-ai-agent', [System.StringComparison]::OrdinalIgnoreCase) -ge 0 -or $pn.IndexOf('SSHGatewayTunnel', [System.StringComparison]::OrdinalIgnoreCase) -ge 0)) {
      if ($ws.Name) { [void]$svcSet.Add([string]$ws.Name) }
    }
  }
} catch {}

foreach ($s in $svcSet) {
  Invoke-NativeTool 'sc.exe' ('failure "' + $s + '" reset= 0 actions= ""')
  Invoke-NativeTool 'sc.exe' ('failureflag "' + $s + '" 0')
  Invoke-NativeTool 'sc.exe' ('config "' + $s + '" start= disabled')
}

if ($waitPid -gt 0) {
  try { Wait-Process -Id $waitPid -Timeout 2 -ErrorAction SilentlyContinue } catch {}
}

try {
  $trayProcs = Get-CimInstance Win32_Process -Filter "Name='wscript.exe' OR Name='powershell.exe' OR Name='pwsh.exe'" -ErrorAction SilentlyContinue
  foreach ($tp in $trayProcs) {
    if ($tp.ProcessId -eq $PID) { continue }
    $cl = [string]$tp.CommandLine
    if ($cl -and ($cl.IndexOf('.tray.ps1', [System.StringComparison]::OrdinalIgnoreCase) -ge 0 -or $cl.IndexOf('.tray.vbs', [System.StringComparison]::OrdinalIgnoreCase) -ge 0 -or ($cl.IndexOf('SSHGatewayTunnel', [System.StringComparison]::OrdinalIgnoreCase) -ge 0 -and $cl.IndexOf('tray', [System.StringComparison]::OrdinalIgnoreCase) -ge 0))) {
      Invoke-NativeTool 'taskkill.exe' ('/F /PID ' + $tp.ProcessId)
      Stop-Process -Id $tp.ProcessId -Force -ErrorAction SilentlyContinue
    }
  }
} catch {}

foreach ($runPath in @('HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Run', 'HKCU:\SOFTWARE\Microsoft\Windows\CurrentVersion\Run')) {
  foreach ($rn in @("$svcName-Tray", 'ssh-ai-agent-Tray', 'ssh-gateway-tunnel-Tray')) {
    Remove-ItemProperty -Path $runPath -Name $rn -ErrorAction SilentlyContinue
  }
}
foreach ($deskScope in @('CommonDesktopDirectory', 'Desktop')) {
  try {
    $deskDir = [Environment]::GetFolderPath($deskScope)
    if (-not [string]::IsNullOrWhiteSpace($deskDir) -and (Test-Path -LiteralPath $deskDir)) {
      Get-ChildItem -LiteralPath $deskDir -Filter 'SSH Gateway - *.lnk' -ErrorAction SilentlyContinue |
        ForEach-Object { Remove-Item -LiteralPath $_.FullName -Force -ErrorAction SilentlyContinue }
    }
  } catch {}
}

if ($removeVnc) {
  try {
    Invoke-NativeTool 'sc.exe' 'failure tvnserver reset= 0 actions= ""'
    Invoke-NativeTool 'sc.exe' 'stop tvnserver'
    foreach ($root in @('HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\*', 'HKLM:\SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall\*')) {
      $items = Get-ItemProperty -Path $root -ErrorAction SilentlyContinue | Where-Object { $_.DisplayName -like '*TightVNC*' }
      foreach ($item in $items) {
        if ($item.PSChildName -match '^\{[0-9A-Fa-f-]+\}$') {
          Invoke-NativeTool 'msiexec.exe' ('/x ' + $item.PSChildName + ' /qn /norestart') 60000
        }
      }
    }
    Invoke-NativeTool 'sc.exe' 'stop tvnserver'
    Invoke-NativeTool 'sc.exe' 'delete tvnserver'
    Invoke-NativeTool 'taskkill.exe' '/F /IM tvnserver.exe'
    if (Test-Path -LiteralPath 'HKLM:\SOFTWARE\TightVNC') {
      Remove-Item -LiteralPath 'HKLM:\SOFTWARE\TightVNC' -Recurse -Force -ErrorAction SilentlyContinue
    }
  } catch {}
}

foreach ($s in $svcSet) {
  Invoke-NativeTool 'sc.exe' ('stop "' + $s + '"')
}
Start-Sleep -Milliseconds 500
if ($waitPid -le 0 -and (Test-Path -LiteralPath $binPath)) {
  foreach ($s in $svcSet) {
    Invoke-NativeTool $binPath ('-service-uninstall -service-name "' + $s + '"') 12000
  }
}
foreach ($s in $svcSet) {
  Invoke-NativeTool 'sc.exe' ('delete "' + $s + '"')
}

for ($attempt = 0; $attempt -lt 8; $attempt++) {
  if ($waitPid -gt 0 -and $waitPid -ne $PID) {
    Invoke-NativeTool 'taskkill.exe' ('/F /PID ' + $waitPid)
    Stop-Process -Id $waitPid -Force -ErrorAction SilentlyContinue
  }
  Invoke-NativeTool 'taskkill.exe' '/F /IM ssh-ai-agent.exe'
  Invoke-NativeTool 'taskkill.exe' '/F /IM ssh-ai-agent-arm64.exe'
  Get-Process -Name 'ssh-ai-agent', 'ssh-ai-agent-arm64' -ErrorAction SilentlyContinue |
    Where-Object { $_.Id -ne $PID } |
    ForEach-Object { Stop-Process -Id $_.Id -Force -ErrorAction SilentlyContinue }
  try {
    $apList = Get-CimInstance Win32_Process -Filter "Name='ssh-ai-agent.exe' OR Name='ssh-ai-agent-arm64.exe'" -ErrorAction SilentlyContinue
    foreach ($ap in $apList) {
      if ($ap.ProcessId -ne $PID) {
        Invoke-NativeTool 'taskkill.exe' ('/F /PID ' + $ap.ProcessId)
        Stop-Process -Id $ap.ProcessId -Force -ErrorAction SilentlyContinue
      }
    }
  } catch {}
  $remaining = @(Get-Process -Name 'ssh-ai-agent', 'ssh-ai-agent-arm64' -ErrorAction SilentlyContinue | Where-Object { $_.Id -ne $PID })
  if ($remaining.Count -eq 0) { break }
  Start-Sleep -Milliseconds 350
}

[GC]::Collect()
[GC]::WaitForPendingFinalizers()
foreach ($s in $svcSet) {
  Invoke-NativeTool 'sc.exe' ('delete "' + $s + '"')
}

$isManagedDir = (-not [string]::IsNullOrWhiteSpace($installDir)) -and ($installDir.IndexOf('SSHGatewayTunnel', [System.StringComparison]::OrdinalIgnoreCase) -ge 0)
$currentScript = $MyInvocation.MyCommand.Path
for ($rmTry = 0; $rmTry -lt 6; $rmTry++) {
  foreach ($exeItem in $discoveredBins) {
    if ($exeItem -and (Test-Path -LiteralPath $exeItem)) {
      Remove-Item -LiteralPath $exeItem -Force -ErrorAction SilentlyContinue
    }
  }
  if ($isManagedDir -and (Test-Path -LiteralPath $installDir)) {
    Get-ChildItem -LiteralPath $installDir -Force -ErrorAction SilentlyContinue | ForEach-Object {
      if (-not $currentScript -or -not $_.FullName.Equals($currentScript, [System.StringComparison]::OrdinalIgnoreCase)) {
        Remove-Item -LiteralPath $_.FullName -Recurse -Force -ErrorAction SilentlyContinue
      }
    }
  }
  $anyAliveBin = $false
  foreach ($exeItem in $discoveredBins) {
    if ($exeItem -and (Test-Path -LiteralPath $exeItem)) { $anyAliveBin = $true }
  }
  if (-not $anyAliveBin) { break }
  Start-Sleep -Milliseconds 250
}

if ($isManagedDir -and (Test-Path -LiteralPath $installDir)) {
  $remainingItems = @(Get-ChildItem -LiteralPath $installDir -Force -ErrorAction SilentlyContinue)
  if ($remainingItems.Count -eq 0) {
    Remove-Item -LiteralPath $installDir -Force -ErrorAction SilentlyContinue
  } else {
    Start-Process -FilePath 'cmd.exe' -ArgumentList ('/c ping -n 2 127.0.0.1 >nul & taskkill.exe /F /IM ssh-ai-agent.exe >nul 2>&1 & del /f /q "' + $installDir + '\*" >nul 2>&1 & rmdir "' + $installDir + '" >nul 2>&1') -WindowStyle Hidden | Out-Null
  }
}
`, psSingleQuote(svc), psSingleQuote(strings.TrimSpace(installDir)), psSingleQuote(strings.TrimSpace(binPath)), waitAgentPID, removeVncLiteral)
}

func pushTunnelUninstallBatchViaSFTP(sshClient *ssh.Client, batchContent string) (remoteSFTPPath, remoteWinPath string, err error) {
	sftpClient, err := sftp.NewClient(sshClient)
	if err != nil {
		return "", "", err
	}
	defer sftpClient.Close()

	fileName := fmt.Sprintf("sgt-uninstall-%s.cmd", uuid.NewString()[:8])
	wd, _ := sftpClient.Getwd()

	var dst *sftp.File
	if drive := extractSFTPWindowsDrive(wd); drive != "" {
		candidate := fmt.Sprintf("/%s:/Windows/Temp/%s", drive, fileName)
		if f, createErr := sftpClient.Create(candidate); createErr == nil {
			dst = f
			remoteSFTPPath = candidate
			remoteWinPath = fmt.Sprintf(`%s:\Windows\Temp\%s`, drive, fileName)
		}
	}
	if dst == nil {
		base := wd
		if base == "" {
			base = "."
		}
		remoteSFTPPath = path.Join(base, fileName)
		dst, err = sftpClient.Create(remoteSFTPPath)
		if err != nil {
			return "", "", err
		}
		remoteWinPath = sftpPathToWindowsPath(remoteSFTPPath)
	}

	if _, err := dst.Write([]byte(batchContent)); err != nil {
		_ = dst.Close()
		_ = sftpClient.Remove(remoteSFTPPath)
		return "", "", err
	}
	if err := dst.Close(); err != nil {
		_ = sftpClient.Remove(remoteSFTPPath)
		return "", "", err
	}
	return remoteSFTPPath, remoteWinPath, nil
}

func buildCompactInlineWindowsUninstallCmd(uninstallVNC bool) string {
	vncSnippet := ""
	if uninstallVNC {
		vncSnippet = `sc.exe failure tvnserver reset= 0 actions= // >$null 2>&1; sc.exe stop tvnserver >$null 2>&1; sc.exe delete tvnserver >$null 2>&1; taskkill.exe /F /IM tvnserver.exe >$null 2>&1; Remove-Item -LiteralPath 'HKLM:\SOFTWARE\TightVNC' -Recurse -Force; `
	}
	inner := `Start-Sleep -Milliseconds 800; $ErrorActionPreference='SilentlyContinue'; ` +
		`$ps=@(Get-Process -Name 'ssh-ai-agent','ssh-ai-agent-arm64' | ForEach-Object { $_.Path } | Where-Object { $_ }); ` +
		`foreach($s in 'ssh-ai-agent','ssh-gateway-tunnel'){ sc.exe failure $s reset= 0 actions= // >$null 2>&1; sc.exe config $s start= disabled >$null 2>&1; sc.exe stop $s >$null 2>&1; sc.exe delete $s >$null 2>&1 }; ` +
		`taskkill.exe /F /IM ssh-ai-agent.exe >$null 2>&1; taskkill.exe /F /IM ssh-ai-agent-arm64.exe >$null 2>&1; ` +
		vncSnippet +
		`Start-Sleep -Milliseconds 800; ` +
		`foreach($f in $ps){ if($f -and (Test-Path -LiteralPath $f)){ Remove-Item -LiteralPath $f -Force } }; ` +
		`$d=Join-Path $env:ProgramData 'SSHGatewayTunnel'; if(Test-Path -LiteralPath $d){ Remove-Item -LiteralPath $d -Recurse -Force }`
	encodedInner := encodePowerShellUTF16LE(inner)
	return fmt.Sprintf(
		`powershell.exe -NoProfile -NonInteractive -ExecutionPolicy Bypass -WindowStyle Hidden -Command "Start-Process -FilePath powershell.exe -WindowStyle Hidden -ArgumentList '-NoProfile -NonInteractive -ExecutionPolicy Bypass -WindowStyle Hidden -EncodedCommand %s'"`,
		encodedInner,
	)
}

type tunnelUninstallAgentRequest struct {
	UninstallVNC *bool `json:"uninstall_vnc"`
}

type tunnelUninstallAgentResponse struct {
	OK           bool   `json:"ok"`
	Offline      bool   `json:"offline"`
	Method       string `json:"method"`
	UninstallVNC bool   `json:"uninstall_vnc"`
	Item         Tunnel `json:"item"`
}

// uninstallTunnelAgent 处理 POST /api/tunnels/{id}/uninstall-agent（「删除运行进程」）：
// 支持通过请求体 { "uninstall_vnc": true|false } 选择是否一并卸载客户端本机 TightVNC（默认 true）。
func (web *Web) uninstallTunnelAgent(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var reqBody tunnelUninstallAgentRequest
	if r.Body != nil && r.ContentLength != 0 {
		if err := decodeJSON(w, r, &reqBody); err != nil {
			apiError(w, 400, err.Error())
			return
		}
	}
	uninstallVNC := true
	if reqBody.UninstallVNC != nil {
		uninstallVNC = *reqBody.UninstallVNC
	}

	tunnel, err := web.store.GetTunnel(r.Context(), id)
	if err != nil {
		machineFailure(w, err)
		return
	}
	sess := web.store.tunnelHub().get(id)
	if sess == nil || sess.client == nil {
		apiError(w, 409, "该通道当前未在线，客户端进程未连接，可直接删除通道记录")
		return
	}
	if !sess.probeAlive(1500 * time.Millisecond) {
		web.store.tunnelHub().kickIfSame(id, sess.connID)
		apiError(w, 409, "该通道当前未在线，客户端进程未连接，可直接删除通道记录")
		return
	}

	origConnID := sess.connID
	method, deliverErr := web.deliverRemoteTunnelAgentUninstall(r.Context(), tunnel, sess, uninstallVNC)
	if deliverErr != nil {
		machineFailure(w, deliverErr)
		return
	}

	if uninstallVNC && (tunnel.OSType == "windows" || strings.EqualFold(tunnel.OS, "windows")) {
		_ = web.store.SetTunnelVNCPassword(r.Context(), id, "")
		web.store.SetTunnelVNCInstalled(r.Context(), id, false)
	}

	waitCtx, waitCancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer waitCancel()
	startedWait := time.Now()
	disconnected := false
	for waitCtx.Err() == nil {
		cur := web.store.tunnelHub().get(id)
		if cur == nil {
			disconnected = true
			break
		}
		if cur.connID == origConnID && time.Since(startedWait) >= 1800*time.Millisecond {
			if !cur.probeAlive(700 * time.Millisecond) {
				web.store.tunnelHub().kickIfSame(id, cur.connID)
				disconnected = true
				break
			}
		}
		select {
		case <-waitCtx.Done():
		case <-time.After(200 * time.Millisecond):
		}
	}

	if disconnected && r.Context().Err() == nil {
		select {
		case <-r.Context().Done():
		case <-time.After(1200 * time.Millisecond):
		}
	}

	updated, getErr := web.store.GetTunnel(r.Context(), id)
	if getErr != nil {
		machineFailure(w, getErr)
		return
	}
	offline := !updated.Online
	if offline {
		web.store.logEvent(id, sourceIP(r), fmt.Sprintf("已远程删除通道客户端运行进程并确认下线：%s（方式=%s，卸载VNC=%v）", tunnel.Name, method, uninstallVNC))
	} else {
		web.store.logEvent(id, sourceIP(r), fmt.Sprintf("已下发删除通道运行进程指令，等待客户端退出：%s（方式=%s，卸载VNC=%v）", tunnel.Name, method, uninstallVNC))
	}
	jsonResponse(w, 200, tunnelUninstallAgentResponse{
		OK:           true,
		Offline:      offline,
		Method:       method,
		UninstallVNC: uninstallVNC,
		Item:         updated,
	})
}

func (web *Web) deliverRemoteTunnelAgentUninstall(ctx context.Context, tunnel Tunnel, sess *tunnelSession, uninstallVNC bool) (string, error) {
	payload, _ := json.Marshal(TunnelAgentUninstallOptions{UninstallVNC: uninstallVNC})
	type uninstallReply struct {
		ok  bool
		err error
	}
	replyCh := make(chan uninstallReply, 1)
	go func() {
		ok, _, err := sess.client.SendRequest(tunnelUninstallRequest, true, payload)
		replyCh <- uninstallReply{ok: ok, err: err}
	}()

	reqTimer := time.NewTimer(3 * time.Second)
	var res uninstallReply
	select {
	case res = <-replyCh:
		reqTimer.Stop()
	case <-reqTimer.C:
		res.err = context.DeadlineExceeded
	case <-ctx.Done():
		reqTimer.Stop()
		return "", ctx.Err()
	}

	if res.err == nil && res.ok {
		return "protocol", nil
	}

	if tunnel.OSType != "windows" && !strings.EqualFold(tunnel.OS, "windows") {
		return "", fail(502, "当前连接的旧版客户端不支持远程删除进程指令（且未开启内置 SSH），请在终端机器本地停止或卸载")
	}
	token, err := web.store.RevealTunnelToken(ctx, tunnel.ID)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(token) == "" {
		return "", fail(500, "读取反连通道令牌失败")
	}

	fallbackCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()

	sshAddr := net.JoinHostPort(TunnelAgentSSHHost, strconv.Itoa(TunnelAgentSSHPort))
	rawConn, err := web.store.dialTunnelTCP(fallbackCtx, tunnel.ID, sshAddr)
	if err != nil {
		return "", fail(502, "当前连接的旧版客户端不支持远程删除进程指令（且未开启内置 SSH），请在终端机器本地停止或卸载")
	}
	stopDial := context.AfterFunc(fallbackCtx, func() { _ = rawConn.Close() })
	defer stopDial()

	clientCfg := &ssh.ClientConfig{
		User:            "windows",
		Auth:            []ssh.AuthMethod{ssh.Password(token)},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         4 * time.Second,
	}
	cc, chans, reqs, err := ssh.NewClientConn(rawConn, sshAddr, clientCfg)
	if err != nil {
		_ = rawConn.Close()
		return "", fail(502, "当前连接的旧版客户端不支持远程删除进程指令（且未开启内置 SSH），请在终端机器本地停止或卸载")
	}
	sshClient := ssh.NewClient(cc, chans, reqs)
	defer sshClient.Close()

	batchContent := BuildWindowsTunnelCleanupBatchWithOptions("ssh-ai-agent", "", "", 0, uninstallVNC)
	var execCmd string
	if _, remoteWinPath, sftpErr := pushTunnelUninstallBatchViaSFTP(sshClient, batchContent); sftpErr == nil && remoteWinPath != "" {
		psLaunch := fmt.Sprintf(
			`$ErrorActionPreference='SilentlyContinue'; $p=%s; $c='cmd.exe /d /c "'+$p+'"'; $ok=$false; try { $r=([wmiclass]'Win32_Process').Create($c); if($r -and $r.ReturnValue -eq 0){ $ok=$true } } catch {}; if(-not $ok){ Start-Process -FilePath 'cmd.exe' -ArgumentList ('/d /c "'+$p+'"') -WindowStyle Hidden | Out-Null }`,
			psSingleQuote(remoteWinPath),
		)
		execCmd = "powershell.exe -NoProfile -NonInteractive -ExecutionPolicy Bypass -WindowStyle Hidden -EncodedCommand " +
			encodePowerShellUTF16LE(psLaunch) +
			` || start "" /min cmd.exe /d /c "` + remoteWinPath + `"`
	} else {
		execCmd = buildCompactInlineWindowsUninstallCmd(uninstallVNC)
	}

	session, err := sshClient.NewSession()
	if err != nil {
		return "", fail(502, "当前连接的旧版客户端不支持远程删除进程指令（且未开启内置 SSH），请在终端机器本地停止或卸载")
	}
	defer session.Close()

	if err := session.Start(execCmd); err != nil {
		return "", fail(502, "当前连接的旧版客户端不支持远程删除进程指令（且未开启内置 SSH），请在终端机器本地停止或卸载")
	}
	waitDone := make(chan error, 1)
	go func() { waitDone <- session.Wait() }()
	select {
	case <-waitDone:
	case <-time.After(3 * time.Second):
	case <-fallbackCtx.Done():
	}
	return "ssh_batch", nil
}
