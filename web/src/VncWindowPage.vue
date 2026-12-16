<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import type { Target } from './api'
import type { Tunnel } from './tunnels'
import { display, locale, msg, t } from './i18n'
import { changeTheme, theme } from './theme'
import { setPageTitle } from './page-title'
import { openMachineWindow, vncWindowTitle } from './open-machine-window'
import LanguageSwitcher from './LanguageSwitcher.vue'
import VncPanel from './VncPanel.vue'

const props = defineProps<{
  target?: Target | null
  tunnel?: Tunnel | null
  selection?: string
}>()

const vncStatus = ref('')
const vncConnected = ref(false)
const actionError = ref('')

const titleName = computed(() => props.target?.name || props.tunnel?.name || 'VNC')

watch(
  [titleName, locale],
  ([name]) => {
    setPageTitle(vncWindowTitle(name))
  },
  { immediate: true },
)

const subtitleText = computed(() => {
  if (props.target) {
    return `${props.target.host}:${props.target.port}`
  }
  if (props.tunnel) {
    const parts = [
      props.tunnel.os_type === 'windows' ? 'Windows' : 'Linux',
      props.tunnel.hostname || '',
      props.tunnel.local_ips?.length ? props.tunnel.local_ips[0] : '',
      props.tunnel.online ? msg('tunnel.statusOnline') : msg('tunnel.statusOffline'),
    ].filter(Boolean)
    return parts.join(' · ')
  }
  return ''
})

const tunnelWsPath = computed(() =>
  props.tunnel ? `/api/tunnels/${encodeURIComponent(props.tunnel.id)}/vnc` : undefined,
)

async function openTerminalManagement() {
  if (!props.target) return
  actionError.value = ''
  try {
    await openMachineWindow(props.target.id, props.selection || '')
  } catch (error) {
    actionError.value = error instanceof Error ? error.message : msg('text.98adbd7e940e')
  }
}
</script>

<template>
  <main class="vnc-window-page" :aria-label="t('vnc.windowAriaLabel')" data-vnc-window>
    <header class="vnc-window-header">
      <div class="vnc-window-title">
        <span class="vnc-window-badge">VNC</span>
        <strong :title="display(titleName)">{{ display(titleName) }}</strong>
        <span v-if="subtitleText" class="vnc-window-subtitle">{{ display(subtitleText) }}</span>
      </div>
      <div class="vnc-window-actions">
        <button
          v-if="target"
          type="button"
          class="vnc-header-btn"
          data-open-machine-from-vnc
          @click="openTerminalManagement"
        >
          {{ t('vnc.openTerminalWindow') }}
        </button>
        <button
          type="button"
          class="vnc-header-btn"
          :aria-label="display(theme === 'light' ? t('text.54e46b7d4249') : t('text.4c3a133c2cf9'))"
          @click="changeTheme"
        >
          {{ display(theme === 'light' ? t('text.ed7d2c54184b') : t('text.f56e7eff58bf')) }}
        </button>
        <LanguageSwitcher />
      </div>
    </header>
    <p v-if="actionError" class="vnc-window-error" role="alert">{{ display(actionError) }}</p>
    <div class="vnc-window-body">
      <VncPanel
        v-if="target"
        :target="target"
        :selection="selection"
        :active="true"
        :theme="theme"
        @status="(status, connected) => { vncStatus = status; vncConnected = connected }"
      />
      <VncPanel
        v-else-if="tunnel"
        :ws-path="tunnelWsPath"
        :enabled="tunnel.enabled && tunnel.online"
        :record-prefix="tunnel.id"
        :active="true"
        :theme="theme"
        @status="(status, connected) => { vncStatus = status; vncConnected = connected }"
      />
    </div>
  </main>
</template>

<style scoped>
.vnc-window-page {
  display: flex;
  flex-direction: column;
  width: 100vw;
  height: 100vh;
  overflow: hidden;
  background: var(--bg-canvas);
  color: var(--text-primary);
}
.vnc-window-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 8px 14px;
  border-bottom: 1px solid var(--border-subtle);
  background: var(--bg-surface);
  flex-shrink: 0;
  flex-wrap: wrap;
}
.vnc-window-title {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
  flex-wrap: wrap;
}
.vnc-window-title strong {
  font-size: 14px;
  font-weight: 600;
  color: var(--text-primary);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
  max-width: 40vw;
}
.vnc-window-badge {
  display: inline-flex;
  align-items: center;
  padding: 2px 7px;
  border-radius: 999px;
  font-size: 11px;
  font-weight: 700;
  letter-spacing: 0.04em;
  background: var(--accent);
  color: #fff;
}
.vnc-window-subtitle {
  font-size: 12px;
  color: var(--text-muted);
}
.vnc-window-actions {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}
.vnc-header-btn {
  padding: 4px 10px;
  font-size: 12px;
  border-radius: var(--radius-xs);
  border: 1px solid var(--border-default);
  background: var(--bg-surface);
  color: var(--text-primary);
  cursor: pointer;
}
.vnc-header-btn:hover {
  background: var(--bg-hover);
  border-color: var(--accent);
  color: var(--accent-text);
}
.vnc-window-error {
  margin: 0;
  padding: 6px 14px;
  font-size: 12px;
  background: var(--danger-bg);
  color: var(--danger-text);
  border-bottom: 1px solid var(--danger-border);
}
.vnc-window-body {
  display: flex;
  flex: 1 1 auto;
  min-height: 0;
}
</style>
