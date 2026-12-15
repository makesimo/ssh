<script setup lang="ts">
import { msg, t, display } from './i18n'
import { computed, ref } from 'vue'
import { api } from './api'
const props = defineProps<{ sshPort: string }>()
const emit = defineEmits<{ saved: [] }>()
const dialog = ref<HTMLDialogElement>()
const lanHost = ref('')
const host = ref(''), port = ref<number | ''>(''), error = ref(''), note = ref('')
const busy = ref(false), loaded = ref(false)
const localPreview = computed(() => {
  const targetHost = lanHost.value.trim() || '127.0.0.1'
  return `ssh -p ${props.sshPort || '2222'} <relay>@${targetHost}`
})
const externalPreview = computed(() => {
  const targetHost = host.value.trim()
  const targetPort = port.value === '' ? '' : String(port.value)
  if (!targetHost || !targetPort) return ''
  return `ssh -p ${targetPort} <relay>@${targetHost}`
})
async function show() {
  error.value = ''; note.value = ''; busy.value = true; loaded.value = false
  lanHost.value = ''; host.value = ''; port.value = ''; dialog.value?.showModal()
  try { const value = await api<{host: string; port: number; lan_host?: string}>('/relay-endpoint'); host.value = value.host; port.value = value.port || ''; lanHost.value = value.lan_host || ''; loaded.value = true }
  catch (e) { error.value = e instanceof Error ? e.message : msg('text.6aa27f14bff1') }
  finally { busy.value = false }
}
async function save() {
  busy.value = true; error.value = ''; note.value = ''
  try {
    const value = await api<{host: string; port: number; lan_host?: string}>('/relay-endpoint', 'PUT', { lan_host: lanHost.value.trim(), host: host.value.trim(), port: port.value === '' ? 0 : Number(port.value) })
    host.value = value.host; port.value = value.port || ''; lanHost.value = value.lan_host || ''; note.value = msg('text.a47d9ba5ca9f')
    emit('saved')
  } catch (e) { error.value = e instanceof Error ? e.message : msg('text.6309a3bb5ba4') }
  finally { busy.value = false }
}
defineExpose({ show })
</script>
<template>
  <dialog ref="dialog" class="relay-endpoint-dialog" :aria-label="t('text.7b83e4b10381')">
    <div class="dialog-heading"><h2>{{ t('text.7b83e4b10381') }}</h2><button class="close-button" :aria-label="t('text.b05b94e74334')" @click="dialog?.close()">×</button></div>
    <form @submit.prevent="save">
      <div class="dialog-content">
        <p class="relay-summary">{{ t('relayEntry.summary', [display(sshPort)]) }}</p>
        <section class="relay-card">
          <div class="relay-card-header">
            <h3>{{ t('relayEntry.localTitle') }}</h3>
            <span class="relay-card-tag">{{ t('relayEntry.localChannelTag') }}</span>
          </div>
          <div class="relay-field-row">
            <label>{{ t('relayEntry.localHost') }}<input v-model="lanHost" :disabled="busy" :placeholder="t('relayEntry.localPlaceholder')" /></label>
            <label class="relay-port-field">{{ t('relayEntry.listenPort') }}<input :value="display(sshPort)" disabled readonly /></label>
          </div>
          <div class="relay-preview"><span>{{ t('relayEntry.previewLabel') }}</span><code>{{ display(localPreview) }}</code></div>
          <p class="hint">{{ t('relayEntry.localHint') }}</p>
        </section>
        <section class="relay-card">
          <div class="relay-card-header">
            <h3>{{ t('relayEntry.externalTitle') }}</h3>
            <span class="relay-card-tag">{{ t('relayEntry.externalChannelTag') }}</span>
          </div>
          <div class="relay-field-row">
            <label>{{ t('text.02005857cfde') }}<input v-model="host" :disabled="busy" :placeholder="t('text.d8c3f24b3942')" /></label>
            <label class="relay-port-field">{{ t('text.5ca5388a530a') }}<input v-model="port" :disabled="busy" type="number" min="1" max="65535" step="1" :placeholder="t('text.6d14ed3a92b1')" /></label>
          </div>
          <div class="relay-preview">
            <span>{{ t('relayEntry.previewLabel') }}</span>
            <code v-if="externalPreview">{{ display(externalPreview) }}</code>
            <em v-else>{{ t('relayEntry.externalDisabledPreview') }}</em>
          </div>
          <p class="hint">{{ t('relayEntry.externalHint') }}</p>
        </section>
        <p v-if="error" class="error" role="alert">{{ display(error) }}</p>
        <p v-if="note" class="notice" role="status">{{ display(note) }}</p>
      </div>
      <div class="dialog-footer"><button type="button" @click="dialog?.close()">{{ t('text.3fd47edce45b') }}</button><button class="primary" :disabled="busy || !loaded">{{ display(busy ? t('text.7281e973958f') : t('text.a3030bf8f16d')) }}</button></div>
    </form>
  </dialog>
</template>

<style>
.relay-endpoint-dialog {
  width: min(560px, calc(100vw - 32px));
  max-width: calc(100vw - 32px);
  max-height: 90vh;
  max-height: 90dvh;
  overflow: hidden;
}

.relay-endpoint-dialog[open] {
  display: flex;
  flex-direction: column;
}

.relay-endpoint-dialog > form {
  display: flex;
  flex-direction: column;
  min-height: 0;
}

.relay-endpoint-dialog .dialog-content {
  overflow: auto;
  min-height: 0;
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.relay-endpoint-dialog .relay-summary {
  margin: 0;
  font-size: 13px;
  line-height: 1.55;
  color: var(--text-secondary);
}

.relay-endpoint-dialog .relay-card {
  padding: 12px 14px;
  border: 1px solid var(--border-default);
  border-radius: var(--radius-md);
  background: var(--bg-subtle);
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.relay-endpoint-dialog .relay-card-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}

.relay-endpoint-dialog .relay-card-header h3 {
  margin: 0;
  font-size: 13.5px;
  font-weight: 600;
  color: var(--text-primary);
}

.relay-endpoint-dialog .relay-card-tag {
  font-size: 11.5px;
  color: var(--text-muted);
}

.relay-endpoint-dialog .relay-field-row {
  display: grid;
  grid-template-columns: minmax(0, 1fr) 128px;
  gap: 10px;
}

.relay-endpoint-dialog .relay-field-row label {
  margin: 0;
}

.relay-endpoint-dialog .relay-preview {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 6px 9px;
  border-radius: var(--radius-sm);
  background: var(--bg-surface);
  border: 1px solid var(--border-subtle);
  font-size: 12px;
  color: var(--text-muted);
  min-width: 0;
}

.relay-endpoint-dialog .relay-preview span {
  flex-shrink: 0;
}

.relay-endpoint-dialog .relay-preview code {
  font-family: var(--font-mono);
  font-size: 12px;
  color: var(--text-primary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.relay-endpoint-dialog .relay-preview em {
  font-style: normal;
  color: var(--text-muted);
}

.relay-endpoint-dialog .relay-card .hint {
  margin: 0;
  font-size: 12px;
  line-height: 1.5;
}

.relay-endpoint-dialog .dialog-heading,
.relay-endpoint-dialog .dialog-footer {
  flex-shrink: 0;
}

@media (max-width: 520px) {
  .relay-endpoint-dialog .relay-field-row {
    grid-template-columns: 1fr;
  }
}
</style>
