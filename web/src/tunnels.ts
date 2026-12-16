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

export interface TunnelCreateResult {
  item: Tunnel
  token: string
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
}): string {
  const base = (options.serverURL.trim() || defaultTunnelServerURL()).replace(/\/+$/, '')
  const service = windowsTunnelServiceName()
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
}): string {
  const base = (options.serverURL.trim() || defaultTunnelServerURL()).replace(/\/+$/, '')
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
}): string {
  const base = (options.serverURL.trim() || defaultTunnelServerURL()).replace(/\/+$/, '')
  const service = windowsTunnelServiceName()
  const tlsBypass = options.insecure ? '[Net.ServicePointManager]::ServerCertificateValidationCallback={$true}; ' : ''
  return `${tlsBypass}$p="$env:TEMP\\ssh-gateway-install.ps1"; irm -Headers @{Authorization=${psQuote(`Bearer ${options.token}`)}} ${psQuote(`${base}/api/public/tunnels/install.ps1`)} -OutFile $p; if ((Get-Content $p -TotalCount 1) -match '^\\s*<') { Remove-Item -Force $p; throw 'Downloaded HTML instead of install script; check server URL or reverse-proxy SSO/auth.' }; & $p -Service ${psQuote(service)} -Uninstall; Remove-Item -Force $p`
}

export function buildWindowsTunnelManageCommands(_tunnelID?: string): TunnelServiceCommand[] {
  const service = windowsTunnelServiceName()
  return [
    { key: 'status', command: `Get-Service ${service}` },
    { key: 'logs', command: `sc.exe qc ${service}` },
    { key: 'start', command: `Start-Service ${service}` },
    { key: 'stop', command: `Stop-Service ${service}` },
    { key: 'restart', command: `Restart-Service ${service}` },
  ]
}
