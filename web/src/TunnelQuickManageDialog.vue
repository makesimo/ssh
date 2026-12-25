<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref } from 'vue'
import { api } from './api'
import { display, msg, t } from './i18n'
import { copyText } from './relay-access'
import { openTunnelVNCWindow } from './open-machine-window'
import {
  confirmDeleteTunnel,
  confirmRotateTunnelToken,
  confirmUnbindTunnel,
  confirmUninstallTunnelAgent,
  confirmVncOperation,
  deleteTunnel,
  disconnectTunnel as requestDisconnect,
  revealTunnelToken,
  revealTunnelVNCPassword,
  rotateTunnelToken,
  setTunnelEnabled,
  tunnelEnabledNotice,
  tunnelErrorText as errorText,
  unbindTunnel,
  uninstallTunnelAgent,
  useVncOperation,
  type VncOperationMode,
} from './tunnel-actions'
import {
  buildTunnelInstallCommand,
  buildTunnelUninstallCommand,
  buildWindowsTunnelInstallCommand,
  buildWindowsTunnelUninstallCommand,
  defaultTunnelServerURL,
  loadSavedTunnelOrigin,
  loadSavedWindowsCommandShell,
  saveTunnelOrigin,
  saveWindowsCommandShell,
  type Tunnel,
  type TunnelListResponse,
  type WindowsCommandShell,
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

function pickInitialOrigin(fallback: string, candidates: string[]): string {
  const saved = loadSavedTunnelOrigin()
  if (saved && candidates.includes(saved)) return saved
  return fallback || candidates[0] || ''
}

function onOriginChange() {
  saveTunnelOrigin(selectedOrigin.value)
}

const { state: vncOp, begin: beginVncOp, finish: finishVncOp, stopTimer: stopVncTimer } = useVncOperation()

const vncPassword = ref('')
const vncPasswordVisible = ref(false)
const vncPasswordLoading = ref(false)

const showCommands = ref(false)
const activeCmdTab = ref<'install' | 'uninstall'>('install')
const winShell = ref<WindowsCommandShell>(loadSavedWindowsCommandShell())
const winInstallVNC = ref(true)
const winUninstallVNC = ref(true)
const revealedToken = ref('')
const tokenLoading = ref(false)

function setWinShell(shell: WindowsCommandShell) {
  winShell.value = shell
  saveWindowsCommandShell(shell)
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
      enableVNC: winInstallVNC.value,
      shell: winShell.value,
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
      shell: winShell.value,
      uninstallVNC: winUninstallVNC.value,
    })
  }
  return buildTunnelUninstallCommand({
    serverURL: serverURL.value,
    token: revealedToken.value,
    tunnelID: tunnel.value.id,
  })
})

const activeCommand = computed(() => (activeCmdTab.value === 'uninstall' ? uninstallCommand.value : installCommand.value))

let statusTimer: ReturnType<typeof setInterval> | undefined

function stopStatusTimer() {
  if (statusTimer) clearInterval(statusTimer)
  statusTimer = undefined
}

function startStatusTimer() {
  stopStatusTimer()
  statusTimer = setInterval(() => {
    if (!dialog.value?.open || loading.value || busy.value) return
    void refresh(true)
  }, 2500)
}

onBeforeUnmount(stopStatusTimer)

async function refresh(silent = false) {
  if (!tunnelID.value) return
  if (!silent) {
    loading.value = true
    error.value = ''
  }
  try {
    const prevOnline = tunnel.value?.online
    const [detailRes, listRes] = await Promise.all([
      api<{ item: Tunnel }>(`/tunnels/${encodeURIComponent(tunnelID.value)}`),
      silent ? Promise.resolve(null) : api<TunnelListResponse>('/tunnels').catch(() => null),
    ])
    tunnel.value = detailRes.item || null
    if (prevOnline !== undefined && tunnel.value && prevOnline !== tunnel.value.online) {
      emit('updated')
    }
    if (listRes) {
      hasVNCInstaller.value = (listRes.available_vnc_installers || []).length > 0
      serverOrigin.value = listRes.server_origin || ''
      suggestedOrigins.value = listRes.suggested_origins || []
      if (!selectedOrigin.value || !suggestedOrigins.value.includes(selectedOrigin.value)) {
        selectedOrigin.value = pickInitialOrigin(serverOrigin.value, suggestedOrigins.value)
      }
    }
  } catch (err) {
    if (!silent) error.value = errorText(err, 'tunnel.loadFailed')
  } finally {
    if (!silent) loading.value = false
  }
}

async function show(id: string) {
  tunnelID.value = id
  error.value = ''
  notice.value = ''
  vncPassword.value = ''
  vncPasswordVisible.value = false
  showCommands.value = false
  activeCmdTab.value = 'install'
  winShell.value = loadSavedWindowsCommandShell()
  revealedToken.value = ''
  selectedOrigin.value = ''
  Object.assign(vncOp, { status: 'idle', message: '', output: '' })
  await nextTick()
  if (!dialog.value?.open) dialog.value?.showModal()
  await refresh()
  startStatusTimer()
}

function close() {
  if (vncOp.status === 'running' || busy.value === 'uninstall-agent') return
  stopStatusTimer()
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

async function runVncOperation(mode: VncOperationMode) {
  const item = tunnel.value
  if (!item || busy.value) return
  if (!(await confirmVncOperation(item, mode))) return
  busy.value = mode === 'install' ? 'install-vnc' : 'uninstall-vnc'
  error.value = ''
  notice.value = ''
  beginVncOp(item, mode)
  try {
    if (!(await finishVncOp(item, mode))) return
    vncPassword.value = ''
    vncPasswordVisible.value = false
    emit('updated')
    await refresh()
  } finally {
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
    vncPassword.value = await revealTunnelVNCPassword(tunnel.value)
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
  const item = tunnel.value
  if (!item || busy.value) return
  busy.value = 'toggle'
  error.value = ''
  notice.value = ''
  try {
    await setTunnelEnabled(item, !item.enabled)
    notice.value = tunnelEnabledNotice(item, !item.enabled)
    emit('updated')
    await refresh()
  } catch (err) {
    error.value = errorText(err, 'text.6309a3bb5ba4')
  } finally {
    busy.value = ''
  }
}

async function disconnectTunnel() {
  const item = tunnel.value
  if (!item || busy.value) return
  busy.value = 'disconnect'
  error.value = ''
  notice.value = ''
  try {
    await requestDisconnect(item)
    notice.value = msg('tunnel.disconnectedNotice', [item.name])
    emit('updated')
    await refresh()
  } catch (err) {
    error.value = errorText(err, 'tunnel.disconnectFailed')
  } finally {
    busy.value = ''
  }
}

async function unbindClient() {
  const item = tunnel.value
  if (!item || busy.value) return
  if (!(await confirmUnbindTunnel(item))) return
  busy.value = 'unbind'
  error.value = ''
  notice.value = ''
  try {
    await unbindTunnel(item)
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
    revealedToken.value = await revealTunnelToken(tunnel.value)
  } catch (err) {
    error.value = errorText(err, 'tunnel.revealFailed')
  } finally {
    tokenLoading.value = false
  }
}

async function rotateToken() {
  const item = tunnel.value
  if (!item || busy.value) return
  if (!(await confirmRotateTunnelToken(item))) return
  busy.value = 'rotate'
  error.value = ''
  notice.value = ''
  try {
    const res = await rotateTunnelToken(item)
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

async function uninstallAgentProcess() {
  const item = tunnel.value
  if (!item || busy.value || !item.online) return
  const choice = await confirmUninstallTunnelAgent(item)
  if (!choice.confirmed) return
  busy.value = 'uninstall-agent'
  error.value = ''
  notice.value = ''
  try {
    const res = await uninstallTunnelAgent(item, choice.uninstallVNC)
    if (res.item) tunnel.value = res.item
    emit('updated')
    if (res.offline || !tunnel.value?.online) {
      notice.value = msg('tunnel.uninstallAgentOfflineNotice', [item.name])
    } else {
      notice.value = msg('tunnel.uninstallAgentPendingNotice', [item.name])
    }
    await refresh(true)
  } catch (err) {
    error.value = errorText(err, 'tunnel.uninstallAgentFailed')
  } finally {
    busy.value = ''
  }
}

async function removeTunnel() {
  const item = tunnel.value
  if (!item || busy.value || item.online) return
  if (!(await confirmDeleteTunnel(item))) return
  busy.value = 'delete'
  error.value = ''
  notice.value = ''
  try {
    await deleteTunnel(item)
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
    <div class="dialog-heading tqm-heading">
      <div class="tqm-title-group">
        <h2>{{ t('tunnel.manageTitle') }}</h2>
        <span v-if="tunnel" class="tqm-subtitle">
          {{ display(tunnel.name) }} · {{ tunnel.os_type === 'windows' ? 'Windows' : 'Linux' }}
        </span>
      </div>
      <button class="close-button" :disabled="vncOp.status === 'running' || busy === 'uninstall-agent'" :aria-label="t('feature.close')" @click="close">×</button>
    </div>

    <div class="dialog-content tqm-body">
      <p v-if="loading && !tunnel" class="hint" role="status">{{ t('text.70b429a7bba7') }}</p>
      <div v-if="notice" class="notice" role="status">
        <span>{{ display(notice) }}</span>
        <button type="button" :aria-label="t('text.d301bc125833')" @click="notice = ''">×</button>
      </div>
      <p v-if="error" class="error" role="alert">{{ display(error) }}</p>

      <template v-if="tunnel">
        <div class="tqm-grid" :class="{ 'is-two-col': tunnel.os_type === 'windows' }">
          <section class="tqm-section">
            <div class="tqm-row-head">
              <span class="tqm-status-pill" :class="{ online: tunnel.online, disabled: !tunnel.enabled }">
                <i />{{ display(tunnel.online ? t('tunnel.statusOnline') : !tunnel.enabled ? t('tunnel.statusDisabled') : t('tunnel.statusOffline')) }}
              </span>
              <span v-if="tunnel.hostname || tunnel.local_ips?.length" class="tqm-meta">
                {{ display([tunnel.hostname, tunnel.local_ips?.join(', '), tunnel.latency_ms ? `${tunnel.latency_ms}ms` : ''].filter(Boolean).join(' · ')) }}
              </span>
            </div>
            <div class="tqm-actions">
              <button type="button" :disabled="!!busy || loading" @click="refresh()">↻ {{ t('machine.refresh') }}</button>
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
              <button
                v-if="tunnel.online"
                type="button"
                class="danger-text"
                :disabled="!!busy"
                data-tqm-uninstall-agent
                @click="uninstallAgentProcess"
              >
                {{ display(busy === 'uninstall-agent' ? t('tunnel.uninstallingAgent') : t('tunnel.uninstallAgentButton')) }}
              </button>
              <button
                v-if="allowDelete"
                type="button"
                class="danger-text"
                :disabled="!!busy || tunnel.online"
                :title="tunnel.online ? display(t('tunnel.deleteBlockedOnlineHint')) : undefined"
                data-tqm-delete
                @click="removeTunnel"
              >
                {{ t('text.2f9daa828907') }}
              </button>
            </div>
            <p v-if="allowDelete && tunnel.online" class="hint tqm-delete-online-hint" data-tqm-delete-online-hint>
              {{ t('tunnel.deleteBlockedOnlineHint') }}
            </p>
          </section>

          <section v-if="tunnel.os_type === 'windows'" class="tqm-section" data-tqm-vnc-section>
            <h3>{{ t('vnc.sectionTitle') }}</h3>
            <div class="tqm-actions">
              <button
                type="button"
                class="primary"
                :disabled="!!busy || !tunnel.online || !tunnel.enabled || tunnel.vnc_installed === false"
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
                @click="runVncOperation('install')"
              >
                {{ t('tunnel.installVncButton') }}
              </button>
              <button
                type="button"
                class="danger-text"
                :disabled="!!busy || !tunnel.online"
                data-tqm-uninstall-vnc
                @click="runVncOperation('uninstall')"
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
        </div>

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
              <div v-if="suggestedOrigins.length" class="tqm-origin-row">
                <label class="tqm-origin-label" for="tqm-origin-select">{{ t('tunnel.connectAddressLabel') }}</label>
                <select
                  id="tqm-origin-select"
                  v-model="selectedOrigin"
                  class="tqm-origin-select"
                  data-tqm-origin-select
                  @change="onOriginChange"
                >
                  <option v-for="origin in suggestedOrigins" :key="origin" :value="origin">
                    {{ display(origin) }}
                  </option>
                </select>
              </div>
              <div class="tqm-cmd-block">
                <div class="tqm-cmd-bar">
                  <div class="tqm-cmd-tabs" role="tablist">
                    <button
                      type="button"
                      role="tab"
                      class="tqm-cmd-tab"
                      :class="{ active: activeCmdTab === 'install' }"
                      :aria-selected="activeCmdTab === 'install'"
                      data-tqm-cmd-tab="install"
                      @click="activeCmdTab = 'install'"
                    >
                      {{ t('tunnel.installCommandLabel') }}
                    </button>
                    <button
                      type="button"
                      role="tab"
                      class="tqm-cmd-tab"
                      :class="{ active: activeCmdTab === 'uninstall' }"
                      :aria-selected="activeCmdTab === 'uninstall'"
                      data-tqm-cmd-tab="uninstall"
                      @click="activeCmdTab = 'uninstall'"
                    >
                      {{ t('tunnel.uninstallCommandLabel') }}
                    </button>
                  </div>
                  <div class="tqm-cmd-bar-actions">
                    <label
                      v-if="tunnel.os_type === 'windows' && activeCmdTab === 'install'"
                      class="tqm-vnc-check"
                      data-tqm-cmd-install-vnc
                    >
                      <input v-model="winInstallVNC" type="checkbox" />
                      <span>{{ t('tunnel.cmdInstallVncOption') }}</span>
                    </label>
                    <label
                      v-if="tunnel.os_type === 'windows' && activeCmdTab === 'uninstall'"
                      class="tqm-vnc-check"
                      data-tqm-cmd-uninstall-vnc
                    >
                      <input v-model="winUninstallVNC" type="checkbox" />
                      <span>{{ t('tunnel.cmdUninstallVncOption') }}</span>
                    </label>
                    <div
                      v-if="tunnel.os_type === 'windows'"
                      class="tqm-cmd-tabs tqm-shell-tabs"
                      role="tablist"
                      :aria-label="t('tunnel.windowsShellLabel')"
                    >
                      <button
                        type="button"
                        role="tab"
                        class="tqm-cmd-tab"
                        :class="{ active: winShell === 'powershell' }"
                        :aria-selected="winShell === 'powershell'"
                        data-tqm-shell="powershell"
                        @click="setWinShell('powershell')"
                      >PowerShell</button>
                      <button
                        type="button"
                        role="tab"
                        class="tqm-cmd-tab"
                        :class="{ active: winShell === 'cmd' }"
                        :aria-selected="winShell === 'cmd'"
                        data-tqm-shell="cmd"
                        @click="setWinShell('cmd')"
                      >CMD</button>
                    </div>
                    <button type="button" data-tqm-copy-cmd @click="copyCmd(activeCommand)">{{ t('tunnel.copyShort') }}</button>
                  </div>
                </div>
                <code data-tqm-cmd-code>{{ display(activeCommand) }}</code>
              </div>
            </template>
          </div>
        </section>
      </template>
    </div>

    <div class="dialog-footer tqm-footer">
      <button type="button" :disabled="vncOp.status === 'running' || busy === 'uninstall-agent'" @click="close">{{ t('feature.close') }}</button>
    </div>
  </dialog>
</template>

<style scoped>
.tunnel-quick-dialog {
  width: min(760px, 94vw);
  max-height: min(86vh, 660px);
  max-height: min(86dvh, 660px);
  overflow: hidden;
}
.tunnel-quick-dialog[open] {
  display: flex;
  flex-direction: column;
}
:global(#app) .tqm-heading {
  flex-shrink: 0;
  padding: 12px 18px;
}
.tqm-title-group {
  display: flex;
  align-items: baseline;
  gap: 10px;
  flex-wrap: wrap;
  min-width: 0;
}
:global(#app) .tqm-title-group h2 {
  margin: 0;
  font-size: 16px;
}
.tqm-subtitle {
  font-size: 12.5px;
  color: var(--text-muted);
}
:global(#app) .tqm-footer {
  flex-shrink: 0;
  padding: 10px 18px;
}
:global(#app) .tqm-body {
  display: flex;
  flex-direction: column;
  gap: 10px;
  padding: 14px 18px;
  min-height: 0;
  overflow: auto;
}
.tqm-grid {
  display: grid;
  grid-template-columns: minmax(0, 1fr);
  gap: 10px;
}
.tqm-grid.is-two-col {
  grid-template-columns: repeat(2, minmax(0, 1fr));
}
.tqm-section {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 10px 12px;
  border-radius: var(--radius-sm);
  border: 1px solid var(--border-subtle);
  background: var(--bg-subtle);
  min-width: 0;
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
.tqm-meta {
  font-size: 11.5px;
  color: var(--text-muted);
  word-break: break-all;
}
.tqm-status-pill {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: 12px;
  font-weight: 600;
  color: var(--text-secondary);
  flex-shrink: 0;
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
  gap: 6px;
  flex-wrap: wrap;
}
.tqm-delete-online-hint {
  margin: 4px 0 0;
  font-size: 12px;
  line-height: 1.45;
}
.tqm-actions button,
.tqm-password-btns button,
.tqm-cmd-bar-actions > button {
  padding: 5px 10px;
  font-size: 12.5px;
}
.tqm-cmd-bar-actions {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}
.tqm-vnc-check {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  margin: 0;
  font-size: 12px;
  font-weight: 500;
  color: var(--text-secondary);
  cursor: pointer;
  user-select: none;
  white-space: nowrap;
}
.tqm-vnc-check input[type='checkbox'] {
  width: 14px;
  height: 14px;
  min-width: 14px;
  margin: 0;
  accent-color: var(--accent, #2563eb);
  cursor: pointer;
}
.tqm-password-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 6px 10px;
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
  font-size: 13px;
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
  padding: 8px 10px;
  border-radius: var(--radius-xs);
  border: 1px solid var(--border-default);
  background: var(--bg-surface);
  font-size: 12px;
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
  max-height: 120px;
  overflow: auto;
  white-space: pre-wrap;
  word-break: break-word;
}
.tqm-commands {
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.tqm-origin-row {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: 12px;
  color: var(--text-secondary);
}
.tqm-origin-label {
  margin: 0;
  display: inline;
  font-size: 12px;
  font-weight: 500;
  color: var(--text-secondary);
  white-space: nowrap;
  flex-shrink: 0;
}
.tqm-origin-select {
  flex: 1 1 auto;
  min-width: 0;
  padding: 4px 8px;
  border-radius: var(--radius-xs);
  border: 1px solid var(--border-default);
  background: var(--bg-surface);
  color: var(--text-primary);
  font-family: var(--font-mono);
  font-size: 12px;
}
.tqm-cmd-block {
  display: flex;
  flex-direction: column;
  gap: 6px;
}
.tqm-cmd-bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  flex-wrap: wrap;
}
.tqm-cmd-tabs {
  display: inline-flex;
  align-items: center;
  gap: 2px;
  padding: 2px;
  border-radius: var(--radius-xs);
  border: 1px solid var(--border-subtle);
  background: var(--bg-surface);
}
.tqm-cmd-tab {
  border: 0;
  background: transparent;
  color: var(--text-secondary);
  font-size: 12px;
  font-weight: 500;
  padding: 4px 10px;
  border-radius: calc(var(--radius-xs) - 1px);
  cursor: pointer;
}
.tqm-cmd-tab:hover {
  color: var(--text-primary);
  background: var(--bg-hover);
}
.tqm-cmd-tab.active {
  color: var(--accent-text);
  background: var(--bg-subtle);
  font-weight: 600;
}
.tqm-cmd-block code {
  display: block;
  padding: 8px 10px;
  border-radius: var(--radius-xs);
  border: 1px solid var(--border-subtle);
  background: var(--bg-canvas);
  color: var(--text-primary);
  font-family: var(--font-mono);
  font-size: 11px;
  line-height: 1.5;
  max-height: 112px;
  overflow: auto;
  word-break: break-all;
}
@media (max-width: 680px) {
  .tqm-grid.is-two-col {
    grid-template-columns: minmax(0, 1fr);
  }
  .tqm-origin-row {
    flex-direction: column;
    align-items: stretch;
    gap: 4px;
  }
}
</style>
