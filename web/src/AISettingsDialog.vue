<script setup lang="ts">
import { msg, t, display } from './i18n'
import { ref } from 'vue'
import {
  getAISettings,
  saveAISettings,
  testAISettings,
  type AIModelInput,
  type AIModelView,
  type AIProtocol,
} from './ai-api'

const emit = defineEmits<{ saved: [] }>()
const dialog = ref<HTMLDialogElement>()
const piPath = ref('')
const piDetected = ref(false)
const piVersion = ref('')
const denyListText = ref('')
const models = ref<(AIModelView & { pendingKey?: string; clearKey?: boolean })[]>([])

const editingId = ref('')
const draftName = ref('')
const draftProtocol = ref<AIProtocol>('openai-compat')
const draftModel = ref('')
const draftURL = ref('')
const draftKey = ref('')
const draftThinking = ref(true)

const busy = ref(false)
const testing = ref(false)
const loaded = ref(false)
const error = ref('')
const note = ref('')

function resetDraft() {
  editingId.value = ''
  draftName.value = ''
  draftProtocol.value = 'openai-compat'
  draftModel.value = ''
  draftURL.value = ''
  draftKey.value = ''
  draftThinking.value = true
}

function protocolPlaceholder(protocol: AIProtocol) {
  if (protocol === 'anthropic-compat') return 'https://api.anthropic.com'
  if (protocol === 'gemini-compat') return 'https://generativelanguage.googleapis.com'
  return 'https://api.openai.com/v1'
}

function protocolLabel(protocol: AIProtocol) {
  if (protocol === 'anthropic-compat') return t('ai.protocolAnthropic')
  if (protocol === 'gemini-compat') return t('ai.protocolGemini')
  return t('ai.protocolOpenAI')
}

async function show() {
  error.value = ''
  note.value = ''
  busy.value = true
  loaded.value = false
  resetDraft()
  dialog.value?.showModal()
  try {
    const view = await getAISettings()
    piPath.value = view.pi_path
    piDetected.value = view.pi_detected
    piVersion.value = view.pi_version || ''
    denyListText.value = (view.deny_list || []).join(', ')
    models.value = (view.models || []).map(m => ({ ...m }))
    loaded.value = true
  } catch (e) {
    error.value = e instanceof Error ? e.message : msg('ai.loadFailed')
  } finally {
    busy.value = false
  }
}

function editModel(item: AIModelView & { pendingKey?: string; clearKey?: boolean }) {
  editingId.value = item.id
  draftName.value = item.name
  draftProtocol.value = item.protocol
  draftModel.value = item.model
  draftURL.value = item.api_url
  draftKey.value = item.pendingKey || ''
  draftThinking.value = item.supports_thinking
}

function removeModel(id: string) {
  models.value = models.value.filter(m => m.id !== id)
  if (editingId.value === id) resetDraft()
}

function applyDraft() {
  const model = draftModel.value.trim()
  if (!model) {
    error.value = msg('ai.modelRequired')
    return
  }
  error.value = ''
  const name = draftName.value.trim() || model
  const apiUrl = draftURL.value.trim()
  const key = draftKey.value.trim()
  if (editingId.value) {
    models.value = models.value.map(item => {
      if (item.id !== editingId.value) return item
      return {
        ...item,
        name,
        protocol: draftProtocol.value,
        model,
        api_url: apiUrl,
        supports_thinking: draftThinking.value,
        has_api_key: item.has_api_key || !!key,
        pendingKey: key || item.pendingKey,
        clearKey: false,
      }
    })
  } else {
    models.value.push({
      id: `local-${Date.now()}-${Math.random().toString(16).slice(2, 6)}`,
      name,
      protocol: draftProtocol.value,
      model,
      api_url: apiUrl,
      supports_thinking: draftThinking.value,
      has_api_key: !!key,
      pendingKey: key,
    })
  }
  resetDraft()
}

function buildPayload(): { pi_path: string; deny_list: string[]; models: AIModelInput[] } {
  const denyList = denyListText.value
    .split(/[,\n]/)
    .map(v => v.trim())
    .filter(Boolean)
  const payloadModels: AIModelInput[] = models.value.map(m => ({
    id: m.id.startsWith('local-') ? '' : m.id,
    name: m.name,
    protocol: m.protocol,
    model: m.model,
    api_url: m.api_url,
    supports_thinking: m.supports_thinking,
    api_key: m.pendingKey || undefined,
    clear_api_key: m.clearKey || undefined,
  }))
  return {
    pi_path: piPath.value.trim(),
    deny_list: denyList,
    models: payloadModels,
  }
}

async function save() {
  if (draftModel.value.trim()) applyDraft()
  busy.value = true
  error.value = ''
  note.value = ''
  try {
    const view = await saveAISettings(buildPayload())
    piPath.value = view.pi_path
    piDetected.value = view.pi_detected
    piVersion.value = view.pi_version || ''
    denyListText.value = (view.deny_list || []).join(', ')
    models.value = (view.models || []).map(m => ({ ...m }))
    note.value = msg('ai.saved')
    emit('saved')
  } catch (e) {
    error.value = e instanceof Error ? e.message : msg('ai.saveFailed')
  } finally {
    busy.value = false
  }
}

async function runTest() {
  testing.value = true
  error.value = ''
  note.value = ''
  try {
    const model = draftModel.value.trim() || models.value[0]?.model || ''
    const protocol = draftModel.value.trim() ? draftProtocol.value : (models.value[0]?.protocol || 'openai-compat')
    const apiUrl = draftModel.value.trim() ? draftURL.value.trim() : (models.value[0]?.api_url || '')
    const apiKey = draftModel.value.trim() ? draftKey.value.trim() : (models.value[0]?.pendingKey || '')
    const modelId = draftModel.value.trim() ? (editingId.value.startsWith('local-') ? '' : editingId.value) : (models.value[0]?.id?.startsWith('local-') ? '' : models.value[0]?.id || '')
    const res = await testAISettings({
      pi_path: piPath.value.trim(),
      protocol,
      model,
      api_url: apiUrl,
      api_key: apiKey,
      model_id: modelId,
    })
    piDetected.value = res.pi_detected
    piVersion.value = res.pi_version || ''
    note.value = res.pi_detected ? msg('ai.testOkPi') : msg('ai.testOkBuiltin')
  } catch (e) {
    error.value = e instanceof Error ? e.message : msg('ai.testFailed')
  } finally {
    testing.value = false
  }
}

defineExpose({ show })
</script>

<template>
  <dialog ref="dialog" class="ai-settings-dialog" :aria-label="t('ai.settingsTitle')">
    <div class="dialog-heading">
      <h2>{{ t('ai.settingsTitle') }}</h2>
      <button class="close-button" :aria-label="t('feature.close')" @click="dialog?.close()">×</button>
    </div>
    <form @submit.prevent="save">
      <div class="dialog-content">
        <p class="hint">{{ t('ai.settingsHint') }}</p>
        <div class="ai-settings-row">
          <label>
            {{ t('ai.piPath') }}
            <input v-model="piPath" :disabled="busy" :placeholder="t('ai.piPathPlaceholder')" />
          </label>
          <span class="ai-pi-status" :class="{ ready: piDetected }">
            {{ display(piDetected ? (piVersion ? `${t('ai.piReady')} (${piVersion})` : t('ai.piReady')) : t('ai.piBuiltinFallback')) }}
          </span>
        </div>
        <label>
          {{ t('ai.denyList') }}
          <input v-model="denyListText" :disabled="busy" />
        </label>

        <h3>{{ t('ai.modelListHeading') }}</h3>
        <div v-if="models.length" class="ai-model-list">
          <div v-for="item in models" :key="item.id" class="ai-model-item">
            <div class="ai-model-meta">
              <strong>{{ display(item.name) }}</strong>
              <span class="badge">{{ display(protocolLabel(item.protocol)) }}</span>
              <span v-if="item.supports_thinking" class="badge">{{ t('ai.thinkingBadge') }}</span>
              <span v-if="item.has_api_key" class="badge">{{ t('ai.keySavedBadge') }}</span>
              <small class="muted">{{ display(item.model) }} · {{ display(item.api_url || t('ai.defaultEndpoint')) }}</small>
            </div>
            <div class="row-actions">
              <button type="button" :disabled="busy" @click="editModel(item)">{{ t('text.051836569928') }}</button>
              <button type="button" class="danger-text" :disabled="busy" @click="removeModel(item.id)">{{ t('text.2f9daa828907') }}</button>
            </div>
          </div>
        </div>
        <p v-else class="hint">{{ t('ai.noModelsYet') }}</p>

        <h3>{{ display(editingId ? t('ai.editModelHeading') : t('ai.addModelHeading')) }}</h3>
        <div class="ai-model-grid">
          <label>
            {{ t('ai.modelName') }}
            <input v-model="draftName" :disabled="busy" :placeholder="t('ai.modelNamePlaceholder')" />
          </label>
          <label>
            {{ t('ai.protocol') }}
            <select v-model="draftProtocol" :disabled="busy">
              <option value="openai-compat">{{ t('ai.protocolOpenAI') }}</option>
              <option value="anthropic-compat">{{ t('ai.protocolAnthropic') }}</option>
              <option value="gemini-compat">{{ t('ai.protocolGemini') }}</option>
            </select>
          </label>
          <label>
            {{ t('ai.modelId') }}
            <input v-model="draftModel" :disabled="busy" :placeholder="t('ai.modelIdPlaceholder')" />
          </label>
          <label>
            {{ t('ai.thinkingSupport') }}
            <select v-model="draftThinking" :disabled="busy">
              <option :value="true">{{ t('ai.thinkingEnabled') }}</option>
              <option :value="false">{{ t('ai.thinkingDisabled') }}</option>
            </select>
          </label>
        </div>
        <label>
          {{ t('ai.apiUrl') }}
          <input v-model="draftURL" :disabled="busy" :placeholder="protocolPlaceholder(draftProtocol)" />
        </label>
        <label>
          {{ t('ai.apiKey') }}
          <input v-model="draftKey" type="password" autocomplete="new-password" :disabled="busy" :placeholder="editingId ? t('ai.apiKeyKeepPlaceholder') : t('ai.apiKeyPlaceholder')" />
        </label>
        <div class="ai-draft-actions">
          <button type="button" :disabled="busy" @click="applyDraft">
            {{ display(editingId ? t('ai.updateModelBtn') : t('ai.addModelBtn')) }}
          </button>
          <button v-if="editingId" type="button" :disabled="busy" @click="resetDraft">{{ t('text.2cd0f3be8738') }}</button>
        </div>

        <p v-if="error" class="error" role="alert">{{ display(error) }}</p>
        <p v-if="note" role="status">{{ display(note) }}</p>
      </div>
      <div class="dialog-footer">
        <button type="button" :disabled="busy || testing || !loaded" @click="runTest">
          {{ display(testing ? t('ai.testing') : t('ai.testConnection')) }}
        </button>
        <button type="button" @click="dialog?.close()">{{ t('text.3fd47edce45b') }}</button>
        <button class="primary" type="submit" :disabled="busy || !loaded">
          {{ display(busy ? t('text.7281e973958f') : t('text.a3030bf8f16d')) }}
        </button>
      </div>
    </form>
  </dialog>
</template>

<style>
.ai-settings-dialog {
  width: min(640px, 94vw);
  max-height: 90vh;
  max-height: 90dvh;
  overflow: hidden;
}

.ai-settings-dialog[open] {
  display: flex;
  flex-direction: column;
}

.ai-settings-dialog > form {
  display: flex;
  flex-direction: column;
  min-height: 0;
}

.ai-settings-dialog .dialog-content {
  overflow: auto;
  min-height: 0;
}

.ai-settings-dialog .dialog-content h3 {
  margin: 14px 0 8px;
  padding-top: 10px;
  border-top: 1px solid var(--border-subtle);
  font-size: 13px;
  font-weight: 600;
  color: var(--text-primary);
}

.ai-settings-row {
  display: flex;
  align-items: flex-end;
  gap: 8px;
  flex-wrap: wrap;
}

.ai-settings-row > label {
  flex: 1;
  min-width: 200px;
}

.ai-pi-status {
  font-size: 11.5px;
  padding: 5px 8px;
  border-radius: 6px;
  border: 1px solid var(--border-default);
  background: var(--bg-subtle);
  color: var(--text-secondary);
  margin-bottom: 2px;
}

.ai-pi-status.ready {
  color: var(--success-text);
  background: var(--success-bg);
  border-color: var(--success-border);
}

.ai-model-list {
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.ai-model-item {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 8px 10px;
  border: 1px solid var(--border-subtle);
  border-radius: 8px;
  background: var(--bg-subtle);
}

.ai-model-meta {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 6px;
  min-width: 0;
}

.ai-model-meta small {
  width: 100%;
  word-break: break-all;
}

.ai-model-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 8px;
}

.ai-draft-actions {
  display: flex;
  gap: 8px;
  margin-top: 8px;
}

@media (max-width: 560px) {
  .ai-model-grid {
    grid-template-columns: 1fr;
  }
}
</style>
