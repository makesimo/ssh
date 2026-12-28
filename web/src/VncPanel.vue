<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import RFB from '@novnc/novnc'
import type { Target } from './api'
import { connectionQuery } from './connection-query'
import { display, msg, t } from './i18n'

const props = defineProps<{
  target?: Target
  wsPath?: string
  enabled?: boolean
  recordPrefix?: string
  selection?: string
  active: boolean
  theme: string
  showPopout?: boolean
}>()

const emit = defineEmits<{
  status: [text: string, connected: boolean]
  popout: []
}>()

const container = ref<HTMLDivElement>()
const stage = ref<HTMLDivElement>()
const connected = ref(false)
const connecting = ref(false)
const desktopName = ref('')
const statusText = ref('')
const errorText = ref('')
const viewOnly = ref(false)
const scaleViewport = ref(true)
const needsPassword = ref(false)
const passwordInput = ref('')
const recording = ref(false)
const recordSeconds = ref(0)

let rfb: RFB | null = null
let generation = 0
let mediaRecorder: MediaRecorder | null = null
let recordStream: MediaStream | null = null
let recordChunks: BlobPart[] = []
let recordMimeType = 'video/webm'
let recordTimer: ReturnType<typeof setInterval> | undefined

const recordElapsedText = computed(() => {
  const m = String(Math.floor(recordSeconds.value / 60)).padStart(2, '0')
  const s = String(recordSeconds.value % 60).padStart(2, '0')
  return `${m}:${s}`
})

function pickRecordMimeType(): string {
  if (typeof MediaRecorder === 'undefined') return ''
  for (const candidate of ['video/webm;codecs=vp9', 'video/webm;codecs=vp8', 'video/webm', 'video/mp4']) {
    if (MediaRecorder.isTypeSupported(candidate)) return candidate
  }
  return ''
}

function stopRecording(save = true) {
  if (recordTimer) {
    clearInterval(recordTimer)
    recordTimer = undefined
  }
  const recorder = mediaRecorder
  mediaRecorder = null
  const stream = recordStream
  recordStream = null
  recording.value = false
  if (recorder && recorder.state !== 'inactive') {
    if (!save) {
      recorder.onstop = null
      recordChunks = []
    }
    try {
      recorder.stop()
    } catch {}
  }
  if (stream) {
    for (const track of stream.getTracks()) track.stop()
  }
}

function toggleRecording() {
  if (recording.value) {
    stopRecording(true)
    return
  }
  const canvas = stage.value?.querySelector('canvas')
  if (!canvas || typeof canvas.captureStream !== 'function' || typeof MediaRecorder === 'undefined') {
    errorText.value = msg('vnc.recordUnsupported')
    return
  }
  const mime = pickRecordMimeType()
  try {
    const stream = canvas.captureStream(15)
    const recorder = mime ? new MediaRecorder(stream, { mimeType: mime }) : new MediaRecorder(stream)
    recordMimeType = mime || recorder.mimeType || 'video/webm'
    recordChunks = []
    recordSeconds.value = 0
    recorder.ondataavailable = (ev: BlobEvent) => {
      if (ev.data && ev.data.size > 0) recordChunks.push(ev.data)
    }
    recorder.onstop = () => {
      if (!recordChunks.length) return
      const blob = new Blob(recordChunks, { type: recordMimeType })
      recordChunks = []
      const ext = recordMimeType.includes('mp4') ? 'mp4' : 'webm'
      const stamp = new Date().toISOString().replace(/[:.]/g, '-').slice(0, 19)
      const url = URL.createObjectURL(blob)
      const link = document.createElement('a')
      link.href = url
      const prefix = props.recordPrefix || props.target?.id || 'vnc'
      link.download = `${prefix}-desktop-${stamp}.${ext}`
      link.click()
      setTimeout(() => URL.revokeObjectURL(url), 1000)
    }
    recorder.start(1000)
    recordStream = stream
    mediaRecorder = recorder
    recording.value = true
    recordTimer = setInterval(() => {
      recordSeconds.value++
    }, 1000)
  } catch (err) {
    errorText.value = err instanceof Error ? err.message : msg('vnc.recordUnsupported')
    stopRecording(false)
  }
}

const isEnabled = computed(() => {
  if (props.wsPath) return props.enabled !== false
  return !!(props.target?.enabled && props.target?.vnc_enabled)
})

const wsURL = computed(() => {
  const proto = location.protocol === 'https:' ? 'wss:' : 'ws:'
  if (props.wsPath) {
    return `${proto}//${location.host}${props.wsPath}`
  }
  if (!props.target) return ''
  const query = props.selection
    ? `?connection=${encodeURIComponent(props.selection)}`
    : connectionQuery(props.target.id)
  return `${proto}//${location.host}/api/targets/${encodeURIComponent(props.target.id)}/vnc${query}`
})

function updateStatus(text: string, isConnected: boolean) {
  statusText.value = text
  connected.value = isConnected
  emit('status', text, isConnected)
}

function cleanupRFB() {
  stopRecording(true)
  generation++
  if (rfb) {
    try {
      rfb.disconnect()
    } catch {}
    rfb = null
  }
  connected.value = false
  connecting.value = false
}

function connect() {
  cleanupRFB()
  if (!stage.value || !isEnabled.value || !wsURL.value) {
    updateStatus(msg('vnc.disabled'), false)
    return
  }
  const currentGen = ++generation
  errorText.value = ''
  needsPassword.value = false
  passwordInput.value = ''
  desktopName.value = ''
  connecting.value = true
  updateStatus(msg('vnc.connecting'), false)

  try {
    const client = new RFB(stage.value, wsURL.value, {
      shared: true,
      wsProtocols: ['binary'],
    })
    client.viewOnly = viewOnly.value
    client.scaleViewport = scaleViewport.value
    client.resizeSession = false
    client.background = props.theme === 'dark' ? '#090b10' : '#f1f5f9'

    client.addEventListener('connect', () => {
      if (currentGen !== generation) return
      connecting.value = false
      needsPassword.value = false
      errorText.value = ''
      updateStatus(msg('vnc.connected'), true)
    })

    client.addEventListener('disconnect', (event: CustomEvent<{ clean?: boolean }>) => {
      if (currentGen !== generation) return
      stopRecording(true)
      connecting.value = false
      needsPassword.value = false
      const clean = !!event.detail?.clean
      if (!clean && !errorText.value) {
        errorText.value = msg('vnc.disconnectedUnexpected')
      }
      updateStatus(msg('vnc.disconnected'), false)
    })

    client.addEventListener('credentialsrequired', () => {
      if (currentGen !== generation) return
      needsPassword.value = true
      updateStatus(msg('vnc.passwordRequired'), false)
    })

    client.addEventListener('securityfailure', (event: CustomEvent<{ reason?: string }>) => {
      if (currentGen !== generation) return
      errorText.value = event.detail?.reason || msg('vnc.authFailed')
      updateStatus(msg('vnc.authFailed'), false)
    })

    client.addEventListener('desktopname', (event: CustomEvent<{ name?: string }>) => {
      if (currentGen !== generation) return
      desktopName.value = event.detail?.name || ''
    })

    rfb = client
  } catch (err) {
    connecting.value = false
    errorText.value = err instanceof Error ? err.message : msg('vnc.disconnectedUnexpected')
    updateStatus(msg('vnc.disconnected'), false)
  }
}

function submitPassword() {
  if (!rfb || !passwordInput.value) return
  const pwd = passwordInput.value
  passwordInput.value = ''
  needsPassword.value = false
  rfb.sendCredentials({ password: pwd })
}

function toggleViewOnly() {
  viewOnly.value = !viewOnly.value
  if (rfb) rfb.viewOnly = viewOnly.value
}

function toggleScale() {
  scaleViewport.value = !scaleViewport.value
  if (rfb) rfb.scaleViewport = scaleViewport.value
}

function sendCtrlAltDel() {
  if (!rfb || !connected.value || viewOnly.value) return
  rfb.sendCtrlAltDel()
}

async function toggleFullscreen() {
  if (!container.value) return
  try {
    if (document.fullscreenElement) {
      await document.exitFullscreen()
    } else {
      await container.value.requestFullscreen()
    }
  } catch {}
}

watch(
  () => [props.wsPath, props.enabled, props.target?.id, props.target?.vnc_enabled, props.selection],
  () => {
    connect()
  },
)

watch(
  () => props.theme,
  (nextTheme) => {
    if (rfb) rfb.background = nextTheme === 'dark' ? '#090b10' : '#f1f5f9'
  },
)

watch(
  () => props.active,
  (isActive) => {
    if (isActive && rfb && connected.value && !viewOnly.value) {
      rfb.focus()
    }
  },
)

onMounted(() => {
  connect()
})

onBeforeUnmount(() => {
  cleanupRFB()
})

defineExpose({ reconnect: connect })
</script>

<template>
  <div ref="container" class="vnc-panel" data-vnc-panel>
    <div class="vnc-toolbar">
      <div class="vnc-status">
        <i :class="{ online: connected }" />
        <span>{{ display(desktopName ? `${statusText} · ${desktopName}` : statusText) }}</span>
      </div>
      <div class="vnc-actions">
        <button
          type="button"
          class="vnc-btn"
          :aria-pressed="viewOnly"
          @click="toggleViewOnly"
        >{{ t('vnc.viewOnly') }}</button>
        <button
          type="button"
          class="vnc-btn"
          :aria-pressed="scaleViewport"
          @click="toggleScale"
        >{{ t('vnc.scaleViewport') }}</button>
        <button
          type="button"
          class="vnc-btn"
          :disabled="!connected || viewOnly"
          @click="sendCtrlAltDel"
        >Ctrl+Alt+Del</button>
        <button
          type="button"
          class="vnc-btn"
          :class="{ 'vnc-recording': recording }"
          data-vnc-record-btn
          :aria-pressed="recording"
          :disabled="!connected && !recording"
          @click="toggleRecording"
        >{{ display(recording ? `${t('vnc.recordStop')} (${recordElapsedText})` : t('vnc.recordStart')) }}</button>
        <button
          v-if="showPopout"
          type="button"
          class="vnc-btn"
          data-vnc-popout-btn
          @click="emit('popout')"
        >{{ t('vnc.popoutWindow') }}</button>
        <button
          type="button"
          class="vnc-btn"
          @click="toggleFullscreen"
        >{{ t('vnc.fullscreen') }}</button>
        <button
          type="button"
          class="vnc-btn"
          :disabled="connecting || !isEnabled"
          @click="connect"
        >↻ {{ t('machine.reconnect') }}</button>
      </div>
    </div>

    <div class="vnc-viewport">
      <div ref="stage" class="vnc-stage" />
      <form v-if="needsPassword" class="vnc-overlay" @submit.prevent="submitPassword">
        <div class="vnc-prompt-card">
          <h4>{{ t('vnc.passwordPromptTitle') }}</h4>
          <input
            v-model="passwordInput"
            type="password"
            autocomplete="off"
            :placeholder="t('vnc.passwordPlaceholder')"
            required
          />
          <button type="submit">{{ t('vnc.connectAction') }}</button>
        </div>
      </form>
      <div v-else-if="errorText && !connected && !connecting" class="vnc-overlay">
        <div class="vnc-prompt-card">
          <p class="vnc-error">{{ display(errorText) }}</p>
          <button type="button" @click="connect">{{ t('machine.reconnect') }}</button>
        </div>
      </div>
    </div>
  </div>
</template>

<style scoped>
.vnc-panel {
  display: flex;
  flex-direction: column;
  flex: 1 1 auto;
  min-height: 0;
  background: var(--bg-canvas);
}
.vnc-toolbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 6px 12px;
  border-bottom: 1px solid var(--border-subtle);
  background: var(--bg-subtle);
  flex-wrap: wrap;
}
.vnc-status {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: 12px;
  color: var(--text-secondary);
}
.vnc-status i {
  width: 8px;
  height: 8px;
  border-radius: 50%;
  background: var(--text-placeholder);
  display: inline-block;
}
.vnc-status i.online {
  background: #22c55e;
}
.vnc-actions {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
}
.vnc-btn {
  padding: 3px 9px;
  font-size: 12px;
  border-radius: var(--radius-xs);
  border: 1px solid var(--border-default);
  background: var(--bg-surface);
  color: var(--text-primary);
  cursor: pointer;
}
.vnc-btn:hover:not(:disabled) {
  background: var(--bg-hover);
  border-color: var(--border-strong);
}
.vnc-btn[aria-pressed='true'] {
  background: var(--accent-soft);
  border-color: var(--accent-border);
  color: var(--accent-text);
}
.vnc-btn[aria-pressed='true']:hover:not(:disabled) {
  background: var(--accent-soft-hover);
  border-color: var(--accent-hover);
}
.vnc-btn.vnc-recording {
  background: var(--danger-solid);
  border-color: var(--danger-solid);
  color: #fff;
}
.vnc-btn:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}
.vnc-viewport {
  position: relative;
  flex: 1 1 auto;
  min-height: 240px;
  overflow: hidden;
  background: var(--bg-canvas);
}
.vnc-stage {
  width: 100%;
  height: 100%;
}
.vnc-overlay {
  position: absolute;
  inset: 0;
  display: flex;
  align-items: center;
  justify-content: center;
  background: var(--bg-backdrop);
  padding: 16px;
}
.vnc-prompt-card {
  display: flex;
  flex-direction: column;
  gap: 10px;
  width: min(320px, 100%);
  padding: 16px;
  border-radius: var(--radius-md);
  border: 1px solid var(--border-default);
  background: var(--bg-surface);
  color: var(--text-primary);
  box-shadow: var(--shadow-md);
}
.vnc-prompt-card h4 {
  margin: 0;
  font-size: 14px;
}
.vnc-prompt-card input {
  padding: 8px 10px;
  border-radius: var(--radius-xs);
  border: 1px solid var(--border-default);
  background: var(--bg-input);
  color: var(--text-primary);
}
.vnc-prompt-card button {
  padding: 7px 12px;
  border-radius: var(--radius-xs);
  border: none;
  background: var(--accent);
  color: #fff;
  cursor: pointer;
}
.vnc-error {
  margin: 0;
  font-size: 13px;
  color: var(--danger-text);
}
</style>
