<script setup lang="ts">
import { msg, t, display } from './i18n'
import { computed, ref } from 'vue'
import { native } from './desktop'
import { copyText } from './relay-access'
import {
  getAISettings,
  saveAISettings,
  testAISettings,
  type AIEngineMode,
  type AIModelInput,
  type AIModelView,
  type AIProtocol,
} from './ai-api'

const deepSeekApiUrl = 'https://api.deepseek.com/v1'
const deepSeekKeysUrl = 'https://platform.deepseek.com/api_keys'
const nodeMirrorUrl = 'https://npmmirror.com/mirrors/node/latest-v22.x/'
const piChinaInstallCmd = 'npm install -g @mariozechner/pi-coding-agent --registry=https://registry.npmmirror.com'

const emit = defineEmits<{ saved: [] }>()
const dialog = ref<HTMLDialogElement>()
const engineMode = ref<AIEngineMode>('auto')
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
const draftShowKey = ref(false)
const draftThinking = ref(true)

const editingModel = computed(() => models.value.find(item => item.id === editingId.value) || null)

function maskSecretPreview(raw: string): string {
  const trimmed = raw.trim()
  if (!trimmed) return ''
  const chars = Array.from(trimmed)
  if (chars.length <= 4) return '•'.repeat(chars.length)
  if (chars.length <= 10) return `${chars.slice(0, 2).join('')}••••${chars.slice(-2).join('')}`
  return `${chars.slice(0, 4).join('')}••••${chars.slice(-4).join('')}`
}

const busy = ref(false)
const testing = ref(false)
const loaded = ref(false)
const error = ref('')
const note = ref('')
const piCopied = ref(false)
const piInstallExpanded = ref(false)
const modelFormExpanded = ref(true)

function applyDeepSeekPreset() {
  editingId.value = ''
  draftName.value = 'deepseek'
  draftProtocol.value = 'openai-compat'
  draftModel.value = 'deepseek-flash'
  draftURL.value = deepSeekApiUrl
  draftThinking.value = true
}

function resetDraft(useDeepSeekDefault = true) {
  editingId.value = ''
  draftKey.value = ''
  draftShowKey.value = false
  if (useDeepSeekDefault) {
    applyDeepSeekPreset()
    return
  }
  draftName.value = ''
  draftProtocol.value = 'openai-compat'
  draftModel.value = ''
  draftURL.value = ''
  draftThinking.value = true
}

async function openExternalLink(url: string, event: MouseEvent) {
  if (!native) return
  event.preventDefault()
  try {
    await native.OpenExternalURL(url)
  } catch (e) {
    error.value = e instanceof Error ? e.message : String(e)
  }
}

async function copyPiInstallCmd() {
  try {
    await copyText(piChinaInstallCmd, dialog.value)
    piCopied.value = true
    setTimeout(() => { piCopied.value = false }, 2000)
  } catch {
    error.value = msg('ai.genuiCopyFailed')
  }
}

function protocolPlaceholder(protocol: AIProtocol) {
  if (protocol === 'anthropic-compat') return 'https://api.anthropic.com'
  if (protocol === 'gemini-compat') return 'https://generativelanguage.googleapis.com'
  return deepSeekApiUrl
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
  piInstallExpanded.value = false
  resetDraft()
  dialog.value?.showModal()
  try {
    const view = await getAISettings()
    engineMode.value = view.engine_mode || 'auto'
    piPath.value = view.pi_path
    piDetected.value = view.pi_detected
    piVersion.value = view.pi_version || ''
    denyListText.value = (view.deny_list || []).join(', ')
    models.value = (view.models || []).map(m => ({ ...m }))
    modelFormExpanded.value = models.value.length === 0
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
  modelFormExpanded.value = true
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
        masked_api_key: key ? maskSecretPreview(key) : item.masked_api_key,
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
      masked_api_key: key ? maskSecretPreview(key) : undefined,
      pendingKey: key,
    })
  }
  resetDraft()
  if (models.value.length > 0) modelFormExpanded.value = false
}

function buildPayload(): { engine_mode: AIEngineMode; pi_path: string; deny_list: string[]; models: AIModelInput[] } {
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
    engine_mode: engineMode.value,
    pi_path: piPath.value.trim(),
    deny_list: denyList,
    models: payloadModels,
  }
}

async function save() {
  if (modelFormExpanded.value && draftModel.value.trim() && (editingId.value || draftKey.value.trim() || models.value.length === 0)) applyDraft()
  busy.value = true
  error.value = ''
  note.value = ''
  try {
    const view = await saveAISettings(buildPayload())
    engineMode.value = view.engine_mode || 'auto'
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
      engine_mode: engineMode.value,
      pi_path: piPath.value.trim(),
      protocol,
      model,
      api_url: apiUrl,
      api_key: apiKey,
      model_id: modelId,
    })
    piDetected.value = res.pi_detected
    piVersion.value = res.pi_version || ''
    note.value = res.engine === 'pi-rpc' ? msg('ai.testOkPi') : msg('ai.testOkBuiltin')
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
        <p class="hint ai-top-hint">{{ t('ai.settingsHint') }}</p>

        <section class="ai-section-card">
          <div class="ai-model-grid">
            <label>
              {{ t('ai.engineMode') }}
              <select v-model="engineMode" :disabled="busy">
                <option value="auto">{{ t('ai.engineModeAuto') }}</option>
                <option value="pi">{{ t('ai.engineModePi') }}</option>
                <option value="builtin">{{ t('ai.engineModeBuiltin') }}</option>
              </select>
            </label>
            <label>
              {{ t('ai.piPath') }}
              <input v-model="piPath" :disabled="busy || engineMode === 'builtin'" :placeholder="t('ai.piPathPlaceholder')" />
            </label>
          </div>
          <div class="ai-engine-status-row">
            <span class="ai-pi-status" :class="{ ready: engineMode !== 'builtin' && piDetected }">
              {{ display(engineMode === 'builtin' ? t('ai.engineUsingBuiltin') : piDetected ? (piVersion ? `${t('ai.piReady')} (${piVersion})` : t('ai.piReady')) : t('ai.piBuiltinFallback')) }}
            </span>
            <span class="hint">{{ t('ai.engineRecommendPi') }}</span>
            <button type="button" class="inline-link ai-install-toggle" :aria-expanded="piInstallExpanded" @click="piInstallExpanded = !piInstallExpanded">
              {{ t('ai.piInstallToggle') }} {{ piInstallExpanded ? '▴' : '▾' }}
            </button>
          </div>
          <div v-if="piInstallExpanded" class="ai-pi-install-box">
            <div class="ai-pi-install-cmd">
              <span class="ai-install-step">1. Node.js</span>
              <span class="hint ai-node-download-hint">
                {{ t('ai.nodeInstallHint') }}
                <a class="ai-official-link" :href="nodeMirrorUrl" target="_blank" rel="noopener noreferrer" @click="openExternalLink(nodeMirrorUrl, $event)">{{ t('ai.nodeMirrorLink') }} ↗</a>
              </span>
            </div>
            <div class="ai-pi-install-cmd">
              <span class="ai-install-step">2. pi</span>
              <code>{{ piChinaInstallCmd }}</code>
              <button type="button" @click="copyPiInstallCmd">{{ display(piCopied ? t('ai.genuiCopied') : t('ai.genuiCopy')) }}</button>
            </div>
          </div>
        </section>

        <section class="ai-section-card">
          <h3>{{ t('ai.modelListHeading') }}</h3>
          <div v-if="models.length" class="ai-model-list">
            <div v-for="item in models" :key="item.id" class="ai-model-item">
              <div class="ai-model-meta">
                <strong>{{ display(item.name) }}</strong>
                <small class="muted">
                  {{ display(protocolLabel(item.protocol)) }}
                  <template v-if="item.supports_thinking"> / {{ t('ai.thinkingBadge') }}</template>
                  <template v-if="item.has_api_key"> / {{ t('ai.keySavedBadge') }}<template v-if="item.masked_api_key"> ({{ display(item.masked_api_key) }})</template></template>
                </small>
                <small class="muted">{{ display(item.model) }} ({{ display(item.api_url || t('ai.defaultEndpoint')) }})</small>
              </div>
              <div class="row-actions">
                <button type="button" :disabled="busy" @click="editModel(item)">{{ t('text.051836569928') }}</button>
                <button type="button" class="danger-text" :disabled="busy" @click="removeModel(item.id)">{{ t('text.2f9daa828907') }}</button>
              </div>
            </div>
          </div>
          <p v-else-if="loaded" class="hint ai-empty-hint">{{ t('ai.noModelsYet') }}</p>
        </section>

        <section class="ai-section-card">
          <div class="ai-section-toggle-row">
            <button type="button" class="ai-section-toggle" :aria-expanded="modelFormExpanded" @click="if (editingId) resetDraft(); modelFormExpanded = !modelFormExpanded">
              <span>{{ display(editingId ? t('ai.editModelHeading') : t('ai.addModelHeading')) }}</span>
              <span class="ai-section-chevron" aria-hidden="true">{{ modelFormExpanded ? '▴' : '▾' }}</span>
            </button>
          </div>
          <template v-if="modelFormExpanded">
          <div v-if="!editingId" class="ai-preset-row">
            <span class="ai-preset-label">{{ t('ai.quickPreset') }}</span>
            <button type="button" class="ai-preset-btn" :class="{ active: draftURL === deepSeekApiUrl && draftModel === 'deepseek-flash' }" :disabled="busy" @click="applyDeepSeekPreset()">DeepSeek</button>
            <button type="button" class="ai-preset-btn" :disabled="busy" @click="resetDraft(false)">{{ t('ai.customPreset') }}</button>
          </div>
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
            <span class="ai-field-label-row">
              <span>{{ t('ai.apiKey') }}</span>
              <a class="ai-official-link" :href="deepSeekKeysUrl" target="_blank" rel="noopener noreferrer" @click="openExternalLink(deepSeekKeysUrl, $event)">{{ t('ai.getDeepSeekKey') }} ↗</a>
            </span>
            <div class="ai-key-input-row">
              <input v-model="draftKey" :type="draftShowKey ? 'text' : 'password'" autocomplete="new-password" :disabled="busy" :placeholder="editingId ? t('ai.apiKeyKeepPlaceholder') : t('ai.apiKeyPlaceholder')" />
              <button type="button" class="ai-key-toggle" :disabled="busy || !draftKey" @click="draftShowKey = !draftShowKey">
                {{ display(draftShowKey ? t('setup.hidePassword') : t('setup.showPassword')) }}
              </button>
            </div>
            <small v-if="draftKey.trim()" class="ai-key-preview">
              {{ display(t('apiKeys.maskedPreview', [maskSecretPreview(draftKey), String(Array.from(draftKey.trim()).length)])) }}
            </small>
            <small v-else-if="editingModel?.masked_api_key" class="ai-key-preview">
              {{ display(t('apiKeys.savedPreview', [editingModel.masked_api_key])) }}
            </small>
          </label>
          <div class="ai-draft-actions">
            <button type="button" :disabled="busy" @click="applyDraft">
              {{ display(editingId ? t('ai.updateModelBtn') : t('ai.addModelBtn')) }}
            </button>
            <button v-if="editingId || models.length > 0" type="button" :disabled="busy" @click="resetDraft(); modelFormExpanded = false">{{ t('text.2cd0f3be8738') }}</button>
          </div>
          </template>
        </section>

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
  width: min(740px, 94vw);
  max-height: 90vh;
  max-height: 90dvh;
  overflow: hidden;
}

.ai-settings-dialog select {
  background-color: var(--bg-input-subtle);
  color: var(--text-primary);
  border: 1px solid var(--border-default);
  border-radius: var(--radius-sm);
}

.ai-settings-dialog select:focus {
  background-color: var(--bg-input);
  border-color: var(--accent);
}

.ai-settings-dialog select option {
  background-color: var(--bg-surface);
  color: var(--text-primary);
}

.ai-engine-status-row {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
  margin: 4px 0 8px;
}

.ai-engine-status-row .ai-pi-status {
  flex-shrink: 0;
}

.ai-engine-status-row .hint {
  margin: 0;
  font-size: 11.5px;
  flex: 1;
  min-width: 180px;
}

.ai-install-toggle {
  margin-left: auto;
  flex-shrink: 0;
  font-size: 12px;
  font-weight: 500;
  color: var(--accent-text, var(--accent));
  padding: 0 2px;
  min-height: 0;
  border: 0;
  background: transparent;
  cursor: pointer;
}

.ai-settings-dialog .dialog-content {
  overflow: auto;
  min-height: 0;
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.ai-top-hint {
  margin: 0;
}

.ai-section-card {
  padding: 12px 14px;
  border-radius: var(--radius-md);
  background: var(--bg-subtle);
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.ai-section-card h3 {
  margin: 0;
  padding: 0;
  border: 0;
  font-size: 13px;
  font-weight: 600;
  color: var(--text-primary);
}

.ai-empty-hint {
  margin: 0;
}

.ai-section-toggle-row {
  margin: 0;
  padding: 0;
  border: 0;
}

.ai-section-toggle {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  padding: 2px 4px;
  min-height: 0;
  border: 0;
  background: transparent;
  font-size: 13px;
  font-weight: 600;
  color: var(--text-primary);
  cursor: pointer;
}

.ai-section-toggle:hover {
  color: var(--accent-text, var(--accent));
}

.ai-section-chevron {
  font-size: 11px;
  color: var(--text-muted);
}

.ai-node-download-hint {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
}

.ai-pi-install-box {
  margin: 6px 0 10px;
  padding: 8px 10px;
  border: 1px solid var(--border-subtle);
  border-radius: var(--radius-sm);
  background: var(--bg-subtle);
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.ai-pi-install-box .hint {
  margin: 0;
  font-size: 11.5px;
}

.ai-pi-install-cmd {
  display: flex;
  align-items: center;
  gap: 8px;
}

.ai-install-step {
  flex-shrink: 0;
  min-width: 62px;
  font-size: 11.5px;
  font-weight: 600;
  color: var(--text-secondary);
}

.ai-pi-install-cmd code {
  flex: 1;
  min-width: 0;
  padding: 4px 8px;
  border-radius: var(--radius-sm);
  background: var(--bg-surface);
  border: 1px solid var(--border-default);
  font-family: var(--font-mono);
  font-size: 11.5px;
  overflow-x: auto;
  white-space: nowrap;
}

.ai-pi-install-cmd button {
  flex-shrink: 0;
  padding: 3px 9px;
  min-height: 26px;
  font-size: 11.5px;
}

.ai-preset-row {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
  margin-bottom: 10px;
}

.ai-preset-label {
  font-size: 12px;
  color: var(--text-muted);
}

.ai-preset-btn {
  padding: 3px 9px;
  min-height: 26px;
  font-size: 11.5px;
  border-radius: var(--radius-full);
}

.ai-preset-btn.active {
  border-color: var(--accent-border);
  background: var(--accent-soft);
  color: var(--accent-text, var(--accent));
}

.ai-field-label-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}

.ai-official-link {
  font-size: 12px;
  font-weight: 500;
  color: var(--accent-text, var(--accent));
  text-decoration: none;
}

.ai-official-link:hover {
  text-decoration: underline;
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

.ai-key-input-row {
  display: flex;
  align-items: center;
  gap: 8px;
}

.ai-key-input-row input {
  flex: 1 1 auto;
  min-width: 0;
}

.ai-key-toggle {
  flex: 0 0 auto;
  height: 32px;
  padding: 0 10px;
}

.ai-key-preview {
  display: block;
  margin-top: 4px;
  font-size: 11px;
  font-family: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace;
  color: var(--text-muted);
}

@media (max-width: 560px) {
  .ai-model-grid {
    grid-template-columns: 1fr;
  }
}
</style>
