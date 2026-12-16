<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, reactive, ref } from 'vue'
import { api } from './api'
import { display, msg, t } from './i18n'
import { copyText } from './relay-access'
import { openTunnelVNCWindow } from './open-machine-window'
import {
  buildTunnelInstallCommand,
  buildTunnelUninstallCommand,
  buildWindowsTunnelInstallCommand,
  buildWindowsTunnelUninstallCommand,
  defaultTunnelServerURL,
  type Tunnel,
  type TunnelInstallVNCResult,
  type TunnelListResponse,
} from './tunnels'

defineProps<{ theme: string; allowInstallGuide?: boolean; allowDelete?: boolean }>()
const emit = defineEmits<{
  updated: []
  copied: [message: string]
  'open-install': [tunnel: Tunnel]
}>()

const dialog = ref<HTMLDialogElement>()
const tunnelID = ref('')
const tunnel = ref<Tunnel | null>(null)
const loading = ref(false)
const busy = ref('')
const error = ref('')
const notice = ref('')
const hasVNCInstaller = ref(true)
const serverOrigin = ref('')
const suggestedOrigins = ref<string[]>([])
const selectedOrigin = ref('')

const vncOp = reactive<{
  mode: 'install' | 'uninstall'
  status: 'idle' | 'running' | 'success' | 'error'
  message: string
  output: string
  elapsed: number
}>({
  mode: 'install',
  status: 'idle',
  message: '',
  output: '',
  elapsed: 0,
})
let vncTimer: ReturnType<typeof setInterval> | undefined

const vncPassword = ref('')
const vncPasswordVisible = ref(false)
const vncPasswordLoading = ref(false)

const showCommands = ref(false)
const revealedToken = ref('')
const tokenLoading = ref(false)

function stopVncTimer() {
  if (vncTimer) {
    clearInterval(vncTimer)
    vncTimer = undefined
  }
}

const serverURL = computed(() => defaultTunnelServerURL(selectedOrigin.value || serverOrigin.value || suggestedOrigins.value[0]))

const installCommand = computed(() => {
  if (!tunnel.value || !revealedToken.value) return ''
  if (tunnel.value.os_type === 'windows') {
    return buildWindowsTunnelInstallCommand({
      serverURL: serverURL.value,
      token: revealedToken.value,
      tunnelID: tunnel.value.id,
      enableSSH: true,
      enableVNC: true,
    })
  }
  return buildTunnelInstallCommand({
    serverURL: serverURL.value,
    token: revealedToken.value,
    tunnelID: tunnel.value.id,
  })
})

const uninstallCommand = computed(() => {
  if (!tunnel.value || !revealedToken.value) return ''
  if (tunnel.value.os_type === 'windows') {
    return buildWindowsTunnelUninstallCommand({
      serverURL: serverURL.value,
      token: revealedToken.value,
      tunnelID: tunnel.value.id,
    })
  }
  return buildTunnelUninstallCommand({
    serverURL: serverURL.value,
    token: revealedToken.value,
    tunnelID: tunnel.value.id,
  })
})

function errorText(err: unknown, fallback: Parameters<typeof msg>[0]) {
  return err instanceof Error ? err.message : msg(fallback)
}

async function refresh() {
  if (!tunnelID.value) return
  loading.value = true
  error.value = ''
  try {
    const [detailRes, listRes] = await Promise.all([
      api<{ item: Tunnel }>(`/tunnels/${encodeURIComponent(tunnelID.value)}`),
      api<TunnelListResponse>('/tunnels').catch(() => null),
    ])
    tunnel.value = detailRes.item || null
    if (listRes) {
      hasVNCInstaller.value = (listRes.available_vnc_installers || []).length > 0
      serverOrigin.value = listRes.server_origin || ''
      suggestedOrigins.value = listRes.suggested_origins || []
      if (!selectedOrigin.value) {
        selectedOrigin.value = listRes.server_origin || suggestedOrigins.value[0] || ''
      }
    }
  } catch (err) {
    error.value = errorText(err, 'tunnel.loadFailed')
  } finally {
    loading.value = false
  }
}

async function show(id: string) {
  tunnelID.value = id
  error.value = ''
  notice.value = ''
  vncPassword.value = ''
  vncPasswordVisible.value = false
  showCommands.value = false
  revealedToken.value = ''
  vncOp.status = 'idle'
  vncOp.message = ''
  vncOp.output = ''
  await nextTick()
  if (!dialog.value?.open) dialog.value?.showModal()
  await refresh()
}

function close() {
  if (vncOp.status === 'running') return
  stopVncTimer()
  vncPassword.value = ''
  vncPasswordVisible.value = false
  revealedToken.value = ''
  dialog.value?.close()
}

async function openVNCWindow() {
  if (!tunnel.value) return
  error.value = ''
  try {
    await openTunnelVNCWindow(tunnel.value.id)
  } catch (err) {
    error.value = errorText(err, 'text.98adbd7e940e')
  }
}

async function runInstallVNC() {
  if (!tunnel.value || busy.value) return
  if (!window.confirm(display(msg('tunnel.installVncConfirm', [tunnel.value.name])))) return
  busy.value = 'install-vnc'
  error.value = ''
  notice.value = ''
  vncOp.mode = 'install'
  vncOp.status = 'running'
  vncOp.message = msg('tunnel.installVncProgress', [tunnel.value.name])
  vncOp.output = ''
  vncOp.elapsed = 0
  stopVncTimer()
  vncTimer = setInterval(() => {
    vncOp.elapsed++
  }, 1000)
  try {
    const res = await api<TunnelInstallVNCResult>(`/tunnels/${encodeURIComponent(tunnel.value.id)}/install-vnc`, 'POST', {})
    vncOp.status = 'success'
    vncOp.message = res.message || msg('tunnel.installVncSuccess', [tunnel.value.name])
    vncOp.output = res.output || ''
    vncPassword.value = ''
    emit('updated')
    await refresh()
  } catch (err) {
    vncOp.status = 'error'
    vncOp.message = errorText(err, 'tunnel.installVncFailed')
  } finally {
    stopVncTimer()
    busy.value = ''
  }
}

async function runUninstallVNC() {
  if (!tunnel.value || busy.value) return
  if (!window.confirm(display(msg('tunnel.uninstallVncConfirm', [tunnel.value.name])))) return
  busy.value = 'uninstall-vnc'
  error.value = ''
  notice.value = ''
  vncOp.mode = 'uninstall'
  vncOp.status = 'running'
  vncOp.message = msg('tunnel.uninstallVncProgress', [tunnel.value.name])
  vncOp.output = ''
  vncOp.elapsed = 0
  stopVncTimer()
  vncTimer = setInterval(() => {
    vncOp.elapsed++
  }, 1000)
  try {
    const res = await api<TunnelInstallVNCResult>(`/tunnels/${encodeURIComponent(tunnel.value.id)}/uninstall-vnc`, 'POST', {})
    vncOp.status = 'success'
    vncOp.message = res.message || msg('tunnel.uninstallVncSuccess', [tunnel.value.name])
    vncOp.output = res.output || ''
    vncPassword.value = ''
    vncPasswordVisible.value = false
    emit('updated')
    await refresh()
  } catch (err) {
    vncOp.status = 'error'
    vncOp.message = errorText(err, 'tunnel.uninstallVncFailed')
  } finally {
    stopVncTimer()
    busy.value = ''
  }
}

async function revealVNCPassword() {
  if (!tunnel.value || vncPasswordLoading.value) return
  if (vncPassword.value) {
    vncPasswordVisible.value = !vncPasswordVisible.value
    return
  }
  vncPasswordLoading.value = true
  error.value = ''
  try {
    const res = await api<{ password: string }>(`/tunnels/${encodeURIComponent(tunnel.value.id)}/reveal-vnc-password`, 'POST', {})
    vncPassword.value = res.password || ''
    vncPasswordVisible.value = true
  } catch (err) {
    error.value = errorText(err, 'tunnel.vncPasswordLoadFailed')
  } finally {
    vncPasswordLoading.value = false
  }
}

async function copyVNCPassword() {
  if (!tunnel.value) return
  if (!vncPassword.value) {
    await revealVNCPassword()
  }
  if (!vncPassword.value) return
  try {
    await copyText(vncPassword.value)
    notice.value = msg('tunnel.vncPasswordCopied')
    emit('copied', msg('tunnel.vncPasswordCopied'))
  } catch {
    error.value = msg('tunnel.vncPasswordLoadFailed')
  }
}

async function toggleEnabled() {
  if (!tunnel.value || busy.value) return
  busy.value = 'toggle'
  error.value = ''
  notice.value = ''
  try {
    const nextEnabled = !tunnel.value.enabled
    await api<{ item: Tunnel }>(`/tunnels/${encodeURIComponent(tunnel.value.id)}`, 'PUT', {
      name: tunnel.value.name,
      remark: tunnel.value.remark || '',
      os_type: tunnel.value.os_type,
      enabled: nextEnabled,
      revision: tunnel.value.revision,
    })
    notice.value = msg(nextEnabled ? 'tunnel.enabledNotice' : 'tunnel.disabledNotice', [tunnel.value.name])
    emit('updated')
    await refresh()
  } catch (err) {
    error.value = errorText(err, 'text.6309a3bb5ba4')
  } finally {
    busy.value = ''
  }
}

async function disconnectTunnel() {
  if (!tunnel.value || busy.value) return
  busy.value = 'disconnect'
  error.value = ''
  notice.value = ''
  try {
    await api(`/tunnels/${encodeURIComponent(tunnel.value.id)}/disconnect`, 'POST', {})
    notice.value = msg('tunnel.disconnectedNotice', [tunnel.value.name])
    emit('updated')
    await refresh()
  } catch (err) {
    error.value = errorText(err, 'tunnel.disconnectFailed')
  } finally {
    busy.value = ''
  }
}

async function unbindClient() {
  if (!tunnel.value || busy.value) return
  if (!window.confirm(display(msg('tunnel.unbindConfirm', [tunnel.value.name, tunnel.value.bound_client_id || ''])))) return
  busy.value = 'unbind'
  error.value = ''
  notice.value = ''
  try {
    await api(`/tunnels/${encodeURIComponent(tunnel.value.id)}/unbind`, 'POST', {})
    notice.value = msg('tunnel.unboundNotice')
    emit('updated')
    await refresh()
  } catch (err) {
    error.value = errorText(err, 'tunnel.unbindFailed')
  } finally {
    busy.value = ''
  }
}

async function toggleCommands() {
  showCommands.value = !showCommands.value
  if (!showCommands.value || revealedToken.value || !tunnel.value) return
  tokenLoading.value = true
  error.value = ''
  try {
    const res = await api<{ token: string }>(`/tunnels/${encodeURIComponent(tunnel.value.id)}/reveal`, 'POST', {})
    revealedToken.value = res.token || ''
  } catch (err) {
    error.value = errorText(err, 'tunnel.revealFailed')
  } finally {
    tokenLoading.value = false
  }
}

async function rotateToken() {
  if (!tunnel.value || busy.value) return
  if (!window.confirm(display(msg('tunnel.rotateConfirm', [tunnel.value.name])))) return
  busy.value = 'rotate'
  error.value = ''
  notice.value = ''
  try {
    const res = await api<{ item: Tunnel; token: string }>(`/tunnels/${encodeURIComponent(tunnel.value.id)}/rotate`, 'POST', {})
    revealedToken.value = res.token || ''
    showCommands.value = true
    notice.value = msg('tunnel.rotatedNotice', [res.item.name])
    emit('updated')
    await refresh()
  } catch (err) {
    error.value = errorText(err, 'tunnel.rotateFailed')
  } finally {
    busy.value = ''
  }
}

async function removeTunnel() {
  if (!tunnel.value || busy.value) return
  if (!window.confirm(display(msg('tunnel.deleteConfirm', [tunnel.value.name])))) return
  busy.value = 'delete'
  error.value = ''
  notice.value = ''
  try {
    await api(`/tunnels/${encodeURIComponent(tunnel.value.id)}`, 'DELETE')
    emit('updated')
    close()
  } catch (err) {
    error.value = errorText(err, 'text.c228558cf257')
  } finally {
    busy.value = ''
  }
}

async function copyCmd(value: string) {
  if (!value) return
  try {
    await copyText(value)
    notice.value = msg('tunnel.commandCopied')
    emit('copied', msg('tunnel.commandCopied'))
  } catch {
    error.value = msg('tunnel.copyFailed')
  }
}

onBeforeUnmount(() => {
  stopVncTimer()
})

defineExpose({ show, close })
</script>

<template>
  <dialog
    ref="dialog"
    class="small-dialog tunnel-quick-dialog"
    :aria-label="t('tunnel.manageTitle')"
    :data-theme="theme"
    data-tunnel-manage-dialog
    @cancel.prevent="close"
  >
    <div class="dialog-heading">
      <div>
        <h2>{{ t('tunnel.manageTitle') }}</h2>
        <p v-if="tunnel" class="hint">
          {{ display(tunnel.name) }} · {{ tunnel.os_type === 'windows' ? 'Windows' : 'Linux' }}
        </p>
      </div>
      <button class="close-button" :disabled="vncOp.status === 'running'" :aria-label="t('feature.close')" @click="close">×</button>
    </div>

    <div class="dialog-content tqm-body">
      <p v-if="loading && !tunnel" class="hint" role="status">{{ t('text.70b429a7bba7') }}</p>
      <div v-if="notice" class="notice" role="status">
        <span>{{ display(notice) }}</span>
        <button type="button" :aria-label="t('text.d301bc125833')" @click="notice = ''">×</button>
      </div>
      <p v-if="error" class="error" role="alert">{{ display(error) }}</p>

      <template v-if="tunnel">
        <section class="tqm-section">
          <div class="tqm-row-head">
            <span class="tqm-status-pill" :class="{ online: tunnel.online, disabled: !tunnel.enabled }">
              <i />{{ display(tunnel.online ? t('tunnel.statusOnline') : !tunnel.enabled ? t('tunnel.statusDisabled') : t('tunnel.statusOffline')) }}
            </span>
            <span v-if="tunnel.hostname || tunnel.local_ips?.length" class="hint">
              {{ display([tunnel.hostname, tunnel.local_ips?.join(', '), tunnel.latency_ms ? `${tunnel.latency_ms}ms` : ''].filter(Boolean).join(' · ')) }}
            </span>
          </div>
          <div class="tqm-actions">
            <button type="button" :disabled="!!busy || loading" @click="refresh">↻ {{ t('machine.refresh') }}</button>
            <button type="button" :disabled="!!busy" @click="toggleEnabled">
              {{ display(tunnel.enabled ? t('tunnel.disable') : t('tunnel.enable')) }}
            </button>
            <button v-if="tunnel.online" type="button" :disabled="!!busy" @click="disconnectTunnel">
              {{ t('tunnel.disconnectButton') }}
            </button>
            <button v-if="tunnel.bound_client_id" type="button" :disabled="!!busy" @click="unbindClient">
              {{ t('tunnel.unbindClient') }}
            </button>
            <button type="button" :disabled="!!busy" @click="rotateToken">
              {{ t('tunnel.rotateToken') }}
            </button>
            <button v-if="allowDelete" type="button" class="danger-text" :disabled="!!busy" data-tqm-delete @click="removeTunnel">
              {{ t('text.2f9daa828907') }}
            </button>
          </div>
        </section>

        <section v-if="tunnel.os_type === 'windows'" class="tqm-section" data-tqm-vnc-section>
          <h3>{{ t('vnc.sectionTitle') }}</h3>
          <div class="tqm-actions">
            <button
              type="button"
              class="primary"
              :disabled="!!busy || !tunnel.online || !tunnel.enabled"
              data-tqm-open-vnc
              @click="openVNCWindow"
            >
              {{ t('vnc.openWindowButton') }}
            </button>
            <button
              type="button"
              :disabled="!!busy || !tunnel.online || !hasVNCInstaller"
              :title="!hasVNCInstaller ? display(t('tunnel.noVncInstallerHint')) : undefined"
              data-tqm-install-vnc
              @click="runInstallVNC"
            >
              {{ t('tunnel.installVncButton') }}
            </button>
            <button
              type="button"
              class="danger-text"
              :disabled="!!busy || !tunnel.online"
              data-tqm-uninstall-vnc
              @click="runUninstallVNC"
            >
              {{ t('tunnel.uninstallVncButton') }}
            </button>
          </div>

          <div v-if="tunnel.has_vnc_password" class="tqm-password-row" data-tqm-vnc-password>
            <span class="tqm-password-label">{{ t('tunnel.vncPasswordButton') }}</span>
            <code>{{ display(vncPasswordVisible && vncPassword ? vncPassword : '••••••••') }}</code>
            <div class="tqm-password-btns">
              <button type="button" :disabled="vncPasswordLoading" data-tqm-toggle-vnc-pwd @click="revealVNCPassword">
                {{ display(vncPasswordVisible && vncPassword ? t('setup.hidePassword') : t('setup.showPassword')) }}
              </button>
              <button type="button" :disabled="vncPasswordLoading" data-tqm-copy-vnc-pwd @click="copyVNCPassword">
                {{ t('tunnel.copyShort') }}
              </button>
            </div>
          </div>

          <div v-if="vncOp.status !== 'idle'" class="tqm-vnc-feedback" :class="`is-${vncOp.status}`" role="status">
            <strong>{{ display(vncOp.message) }}</strong>
            <span v-if="vncOp.status === 'running'" class="hint">{{ display(t('tunnel.installVncElapsed', [vncOp.elapsed])) }}</span>
            <pre v-if="vncOp.output" class="tqm-log">{{ display(vncOp.output) }}</pre>
          </div>
        </section>

        <section class="tqm-section">
          <div class="tqm-row-head">
            <h3>{{ t('tunnel.installButton') }}</h3>
            <button type="button" class="inline-link" :disabled="tokenLoading" data-tqm-toggle-commands @click="toggleCommands">
              {{ display(showCommands ? t('tunnel.hideCommands') : t('tunnel.showCommands')) }}
            </button>
          </div>
          <div v-if="showCommands" class="tqm-commands">
            <p v-if="tokenLoading" class="hint">{{ t('text.70b429a7bba7') }}</p>
            <template v-else-if="revealedToken">
              <label v-if="suggestedOrigins.length" class="tqm-origin-row">
                <span>{{ t('tunnel.connectAddressLabel') }}</span>
                <select v-model="selectedOrigin" class="tqm-origin-select" data-tqm-origin-select>
                  <option v-for="origin in suggestedOrigins" :key="origin" :value="origin">
                    {{ display(origin) }}
                  </option>
                </select>
              </label>
              <div class="tqm-cmd-block">
                <div class="tqm-cmd-head">
                  <span>{{ t('tunnel.installCommandLabel') }}</span>
                  <button type="button" @click="copyCmd(installCommand)">{{ t('tunnel.copyShort') }}</button>
                </div>
                <code>{{ display(installCommand) }}</code>
              </div>
              <div class="tqm-cmd-block">
                <div class="tqm-cmd-head">
                  <span>{{ t('tunnel.uninstallCommandLabel') }}</span>
                  <button type="button" @click="copyCmd(uninstallCommand)">{{ t('tunnel.copyShort') }}</button>
                </div>
                <code>{{ display(uninstallCommand) }}</code>
              </div>
            </template>
          </div>
        </section>
      </template>
    </div>

    <div class="dialog-footer">
      <button type="button" :disabled="vncOp.status === 'running'" @click="close">{{ t('feature.close') }}</button>
    </div>
  </dialog>
</template>

<style scoped>
.tunnel-quick-dialog {
  width: min(560px, 94vw);
}
.tqm-body {
  display: flex;
  flex-direction: column;
  gap: 12px;
}
.tqm-section {
  display: flex;
  flex-direction: column;
  gap: 10px;
  padding: 12px;
  border-radius: var(--radius-sm);
  border: 1px solid var(--border-subtle);
  background: var(--bg-subtle);
}
.tqm-section h3 {
  margin: 0;
  font-size: 13px;
  font-weight: 600;
  color: var(--text-primary);
}
.tqm-row-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  flex-wrap: wrap;
}
.tqm-status-pill {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: 12px;
  font-weight: 600;
  color: var(--text-secondary);
}
.tqm-status-pill i {
  width: 8px;
  height: 8px;
  border-radius: 50%;
  background: var(--text-placeholder);
}
.tqm-status-pill.online {
  color: var(--success-text);
}
.tqm-status-pill.online i {
  background: #22c55e;
}
.tqm-actions {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}
.tqm-password-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 8px 10px;
  border-radius: var(--radius-xs);
  border: 1px solid var(--border-default);
  background: var(--bg-surface);
  flex-wrap: wrap;
}
.tqm-password-label {
  font-size: 12px;
  color: var(--text-secondary);
}
.tqm-password-row code {
  font-family: var(--font-mono);
  font-size: 13.5px;
  font-weight: 600;
  letter-spacing: 0.05em;
  color: var(--text-primary);
}
.tqm-password-btns {
  display: flex;
  align-items: center;
  gap: 6px;
}
.tqm-vnc-feedback {
  display: flex;
  flex-direction: column;
  gap: 6px;
  padding: 10px;
  border-radius: var(--radius-xs);
  border: 1px solid var(--border-default);
  background: var(--bg-surface);
  font-size: 12.5px;
}
.tqm-vnc-feedback.is-success {
  border-color: var(--success-border);
  background: var(--success-bg);
  color: var(--success-text);
}
.tqm-vnc-feedback.is-error {
  border-color: var(--danger-border);
  background: var(--danger-bg);
  color: var(--danger-text);
}
.tqm-log {
  margin: 0;
  padding: 8px;
  border-radius: var(--radius-xs);
  background: var(--bg-canvas);
  color: var(--text-secondary);
  font-family: var(--font-mono);
  font-size: 11px;
  max-height: 140px;
  overflow: auto;
  white-space: pre-wrap;
  word-break: break-word;
}
.tqm-commands {
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.tqm-cmd-block {
  display: flex;
  flex-direction: column;
  gap: 4px;
}
.tqm-cmd-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  font-size: 12px;
  color: var(--text-secondary);
}
.tqm-cmd-block code {
  display: block;
  padding: 8px;
  border-radius: var(--radius-xs);
  border: 1px solid var(--border-subtle);
  background: var(--bg-canvas);
  color: var(--text-primary);
  font-family: var(--font-mono);
  font-size: 11px;
  word-break: break-all;
}
.tqm-origin-row {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: 12px;
  color: var(--text-secondary);
}
.tqm-origin-row span {
  white-space: nowrap;
  flex-shrink: 0;
}
.tqm-origin-select {
  flex: 1 1 auto;
  min-width: 0;
  padding: 5px 8px;
  border-radius: var(--radius-xs);
  border: 1px solid var(--border-default);
  background: var(--bg-surface);
  color: var(--text-primary);
  font-family: var(--font-mono);
  font-size: 12px;
}
</style>
