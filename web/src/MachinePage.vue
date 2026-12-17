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
import ConnectionDiagnostic from './ConnectionDiagnostic.vue'
import { relayOptions, relayActive } from './relay-access'
const diagnostic = ref<InstanceType<typeof ConnectionDiagnostic>>()
import DecisionDialog from './DecisionDialog.vue'
import { useDecision } from './decision'
import './machine.css'
import MappingWorkspace from './MappingWorkspace.vue'
import TunnelQuickManageDialog from './TunnelQuickManageDialog.vue'
const mappings = ref<InstanceType<typeof MappingWorkspace>>()
const tunnelManage = ref<InstanceType<typeof TunnelQuickManageDialog>>()
const props = defineProps<{ target: Target; jumpTargetName?: string; tunnelName?: string; tunnelOnline?: boolean; userKey: string; selection?: string; detached?: boolean; canManage?: boolean }>()
const connectionTarget = computed(() => {
 const selection = props.selection
 const relay = props.target.relays?.find(item => selection ? item.id === selection : item.enabled)
 const loginID = selection?.startsWith('server:') ? selection.slice(7) : relay?.login_id
 const login = props.target.logins?.find(item => item.id === loginID)
 return login ? { ...props.target, user: login.user, auth_type: login.auth_type, relay_user: relay?.username || props.target.relay_user } : props.target
})
const selectedUser = computed(() => connectionTarget.value.user)
watch([() => props.target.name, locale], ([name]) => { setPageTitle(machineWindowTitle(name)) }, { immediate: true })


const emit = defineEmits<{ close: []; edit: [] }>()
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
const mainMode = ref<'terminal' | 'vnc'>('terminal')
const vncMounted = ref(false)
const vncConnected = ref(false)
const vncStatus = ref('')
function openDesktopMode() {
  if (!props.target.vnc_enabled) return
  vncMounted.value = true
  mainMode.value = 'vnc'
}
const canOpenVNC = computed(() =>
  Boolean(props.target.vnc_enabled || (props.target.os_type === 'windows' && props.target.tunnel_id && props.canManage)),
)
async function popoutVNC() {
  if (!canOpenVNC.value) return
  try {
    if (props.target.vnc_enabled) {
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
watch(() => props.target.vnc_enabled, (enabled) => {
  if (!enabled && mainMode.value === 'vnc') mainMode.value = 'terminal'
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
const splitKey = 'ssh-gateway:editor-split'
const splitCookie = 'ssh-gateway-editor-split'
const expandedSplitKey = 'ssh-gateway:editor-expanded-split'
const expandedSplitCookie = 'ssh-gateway-editor-expanded-split'
const minOpenEditorSplit = 25
const split = ref(0)
const lastExpandedSplit = ref(45)
try {
  const savedExpanded = document.cookie.split('; ').find(value => value.startsWith(expandedSplitCookie + '='))?.slice(expandedSplitCookie.length + 1) || localStorage.getItem(expandedSplitKey)
  if (savedExpanded) {
    const val = Number(savedExpanded)
    if (Number.isFinite(val) && val >= minOpenEditorSplit) lastExpandedSplit.value = Math.max(minOpenEditorSplit, Math.min(80, val))
  }
  const saved = document.cookie.split('; ').find(value => value.startsWith(splitCookie + '='))?.slice(splitCookie.length + 1) || localStorage.getItem(splitKey)
  if (saved !== null && saved !== undefined && saved !== '') {
    const value = Number(saved)
    if (Number.isFinite(value)) {
      split.value = Math.max(0, Math.min(80, value))
      if (split.value >= minOpenEditorSplit) lastExpandedSplit.value = split.value
    }
  }
} catch {}
function setSplit(value: number, snapZero = false) {
  if (!Number.isFinite(value)) return
  let next = Math.max(0, Math.min(80, value))
  if (snapZero && next < 6) next = 0
  split.value = next
  if (next >= minOpenEditorSplit) {
    lastExpandedSplit.value = next
    try { localStorage.setItem(expandedSplitKey, String(next)) } catch {}
    try { document.cookie = `${expandedSplitCookie}=${next}; Path=/; Max-Age=31536000; SameSite=Strict` } catch {}
  }
  try { localStorage.setItem(splitKey, String(split.value)) } catch {}
  // Cookies preserve the local layout when the desktop loopback port changes.
  try { document.cookie = `${splitCookie}=${split.value}; Path=/; Max-Age=31536000; SameSite=Strict` } catch {}
  window.dispatchEvent(new Event('resize'))
}
function openEditorPane() {
  if (split.value < minOpenEditorSplit) {
    setSplit(Math.max(minOpenEditorSplit, lastExpandedSplit.value || 45))
  }
}
function toggleEditorPane() {
  if (split.value < minOpenEditorSplit) setSplit(Math.max(minOpenEditorSplit, lastExpandedSplit.value || 45))
  else setSplit(0)
}
function openTreePane() {
  if (!showTree.value) {
    setTreeOpen(true)
  }
}
const sessions = ref<
    { id: string; name: string; status: string; connected: boolean; initialDirectory?: string; connection?: TerminalConnectionInfo }[]
  >([]),
  activeID = ref('')
const terminalRefs = new Map<string, InstanceType<typeof TerminalPanel>>()
const currentConnection = computed(() => sessions.value.find(s => s.id === activeID.value)?.connection)
function setTerminalRef(id: string, instance: unknown) {
  if (instance)
    terminalRefs.set(id, instance as InstanceType<typeof TerminalPanel>)
  else terminalRefs.delete(id)
}
let serial = 0
const active = computed(() =>
  sessions.value.find((s) => s.id === activeID.value),
)
provide(machineConnectionKey, computed(() => active.value?.connected ? active.value.connection?.shared_id || '' : ''))
function addTerminal(initialDirectory?: string) {
  if (!props.target.enabled) return
  const id = randomID()
  sessions.value.push({
    id,
    name: msg('text.4ca917e64e35', [++serial]),
    initialDirectory,
    status: msg('text.8be0ea36a9bb'),
    connected: false,
  })
  activeID.value = id
}
function directoryTerminal(path: string, newTerminal: boolean) {
  if (newTerminal) addTerminal(path)
  else if (active.value?.connected) terminalRefs.get(activeID.value)?.enterDirectory(path)
}
function closeTerminal(id: string) {
  const index = sessions.value.findIndex((s) => s.id === id)
  sessions.value = sessions.value.filter((s) => s.id !== id)
  if (activeID.value === id)
    activeID.value =
      sessions.value[Math.min(index, sessions.value.length - 1)]?.id || ''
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
let stopDrag: (() => void) | undefined
function startDrag(event: PointerEvent) {
  if (event.button !== 0) return
  stopDrag?.()
  const container = (event.currentTarget as HTMLElement).parentElement!
  const rect = container.getBoundingClientRect()
  const move = (event: PointerEvent) => {
    setSplit(((event.clientY - rect.top) / rect.height) * 100, true)
  }
  stopDrag = () => {
    window.removeEventListener('pointermove', move)
    window.removeEventListener('pointerup', stopDrag!)
    window.removeEventListener('pointercancel', stopDrag!)
  }
  window.addEventListener('pointermove', move)
  window.addEventListener('pointerup', stopDrag, { once: true })
  window.addEventListener('pointercancel', stopDrag, { once: true })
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
  addTerminal()
  window.addEventListener('beforeunload', beforeUnload)
  window.addEventListener('resize', resize)
})
onBeforeUnmount(() => {
  finish(-1)
  stopDrag?.()
  stopTreeDrag?.()
  stopRightDrag?.()
  window.removeEventListener('beforeunload', beforeUnload)
  window.removeEventListener('resize', resize)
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
  <MappingWorkspace v-if="canManage" ref="mappings" :targets="[target]" :theme="theme" />
  <TunnelQuickManageDialog v-if="canManage && target.tunnel_id" ref="tunnelManage" :theme="theme" />
  <main class="machine-page" :data-theme="theme" :aria-label="t('text.791ca16886db')">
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
        }}</span><ChevronIcon /></button
      ><span
        class="machine-connection"
        :class="{ online: active?.connected }"
        :title="display(active?.status)"
        >● <span>{{ display(active?.status || t('text.75f5cd694342')) }}</span></span
      ><button
        class="machine-diagnostic-btn"
        :title="t('feature.diagnostics')"
        @click="diagnostic?.show(target, selection || relayOptions(target).find(relayActive)?.id || 'server:default')"
      >{{ t('feature.diagnostics') }}</button>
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
      >{{ t('tunnel.manageButton') }}</button>
      <div class="grow" />
      <nav>
        <button
          class="sidebar-toggle"
          :aria-pressed="showTree"
          :title="t('text.4bb57cf05bdc')"
          @click="setTreeOpen(!showTree)"
        >
          <svg class="machine-icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.1" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M20 10a1 1 0 0 0 1-1V6a1 1 0 0 0-1-1h-2.5a1 1 0 0 1-.8-.4l-.9-1.2A1 1 0 0 0 15 3h-2a1 1 0 0 0-1 1v5a1 1 0 0 0 1 1Z" /><path d="M20 21a1 1 0 0 0 1-1v-3a1 1 0 0 0-1-1h-2.9a1 1 0 0 1-.88-.55l-.42-.85a1 1 0 0 0-.92-.6H13a1 1 0 0 0-1 1v5a1 1 0 0 0 1 1Z" /><path d="M3 5a2 2 0 0 0 2 2h3" /><path d="M3 3v13a2 2 0 0 0 2 2h3" /></svg></button
        ><button
          class="ai-toggle-button"
          :aria-pressed="showInfo && rightTab === 'ai'"
          :title="t('ai.toggleButton')"
          @click="toggleAI"
        >✦ {{ t('ai.toggleShort') }}</button
        ><button
          class="sidebar-toggle"
          :aria-pressed="showInfo && rightTab === 'info'"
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
    <div
      class="machine-grid"
      :class="{ 'hide-tree': !showTree, 'hide-info': !showInfo, 'right-ai-open': showInfo && rightTab === 'ai', 'editor-collapsed': split <= 0 }"
      :style="{ '--editor-height': `${split}%`, '--tree-width': `${treeWidth}px`, '--right-width': `${rightWidth}px` }"
    >
      <div v-if="showTree" class="tree-width-handle" role="separator" tabindex="0" aria-orientation="vertical" :aria-label="t('files.resizeDirectory')" :aria-valuenow="treeWidth" :aria-valuemin="180" :aria-valuemax="520" @pointerdown.prevent="dragTree" @keydown.left.prevent="setTreeWidth(treeWidth - 20)" @keydown.right.prevent="setTreeWidth(treeWidth + 20)" />
      <div v-if="showInfo" class="right-width-handle" role="separator" tabindex="0" aria-orientation="vertical" :aria-label="t('ai.resizePanel')" :aria-valuenow="rightWidth" :aria-valuemin="280" :aria-valuemax="rightMaxWidth" @pointerdown.prevent="dragRight" @keydown.left.prevent="setRightWidth(rightWidth + 20)" @keydown.right.prevent="setRightWidth(rightWidth - 20)" />
      <FileWorkspace
        ref="files"
        :target="target"
        :workspace-key="JSON.stringify([userKey, target.id, selection || ''])"
        :theme="theme"
        :show-tree="showTree"
        :terminal-connected="!!active?.connected"
        @terminal="directoryTerminal"
        @open-editor="openEditorPane"
        @open-tree="openTreePane"
        @activity="
          (count, progress) => {
            dirty = count
            transferring = progress
          }
        "
      />
      <div
        class="machine-divider"
        role="separator"
        :aria-label="t('text.62401cfafdff')"
        aria-orientation="horizontal"
        :aria-valuenow="split"
        :aria-valuemin="0"
        :aria-valuemax="80"
        tabindex="0"
        @pointerdown.prevent="startDrag"
        @dblclick="toggleEditorPane"
        @keydown.up.prevent="setSplit(split - 5)"
        @keydown.down.prevent="setSplit(split + 5)"
      >
        <span />
      </div>
      <section class="terminal-area machine-card">
        <div class="terminal-tabs-bar">
          <div class="terminal-tabs" role="tablist" :aria-label="t('text.528c3bb2e2d7')">
            <div
              v-for="session in sessions"
              :key="session.id"
              class="terminal-tab"
              :class="{ active: mainMode === 'terminal' && session.id === activeID }"
            >
              <button
                role="tab"
                :aria-selected="mainMode === 'terminal' && session.id === activeID"
                :title="display(session.status)"
                @click="mainMode = 'terminal'; activeID = session.id"
              >
                <i :class="{ online: session.connected }" />{{
                  display(session.name)
                }}</button
              ><button
                :aria-label="display(t('text.bd47bf947c86', [session.name]))"
                @click="closeTerminal(session.id)"
              >
                ×
              </button>
            </div>
            <button :aria-label="t('text.14ee5380fc86')" :disabled="!target.enabled" @click="mainMode = 'terminal'; addTerminal()">＋</button>
            <div
              v-if="target.vnc_enabled"
              class="terminal-tab vnc-mode-tab"
              :class="{ active: mainMode === 'vnc' }"
            >
              <button
                type="button"
                role="tab"
                data-vnc-tab
                :aria-selected="mainMode === 'vnc'"
                :title="display(vncStatus || t('vnc.tabLabel'))"
                @click="openDesktopMode"
              >
                <i :class="{ online: vncConnected }" />{{ t('vnc.tabLabel') }}
              </button>
            </div>
          </div>
          <div v-show="mainMode === 'terminal'" class="terminal-tabs-actions">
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
            <button v-if="canManage" class="terminal-mapping-button" :aria-label="t('text.c263674112e4')" :title="t('text.ecdd3ebeb7ac')" @click="mappings?.show(target)">{{ t('text.951c3aa87c99') }}</button>
            <button
              :aria-label="t('machine.reconnectTerminal')"
              :title="t('machine.reconnectTerminalHint')"
              :disabled="!active || !target.enabled || active.status === msg('text.8be0ea36a9bb')"
              @click="terminalRefs.get(activeID)?.reconnect()"
            >↻ {{ t('machine.reconnect') }}</button>
          </div>
        </div>
        <TerminalPanel
          :selection="selection"
          :ref="(instance) => setTerminalRef(session.id, instance)"
          v-for="session in sessions"
          v-show="mainMode === 'terminal' && session.id === activeID"
          :key="session.id"
          :target="target"
          :active="mainMode === 'terminal' && session.id === activeID"
          :initial-directory="session.initialDirectory"
          :theme="theme"
          @connection="session.connection = $event"
          @notice="showTerminalNotice"
          @status="
            (status, connected) => {
              session.status = status
              session.connected = connected
            }
          "
        />
        <VncPanel
          v-if="vncMounted && target.vnc_enabled"
          v-show="mainMode === 'vnc'"
          :target="target"
          :selection="selection"
          :active="mainMode === 'vnc'"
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
        <div v-if="mainMode === 'terminal' && !sessions.length" class="terminal-empty">
          <p>{{ display(target.enabled ? t('text.0c1413f34b4a') : t('text.08e9c5ba2803')) }}</p>
          <button :disabled="!target.enabled" @click="addTerminal()">{{ t('text.14ee5380fc86') }}</button>
        </div>
        <TerminalQuickActions
          v-show="mainMode === 'terminal'"
          :can-manage="canManage"
          :target-id="target.id"
          :target-name="target.name"
          :connected="!!active?.connected"
          @send="terminalRefs.get(activeID)?.sendCommand($event)"
          @changed="aiPanel?.refreshModels()"
        />
      </section>
      <aside v-show="showInfo" class="machine-right-drawer" :aria-label="rightTab === 'ai' ? t('ai.panelLabel') : t('text.d6cef07740ed')">
        <div class="right-drawer-tabs" role="tablist">
          <button type="button" role="tab" :aria-selected="rightTab === 'ai'" :class="{ active: rightTab === 'ai' }" @click="setRightTab('ai')">✦ {{ t('ai.tabLabel') }}</button>
          <button type="button" role="tab" :aria-selected="rightTab === 'info'" :class="{ active: rightTab === 'info' }" @click="setRightTab('info')">{{ t('ai.infoTabLabel') }}</button>
        </div>
        <MachineAIPanel
          v-show="rightTab === 'ai'"
          ref="aiPanel"
          :target="target"
          :selection="selection"
          :active="showInfo && rightTab === 'ai'"
          :can-manage="canManage"
          @fill-terminal="terminalRefs.get(activeID)?.fillCommand($event)"
        />
        <MachineInfo v-show="rightTab === 'info'" :target="target" />
      </aside>
    </div>
    <ConnectionDiagnostic ref="diagnostic" :can-manage="canManage" />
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
    <DecisionDialog :value="display(decision)" @finish="finish" />
    <DecisionDialog :value="display(connectionError)" @finish="dismissConnectionError" />
  </main>
</template>
