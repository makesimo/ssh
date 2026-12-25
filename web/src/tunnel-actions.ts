import { onBeforeUnmount, reactive } from 'vue'
import { api } from './api'
import { confirmAction, confirmActionWithCheckbox } from './confirm'
import { display, msg, type MessageKey } from './i18n'
import type { Tunnel, TunnelCreateResult, TunnelInstallVNCResult, TunnelUninstallAgentResult } from './tunnels'

// Shared tunnel operations for the tunnel workspace and the quick-manage dialog.
// Callers own their busy flags and where notices or errors are shown.

function tunnelPath(id: string, suffix = '') {
  return `/tunnels/${encodeURIComponent(id)}${suffix}`
}

export function tunnelErrorText(error: unknown, fallback: MessageKey) {
  return error instanceof Error ? error.message : msg(fallback)
}

export function confirmUnbindTunnel(item: Tunnel) {
  return confirmAction(display(msg('tunnel.unbindConfirm', [item.name, item.bound_client_id || ''])), { danger: true })
}

export function confirmRotateTunnelToken(item: Tunnel) {
  return confirmAction(display(msg('tunnel.rotateConfirm', [item.name])), { danger: true })
}

export function confirmDeleteTunnel(item: Tunnel) {
  return confirmAction(display(msg('tunnel.deleteConfirm', [item.name])), { danger: true })
}

export async function confirmUninstallTunnelAgent(item: Tunnel): Promise<{ confirmed: boolean; uninstallVNC: boolean }> {
  if (item.os_type === 'windows') {
    const res = await confirmActionWithCheckbox(display(msg('tunnel.uninstallAgentConfirm', [item.name])), {
      danger: true,
      checkboxLabel: display(msg('tunnel.uninstallAlsoRemoveVnc')),
      checkboxDefault: true,
    })
    return { confirmed: res.confirmed, uninstallVNC: res.checked }
  }
  const confirmed = await confirmAction(display(msg('tunnel.uninstallAgentConfirm', [item.name])), { danger: true })
  return { confirmed, uninstallVNC: false }
}

export function unbindTunnel(item: Tunnel) {
  return api<{ item: Tunnel }>(tunnelPath(item.id, '/unbind'), 'POST', {})
}

export function rotateTunnelToken(item: Tunnel) {
  return api<TunnelCreateResult>(tunnelPath(item.id, '/rotate'), 'POST', {})
}

export function deleteTunnel(item: Tunnel) {
  return api(tunnelPath(item.id), 'DELETE')
}

export function uninstallTunnelAgent(item: Tunnel, uninstallVNC = true) {
  return api<TunnelUninstallAgentResult>(tunnelPath(item.id, '/uninstall-agent'), 'POST', {
    uninstall_vnc: uninstallVNC,
  })
}

export function disconnectTunnel(item: Tunnel) {
  return api(tunnelPath(item.id, '/disconnect'), 'POST', {})
}

export async function revealTunnelToken(item: Tunnel) {
  return (await api<{ token: string }>(tunnelPath(item.id, '/reveal'), 'POST', {})).token || ''
}

export async function revealTunnelVNCPassword(item: Tunnel) {
  return (await api<{ password: string }>(tunnelPath(item.id, '/reveal-vnc-password'), 'POST', {})).password || ''
}

/** Toggles a tunnel; the backend keeps the stored OS type when it is omitted. */
export function setTunnelEnabled(item: Tunnel, enabled: boolean) {
  return api<{ item: Tunnel }>(tunnelPath(item.id), 'PUT', {
    name: item.name,
    remark: item.remark || '',
    enabled,
    revision: item.revision,
  })
}

export function tunnelEnabledNotice(item: Tunnel, enabled: boolean) {
  return msg(enabled ? 'tunnel.enabledNotice' : 'tunnel.disabledNotice', [item.name])
}

export type VncOperationMode = 'install' | 'uninstall'
export type VncOperationStatus = 'idle' | 'running' | 'success' | 'error'

const vncMessages: Record<VncOperationMode, { confirm: MessageKey; progress: MessageKey; success: MessageKey; failed: MessageKey }> = {
  install: {
    confirm: 'tunnel.installVncConfirm',
    progress: 'tunnel.installVncProgress',
    success: 'tunnel.installVncSuccess',
    failed: 'tunnel.installVncFailed',
  },
  uninstall: {
    confirm: 'tunnel.uninstallVncConfirm',
    progress: 'tunnel.uninstallVncProgress',
    success: 'tunnel.uninstallVncSuccess',
    failed: 'tunnel.uninstallVncFailed',
  },
}

export function confirmVncOperation(item: Tunnel, mode: VncOperationMode) {
  return confirmAction(display(msg(vncMessages[mode].confirm, [item.name])), { danger: mode === 'uninstall' })
}

/**
 * Tracks one remote VNC install or uninstall run: progress text, elapsed seconds and agent output.
 * The timer is cleared when the run settles or the owning component unmounts.
 */
export function useVncOperation() {
  const state = reactive<{
    tunnel: Tunnel | null
    mode: VncOperationMode
    status: VncOperationStatus
    message: string
    output: string
    elapsed: number
  }>({ tunnel: null, mode: 'install', status: 'idle', message: '', output: '', elapsed: 0 })
  let timer: ReturnType<typeof setInterval> | undefined

  function stopTimer() {
    if (timer) clearInterval(timer)
    timer = undefined
  }

  /** Marks the run as started so callers can open progress UI before the request is sent. */
  function begin(item: Tunnel, mode: VncOperationMode) {
    stopTimer()
    Object.assign(state, { tunnel: item, mode, status: 'running', message: msg(vncMessages[mode].progress, [item.name]), output: '', elapsed: 0 })
    timer = setInterval(() => {
      state.elapsed++
    }, 1000)
  }

  /** Sends the request for a run started with begin(); resolves whether it succeeded. */
  async function finish(item: Tunnel, mode: VncOperationMode): Promise<boolean> {
    try {
      const result = await api<TunnelInstallVNCResult>(tunnelPath(item.id, mode === 'install' ? '/install-vnc' : '/uninstall-vnc'), 'POST', {})
      Object.assign(state, { status: 'success', message: result.message || msg(vncMessages[mode].success, [item.name]), output: result.output || '' })
      return true
    } catch (error) {
      Object.assign(state, { status: 'error', message: tunnelErrorText(error, vncMessages[mode].failed) })
      return false
    } finally {
      stopTimer()
    }
  }

  onBeforeUnmount(stopTimer)
  return { state, begin, finish, stopTimer }
}
