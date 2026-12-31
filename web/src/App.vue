<script setup lang="ts">
import { msg, t, display, locale, formatDate } from './i18n'
import { confirmAction } from './confirm'
import { computed, defineAsyncComponent, nextTick, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { api, type Target, type TargetHardware, type TargetOption, type GlobalIP, type Me, type PutResult } from './api'
import { machineAPI } from './machine-api'
const MachinePage = defineAsyncComponent(() => import('./MachinePage.vue'))
const AIWorkspace = defineAsyncComponent(() => import('./AIWorkspace.vue'))
const ApiKeyWorkspace = defineAsyncComponent(() => import('./ApiKeyWorkspace.vue'))
const SecurityCenterWorkspace = defineAsyncComponent(() => import('./SecurityCenterWorkspace.vue'))
const BatchExecWorkspace = defineAsyncComponent(() => import('./BatchExecWorkspace.vue'))
const VncWindowPage = defineAsyncComponent(() => import('./VncWindowPage.vue'))
import { native, onDesktopEvent, type DesktopInfo, type RemoteServerEntry } from './desktop'
import { applyMobileViewportMode, isMobilePhone } from './mobile'
import ServerSwitchDialog from './ServerSwitchDialog.vue'
import { formatServerHost, normalizeServerURL } from './server-endpoints'
import TerminalQuickActions from './TerminalQuickActions.vue'
const shortcutManager = ref<InstanceType<typeof TerminalQuickActions>>()
import AccountWorkspace from './AccountWorkspace.vue'
const accountWorkspace = ref<InstanceType<typeof AccountWorkspace>>()
const aiWorkspace = ref<{ refresh?: () => Promise<void> }>()
const apiKeyWorkspace = ref<{ refresh?: () => Promise<void> }>()
const securityCenterWorkspace = ref<{ refresh?: () => Promise<void> }>()
const batchExecWorkspace = ref<{ refresh?: () => Promise<void> }>()
import TunnelWorkspace from './TunnelWorkspace.vue'
import { canShowTargetVNC, type Tunnel, type TunnelOption } from './tunnels'
import { getSecurityOverview, type SecurityOverview } from './security-center-api'
import { getBatchExecSummary, type BatchExecSummary } from './batch-exec-api'
const tunnelWorkspace = ref<InstanceType<typeof TunnelWorkspace>>()
import { theme, changeTheme } from './theme'
import { machineWindowTitle, openMachineWindow, openTargetVNCWindow } from './open-machine-window'
import { formatSectionTitle, setPageTitle } from './page-title'
import BackupPanel from './BackupPanel.vue'
import ProgramUpdate from './ProgramUpdate.vue'
const programUpdate = ref<InstanceType<typeof ProgramUpdate>>()
import LanguageSwitcher from './LanguageSwitcher.vue'
import RelayCredentials from './RelayCredentials.vue'
import NoteDialog from './NoteDialog.vue'
import ConfirmHost from './ConfirmHost.vue'
const noteDialog = ref<InstanceType<typeof NoteDialog>>()
const copyNotice = ref('')
const copyNoticeWarn = ref(false)
let copyNoticeTimer: ReturnType<typeof setTimeout> | undefined
function showCopyNotice(message: string, warn = false) {
  clearTimeout(copyNoticeTimer)
  copyNotice.value = message
  copyNoticeWarn.value = warn
  copyNoticeTimer = setTimeout(() => { copyNotice.value = ''; copyNoticeWarn.value = false }, 3000)
}

import RelayEndpointSettings from './RelayEndpointSettings.vue'
import AISettingsDialog from './AISettingsDialog.vue'
import { loginOptions, relayOptions, shortRelayLabel, relayActive } from './relay-access'
const connectionSelections = reactive<Record<string, string>>({})
function currentConnection(target: Target) {
  const chosen = connectionSelections[target.id]
  const valid = chosen?.startsWith('server:') ? !!me.value?.is_admin && loginOptions(target).some(login => 'server:' + login.id === chosen) : relayOptions(target).some(relay => relay.id === chosen && relayActive(relay))
  return valid ? chosen! : relayOptions(target).find(relay => relayActive(relay))?.id || relayOptions(target)[0]?.id || ''
}
function selectConnection(target: Target, value: string) { connectionSelections[target.id] = value }
const relayEndpointSettings = ref<InstanceType<typeof RelayEndpointSettings>>()
const aiSettings = ref<InstanceType<typeof AISettingsDialog>>()
import { masterPasswordTransportError, type MasterPasswordStatus } from './security-api'
const masterTransportError = masterPasswordTransportError()
import TargetEditor from './TargetEditor.vue'
import MappingWorkspace from './MappingWorkspace.vue'
import type { MappingSummary } from './mappings-api'
import Pagination from './Pagination.vue'
import { useServerPage, watchPageQuery, watchPageScroll } from './pagination'
import { readQueryParam, writeQueryParams } from './url-query'
const mappings = ref<InstanceType<typeof MappingWorkspace>>()
const mappingSummary = ref<MappingSummary>({ total: 0, running: 0, stopped: 0, error: 0, by_target: {} })
const mappingCount = (id: string) => { const count = mappingSummary.value.by_target[id]; return `${count?.running || 0} / ${count?.total || 0}` }

const params = new URLSearchParams(window.location.search)
const detachedVncKind = params.get('window') === '1' ? params.get('vnc') : null
const detachedTargetID = params.get('window') === '1' && detachedVncKind !== 'tunnel' ? params.get('machine') : null
const detachedTunnelID = params.get('window') === '1' && detachedVncKind === 'tunnel' ? params.get('tunnel') : null
const detachedVnc = (detachedVncKind === 'target' && !!detachedTargetID) || (detachedVncKind === 'tunnel' && !!detachedTunnelID)
const detached = !!detachedTargetID || !!detachedTunnelID
const detachedError = ref('')
const vncTarget = ref<Target | null>(null)
const vncTunnel = ref<Tunnel | null>(null)
const me = ref<Me | null>(null)
const desktopInfo = ref<DesktopInfo | null>(null)
function positionSettings(event: MouseEvent) {
  const trigger = event.currentTarget as HTMLElement
  const rect = trigger.getBoundingClientRect()
  const menu = systemMenu.value
  if (!menu) return
  const menuWidth = 196
  const menuHeight = 148
  const verticalSidebar = !!trigger.closest('#workspace-sidebar') && (sidebarCollapsed.value || innerWidth > 760)
  if (verticalSidebar) {
    menu.style.left = `${Math.max(8, Math.min(rect.right + 8, innerWidth - menuWidth - 8))}px`
    menu.style.top = `${Math.max(8, Math.min(rect.top, innerHeight - menuHeight - 8))}px`
  } else {
    menu.style.top = `${Math.max(8, Math.min(rect.bottom + 6, innerHeight - menuHeight - 8))}px`
    menu.style.left = `${Math.max(8, Math.min(rect.left, innerWidth - menuWidth - 8))}px`
  }
}
function positionDesktopMenu(event: MouseEvent) {
  const rect = (event.currentTarget as HTMLElement).getBoundingClientRect()
  if (desktopMenu.value) {
    desktopMenu.value.style.top = `${rect.bottom + 6}px`
    desktopMenu.value.style.left = `${Math.max(8, Math.min(rect.right - 190, innerWidth - 198))}px`
  }
}
const sidebarCollapsed = ref(true)
try { sidebarCollapsed.value = localStorage.getItem('ssh-gateway:sidebar-collapsed') !== 'false' } catch {}
const mobileNavOpen = ref(false)
function toggleSidebar() {
  if (mobileShellMode.value) {
    mobileNavOpen.value = !mobileNavOpen.value
    return
  }
  sidebarCollapsed.value = !sidebarCollapsed.value
  try { localStorage.setItem('ssh-gateway:sidebar-collapsed', String(sidebarCollapsed.value)) } catch {}
}
function selectWorkspaceTab(nextTab: WorkspaceTab) {
  tab.value = nextTab
  mobileNavOpen.value = false
}
const systemMenu = ref<HTMLElement>()
const desktopMenu = ref<HTMLElement>()
const backupDialog = ref<HTMLDialogElement>()
const backupPanel = ref<InstanceType<typeof BackupPanel>>()
const vault = ref<MasterPasswordStatus>({ enabled: false, locked: false })
const passwordSaved = ref(false), rememberPassword = ref(false), showPassword = ref(false)
function generateSetupPassword() {
  const alphabet = 'ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789'
  const limit = 256 - (256 % alphabet.length)
  const chars: string[] = []
  const buf = new Uint8Array(32)
  while (chars.length < 20) {
    crypto.getRandomValues(buf)
    for (const byte of buf) {
      if (byte < limit) {
        chars.push(alphabet[byte % alphabet.length])
        if (chars.length === 20) break
      }
    }
  }
  password.value = chars.join('')
  showPassword.value = true
  loginError.value = ''
}
let rememberedTargetKey = ''
let rememberedLogin: {username:string;password:string}|undefined
async function loadRememberedLogin(force = false) {
 if (!native || !desktopInfo.value?.ready || (desktopInfo.value.mode !== 'remote' && desktopInfo.value.needs_setup)) return
 const key = desktopInfo.value.mode === 'remote' ? `remote:${desktopInfo.value.server_url || ''}` : `local:${desktopInfo.value.data_dir}`
 if (!force && rememberedTargetKey === key) return
 rememberedTargetKey = key
 try {
  const saved = await native.RememberedLogin()
  if (saved?.password) {
   rememberedLogin = saved; rememberPassword.value = true
   if (!password.value) { username.value = saved.username; password.value = saved.password }
  } else if (force) {
   rememberedLogin = undefined; rememberPassword.value = false
  }
 } catch { /* An unavailable keyring must not block manual login. */ }
}
async function changeRememberPassword() {
 if (!rememberPassword.value && native) {
  try { await native.ForgetRememberedLogin(); rememberedLogin = undefined }
  catch { loginError.value = msg('desktop.rememberRemoveFailed'); rememberPassword.value = true }
 }
}
async function persistRememberedLogin(account:string, secret:string) {
 if (!native || !rememberPassword.value) return
 try { await native.SaveRememberedLogin(account,secret); rememberedLogin={username:account,password:secret} }
 catch { notify(msg('desktop.rememberFailed'),true) }
}
function credentialsLocked() { vault.value.locked = true; clearSession() }

const serverSwitchDialog = ref<InstanceType<typeof ServerSwitchDialog>>()
const loginServerMode = ref<'local' | 'remote'>('local')
const remoteServerURL = ref('')
const remoteServerLabel = ref('')
const remoteInsecureTLS = ref(false)
const isRemoteLogin = computed(() => !!native && loginServerMode.value === 'remote')
const isRemoteActive = computed(() => !!native && desktopInfo.value?.mode === 'remote')
const isLocalSetup = computed(() => !isRemoteLogin.value && !!desktopInfo.value?.needs_setup)
const parsedRemoteInput = computed(() => normalizeServerURL(remoteServerURL.value))
const remoteInputIsHTTP = computed(() => parsedRemoteInput.value.protocol === 'http:')
const remoteInputIsHTTPS = computed(() => parsedRemoteInput.value.protocol === 'https:')
const recentServers = computed<RemoteServerEntry[]>(() => desktopInfo.value?.recent_servers || [])
const activeServerTitle = computed(() => {
  if (desktopInfo.value?.mode === 'remote') {
    return desktopInfo.value.server_label || formatServerHost(desktopInfo.value.server_url || '')
  }
  return msg('server.modeLocal')
})
const activeServerDetail = computed(() => {
  if (desktopInfo.value?.mode === 'remote') return desktopInfo.value.server_url || ''
  return desktopInfo.value?.data_dir || ''
})
let serverModeSynced = false
function syncLoginServerFromInfo(info: DesktopInfo | null) {
  if (!info || serverModeSynced) return
  serverModeSynced = true
  loginServerMode.value = info.mode === 'remote' ? 'remote' : 'local'
  if (info.server_url) {
    remoteServerURL.value = info.server_url
    remoteServerLabel.value = info.server_label || ''
    remoteInsecureTLS.value = !!info.insecure_tls
  } else if (info.recent_servers?.length) {
    remoteServerURL.value = info.recent_servers[0].url
    remoteServerLabel.value = info.recent_servers[0].label || ''
    remoteInsecureTLS.value = !!info.recent_servers[0].insecure_tls
  }
}
async function selectLoginMode(mode: 'local' | 'remote') {
  if (!native || loginServerMode.value === mode) return
  loginError.value = ''
  loginServerMode.value = mode
  password.value = ''
  rememberPassword.value = false
  rememberedLogin = undefined
  if (mode === 'local') {
    try {
      await native.UseLocalServer()
      await updateDesktop()
      vault.value = await api<MasterPasswordStatus>('/security')
      await loadRememberedLogin(true)
    } catch (error) {
      loginError.value = message(error)
    }
  } else {
    vault.value = { enabled: false, locked: false }
    if (!remoteServerURL.value && desktopInfo.value?.recent_servers?.length) {
      const first = desktopInfo.value.recent_servers[0]
      remoteServerURL.value = first.url
      remoteServerLabel.value = first.label || ''
      remoteInsecureTLS.value = !!first.insecure_tls
    }
    if (desktopInfo.value?.mode === 'remote' && desktopInfo.value.server_url === remoteServerURL.value) {
      await loadRememberedLogin(true)
    }
  }
}
async function applyRecentLoginServer(entry: RemoteServerEntry) {
  remoteServerURL.value = entry.url
  remoteServerLabel.value = entry.label || ''
  remoteInsecureTLS.value = !!entry.insecure_tls
  loginError.value = ''
  if (!native) return
  try {
    password.value = ''
    rememberPassword.value = false
    rememberedLogin = undefined
    await native.UseRemoteServer(entry.url, entry.label || '', !!entry.insecure_tls)
    await updateDesktop()
    await loadRememberedLogin(true)
  } catch (error) {
    loginError.value = message(error)
  }
}
async function switchToLocalFromWorkspace() {
  if (!native) return
  try {
    if (me.value) { try { await api('/logout', 'POST', {}) } catch {} }
    clearSession()
    await native.UseLocalServer()
    await updateDesktop()
    loginServerMode.value = 'local'
    password.value = ''
    rememberPassword.value = false
    rememberedLogin = undefined
    vault.value = await api<MasterPasswordStatus>('/security').catch(() => ({ enabled: false, locked: false }))
    await loadRememberedLogin(true)
  } catch (error) {
    notify(message(error), true)
  }
}
async function switchToRemoteFromWorkspace(entry: RemoteServerEntry) {
  if (!native) return
  try {
    if (me.value) { try { await api('/logout', 'POST', {}) } catch {} }
    clearSession()
    await native.UseRemoteServer(entry.url, entry.label || '', !!entry.insecure_tls)
    await updateDesktop()
    loginServerMode.value = 'remote'
    remoteServerURL.value = entry.url
    remoteServerLabel.value = entry.label || ''
    remoteInsecureTLS.value = !!entry.insecure_tls
    password.value = ''
    rememberPassword.value = false
    rememberedLogin = undefined
    vault.value = { enabled: false, locked: false }
    await loadRememberedLogin(true)
  } catch (error) {
    notify(message(error), true)
  }
}
async function removeRecentServerEntry(url: string) {
  if (!native) return
  try {
    await native.RemoveRecentServer(url)
    await updateDesktop()
  } catch (error) {
    notify(message(error), true)
  }
}

const desktopDialog = ref<HTMLDialogElement>()
const quitDialog = ref<HTMLDialogElement>()
let removeQuitListener: (() => void) | undefined
const desktopSettings = reactive({ external: true, port: 2222, connect_host: '127.0.0.1' })
const currentAdmin = ref('')
const newAdmin = ref('')
const desktopError = ref('')
async function updateDesktop() {
  if (!native) return
  desktopInfo.value = await native.Info()
  syncLoginServerFromInfo(desktopInfo.value)
}
async function chooseDirectory() {
  try { await native!.ChooseDataDir(); await updateDesktop() }
  catch (error) { loginError.value = message(error) }
}
async function openDesktopSettings() {
  await updateDesktop(); Object.assign(desktopSettings, desktopInfo.value!.settings)
  desktopError.value = ''; currentAdmin.value = ''; newAdmin.value = ''
  desktopDialog.value?.showModal()
}
async function saveDesktopSettings() {
  busy.value = 'desktop'
  try {
    await updateDesktop()
    const confirmed = !desktopInfo.value!.active || (await confirmAction(display(msg('text.8f802af71f31'))))
    if (!confirmed) return
    await native!.SaveSettings({ ...desktopSettings, port: Number(desktopSettings.port) }, true)
    await updateDesktop(); me.value = await api<Me>('/me')
    desktopError.value = desktopInfo.value!.error
    if (!desktopError.value) notify(msg('text.e1073f0d6170'))
  } catch (error) { desktopError.value = message(error) }
  finally { busy.value = '' }
}
async function resetAdmin() {
  try {
    await api('/desktop/password', 'POST', { current: currentAdmin.value, password: newAdmin.value })
    currentAdmin.value = ''; newAdmin.value = ''; desktopDialog.value?.close(); clearSession()
  } catch (error) { desktopError.value = message(error) }
}

const loading = ref(true)
const username = ref('ssh-admin')
const password = ref('')
const loginError = ref('')
const targetOptions = ref<TargetOption[]>([])
const tunnelOptions = ref<TunnelOption[]>([])
const onlineTunnelCount = computed(() => tunnelOptions.value.filter(item => item.online).length)
const targetStats = ref({ total: 0, enabled: 0 })
const hiddenTagsStorageKey = 'ssh-gateway:hidden-tags'
function loadHiddenTags(): string[] {
  try {
    const parsed = JSON.parse(localStorage.getItem(hiddenTagsStorageKey) || '[]')
    return Array.isArray(parsed) ? parsed.filter((item): item is string => typeof item === 'string' && item.trim() !== '') : []
  } catch { return [] }
}
const hiddenTags = ref<string[]>(loadHiddenTags())
const hiddenTagsOpen = ref(false)
function saveHiddenTags(tags: string[]) {
  hiddenTags.value = tags
  try {
    if (tags.length) localStorage.setItem(hiddenTagsStorageKey, JSON.stringify(tags))
    else localStorage.removeItem(hiddenTagsStorageKey)
  } catch { /* ignore storage errors */ }
}
function toggleHiddenTag(tag: string) {
  const next = hiddenTags.value.includes(tag) ? hiddenTags.value.filter(item => item !== tag) : [...hiddenTags.value, tag]
  saveHiddenTags(next)
}
function clearHiddenTags() {
  saveHiddenTags([])
  hiddenTagsOpen.value = false
}
const effectiveHiddenTags = computed(() => hiddenTags.value.filter(tag => tag !== tagFilter.value))
const targetList = useServerPage<Target>('/targets', () => {
  const query: Record<string, string> = { q: search.value.trim(), tag: tagFilter.value, sort: targetSort.value }
  if (effectiveHiddenTags.value.length) query.exclude_tags = JSON.stringify(effectiveHiddenTags.value)
  return query
}, undefined, 50)
const targets = computed(() => targetList.items)
const targetScroll = ref<HTMLElement>(), globalScroll = ref<HTMLElement>()
type WorkspaceTab = 'targets' | 'tunnels' | 'mappings' | 'batch' | 'apikeys' | 'ai' | 'security' | 'users'
const activeTabStorageKey = 'ssh-gateway:active-tab'
function parseWorkspaceTab(value?: string | null): WorkspaceTab | null {
  if (value === 'targets' || value === 'tunnels' || value === 'mappings' || value === 'batch' || value === 'apikeys' || value === 'ai' || value === 'security' || value === 'users') return value
  return null
}
function loadInitialTab(): WorkspaceTab {
  const fromQuery = parseWorkspaceTab(params.get('tab'))
  if (fromQuery) return fromQuery
  const hash = window.location.hash.replace(/^#/, '')
  const fromHash = parseWorkspaceTab(hash.startsWith('tab=') ? hash.slice(4) : hash)
  if (fromHash) return fromHash
  try {
    const fromSession = parseWorkspaceTab(sessionStorage.getItem(activeTabStorageKey))
    if (fromSession) return fromSession
  } catch {}
  try {
    const fromLocal = parseWorkspaceTab(localStorage.getItem(activeTabStorageKey))
    if (fromLocal) return fromLocal
  } catch {}
  return 'targets'
}
function persistTab(value: WorkspaceTab) {
  try { sessionStorage.setItem(activeTabStorageKey, value) } catch {}
  try { localStorage.setItem(activeTabStorageKey, value) } catch {}
  if (detached) return
  try {
    const nextURL = value === 'targets'
      ? `${window.location.pathname}${window.location.search}`
      : `${window.location.pathname}${window.location.search}#tab=${value}`
    if (`${window.location.pathname}${window.location.search}${window.location.hash}` !== nextURL) {
      window.history.replaceState(null, '', nextURL)
    }
  } catch {}
}
const tab = ref<WorkspaceTab>(loadInitialTab())
const aiWorkspaceMounted = ref(false)
const apiKeyWorkspaceMounted = ref(false)
const securityCenterMounted = ref(false)
const batchExecMounted = ref(false)
const aiFloatingOpenStorageKey = 'ssh-gateway:ai-floating-open'
function loadAIFloatingOpen(): boolean {
  try {
    return localStorage.getItem(aiFloatingOpenStorageKey) === '1'
  } catch {
    return false
  }
}
const aiFloatingOpen = ref(loadAIFloatingOpen())
const isMobileDevice = isMobilePhone()
const mobileDesktopModeStorageKey = 'ssh-gateway:mobile-desktop-mode'
function loadMobileDesktopMode(): boolean {
  try {
    return sessionStorage.getItem(mobileDesktopModeStorageKey) === '1'
  } catch {
    return false
  }
}
const terminal = ref<Target | null>(null)
const mobileForceDesktop = ref(loadMobileDesktopMode())
const mobileShellMode = computed(() => isMobileDevice && !mobileForceDesktop.value && !detached && !terminal.value)
const mobileMachineMode = computed(() => isMobileDevice && !mobileForceDesktop.value && !!terminal.value)
const mobileViewportActive = computed(() => mobileShellMode.value || mobileMachineMode.value)
const mobileAppPage = computed(() => mobileShellMode.value && (tab.value === 'ai' || tab.value === 'apikeys'))
const mobileAIMode = computed(() => mobileShellMode.value && !!me.value?.is_admin && tab.value === 'ai')
const mobileAPIKeysMode = computed(() => mobileShellMode.value && !!(me.value?.is_admin || me.value?.has_api_keys) && tab.value === 'apikeys')
function enableMobileDesktopMode() {
  mobileForceDesktop.value = true
  mobileNavOpen.value = false
  try { sessionStorage.setItem(mobileDesktopModeStorageKey, '1') } catch {}
}
function returnToMobileShell() {
  mobileForceDesktop.value = false
  mobileNavOpen.value = false
  try { sessionStorage.removeItem(mobileDesktopModeStorageKey) } catch {}
}
watch(mobileShellMode, (active) => {
  if (!active) mobileNavOpen.value = false
})
watch(mobileViewportActive, (active) => {
  applyMobileViewportMode(isMobileDevice, active)
}, { immediate: true })
watch(aiFloatingOpen, (open) => {
  try {
    localStorage.setItem(aiFloatingOpenStorageKey, open ? '1' : '0')
  } catch {}
})
function openAIFloating() {
  if (isMobileDevice) {
    returnToMobileShell()
    tab.value = 'ai'
    return
  }
  aiWorkspaceMounted.value = true
  aiFloatingOpen.value = true
}
function handleAISystemChanged() {
  void refresh()
  if (tab.value === 'users') void accountWorkspace.value?.refresh()
  else if (tab.value === 'tunnels') void tunnelWorkspace.value?.refresh()
  else if (tab.value === 'mappings') void mappings.value?.refresh()
  else if (tab.value === 'apikeys') void apiKeyWorkspace.value?.refresh?.()
  else if (tab.value === 'security') void securityCenterWorkspace.value?.refresh?.()
  else if (tab.value === 'batch') void batchExecWorkspace.value?.refresh?.()
}
watch([tab, aiFloatingOpen, () => me.value?.is_admin, () => me.value?.has_api_keys], ([nextTab, isFloatingOpen, isAdmin, hasAPIKeys]) => {
  if (!isAdmin) {
    aiWorkspaceMounted.value = false
    securityCenterMounted.value = false
    batchExecMounted.value = false
  } else {
    if (nextTab === 'ai' || (!isMobileDevice && isFloatingOpen)) {
      aiWorkspaceMounted.value = true
    }
    if (nextTab === 'security') {
      securityCenterMounted.value = true
    }
    if (nextTab === 'batch') {
      batchExecMounted.value = true
    }
  }
  if (!isAdmin && !hasAPIKeys) {
    apiKeyWorkspaceMounted.value = false
  } else if (nextTab === 'apikeys') {
    apiKeyWorkspaceMounted.value = true
  }
}, { immediate: true })
const globalList = useServerPage<GlobalIP>('/global-ips')
const globalIPs = computed(() => globalList.items)
watchPageScroll(targetList, targetScroll)
watchPageScroll(globalList, globalScroll)
const globalDialog = ref<HTMLDialogElement>()
const globalIPInput = ref<HTMLInputElement>()
const globalNotice = ref(''), globalError = ref('')
const globalIP = ref('')
const globalExpiry = ref('')
const globalNow = ref(Date.now())
const globalSummary = ref<GlobalIP[]>([])
const activeGlobalIPs = computed(() => globalSummary.value.filter(item => new Date(item.expires_at).getTime() > globalNow.value))
async function refreshGlobalSummary() {
  if (!me.value?.is_admin) return
  const session = me.value
  const items: GlobalIP[] = []
  let page = 1
  while (true) {
    const result = await api<{ items: GlobalIP[]; total: number }>(`/global-ips?page=${page++}&page_size=100`)
    if (me.value !== session) return
    items.push(...result.items)
    if (items.length >= result.total || !result.items.length) break
  }
  globalSummary.value = items
}
let globalClock: ReturnType<typeof setInterval> | undefined
function localTime(time: number) {
  const date = new Date(time)
  return new Date(time - date.getTimezoneOffset() * 60000).toISOString().slice(0, 16)
}
async function showGlobalIPs() {
  globalNow.value = Date.now()
  globalIP.value = ''; globalExpiry.value = localTime(globalNow.value + 86400000)
  globalNotice.value = ''; globalError.value = ''
  globalDialog.value?.showModal()
  await Promise.all([globalList.load(), refreshGlobalSummary()])
}
function renewGlobalIP(ip: string) {
  globalIP.value = ip; globalExpiry.value = localTime(Date.now() + 86400000)
  globalIPInput.value?.focus()
}
async function saveGlobalIP() {
  busy.value = 'global'; globalNotice.value = ''; globalError.value = ''
  try {
    await api('/global-ips', 'PUT', { ip: globalIP.value.trim(), expires_at: new Date(globalExpiry.value).toISOString() })
    globalIP.value = ''; await globalList.load(1); await refreshGlobalSummary(); globalNotice.value = msg('text.b6b7e3e9b180')
  } catch (error) { globalError.value = message(error) }
  finally { busy.value = '' }
}
async function deleteGlobalIP(ip: string) {
  busy.value = 'global'; globalNotice.value = ''; globalError.value = ''
  try {
    await api('/global-ips', 'DELETE', { ip }); await globalList.load(); await refreshGlobalSummary()
    if (globalIP.value === ip) globalIP.value = ''
    globalNotice.value = msg('text.7ce07540f8ba')
  } catch (error) { globalError.value = message(error) }
  finally { busy.value = '' }
}
const search = ref(readQueryParam('q'))
const tagFilter = ref(readQueryParam('tag'))
watch([search, tagFilter], ([q, tag]) => {
  writeQueryParams({ q, tag })
})
type TargetSort = 'seq' | 'tag'
const targetSortStorageKey = 'ssh-gateway:target-sort'
function loadTargetSort(): TargetSort {
  try {
    return localStorage.getItem(targetSortStorageKey) === 'tag' ? 'tag' : 'seq'
  } catch { return 'seq' }
}
const targetSort = ref<TargetSort>(loadTargetSort())
watch(targetSort, value => {
  try { localStorage.setItem(targetSortStorageKey, value) } catch {}
})
const availableTags = computed(() => [...new Set(targetOptions.value.flatMap(t => t.tags || []))].sort())
const notice = ref('')
const noticeError = ref(false)
const busy = ref('')
const machinePage = ref<InstanceType<typeof MachinePage>>()
function editFromMachine() { const target = terminal.value; if (!detached) terminal.value = null; if (target) void openEditor(target) }
const editor = ref<InstanceType<typeof TargetEditor>>()
const connectionDialog = ref<InstanceType<typeof RelayCredentials>>()
const deleteDialog = ref<HTMLDialogElement>()
const pendingDelete = ref<Target | null>(null)
const deleteError = ref('')
function jumpTargetLabel(id?: string) {
  return id ? targetOptions.value.find(item => item.id === id)?.name || '' : ''
}
function tunnelOptionByID(id?: string) {
  return id ? tunnelOptions.value.find(item => item.id === id) : undefined
}
function tunnelLabel(id?: string) {
  return tunnelOptionByID(id)?.name || ''
}
function showTargetVNC(target: Target) {
  return canShowTargetVNC(target, tunnelOptionByID(target.tunnel_id))
}
const filtered = computed(() => targetList.items)
const activeConnections = ref<number | null>(null)
const securityOverview = ref<SecurityOverview | null>(null)
const batchExecSummary = ref<BatchExecSummary | null>(null)
const batchRunningCount = computed(() => batchExecSummary.value?.running_runs ?? 0)
const securityOpenCount = computed(() => securityOverview.value?.open_total ?? 0)
const securityUrgentCount = computed(
  () =>
    (securityOverview.value?.critical_open ?? 0) +
    (securityOverview.value?.high_open ?? 0) +
    (securityOverview.value?.kev_open ?? 0),
)
let activeClock: ReturnType<typeof setInterval> | undefined
let activeLoading = false
async function refreshTunnelOptions() {
 if (!me.value) return
 const session = me.value
 try {
  const result = await api<{ items: TunnelOption[] }>('/tunnels/options')
  if (me.value === session) tunnelOptions.value = result.items || []
 } catch {}
}
async function refreshActiveConnections() {
 if (!me.value || detached || document.hidden || activeLoading) return
 const session = me.value
 activeLoading = true
 try {
  const [stats, tunnelsRes, secOv] = await Promise.all([
   tab.value === 'targets' ? api<{ active: number }>('/targets/summary') : Promise.resolve(null),
   api<{ items: TunnelOption[] }>('/tunnels/options'),
   session.is_admin ? getSecurityOverview().catch(() => null) : Promise.resolve(null),
  ])
  if (me.value === session) {
   if (stats) activeConnections.value = stats.active
   tunnelOptions.value = tunnelsRes.items || []
   if (secOv) securityOverview.value = secOv
  }
 } catch { if (me.value === session && tab.value === 'targets') activeConnections.value = null }
 finally { activeLoading = false }
}
watchPageQuery(() => [search.value, tagFilter.value, targetSort.value, hiddenTags.value.join('\0')], () => { if (me.value) void targetList.load(1) }, targetList.invalidate, (value, previous) => value[0] !== previous[0] ? 300 : 0)
watch(tab, value => {
  persistTab(value)
  if (value === 'targets' && me.value) void refresh()
})

function notify(message: string, error = false) { notice.value = message; noticeError.value = error }
function message(error: unknown) { return error instanceof Error ? error.message : msg('text.e113c7d13e87') }

const relayChannelEntries = computed(() => {
  const entries = me.value?.relay_entries
  if (entries?.length) return entries
  if (!me.value) return []
  return [{ id: 'local' as const, host: '127.0.0.1', port: me.value.ssh_port }]
})
const localRelayEntry = computed(() => relayChannelEntries.value.find(item => item.id === 'local') || relayChannelEntries.value[0])
const externalRelayEntry = computed(() => relayChannelEntries.value.find(item => item.id === 'external'))
const selectedChannels = reactive<Record<string, 'local' | 'external'>>({})
function currentChannel(target: Target): 'local' | 'external' {
  if (selectedChannels[target.id] === 'external' && externalRelayEntry.value) return 'external'
  return 'local'
}
function selectChannel(target: Target, el: HTMLSelectElement) {
  if (el.value === 'external') {
    if (!externalRelayEntry.value) {
      el.value = 'local'
      selectedChannels[target.id] = 'local'
      showCopyNotice(msg('relayEntry.configureExternal'), true)
      return
    }
    selectedChannels[target.id] = 'external'
    return
  }
  selectedChannels[target.id] = 'local'
}
function formatEntryAddress(entry?: { host: string; port: string }) {
  if (!entry) return ''
  const host = entry.host.includes(':') && !entry.host.startsWith('[') ? `[${entry.host}]` : entry.host
  return entry.port ? `${host}:${entry.port}` : host
}
let relayEntriesRequest = 0
async function refreshRelayEntries() {
  const session = me.value
  if (!session) return
  const request = ++relayEntriesRequest
  try {
    const { relay_entries } = await api<Me>('/me')
    if (me.value === session && relayEntriesRequest === request) session.relay_entries = relay_entries
  } catch {}
}

let contextGeneration = 0
async function refresh(page = targetList.page) {
  const token = ++contextGeneration
  await Promise.all([
    targetList.load(page),
    refreshGlobalSummary(),
    (async () => {
      const [options, stats, summary, tunnelsRes, secOv, batchSum] = await Promise.all([
        api<TargetOption[]>('/targets/options'), api<{ total: number; enabled: number; active: number }>('/targets/summary'),
        me.value?.is_admin ? api<MappingSummary>('/mappings/summary') : Promise.resolve(null),
        api<{ items: TunnelOption[] }>('/tunnels/options').catch(() => ({ items: [] as TunnelOption[] })),
        me.value?.is_admin ? getSecurityOverview().catch(() => null) : Promise.resolve(null),
        me.value?.is_admin ? getBatchExecSummary().catch(() => null) : Promise.resolve(null),
      ])
      if (token !== contextGeneration || !me.value) return
      targetOptions.value = options; targetStats.value = stats; activeConnections.value = stats.active
      tunnelOptions.value = tunnelsRes.items || []
      if (summary) mappingSummary.value = summary
      if (secOv) securityOverview.value = secOv
      if (batchSum) batchExecSummary.value = batchSum
    })(),
  ])
}
const refreshing = ref(false)
async function refreshCurrentView() {
  if (refreshing.value || !me.value) return
  refreshing.value = true
  const started = Date.now()
  try {
    const tasks: Promise<unknown>[] = [refresh(), refreshRelayEntries()]
    if (tab.value === 'users') tasks.push(accountWorkspace.value?.refresh() ?? Promise.resolve())
    else if (tab.value === 'tunnels') tasks.push(tunnelWorkspace.value?.refresh() ?? Promise.resolve())
    else if (tab.value === 'mappings') tasks.push(mappings.value?.refresh() ?? Promise.resolve())
    else if (tab.value === 'ai') tasks.push(aiWorkspace.value?.refresh?.() ?? Promise.resolve())
    else if (tab.value === 'apikeys') tasks.push(apiKeyWorkspace.value?.refresh?.() ?? Promise.resolve())
    else if (tab.value === 'security') tasks.push(securityCenterWorkspace.value?.refresh?.() ?? Promise.resolve())
    else if (tab.value === 'batch') tasks.push(batchExecWorkspace.value?.refresh?.() ?? Promise.resolve())
    await Promise.allSettled(tasks)
  } finally {
    const remaining = 320 - (Date.now() - started)
    if (remaining > 0) await new Promise(resolve => setTimeout(resolve, remaining))
    refreshing.value = false
  }
}
let creatingTarget = false

async function restore() {
  try {
    await updateDesktop()
    try {
      vault.value = await api<MasterPasswordStatus>('/security')
    } catch (error) {
      vault.value = { enabled: false, locked: false }
      if (desktopInfo.value?.mode === 'remote') {
        loginError.value = message(error)
        await loadRememberedLogin()
        return
      }
      throw error
    }
    if (vault.value.locked) { me.value = null; await loadRememberedLogin(); return }
    if (desktopInfo.value && (!desktopInfo.value.ready || (desktopInfo.value.mode !== 'remote' && desktopInfo.value.needs_setup))) return
    try {
      me.value = await api<Me>('/me')
    } catch (error) {
      await loadRememberedLogin()
      throw error
    }
    if (!me.value.is_admin && tab.value !== 'targets' && !(tab.value === 'apikeys' && me.value.has_api_keys)) tab.value = 'targets'
    await refresh()
    if (detached) {
      if (detachedVncKind === 'tunnel' && detachedTunnelID) {
        const res = await api<{ item: Tunnel }>(`/tunnels/${encodeURIComponent(detachedTunnelID)}`)
        vncTunnel.value = res.item || null
        detachedError.value = vncTunnel.value ? '' : msg('vnc.tunnelNotFound')
      } else if (detachedVncKind === 'target' && detachedTargetID) {
        vncTarget.value = await api<Target>(`/targets/${encodeURIComponent(detachedTargetID)}`)
        detachedError.value = vncTarget.value ? '' : msg('text.39ef153fb9f5')
      } else {
        terminal.value = await api<Target>(`/targets/${encodeURIComponent(detachedTargetID!)}`)
        detachedError.value = terminal.value ? '' : msg('text.39ef153fb9f5')
      }
    }
  } catch (error) {
    if (detached) detachedError.value = message(error)
    if (me.value) notify(message(error), true)
  } finally { loading.value = false }
}

async function login() {
  busy.value = 'login'
  loginError.value = ''
  try {
    if (isRemoteLogin.value) {
      const norm = normalizeServerURL(remoteServerURL.value)
      if (!norm.url) throw new Error(msg(norm.errorKey || 'server.urlInvalid'))
      const skipTLS = norm.protocol === 'https:' ? remoteInsecureTLS.value : false
      await native!.UseRemoteServer(norm.url, remoteServerLabel.value.trim(), skipTLS)
      await updateDesktop()
      vault.value = await api<MasterPasswordStatus>('/security')
    } else if (native && desktopInfo.value?.mode === 'remote') {
      await native.UseLocalServer()
      await updateDesktop()
    }
    if (isLocalSetup.value) {
      const passwordBytes = new TextEncoder().encode(password.value).length
      if (passwordBytes < 12) throw new Error(msg('setup.adminPasswordTooShort'))
      if (passwordBytes > 72) throw new Error(msg('backend.2b1431756f24'))
      if (!passwordSaved.value) throw new Error(msg('desktop.savePasswordReminder'))
      await api('/desktop/setup', 'POST', { password: password.value })
      await updateDesktop()
    }
    if (vault.value.locked) {
      if (!isRemoteLogin.value && masterTransportError) throw new Error(masterTransportError)
      if (username.value.trim() !== 'ssh-admin') throw new Error(msg('login.lockedNotice'))
    }
    await api('/login', 'POST', { username: isLocalSetup.value ? 'ssh-admin' : username.value.trim(), password: password.value })
    const loginSecret = password.value, loginAccount = isLocalSetup.value ? 'ssh-admin' : username.value.trim()
    password.value = ''
    showPassword.value = false
    await restore()
    await persistRememberedLogin(loginAccount, loginSecret)
  } catch (error) {
    loginError.value = message(error)
    const status = typeof error === 'object' && error !== null && 'status' in error ? (error as { status?: number }).status : undefined
    if (status === 401 && native && rememberedLogin?.username === username.value && rememberedLogin?.password === password.value) {
      try { await native.ForgetRememberedLogin(); rememberedLogin = undefined; rememberPassword.value = false } catch {}
    }
  }
  finally { busy.value = '' }
}

function clearSession() {
  showPassword.value = false
  terminal.value = null
  desktopDialog.value?.close()
  editor.value?.close()
  connectionDialog.value?.close()
  tunnelWorkspace.value?.close()
  deleteDialog.value?.close()
  copyNotice.value = ''
  globalDialog.value?.close()
  globalNotice.value = ''; globalError.value = ''
  me.value = null
  activeConnections.value = null
  securityOverview.value = null
  batchExecSummary.value = null
  globalSummary.value = []
  tab.value = 'targets'
  mobileNavOpen.value = false
  returnToMobileShell()
  try { sessionStorage.removeItem(activeTabStorageKey) } catch {}
  try { localStorage.removeItem(activeTabStorageKey) } catch {}
  mappingSummary.value = { total: 0, running: 0, stopped: 0, error: 0, by_target: {} }; search.value = ''; tagFilter.value = ''
  contextGeneration++; hardwareAttempted.clear(); targetList.reset(); globalList.reset(); targetOptions.value = []; tunnelOptions.value = []; targetStats.value = { total: 0, enabled: 0 }; globalIP.value = ''; globalExpiry.value = ''
}

async function logout() {
  try { await api('/logout', 'POST', {}); clearSession(); await loadRememberedLogin(true) }
  catch (error) { notify(message(error), true) }
}

async function openTerminal(target: Target) {
  try { await openMachineWindow(target.id, currentConnection(target)) }
  catch (error) { notify(message(error), true) }
}

async function openTargetVNC(target: Target) {
  try { await openTargetVNCWindow(target.id, currentConnection(target)) }
  catch (error) { notify(message(error), true) }
}

const openActionMenu = ref('')
const actionMenuTarget = computed(() => filtered.value.find(item => item.id === openActionMenu.value) || null)
const actionMenuStyle = ref<{ top: string; right: string }>({ top: '0px', right: '0px' })
function closeActionMenu() { openActionMenu.value = '' }
function toggleActionMenu(target: Target, event: MouseEvent) {
  if (openActionMenu.value === target.id) { closeActionMenu(); return }
  const trigger = event.currentTarget as HTMLElement | null
  if (trigger) {
    const rect = trigger.getBoundingClientRect()
    const menuHeight = me.value?.is_admin ? 116 : 44
    const top = rect.bottom + 6 + menuHeight > window.innerHeight ? Math.max(8, rect.top - menuHeight - 6) : rect.bottom + 6
    const right = Math.max(8, window.innerWidth - rect.right)
    actionMenuStyle.value = { top: `${Math.round(top)}px`, right: `${Math.round(right)}px` }
  }
  openActionMenu.value = target.id
}
function onGlobalActionMenuClick(event: MouseEvent) {
  const el = event.target as HTMLElement | null
  if (hiddenTagsOpen.value && !el?.closest('.hidden-tags-picker')) {
    hiddenTagsOpen.value = false
  }
  if (!openActionMenu.value) return
  if (el?.closest('.row-action-menu, .row-more-button')) return
  closeActionMenu()
}
function onGlobalActionMenuKey(event: KeyboardEvent) {
  if (event.key === 'Escape') {
    if (hiddenTagsOpen.value) hiddenTagsOpen.value = false
    if (openActionMenu.value) closeActionMenu()
  }
}
function onGlobalTableRowSelect(event: MouseEvent) {
  const el = event.target as HTMLElement | null
  const row = el?.closest<HTMLTableRowElement>('table tbody tr')
  if (!row || !row.parentElement) return
  for (const sibling of Array.from(row.parentElement.children)) {
    if (sibling instanceof HTMLTableRowElement && sibling !== row) {
      sibling.classList.remove('is-selected')
      sibling.removeAttribute('aria-selected')
    }
  }
  row.classList.add('is-selected')
  row.setAttribute('aria-selected', 'true')
}

async function openEditor(target?: Target) {
  closeActionMenu()
  creatingTarget = !target
  if (me.value?.is_admin) await editor.value?.show(target)
}
function openNote(target: Target) {
  closeActionMenu()
  noteDialog.value?.show(target)
}
function onNoteUpdated(targetId: string, hasNote: boolean) {
  const item = targets.value.find(entry => entry.id === targetId)
  if (item) item.has_note = hasNote
}
function compactOSName(raw?: string): string {
  const cleaned = (raw || '')
    .replace(/\s*\([^)]*\)/g, '')
    .replace(/\bGNU\/Linux\b/gi, '')
    .replace(/\bMicrosoft\s+/gi, '')
    .replace(/\bLinux\b/gi, '')
    .replace(/\bLTS\b/gi, '')
    .replace(/\s+/g, ' ')
    .trim()
  if (!cleaned) return ''
  const match = cleaned.match(/^([A-Za-z][A-Za-z0-9._-]*(?:\s+[A-Za-z]+)?)\s+(\d+(?:\.\d+)?)/)
  if (match) return `${match[1]} ${match[2]}`
  return cleaned.length > 20 ? cleaned.slice(0, 20) : cleaned
}
function compactArch(raw?: string): string {
  const value = (raw || '').trim().toLowerCase()
  if (!value) return ''
  if (value === 'x86_64' || value === 'amd64' || value === 'x64') return 'amd64'
  if (value === 'aarch64' || value === 'arm64') return 'arm64'
  return value
}
function compactCapacity(bytes?: number): string {
  if (!bytes || bytes <= 0) return ''
  const gb = bytes / (1024 ** 3)
  if (gb >= 1024) {
    const tb = gb / 1024
    return Math.abs(tb - Math.round(tb)) < 0.1 ? `${Math.round(tb)}T` : `${tb.toFixed(1)}T`
  }
  if (gb >= 10 || Math.abs(gb - Math.round(gb)) < 0.15) return `${Math.max(1, Math.round(gb))}G`
  return `${gb.toFixed(1)}G`
}
function targetHardwareOS(target: Target): string {
  const hw = target.hardware
  if (!hw) return ''
  const parts = [compactOSName(hw.os), compactArch(hw.architecture)].filter(Boolean)
  return parts.join(' · ')
}
function targetHardwareSpec(target: Target): string {
  const hw = target.hardware
  if (!hw) return ''
  const compute = [hw.logical_cpus && hw.logical_cpus > 0 ? `${hw.logical_cpus}C` : '', compactCapacity(hw.memory_total)].filter(Boolean).join(' ')
  const disk = compactCapacity(hw.disk_total)
  return [compute, disk].filter(Boolean).join(' · ')
}
const hardwareAttempted = new Set<string>()
let hardwareQueueRunning = false
async function backfillTargetHardware() {
  if (hardwareQueueRunning || !me.value || tab.value !== 'targets') return
  const pending = targets.value.filter(item => item.enabled && !item.hardware && !hardwareAttempted.has(item.id))
  if (!pending.length) return
  hardwareQueueRunning = true
  const sessionToken = contextGeneration
  try {
    let cursor = 0
    const worker = async () => {
      while (cursor < pending.length) {
        if (sessionToken !== contextGeneration || !me.value) return
        const target = pending[cursor++]
        if (!target || hardwareAttempted.has(target.id)) continue
        hardwareAttempted.add(target.id)
        try {
          const data = await machineAPI<TargetHardware>(target.id, 'hardware')
          if (sessionToken !== contextGeneration || !me.value) return
          if (data && (data.os || data.architecture || data.logical_cpus || data.memory_total || data.disk_total)) {
            const current = targets.value.find(entry => entry.id === target.id)
            if (current) {
              current.hardware = {
                os: data.os,
                architecture: data.architecture,
                logical_cpus: data.logical_cpus,
                memory_total: data.memory_total,
                disk_total: data.disk_total,
              }
            }
          }
        } catch { /* 目标离线或不可达时静默忽略，不打扰列表浏览 */ }
      }
    }
    await Promise.all(Array.from({ length: Math.min(2, pending.length) }, () => worker()))
  } finally {
    hardwareQueueRunning = false
  }
}
watch([() => tab.value, targets], () => {
  if (tab.value === 'targets' && me.value) void backfillTargetHardware()
})

function targetSpecButtonTitle(target: Target): string {
  const parts: string[] = []
  const hw = targetHardwareTooltip(target)
  if (hw) parts.push(hw)
  parts.push(target.has_note ? msg('target.dashboardHasContent') : msg('target.clickToOpenDashboard'))
  return parts.join(' · ')
}
function targetHardwareTooltip(target: Target): string {
  const hw = target.hardware
  if (!hw) return ''
  const parts: string[] = []
  if (hw.os) parts.push(hw.os)
  if (hw.architecture) parts.push(hw.architecture)
  const spec = targetHardwareSpec(target)
  if (spec) parts.push(spec)
  return parts.join(' · ')
}
async function duplicateTarget(target: Target) {
  closeActionMenu()
  creatingTarget = true
  if (me.value?.is_admin) await editor.value?.duplicate(target)
}
async function savedTarget(result: PutResult) {
  try {
    await refresh(creatingTarget ? 1 : targetList.page)
    notify(msg('text.dc1b93ccc710'))
  } catch (error) { notify(message(error), true) }
  const target = result.target || targets.value.find(item => item.id === result.id)
  if (target && (result.credentials?.length || result.relay_password)) await showConnection(target, result.credentials?.[0]?.username)
}

async function showConnection(target: Target, username?: string) {
  await connectionDialog.value?.show(target, username, username ? undefined : currentConnection(target))
}
async function editRelayCredentials(target: Target) {
  if (me.value?.is_admin) await editor.value?.show(target, true)
}

async function askDelete(target: Target) {
  closeActionMenu()
  pendingDelete.value = target
  deleteError.value = ''
  await nextTick()
  if (deleteDialog.value && !deleteDialog.value.open) {
    deleteDialog.value.showModal()
  }
}

async function remove() {
  if (!pendingDelete.value) return
  busy.value = 'delete'
  deleteError.value = ''
  try {
    await api(`/targets/${encodeURIComponent(pendingDelete.value.id)}`, 'DELETE')
    deleteDialog.value?.close()
    editor.value?.close()
  copyNotice.value = ''
  globalDialog.value?.close()
  globalNotice.value = ''; globalError.value = ''
    await refresh()
    notify(msg('text.12e9a350df94'))
  } catch (error) { deleteError.value = message(error) }
  finally { busy.value = '' }
}

onMounted(() => {
  activeClock = setInterval(() => { void refreshActiveConnections() }, 3000)
  globalClock = setInterval(() => { globalNow.value = Date.now() }, 1000)
  window.addEventListener('session-expired', clearSession)
  window.addEventListener('credentials-locked', credentialsLocked)
  if (native) {
    removeQuitListener = onDesktopEvent('desktop:confirm-quit', async () => {
      try {
        if (machinePage.value && !await machinePage.value.leave()) { await native!.CancelQuit(); return }
        await updateDesktop()
        if (!desktopInfo.value?.active) { await native!.ConfirmQuit(); return }
        if (!quitDialog.value?.open) quitDialog.value?.showModal()
      } catch (error) {
        await native!.CancelQuit()
        notify(message(error), true)
      }
    })
    void native.FrontendReady().catch(error => notify(message(error), true))
  }
  window.addEventListener('click', onGlobalActionMenuClick)
  window.addEventListener('click', onGlobalTableRowSelect)
  window.addEventListener('keydown', onGlobalActionMenuKey)
  restore()
})
onBeforeUnmount(() => { clearTimeout(copyNoticeTimer); clearInterval(activeClock); clearInterval(globalClock); window.removeEventListener('session-expired', clearSession); window.removeEventListener('credentials-locked', credentialsLocked); window.removeEventListener('click', onGlobalActionMenuClick); window.removeEventListener('click', onGlobalTableRowSelect); window.removeEventListener('keydown', onGlobalActionMenuKey); removeQuitListener?.() })
const pageTitle = computed(() => {
  const brand = t('text.267e3e1a658d')
  if (terminal.value) return machineWindowTitle(terminal.value.name)
  if (loading.value) return brand
  if (!me.value) {
    return formatSectionTitle(desktopInfo.value?.needs_setup ? t('text.f148eb4bd82e') : t('text.8f9e1c2781ed'), brand)
  }
  if (detached) return brand
  const section = tab.value === 'mappings'
    ? t('text.c263674112e4')
    : tab.value === 'users'
      ? t('text.50112fbf8b9e')
      : tab.value === 'tunnels'
        ? t('tunnel.nav')
        : tab.value === 'ai'
          ? t('ai.nav')
          : tab.value === 'apikeys'
            ? t('apiKeys.nav')
            : tab.value === 'security'
              ? t('securityCenter.nav')
              : tab.value === 'batch'
                ? t('batchExec.nav')
                : t('text.7f4405d07770')
  return formatSectionTitle(section, brand)
})
watch([pageTitle, locale], ([title]) => { setPageTitle(title) }, { immediate: true })
</script>

<template>
  <div v-if="!(me && (terminal || vncTarget || vncTunnel)) && (loading || !me || detached)" class="entry-language"><LanguageSwitcher /></div>
  <div v-if="loading" class="loading">{{ t('text.70b429a7bba7') }}</div>
  <main v-else-if="!me" class="login-page">
    <div class="login-brand"><div class="brand-symbol">&gt;_</div><span>{{ t('text.267e3e1a658d') }}</span></div>
    <form class="login-card" @submit.prevent="login">
      <div v-if="native" class="server-mode-switch" role="tablist" :aria-label="t('server.modeSwitchLabel')">
        <button type="button" role="tab" :aria-selected="!isRemoteLogin" :class="{ active: !isRemoteLogin }" @click="selectLoginMode('local')">{{ t('server.modeLocal') }}</button>
        <button type="button" role="tab" :aria-selected="isRemoteLogin" :class="{ active: isRemoteLogin }" @click="selectLoginMode('remote')">{{ t('server.modeRemote') }}</button>
      </div>
      <h2>{{ display(isLocalSetup ? t('text.f148eb4bd82e') : isRemoteLogin ? t('server.remoteLoginTitle') : t('text.8f9e1c2781ed')) }}</h2>
      <template v-if="isRemoteLogin">
        <label>{{ t('server.addressLabel') }}<input v-model="remoteServerURL" type="url" inputmode="url" autocomplete="url" required :placeholder="t('server.addressPlaceholder')" /></label>
        <label>{{ t('server.labelOptional') }}<input v-model="remoteServerLabel" maxlength="64" :placeholder="t('server.labelPlaceholder')" /></label>
        <p v-if="remoteInputIsHTTP" class="hint server-http-warning">{{ t('server.httpWarning') }}</p>
        <label v-if="remoteInputIsHTTPS" class="checkbox-label"><input v-model="remoteInsecureTLS" type="checkbox" />{{ t('server.insecureTlsLabel') }}</label>
        <p v-if="remoteInputIsHTTPS && remoteInsecureTLS" class="hint server-tls-warning">{{ t('server.insecureTlsWarning') }}</p>
        <div v-if="recentServers.length" class="login-recent-servers">
          <span class="hint">{{ t('server.recentTitle') }}</span>
          <div class="login-recent-chips">
            <span v-for="item in recentServers" :key="item.url" class="server-chip" :class="{ active: item.url === parsedRemoteInput.url }">
              <button type="button" class="server-chip-pick" :title="item.url" @click="applyRecentLoginServer(item)">{{ display(item.label || formatServerHost(item.url)) }}</button>
              <button type="button" class="server-chip-remove" :aria-label="t('server.removeRecent')" @click="removeRecentServerEntry(item.url)">×</button>
            </span>
          </div>
        </div>
      </template>
      <p v-if="vault.locked" class="error" role="status">{{ t('login.lockedNotice') }}</p>
      <label v-if="!isLocalSetup">{{ t('text.1a3f0617d6de') }}<input v-model="username" autocomplete="username" required :placeholder="t('text.201e3f1c1245')" /></label>
      <p v-if="!isRemoteLogin && desktopInfo?.error" class="error" role="alert">{{ display(desktopInfo.error) }}</p>
      <div class="password-label-row">
        <label for="admin-password">{{ display(isLocalSetup ? t('text.b5cbe49121fc') : username === 'ssh-admin' ? t('text.c19091521d71') : t('text.fb5bbea8d049')) }}</label>
        <div v-if="isLocalSetup" class="password-actions">
          <button type="button" class="inline-link" @click="generateSetupPassword">{{ t('setup.generatePassword') }}</button>
          <button type="button" class="inline-link" @click="showPassword = !showPassword">{{ showPassword ? t('setup.hidePassword') : t('setup.showPassword') }}</button>
        </div>
      </div>
      <input id="admin-password" v-model="password" :type="isLocalSetup && showPassword ? 'text' : 'password'" :autocomplete="isLocalSetup ? 'new-password' : 'current-password'" :placeholder="t('text.739d1cc26c30')" required autofocus />

      <p v-if="isLocalSetup" class="hint setup-reminder">{{ t('desktop.savePasswordReminder') }}</p>
      <label v-if="isLocalSetup" class="checkbox-label"><input v-model="passwordSaved" type="checkbox" required />{{ t('desktop.passwordSaved') }}</label>
      <label v-if="native" class="checkbox-label"><input v-model="rememberPassword" type="checkbox" @change="changeRememberPassword" />{{ t('desktop.rememberPassword') }}</label>
      <p v-if="loginError || (vault.locked && !isRemoteLogin && masterTransportError)" class="error" role="alert">{{ display(loginError || masterTransportError) }}</p>
      <button class="primary login-button" :disabled="!!busy || (!isRemoteLogin && !!desktopInfo && !desktopInfo.ready) || (vault.locked && ((!isRemoteLogin && !!masterTransportError) || username.trim() !== 'ssh-admin'))">{{ display(busy ? t('text.7281e973958f') : isLocalSetup ? t('text.abf777496746') : t('text.6f0c999a5a8a')) }}</button>
      <p v-if="!native" class="hint">{{ t('text.406095a22a9e') }}</p><template v-else-if="!isRemoteLogin"><p class="hint">{{ t('text.d21682ed9a10') }}{{ display(desktopInfo?.data_dir) }}</p><button v-if="!desktopInfo?.ready || desktopInfo?.needs_setup" type="button" @click="chooseDirectory">{{ t('text.8c1692e1084b') }}</button></template>
    </form>
  </main>

  <VncWindowPage v-else-if="detachedVnc && (vncTarget || vncTunnel)" :target="vncTarget" :tunnel="vncTunnel" :selection="params.get('connection') || ''" />
  <main v-else-if="detached" class="loading"><p v-if="detachedError" role="alert">{{ display(detachedError) }}</p><p v-else>{{ t('text.75b2d2120793') }}</p></main>
  <div
    v-else
    class="app-layout"
    :class="{
      'sidebar-collapsed': sidebarCollapsed,
      'mobile-nav-open': mobileShellMode && mobileNavOpen,
      'mobile-page-app': mobileAppPage,
      'mobile-page-flow': mobileShellMode && !mobileAppPage,
    }"
    :inert="!!terminal"
  >
    <div v-if="mobileShellMode && mobileNavOpen" class="mobile-nav-backdrop" @click="mobileNavOpen = false" />
    <aside id="workspace-sidebar" class="sidebar">
      <div class="brand">
        <div class="brand-symbol">&gt;_</div>
        <div><strong>{{ t('text.267e3e1a658d') }}</strong></div>
        <button v-if="mobileShellMode" type="button" class="text-button mobile-drawer-close" :aria-label="t('layout.collapseMenu')" @click="mobileNavOpen = false">×</button>
      </div>
      <div class="nav-label">{{ t('text.6fed7e860168') }}</div>
      <button class="nav-item" :class="{ active: tab === 'targets' }" :aria-label="t('text.7f4405d07770')" :title="t('text.7f4405d07770')" @click="selectWorkspaceTab('targets')"><span class="nav-icon" aria-hidden="true"><svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round"><rect x="3" y="4" width="18" height="6.5" rx="2"/><rect x="3" y="13.5" width="18" height="6.5" rx="2"/><circle cx="7" cy="7.25" r="1" fill="currentColor" stroke="none"/><circle cx="7" cy="16.75" r="1" fill="currentColor" stroke="none"/></svg></span><span class="nav-text">{{ t('text.7f4405d07770') }}</span></button>
      <button v-if="me.is_admin" class="nav-item" :class="{ active: tab === 'mappings' }" :aria-label="t('text.c263674112e4')" :title="t('text.c263674112e4')" @click="selectWorkspaceTab('mappings')"><span class="nav-icon" aria-hidden="true"><svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round"><path d="m7 4-4 4 4 4"/><path d="M3 8h14a4 4 0 0 1 4 4"/><path d="m17 20 4-4-4-4"/><path d="M21 16H7a4 4 0 0 1-4-4"/></svg></span><span class="nav-text">{{ t('text.c263674112e4') }}</span></button>
      <button v-if="me.is_admin" class="nav-item" :class="{ active: tab === 'tunnels' }" :aria-label="t('tunnel.nav')" :title="t('tunnel.nav')" @click="selectWorkspaceTab('tunnels')"><span class="nav-icon" aria-hidden="true"><svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round"><path d="M5 12h14"/><path d="m13 6 6 6-6 6"/><path d="M5 6v12"/></svg></span><span class="nav-text">{{ t('tunnel.nav') }}</span></button>
      <button v-if="me.is_admin" class="nav-item" :class="{ active: tab === 'batch' }" :aria-label="t('batchExec.nav')" :title="t('batchExec.nav')" data-nav-batch @click="selectWorkspaceTab('batch')"><span class="nav-icon" aria-hidden="true"><svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round"><polyline points="4 17 10 11 4 5"/><line x1="12" y1="19" x2="20" y2="19"/></svg></span><span class="nav-text">{{ t('batchExec.nav') }}</span><span v-if="batchRunningCount > 0" class="nav-count nav-count-warn" data-batch-nav-badge>{{ display(batchRunningCount) }}</span></button>
      <button v-if="me.is_admin || me.has_api_keys" class="nav-item" :class="{ active: tab === 'apikeys' }" :aria-label="t('apiKeys.nav')" :title="t('apiKeys.nav')" @click="selectWorkspaceTab('apikeys')"><span class="nav-icon" aria-hidden="true"><svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round"><circle cx="8" cy="15" r="4"/><path d="M10.85 12.15 19 4"/><path d="m18 5 2 2"/><path d="m15 8 2 2"/></svg></span><span class="nav-text">{{ t('apiKeys.nav') }}</span></button>
      <button v-if="me.is_admin" class="nav-item" :class="{ active: tab === 'security' }" :aria-label="t('securityCenter.nav')" :title="t('securityCenter.nav')" @click="selectWorkspaceTab('security')"><span class="nav-icon" aria-hidden="true"><svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round"><path d="M12 3 5 6v6c0 5 3.4 8.3 7 9.5 3.6-1.2 7-4.5 7-9.5V6l-7-3Z"/><path d="m9 12 2 2 4-4"/></svg><span v-if="securityOpenCount > 0" class="nav-risk-dot" :class="{ urgent: securityUrgentCount > 0 }"></span></span><span class="nav-text">{{ t('securityCenter.nav') }}</span><span v-if="securityOpenCount > 0" class="nav-count" :class="securityUrgentCount > 0 ? 'nav-count-danger' : 'nav-count-warn'" data-security-nav-badge>{{ display(securityOpenCount) }}</span></button>
      <button v-if="me.is_admin" class="nav-item" :class="{ active: tab === 'ai' }" :aria-label="t('ai.nav')" :title="t('ai.nav')" @click="selectWorkspaceTab('ai')"><span class="nav-icon" aria-hidden="true"><svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round"><rect x="4" y="8" width="16" height="12" rx="3"/><path d="M12 4v4"/><circle cx="12" cy="3" r="1"/><circle cx="9.5" cy="14" r="1" fill="currentColor" stroke="none"/><circle cx="14.5" cy="14" r="1" fill="currentColor" stroke="none"/></svg></span><span class="nav-text">{{ t('ai.nav') }}</span></button>
      <div v-if="me.is_admin" class="nav-divider" aria-hidden="true"></div>
      <button v-if="me.is_admin" class="nav-item" :class="{ active: tab === 'users' }" :aria-label="t('text.50112fbf8b9e')" :title="t('text.50112fbf8b9e')" @click="selectWorkspaceTab('users')"><span class="nav-icon" aria-hidden="true"><svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round"><circle cx="12" cy="8" r="3.5"/><path d="M5 20v-1.5a6.5 6.5 0 0 1 13 0V20"/></svg></span><span class="nav-text">{{ t('text.50112fbf8b9e') }}</span></button>
      <button v-if="me.is_admin" class="nav-item nav-settings-trigger" popovertarget="system-settings-menu" :aria-label="t('settings.system')" :title="t('settings.system')" @click="positionSettings"><span class="nav-icon" aria-hidden="true"><svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round"><circle cx="12" cy="12" r="3"/><path d="M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 1 1-2.83 2.83l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 1 1-4 0v-.09A1.65 1.65 0 0 0 9 19.4a1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 1 1-2.83-2.83l.06-.06a1.65 1.65 0 0 0 .33-1.82 1.65 1.65 0 0 0-1.51-1H3a2 2 0 1 1 0-4h.09A1.65 1.65 0 0 0 4.6 9a1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 1 1 2.83-2.83l.06.06a1.65 1.65 0 0 0 1.82.33H9a1.65 1.65 0 0 0 1-1.51V3a2 2 0 1 1 4 0v.09a1.65 1.65 0 0 0 1 1.51 1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 1 1 2.83 2.83l-.06.06a1.65 1.65 0 0 0-.33 1.82V9a1.65 1.65 0 0 0 1.51 1H21a2 2 0 1 1 0 4h-.09a1.65 1.65 0 0 0-1.51 1z"/></svg></span><span class="nav-text">{{ t('settings.system') }}</span><svg class="nav-chevron" width="12" height="12" viewBox="0 0 16 16" fill="none" aria-hidden="true"><path d="m6 4 4 4-4 4" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" /></svg></button>
      <div v-if="me.is_admin" id="system-settings-menu" ref="systemMenu" popover class="compact-menu" @click="systemMenu?.hidePopover(); mobileNavOpen = false">
        <button @click="backupDialog?.showModal()">{{ t('feature.backup') }}</button>
        <button @click="aiSettings?.show()">{{ t('ai.settingsTitle') }}</button>
        <button @click="programUpdate?.show()">{{ t('update.menuAction') }}</button>
      </div>
      <div v-if="mobileShellMode" class="mobile-sidebar-actions">
        <button type="button" class="nav-item mobile-desktop-switch-btn" @click="enableMobileDesktopMode">
          <span class="nav-icon" aria-hidden="true"><svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><rect x="2" y="3" width="20" height="14" rx="2"/><path d="M8 21h8M12 17v4"/></svg></span>
          <span class="nav-text">{{ t('ai.mobileBackDesktop') }}</span>
        </button>
        <button v-if="!native" type="button" class="nav-item" @click="mobileNavOpen = false; logout()">
          <span class="nav-icon" aria-hidden="true"><svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M9 21H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h4"/><polyline points="16 17 21 12 16 7"/><line x1="21" y1="12" x2="9" y2="12"/></svg></span>
          <span class="nav-text">{{ t('text.498e1d59b4d7') }}</span>
        </button>
      </div>
      <div class="sidebar-bottom">
        <div v-if="native" class="sidebar-server-box" :title="display(activeServerDetail)">
          <div class="sidebar-server-name">{{ display(activeServerTitle) }}</div>
          <button type="button" class="relay-settings-link sidebar-server-switch" @click="serverSwitchDialog?.open()">{{ t('server.switchAction') }}</button>
        </div>
        <div :title="display(native ? t('text.76274cc3270b') : t('text.3b7c86631692'))"><span class="status-dot"></span> {{ t('text.d09ccaa70b42') }}
          <div class="muted">{{ t('text.f9e17bfdd423') }} {{ display(me.ssh_port) }}</div>
          <div v-if="externalRelayEntry" class="muted sidebar-external-relay" :title="display(formatEntryAddress(externalRelayEntry))">{{ t('relayEntry.shortExternal') }} {{ display(formatEntryAddress(externalRelayEntry)) }}</div>
          <button v-if="me.is_admin" class="muted relay-settings-link" @click="mobileNavOpen = false; relayEndpointSettings?.show()">{{ t('text.7b83e4b10381') }}</button>
        </div>
        <ProgramUpdate ref="programUpdate" :enabled="true" inline />
      </div>
    </aside>
    <div class="workspace">
      <header class="topbar"><button class="text-button sidebar-toggle-button" aria-controls="workspace-sidebar" :aria-expanded="mobileShellMode ? mobileNavOpen : !sidebarCollapsed" :aria-label="t((mobileShellMode ? !mobileNavOpen : sidebarCollapsed) ? 'layout.expandMenu' : 'layout.collapseMenu')" :title="t((mobileShellMode ? !mobileNavOpen : sidebarCollapsed) ? 'layout.expandMenu' : 'layout.collapseMenu')" @click="toggleSidebar"><svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" aria-hidden="true"><path d="M4 6h16M4 12h16M4 18h16"/></svg></button><span class="topbar-breadcrumb"><span class="topbar-breadcrumb-root">{{ t('text.6fed7e860168') }} <span class="separator">/</span> </span>{{ display(tab === 'targets' ? t('text.7f4405d07770') : tab === 'tunnels' ? t('tunnel.nav') : tab === 'mappings' ? t('text.c263674112e4') : tab === 'batch' ? t('batchExec.nav') : tab === 'apikeys' ? t('apiKeys.nav') : tab === 'ai' ? t('ai.nav') : tab === 'security' ? t('securityCenter.nav') : t('text.44d36735fde5')) }}</span><div class="admin-menu"><button type="button" class="topbar-refresh-button" :class="{ refreshing }" :disabled="refreshing" :aria-busy="refreshing" :aria-label="t('layout.refreshTitle')" :title="t('layout.refreshTitle')" @click="refreshCurrentView"><svg class="topbar-refresh-icon" width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M21 12a9 9 0 1 1-2.64-6.36"/><path d="M21 3v6h-6"/></svg><span>{{ t('layout.refresh') }}</span></button><div class="language-theme-controls"><button class="text-button theme-toggle" :aria-label="display(theme === 'light' ? t('text.54e46b7d4249') : t('text.4c3a133c2cf9'))" :title="display(theme === 'light' ? t('text.54e46b7d4249') : t('text.4c3a133c2cf9'))" @click="changeTheme"><span aria-hidden="true"><svg v-if="theme === 'light'" width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M21 12.79A9 9 0 1 1 11.21 3 7 7 0 0 0 21 12.79z"/></svg><svg v-else width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><circle cx="12" cy="12" r="4"/><path d="M12 2v2M12 20v2M4.93 4.93l1.41 1.41M17.66 17.66l1.41 1.41M2 12h2M20 12h2M6.34 17.66l-1.41 1.41M19.07 4.93l-1.41 1.41"/></svg></span> {{ display(theme === 'light' ? t('text.ed7d2c54184b') : t('text.f56e7eff58bf')) }}</button><LanguageSwitcher v-if="!terminal" /></div><span v-if="!native" class="avatar">{{ display(me.is_admin ? t('text.0f9effe3a253') : t('text.04e45efb3be8')) }}</span><span v-if="!native" class="topbar-user-name">{{ display(me.is_admin ? t('text.e19796712f1c') : me.username) }}</span><div v-if="native" class="settings-menu">
<button class="text-button menu-trigger" popovertarget="desktop-account-menu" @click="positionDesktopMenu"><span>{{ me.is_admin ? t('text.e19796712f1c') : me.username }}</span><svg class="menu-chevron" width="12" height="12" viewBox="0 0 16 16" fill="none" aria-hidden="true"><path d="m4 6 4 4 4-4" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" /></svg></button>
<div id="desktop-account-menu" ref="desktopMenu" popover class="compact-menu" @click="desktopMenu?.hidePopover()">
<button v-if="me.is_admin && !isRemoteActive" @click="openDesktopSettings">{{ t('text.108498328f97') }}</button><button class="desktop-session-action" @click="logout">{{ t('text.3ab8cc15939f') }}</button><button @click="native.Quit()">{{ t('text.b0d269c8707c') }}</button></div></div><button v-if="!native" class="text-button topbar-logout-btn" @click="logout">{{ t('text.498e1d59b4d7') }}</button></div></header>
      <div class="workspace-scroll" :class="{ 'workspace-scroll-ai': tab === 'ai' || tab === 'apikeys' }">
      <main class="content" :class="{ 'content-ai': tab === 'ai' || tab === 'apikeys' }"><div v-if="desktopInfo?.error" class="notice notice-error" role="alert">{{ display(desktopInfo.error) }}<button v-if="me.is_admin" @click="openDesktopSettings">{{ t('text.06af026e91b8') }}</button></div>
        <div v-if="notice && noticeError" class="notice notice-error" role="alert"><span>{{ display(notice) }}</span><button :aria-label="t('text.d301bc125833')" @click="notice = ''">×</button></div>
        <AccountWorkspace v-if="me.is_admin" ref="accountWorkspace" :active="tab === 'users'" :targets="targetOptions" />
        <TunnelWorkspace v-if="me.is_admin" ref="tunnelWorkspace" :active="tab === 'tunnels'" @copied="showCopyNotice" @updated="refreshTunnelOptions" />
        <MappingWorkspace v-if="me.is_admin" ref="mappings" :targets="targetOptions" :overview="tab === 'mappings' && !terminal" :summary-active="tab === 'targets' && !terminal" @change="mappingSummary = $event" />
        <SecurityCenterWorkspace v-if="me.is_admin && securityCenterMounted" ref="securityCenterWorkspace" :active="tab === 'security'" :targets="targetOptions" :tunnels="tunnelOptions" @overview-change="securityOverview = $event" />
        <BatchExecWorkspace v-if="me.is_admin && batchExecMounted" ref="batchExecWorkspace" :active="tab === 'batch'" :targets="targetOptions" :tunnels="tunnelOptions" @summary-change="batchExecSummary = $event" />
        <ApiKeyWorkspace
          v-if="(me.is_admin || me.has_api_keys) && apiKeyWorkspaceMounted"
          v-show="tab === 'apikeys'"
          ref="apiKeyWorkspace"
          :active="tab === 'apikeys'"
          :mobile="mobileAPIKeysMode"
          :can-manage="me.is_admin"
        />
        <AIWorkspace
          v-if="me.is_admin && aiWorkspaceMounted"
          ref="aiWorkspace"
          :active="tab === 'ai' || (!isMobileDevice && aiFloatingOpen && !terminal && tab !== 'apikeys')"
          :floating="tab !== 'ai'"
          :mobile="mobileAIMode"
          :can-manage="me.is_admin"
          @system-changed="handleAISystemChanged"
          @minimize="aiFloatingOpen = false"
          @open-full-page="tab = 'ai'"
        />
        <div v-if="tab === 'targets'" class="page-heading"><div><h1>{{ t('text.7f4405d07770') }}</h1></div><div v-if="me.is_admin" class="page-heading-actions"><button type="button" :aria-label="t('text.e57488851025')" @click="showGlobalIPs">{{ t('text.71b11c26ac9c') }}<span v-if="activeGlobalIPs.length" class="badge">{{ display(activeGlobalIPs.length) }}</span></button><button @click="shortcutManager?.manage()">{{ t('text.c813e695f267') }}</button><button class="primary" @click="openEditor()">{{ t('text.2715b6599085') }}</button></div></div>

        <template v-if="tab === 'targets'">
          <section class="connection-list">
            <div class="list-toolbar"><div><strong>{{ t('text.dbb2c7b44300') }}</strong></div><div class="connection-filters"><div class="hidden-tags-picker"><button type="button" class="hidden-tags-trigger" :class="{ active: hiddenTags.length > 0 }" :aria-expanded="hiddenTagsOpen" aria-haspopup="menu" @click.stop="hiddenTagsOpen = !hiddenTagsOpen"><span>{{ t('layout.hideTags') }}</span><span v-if="hiddenTags.length" class="hidden-tags-count">{{ display(hiddenTags.length) }}</span></button><div v-if="hiddenTagsOpen" class="hidden-tags-popover" role="group" :aria-label="t('layout.hideTags')"><div v-if="availableTags.length" class="hidden-tags-list"><label v-for="tag in availableTags" :key="tag" class="hidden-tags-option"><input type="checkbox" :checked="hiddenTags.includes(tag)" @change="toggleHiddenTag(tag)" /><span>{{ display(tag) }}</span></label></div><p v-else class="hidden-tags-empty">{{ t('layout.hideTagsEmpty') }}</p><div v-if="hiddenTags.length" class="hidden-tags-footer"><button type="button" class="inline-link" @click="clearHiddenTags">{{ t('layout.hideTagsClear') }}</button></div></div></div><span class="polished-select sort-filter-select"><select v-model="targetSort" :aria-label="t('layout.sortLabel')"><option value="seq">{{ t('layout.sortBySeq') }}</option><option value="tag">{{ t('layout.sortByGroup') }}</option></select></span><span class="polished-select tag-filter-select"><select v-model="tagFilter" :aria-label="t('text.99b09ae73155')"><option value="">{{ t('text.b709cb12f0ab') }}</option><option v-for="tag in availableTags" :key="tag" :value="display(tag)">{{ display(tag) }}</option></select></span><input v-model="search" class="search" :aria-label="t('text.74b5a598118b')" :placeholder="t('text.7086c3735b32')" /></div></div>
            <div v-if="targetStats.total === 0 && targetList.loaded" class="empty-state"><div class="empty-icon">&gt;_</div><h2>{{ display(me.is_admin ? t('text.f2343b3efc72') : t('text.f2e680c6c362')) }}</h2><p class="muted">{{ display(me.is_admin ? t('text.e381a908b5ba') : t('text.35170ca96dbd')) }}</p><button v-if="me.is_admin" @click="openEditor()">{{ t('text.2715b6599085') }}</button></div>
            <div v-else-if="targetList.loaded && filtered.length === 0" class="empty-state"><p>{{ t('text.7b0272977a09') }}</p><button @click="search = ''; tagFilter = ''">{{ t('text.ee32f25f7050') }}</button></div>
            <div v-else-if="!targetList.loaded" class="table-skeleton" aria-busy="true"><div class="skeleton-row"></div><div class="skeleton-row"></div><div class="skeleton-row"></div></div>
            <div v-else ref="targetScroll" class="table-scroll"><table class="ssh-connections-table"><thead><tr><th class="seq-heading"><button type="button" class="table-sort-btn" :class="{ active: targetSort === 'seq' }" @click="targetSort = 'seq'">{{ t('layout.seq') }}<span v-if="targetSort === 'seq'" aria-hidden="true"> ↑</span></button></th><th class="tag-heading"><button type="button" class="table-sort-btn" :class="{ active: targetSort === 'tag' }" @click="targetSort = 'tag'">{{ t('text.1d0fd5f9336d') }}<span v-if="targetSort === 'tag'" aria-hidden="true"> ↑</span></button></th><th>{{ t('text.9d39d0195c94') }}</th><th class="spec-heading">{{ t('target.specColumn') }}</th><th>{{ t('text.6320b4a8722a') }}</th><th>{{ t('text.7977db408132') }}</th><th>{{ t('layout.relayChannel') }}</th><th class="actions-heading">{{ t('text.ed31fbb483ee') }}</th></tr></thead><tbody><tr v-for="(target, index) in filtered" :key="target.id"><td class="seq-cell">{{ display(target.seq ?? (targetList.page - 1) * targetList.pageSize + index + 1) }}</td><td class="tag-cell"><div v-if="target.tags?.length" class="target-tags" :title="target.tags.join(' / ')"><span v-for="tag in target.tags" :key="tag" class="badge">{{ display(tag) }}</span></div><span v-else class="muted">—</span></td><td><div class="target-title"><div><div class="target-primary-row"><span class="target-address" :title="`${target.host}:${target.port}`">{{ display(target.host) }}<span class="target-port">:{{ display(target.port) }}</span></span></div><div class="target-meta-row"><strong class="target-name" :title="display(target.name)">{{ display(target.name) }}</strong><span v-if="target.os_type === 'windows'" class="target-os-badge">Windows</span><small v-if="target.tunnel_id && tunnelLabel(target.tunnel_id)" class="target-tunnel" :class="{ online: tunnelOptionByID(target.tunnel_id)?.online }" :title="display(t('target.tunnelVia', [tunnelLabel(target.tunnel_id)]))"><i></i>{{ display(t('target.tunnelVia', [tunnelLabel(target.tunnel_id)])) }} · {{ display(tunnelOptionByID(target.tunnel_id)?.online ? t('tunnel.statusOnline') : t('tunnel.statusOffline')) }}</small><small v-if="target.jump_target_id && jumpTargetLabel(target.jump_target_id)" class="target-jump" :title="display(t('target.jumpVia', [jumpTargetLabel(target.jump_target_id)]))">↪ {{ display(t('target.jumpVia', [jumpTargetLabel(target.jump_target_id)])) }}</small><small v-if="target.remark" class="target-remark" :title="display(target.remark)">{{ display(target.remark) }}</small></div></div></div></td><td class="spec-cell"><button type="button" class="target-spec-button" :class="{ 'has-note': target.has_note, empty: !targetHardwareOS(target) && !targetHardwareSpec(target) }" :aria-label="display(target.name + ' · ' + t('text.b778e307964f'))" :title="display(targetSpecButtonTitle(target))" @click="openNote(target)"><span class="target-spec-os"><i v-if="target.has_note" class="dashboard-dot" aria-hidden="true"></i><span>{{ display(targetHardwareOS(target) || '—') }}</span></span><span class="target-spec-hw">{{ display(targetHardwareSpec(target) || (target.has_note ? t('target.openDashboardHint') : '—')) }}</span></button></td><td><div class="target-status-mappings"><span class="status-pill" :class="{ disabled: !target.enabled }"><i></i>{{ display(target.enabled ? t('text.8a4ef3e48e4e') : t('text.bc5a87a757a5')) }}</span></div></td><td class="connection-access-cell"><span class="polished-select account-select"><select class="connection-account-select" :aria-label="display(target.name + t('text.79c3a049f169'))" :value="display(currentConnection(target))" @change="selectConnection(target, ($event.target as HTMLSelectElement).value)"><option v-for="relay in relayOptions(target)" :key="relay.id" :value="display(relay.id)" :disabled="!relayActive(relay)" :title="display(relay.username)">{{ t('text.dc4b05496399') }} {{ display(shortRelayLabel(target, relay)) }}</option><template v-if="me.is_admin"><option v-for="login in loginOptions(target)" :key="login.id" :value="display('server:' + login.id)">{{ t('text.939fd941988b') }} {{ display(login.user) }}</option></template></select></span><small v-if="currentConnection(target).startsWith('server:')" class="server-account-warning">{{ t('text.6d3dd5ccccf6') }}</small></td><td class="relay-channel-cell"><div class="relay-channel-picker"><span class="polished-select relay-channel-select"><select class="connection-channel-select" :aria-label="display(target.name + t('relayEntry.selectChannel'))" :title="display(formatEntryAddress(currentChannel(target) === 'external' ? externalRelayEntry : localRelayEntry))" :value="currentChannel(target)" :disabled="currentConnection(target).startsWith('server:')" @change="selectChannel(target, $event.target as HTMLSelectElement)"><option value="local" :title="display(formatEntryAddress(localRelayEntry))">{{ t('relayEntry.shortLocal') }}</option><option value="external" :title="display(externalRelayEntry ? formatEntryAddress(externalRelayEntry) : t('relayEntry.configureExternal'))">{{ t('relayEntry.shortExternal') }}</option></select></span></div></td><td><div class="row-actions"><button v-if="showTargetVNC(target)" type="button" class="vnc-window-button" data-open-target-vnc :disabled="!target.enabled" @click="openTargetVNC(target)">{{ t('vnc.openWindowButton') }}</button><button class="terminal-button" @click="openTerminal(target)">{{ t('text.aac0c509aacb') }}</button><button class="copy-connect-button" :disabled="!currentConnection(target).startsWith('server:') && (!target.enabled || !relayOptions(target).some(r => r.id === currentConnection(target) && relayActive(r)))" @click="connectionDialog?.copyTarget(target, currentConnection(target), currentChannel(target))">{{ display(currentConnection(target).startsWith('server:') ? t('text.872fdffc7054') : t('text.c4a5b222e09d')) }}</button><button v-if="me.is_admin" type="button" class="edit-target-button" :disabled="!!busy" @click="openEditor(target)">{{ t('text.051836569928') }}</button><button type="button" class="row-more-button" aria-haspopup="menu" :aria-expanded="openActionMenu === target.id" :aria-label="t('layout.moreActions')" :title="t('layout.moreActions')" @click.stop="toggleActionMenu(target, $event)">···</button></div></td></tr></tbody></table></div>
            <div v-if="actionMenuTarget" class="row-action-menu" role="menu" :aria-label="t('layout.moreActions')" :style="actionMenuStyle"><button type="button" role="menuitem" @click="actionMenuTarget && openNote(actionMenuTarget)">{{ t('text.b778e307964f') }}</button><button v-if="me.is_admin" type="button" role="menuitem" :disabled="!!busy" @click="actionMenuTarget && duplicateTarget(actionMenuTarget)">{{ t('target.duplicate') }}</button><button v-if="me.is_admin" type="button" role="menuitem" class="danger-text" :disabled="!!busy" @click="actionMenuTarget && askDelete(actionMenuTarget)">{{ t('text.2f9daa828907') }}</button></div>
            <p v-if="targetList.error" class="error" role="alert">{{ display(targetList.error) }} <button @click="targetList.retry">{{ t('text.b8784c8dd563') }}</button></p>
            <Pagination :label="t('text.ded17f7f73fb')" v-bind="targetList" @change="targetList.change($event, targetScroll)" />
          </section>
        </template>
      </main>
      </div>
    </div>

    <button
      v-if="me.is_admin && tab !== 'ai' && tab !== 'apikeys' && !terminal && !isMobileDevice && !aiFloatingOpen"
      type="button"
      class="ai-floating-fab"
      :aria-label="t('ai.floatingOpen')"
      :title="t('ai.floatingOpen')"
      @click="openAIFloating"
    >
      <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><rect x="4" y="8" width="16" height="12" rx="3"/><path d="M12 4v4"/><circle cx="12" cy="3" r="1"/><circle cx="9.5" cy="14" r="1" fill="currentColor" stroke="none"/><circle cx="14.5" cy="14" r="1" fill="currentColor" stroke="none"/></svg>
      <span>{{ t('ai.floatingButtonShort') }}</span>
    </button>
    <button
      v-if="isMobileDevice && mobileForceDesktop && !terminal && !detached"
      type="button"
      class="ai-floating-fab mobile-return-fab"
      :aria-label="t('mobile.returnMobile')"
      :title="t('mobile.returnMobile')"
      @click="returnToMobileShell"
    >
      <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><rect x="6" y="2" width="12" height="20" rx="2"/><path d="M12 18h.01"/></svg>
      <span>{{ t('mobile.returnMobile') }}</span>
    </button>

    <TerminalQuickActions v-if="me.is_admin" ref="shortcutManager" manager-only target-id="" target-name="" :connected="false" :has-terminal="false" :can-manage="true" />
    <dialog v-if="me.is_admin" ref="globalDialog" class="global-ip-dialog" aria-labelledby="global-ip-heading">
      <div class="dialog-heading"><h2 id="global-ip-heading">{{ t('text.e57488851025') }}</h2><button class="close-button" :aria-label="t('text.6709e98b7aab')" @click="globalDialog?.close()">×</button></div>
      <div class="global-ip-body">
          <form class="dialog-content" @submit.prevent="saveGlobalIP">
            <p class="hint">{{ t('text.58429b59b235') }}</p>
            <div class="current-source-action"><span>{{ t('text.91e6675ea982') }} <code>{{ display(me.source_ip || t('text.b336a174cd1f')) }}</code></span><button type="button" :disabled="!!busy || !me.source_ip" @click="globalIP = me.source_ip; globalIPInput?.focus()">{{ t('text.58b758bcad15') }}</button></div>
            <div class="form-grid"><label>{{ t('text.4bf0843a4518') }}<input ref="globalIPInput" v-model="globalIP" required :placeholder="t('text.a6cb15d84a5d')" /></label><label>{{ t('text.ea5c831b9781') }}<input v-model="globalExpiry" type="datetime-local" required :min="localTime(globalNow + 60000)" :max="localTime(globalNow + 30 * 86400000)" /></label></div>
            <p class="hint">{{ t('text.2ec9a379c910') }}</p>
            <p v-if="globalError" class="error" role="alert">{{ display(globalError) }}</p>
            <p v-if="globalNotice" class="notice" role="status">{{ display(globalNotice) }}</p>
            <button class="primary" :disabled="!!busy">{{ t('text.b3e23c7b94c0') }}</button>
          </form>
          <p v-if="globalList.loading" class="hint global-ip-loading" role="status">{{ t('text.2d978c09b169') }}</p>
          <div ref="globalScroll" class="table-scroll"><table><thead><tr><th>{{ t('text.4bf0843a4518') }}</th><th>{{ t('text.a8e5f1716600') }}</th><th>{{ t('text.6320b4a8722a') }}</th><th>{{ t('text.ed31fbb483ee') }}</th></tr></thead><tbody><tr v-for="item in globalIPs" :key="item.ip"><td><code>{{ display(item.ip) }}</code></td><td>{{ display(formatDate(item.expires_at)) }}</td><td>{{ display(new Date(item.expires_at).getTime() > globalNow ? t('text.11afd2a53439') : t('text.2fe0e3339ac4')) }}</td><td><div class="row-actions"><button :disabled="!!busy" @click="renewGlobalIP(item.ip)">{{ t('text.4d28f8979a02') }}</button><button class="danger-text" :disabled="!!busy" @click="deleteGlobalIP(item.ip)">{{ t('text.2f9daa828907') }}</button></div></td></tr></tbody></table></div>
          <div v-if="globalList.loaded && !globalList.loading && !globalList.error && globalIPs.length === 0" class="empty-state">{{ t('text.d3eb82ac4cac') }}</div>
        <p v-if="globalList.error" class="error" role="alert">{{ display(globalList.error) }} <button @click="globalList.retry">{{ t('text.b8784c8dd563') }}</button></p><Pagination :label="t('text.f501a739b7ec')" v-bind="globalList" @change="globalList.change($event, globalScroll)" />
      </div>
      <div class="dialog-footer"><button :disabled="globalList.loading || !!busy" @click="globalList.load()">{{ t('text.42cd98937e2d') }}</button><button @click="globalDialog?.close()">{{ t('text.3fd47edce45b') }}</button></div>
    </dialog>

    <dialog v-if="me.is_admin" ref="backupDialog" class="small-dialog" :aria-label="t('feature.backup')" @close="backupPanel?.clear()">
<div class="dialog-heading"><h2>{{ t('feature.backup') }}</h2><button class="close-button" :aria-label="t('feature.close')" @click="backupDialog?.close()">×</button></div>
<div class="dialog-content"><BackupPanel ref="backupPanel" /></div>
</dialog>
    <TargetEditor v-if="me.is_admin" ref="editor" :tags="availableTags" :targets="targetOptions" :tunnels="tunnelOptions" :source-i-p="me.source_ip" @saved="savedTarget" @delete="askDelete" />

    <RelayEndpointSettings v-if="me.is_admin" ref="relayEndpointSettings" :ssh-port="me.ssh_port" @saved="refreshRelayEntries" />
    <AISettingsDialog v-if="me.is_admin" ref="aiSettings" />
    <div v-if="copyNotice" class="copy-toast" :class="{ 'toast-warn': copyNoticeWarn }" :role="copyNoticeWarn ? 'alert' : 'status'"><span aria-hidden="true">{{ copyNoticeWarn ? '!' : '✓' }}</span>{{ display(copyNotice) }}<button :aria-label="t('text.cebbe5163fcd')" @click="copyNotice = ''; copyNoticeWarn = false">×</button></div>
    <NoteDialog ref="noteDialog" @open-terminal="openTerminal" @updated="onNoteUpdated" />
    <RelayCredentials @copied="showCopyNotice" ref="connectionDialog" :can-edit="me.is_admin" @selection="selectConnection" @edit="editRelayCredentials" />


    <dialog v-if="native && me.is_admin" ref="desktopDialog" class="small-dialog" @close="currentAdmin = ''; newAdmin = ''">
      <div class="dialog-heading"><h2>{{ t('text.108498328f97') }}</h2><button class="close-button" :aria-label="t('text.dba0ba2ff38e')" @click="desktopDialog?.close()">×</button></div>
      <div class="dialog-content">
        <p class="hint">{{ t('text.5f76b2bf82dd') }} {{ display(desktopInfo?.version) }} {{ t('text.5873159750ac') }}{{ display(desktopInfo?.data_dir) }}</p>
        <p>{{ t('text.62b258813eae') }}{{ display(desktopInfo?.listen || t('text.e6fc5eb8c3b8')) }} {{ t('text.660145f0a98c') }} {{ display(desktopInfo?.active) }}</p>
        <form @submit.prevent="saveDesktopSettings">
          <label class="checkbox-label"><input v-model="desktopSettings.external" type="checkbox" />{{ t('text.094c6ed0493b') }}</label>
          <label>{{ t('text.f9e17bfdd423') }}<input v-model.number="desktopSettings.port" type="number" min="1" max="65535" required /></label>
          <label>{{ t('text.af3bff01ccad') }}<input v-model="desktopSettings.connect_host" required :placeholder="t('text.aa6b24f0b783')" /></label>
          <p class="hint">{{ t('text.a7d58b2bf928') }}</p>
          <button class="primary" :disabled="!!busy">{{ t('text.f4d8d1fb0cb8') }}</button>
        </form>
        <h3>{{ t('text.57e1d2c6d23c') }}</h3>
        <form @submit.prevent="resetAdmin"><label>{{ t('text.6c047bb95093') }}<input v-model="currentAdmin" type="password" autocomplete="current-password" required /></label><label>{{ t('text.f1bf74cddc8f') }}<input v-model="newAdmin" type="password" autocomplete="new-password" minlength="12" maxlength="72" required /></label><button>{{ t('text.d9e4750fbbee') }}</button></form>
        <p v-if="desktopError" class="error" role="alert">{{ display(desktopError) }}</p>
      </div>
    </dialog>

    <dialog ref="deleteDialog" class="small-dialog" @close="pendingDelete = null; deleteError = ''"><div class="dialog-heading"><h2>{{ t('text.92e11347ed70') }}</h2></div><div class="dialog-content"><p>{{ t('text.9fad3beb4471') }}{{ display(pendingDelete?.name) }}{{ t('text.18f62bfaba71') }}</p><p v-if="deleteError" class="error" role="alert">{{ display(deleteError) }}</p></div><div class="dialog-footer"><button @click="deleteDialog?.close()">{{ t('text.2cd0f3be8738') }}</button><button class="danger" :disabled="!!busy" @click="remove">{{ t('text.a3ea3c17b401') }}</button></div></dialog>
  </div>
  <MachinePage v-if="me && terminal" ref="machinePage" :key="terminal.id" :target="terminal" :jump-target-name="jumpTargetLabel(terminal.jump_target_id)" :tunnel-name="tunnelLabel(terminal.tunnel_id)" :tunnel-online="tunnelOptionByID(terminal.tunnel_id)?.online" :tunnel-option="tunnelOptionByID(terminal.tunnel_id)" :user-key="me.id || me.username" :detached="detached" :mobile="mobileMachineMode" :selection="params.get('connection') || ''" :can-manage="me.is_admin" @close="terminal = null" @edit="editFromMachine" @tunnel-updated="refreshTunnelOptions" />
  <ProgramUpdate v-if="!detached && (loading || !me || vault.locked)" :enabled="!!native || !!me" />
  <ServerSwitchDialog
    v-if="native"
    ref="serverSwitchDialog"
    :desktop-info="desktopInfo || undefined"
    :recent-servers="recentServers"
    @use-local="switchToLocalFromWorkspace"
    @use-remote="switchToRemoteFromWorkspace"
    @remove-recent="removeRecentServerEntry"
  />
  <dialog v-if="native" ref="quitDialog" class="small-dialog" @cancel="native.CancelQuit()" @close="native.CancelQuit()">
    <div class="dialog-heading"><h2>{{ t('text.3f2097b8e990') }}</h2></div>
    <div class="dialog-content">{{ t('text.3e9f77854cb0') }}</div>
    <div class="dialog-footer"><button @click="quitDialog?.close()">{{ t('text.2cd0f3be8738') }}</button><button class="danger" @click="native.ConfirmQuit()">{{ t('text.b0d269c8707c') }}</button></div>
  </dialog>
  <ConfirmHost />
</template>
