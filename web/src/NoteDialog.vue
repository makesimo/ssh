<script setup lang="ts">
import { msg, t, display } from './i18n'
import { confirmAction } from './confirm'
import { computed, onBeforeUnmount, ref } from 'vue'
import type { Target } from './api'
import { errorText, machineAPI, MachineError } from './machine-api'
import GenUIBlock from './genui/GenUIBlock.vue'
import './genui/genui.css'

const emit = defineEmits<{
  openTerminal: [target: Target]
  updated: [targetId: string, hasNote: boolean]
}>()

const dialog = ref<HTMLDialogElement>()
const target = ref<Target>()
const mode = ref<'preview' | 'edit'>('preview')
const content = ref(''), saved = ref(''), version = ref('')
const busy = ref(false), loaded = ref(false), error = ref(''), notice = ref('')
const dirty = computed(() => loaded.value && content.value !== saved.value)
let controller: AbortController | undefined

function extractGenUICode(raw: string): string {
  const trimmed = raw.trim()
  if (!trimmed) return ''
  const fenced = trimmed.match(/^```(?:ui)?[ \t]*\r?\n([\s\S]*?)\r?\n```$/i)
  return fenced ? fenced[1].trim() : trimmed
}

const dashboardCode = computed(() => extractGenUICode(content.value))

async function read() {
  if (!target.value || busy.value) return
  if (dirty.value && !(await confirmAction(display(msg('text.9d46f70819ef')), { danger: true }))) return
  busy.value = true; error.value = ''; notice.value = ''
  controller = new AbortController()
  try {
    const data = await machineAPI<{ content: string; version: string }>(target.value.id, 'notes', { op: 'read' }, controller.signal)
    content.value = saved.value = data.content; version.value = data.version; loaded.value = true
    emit('updated', target.value.id, Boolean(data.content.trim()))
  } catch (e) { error.value = errorText(e) }
  finally { busy.value = false }
}
function show(value: Target) {
  target.value = value; content.value = saved.value = version.value = ''; loaded.value = false
  mode.value = 'preview'
  error.value = ''; notice.value = ''
  dialog.value?.showModal()
  void read()
}
async function save() {
  if (!target.value || busy.value || !loaded.value) return
  busy.value = true; error.value = ''; notice.value = ''
  controller = new AbortController()
  try {
    const data = await machineAPI<{ version: string }>(target.value.id, 'notes', { op: 'write', content: content.value, version: version.value }, controller.signal)
    saved.value = content.value; version.value = data.version; notice.value = msg('text.6d1bf9f0107b')
    emit('updated', target.value.id, Boolean(content.value.trim()))
  } catch (e) {
    error.value = e instanceof MachineError && e.status === 409
      ? msg('text.92b9fb1a6de7')
      : errorText(e)
  } finally { busy.value = false }
}
function handlePreviewSend() {
  notice.value = t('machineDashboard.dialogSendHint')
}
async function jumpToTerminal() {
  if (!target.value || busy.value) return
  if (dirty.value && !(await confirmAction(display(msg('text.46a78c4e0039')), { danger: true }))) return
  const current = target.value
  dialog.value?.close()
  emit('openTerminal', current)
}
async function close() {
  if (busy.value) return
  if (dirty.value && !(await confirmAction(display(msg('text.46a78c4e0039')), { danger: true }))) return
  dialog.value?.close()
}
onBeforeUnmount(() => controller?.abort())
defineExpose({ show })
</script>

<template>
  <dialog ref="dialog" class="note-dialog" aria-labelledby="note-dialog-title" @cancel.prevent="close" @keydown.ctrl.s.prevent="save" @keydown.meta.s.prevent="save">
    <div class="dialog-heading">
      <h2 id="note-dialog-title">{{ display(target?.name) }} {{ t('text.c06926767460') }}</h2>
      <div class="note-dialog-head-controls">
        <div class="note-dialog-mode-tabs" role="tablist">
          <button
            type="button"
            role="tab"
            class="note-mode-btn"
            :class="{ active: mode === 'preview' }"
            :aria-selected="mode === 'preview'"
            @click="mode = 'preview'"
          >{{ t('machineDashboard.preview') }}</button>
          <button
            type="button"
            role="tab"
            class="note-mode-btn"
            :class="{ active: mode === 'edit' }"
            :aria-selected="mode === 'edit'"
            @click="mode = 'edit'"
          >{{ t('machineDashboard.editSource') }}</button>
        </div>
        <button class="close-button" :aria-label="t('text.94f7e2f52793')" :disabled="busy" @click="close">×</button>
      </div>
    </div>
    <div class="dialog-content">
      <p class="hint">{{ t('text.4347435b1507') }}</p>
      <div v-if="mode === 'preview'" class="note-dialog-preview-wrap">
        <div v-if="!loaded && busy" class="note-dialog-empty">
          <p>{{ t('text.3534428ca16c') }}</p>
        </div>
        <GenUIBlock
          v-else-if="dashboardCode"
          :code="dashboardCode"
          :complete="true"
          :state-key="`dialog-dashboard:${target?.id || ''}`"
          @send="handlePreviewSend"
        />
        <div v-else class="note-dialog-empty">
          <p>{{ t('machineDashboard.emptyDialogHint') }}</p>
          <div class="note-dialog-empty-actions">
            <button type="button" class="primary" :disabled="!target" @click="jumpToTerminal">{{ t('machineDashboard.openTerminalBtn') }}</button>
            <button type="button" @click="mode = 'edit'">{{ t('machineDashboard.editSource') }}</button>
          </div>
        </div>
      </div>
      <label v-else>{{ t('text.70470d8208e6') }}<textarea v-model="content" :disabled="busy || !loaded" :placeholder="t('machineDashboard.dslPlaceholder')" spellcheck="false" @input="notice = ''"></textarea></label>
      <p v-if="busy && loaded" role="status">{{ t('text.574ec7517de1') }}</p><p v-if="error" class="error" role="alert">{{ display(error) }}</p><p v-if="notice" role="status">{{ display(notice) }}</p>
    </div>
    <div class="dialog-footer">
      <button v-if="target" type="button" :disabled="busy" @click="jumpToTerminal">{{ t('machineDashboard.openTerminalBtn') }}</button>
      <button type="button" :disabled="busy" @click="read">{{ t('text.df7392cc96be') }}</button>
      <button type="button" :disabled="busy" @click="close">{{ t('text.3fd47edce45b') }}</button>
      <button type="button" class="primary" :disabled="busy || !loaded || !dirty" @click="save">{{ t('text.b3e264887d50') }}</button>
    </div>
  </dialog>
</template>

<style scoped>
.note-dialog {
  --note-dash-bg: #eef2fa;
  --note-dash-border: #ccd7ec;
  width: min(880px, calc(100vw - 28px));
}

:root[data-theme='dark'] .note-dialog {
  --note-dash-bg: #131b2e;
  --note-dash-border: #2a3b5e;
}

.note-dialog-head-controls {
  display: flex;
  align-items: center;
  gap: 8px;
}

.note-dialog-mode-tabs {
  display: inline-flex;
  align-items: center;
  gap: 2px;
  padding: 2px;
  border-radius: 6px;
  border: 1px solid var(--border-default, var(--border));
  background: var(--bg-subtle, var(--subtle));
}

.note-mode-btn {
  min-height: 26px;
  padding: 2px 10px;
  font-size: 12px;
  border: none;
  border-radius: 4px;
  background: transparent;
  color: var(--text-muted, var(--muted));
}

.note-mode-btn.active {
  background: var(--bg-surface, var(--surface));
  color: var(--text-primary, var(--ink));
  font-weight: 600;
  box-shadow: 0 1px 2px rgba(0, 0, 0, 0.06);
}

.note-dialog-preview-wrap {
  min-height: 240px;
  max-height: 56vh;
  overflow: auto;
  border: 1px solid var(--note-dash-border);
  border-radius: 8px;
  padding: 14px 16px;
  background: var(--note-dash-bg);
}

.note-dialog-preview-wrap :deep(.genui-block) {
  background: transparent;
  border: none;
  border-radius: 0;
  box-shadow: none;
}

.note-dialog-preview-wrap :deep(.genui-roots) {
  padding: 0 0 8px;
}

.note-dialog-preview-wrap :deep(.genui-block-footer) {
  padding: 4px 0 0;
}

.note-dialog-preview-wrap :deep(.genui-metric),
.note-dialog-preview-wrap :deep(.genui-kv),
.note-dialog-preview-wrap :deep(.genui-table-wrap),
.note-dialog-preview-wrap :deep(.genui-table th),
.note-dialog-preview-wrap :deep(.genui-details),
.note-dialog-preview-wrap :deep(.genui-list-item),
.note-dialog-preview-wrap :deep(.genui-finding-item),
.note-dialog-preview-wrap :deep(.genui-status-row),
.note-dialog-preview-wrap :deep(.genui-gauge),
.note-dialog-preview-wrap :deep(.genui-code),
.note-dialog-preview-wrap :deep(.genui-logs),
.note-dialog-preview-wrap :deep(.genui-draft),
.note-dialog-preview-wrap :deep(.genui-source-pre),
.note-dialog-preview-wrap :deep(.genui-callout:not(.is-warn):not(.is-bad):not(.is-good):not(.is-info)),
.note-dialog-preview-wrap :deep(.genui-text.tone-info),
.note-dialog-preview-wrap :deep(.genui-mini-btn),
.note-dialog-preview-wrap :deep(.genui-btn:not(.is-primary):not(.is-destructive)),
.note-dialog-preview-wrap :deep(.genui-choice-btn:not(.active)),
.note-dialog-preview-wrap :deep(.genui-followup-chip) {
  background: transparent;
  border-color: var(--note-dash-border);
}

.note-dialog-preview-wrap :deep(.genui-tabs-bar),
.note-dialog-preview-wrap :deep(.genui-kv-row),
.note-dialog-preview-wrap :deep(.genui-table th),
.note-dialog-preview-wrap :deep(.genui-table td),
.note-dialog-preview-wrap :deep(.genui-details-body),
.note-dialog-preview-wrap :deep(.genui-code-head),
.note-dialog-preview-wrap :deep(.genui-draft-head),
.note-dialog-preview-wrap :deep(.genui-divider) {
  border-color: var(--note-dash-border);
}

.note-dialog-empty {
  min-height: 200px;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 12px;
  text-align: center;
  color: var(--muted);
  padding: 16px;
}

.note-dialog-empty p {
  max-width: 480px;
  margin: 0;
  line-height: 1.6;
}

.note-dialog-empty-actions {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
  justify-content: center;
}

textarea {
  height: 45vh;
  min-height: 160px;
  resize: vertical;
  font-family: var(--font-mono);
  font-size: 13px;
  line-height: 1.65;
  padding: 12px 14px;
}
</style>
