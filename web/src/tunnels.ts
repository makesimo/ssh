import { native } from './desktop'

export type TunnelStatus = 'online' | 'offline' | 'pending' | 'disabled'

export interface Tunnel {
  id: string
  name: string
  remark?: string
  prefix: string
  os_type: 'linux' | 'windows'
  enabled: boolean
  created_at: string
  last_seen_at?: string
  online: boolean
  status: TunnelStatus
  connected_at?: string
  last_heartbeat_at?: string
  latency_ms?: number
  remote_addr?: string
  local_ips?: string[]
  hostname?: string
  os?: string
  arch?: string
  version?: string
  bound_client_id?: string
  target_count: number
  forward_count: number
  running_forward_count: number
  has_vnc_password?: boolean
  vnc_installed?: boolean
  revision: number
}

export type TunnelForwardStatus = 'running' | 'error' | 'offline' | 'stopped'

export interface TunnelForward {
  id: string
  tunnel_id: string
  name: string
  remote_host: string
  remote_port: number
  listen_scope: 'local' | 'lan'
  listen_host: string
  listen_port: number
  enabled: boolean
  created_at: string
  revision: number
  status: TunnelForwardStatus
  error?: string
  connections: number
}

export interface TunnelOption {
  id: string
  name: string
  os_type?: 'linux' | 'windows'
  enabled: boolean
  online: boolean
  status: TunnelStatus
  last_heartbeat_at?: string
  last_seen_at?: string
  latency_ms?: number
  local_ips?: string[]
  has_vnc_password?: boolean
  vnc_installed?: boolean
}

export function isTunnelAgentLocalVNCTarget(target: { tunnel_id?: string; host?: string; vnc_host?: string }): boolean {
  if (!target.tunnel_id) return false
  const resolvedHost = (target.vnc_host?.trim() || target.host?.trim() || '').toLowerCase()
  return resolvedHost === '' || resolvedHost === 'agent.internal' || resolvedHost === '127.0.0.1' || resolvedHost === 'localhost'
}

export function isTunnelVNCAvailable(tunnel?: Pick<TunnelOption, 'vnc_installed' | 'has_vnc_password' | 'status'> | null): boolean {
  if (!tunnel) return true
  if (tunnel.vnc_installed === true) return true
  if (tunnel.vnc_installed === false) return false
  if (tunnel.status === 'pending' && !tunnel.has_vnc_password) return false
  return true
}

export function canShowTargetVNC(
  target: { vnc_enabled?: boolean; tunnel_id?: string; host?: string; vnc_host?: string },
  tunnel?: Pick<TunnelOption, 'vnc_installed' | 'has_vnc_password' | 'status'> | null,
): boolean {
  if (!target.vnc_enabled) return false
  if (isTunnelAgentLocalVNCTarget(target)) {
    return isTunnelVNCAvailable(tunnel)
  }
  return true
}

export interface TunnelListResponse {
  items: Tunnel[]
  available_arches: string[]
  available_platforms?: string[]
  available_vnc_installers?: string[]
  server_origin?: string
  suggested_origins?: string[]
}

export interface TunnelInstallVNCResult {
  ok: boolean
  installer: string
  port: number
  vnc_ready: boolean
  message: string
  output?: string
}

export interface TunnelUninstallAgentResult {
  ok: boolean
  offline: boolean
  method: string
  uninstall_vnc?: boolean
  item: Tunnel
}

export interface TunnelCreateResult {
  item: Tunnel
  token: string
}

export type WindowsCommandShell = 'powershell' | 'cmd'

const TUNNEL_ORIGIN_STORAGE_KEY = 'ssh-gateway:tunnel-origin'
const WINDOWS_SHELL_STORAGE_KEY = 'ssh-gateway:windows-tunnel-shell'

export function loadSavedWindowsCommandShell(): WindowsCommandShell {
  try {
    if (typeof window === 'undefined' || !window.localStorage) return 'powershell'
    return window.localStorage.getItem(WINDOWS_SHELL_STORAGE_KEY) === 'cmd' ? 'cmd' : 'powershell'
  } catch {
    return 'powershell'
  }
}

export function saveWindowsCommandShell(shell: WindowsCommandShell): void {
  try {
    if (typeof window === 'undefined' || !window.localStorage) return
    window.localStorage.setItem(WINDOWS_SHELL_STORAGE_KEY, shell)
  } catch {}
}

export function loadSavedTunnelOrigin(): string {
  try {
    if (typeof window === 'undefined' || !window.localStorage) return ''
    return (window.localStorage.getItem(TUNNEL_ORIGIN_STORAGE_KEY) || '').trim().replace(/\/+$/, '')
  } catch {
    return ''
  }
}

export function saveTunnelOrigin(value: string): void {
  try {
    if (typeof window === 'undefined' || !window.localStorage) return
    const trimmed = value.trim().replace(/\/+$/, '')
    if (trimmed) {
      window.localStorage.setItem(TUNNEL_ORIGIN_STORAGE_KEY, trimmed)
    } else {
      window.localStorage.removeItem(TUNNEL_ORIGIN_STORAGE_KEY)
    }
  } catch {}
}

export function defaultTunnelServerURL(serverOrigin?: string): string {
  const origin = (serverOrigin || '').trim().replace(/\/+$/, '')
  if (origin) return origin
  if (!native && typeof window !== 'undefined' && /^https?:\/\//i.test(window.location.origin)) {
    return window.location.origin.replace(/\/+$/, '')
  }
  return 'http://127.0.0.1:8080'
}

function shellQuote(value: string): string {
  return `'${value.replace(/'/g, `'\\''`)}'`
}

function psQuote(value: string): string {
  return `'${value.replace(/'/g, `''`)}'`
}

function cmdDoubleQuote(value: string): string {
  return `"${value.replace(/[\r\n"]/g, '')}"`
}

export function tunnelServiceName(tunnelID: string): string {
  const safe = tunnelID.replace(/[^A-Za-z0-9._-]/g, '').slice(0, 32)
  return safe ? `ssh-gateway-tunnel-${safe}` : 'ssh-gateway-tunnel'
}

export function windowsTunnelServiceName(): string {
  return 'ssh-ai-agent'
}

export function buildTunnelInstallCommand(options: {
  serverURL: string
  token: string
  tunnelID: string
  allowAll?: boolean
  insecure?: boolean
}): string {
  const base = (options.serverURL.trim() || defaultTunnelServerURL()).replace(/\/+$/, '')
  const curlFlags = options.insecure ? '-fsSLk' : '-fsSL'
  const service = tunnelServiceName(options.tunnelID)
  const extraFlags: string[] = []
  if (options.allowAll) extraFlags.push('--allow-all')
  if (options.insecure) extraFlags.push('--insecure')
  const suffix = extraFlags.length ? ` ${extraFlags.join(' ')}` : ''
  return `curl ${curlFlags} -H ${shellQuote(`Authorization: Bearer ${options.token}`)} ${shellQuote(`${base}/api/public/tunnels/install.sh`)} | sudo sh -s -- --server ${shellQuote(base)} --token ${shellQuote(options.token)} --service ${shellQuote(service)}${suffix}`
}

export function buildTunnelForegroundCommand(options: {
  serverURL: string
  token: string
  allowAll?: boolean
  insecure?: boolean
}): string {
  const base = (options.serverURL.trim() || defaultTunnelServerURL()).replace(/\/+$/, '')
  const flags = [`-server ${shellQuote(base)}`]
  if (options.allowAll) flags.push('-allow-all')
  if (options.insecure) flags.push('-insecure')
  return `SSH_GATEWAY_TUNNEL_TOKEN=${shellQuote(options.token)} ssh-ai-agent ${flags.join(' ')}`
}

export function buildTunnelUninstallCommand(options: {
  serverURL: string
  token: string
  tunnelID: string
  insecure?: boolean
}): string {
  const base = (options.serverURL.trim() || defaultTunnelServerURL()).replace(/\/+$/, '')
  const curlFlags = options.insecure ? '-fsSLk' : '-fsSL'
  const service = tunnelServiceName(options.tunnelID)
  return `curl ${curlFlags} -H ${shellQuote(`Authorization: Bearer ${options.token}`)} ${shellQuote(`${base}/api/public/tunnels/install.sh`)} | sudo sh -s -- --service ${shellQuote(service)} --uninstall`
}

export interface TunnelServiceCommand {
  key: 'status' | 'logs' | 'start' | 'stop' | 'restart'
  command: string
}

export function buildTunnelManageCommands(tunnelID: string): TunnelServiceCommand[] {
  const service = tunnelServiceName(tunnelID)
  return [
    { key: 'status', command: `sudo systemctl status ${service}` },
    { key: 'logs', command: `sudo journalctl -u ${service} -n 50 -f` },
    { key: 'start', command: `sudo systemctl start ${service}` },
    { key: 'stop', command: `sudo systemctl stop ${service}` },
    { key: 'restart', command: `sudo systemctl restart ${service}` },
  ]
}

export function buildWindowsTunnelInstallCommand(options: {
  serverURL: string
  token: string
  tunnelID: string
  enableSSH?: boolean
  enableVNC?: boolean
  allowAll?: boolean
  insecure?: boolean
  shell?: WindowsCommandShell
}): string {
  const base = (options.serverURL.trim() || defaultTunnelServerURL()).replace(/\/+$/, '')
  const service = windowsTunnelServiceName()
  if (options.shell === 'cmd') {
    const curlFlags = options.insecure ? '-fsSLk' : '-fsSL'
    const cmdFlags: string[] = [
      `-Server ${cmdDoubleQuote(base)}`,
      `-Token ${cmdDoubleQuote(options.token)}`,
      `-Service ${cmdDoubleQuote(service)}`,
    ]
    if (options.enableSSH) cmdFlags.push('-EnableSSH')
    if (options.enableVNC) cmdFlags.push('-EnableVNC')
    if (options.allowAll) cmdFlags.push('-AllowAll')
    if (options.insecure) cmdFlags.push('-Insecure')
    const tmpScript = '%TEMP%\\ssh-gateway-install.ps1'
    return `curl.exe ${curlFlags} -H ${cmdDoubleQuote(`Authorization: Bearer ${options.token}`)} ${cmdDoubleQuote(`${base}/api/public/tunnels/install.ps1`)} -o "${tmpScript}" && powershell.exe -NoProfile -ExecutionPolicy Bypass -File "${tmpScript}" ${cmdFlags.join(' ')} & del /f /q "${tmpScript}" >nul 2>&1`
  }
  const flags: string[] = [
    `-Server ${psQuote(base)}`,
    `-Token ${psQuote(options.token)}`,
    `-Service ${psQuote(service)}`,
  ]
  if (options.enableSSH) flags.push('-EnableSSH')
  if (options.enableVNC) flags.push('-EnableVNC')
  if (options.allowAll) flags.push('-AllowAll')
  if (options.insecure) flags.push('-Insecure')
  const tlsBypass = options.insecure ? '[Net.ServicePointManager]::ServerCertificateValidationCallback={$true}; ' : ''
  return `${tlsBypass}$p="$env:TEMP\\ssh-gateway-install.ps1"; irm -Headers @{Authorization=${psQuote(`Bearer ${options.token}`)}} ${psQuote(`${base}/api/public/tunnels/install.ps1`)} -OutFile $p; if ((Get-Content $p -TotalCount 1) -match '^\\s*<') { Remove-Item -Force $p; throw 'Downloaded HTML instead of install script; check server URL or reverse-proxy SSO/auth.' }; & $p ${flags.join(' ')}; Remove-Item -Force $p`
}

export function buildWindowsTunnelForegroundCommand(options: {
  serverURL: string
  token: string
  enableSSH?: boolean
  enableVNC?: boolean
  allowAll?: boolean
  insecure?: boolean
  shell?: WindowsCommandShell
}): string {
  const base = (options.serverURL.trim() || defaultTunnelServerURL()).replace(/\/+$/, '')
  if (options.shell === 'cmd') {
    const flags = [`-server ${cmdDoubleQuote(base)}`]
    if (options.enableSSH) flags.push('-enable-ssh')
    if (options.enableVNC) flags.push('-enable-vnc')
    if (options.allowAll) flags.push('-allow-all')
    if (options.insecure) flags.push('-insecure')
    return `set ${cmdDoubleQuote(`SSH_GATEWAY_TUNNEL_TOKEN=${options.token}`)} && .\\ssh-ai-agent.exe ${flags.join(' ')}`
  }
  const flags = [`-server ${psQuote(base)}`]
  if (options.enableSSH) flags.push('-enable-ssh')
  if (options.enableVNC) flags.push('-enable-vnc')
  if (options.allowAll) flags.push('-allow-all')
  if (options.insecure) flags.push('-insecure')
  return `$env:SSH_GATEWAY_TUNNEL_TOKEN=${psQuote(options.token)}; .\\ssh-ai-agent.exe ${flags.join(' ')}`
}

export function buildWindowsTunnelUninstallCommand(options: {
  serverURL: string
  token: string
  tunnelID: string
  insecure?: boolean
  shell?: WindowsCommandShell
  uninstallVNC?: boolean
}): string {
  const service = windowsTunnelServiceName()
  const removeVNC = options.uninstallVNC !== false
  if (options.shell === 'cmd') {
    const baseCmd = `sc.exe failure ${service} reset= 0 actions= "" & sc.exe config ${service} start= disabled & sc.exe stop ${service} & sc.exe failure ssh-gateway-tunnel reset= 0 actions= "" & sc.exe config ssh-gateway-tunnel start= disabled & sc.exe stop ssh-gateway-tunnel & taskkill.exe /F /IM ssh-ai-agent.exe & sc.exe delete ${service} & sc.exe delete ssh-gateway-tunnel & reg.exe delete "HKLM\\SOFTWARE\\Microsoft\\Windows\\CurrentVersion\\Run" /v "${service}-Tray" /f & reg.exe delete "HKCU\\SOFTWARE\\Microsoft\\Windows\\CurrentVersion\\Run" /v "${service}-Tray" /f & del /f /q "%PUBLIC%\\Desktop\\SSH Gateway - *.lnk" "%USERPROFILE%\\Desktop\\SSH Gateway - *.lnk"`
    const vncCmd = removeVNC
      ? ` & sc.exe failure tvnserver reset= 0 actions= "" & sc.exe stop tvnserver & powershell.exe -NoProfile -ExecutionPolicy Bypass -Command "$ErrorActionPreference='SilentlyContinue'; foreach($r in 'HKLM:\\SOFTWARE\\Microsoft\\Windows\\CurrentVersion\\Uninstall\\*','HKLM:\\SOFTWARE\\WOW6432Node\\Microsoft\\Windows\\CurrentVersion\\Uninstall\\*'){ Get-ItemProperty $r | Where-Object { $_.DisplayName -like '*TightVNC*' -and $_.PSChildName -match '^\\{[0-9A-Fa-f-]+\\}$' } | ForEach-Object { Start-Process msiexec.exe -ArgumentList @('/x',$_.PSChildName,'/qn','/norestart') -Wait -WindowStyle Hidden } }" & sc.exe delete tvnserver & taskkill.exe /F /IM tvnserver.exe & reg.exe delete "HKLM\\SOFTWARE\\TightVNC" /f`
      : ''
    return `${baseCmd}${vncCmd} & timeout /t 1 /nobreak >nul & rmdir /s /q "%ProgramData%\\SSHGatewayTunnel"`
  }
  const base = (options.serverURL.trim() || defaultTunnelServerURL()).replace(/\/+$/, '')
  const tlsBypass = options.insecure ? '[Net.ServicePointManager]::ServerCertificateValidationCallback={$true}; ' : ''
  const vncFlag = removeVNC ? '-UninstallVNC' : '-KeepVNC'
  const localScriptArg = removeVNC ? '' : ' -KeepVNC'
  const localVncFallback = removeVNC
    ? `; cmd.exe /c "sc.exe failure tvnserver reset= 0 actions= // >nul 2>&1 & sc.exe stop tvnserver >nul 2>&1 & sc.exe delete tvnserver >nul 2>&1 & taskkill.exe /F /IM tvnserver.exe >nul 2>&1"; Remove-Item -LiteralPath 'HKLM:\\SOFTWARE\\TightVNC' -Recurse -Force -ErrorAction SilentlyContinue`
    : ''
  const remotePart = `$p="$env:TEMP\\ssh-gateway-install.ps1"; irm -Headers @{Authorization=${psQuote(`Bearer ${options.token}`)}} ${psQuote(`${base}/api/public/tunnels/install.ps1`)} -OutFile $p; if ((Get-Content $p -TotalCount 1) -match '^\\s*<') { Remove-Item -Force $p; throw 'Downloaded HTML instead of install script; check server URL or reverse-proxy SSO/auth.' }; & $p -Service ${psQuote(service)} -Uninstall ${vncFlag}; Remove-Item -Force $p -ErrorAction SilentlyContinue`
  const localFallback = `$u="$env:ProgramData\\SSHGatewayTunnel\\${service}.uninstall.ps1"; if (Test-Path -LiteralPath $u) { & $u${localScriptArg} }; $ps=@(Get-Process -Name 'ssh-ai-agent','ssh-ai-agent-arm64' -ErrorAction SilentlyContinue | ForEach-Object { $_.Path } | Where-Object { $_ }); foreach ($s in @(${psQuote(service)},'ssh-ai-agent','ssh-gateway-tunnel')) { cmd.exe /c "sc.exe failure $s reset= 0 actions= // >nul 2>&1 & sc.exe config $s start= disabled >nul 2>&1 & sc.exe stop $s >nul 2>&1 & sc.exe delete $s >nul 2>&1" }; cmd.exe /c "taskkill.exe /F /IM ssh-ai-agent.exe >nul 2>&1"; Stop-Process -Name 'ssh-ai-agent' -Force -ErrorAction SilentlyContinue${localVncFallback}; Start-Sleep -Milliseconds 500; foreach ($f in $ps) { Remove-Item -LiteralPath $f -Force -ErrorAction SilentlyContinue }; Remove-Item -LiteralPath "$env:ProgramData\\SSHGatewayTunnel" -Recurse -Force -ErrorAction SilentlyContinue`
  return `${tlsBypass}try { ${remotePart} } catch { ${localFallback} }`
}

export function buildWindowsTunnelManageCommands(_tunnelID?: string, shell: WindowsCommandShell = 'powershell'): TunnelServiceCommand[] {
  const service = windowsTunnelServiceName()
  if (shell === 'cmd') {
    return [
      { key: 'status', command: `sc.exe query ${service}` },
      { key: 'logs', command: `sc.exe qc ${service}` },
      { key: 'start', command: `sc.exe start ${service}` },
      { key: 'stop', command: `sc.exe stop ${service}` },
      { key: 'restart', command: `sc.exe stop ${service} & timeout /t 1 /nobreak >nul & sc.exe start ${service}` },
    ]
  }
  return [
    { key: 'status', command: `Get-Service ${service}` },
    { key: 'logs', command: `sc.exe qc ${service}` },
    { key: 'start', command: `Start-Service ${service}` },
    { key: 'stop', command: `Stop-Service ${service}` },
    { key: 'restart', command: `Restart-Service ${service}` },
  ]
}
