<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, reactive, ref, watch } from 'vue'
import { readQueryParam, writeQueryParams } from './url-query'
import { api } from './api'
import { display, formatDate, msg, t } from './i18n'
import { confirmAction } from './confirm'
import { copyText } from './relay-access'
import { openTunnelVNCWindow } from './open-machine-window'
import {
  confirmDeleteTunnel,
  confirmRotateTunnelToken,
  confirmUnbindTunnel,
  confirmVncOperation,
  deleteTunnel,
  revealTunnelToken as revealToken,
  revealTunnelVNCPassword,
  rotateTunnelToken,
  setTunnelEnabled,
  tunnelEnabledNotice,
  tunnelErrorText as errorText,
  unbindTunnel,
  useVncOperation,
  type VncOperationMode,
} from './tunnel-actions'
import TunnelQuickManageDialog from './TunnelQuickManageDialog.vue'
import { theme } from './theme'
import {
  buildTunnelForegroundCommand,
  buildTunnelInstallCommand,
  buildTunnelManageCommands,
  buildTunnelUninstallCommand,
  buildWindowsTunnelForegroundCommand,
  buildWindowsTunnelInstallCommand,
  buildWindowsTunnelManageCommands,
  buildWindowsTunnelUninstallCommand,
  defaultTunnelServerURL,
  loadSavedTunnelOrigin,
  loadSavedWindowsCommandShell,
  saveTunnelOrigin,
  saveWindowsCommandShell,
  tunnelServiceName,
  windowsTunnelServiceName,
  type Tunnel,
  type TunnelCreateResult,
  type TunnelForward,
  type TunnelListResponse,
  type WindowsCommandShell,
} from './tunnels'

const props = defineProps<{ active: boolean }>()
const emit = defineEmits<{ copied: [message: string]; updated: [] }>()

const items = ref<Tunnel[]>([])
const availableArches = ref<string[]>([])
const availablePlatforms = ref<string[]>([])
const availableVNCInstallers = ref<string[]>([])
const serverOrigin = ref('')
const suggestedOrigins = ref<string[]>([])
const loading = ref(false)
const loaded = ref(false)
const busy = ref('')
const pageError = ref('')
const pageNotice = ref('')
const createDialog = ref<HTMLDialogElement>()
const createError = ref('')
const form = reactive({ name: '', remark: '', os_type: 'linux' as 'linux' | 'windows' })

const initialTunnelOS = readQueryParam('tos')
const initialTunnelStatus = readQueryParam('tst')
const searchQuery = ref(readQueryParam('tq'))
const filterOS = ref<'all' | 'linux' | 'windows'>(initialTunnelOS === 'linux' || initialTunnelOS === 'windows' ? initialTunnelOS : 'all')
const filterStatus = ref<'all' | 'online' | 'pending' | 'offline' | 'disabled'>(
  initialTunnelStatus === 'online' || initialTunnelStatus === 'pending' || initialTunnelStatus === 'offline' || initialTunnelStatus === 'disabled'
    ? initialTunnelStatus
    : 'all',
)
watch([searchQuery, filterOS, filterStatus], ([tq, tos, tst]) => {
  writeQueryParams({
    tq,
    tos: tos === 'all' ? '' : tos,
    tst: tst === 'all' ? '' : tst,
  })
})

const installDialog = ref<HTMLDialogElement>()
const selectedID = ref('')
const revealedToken = ref('')
const showToken = ref(false)
const serverURL = ref(loadSavedTunnelOrigin() || defaultTunnelServerURL())
const installPlatform = ref<'linux' | 'windows'>('linux')
const winShell = ref<WindowsCommandShell>(loadSavedWindowsCommandShell())
const winEnableSSH = ref(true)
const winEnableVNC = ref(true)
const winUninstallVNC = ref(true)

function setWinShell(shell: WindowsCommandShell) {
  winShell.value = shell
  saveWindowsCommandShell(shell)
}
const allowAll = ref(false)
const insecureTLS = ref(false)
const dialogError = ref('')
const dialogNotice = ref('')

const editDialog = ref<HTMLDialogElement>()
const editForm = reactive({ id: '', name: '', remark: '', os_type: 'linux' as 'linux' | 'windows', enabled: true, revision: 0 })
const editError = ref('')
const quickManageDialog = ref<InstanceType<typeof TunnelQuickManageDialog>>()

const vncInstallDialog = ref<HTMLDialogElement>()
const { state: vncInstallState, begin: beginVncOp, finish: finishVncOp, stopTimer: stopVncInstallTimer } = useVncOperation()

const vncPasswordDialog = ref<HTMLDialogElement>()
const vncPasswordState = reactive<{
  tunnel: Tunnel | null
  loading: boolean
  password: string
  visible: boolean
  error: string
}>({
  tunnel: null,
  loading: false,
  password: '',
  visible: false,
  error: '',
})

const forwardsDialog = ref<HTMLDialogElement>()
const forwardsTunnelID = ref('')
const forwards = ref<TunnelForward[]>([])
const forwardsLoading = ref(false)
const forwardsLoaded = ref(false)
const forwardsError = ref('')
const forwardsNotice = ref('')
const forwardBusy = ref('')
const forwardForm = reactive({
  id: '',
  revision: 0,
  name: '',
  remote_host: '127.0.0.1',
  remote_port: 8080,
  listen_scope: 'local' as 'local' | 'lan',
  listen_port: 8080,
  enabled: true,
})

let pollTimer: ReturnType<typeof setInterval> | undefined
let polling = false

const selectedItem = computed(() => items.value.find(item => item.id === selectedID.value) || null)
const forwardsTunnel = computed(() => items.value.find(item => item.id === forwardsTunnelID.value) || null)
const onlineCount = computed(() => items.value.filter(item => item.online).length)
const hasActiveFilters = computed(() => !!(searchQuery.value.trim() || filterOS.value !== 'all' || filterStatus.value !== 'all'))
const filteredItems = computed(() => {
  const q = searchQuery.value.trim().toLowerCase()
  return items.value.filter(item => {
    if (filterOS.value !== 'all' && item.os_type !== filterOS.value) return false
    if (filterStatus.value !== 'all' && item.status !== filterStatus.value) return false
    if (!q) return true
    const haystack = [
      item.name,
      item.remark || '',
      item.hostname || '',
      ...(item.local_ips || []),
      item.remote_addr || '',
      item.prefix || '',
      item.bound_client_id || '',
      item.id,
    ]
      .join(' ')
      .toLowerCase()
    return haystack.includes(q)
  })
})

function clearFilters() {
  searchQuery.value = ''
  filterOS.value = 'all'
  filterStatus.value = 'all'
}

async function openCreateDialog() {
  form.name = ''
  form.remark = ''
  form.os_type = 'linux'
  createError.value = ''
  await nextTick()
  if (!createDialog.value?.open) createDialog.value?.showModal()
}

const hasWindowsBinary = computed(() => availablePlatforms.value.some(p => p.startsWith('windows/')))
const hasVNCInstaller = computed(() => availableVNCInstallers.value.length > 0)

const installCommand = computed(() => {
  if (!selectedItem.value || !revealedToken.value) return ''
  if (installPlatform.value === 'windows') {
    return buildWindowsTunnelInstallCommand({
      serverURL: serverURL.value,
      token: revealedToken.value,
      tunnelID: selectedItem.value.id,
      enableSSH: winEnableSSH.value,
      enableVNC: winEnableVNC.value,
      allowAll: allowAll.value,
      insecure: insecureTLS.value,
      shell: winShell.value,
    })
  }
  return buildTunnelInstallCommand({
    serverURL: serverURL.value,
    token: revealedToken.value,
    tunnelID: selectedItem.value.id,
    allowAll: allowAll.value,
    insecure: insecureTLS.value,
  })
})

const foregroundCommand = computed(() => {
  if (!selectedItem.value || !revealedToken.value) return ''
  if (installPlatform.value === 'windows') {
    return buildWindowsTunnelForegroundCommand({
      serverURL: serverURL.value,
      token: revealedToken.value,
      enableSSH: winEnableSSH.value,
      enableVNC: winEnableVNC.value,
      allowAll: allowAll.value,
      insecure: insecureTLS.value,
      shell: winShell.value,
    })
  }
  return buildTunnelForegroundCommand({
    serverURL: serverURL.value,
    token: revealedToken.value,
    allowAll: allowAll.value,
    insecure: insecureTLS.value,
  })
})

const uninstallCommand = computed(() => {
  if (!selectedItem.value || !revealedToken.value) return ''
  if (installPlatform.value === 'windows') {
    return buildWindowsTunnelUninstallCommand({
      serverURL: serverURL.value,
      token: revealedToken.value,
      tunnelID: selectedItem.value.id,
      insecure: insecureTLS.value,
      shell: winShell.value,
      uninstallVNC: winUninstallVNC.value,
    })
  }
  return buildTunnelUninstallCommand({
    serverURL: serverURL.value,
    token: revealedToken.value,
    tunnelID: selectedItem.value.id,
    insecure: insecureTLS.value,
  })
})

const serviceName = computed(() =>
  selectedItem.value
    ? installPlatform.value === 'windows'
      ? windowsTunnelServiceName()
      : tunnelServiceName(selectedItem.value.id)
    : '',
)
const manageCommands = computed(() =>
  selectedItem.value
    ? installPlatform.value === 'windows'
      ? buildWindowsTunnelManageCommands(selectedItem.value.id, winShell.value)
      : buildTunnelManageCommands(selectedItem.value.id)
    : [],
)

function manageCommandLabel(key: 'status' | 'logs' | 'start' | 'stop' | 'restart'): string {
  switch (key) {
    case 'status':
      return msg('tunnel.cmdStatus')
    case 'logs':
      return msg('tunnel.cmdLogs')
    case 'start':
      return msg('tunnel.cmdStart')
    case 'stop':
      return msg('tunnel.cmdStop')
    default:
      return msg('tunnel.cmdRestart')
  }
}

function liveHostSummary(item: Tunnel): string {
  const parts = [
    item.hostname,
    item.local_ips?.length ? msg('tunnel.lanIpShort', [item.local_ips.join(', ')]) : '',
    item.remote_addr,
  ].filter(Boolean)
  return parts.length ? parts.join(' · ') : '-'
}

function statusLabel(item: Tunnel): string {
  switch (item.status) {
    case 'online':
      return msg('tunnel.statusOnline')
    case 'pending':
      return msg('tunnel.statusPending')
    case 'disabled':
      return msg('tunnel.statusDisabled')
    default:
      return msg('tunnel.statusOffline')
  }
}

function statusClass(item: Tunnel): string {
  switch (item.status) {
    case 'online':
      return 'is-online'
    case 'pending':
      return 'is-pending'
    case 'disabled':
      return 'disabled'
    default:
      return 'is-offline'
  }
}

async function refresh(silent = false) {
  if (silent && (polling || document.hidden)) return
  if (silent) polling = true
  else {
    loading.value = true
    pageError.value = ''
  }
  try {
    const result = await api<TunnelListResponse>('/tunnels')
    items.value = result.items || []
    availableArches.value = result.available_arches || []
    availablePlatforms.value = result.available_platforms || []
    availableVNCInstallers.value = result.available_vnc_installers || []
    serverOrigin.value = result.server_origin || ''
    suggestedOrigins.value = result.suggested_origins || []
    const savedOrigin = loadSavedTunnelOrigin()
    if (savedOrigin) {
      serverURL.value = savedOrigin
    } else if (
      !serverURL.value.trim() ||
      /^https?:\/\/(127\.0\.0\.1|localhost)(:\d+)?$/i.test(serverURL.value.trim())
    ) {
      serverURL.value = defaultTunnelServerURL(result.server_origin || suggestedOrigins.value[0])
    }
    loaded.value = true
    if (forwardsTunnelID.value && forwardsDialog.value?.open) {
      await loadForwards(forwardsTunnelID.value, true)
    }
  } catch (error) {
    if (!silent) pageError.value = errorText(error, 'tunnel.loadFailed')
  } finally {
    if (silent) polling = false
    else loading.value = false
  }
}

function forwardStatusLabel(item: TunnelForward): string {
  switch (item.status) {
    case 'running':
      return msg('tunnel.forwardStatusRunning')
    case 'error':
      return msg('tunnel.forwardStatusError')
    case 'offline':
      return msg('tunnel.forwardStatusOffline')
    default:
      return msg('tunnel.forwardStatusStopped')
  }
}

function forwardStatusClass(item: TunnelForward): string {
  switch (item.status) {
    case 'running':
      return 'is-online'
    case 'error':
      return 'is-offline'
    case 'offline':
      return 'is-pending'
    default:
      return 'disabled'
  }
}

function resetForwardForm() {
  forwardForm.id = ''
  forwardForm.revision = 0
  forwardForm.name = ''
  forwardForm.remote_host = '127.0.0.1'
  forwardForm.remote_port = 8080
  forwardForm.listen_scope = 'local'
  forwardForm.listen_port = 8080
  forwardForm.enabled = true
}

async function loadForwards(tunnelID: string, silent = false) {
  if (!tunnelID) return
  if (!silent) {
    forwardsLoading.value = true
    forwardsError.value = ''
  }
  try {
    const res = await api<{ items: TunnelForward[] }>(`/tunnels/${encodeURIComponent(tunnelID)}/forwards`)
    if (forwardsTunnelID.value === tunnelID) {
      forwards.value = res.items || []
      forwardsLoaded.value = true
    }
  } catch (error) {
    if (!silent) forwardsError.value = errorText(error, 'tunnel.forwardsLoadFailed')
  } finally {
    if (!silent) forwardsLoading.value = false
  }
}

async function openForwards(item: Tunnel) {
  forwardsTunnelID.value = item.id
  forwards.value = []
  forwardsLoaded.value = false
  forwardsError.value = ''
  forwardsNotice.value = ''
  resetForwardForm()
  await nextTick()
  if (!forwardsDialog.value?.open) forwardsDialog.value?.showModal()
  syncPolling()
  await loadForwards(item.id)
}

function editForward(item: TunnelForward) {
  forwardForm.id = item.id
  forwardForm.revision = item.revision
  forwardForm.name = item.name
  forwardForm.remote_host = item.remote_host
  forwardForm.remote_port = item.remote_port
  forwardForm.listen_scope = item.listen_scope
  forwardForm.listen_port = item.listen_port
  forwardForm.enabled = item.enabled
  forwardsError.value = ''
  forwardsNotice.value = ''
}

async function saveForward() {
  const tunnelID = forwardsTunnelID.value
  if (!tunnelID || forwardBusy.value) return
  const editing = !!forwardForm.id
  forwardBusy.value = editing ? `edit:${forwardForm.id}` : 'create'
  forwardsError.value = ''
  forwardsNotice.value = ''
  try {
    const payload = {
      name: forwardForm.name.trim(),
      remote_host: forwardForm.remote_host.trim() || '127.0.0.1',
      remote_port: Number(forwardForm.remote_port),
      listen_scope: forwardForm.listen_scope,
      listen_port: Number(forwardForm.listen_port),
      enabled: forwardForm.enabled,
      ...(editing ? { revision: forwardForm.revision } : {}),
    }
    const url = editing
      ? `/tunnels/${encodeURIComponent(tunnelID)}/forwards/${encodeURIComponent(forwardForm.id)}`
      : `/tunnels/${encodeURIComponent(tunnelID)}/forwards`
    const result = await api<{ item: TunnelForward }>(url, editing ? 'PUT' : 'POST', payload)
    resetForwardForm()
    await Promise.all([loadForwards(tunnelID), refresh(true)])
    forwardsNotice.value = msg(editing ? 'tunnel.forwardUpdatedNotice' : 'tunnel.forwardCreatedNotice', [result.item.name])
  } catch (error) {
    forwardsError.value = errorText(error, 'text.6309a3bb5ba4')
  } finally {
    forwardBusy.value = ''
  }
}

async function toggleForward(item: TunnelForward) {
  const tunnelID = forwardsTunnelID.value
  if (!tunnelID || forwardBusy.value) return
  forwardBusy.value = `toggle:${item.id}`
  forwardsError.value = ''
  forwardsNotice.value = ''
  try {
    await api<{ item: TunnelForward }>(`/tunnels/${encodeURIComponent(tunnelID)}/forwards/${encodeURIComponent(item.id)}`, 'PUT', {
      name: item.name,
      remote_host: item.remote_host,
      remote_port: item.remote_port,
      listen_scope: item.listen_scope,
      listen_port: item.listen_port,
      enabled: !item.enabled,
      revision: item.revision,
    })
    await Promise.all([loadForwards(tunnelID), refresh(true)])
    forwardsNotice.value = msg(!item.enabled ? 'tunnel.forwardEnabledNotice' : 'tunnel.forwardDisabledNotice', [item.name])
  } catch (error) {
    forwardsError.value = errorText(error, 'text.6309a3bb5ba4')
  } finally {
    forwardBusy.value = ''
  }
}

async function deleteForward(item: TunnelForward) {
  const tunnelID = forwardsTunnelID.value
  if (!tunnelID || forwardBusy.value) return
  if (!(await confirmAction(display(msg('tunnel.forwardDeleteConfirm', [item.name])), { danger: true }))) return
  forwardBusy.value = `delete:${item.id}`
  forwardsError.value = ''
  forwardsNotice.value = ''
  try {
    await api(`/tunnels/${encodeURIComponent(tunnelID)}/forwards/${encodeURIComponent(item.id)}`, 'DELETE')
    if (forwardForm.id === item.id) resetForwardForm()
    await Promise.all([loadForwards(tunnelID), refresh(true)])
    forwardsNotice.value = msg('tunnel.forwardDeletedNotice', [item.name])
  } catch (error) {
    forwardsError.value = errorText(error, 'text.c228558cf257')
  } finally {
    forwardBusy.value = ''
  }
}

function clearForwardsDialog() {
  forwardsTunnelID.value = ''
  forwards.value = []
  forwardsLoaded.value = false
  forwardsError.value = ''
  forwardsNotice.value = ''
  resetForwardForm()
}

function closeForwardsDialog() {
  forwardsDialog.value?.close()
  clearForwardsDialog()
}

async function openInstallDialog(item: Tunnel, token: string, error = '') {
  selectedID.value = item.id
  installPlatform.value = item.os_type === 'windows' ? 'windows' : 'linux'
  winShell.value = loadSavedWindowsCommandShell()
  revealedToken.value = token
  showToken.value = false
  dialogError.value = error
  dialogNotice.value = ''
  if (!serverURL.value.trim()) serverURL.value = defaultTunnelServerURL(serverOrigin.value)
  await nextTick()
  if (!installDialog.value?.open) installDialog.value?.showModal()
}

async function createTunnel() {
  busy.value = 'create'
  createError.value = ''
  pageNotice.value = ''
  try {
    const result = await api<TunnelCreateResult>('/tunnels', 'POST', {
      name: form.name.trim(),
      remark: form.remark.trim(),
      os_type: form.os_type,
      enabled: true,
    })
    form.name = ''
    form.remark = ''
    createDialog.value?.close()
    await refresh()
    emit('updated')
    pageNotice.value = msg('tunnel.createdNotice', [result.item.name])
    await openInstallDialog(result.item, result.token)
  } catch (error) {
    createError.value = errorText(error, 'text.6309a3bb5ba4')
  } finally {
    busy.value = ''
  }
}

async function viewInstall(item: Tunnel) {
  busy.value = `install:${item.id}`
  pageError.value = ''
  try {
    const token = await revealToken(item)
    await openInstallDialog(item, token)
  } catch (error) {
    pageError.value = errorText(error, 'tunnel.revealFailed')
  } finally {
    busy.value = ''
  }
}

async function copyValue(value: string, noticeKey: Parameters<typeof msg>[0]) {
  dialogError.value = ''
  dialogNotice.value = ''
  try {
    await copyText(value)
    dialogNotice.value = msg(noticeKey)
  } catch (error) {
    dialogError.value = errorText(error, 'text.753d8bb0da99')
  }
}

async function unbindClient(item: Tunnel) {
  if (!item.bound_client_id) return
  if (!(await confirmUnbindTunnel(item))) return
  busy.value = `unbind:${item.id}`
  pageError.value = ''
  try {
    await unbindTunnel(item)
    await refresh()
    emit('updated')
    pageNotice.value = msg('tunnel.unboundNotice')
  } catch (err) {
    pageError.value = errorText(err, 'tunnel.unbindFailed')
  } finally {
    busy.value = ''
  }
}

async function rotateToken(item: Tunnel) {
  if (!(await confirmRotateTunnelToken(item))) return
  busy.value = `rotate:${item.id}`
  pageError.value = ''
  dialogError.value = ''
  dialogNotice.value = ''
  try {
    const result = await rotateTunnelToken(item)
    await refresh()
    emit('updated')
    if (selectedID.value === item.id && installDialog.value?.open) {
      revealedToken.value = result.token
      dialogNotice.value = msg('tunnel.rotatedNotice', [result.item.name])
    } else {
      pageNotice.value = msg('tunnel.rotatedNotice', [result.item.name])
      await openInstallDialog(result.item, result.token)
    }
  } catch (error) {
    const text = errorText(error, 'tunnel.rotateFailed')
    if (installDialog.value?.open) dialogError.value = text
    else pageError.value = text
  } finally {
    busy.value = ''
  }
}

async function toggleEnabled(item: Tunnel) {
  busy.value = `toggle:${item.id}`
  pageError.value = ''
  pageNotice.value = ''
  try {
    await setTunnelEnabled(item, !item.enabled)
    await refresh()
    emit('updated')
    pageNotice.value = tunnelEnabledNotice(item, !item.enabled)
  } catch (error) {
    pageError.value = errorText(error, 'text.6309a3bb5ba4')
  } finally {
    busy.value = ''
  }
}

async function openEdit(item: Tunnel) {
  editForm.id = item.id
  editForm.name = item.name
  editForm.remark = item.remark || ''
  editForm.os_type = item.os_type === 'windows' ? 'windows' : 'linux'
  editForm.enabled = item.enabled
  editForm.revision = item.revision
  editError.value = ''
  await nextTick()
  editDialog.value?.showModal()
}

async function saveEdit() {
  if (!editForm.id || busy.value) return
  busy.value = `edit:${editForm.id}`
  editError.value = ''
  try {
    const result = await api<{ item: Tunnel }>(`/tunnels/${encodeURIComponent(editForm.id)}`, 'PUT', {
      name: editForm.name.trim(),
      remark: editForm.remark.trim(),
      os_type: editForm.os_type,
      enabled: editForm.enabled,
      revision: editForm.revision,
    })
    editDialog.value?.close()
    await refresh()
    emit('updated')
    pageNotice.value = msg('tunnel.updatedNotice', [result.item.name])
  } catch (error) {
    editError.value = errorText(error, 'text.6309a3bb5ba4')
  } finally {
    busy.value = ''
  }
}

async function openTunnelVNC(item: Tunnel) {
  pageError.value = ''
  dialogError.value = ''
  try {
    await openTunnelVNCWindow(item.id)
  } catch (error) {
    const text = errorText(error, 'text.98adbd7e940e')
    if (installDialog.value?.open) dialogError.value = text
    else pageError.value = text
  }
}

async function runRemoteVNC(item: Tunnel, mode: VncOperationMode, inDialog = false, skipConfirm = false) {
  if (busy.value) return
  if (!skipConfirm && !(await confirmVncOperation(item, mode))) return
  busy.value = `${mode === 'install' ? 'vnc' : 'unvnc'}:${item.id}`
  const error = inDialog ? dialogError : pageError
  const notice = inDialog ? dialogNotice : pageNotice
  error.value = ''
  notice.value = ''
  beginVncOp(item, mode)
  await nextTick()
  if (!vncInstallDialog.value?.open) vncInstallDialog.value?.showModal()
  try {
    const ok = await finishVncOp(item, mode)
    if (ok) {
      notice.value = vncInstallState.message
      await refresh(true)
    } else {
      error.value = vncInstallState.message
    }
  } finally {
    busy.value = ''
  }
}

async function openVNCPasswordDialog(item: Tunnel) {
  vncPasswordState.tunnel = item
  vncPasswordState.loading = true
  vncPasswordState.password = ''
  vncPasswordState.visible = false
  vncPasswordState.error = ''
  await nextTick()
  if (!vncPasswordDialog.value?.open) vncPasswordDialog.value?.showModal()
  try {
    vncPasswordState.password = await revealTunnelVNCPassword(item)
  } catch (error) {
    vncPasswordState.error = errorText(error, 'tunnel.vncPasswordLoadFailed')
  } finally {
    vncPasswordState.loading = false
  }
}

function closeVNCPasswordDialog() {
  vncPasswordDialog.value?.close()
  vncPasswordState.password = ''
  vncPasswordState.visible = false
  vncPasswordState.error = ''
}

async function copyManagedVNCPassword() {
  if (!vncPasswordState.password) return
  try {
    await copyText(vncPasswordState.password)
    emit('copied', msg('tunnel.vncPasswordCopied'))
  } catch {
    vncPasswordState.error = msg('tunnel.vncPasswordLoadFailed')
  }
}

function closeVncInstallDialog() {
  if (vncInstallState.status === 'running') return
  vncInstallDialog.value?.close()
}

async function removeTunnel(item: Tunnel) {
  if (item.online) {
    pageError.value = msg('tunnel.deleteBlockedOnlineHint')
    return
  }
  if (!(await confirmDeleteTunnel(item))) return
  busy.value = `delete:${item.id}`
  pageError.value = ''
  pageNotice.value = ''
  try {
    await deleteTunnel(item)
    if (selectedID.value === item.id) closeInstallDialog()
    await refresh()
    emit('updated')
    pageNotice.value = msg('tunnel.deletedNotice', [item.name])
  } catch (error) {
    pageError.value = errorText(error, 'text.c228558cf257')
  } finally {
    busy.value = ''
  }
}

function clearInstallDialog() {
  selectedID.value = ''
  revealedToken.value = ''
  showToken.value = false
  dialogError.value = ''
  dialogNotice.value = ''
}

function closeInstallDialog() {
  installDialog.value?.close()
  clearInstallDialog()
}

function close() {
  createDialog.value?.close()
  closeInstallDialog()
  closeForwardsDialog()
  editDialog.value?.close()
  quickManageDialog.value?.close()
  vncInstallDialog.value?.close()
  closeVNCPasswordDialog()
}

function syncPolling() {
  clearInterval(pollTimer)
  pollTimer = undefined
  if (props.active || installDialog.value?.open || forwardsDialog.value?.open) {
    pollTimer = setInterval(() => {
      void refresh(true)
    }, 3000)
  }
}

watch(
  () => props.active,
  active => {
    if (active) void refresh()
    syncPolling()
  },
  { immediate: true },
)

onBeforeUnmount(() => {
  clearInterval(pollTimer)
  stopVncInstallTimer()
  clearInstallDialog()
})

defineExpose({ close, refresh })
</script>

<template>
  <section v-show="active" class="tunnel-workspace">
    <div class="page-heading">
      <div>
        <h1>{{ t('tunnel.nav') }}</h1>
      </div>
      <div class="page-heading-actions">
        <button class="primary" :disabled="!!busy" data-open-create-tunnel @click="openCreateDialog">
          {{ t('tunnel.openCreateButton') }}
        </button>
      </div>
    </div>

    <div v-if="pageNotice" class="notice" role="status">
      <span>{{ display(pageNotice) }}</span>
      <button :aria-label="t('text.d301bc125833')" @click="pageNotice = ''">×</button>
    </div>
    <p v-if="pageError" class="error" role="alert">{{ display(pageError) }}</p>

    <section class="connection-list" :aria-label="t('tunnel.listTitle')">
      <div class="list-toolbar tunnel-list-toolbar">
        <div class="tunnel-toolbar-title">
          <strong>{{ t('tunnel.listTitle') }}</strong>
          <span class="badge">{{ display(t('tunnel.onlineSummary', [onlineCount, items.length])) }}</span>
          <span class="hint tunnel-heartbeat-hint">{{ t('tunnel.heartbeatHint') }}</span>
        </div>
        <div class="tunnel-filter-bar">
          <input
            v-model="searchQuery"
            type="search"
            class="tunnel-search-input"
            autocomplete="off"
            data-tunnel-search
            :placeholder="t('tunnel.searchPlaceholder')"
            :aria-label="t('tunnel.searchPlaceholder')"
          />
          <select v-model="filterOS" class="tunnel-filter-select" data-tunnel-filter-os :aria-label="t('tunnel.osTypeLabel')">
            <option value="all">{{ t('tunnel.filterOsAll') }}</option>
            <option value="linux">Linux</option>
            <option value="windows">Windows</option>
          </select>
          <select v-model="filterStatus" class="tunnel-filter-select" data-tunnel-filter-status :aria-label="t('tunnel.colStatus')">
            <option value="all">{{ t('tunnel.filterStatusAll') }}</option>
            <option value="online">{{ t('tunnel.statusOnline') }}</option>
            <option value="pending">{{ t('tunnel.statusPending') }}</option>
            <option value="offline">{{ t('tunnel.statusOffline') }}</option>
            <option value="disabled">{{ t('tunnel.statusDisabled') }}</option>
          </select>
          <button v-if="hasActiveFilters" type="button" class="tunnel-filter-clear" @click="clearFilters">
            {{ t('tunnel.filterReset') }}
          </button>
        </div>
      </div>
      <div class="table-scroll">
        <table class="tunnel-table">
          <thead>
            <tr>
              <th class="tunnel-index-heading">{{ t('tunnel.colIndex') }}</th>
              <th>{{ t('tunnel.colName') }}</th>
              <th>{{ t('tunnel.colStatus') }}</th>
              <th>{{ t('tunnel.colHeartbeat') }}</th>
              <th>{{ t('tunnel.colClient') }}</th>
              <th>{{ t('tunnel.colTargets') }}</th>
              <th>{{ t('tunnel.colForwards') }}</th>
              <th class="actions-heading">{{ t('text.ed31fbb483ee') }}</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="(item, idx) in filteredItems" :key="item.id">
              <td class="tunnel-index-cell">{{ idx + 1 }}</td>
              <td>
                <div class="tunnel-name-cell">
                  <div class="tunnel-name-head">
                    <strong>{{ display(item.name) }}</strong>
                    <span class="tunnel-os-tag" :class="item.os_type === 'windows' ? 'is-win' : 'is-linux'">
                      {{ item.os_type === 'windows' ? 'Windows' : 'Linux' }}
                    </span>
                  </div>
                  <small v-if="item.remark" class="muted">{{ display(item.remark) }}</small>
                  <code class="tunnel-prefix">{{ display(item.prefix) }}…</code>
                </div>
              </td>
              <td>
                <span class="status-pill tunnel-status-pill" :class="statusClass(item)">
                  <i></i>{{ display(statusLabel(item)) }}
                </span>
              </td>
              <td>
                <div class="tunnel-heartbeat-cell">
                  <template v-if="item.online && item.last_heartbeat_at">
                    <span>{{ display(formatDate(item.last_heartbeat_at)) }}</span>
                    <small class="muted">{{ display(t('tunnel.latencyMs', [item.latency_ms ?? 0])) }}</small>
                  </template>
                  <template v-else-if="item.last_seen_at">
                    <span class="muted">{{ display(formatDate(item.last_seen_at)) }}</span>
                  </template>
                  <span v-else class="muted">{{ t('tunnel.neverConnected') }}</span>
                </div>
              </td>
              <td>
                <div v-if="item.hostname || item.local_ips?.length || item.remote_addr" class="tunnel-client-cell">
                  <div class="tunnel-client-top">
                    <span v-if="item.hostname">{{ display(item.hostname) }}</span>
                    <code v-if="item.local_ips?.length" class="tunnel-lan-ip" :title="display(t('tunnel.lanIpTooltip'))">
                      {{ display(t('tunnel.lanIpShort', [item.local_ips.join(', ')])) }}
                    </code>
                  </div>
                  <small class="muted">
                    {{ display([item.remote_addr ? t('tunnel.remoteIpShort', [item.remote_addr]) : '', item.os && item.arch ? `${item.os}/${item.arch}` : '', item.version ? `v${item.version}` : ''].filter(Boolean).join(' · ')) }}
                  </small>
                </div>
                <span v-else class="muted">—</span>
              </td>
              <td>
                <span class="muted">{{ display(item.target_count) }}</span>
              </td>
              <td>
                <button type="button" class="inline-link" :disabled="!!busy" @click="openForwards(item)">
                  {{ display(`${item.running_forward_count} / ${item.forward_count}`) }}
                </button>
              </td>
              <td>
                <div class="tunnel-row-actions">
                  <div class="tunnel-action-row">
                    <button
                      v-if="item.os_type === 'windows' && item.online && item.vnc_installed !== false"
                      type="button"
                      class="vnc-window-button"
                      :disabled="!!busy || !item.enabled"
                      data-open-tunnel-vnc
                      @click="openTunnelVNC(item)"
                    >
                      {{ t('vnc.openWindowButton') }}
                    </button>
                    <button
                      type="button"
                      :disabled="!!busy"
                      data-open-tunnel-manage
                      @click="quickManageDialog?.show(item.id)"
                    >
                      {{ t('tunnel.manageButton') }}
                    </button>
                    <button :disabled="!!busy" @click="openForwards(item)">{{ t('tunnel.forwardsButton') }}</button>
                    <button :disabled="!!busy" @click="openEdit(item)">{{ t('text.051836569928') }}</button>
                  </div>
                </div>
              </td>
            </tr>
          </tbody>
        </table>
        <p v-if="loaded && !loading && !items.length" class="empty-state">{{ t('tunnel.empty') }}</p>
        <p v-else-if="loaded && !loading && items.length && !filteredItems.length" class="empty-state">{{ t('tunnel.emptyFiltered') }}</p>
      </div>
    </section>

    <dialog ref="createDialog" class="small-dialog tunnel-create-dialog" :aria-label="t('tunnel.createTitle')" :data-theme="theme">
      <div class="dialog-heading">
        <div>
          <h2>{{ t('tunnel.createTitle') }}</h2>
          <p class="hint">{{ t('tunnel.createHint') }}</p>
        </div>
        <button class="close-button" :aria-label="t('feature.close')" @click="createDialog?.close()">×</button>
      </div>
      <form @submit.prevent="createTunnel">
        <div class="dialog-content">
          <label>
            {{ t('tunnel.osTypeLabel') }}
            <select v-model="form.os_type" :disabled="!!busy" data-create-tunnel-os>
              <option value="linux">Linux</option>
              <option value="windows">Windows</option>
            </select>
          </label>
          <label>
            {{ t('tunnel.nameLabel') }}
            <input
              v-model="form.name"
              required
              maxlength="64"
              autocomplete="off"
              :disabled="!!busy"
              :placeholder="t('tunnel.namePlaceholder')"
            />
          </label>
          <label>
            {{ t('tunnel.remarkLabel') }}
            <input
              v-model="form.remark"
              maxlength="500"
              autocomplete="off"
              :disabled="!!busy"
              :placeholder="t('tunnel.remarkPlaceholder')"
            />
          </label>
          <p v-if="createError" class="error" role="alert">{{ display(createError) }}</p>
        </div>
        <div class="dialog-footer">
          <button type="button" :disabled="!!busy" @click="createDialog?.close()">{{ t('text.2cd0f3be8738') }}</button>
          <button class="primary" :disabled="!!busy || !form.name.trim()">
            {{ display(busy === 'create' ? t('tunnel.creating') : t('tunnel.create')) }}
          </button>
        </div>
      </form>
    </dialog>

    <dialog
      ref="installDialog"
      class="tunnel-install-dialog"
      :aria-label="t('tunnel.installDialogTitle')"
      :data-theme="theme"
      @close="clearInstallDialog"
    >
      <div class="dialog-heading">
        <div>
          <h2>{{ t('tunnel.installDialogTitle') }}</h2>
          <p v-if="selectedItem" class="hint">{{ display(selectedItem.name) }} · {{ display(selectedItem.id) }}</p>
        </div>
        <button class="close-button" :aria-label="t('feature.close')" @click="closeInstallDialog">×</button>
      </div>
      <div v-if="selectedItem" class="dialog-content">
        <div class="tunnel-live-banner" :class="statusClass(selectedItem)" role="status">
          <span class="status-pill tunnel-status-pill" :class="statusClass(selectedItem)">
            <i></i>{{ display(statusLabel(selectedItem)) }}
          </span>
          <span v-if="selectedItem.online">
            {{ display(t('tunnel.liveConnectedDetail', [liveHostSummary(selectedItem), selectedItem.latency_ms ?? 0])) }}
          </span>
          <span v-else-if="selectedItem.enabled">
            {{ t('tunnel.liveWaitingDetail') }}
          </span>
          <span v-else>
            {{ t('tunnel.liveDisabledDetail') }}
          </span>
          <span v-if="selectedItem.bound_client_id" class="tunnel-bound-inline">
            <code>{{ display(t('tunnel.boundClientBadge', [selectedItem.bound_client_id])) }}</code>
            <button type="button" class="tunnel-unbind-chip" :disabled="!!busy" data-unbind-tunnel @click="unbindClient(selectedItem)">
              {{ t('tunnel.unbindClient') }}
            </button>
          </span>
          <button
            v-if="selectedItem.online && (selectedItem.os_type === 'windows' || installPlatform === 'windows') && selectedItem.vnc_installed !== false"
            type="button"
            class="tunnel-unbind-chip"
            :disabled="!!busy || !selectedItem.enabled"
            data-dialog-open-tunnel-vnc
            @click="openTunnelVNC(selectedItem)"
          >
            {{ t('vnc.openWindowButton') }}
          </button>
          <button
            v-if="selectedItem.online && (selectedItem.os_type === 'windows' || installPlatform === 'windows')"
            type="button"
            class="tunnel-unbind-chip"
            :disabled="!!busy || !hasVNCInstaller"
            :title="!hasVNCInstaller ? display(t('tunnel.noVncInstallerHint')) : undefined"
            data-dialog-install-vnc
            @click="runRemoteVNC(selectedItem, 'install', true)"
          >
            {{ display(busy === `vnc:${selectedItem.id}` ? t('tunnel.installingVnc') : t('tunnel.installVncButton')) }}
          </button>
          <button
            v-if="selectedItem.online && (selectedItem.os_type === 'windows' || installPlatform === 'windows')"
            type="button"
            class="tunnel-unbind-chip"
            :disabled="!!busy"
            data-dialog-uninstall-vnc
            @click="runRemoteVNC(selectedItem, 'uninstall', true)"
          >
            {{ t('tunnel.uninstallVncButton') }}
          </button>
          <button
            v-if="selectedItem.has_vnc_password"
            type="button"
            class="tunnel-unbind-chip"
            :disabled="!!busy"
            data-dialog-reveal-vnc-password
            @click="openVNCPasswordDialog(selectedItem)"
          >
            {{ t('tunnel.vncPasswordButton') }}
          </button>
        </div>

        <div class="tunnel-platform-tabs" role="tablist">
          <button
            type="button"
            role="tab"
            data-install-platform="linux"
            :aria-selected="installPlatform === 'linux'"
            :class="{ active: installPlatform === 'linux' }"
            @click="installPlatform = 'linux'"
          >{{ t('tunnel.platformLinux') }}</button>
          <button
            type="button"
            role="tab"
            data-install-platform="windows"
            :aria-selected="installPlatform === 'windows'"
            :class="{ active: installPlatform === 'windows' }"
            @click="installPlatform = 'windows'"
          >{{ t('tunnel.platformWindows') }}</button>
        </div>

        <p v-if="installPlatform === 'linux' && !availableArches.length" class="error" role="alert">{{ t('tunnel.noBinariesHint') }}</p>
        <p v-if="installPlatform === 'windows' && !hasWindowsBinary" class="error" role="alert">{{ t('tunnel.noWindowsBinariesHint') }}</p>

        <div class="tunnel-field-group">
          <label for="tunnel-server-url">{{ t('tunnel.serverUrlLabel') }}</label>
          <input
            id="tunnel-server-url"
            v-model="serverURL"
            type="url"
            autocomplete="off"
            spellcheck="false"
            placeholder="https://ssh.example.com"
            @input="saveTunnelOrigin(serverURL)"
            @change="saveTunnelOrigin(serverURL)"
          />
          <label v-if="suggestedOrigins.length" class="tunnel-origin-select-row" data-suggested-origins>
            <span>{{ t('tunnel.connectAddressLabel') }}</span>
            <select
              class="tunnel-origin-select"
              :value="suggestedOrigins.includes(serverURL.trim().replace(/\/+$/, '')) ? serverURL.trim().replace(/\/+$/, '') : ''"
              @change="const v = ($event.target as HTMLSelectElement).value; if (v) { serverURL = v; saveTunnelOrigin(v) }"
            >
              <option value="" disabled>{{ t('tunnel.connectAddressPick') }}</option>
              <option v-for="origin in suggestedOrigins" :key="origin" :value="origin">
                {{ display(origin) }}
              </option>
            </select>
          </label>
          <p class="hint">{{ t('tunnel.serverUrlHint') }}</p>
        </div>

        <div class="tunnel-options-row">
          <label v-if="installPlatform === 'windows'" class="inline-checkbox">
            <input v-model="winEnableSSH" type="checkbox" />
            {{ t('tunnel.windowsEnableSSH') }}
          </label>
          <label v-if="installPlatform === 'windows'" class="inline-checkbox">
            <input v-model="winEnableVNC" type="checkbox" />
            {{ t('tunnel.windowsEnableVNC') }}
          </label>
          <label class="inline-checkbox">
            <input v-model="allowAll" type="checkbox" />
            {{ t('tunnel.allowAllOption') }}
          </label>
          <label class="inline-checkbox">
            <input v-model="insecureTLS" type="checkbox" />
            {{ t('tunnel.insecureOption') }}
          </label>
        </div>

        <div class="tunnel-command-block">
          <div class="tunnel-command-header">
            <strong>{{ display(installPlatform === 'windows' ? (winShell === 'cmd' ? t('tunnel.windowsCmdInstallCommandTitle') : t('tunnel.windowsInstallCommandTitle')) : t('tunnel.installCommandTitle')) }}</strong>
            <div class="tunnel-command-actions">
              <label
                v-if="installPlatform === 'windows'"
                class="tunnel-inline-opt"
                data-win-install-vnc
              >
                <input v-model="winEnableVNC" type="checkbox" />
                <span>{{ t('tunnel.cmdInstallVncOption') }}</span>
              </label>
              <div
                v-if="installPlatform === 'windows'"
                class="tunnel-shell-tabs"
                role="tablist"
                :aria-label="t('tunnel.windowsShellLabel')"
              >
                <button
                  type="button"
                  role="tab"
                  :class="{ active: winShell === 'powershell' }"
                  :aria-selected="winShell === 'powershell'"
                  data-win-install-shell="powershell"
                  @click="setWinShell('powershell')"
                >PowerShell</button>
                <button
                  type="button"
                  role="tab"
                  :class="{ active: winShell === 'cmd' }"
                  :aria-selected="winShell === 'cmd'"
                  data-win-install-shell="cmd"
                  @click="setWinShell('cmd')"
                >CMD</button>
              </div>
              <button type="button" class="primary" @click="copyValue(installCommand, 'tunnel.installCopied')">
                {{ t('tunnel.copyCommand') }}
              </button>
            </div>
          </div>
          <pre class="tunnel-command-code"><code>{{ display(installCommand) }}</code></pre>
          <p class="hint">{{ display(installPlatform === 'windows' ? (winShell === 'cmd' ? t('tunnel.windowsCmdInstallHint') : t('tunnel.windowsInstallHint')) : t('tunnel.installCommandHint')) }}</p>
        </div>

        <section class="tunnel-service-guide" :aria-label="t('tunnel.serviceGuideTitle')">
          <div class="tunnel-service-guide-head">
            <strong>{{ t('tunnel.serviceGuideTitle') }}</strong>
            <code class="tunnel-service-name">{{ display(serviceName) }}</code>
          </div>
          <p class="hint">{{ display(installPlatform === 'windows' ? (winShell === 'cmd' ? t('tunnel.windowsCmdServiceGuideHint') : t('tunnel.windowsServiceGuideHint')) : t('tunnel.serviceGuideHint')) }}</p>
          <div class="tunnel-manage-list">
            <div v-for="entry in manageCommands" :key="entry.key" class="tunnel-manage-row">
              <span class="tunnel-manage-label">{{ display(manageCommandLabel(entry.key)) }}</span>
              <code class="tunnel-manage-cmd">{{ display(entry.command) }}</code>
              <button type="button" @click="copyValue(entry.command, 'tunnel.commandCopied')">
                {{ t('tunnel.copyShort') }}
              </button>
            </div>
          </div>
        </section>

        <div class="tunnel-field-group">
          <label for="tunnel-token-secret">{{ t('tunnel.tokenLabel') }}</label>
          <div class="input-action">
            <input
              id="tunnel-token-secret"
              :type="showToken ? 'text' : 'password'"
              :value="revealedToken"
              readonly
              autocomplete="off"
            />
            <button type="button" @click="showToken = !showToken">
              {{ display(showToken ? t('tunnel.hideToken') : t('tunnel.showToken')) }}
            </button>
            <button type="button" @click="copyValue(revealedToken, 'tunnel.tokenCopied')">
              {{ t('tunnel.copyToken') }}
            </button>
            <button type="button" :disabled="!!busy" @click="rotateToken(selectedItem)">
              {{ t('tunnel.rotateToken') }}
            </button>
          </div>
        </div>

        <details class="tunnel-advanced-commands">
          <summary>{{ t('tunnel.moreCommands') }}</summary>
          <div class="tunnel-command-block">
            <div class="tunnel-command-header">
              <strong>{{ t('tunnel.foregroundCommandTitle') }}</strong>
              <button type="button" @click="copyValue(foregroundCommand, 'tunnel.commandCopied')">
                {{ t('tunnel.copyCommand') }}
              </button>
            </div>
            <pre class="tunnel-command-code"><code>{{ display(foregroundCommand) }}</code></pre>
          </div>
          <div class="tunnel-command-block">
            <div class="tunnel-command-header">
              <strong>{{ t('tunnel.uninstallCommandTitle') }}</strong>
              <div class="tunnel-command-actions">
                <label
                  v-if="installPlatform === 'windows'"
                  class="tunnel-inline-opt"
                  data-win-uninstall-vnc
                >
                  <input v-model="winUninstallVNC" type="checkbox" />
                  <span>{{ t('tunnel.cmdUninstallVncOption') }}</span>
                </label>
                <div
                  v-if="installPlatform === 'windows'"
                  class="tunnel-shell-tabs"
                  role="tablist"
                  :aria-label="t('tunnel.windowsShellLabel')"
                >
                  <button
                    type="button"
                    role="tab"
                    :class="{ active: winShell === 'powershell' }"
                    :aria-selected="winShell === 'powershell'"
                    data-win-uninstall-shell="powershell"
                    @click="setWinShell('powershell')"
                  >PowerShell</button>
                  <button
                    type="button"
                    role="tab"
                    :class="{ active: winShell === 'cmd' }"
                    :aria-selected="winShell === 'cmd'"
                    data-win-uninstall-shell="cmd"
                    @click="setWinShell('cmd')"
                  >CMD</button>
                </div>
                <button type="button" @click="copyValue(uninstallCommand, 'tunnel.commandCopied')">
                  {{ t('tunnel.copyCommand') }}
                </button>
              </div>
            </div>
            <pre class="tunnel-command-code" data-uninstall-command-code><code>{{ display(uninstallCommand) }}</code></pre>
          </div>
        </details>

        <p v-if="dialogNotice" class="notice" role="status">{{ display(dialogNotice) }}</p>
        <p v-if="dialogError" class="error" role="alert">{{ display(dialogError) }}</p>
      </div>
      <div class="dialog-footer">
        <button type="button" @click="refresh()">{{ t('layout.refresh') }}</button>
        <button type="button" @click="closeInstallDialog">{{ t('text.3fd47edce45b') }}</button>
      </div>
    </dialog>

    <dialog
      ref="forwardsDialog"
      class="tunnel-forwards-dialog"
      :aria-label="t('tunnel.forwardsDialogTitle')"
      :data-theme="theme"
      @close="clearForwardsDialog"
    >
      <div class="dialog-heading">
        <div>
          <h2>{{ t('tunnel.forwardsDialogTitle') }}</h2>
          <p v-if="forwardsTunnel" class="hint">{{ display(forwardsTunnel.name) }} · {{ t('tunnel.forwardsDialogSubtitle') }}</p>
        </div>
        <button class="close-button" :aria-label="t('feature.close')" @click="closeForwardsDialog">×</button>
      </div>
      <div v-if="forwardsTunnel" class="dialog-content">
        <div class="tunnel-live-banner" :class="statusClass(forwardsTunnel)" role="status">
          <span class="status-pill tunnel-status-pill" :class="statusClass(forwardsTunnel)">
            <i></i>{{ display(statusLabel(forwardsTunnel)) }}
          </span>
          <span>
            {{ display(forwardsTunnel.online ? t('tunnel.forwardsLiveOnline') : t('tunnel.forwardsLiveOffline')) }}
          </span>
        </div>

        <form class="tunnel-forward-form" @submit.prevent="saveForward">
          <label>
            {{ t('tunnel.forwardNameLabel') }}
            <input
              v-model="forwardForm.name"
              required
              maxlength="64"
              autocomplete="off"
              :disabled="!!forwardBusy"
              :placeholder="t('tunnel.forwardNamePlaceholder')"
            />
          </label>
          <label>
            {{ t('tunnel.forwardRemoteHostLabel') }}
            <input
              v-model="forwardForm.remote_host"
              required
              maxlength="253"
              autocomplete="off"
              :disabled="!!forwardBusy"
              placeholder="127.0.0.1"
            />
          </label>
          <label>
            {{ t('tunnel.forwardRemotePortLabel') }}
            <input
              v-model.number="forwardForm.remote_port"
              type="number"
              min="1"
              max="65535"
              required
              :disabled="!!forwardBusy"
            />
          </label>
          <label>
            {{ t('tunnel.forwardListenScopeLabel') }}
            <select v-model="forwardForm.listen_scope" :disabled="!!forwardBusy">
              <option value="local">{{ t('tunnel.forwardScopeLocal') }}</option>
              <option value="lan">{{ t('tunnel.forwardScopeLan') }}</option>
            </select>
          </label>
          <label>
            {{ t('tunnel.forwardListenPortLabel') }}
            <input
              v-model.number="forwardForm.listen_port"
              type="number"
              min="1"
              max="65535"
              required
              :disabled="!!forwardBusy"
            />
          </label>
          <div class="tunnel-forward-form-actions">
            <label class="inline-checkbox">
              <input v-model="forwardForm.enabled" type="checkbox" :disabled="!!forwardBusy" />
              {{ t('tunnel.forwardEnabledLabel') }}
            </label>
            <div class="row-actions">
              <button v-if="forwardForm.id" type="button" :disabled="!!forwardBusy" @click="resetForwardForm">
                {{ t('text.2cd0f3be8738') }}
              </button>
              <button class="primary" :disabled="!!forwardBusy || !forwardForm.name.trim()">
                {{ display(forwardForm.id ? t('text.f5dede740ee0') : t('tunnel.forwardAddButton')) }}
              </button>
            </div>
          </div>
        </form>

        <p v-if="forwardsNotice" class="notice" role="status">{{ display(forwardsNotice) }}</p>
        <p v-if="forwardsError" class="error" role="alert">{{ display(forwardsError) }}</p>

        <div class="table-scroll">
          <table>
            <thead>
              <tr>
                <th>{{ t('tunnel.forwardColName') }}</th>
                <th>{{ t('tunnel.forwardColRoute') }}</th>
                <th>{{ t('tunnel.colStatus') }}</th>
                <th class="actions-heading">{{ t('text.ed31fbb483ee') }}</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="rule in forwards" :key="rule.id">
                <td><strong>{{ display(rule.name) }}</strong></td>
                <td>
                  <div class="tunnel-route-cell">
                    <code>{{ display(`${rule.remote_host}:${rule.remote_port}`) }}</code>
                    <span class="muted">→</span>
                    <code>{{ display(`${rule.listen_host}:${rule.listen_port}`) }}</code>
                  </div>
                </td>
                <td>
                  <div class="tunnel-forward-status-cell">
                    <span class="status-pill tunnel-status-pill" :class="forwardStatusClass(rule)">
                      <i></i>{{ display(forwardStatusLabel(rule)) }}
                    </span>
                    <small v-if="rule.status === 'running' && rule.connections > 0" class="muted">
                      {{ display(t('tunnel.forwardConnections', [rule.connections])) }}
                    </small>
                    <small v-if="rule.error" class="error">{{ display(rule.error) }}</small>
                  </div>
                </td>
                <td>
                  <div class="row-actions">
                    <button type="button" :disabled="!!forwardBusy" @click="toggleForward(rule)">
                      {{ display(rule.enabled ? t('tunnel.disable') : t('tunnel.enable')) }}
                    </button>
                    <button type="button" :disabled="!!forwardBusy" @click="editForward(rule)">
                      {{ t('text.051836569928') }}
                    </button>
                    <button type="button" class="danger-text" :disabled="!!forwardBusy" @click="deleteForward(rule)">
                      {{ t('text.2f9daa828907') }}
                    </button>
                  </div>
                </td>
              </tr>
            </tbody>
          </table>
          <p v-if="forwardsLoaded && !forwardsLoading && !forwards.length" class="empty-state">
            {{ t('tunnel.forwardsEmpty') }}
          </p>
        </div>
      </div>
      <div class="dialog-footer">
        <button type="button" :disabled="forwardsLoading" @click="loadForwards(forwardsTunnelID)">{{ t('layout.refresh') }}</button>
        <button type="button" @click="closeForwardsDialog">{{ t('text.3fd47edce45b') }}</button>
      </div>
    </dialog>

    <dialog ref="editDialog" class="small-dialog" :aria-label="t('tunnel.editTitle')" :data-theme="theme">
      <div class="dialog-heading">
        <h2>{{ t('tunnel.editTitle') }}</h2>
        <button class="close-button" :aria-label="t('feature.close')" @click="editDialog?.close()">×</button>
      </div>
      <form @submit.prevent="saveEdit">
        <div class="dialog-content">
          <label>
            {{ t('tunnel.osTypeLabel') }}
            <select v-model="editForm.os_type" :disabled="!!busy">
              <option value="linux">Linux</option>
              <option value="windows">Windows</option>
            </select>
          </label>
          <label>
            {{ t('tunnel.nameLabel') }}
            <input v-model="editForm.name" required maxlength="64" :disabled="!!busy" />
          </label>
          <label>
            {{ t('tunnel.remarkLabel') }}
            <input v-model="editForm.remark" maxlength="500" :disabled="!!busy" />
          </label>
          <label class="inline-checkbox">
            <input v-model="editForm.enabled" type="checkbox" :disabled="!!busy" />
            {{ t('tunnel.enabledLabel') }}
          </label>
          <p v-if="editError" class="error" role="alert">{{ display(editError) }}</p>
        </div>
        <div class="dialog-footer">
          <button type="button" :disabled="!!busy" @click="editDialog?.close()">{{ t('text.2cd0f3be8738') }}</button>
          <button class="primary" :disabled="!!busy || !editForm.name.trim()">{{ t('text.f5dede740ee0') }}</button>
        </div>
      </form>
    </dialog>

    <dialog ref="vncInstallDialog" class="small-dialog vnc-install-dialog" :aria-label="display(vncInstallState.mode === 'uninstall' ? t('tunnel.uninstallVncTitle') : t('tunnel.installVncTitle'))" :data-theme="theme" data-vnc-install-dialog @cancel.prevent="closeVncInstallDialog">
      <div class="dialog-heading">
        <div>
          <h2>{{ display(vncInstallState.mode === 'uninstall' ? t('tunnel.uninstallVncTitle') : t('tunnel.installVncTitle')) }}</h2>
          <p v-if="vncInstallState.tunnel" class="hint">{{ display(vncInstallState.tunnel.name) }}</p>
        </div>
        <button class="close-button" :disabled="vncInstallState.status === 'running'" :aria-label="t('feature.close')" @click="closeVncInstallDialog">×</button>
      </div>
      <div class="dialog-content vnc-install-body">
        <div v-if="vncInstallState.status === 'running'" class="vnc-install-status is-running" role="status">
          <span class="vnc-install-spinner" aria-hidden="true" />
          <div>
            <strong>{{ display(vncInstallState.message) }}</strong>
            <p class="hint">{{ display(t('tunnel.installVncElapsed', [vncInstallState.elapsed])) }}</p>
          </div>
        </div>
        <div v-else-if="vncInstallState.status === 'success'" class="vnc-install-status is-success" role="status">
          <span class="vnc-install-icon" aria-hidden="true">✓</span>
          <div>
            <strong>{{ display(vncInstallState.mode === 'uninstall' ? t('tunnel.uninstallVncDoneHeading') : t('tunnel.installVncDoneHeading')) }}</strong>
            <p>{{ display(vncInstallState.message) }}</p>
          </div>
        </div>
        <div v-else-if="vncInstallState.status === 'error'" class="vnc-install-status is-error" role="alert">
          <span class="vnc-install-icon" aria-hidden="true">!</span>
          <div>
            <strong>{{ display(vncInstallState.mode === 'uninstall' ? t('tunnel.uninstallVncErrorHeading') : t('tunnel.installVncErrorHeading')) }}</strong>
            <p>{{ display(vncInstallState.message) }}</p>
          </div>
        </div>
        <pre v-if="vncInstallState.output" class="vnc-install-log">{{ display(vncInstallState.output) }}</pre>
      </div>
      <div class="dialog-footer">
        <button
          v-if="vncInstallState.status === 'error' && vncInstallState.tunnel"
          type="button"
          :disabled="!!busy"
          @click="runRemoteVNC(vncInstallState.tunnel, vncInstallState.mode, false, true)"
        >
          {{ t('tunnel.installVncRetry') }}
        </button>
        <button
          v-if="vncInstallState.status === 'success' && vncInstallState.mode === 'install' && vncInstallState.tunnel"
          type="button"
          class="primary"
          @click="openTunnelVNC(vncInstallState.tunnel)"
        >
          {{ t('vnc.openWindowButton') }}
        </button>
        <button type="button" :disabled="vncInstallState.status === 'running'" @click="closeVncInstallDialog">
          {{ t('feature.close') }}
        </button>
      </div>
    </dialog>

    <dialog ref="vncPasswordDialog" class="small-dialog vnc-password-dialog" :aria-label="t('tunnel.vncPasswordTitle')" :data-theme="theme" data-vnc-password-dialog @close="vncPasswordState.password = ''; vncPasswordState.visible = false">
      <div class="dialog-heading">
        <div>
          <h2>{{ t('tunnel.vncPasswordTitle') }}</h2>
          <p v-if="vncPasswordState.tunnel" class="hint">{{ display(vncPasswordState.tunnel.name) }}</p>
        </div>
        <button class="close-button" :aria-label="t('feature.close')" @click="closeVNCPasswordDialog">×</button>
      </div>
      <div class="dialog-content vnc-install-body">
        <p class="hint">{{ t('tunnel.vncPasswordHint') }}</p>
        <p v-if="vncPasswordState.loading" class="hint" role="status">{{ t('text.70b429a7bba7') }}</p>
        <p v-else-if="vncPasswordState.error" class="error" role="alert">{{ display(vncPasswordState.error) }}</p>
        <div v-else-if="vncPasswordState.password" class="vnc-password-box">
          <code data-vnc-password-value>{{ display(vncPasswordState.visible ? vncPasswordState.password : '••••••••') }}</code>
          <div class="vnc-password-actions">
            <button type="button" data-toggle-vnc-password @click="vncPasswordState.visible = !vncPasswordState.visible">
              {{ display(vncPasswordState.visible ? t('setup.hidePassword') : t('setup.showPassword')) }}
            </button>
            <button type="button" class="primary" data-copy-vnc-password @click="copyManagedVNCPassword">
              {{ t('tunnel.copyShort') }}
            </button>
          </div>
        </div>
        <p v-else class="hint">{{ t('tunnel.vncPasswordEmpty') }}</p>
      </div>
      <div class="dialog-footer">
        <button type="button" @click="closeVNCPasswordDialog">{{ t('feature.close') }}</button>
      </div>
    </dialog>
    <TunnelQuickManageDialog
      ref="quickManageDialog"
      :theme="theme"
      :allow-install-guide="true"
      :allow-delete="true"
      @updated="void refresh(true); emit('updated')"
      @copied="emit('copied', $event)"
      @open-install="viewInstall($event)"
    />
  </section>
</template>

<style scoped>
.tunnel-list-toolbar {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 10px 14px;
}

.tunnel-toolbar-title {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
  min-width: 0;
}

.tunnel-heartbeat-hint {
  font-size: 11.5px;
  white-space: nowrap;
}

.tunnel-filter-bar {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
  flex: 1 1 360px;
  justify-content: flex-end;
}

.tunnel-search-input {
  flex: 0 1 260px;
  min-width: 180px;
}

.tunnel-filter-select {
  width: auto;
  min-width: 112px;
}

.tunnel-filter-clear {
  white-space: nowrap;
}

.tunnel-index-heading,
.tunnel-index-cell {
  text-align: center;
  white-space: nowrap;
  color: var(--text-muted, var(--muted));
  font-variant-numeric: tabular-nums;
}

.tunnel-name-head {
  display: inline-flex;
  align-items: center;
  gap: 6px;
}

.tunnel-os-tag {
  padding: 1px 6px;
  border-radius: 4px;
  font-size: 10.5px;
  font-weight: 600;
  line-height: 1.4;
  border: 1px solid var(--border);
  color: var(--muted);
}

.tunnel-os-tag.is-win {
  color: #2563eb;
  border-color: rgba(37, 99, 235, 0.35);
  background: rgba(37, 99, 235, 0.08);
}

.tunnel-create-form label {
  display: flex;
  flex-direction: column;
  gap: 4px;
  font-size: 12px;
  font-weight: 500;
}

.tunnel-inline-error {
  margin: 0 14px 12px;
}

.tunnel-name-cell,
.tunnel-heartbeat-cell,
.tunnel-client-cell {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
}

.tunnel-row-actions {
  display: flex;
  flex-direction: column;
  align-items: flex-end;
  gap: 5px;
}

.tunnel-action-row {
  display: flex;
  flex-wrap: wrap;
  justify-content: flex-end;
  gap: 5px;
}

.tunnel-action-row button {
  padding: 3px 8px;
  font-size: 11.5px;
  line-height: 1.35;
  min-height: 25px;
  white-space: nowrap;
}

.tunnel-client-top {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
}

.tunnel-lan-ip {
  font-size: 11px;
  padding: 1px 6px;
  border-radius: 6px;
  background: var(--accent-soft, rgba(59, 91, 253, 0.1));
  color: var(--accent-text, var(--accent));
}

.tunnel-service-guide {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 10px 12px;
  border-radius: 8px;
  border: 1px solid var(--border-subtle);
  background: var(--bg-subtle);
}

.tunnel-service-guide-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  flex-wrap: wrap;
  font-size: 12.5px;
}

.tunnel-service-name {
  font-size: 11.5px;
  color: var(--text-muted);
}

.tunnel-manage-list {
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.tunnel-manage-row {
  display: grid;
  grid-template-columns: 76px minmax(0, 1fr) auto;
  gap: 8px;
  align-items: center;
}

.tunnel-manage-label {
  font-size: 12px;
  color: var(--text-muted);
  white-space: nowrap;
}

.tunnel-manage-cmd {
  font-size: 11.5px;
  padding: 4px 8px;
  border-radius: 6px;
  background: var(--bg-surface);
  border: 1px solid var(--border-subtle);
  overflow-x: auto;
  white-space: nowrap;
}

.tunnel-prefix {
  font-size: 11px;
  color: var(--text-muted);
}

.tunnel-status-pill.is-online {
  background: var(--success-soft, rgba(16, 185, 129, 0.14));
  color: var(--success-text, #047857);
  border-color: var(--success-border, rgba(16, 185, 129, 0.35));
}

.tunnel-status-pill.is-pending {
  background: var(--warning-soft, rgba(245, 158, 11, 0.14));
  color: var(--warning-text, #b45309);
  border-color: var(--warning-border, rgba(245, 158, 11, 0.35));
}

.tunnel-status-pill.is-offline {
  background: var(--danger-soft, rgba(239, 68, 68, 0.12));
  color: var(--danger-text, #b91c1c);
  border-color: var(--danger-border, rgba(239, 68, 68, 0.3));
}

.tunnel-install-dialog,
.tunnel-forwards-dialog {
  width: min(820px, calc(100vw - 24px));
  max-height: 90dvh;
  overflow: hidden;
}

.tunnel-install-dialog[open],
.tunnel-forwards-dialog[open] {
  display: flex;
  flex-direction: column;
}

.tunnel-install-dialog .dialog-content,
.tunnel-forwards-dialog .dialog-content {
  overflow: auto;
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.tunnel-forward-form {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 10px;
  padding: 12px;
  border-radius: 8px;
  border: 1px solid var(--border-subtle);
  background: var(--bg-subtle);
}

.tunnel-forward-form label {
  display: flex;
  flex-direction: column;
  gap: 4px;
  font-size: 12px;
  font-weight: 500;
}

.tunnel-forward-form-actions {
  grid-column: 1 / -1;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  flex-wrap: wrap;
}

.tunnel-route-cell {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
  font-size: 12px;
}

.tunnel-forward-status-cell {
  display: flex;
  flex-direction: column;
  gap: 3px;
}

.tunnel-live-banner {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 10px;
  padding: 10px 12px;
  border-radius: 8px;
  border: 1px solid var(--border-subtle);
  background: var(--bg-subtle);
  font-size: 12.5px;
}

.tunnel-live-banner.is-online {
  border-color: var(--success-border, rgba(16, 185, 129, 0.35));
  background: var(--success-soft, rgba(16, 185, 129, 0.08));
}

.tunnel-field-group {
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.tunnel-field-group label {
  font-size: 12px;
  font-weight: 500;
}

.tunnel-options-row {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(260px, 1fr));
  gap: 8px 14px;
  padding: 10px 12px;
  border-radius: 8px;
  border: 1px solid var(--border);
  background: var(--bg-subtle, var(--panel));
}

.inline-checkbox {
  display: inline-flex;
  flex-direction: row;
  align-items: center;
  gap: 8px;
  margin: 0;
  font-size: 13px;
  font-weight: 450;
  color: var(--text);
  cursor: pointer;
  user-select: none;
}

.inline-checkbox input[type='checkbox'] {
  width: 15px;
  height: 15px;
  min-width: 15px;
  margin: 0;
  flex-shrink: 0;
  accent-color: var(--accent, #2563eb);
  cursor: pointer;
}

.tunnel-command-block {
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.tunnel-command-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  flex-wrap: wrap;
  font-size: 12.5px;
}

.tunnel-command-actions {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}

.tunnel-inline-opt {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  margin: 0;
  font-size: 12px;
  font-weight: 500;
  color: var(--text-muted);
  cursor: pointer;
  user-select: none;
  white-space: nowrap;
}

.tunnel-inline-opt input[type='checkbox'] {
  width: 14px;
  height: 14px;
  min-width: 14px;
  margin: 0;
  accent-color: var(--accent, #2563eb);
  cursor: pointer;
}

.tunnel-shell-tabs {
  display: inline-flex;
  align-items: center;
  gap: 2px;
  padding: 2px;
  border-radius: 6px;
  border: 1px solid var(--border-subtle);
  background: var(--bg-subtle);
}

.tunnel-shell-tabs button {
  border: 0;
  background: transparent;
  color: var(--text-muted);
  font-size: 12px;
  font-weight: 500;
  padding: 3px 9px;
  border-radius: 4px;
  cursor: pointer;
}

.tunnel-shell-tabs button:hover {
  color: var(--text);
}

.tunnel-shell-tabs button.active {
  background: var(--panel, var(--bg-surface, #fff));
  color: var(--accent, #2563eb);
  box-shadow: 0 1px 2px rgba(0, 0, 0, 0.06);
}

.tunnel-command-code {
  margin: 0;
  padding: 10px 12px;
  border-radius: 8px;
  background: var(--bg-subtle);
  border: 1px solid var(--border-subtle);
  font-size: 12px;
  line-height: 1.5;
  white-space: pre-wrap;
  word-break: break-all;
  user-select: all;
}

.tunnel-advanced-commands {
  border-top: 1px solid var(--border-subtle);
  padding-top: 10px;
}

.tunnel-advanced-commands summary {
  cursor: pointer;
  font-size: 12.5px;
  font-weight: 500;
  color: var(--text-muted);
  margin-bottom: 8px;
}

.tunnel-advanced-commands .tunnel-command-block + .tunnel-command-block {
  margin-top: 10px;
}

.input-action {
  display: flex;
  gap: 6px;
  align-items: center;
  flex-wrap: wrap;
}

.input-action input {
  flex: 1 1 220px;
  min-width: 0;
}

.tunnel-bound-inline {
  margin-left: auto;
  display: inline-flex;
  align-items: center;
  gap: 6px;
}

.tunnel-unbind-chip {
  padding: 1px 6px;
  font-size: 11px;
  line-height: 1.3;
  border-radius: 4px;
  border: 1px solid var(--border);
  background: transparent;
  color: var(--muted);
  cursor: pointer;
}

.tunnel-unbind-chip:hover {
  color: var(--accent, #2563eb);
  border-color: var(--accent, #2563eb);
}

.tunnel-platform-tabs {
  display: inline-flex;
  gap: 4px;
  padding: 3px;
  border-radius: 8px;
  border: 1px solid var(--border);
  background: var(--surface-subtle, var(--panel));
  width: fit-content;
}

.tunnel-platform-tabs button {
  padding: 5px 12px;
  border-radius: 6px;
  border: none;
  background: transparent;
  color: var(--muted);
  font-size: 13px;
  cursor: pointer;
}

.tunnel-platform-tabs button.active {
  background: var(--accent, #2563eb);
  color: #fff;
}

@media (max-width: 780px) {
  .tunnel-create-form,
  .tunnel-forward-form {
    grid-template-columns: 1fr;
  }
}

.vnc-install-body {
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.vnc-install-status {
  display: flex;
  align-items: flex-start;
  gap: 10px;
  padding: 12px;
  border-radius: var(--radius-sm);
  border: 1px solid var(--border-subtle);
  background: var(--bg-subtle);
}

.vnc-install-status p {
  margin: 4px 0 0;
  font-size: 12.5px;
  word-break: break-word;
}

.vnc-install-status.is-success {
  border-color: var(--success-border);
  background: var(--success-bg);
  color: var(--success-text);
}

.vnc-install-status.is-error {
  border-color: var(--danger-border);
  background: var(--danger-bg);
  color: var(--danger-text);
}

.vnc-install-icon {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 22px;
  height: 22px;
  border-radius: 50%;
  font-size: 13px;
  font-weight: 700;
  flex-shrink: 0;
  background: currentColor;
  color: var(--bg-surface);
}

.vnc-install-spinner {
  width: 18px;
  height: 18px;
  border: 2px solid var(--border-default);
  border-top-color: var(--accent);
  border-radius: 50%;
  flex-shrink: 0;
  margin-top: 2px;
  animation: vnc-spin 0.8s linear infinite;
}

@keyframes vnc-spin {
  to {
    transform: rotate(360deg);
  }
}

.vnc-install-log {
  margin: 0;
  padding: 10px 12px;
  border-radius: var(--radius-xs);
  border: 1px solid var(--border-subtle);
  background: var(--bg-canvas);
  color: var(--text-secondary);
  font-family: var(--font-mono);
  font-size: 11.5px;
  line-height: 1.5;
  max-height: 180px;
  overflow: auto;
  white-space: pre-wrap;
  word-break: break-word;
}

.vnc-password-box {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  padding: 10px 12px;
  border-radius: var(--radius-sm);
  border: 1px solid var(--border-default);
  background: var(--bg-subtle);
}

.vnc-password-box code {
  font-family: var(--font-mono);
  font-size: 15px;
  font-weight: 600;
  letter-spacing: 0.06em;
  color: var(--text-primary);
}

.vnc-password-actions {
  display: flex;
  align-items: center;
  gap: 6px;
}

.tunnel-origin-select-row {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-top: 6px;
  font-size: 12px;
  color: var(--text-secondary);
}

.tunnel-origin-select-row span {
  white-space: nowrap;
  flex-shrink: 0;
}

.tunnel-origin-select {
  flex: 1 1 auto;
  min-width: 0;
  padding: 5px 8px;
  border-radius: var(--radius-xs);
  border: 1px solid var(--border-default);
  background: var(--bg-surface);
  color: var(--text-primary);
  font-size: 12px;
}
</style>
