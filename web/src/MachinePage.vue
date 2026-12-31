<script setup lang="ts">
import { msg, t, display, locale } from './i18n'
import LanguageSwitcher from './LanguageSwitcher.vue'
import { machineConnectionKey } from './machine-connection'
import { provide } from 'vue'
import { connectionErrorsKey } from './connection-errors'
import ChevronIcon from './ChevronIcon.vue'
import { machineWindowTitle, openMachineWindow, openTargetVNCWindow, openTunnelVNCWindow } from './open-machine-window'
import { setPageTitle } from './page-title'
import { theme, changeTheme } from './theme'
import { randomID } from './random-id'
import { ref, computed, nextTick, onMounted, onBeforeUnmount, watch } from 'vue'
import type { Target } from './api'
import type { TerminalConnectionInfo } from './terminal-transport'
import TerminalPanel from './TerminalPanel.vue'
import TerminalQuickActions from './TerminalQuickActions.vue'
import VncPanel from './VncPanel.vue'
import FileWorkspace from './FileWorkspace.vue'
import MachineInfo from './MachineInfo.vue'
import MachineAIPanel from './MachineAIPanel.vue'
import ConnectionInfo from './ConnectionInfo.vue'
import DecisionDialog from './DecisionDialog.vue'
import { useDecision } from './decision'
import './machine.css'
import MappingWorkspace from './MappingWorkspace.vue'
import TunnelQuickManageDialog from './TunnelQuickManageDialog.vue'
import { canShowTargetVNC, isTunnelVNCAvailable, type TunnelOption } from './tunnels'
const mappings = ref<InstanceType<typeof MappingWorkspace>>()
const tunnelManage = ref<InstanceType<typeof TunnelQuickManageDialog>>()
const props = defineProps<{ target: Target; jumpTargetName?: string; tunnelName?: string; tunnelOnline?: boolean; tunnelOption?: TunnelOption; userKey: string; selection?: string; detached?: boolean; mobile?: boolean; canManage?: boolean }>()
const isMobile = computed(() => Boolean(props.mobile))
type MobilePane = 'terminal' | 'files' | 'editor' | 'right'
const mobilePane = ref<MobilePane>('editor')
const mobileInput = ref<HTMLTextAreaElement>()
const mobileInputText = ref('')
const mobilePasteHint = ref('')
function selectMobilePane(pane: MobilePane) {
  mobilePane.value = pane
  if (pane === 'editor') {
    centerMode.value = 'workspace'
  } else if (pane === 'terminal') {
    if (!sessions.value.length && props.target.enabled) {
      addTerminal()
    } else if (sessions.value.length) {
      centerMode.value = 'terminal'
    }
  }
}
const connectionTarget = computed(() => {
 const selection = props.selection
 const relay = props.target.relays?.find(item => selection ? item.id === selection : item.enabled)
 const loginID = selection?.startsWith('server:') ? selection.slice(7) : relay?.login_id
 const login = props.target.logins?.find(item => item.id === loginID)
 return login ? { ...props.target, user: login.user, auth_type: login.auth_type, relay_user: relay?.username || props.target.relay_user } : props.target
})
const selectedUser = computed(() => connectionTarget.value.user)
watch([() => props.target.name, locale], ([name]) => { setPageTitle(machineWindowTitle(name)) }, { immediate: true })


const emit = defineEmits<{ close: []; edit: []; tunnelUpdated: [] }>()
const { decision, finish, ask } = useDecision()
const { decision: connectionError, finish: dismissConnectionError, ask: showConnectionError } = useDecision()
const failedSources = new Set<string>()
provide(connectionErrorsKey, {
  report(source, message) {
    if (failedSources.has(source)) return
    failedSources.add(source)
    if (!connectionError.value) void showConnectionError({ title: msg('text.89c4766afc85'), message, choices: [msg('text.de32e20193ad')] })
  },
  recover(source) { failedSources.delete(source) },
})

const files = ref<InstanceType<typeof FileWorkspace>>()
const connectionInfo = ref<InstanceType<typeof ConnectionInfo>>()
const centerMode = ref<'workspace' | 'terminal' | 'vnc'>('workspace')
const vncMounted = ref(false)
const vncConnected = ref(false)
const vncStatus = ref('')
const effectiveVNCEnabled = computed(() => canShowTargetVNC(props.target, props.tunnelOption))
function openDesktopMode() {
  if (!effectiveVNCEnabled.value) return
  vncMounted.value = true
  centerMode.value = 'vnc'
  if (isMobile.value) mobilePane.value = 'terminal'
}
const canOpenVNC = computed(() =>
  Boolean(effectiveVNCEnabled.value || (props.target.os_type === 'windows' && props.target.tunnel_id && props.canManage && isTunnelVNCAvailable(props.tunnelOption))),
)
async function popoutVNC() {
  if (!canOpenVNC.value) return
  try {
    if (effectiveVNCEnabled.value) {
      await openTargetVNCWindow(props.target.id, props.selection || '')
    } else if (props.target.tunnel_id) {
      await openTunnelVNCWindow(props.target.tunnel_id)
    }
  } catch (error) {
    void showConnectionError({
      title: msg('text.89c4766afc85'),
      message: error instanceof Error ? error.message : msg('text.98adbd7e940e'),
      choices: [msg('text.de32e20193ad')],
    })
  }
}
watch(effectiveVNCEnabled, (enabled) => {
  if (!enabled && centerMode.value === 'vnc') {
    centerMode.value = sessions.value.length ? 'terminal' : 'workspace'
  }
})
const dirty = ref(0),
  transferring = ref(false),
  leaving = ref(false)

const treeWidthKey = 'ssh-gateway:tree-width'
const treeWidth = ref(260)
try { const cookie = document.cookie.split('; ').find(value => value.startsWith('ssh-gateway-tree-width='))?.split('=')[1]; const saved = Number(cookie || localStorage.getItem(treeWidthKey)); if (Number.isFinite(saved) && saved >= 180) treeWidth.value = Math.min(520, saved) } catch {}
function setTreeWidth(value: number) {
  treeWidth.value = Math.max(180, Math.min(520, window.innerWidth - 360, value))
  try { localStorage.setItem(treeWidthKey, String(treeWidth.value)) } catch {}
  // Desktop workspace ports change between launches; the layout cookie also survives that change.
  document.cookie = `ssh-gateway-tree-width=${treeWidth.value}; Path=/; Max-Age=31536000; SameSite=Strict`
  window.dispatchEvent(new Event('resize'))
}
let stopTreeDrag: (() => void) | undefined
function dragTree(event: PointerEvent) {
  if (event.button !== 0) return
  const handle = event.currentTarget as HTMLElement
  handle.setPointerCapture(event.pointerId)
  const start = event.clientX, width = treeWidth.value
  const move = (next: PointerEvent) => setTreeWidth(width + next.clientX - start)
  stopTreeDrag?.()
  stopTreeDrag = () => { handle.removeEventListener('pointermove', move); handle.removeEventListener('pointerup', stopTreeDrag!); handle.removeEventListener('pointercancel', stopTreeDrag!) }
  handle.addEventListener('pointermove', move)
  handle.addEventListener('pointerup', stopTreeDrag, { once: true })
  handle.addEventListener('pointercancel', stopTreeDrag, { once: true })
}
type RightLayoutState = { open?: boolean; tab?: 'info' | 'ai'; width?: number; treeOpen?: boolean }
const rightLayoutCookieName = 'ssh-gateway-right-layouts'
const rightLayoutKey = (id: string) => `ssh-gateway:right-layout:${id}`
const showTree = ref(false)
const showInfo = ref(window.innerWidth >= 900)
const rightTab = ref<'info' | 'ai'>('ai')
const computeRightMaxWidth = () => Math.max(320, Math.floor((window.innerWidth * 2) / 3))
const computeDefaultRightWidth = () => Math.max(280, Math.min(computeRightMaxWidth(), Math.round(window.innerWidth / 2)))
const rightMaxWidth = ref(computeRightMaxWidth())
const rightWidth = ref(computeDefaultRightWidth())

function readRightLayoutCookieMap(): Record<string, RightLayoutState> {
  try {
    const raw = document.cookie
      .split('; ')
      .find(value => value.startsWith(`${rightLayoutCookieName}=`))
      ?.slice(rightLayoutCookieName.length + 1)
    if (!raw) return {}
    const parsed = JSON.parse(decodeURIComponent(raw))
    if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
      return parsed as Record<string, RightLayoutState>
    }
  } catch {}
  return {}
}

function readMachineRightLayout(id: string): RightLayoutState {
  if (!id) return {}
  const fromCookie = readRightLayoutCookieMap()[id]
  if (fromCookie && typeof fromCookie === 'object' && !Array.isArray(fromCookie)) {
    return fromCookie
  }
  try {
    const raw = localStorage.getItem(rightLayoutKey(id))
    if (raw) {
      const parsed = JSON.parse(raw)
      if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
        return parsed as RightLayoutState
      }
    }
  } catch {}
  return {}
}

function writeMachineRightLayout(id: string, patch: RightLayoutState) {
  if (!id) return
  const next: RightLayoutState = { ...readMachineRightLayout(id), ...patch }
  try {
    localStorage.setItem(rightLayoutKey(id), JSON.stringify(next))
  } catch {}
  try {
    const map = readRightLayoutCookieMap()
    delete map[id]
    map[id] = next
    const keys = Object.keys(map)
    while (keys.length > 20) {
      const oldest = keys.shift()
      if (oldest) delete map[oldest]
    }
    document.cookie = `${rightLayoutCookieName}=${encodeURIComponent(JSON.stringify(map))}; Path=/; Max-Age=31536000; SameSite=Strict`
  } catch {}
}

function applyMachineRightLayout(id: string) {
  const maxWidth = computeRightMaxWidth()
  rightMaxWidth.value = maxWidth
  const saved = readMachineRightLayout(id)
  showTree.value = typeof saved.treeOpen === 'boolean' ? saved.treeOpen : false
  showInfo.value = typeof saved.open === 'boolean' ? saved.open : window.innerWidth >= 900
  rightTab.value = saved.tab === 'ai' || saved.tab === 'info' ? saved.tab : 'ai'
  const savedWidth = Number(saved.width)
  rightWidth.value =
    Number.isFinite(savedWidth) && savedWidth >= 280
      ? Math.min(maxWidth, Math.round(savedWidth))
      : computeDefaultRightWidth()
}

watch(() => props.target.id, id => applyMachineRightLayout(id), { immediate: true })

function setTreeOpen(open: boolean) {
  showTree.value = open
  writeMachineRightLayout(props.target.id, { treeOpen: open })
  window.dispatchEvent(new Event('resize'))
}
function setRightOpen(open: boolean) {
  showInfo.value = open
  writeMachineRightLayout(props.target.id, { open })
  window.dispatchEvent(new Event('resize'))
}
function setRightTab(tab: 'info' | 'ai') {
  rightTab.value = tab
  writeMachineRightLayout(props.target.id, { tab })
}
function setRightWidth(value: number) {
  const maxWidth = computeRightMaxWidth()
  rightMaxWidth.value = maxWidth
  rightWidth.value = Math.max(280, Math.min(maxWidth, Math.round(value)))
  writeMachineRightLayout(props.target.id, { width: rightWidth.value })
  window.dispatchEvent(new Event('resize'))
}
let stopRightDrag: (() => void) | undefined
function dragRight(event: PointerEvent) {
  if (event.button !== 0) return
  const handle = event.currentTarget as HTMLElement
  handle.setPointerCapture(event.pointerId)
  const start = event.clientX
  const width = rightWidth.value
  const move = (next: PointerEvent) => setRightWidth(width + (start - next.clientX))
  stopRightDrag?.()
  stopRightDrag = () => {
    handle.removeEventListener('pointermove', move)
    handle.removeEventListener('pointerup', stopRightDrag!)
    handle.removeEventListener('pointercancel', stopRightDrag!)
  }
  handle.addEventListener('pointermove', move)
  handle.addEventListener('pointerup', stopRightDrag, { once: true })
  handle.addEventListener('pointercancel', stopRightDrag, { once: true })
}
const aiPanel = ref<InstanceType<typeof MachineAIPanel>>()
function toggleAI() {
  if (showInfo.value && rightTab.value === 'ai') {
    setRightOpen(false)
    return
  }
  setRightTab('ai')
  setRightOpen(true)
}
function toggleInfoPanel() {
  if (showInfo.value && rightTab.value === 'info') {
    setRightOpen(false)
    return
  }
  setRightTab('info')
  setRightOpen(true)
}
function handleDashboardSend(prompt: string) {
  if (!prompt.trim()) return
  setRightTab('ai')
  setRightOpen(true)
  if (isMobile.value) mobilePane.value = 'right'
  void nextTick(() => {
    void aiPanel.value?.submitPrompt(prompt)
  })
}
function openEditorPane() {
  centerMode.value = 'workspace'
  if (isMobile.value) {
    mobilePane.value = 'editor'
  }
}
function openTreePane() {
  if (isMobile.value) {
    mobilePane.value = 'files'
    return
  }
  if (!showTree.value) {
    setTreeOpen(true)
  }
}
type TerminalSession = {
  id: string
  name: string
  status: string
  connected: boolean
  initialDirectory?: string
  connection?: TerminalConnectionInfo
}
const sessions = ref<TerminalSession[]>([]),
  activeID = ref(''),
  quickActionsOpen = ref(false)
type TerminalRestoreState = { active: boolean }
const terminalRestoreKey = computed(() =>
  `ssh-gateway:terminal-restore:${JSON.stringify([props.userKey, props.target.id, props.selection || ''])}`,
)
let terminalRestoreReady = false
function readTerminalRestoreState(): TerminalRestoreState | null {
  try {
    const raw = sessionStorage.getItem(terminalRestoreKey.value)
    if (!raw) return null
    const parsed = JSON.parse(raw)
    if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
      return { active: parsed.active !== false }
    }
  } catch {}
  return null
}
function syncTerminalRestoreState() {
  if (!terminalRestoreReady) return
  try {
    if (sessions.value.length > 0) {
      const state: TerminalRestoreState = { active: centerMode.value === 'terminal' }
      sessionStorage.setItem(terminalRestoreKey.value, JSON.stringify(state))
    } else {
      sessionStorage.removeItem(terminalRestoreKey.value)
    }
  } catch {}
}
function clearTerminalRestoreState() {
  try {
    sessionStorage.removeItem(terminalRestoreKey.value)
  } catch {}
}
watch([() => sessions.value.length, centerMode], () => {
  syncTerminalRestoreState()
})
const terminalRefs = new Map<string, InstanceType<typeof TerminalPanel>>()
const pendingTerminalCommands = new Map<string, string>()
const currentConnection = computed(() => {
  const act = sessions.value.find(s => s.id === activeID.value)
  return act?.connection || sessions.value.find(s => s.connected)?.connection
})
function setTerminalRef(id: string, instance: unknown) {
  if (instance)
    terminalRefs.set(id, instance as InstanceType<typeof TerminalPanel>)
  else terminalRefs.delete(id)
}
let serial = 0
const active = computed(() =>
  sessions.value.find((s) => s.id === activeID.value),
)
const connectedSession = computed(() =>
  (active.value?.connected ? active.value : undefined) ||
  sessions.value.find((s) => s.connected),
)
provide(machineConnectionKey, computed(() => connectedSession.value?.connection?.shared_id || ''))
function addTerminal(initialDirectory?: string, options?: { activate?: boolean }): string {
  if (!props.target.enabled) return ''
  const id = randomID()
  sessions.value.push({
    id,
    name: msg('text.4ca917e64e35', [++serial]),
    initialDirectory,
    status: msg('text.8be0ea36a9bb'),
    connected: false,
  })
  activeID.value = id
  if (options?.activate !== false) {
    centerMode.value = 'terminal'
    if (isMobile.value) mobilePane.value = 'terminal'
  }
  return id
}
function selectTerminalTab(id: string) {
  activeID.value = id
  centerMode.value = 'terminal'
  if (isMobile.value) mobilePane.value = 'terminal'
}
function handleTerminalStatus(session: TerminalSession, status: string, connected: boolean) {
  session.status = status
  session.connected = connected
  if (connected) {
    const queued = pendingTerminalCommands.get(session.id)
    if (queued) {
      pendingTerminalCommands.delete(session.id)
      void nextTick(() => {
        terminalRefs.get(session.id)?.fillCommand(queued)
      })
    }
  }
}
function directoryTerminal(path: string, newTerminal: boolean) {
  if (isMobile.value) mobilePane.value = 'terminal'
  if (newTerminal || !sessions.value.length) {
    addTerminal(path)
    return
  }
  centerMode.value = 'terminal'
  if (active.value?.connected) terminalRefs.get(activeID.value)?.enterDirectory(path)
}
function fillTerminalCommand(command: string) {
  if (!sessions.value.length) {
    const id = addTerminal()
    if (id) pendingTerminalCommands.set(id, command)
    return
  }
  centerMode.value = 'terminal'
  if (isMobile.value) mobilePane.value = 'terminal'
  const targetId = activeID.value || sessions.value[0]?.id || ''
  activeID.value = targetId
  const sess = sessions.value.find(s => s.id === targetId)
  if (sess?.connected) {
    void nextTick(() => {
      terminalRefs.get(targetId)?.fillCommand(command)
    })
  } else if (targetId) {
    pendingTerminalCommands.set(targetId, command)
  }
}
function closeTerminal(id: string) {
  const index = sessions.value.findIndex((s) => s.id === id)
  pendingTerminalCommands.delete(id)
  sessions.value = sessions.value.filter((s) => s.id !== id)
  if (activeID.value === id)
    activeID.value =
      sessions.value[Math.min(index, sessions.value.length - 1)]?.id || ''
  if (!sessions.value.length && centerMode.value === 'terminal') {
    centerMode.value = 'workspace'
    if (isMobile.value && mobilePane.value === 'terminal') {
      mobilePane.value = 'editor'
    }
  }
}
const termTabMenu = ref<{ id: string; x: number; y: number } | null>(null)
function openTerminalTabMenu(event: MouseEvent, session: TerminalSession) {
  const menuWidth = 176
  const menuHeight = 118
  const x = Math.max(8, Math.min(event.clientX, window.innerWidth - menuWidth - 8))
  const y = Math.max(8, Math.min(event.clientY, window.innerHeight - menuHeight - 8))
  termTabMenu.value = { id: session.id, x, y }
}
function closeTerminalTabMenu() {
  termTabMenu.value = null
}
function closeOtherTerminals(keepId: string) {
  for (const s of sessions.value) {
    if (s.id !== keepId) pendingTerminalCommands.delete(s.id)
  }
  sessions.value = sessions.value.filter((s) => s.id === keepId)
  activeID.value = keepId
  closeTerminalTabMenu()
}
function closeAllTerminals() {
  pendingTerminalCommands.clear()
  sessions.value = []
  activeID.value = ''
  if (centerMode.value === 'terminal') {
    centerMode.value = 'workspace'
    if (isMobile.value && mobilePane.value === 'terminal') {
      mobilePane.value = 'editor'
    }
  }
  closeTerminalTabMenu()
}
function handleGlobalTermMenuClose(event: KeyboardEvent) {
  if (event.key === 'Escape' && termTabMenu.value) {
    closeTerminalTabMenu()
  }
}
const pasteDialog = ref<HTMLDialogElement>()
const pasteInput = ref<HTMLTextAreaElement>()
const pasteDraft = ref('')
const pasteHintMode = ref<'http' | 'fallback'>('fallback')
async function openPasteFallbackDialog(mode: 'http' | 'fallback') {
  pasteHintMode.value = mode
  pasteDraft.value = ''
  await nextTick()
  if (pasteDialog.value && !pasteDialog.value.open) pasteDialog.value.showModal()
  pasteInput.value?.focus()
}
function closePasteDialog() {
  pasteDraft.value = ''
  if (pasteDialog.value?.open) pasteDialog.value.close()
  terminalRefs.get(activeID.value)?.focus()
}
function submitPasteDialog() {
  const text = pasteDraft.value
  if (!text || !active.value?.connected) return
  pasteDraft.value = ''
  if (pasteDialog.value?.open) pasteDialog.value.close()
  terminalRefs.get(activeID.value)?.pasteText(text)
}
function sendMobileKey(seq: string) {
  if (!active.value?.connected) return
  terminalRefs.get(activeID.value)?.sendCommand(seq)
}
function sendMobileInput(withEnter = false) {
  if (!active.value?.connected) return
  const text = mobileInputText.value
  if (text) {
    mobileInputText.value = ''
    mobilePasteHint.value = ''
    terminalRefs.get(activeID.value)?.pasteText(text)
    if (withEnter) terminalRefs.get(activeID.value)?.sendCommand('\r')
    return
  }
  if (withEnter) terminalRefs.get(activeID.value)?.sendCommand('\r')
}
async function focusMobilePasteBox(mode: 'http' | 'fallback') {
  mobilePane.value = 'terminal'
  mobilePasteHint.value = msg(mode === 'http' ? 'machine.mobilePasteHintHttp' : 'machine.mobilePasteHintFallback')
  await nextTick()
  mobileInput.value?.focus()
}
async function requestTerminalPaste() {
  if (!active.value?.connected) return
  const canReadClipboard =
    typeof window !== 'undefined' &&
    window.isSecureContext &&
    typeof navigator !== 'undefined' &&
    typeof navigator.clipboard?.readText === 'function'
  if (canReadClipboard) {
    try {
      // Invoke readText synchronously within the click handler for iOS Safari user-gesture rules.
      const text = await navigator.clipboard.readText()
      if (text) {
        mobilePasteHint.value = ''
        terminalRefs.get(activeID.value)?.pasteText(text)
        return
      }
    } catch {
      // Permission denied, user dismissed the iOS Paste callout, or API unavailable.
    }
    if (isMobile.value) {
      await focusMobilePasteBox('fallback')
      return
    }
    await openPasteFallbackDialog('fallback')
    return
  }
  if (isMobile.value) {
    await focusMobilePasteBox('http')
    return
  }
  await openPasteFallbackDialog('http')
}
const windowError = ref('')
async function openWindow() {
  windowError.value = ''
  try {
    await openMachineWindow(props.target.id, props.selection)
  } catch (error) {
    windowError.value =
      error instanceof Error ? error.message : msg('text.9e12a8aeec49')
  }
}
function refreshPage() {
  window.location.reload()
}
async function leave(edit = false) {
  if (leaving.value) return false
  leaving.value = true
  try {
    if (
      dirty.value ||
      transferring.value ||
      sessions.value.some((s) => s.connected || s.status === msg('text.8be0ea36a9bb'))
    ) {
      const result = await ask({
        title: msg('text.2296dd9d1046'),
        message: [
          dirty.value ? msg('text.67bd2092d3e1', [dirty.value]) : '',
          transferring.value ? msg('text.40b21fbbe010') : '',
          msg('text.16cc42f77eea'),
        ]
          .filter(Boolean)
          .join('\n'),
        choices: dirty.value ? [msg('text.d5f83d4ab7e1'), msg('text.ccb06b8a183b')] : [msg('text.de37806110a4')],
      })
      if (result.choice < 0) return false
      if (dirty.value && result.choice === 0 && !(await files.value?.saveAll()))
        return false
    }
    clearTerminalRestoreState()
    if (edit) emit('edit')
    else emit('close')
    return true
  } finally {
    leaving.value = false
  }
}
function beforeUnload(event: BeforeUnloadEvent) {
  if (
    dirty.value ||
    transferring.value ||
    sessions.value.some((s) => s.connected)
  ) {
    event.preventDefault()
    event.returnValue = ''
  }
}
function resize() {
  rightMaxWidth.value = computeRightMaxWidth()
  if (rightWidth.value > rightMaxWidth.value) {
    rightWidth.value = rightMaxWidth.value
  }
  if (window.innerWidth < 900) showTree.value = false
  if (window.innerWidth < 1200) showInfo.value = false
}
onMounted(() => {
  const restoreState = readTerminalRestoreState()
  if (restoreState && !sessions.value.length && props.target.enabled) {
    addTerminal(undefined, { activate: restoreState.active })
  }
  terminalRestoreReady = true
  syncTerminalRestoreState()
  window.addEventListener('beforeunload', beforeUnload)
  window.addEventListener('resize', resize)
  window.addEventListener('click', closeTerminalTabMenu)
  window.addEventListener('keydown', handleGlobalTermMenuClose)
})
onBeforeUnmount(() => {
  finish(-1)
  stopTreeDrag?.()
  stopRightDrag?.()
  window.removeEventListener('beforeunload', beforeUnload)
  window.removeEventListener('resize', resize)
  window.removeEventListener('click', closeTerminalTabMenu)
  window.removeEventListener('keydown', handleGlobalTermMenuClose)
})
async function requestRootPassword() {
  if (!active.value?.connected) return
  const custom = props.target.root_password_mode === 'custom'
  const answer = await ask({
    title: msg('machine.rootPasswordConfirmTitle'),
    message: msg(custom ? 'machine.rootPasswordConfirmCustom' : 'machine.rootPasswordConfirmLogin'),
    choices: [msg('machine.rootPasswordConfirmSubmit')],
  })
  if (answer.choice === 0) terminalRefs.get(activeID.value)?.injectRootPassword()
}
function showTerminalNotice(message: string) {
  void ask({
    title: msg('machine.rootPasswordNoticeTitle'),
    message,
    choices: [msg('text.de32e20193ad')],
  })
}
defineExpose({ leave })
</script>
<template>
  <MappingWorkspace v-if="canManage" ref="mappings" :targets="[target]" />
  <TunnelQuickManageDialog v-if="canManage && target.tunnel_id" ref="tunnelManage" :theme="theme" @updated="emit('tunnelUpdated')" />
  <main class="machine-page" :class="{ 'is-mobile': isMobile }" :data-theme="theme" :aria-label="t('text.791ca16886db')">
    <header class="machine-header">
      <strong :title="display(target.name)">{{ display(target.name) }}</strong
      ><button
        :aria-label="t('text.0bd2c8517649')"
        @click="connectionInfo?.show()"
        class="machine-address"
        :title="display(`${selectedUser}@${target.host}:${target.port}`)"
      >
        <span class="machine-address-text">{{ display(selectedUser) }}@{{
          display(target.host.includes(':') ? '[' + target.host + ']' : target.host)
        }}</span><ChevronIcon /></button>
      <button
        v-if="canOpenVNC"
        type="button"
        class="machine-vnc-btn"
        data-open-vnc-window
        :title="t('vnc.sectionTitle')"
        @click="popoutVNC"
      >{{ t('vnc.openWindowButton') }}</button>
      <button
        v-if="canManage && target.tunnel_id"
        type="button"
        class="machine-diagnostic-btn"
        data-open-tunnel-manage
        :title="t('tunnel.manageTitle')"
        @click="tunnelManage?.show(target.tunnel_id)"
      >{{ target.os_type === 'windows' ? t('tunnel.manageButtonWin') : t('tunnel.manageButton') }}</button>
      <div class="grow" />
      <nav>
        <button
          class="sidebar-toggle"
          :aria-pressed="showTree"
          :title="t('text.4bb57cf05bdc')"
          :aria-label="t('text.4bb57cf05bdc')"
          @click="setTreeOpen(!showTree)"
        >
          <svg class="machine-icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M3 7a2 2 0 0 1 2-2h4.2l2 2H19a2 2 0 0 1 2 2v9a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2Z" /></svg></button
        ><button
          class="ai-toggle-button"
          :aria-pressed="showInfo && rightTab === 'ai'"
          :title="t('ai.toggleButton')"
          @click="toggleAI"
        >{{ t('ai.toggleShort') }}</button
        ><button
          class="sidebar-toggle info-toggle-button"
          :aria-pressed="showInfo && rightTab === 'info'"
          :aria-label="t('text.d6cef07740ed')"
          :title="t('text.d6cef07740ed')"
          @click="toggleInfoPanel"
        >
          <svg class="machine-icon" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><circle cx="8" cy="8" r="6" /><path d="M8 7.5v3.2" /><circle cx="8" cy="5.2" r="0.6" fill="currentColor" stroke="none" /></svg></button>
        <div class="language-theme-controls">
        <button
          :aria-label="t('text.7a1604323e8b')"
          :title="display(theme === 'light' ? t('text.e75058317e93') : t('text.1818ec7cb982'))"
          @click="changeTheme"
        >
          <svg v-if="theme === 'light'" class="machine-icon" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M13 9.7A5.4 5.4 0 0 1 6.3 3a5.4 5.4 0 1 0 6.7 6.7Z" /></svg><svg v-else class="machine-icon" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><circle cx="8" cy="8" r="3" /><path d="M8 1.8v1.4M8 12.8v1.4M1.8 8h1.4M12.8 8h1.4M3.6 3.6l1 1M11.4 11.4l1 1M12.4 3.6l-1 1M4.6 11.4l-1 1" /></svg><span> {{ display(theme === 'light' ? t('machine.themeDark') : t('machine.themeLight')) }}</span>
        </button>
        <LanguageSwitcher />
        <button
          :aria-label="t('machine.refreshPage')"
          :title="t('machine.refreshPage')"
          @click="refreshPage"
        >
          ↻<span> {{ t('machine.refresh') }}</span>
        </button>
        </div>
        <button
          v-if="!detached"
          :aria-label="t('text.67fb45b6bcaf')"
          :title="t('text.5518ed6840f4')"
          @click="openWindow"
        >
          ↗<span> {{ t('text.9daee40c1a6b') }}</span>
        </button>
        <button
          v-if="!detached"
          :aria-label="t('text.3fd47edce45b')"
          :title="t('text.60b8d5c498d6')"
          :disabled="leaving"
          @click="leave()"
        >
          ×<span> {{ t('text.3fd47edce45b') }}</span>
        </button>
      </nav>
    </header>
    <div v-if="windowError" class="machine-window-error" role="alert">
      {{ display(windowError)
      }}<button :aria-label="t('text.16074c413dc7')" @click="windowError = ''">×</button>
    </div>
    <nav v-if="isMobile" class="machine-mobile-tabs" role="tablist" :aria-label="t('machine.mobileTabsLabel')">
      <button type="button" role="tab" :aria-selected="mobilePane === 'editor'" :class="{ active: mobilePane === 'editor' }" @click="selectMobilePane('editor')">{{ t('machine.mobileTabEditor') }}</button>
      <button type="button" role="tab" :aria-selected="mobilePane === 'terminal'" :class="{ active: mobilePane === 'terminal' }" @click="selectMobilePane('terminal')">{{ t('machine.mobileTabTerminal') }}</button>
      <button type="button" role="tab" :aria-selected="mobilePane === 'files'" :class="{ active: mobilePane === 'files' }" @click="selectMobilePane('files')">{{ t('machine.mobileTabFiles') }}</button>
      <button type="button" role="tab" :aria-selected="mobilePane === 'right'" :class="{ active: mobilePane === 'right' }" @click="selectMobilePane('right')">{{ t('machine.mobileTabRight') }}</button>
    </nav>
    <div
      class="machine-grid"
      :class="[
        { 'hide-tree': !isMobile && !showTree, 'hide-info': !isMobile && !showInfo, 'right-ai-open': (isMobile ? mobilePane === 'right' : showInfo) && rightTab === 'ai' },
        isMobile ? `mobile-pane-${mobilePane}` : '',
      ]"
      :style="{ '--tree-width': `${treeWidth}px`, '--right-width': `${rightWidth}px` }"
    >
      <div v-if="!isMobile && showTree" class="tree-width-handle" role="separator" tabindex="0" aria-orientation="vertical" :aria-label="t('files.resizeDirectory')" :aria-valuenow="treeWidth" :aria-valuemin="180" :aria-valuemax="520" @pointerdown.prevent="dragTree" @keydown.left.prevent="setTreeWidth(treeWidth - 20)" @keydown.right.prevent="setTreeWidth(treeWidth + 20)" />
      <div v-if="!isMobile && showInfo" class="right-width-handle" role="separator" tabindex="0" aria-orientation="vertical" :aria-label="t('ai.resizePanel')" :aria-valuenow="rightWidth" :aria-valuemin="280" :aria-valuemax="rightMaxWidth" @pointerdown.prevent="dragRight" @keydown.left.prevent="setRightWidth(rightWidth + 20)" @keydown.right.prevent="setRightWidth(rightWidth - 20)" />
      <FileWorkspace
        ref="files"
        :target="target"
        :workspace-key="JSON.stringify([userKey, target.id, selection || ''])"
        :theme="theme"
        :show-tree="isMobile ? mobilePane === 'files' : showTree"
        :terminal-connected="!!connectedSession"
        :workspace-active="centerMode === 'workspace'"
        @terminal="directoryTerminal"
        @open-terminal="addTerminal()"
        @open-editor="openEditorPane"
        @open-tree="openTreePane"
        @dashboard-send="handleDashboardSend"
        @dashboard-fill-terminal="fillTerminalCommand($event)"
        @activity="
          (count, progress) => {
            dirty = count
            transferring = progress
          }
        "
      >
        <template #extra-tabs>
          <div
            v-for="session in sessions"
            :key="session.id"
            class="terminal-tab"
            :class="{ active: centerMode === 'terminal' && session.id === activeID }"
            @contextmenu.prevent="openTerminalTabMenu($event, session)"
          >
            <button
              role="tab"
              :aria-selected="centerMode === 'terminal' && session.id === activeID"
              :title="display(session.status)"
              @click="selectTerminalTab(session.id)"
              @auxclick.middle.prevent="closeTerminal(session.id)"
            >
              <i :class="{ online: session.connected }" />{{
                display(session.name)
              }}
            </button>
          </div>
          <button
            type="button"
            class="new-terminal-tab-btn"
            :aria-label="t('text.14ee5380fc86')"
            :title="t('text.14ee5380fc86')"
            :disabled="!target.enabled"
            @click="addTerminal()"
          >
            <span aria-hidden="true">＋</span><span v-if="!sessions.length" class="new-terminal-label">{{ t('text.14ee5380fc86') }}</span>
          </button>
          <div
            v-if="effectiveVNCEnabled"
            class="terminal-tab vnc-mode-tab"
            :class="{ active: centerMode === 'vnc' }"
          >
            <button
              type="button"
              role="tab"
              data-vnc-tab
              :aria-selected="centerMode === 'vnc'"
              :title="display(vncStatus || t('vnc.tabLabel'))"
              @click="openDesktopMode"
            >
              <i :class="{ online: vncConnected }" />{{ t('vnc.tabLabel') }}
            </button>
          </div>
        </template>
        <template #extra-body>
          <div v-show="centerMode !== 'workspace'" class="terminal-area">
            <TerminalPanel
              :selection="selection"
              :ref="(instance) => setTerminalRef(session.id, instance)"
              v-for="session in sessions"
              v-show="centerMode === 'terminal' && session.id === activeID"
              :key="session.id"
              :target="target"
              :active="centerMode === 'terminal' && session.id === activeID && (!isMobile || mobilePane === 'terminal')"
              :initial-directory="session.initialDirectory"
              :theme="theme"
              @connection="session.connection = $event"
              @notice="showTerminalNotice"
              @status="
                (status, connected) => {
                  handleTerminalStatus(session, status, connected)
                }
              "
            />
            <VncPanel
              v-if="vncMounted && effectiveVNCEnabled"
              v-show="centerMode === 'vnc'"
              :target="target"
              :selection="selection"
              :active="centerMode === 'vnc'"
              :theme="theme"
              :show-popout="true"
              @popout="popoutVNC"
              @status="
                (status, connected) => {
                  vncStatus = status
                  vncConnected = connected
                }
              "
            />
            <div v-if="centerMode === 'terminal' && !sessions.length" class="terminal-empty">
              <p>{{ display(target.enabled ? t('text.0c1413f34b4a') : t('text.08e9c5ba2803')) }}</p>
              <button :disabled="!target.enabled" @click="addTerminal()">{{ t('text.14ee5380fc86') }}</button>
            </div>
            <div v-if="isMobile && centerMode === 'terminal' && sessions.length" class="terminal-mobile-bar">
              <div v-if="mobilePasteHint" class="terminal-mobile-hint" role="status">
                <span>{{ display(mobilePasteHint) }}</span>
                <button type="button" :aria-label="t('text.16074c413dc7')" @click="mobilePasteHint = ''">×</button>
              </div>
              <div class="terminal-mobile-input-row">
                <textarea
                  ref="mobileInput"
                  v-model="mobileInputText"
                  class="terminal-mobile-input"
                  rows="1"
                  :disabled="!active?.connected"
                  :placeholder="t('machine.mobileInputPlaceholder')"
                  :aria-label="t('machine.mobileInputLabel')"
                  @paste="mobilePasteHint = ''"
                  @keydown.enter.exact.prevent="sendMobileInput(true)"
                />
                <button
                  type="button"
                  class="primary terminal-mobile-send"
                  :disabled="!active?.connected || !mobileInputText"
                  @click="sendMobileInput(false)"
                >{{ t('machine.mobilePasteSend') }}</button>
                <button
                  type="button"
                  class="terminal-mobile-enter"
                  :title="t('machine.mobileSendEnter')"
                  :aria-label="t('machine.mobileSendEnter')"
                  :disabled="!active?.connected"
                  @click="sendMobileInput(true)"
                >↵</button>
              </div>
              <div class="terminal-mobile-keys">
                <button type="button" :disabled="!active?.connected" @click="requestTerminalPaste()">{{ t('machine.pasteTerminal') }}</button>
                <button type="button" :disabled="!active?.connected" @click="sendMobileKey('\x1b')">Esc</button>
                <button type="button" :disabled="!active?.connected" @click="sendMobileKey('\t')">Tab</button>
                <button type="button" :disabled="!active?.connected" @click="sendMobileKey('\x03')">Ctrl+C</button>
                <button type="button" :disabled="!active?.connected" @click="sendMobileKey('\x04')">Ctrl+D</button>
                <button type="button" :disabled="!active?.connected" @click="sendMobileKey('\x0c')">Ctrl+L</button>
                <button type="button" :disabled="!active?.connected" @click="sendMobileKey('\x1b[A')">↑</button>
                <button type="button" :disabled="!active?.connected" @click="sendMobileKey('\x1b[B')">↓</button>
                <button type="button" :disabled="!active?.connected" @click="sendMobileKey('\x1b[D')">←</button>
                <button type="button" :disabled="!active?.connected" @click="sendMobileKey('\x1b[C')">→</button>
              </div>
            </div>
            <TerminalQuickActions
              v-show="centerMode === 'terminal' && sessions.length && quickActionsOpen"
              :can-manage="canManage"
              :target-id="target.id"
              :target-name="target.name"
              :connected="!!active?.connected"
              @send="terminalRefs.get(activeID)?.sendCommand($event)"
              @changed="aiPanel?.refreshModels()"
            />
            <div v-show="centerMode === 'terminal' && sessions.length" class="terminal-tabs-actions">
              <div class="terminal-tabs-actions-left">
                <button
                  type="button"
                  class="terminal-paste-button"
                  :title="t('machine.pasteTerminalHint')"
                  :disabled="!active?.connected"
                  @click="requestTerminalPaste()"
                >{{ t('machine.pasteTerminal') }}</button>
                <button
                  v-if="target.os_type !== 'windows'"
                  class="terminal-root-password-button"
                  :title="t('machine.rootPasswordHint')"
                  :disabled="!active?.connected"
                  @click="requestRootPassword()"
                >{{ t('machine.rootPassword') }}</button>
                <button
                  class="terminal-clear-button"
                  :title="t('machine.clearTerminalHint')"
                  :disabled="!active?.connected"
                  @click="terminalRefs.get(activeID)?.sendCommand(target.os_type === 'windows' ? 'cls\r' : 'clear\r')"
                >{{ t('text.9f695490d448') }}</button>
              </div>
              <div class="terminal-tabs-actions-right">
                <button
                  type="button"
                  class="terminal-quick-toggle-btn"
                  :class="{ active: quickActionsOpen }"
                  :aria-expanded="quickActionsOpen"
                  @click="quickActionsOpen = !quickActionsOpen"
                >{{ t('text.899432d83d98') }}</button>
                <button v-if="canManage" class="terminal-mapping-button" :aria-label="t('text.c263674112e4')" :title="t('text.ecdd3ebeb7ac')" @click="mappings?.show(target)">{{ t('text.951c3aa87c99') }}</button>
                <button
                  :aria-label="t('machine.reconnectTerminal')"
                  :title="t('machine.reconnectTerminalHint')"
                  :disabled="!active || !target.enabled || active.status === msg('text.8be0ea36a9bb')"
                  @click="terminalRefs.get(activeID)?.reconnect()"
                >↻ {{ t('machine.reconnect') }}</button>
              </div>
            </div>
          </div>
        </template>
      </FileWorkspace>
      <aside v-show="isMobile ? mobilePane === 'right' : showInfo" class="machine-right-drawer" :aria-label="rightTab === 'ai' ? t('ai.panelLabel') : t('text.d6cef07740ed')">
        <div v-if="isMobile" class="right-drawer-tabs" role="tablist">
          <button type="button" role="tab" :aria-selected="rightTab === 'ai'" :class="{ active: rightTab === 'ai' }" @click="setRightTab('ai')">{{ t('ai.tabLabel') }}</button>
          <button type="button" role="tab" :aria-selected="rightTab === 'info'" :class="{ active: rightTab === 'info' }" @click="setRightTab('info')">{{ t('ai.infoTabLabel') }}</button>
        </div>
        <MachineAIPanel
          v-show="rightTab === 'ai'"
          ref="aiPanel"
          :target="target"
          :selection="selection"
          :active="(isMobile ? mobilePane === 'right' : showInfo) && rightTab === 'ai'"
          :can-manage="canManage"
          @fill-terminal="fillTerminalCommand($event)"
          @note-changed="files?.syncLocalDashboardFromAI()"
        />
        <MachineInfo v-show="rightTab === 'info'" :target="target" @open-terminal="addTerminal()" />
      </aside>
    </div>
    <ConnectionInfo
      ref="connectionInfo"
      :target="connectionTarget"
      :jump-target-name="jumpTargetName"
      :tunnel-name="tunnelName"
      :tunnel-online="tunnelOnline"
      :connection="currentConnection"
      :readonly="detached || !canManage"
      @edit="leave(true)"
    />
    <dialog
      ref="pasteDialog"
      class="machine-dialog terminal-paste-dialog"
      :aria-label="t('machine.pasteDialogTitle')"
      @cancel.prevent="closePasteDialog"
    >
      <h3>{{ t('machine.pasteDialogTitle') }}</h3>
      <p>{{ t(pasteHintMode === 'http' ? 'machine.pasteDialogHintHttp' : 'machine.pasteDialogHintFallback') }}</p>
      <textarea
        ref="pasteInput"
        v-model="pasteDraft"
        class="terminal-paste-textarea"
        rows="4"
        :placeholder="t('machine.pasteDialogPlaceholder')"
        :aria-label="t('machine.pasteDialogInputLabel')"
        @keydown.ctrl.enter.prevent="submitPasteDialog"
        @keydown.meta.enter.prevent="submitPasteDialog"
      />
      <footer>
        <button type="button" @click="closePasteDialog">{{ t('text.2cd0f3be8738') }}</button>
        <button type="button" class="primary" :disabled="!pasteDraft" @click="submitPasteDialog">{{ t('machine.pasteDialogSubmit') }}</button>
      </footer>
    </dialog>
    <div
      v-if="termTabMenu"
      class="file-context-menu"
      role="menu"
      :aria-label="t('machine.terminalTabMenu')"
      :style="{ left: `${termTabMenu.x}px`, top: `${termTabMenu.y}px` }"
      @click.stop
    >
      <button type="button" role="menuitem" @click="closeTerminal(termTabMenu.id); closeTerminalTabMenu()">{{ t('machine.closeTerminalTab') }}</button>
      <button type="button" role="menuitem" :disabled="sessions.length <= 1" @click="closeOtherTerminals(termTabMenu.id)">{{ t('machine.closeOtherTerminals') }}</button>
      <button type="button" role="menuitem" @click="closeAllTerminals()">{{ t('machine.closeAllTerminals') }}</button>
    </div>
    <DecisionDialog :value="display(decision)" @finish="finish" />
    <DecisionDialog :value="display(connectionError)" @finish="dismissConnectionError" />
  </main>
</template>
