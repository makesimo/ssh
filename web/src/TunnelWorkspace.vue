<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, reactive, ref, watch } from 'vue'
import { api } from './api'
import { display, formatDate, msg, t } from './i18n'
import { copyText } from './relay-access'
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
  tunnelServiceName,
  type Tunnel,
  type TunnelCreateResult,
  type TunnelForward,
  type TunnelListResponse,
} from './tunnels'

const props = defineProps<{ active: boolean }>()
const emit = defineEmits<{ copied: [message: string]; updated: [] }>()

const items = ref<Tunnel[]>([])
const availableArches = ref<string[]>([])
const availablePlatforms = ref<string[]>([])
const serverOrigin = ref('')
const loading = ref(false)
const loaded = ref(false)
const busy = ref('')
const pageError = ref('')
const pageNotice = ref('')
const createError = ref('')
const form = reactive({ name: '', remark: '' })

const installDialog = ref<HTMLDialogElement>()
const selectedID = ref('')
const revealedToken = ref('')
const showToken = ref(false)
const serverURL = ref(defaultTunnelServerURL())
const installPlatform = ref<'linux' | 'windows'>('linux')
const winEnableSSH = ref(true)
const winEnableVNC = ref(true)
const allowAll = ref(false)
const insecureTLS = ref(false)
const dialogError = ref('')
const dialogNotice = ref('')

const editDialog = ref<HTMLDialogElement>()
const editForm = reactive({ id: '', name: '', remark: '', enabled: true, revision: 0 })
const editError = ref('')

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

const hasWindowsBinary = computed(() => availablePlatforms.value.some(p => p.startsWith('windows/')))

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
    })
  }
  return buildTunnelUninstallCommand({
    serverURL: serverURL.value,
    token: revealedToken.value,
    tunnelID: selectedItem.value.id,
    insecure: insecureTLS.value,
  })
})

const serviceName = computed(() => (selectedItem.value ? tunnelServiceName(selectedItem.value.id) : ''))
const manageCommands = computed(() =>
  selectedItem.value
    ? installPlatform.value === 'windows'
      ? buildWindowsTunnelManageCommands(selectedItem.value.id)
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

function errorText(error: unknown, fallback: Parameters<typeof msg>[0]) {
  return error instanceof Error ? error.message : msg(fallback)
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
    serverOrigin.value = result.server_origin || ''
    if (!serverURL.value.trim() || serverURL.value === 'http://127.0.0.1:8080') {
      serverURL.value = defaultTunnelServerURL(result.server_origin)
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
  if (!window.confirm(display(msg('tunnel.forwardDeleteConfirm', [item.name])))) return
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
      enabled: true,
    })
    form.name = ''
    form.remark = ''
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

async function revealToken(item: Tunnel): Promise<string> {
  const result = await api<{ token: string }>(`/tunnels/${encodeURIComponent(item.id)}/reveal`, 'POST', {})
  return result.token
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

async function copyInstallFor(item: Tunnel) {
  busy.value = `copy:${item.id}`
  pageError.value = ''
  try {
    const token = await revealToken(item)
    const cmd = buildTunnelInstallCommand({
      serverURL: serverURL.value || defaultTunnelServerURL(serverOrigin.value),
      token,
      tunnelID: item.id,
      allowAll: allowAll.value,
      insecure: insecureTLS.value,
    })
    try {
      await copyText(cmd)
      emit('copied', msg('tunnel.installCopied'))
    } catch (error) {
      await openInstallDialog(item, token, errorText(error, 'text.753d8bb0da99'))
    }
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

async function rotateToken(item: Tunnel) {
  if (!window.confirm(display(msg('tunnel.rotateConfirm', [item.name])))) return
  busy.value = `rotate:${item.id}`
  pageError.value = ''
  dialogError.value = ''
  dialogNotice.value = ''
  try {
    const result = await api<TunnelCreateResult>(`/tunnels/${encodeURIComponent(item.id)}/rotate`, 'POST', {})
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
    await api<{ item: Tunnel }>(`/tunnels/${encodeURIComponent(item.id)}`, 'PUT', {
      name: item.name,
      remark: item.remark || '',
      enabled: !item.enabled,
      revision: item.revision,
    })
    await refresh()
    emit('updated')
    pageNotice.value = msg(!item.enabled ? 'tunnel.enabledNotice' : 'tunnel.disabledNotice', [item.name])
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

async function removeTunnel(item: Tunnel) {
  if (!window.confirm(display(msg('tunnel.deleteConfirm', [item.name])))) return
  busy.value = `delete:${item.id}`
  pageError.value = ''
  pageNotice.value = ''
  try {
    await api(`/tunnels/${encodeURIComponent(item.id)}`, 'DELETE')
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
  closeInstallDialog()
  closeForwardsDialog()
  editDialog.value?.close()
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
  clearInstallDialog()
})

defineExpose({ close, refresh })
</script>

<template>
  <section v-show="active" class="tunnel-workspace">
    <div class="page-heading">
      <div>
        <h1>{{ t('tunnel.nav') }}</h1>
        <p class="muted">{{ t('tunnel.subtitle') }}</p>
      </div>
      <div class="page-heading-actions">
        <button :disabled="loading" @click="refresh()">{{ t('text.42cd98937e2d') }}</button>
      </div>
    </div>

    <div v-if="pageNotice" class="notice" role="status">
      <span>{{ display(pageNotice) }}</span>
      <button :aria-label="t('text.d301bc125833')" @click="pageNotice = ''">×</button>
    </div>
    <p v-if="pageError" class="error" role="alert">{{ display(pageError) }}</p>

    <section class="connection-list tunnel-create-card" :aria-label="t('tunnel.createTitle')">
      <div class="list-toolbar">
        <strong>{{ t('tunnel.createTitle') }}</strong>
        <span class="hint">{{ t('tunnel.createHint') }}</span>
      </div>
      <form class="tunnel-create-form" @submit.prevent="createTunnel">
        <label class="tunnel-name-field">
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
        <label class="tunnel-remark-field">
          {{ t('tunnel.remarkLabel') }}
          <input
            v-model="form.remark"
            maxlength="500"
            autocomplete="off"
            :disabled="!!busy"
            :placeholder="t('tunnel.remarkPlaceholder')"
          />
        </label>
        <div class="tunnel-create-action">
          <button class="primary" :disabled="!!busy || !form.name.trim()">
            {{ display(busy === 'create' ? t('tunnel.creating') : t('tunnel.create')) }}
          </button>
        </div>
      </form>
      <p v-if="createError" class="error tunnel-inline-error" role="alert">{{ display(createError) }}</p>
    </section>

    <section class="connection-list" :aria-label="t('tunnel.listTitle')">
      <div class="list-toolbar">
        <div>
          <strong>{{ t('tunnel.listTitle') }}</strong>
          <span class="badge">{{ display(t('tunnel.onlineSummary', [onlineCount, items.length])) }}</span>
        </div>
        <span class="hint">{{ t('tunnel.heartbeatHint') }}</span>
      </div>
      <div class="table-scroll">
        <table class="tunnel-table">
          <thead>
            <tr>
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
            <tr v-for="item in items" :key="item.id">
              <td>
                <div class="tunnel-name-cell">
                  <strong>{{ display(item.name) }}</strong>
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
                <span class="badge">{{ display(item.target_count) }}</span>
              </td>
              <td>
                <button type="button" class="inline-link" :disabled="!!busy" @click="openForwards(item)">
                  {{ display(`${item.running_forward_count} / ${item.forward_count}`) }}
                </button>
              </td>
              <td>
                <div class="tunnel-row-actions">
                  <div class="tunnel-action-row">
                    <button class="primary" :disabled="!!busy" @click="viewInstall(item)">{{ t('tunnel.installButton') }}</button>
                    <button :disabled="!!busy" @click="openForwards(item)">{{ t('tunnel.forwardsButton') }}</button>
                    <button :disabled="!!busy" @click="copyInstallFor(item)">{{ t('tunnel.copyInstallShort') }}</button>
                  </div>
                  <div class="tunnel-action-row">
                    <button :disabled="!!busy" @click="openEdit(item)">{{ t('text.051836569928') }}</button>
                    <button :disabled="!!busy" @click="toggleEnabled(item)">
                      {{ display(item.enabled ? t('tunnel.disable') : t('tunnel.enable')) }}
                    </button>
                    <button :disabled="!!busy" @click="rotateToken(item)">{{ t('tunnel.rotateToken') }}</button>
                    <button class="danger-text" :disabled="!!busy" @click="removeTunnel(item)">{{ t('text.2f9daa828907') }}</button>
                  </div>
                </div>
              </td>
            </tr>
          </tbody>
        </table>
        <p v-if="loaded && !loading && !items.length" class="empty-state">{{ t('tunnel.empty') }}</p>
      </div>
    </section>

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
          />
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
            <strong>{{ display(installPlatform === 'windows' ? t('tunnel.windowsInstallCommandTitle') : t('tunnel.installCommandTitle')) }}</strong>
            <button type="button" class="primary" @click="copyValue(installCommand, 'tunnel.installCopied')">
              {{ t('tunnel.copyCommand') }}
            </button>
          </div>
          <pre class="tunnel-command-code"><code>{{ display(installCommand) }}</code></pre>
          <p class="hint">{{ display(installPlatform === 'windows' ? t('tunnel.windowsInstallHint') : t('tunnel.installCommandHint')) }}</p>
        </div>

        <section class="tunnel-service-guide" :aria-label="t('tunnel.serviceGuideTitle')">
          <div class="tunnel-service-guide-head">
            <strong>{{ t('tunnel.serviceGuideTitle') }}</strong>
            <code class="tunnel-service-name">{{ display(serviceName) }}</code>
          </div>
          <p class="hint">{{ display(installPlatform === 'windows' ? t('tunnel.windowsServiceGuideHint') : t('tunnel.serviceGuideHint')) }}</p>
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
              <button type="button" @click="copyValue(uninstallCommand, 'tunnel.commandCopied')">
                {{ t('tunnel.copyCommand') }}
              </button>
            </div>
            <pre class="tunnel-command-code"><code>{{ display(uninstallCommand) }}</code></pre>
          </div>
        </details>

        <p v-if="dialogNotice" class="notice" role="status">{{ display(dialogNotice) }}</p>
        <p v-if="dialogError" class="error" role="alert">{{ display(dialogError) }}</p>
      </div>
      <div class="dialog-footer">
        <button type="button" @click="refresh()">{{ t('text.42cd98937e2d') }}</button>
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
        <button type="button" :disabled="forwardsLoading" @click="loadForwards(forwardsTunnelID)">{{ t('text.42cd98937e2d') }}</button>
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
  </section>
</template>

<style scoped>
.tunnel-create-card {
  margin-bottom: 14px;
}

.tunnel-create-form {
  display: grid;
  grid-template-columns: minmax(200px, 1.2fr) minmax(200px, 1.5fr) auto;
  gap: 10px;
  padding: 12px 14px;
  align-items: end;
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
  font-size: 12.5px;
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
</style>
