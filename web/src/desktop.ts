import { watch } from 'vue'
import { locale, errorMessage, localizeReply, type LocalizedMessage } from './i18n'
export interface DesktopSettings { external: boolean; port: number; connect_host: string }
export interface RemoteServerEntry { url: string; label?: string; insecure_tls?: boolean }
export interface DesktopInfo {
  ready: boolean
  needs_setup: boolean
  data_dir: string
  listen: string
  error: string
  active: number
  settings: DesktopSettings
  version: string
  mode?: string
  server_url?: string
  server_label?: string
  insecure_tls?: boolean
  local_initialized?: boolean
  recent_servers?: RemoteServerEntry[] | null
}
export interface TerminalEvent extends LocalizedMessage { id: string; type: string; data?: string; message?: string }
export interface UpdateInfo { configured: boolean; current_version: string; version: string; available: boolean; url: string; notes: string }
export interface DesktopUpdateConfig {
  current_version: string
  current_sha256?: string
  default_url: string
  custom_url: string
  effective_url: string
  can_self_update: boolean
  platform: string
}
export interface DesktopUpdateProbe {
  url: string
  filename?: string
  title?: string
  notes?: string
  package_type?: string
  available: boolean
  up_to_date: boolean
  size?: number
  sha256?: string
  modified_at?: string
  server_version?: string
}
export interface DesktopUpdateProgress {
  phase: string
  downloaded: number
  total: number
  percent: number
  message?: string
}
export interface Native {
  UseLocalServer(): Promise<void>
  UseRemoteServer(rawURL: string, label: string, insecureTLS: boolean): Promise<void>
  RemoveRecentServer(rawURL: string): Promise<void>
  RememberedLogin(): Promise<{username:string;password:string}>
  SaveRememberedLogin(username:string,password:string): Promise<void>
  ForgetRememberedLogin(): Promise<void>
  SetLocale(locale: string): Promise<void>
  CheckUpdate(): Promise<UpdateInfo>
  GetUpdateConfig(): Promise<DesktopUpdateConfig>
  SaveUpdateURL(rawURL: string): Promise<DesktopUpdateConfig>
  ProbeUpdate(rawURL: string): Promise<DesktopUpdateProbe>
  ApplyManualUpdate(rawURL: string): Promise<void>
  FrontendReady(): Promise<void>
  CancelQuit(): Promise<void>
  ConfirmOverwrite(id: string, confirmed: boolean): Promise<void>
  OpenExternalURL(address: string): Promise<void>
  OpenMachineWindow(target: string): Promise<void>
  OpenMachineConnectionWindow(target: string, selection: string): Promise<void>
  OpenVNCWindow(kind: string, id: string, selection: string): Promise<void>
  MachineCallConnection(id: string, target: string, operation: string, body: string, query: string): Promise<{ status: number; data: unknown }>
  TransferFileConnection(id: string, target: string, mode: string, path: string, query: string): Promise<void>
  MachineCall(id: string, target: string, operation: string, body: string): Promise<{ status: number; data: unknown }>
  CancelWork(id: string): Promise<void>
  TransferFile(id: string, target: string, mode: string, path: string): Promise<void>
  SaveBackup(data: string): Promise<boolean>
  Quit(): Promise<void>
  ConfirmQuit(): Promise<void>
  Info(): Promise<DesktopInfo>
  Call(method: string, path: string, body: string): Promise<{ status: number; data: unknown }>
  SaveSettings(settings: DesktopSettings, confirmed: boolean): Promise<void>
  ChooseDataDir(): Promise<void>
  OpenTerminalConnection(id: string, target: string, selection: string): Promise<void>
  OpenTerminal(id: string, target: string): Promise<void>
  TerminalInput(id: string, data: string, columns: number, rows: number): Promise<void>
  InjectRootPassword?(id: string): Promise<void>
  AckTerminal(id: string): Promise<void>
  CloseTerminal(id: string): Promise<void>
}
export let native: Native | undefined
let subscribe: ((name: string, callback: (event: TerminalEvent) => void) => () => void) | undefined
let updateWindowTitle: ((title: string) => Promise<void>) | undefined

export async function initialiseDesktop() {
  if (import.meta.env.MODE !== 'desktop') return
  const bridge = await import('./desktop-v3')
  native = new Proxy(bridge.native, {
    get(target, property: keyof Native) {
      const method = target[property]
      return (...args: unknown[]) => (method as (...args: unknown[]) => Promise<unknown>)(...args)
        .then(result => property === 'Info' ? localizeReply(result) : result)
        .catch(error => { throw new Error(errorMessage(error)) })
    },
  })
  subscribe = bridge.onDesktopEvent
  updateWindowTitle = bridge.setWindowTitle
  await native.SetLocale(locale.value)
  watch(locale, value => { void native?.SetLocale(value).catch(error => console.error(error)) })
}

export function onDesktopEvent(name: string, callback: (event: TerminalEvent) => void): () => void {
  return subscribe?.(name, callback) ?? (() => {})
}

export function setDesktopWindowTitle(title: string) {
  if (!updateWindowTitle) return
  void updateWindowTitle(title).catch(() => {})
}
