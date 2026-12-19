<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { display, msg, t } from './i18n'
import { confirmAction } from './confirm'
import GenUIBlock from './genui/GenUIBlock.vue'
import './genui/genui.css'
import MachineAIPanel from './MachineAIPanel.vue'
import './machine.css'
import {
  createAPIKey,
  deleteAPIKey,
  listAPIKeys,
  readAPIKeyNote,
  updateAPIKey,
  writeAPIKeyNote,
  type APIKeyItem,
} from './api-keys-api'

const props = defineProps<{
  active: boolean
  canManage: boolean
}>()

const items = ref<APIKeyItem[]>([])
const activeKeyId = ref('')
const search = ref('')
const loadingList = ref(false)
const hasLoaded = ref(false)
const listError = ref('')

// Note state
const noteMode = ref<'preview' | 'edit'>('preview')
const noteContent = ref('')
const noteSavedContent = ref('')
const noteVersion = ref('')
const noteLoading = ref(false)
const noteSaving = ref(false)
const noteError = ref('')
const noteStatus = ref('')
const noteConflict = ref(false)

// Create / Edit dialog state
const editorOpen = ref(false)
const editingId = ref('')
const savingKey = ref(false)
const editorError = ref('')
const formName = ref('')
const formTag = ref('')
const formBaseURL = ref('')
const formRemark = ref('')
const formKey = ref('')
const formSecret = ref('')
const formClearSecret = ref(false)

// Resizable AI column state (persisted)
const AI_WIDTH_STORAGE_KEY = 'ssh-gateway:apikey-ai-width'
const AI_MIN_WIDTH = 480
const AI_DEFAULT_WIDTH = 500
const NOTE_MIN_WIDTH = 240
const workspaceEl = ref<HTMLElement>()
const isResizingAI = ref(false)

function computeAIMaxWidth(): number {
  const totalWidth = workspaceEl.value?.clientWidth || Math.max(960, window.innerWidth - 220)
  const listWidth = window.innerWidth <= 1080 ? 210 : 230
  return Math.max(AI_MIN_WIDTH, Math.floor(totalWidth - listWidth - NOTE_MIN_WIDTH))
}

function loadSavedAIWidth(): number {
  const maxWidth = computeAIMaxWidth()
  try {
    const raw = localStorage.getItem(AI_WIDTH_STORAGE_KEY)
    const n = Number(raw)
    if (Number.isFinite(n) && n >= AI_MIN_WIDTH) {
      return Math.min(maxWidth, Math.round(n))
    }
  } catch {}
  return Math.max(AI_MIN_WIDTH, Math.min(maxWidth, AI_DEFAULT_WIDTH))
}

const aiMaxWidth = ref(computeAIMaxWidth())
const aiPanelWidth = ref(loadSavedAIWidth())

function setAIPanelWidth(value: number) {
  const maxWidth = computeAIMaxWidth()
  aiMaxWidth.value = maxWidth
  const next = Math.max(AI_MIN_WIDTH, Math.min(maxWidth, Math.round(value)))
  aiPanelWidth.value = next
  try {
    localStorage.setItem(AI_WIDTH_STORAGE_KEY, String(next))
  } catch {}
}

let stopAIDrag: (() => void) | undefined
function dragAIWidth(event: PointerEvent) {
  if (event.button !== 0) return
  const handle = event.currentTarget as HTMLElement
  handle.setPointerCapture(event.pointerId)
  isResizingAI.value = true
  const startX = event.clientX
  const startWidth = aiPanelWidth.value
  const move = (next: PointerEvent) => setAIPanelWidth(startWidth + (startX - next.clientX))
  stopAIDrag?.()
  stopAIDrag = () => {
    isResizingAI.value = false
    handle.removeEventListener('pointermove', move)
    handle.removeEventListener('pointerup', stopAIDrag!)
    handle.removeEventListener('pointercancel', stopAIDrag!)
  }
  handle.addEventListener('pointermove', move)
  handle.addEventListener('pointerup', stopAIDrag, { once: true })
  handle.addEventListener('pointercancel', stopAIDrag, { once: true })
}

function handleWindowResize() {
  const maxWidth = computeAIMaxWidth()
  aiMaxWidth.value = maxWidth
  if (aiPanelWidth.value > maxWidth) {
    aiPanelWidth.value = Math.max(AI_MIN_WIDTH, maxWidth)
  }
}

const workspaceStyle = computed(() => ({
  '--apikey-ai-width': `${aiPanelWidth.value}px`,
}))

const activeKey = computed(() => items.value.find(k => k.id === activeKeyId.value) || null)
const noteDirty = computed(() => noteContent.value !== noteSavedContent.value)
const aiPanelRef = ref<InstanceType<typeof MachineAIPanel>>()

function extractGenUICode(raw: string): string {
  const trimmed = raw.trim()
  if (!trimmed) return ''
  const fenced = trimmed.match(/^```(?:ui)?[ \t]*\r?\n([\s\S]*?)\r?\n```$/i)
  return fenced ? fenced[1].trim() : trimmed
}

const noteGenUICode = computed(() => extractGenUICode(noteContent.value))

function handleNoteAISend(prompt: string) {
  if (!prompt.trim()) return
  void aiPanelRef.value?.submitPrompt(prompt)
}

const filteredKeys = computed(() => {
  const q = search.value.trim().toLowerCase()
  if (!q) return items.value
  return items.value.filter(k =>
    `${k.name} ${k.tag} ${k.base_url} ${k.remark} ${k.masked_key}`.toLowerCase().includes(q),
  )
})

async function loadKeys(selectFirstIfEmpty = false) {
  loadingList.value = true
  listError.value = ''
  try {
    const res = await listAPIKeys()
    items.value = res.items || []
    hasLoaded.value = true
    if (activeKeyId.value && !items.value.some(k => k.id === activeKeyId.value)) {
      activeKeyId.value = items.value[0]?.id || ''
    } else if (selectFirstIfEmpty && !activeKeyId.value && items.value.length > 0) {
      activeKeyId.value = items.value[0].id
    }
  } catch (e) {
    listError.value = e instanceof Error ? e.message : msg('apiKeys.loadFailed')
  } finally {
    loadingList.value = false
  }
}

async function loadNote(keyId: string) {
  if (!keyId) {
    noteContent.value = ''
    noteSavedContent.value = ''
    noteVersion.value = ''
    noteError.value = ''
    noteStatus.value = ''
    noteConflict.value = false
    return
  }
  noteLoading.value = true
  noteError.value = ''
  noteConflict.value = false
  try {
    const res = await readAPIKeyNote(keyId)
    if (activeKeyId.value !== keyId) return
    noteContent.value = res.content || ''
    noteSavedContent.value = res.content || ''
    noteVersion.value = res.version || ''
    noteStatus.value = ''
  } catch (e) {
    noteError.value = e instanceof Error ? e.message : msg('apiKeys.noteLoadFailed')
  } finally {
    noteLoading.value = false
  }
}

async function saveNote(overwrite = false) {
  const id = activeKeyId.value
  if (!id || noteSaving.value) return
  noteSaving.value = true
  noteError.value = ''
  noteConflict.value = false
  try {
    const res = await writeAPIKeyNote(id, noteContent.value, noteVersion.value, overwrite)
    noteContent.value = res.content
    noteSavedContent.value = res.content
    noteVersion.value = res.version
    noteStatus.value = t('apiKeys.noteSaved')
  } catch (e) {
    const errText = e instanceof Error ? e.message : msg('apiKeys.noteSaveFailed')
    noteError.value = errText
    if (errText.includes('409') || errText.includes('修改') || errText.includes('modified')) {
      noteConflict.value = true
    }
  } finally {
    noteSaving.value = false
  }
}

function handleNoteKeydown(e: KeyboardEvent) {
  if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 's') {
    e.preventDefault()
    void saveNote(false)
  }
}

async function selectKey(id: string) {
  if (id === activeKeyId.value) return
  if (noteDirty.value && !(await confirmAction(t('apiKeys.unsavedSwitchConfirm'), { danger: true }))) return
  activeKeyId.value = id
}

function openCreateDialog() {
  editingId.value = ''
  formName.value = ''
  formTag.value = ''
  formBaseURL.value = ''
  formRemark.value = ''
  formKey.value = ''
  formSecret.value = ''
  formClearSecret.value = false
  editorError.value = ''
  editorOpen.value = true
}

function openEditDialog(item: APIKeyItem, event?: MouseEvent) {
  event?.stopPropagation()
  editingId.value = item.id
  formName.value = item.name
  formTag.value = item.tag
  formBaseURL.value = item.base_url
  formRemark.value = item.remark
  formKey.value = ''
  formSecret.value = ''
  formClearSecret.value = false
  editorError.value = ''
  editorOpen.value = true
}

async function submitKeyForm() {
  if (savingKey.value) return
  const name = formName.value.trim()
  if (!name) {
    editorError.value = t('apiKeys.nameRequired')
    return
  }
  savingKey.value = true
  editorError.value = ''
  try {
    const payload = {
      name,
      tag: formTag.value.trim(),
      base_url: formBaseURL.value.trim(),
      remark: formRemark.value.trim(),
      key: formKey.value.trim() || undefined,
      secret: formSecret.value.trim() || undefined,
      clear_secret: editingId.value ? formClearSecret.value : undefined,
    }
    const saved = editingId.value
      ? await updateAPIKey(editingId.value, payload)
      : await createAPIKey(payload)
    items.value = [saved, ...items.value.filter(k => k.id !== saved.id)]
    activeKeyId.value = saved.id
    editorOpen.value = false
    if (!editingId.value) {
      await loadNote(saved.id)
    }
  } catch (e) {
    editorError.value = e instanceof Error ? e.message : msg('apiKeys.saveFailed')
  } finally {
    savingKey.value = false
  }
}

async function removeKey(item: APIKeyItem, event?: MouseEvent) {
  event?.stopPropagation()
  if (!(await confirmAction(t('apiKeys.deleteConfirm', [item.name]), { danger: true }))) return
  listError.value = ''
  try {
    await deleteAPIKey(item.id)
    items.value = items.value.filter(k => k.id !== item.id)
    if (activeKeyId.value === item.id) {
      activeKeyId.value = items.value[0]?.id || ''
    }
  } catch (e) {
    listError.value = e instanceof Error ? e.message : msg('apiKeys.deleteFailed')
  }
}

async function handleNoteChangedFromAI() {
  if (!activeKeyId.value) return
  if (noteDirty.value) {
    noteStatus.value = t('apiKeys.aiUpdatedNoteHint')
    return
  }
  await loadNote(activeKeyId.value)
  noteStatus.value = t('apiKeys.aiUpdatedNoteSynced')
}

watch(activeKeyId, id => {
  void loadNote(id)
})

watch(() => props.active, isActive => {
  if (isActive && !hasLoaded.value) {
    void loadKeys(true)
  }
})

onMounted(() => {
  window.addEventListener('resize', handleWindowResize)
  handleWindowResize()
  if (props.active) {
    void loadKeys(true)
  }
})

onBeforeUnmount(() => {
  stopAIDrag?.()
  window.removeEventListener('resize', handleWindowResize)
})

defineExpose({
  refresh: () => Promise.all([loadKeys(true), activeKeyId.value ? loadNote(activeKeyId.value) : Promise.resolve()]),
})
</script>

<template>
  <section
    ref="workspaceEl"
    class="apikey-workspace"
    :class="{ 'is-resizing': isResizingAI }"
    :style="workspaceStyle"
    :aria-label="display(t('apiKeys.nav'))"
  >
    <!-- Left column: Key list -->
    <aside class="apikey-list-col" :aria-label="display(t('apiKeys.listTitle'))">
      <div class="apikey-col-head">
        <strong>{{ display(t('apiKeys.listTitle')) }}</strong>
        <button
          v-if="canManage"
          type="button"
          class="primary-button apikey-add-btn"
          @click="openCreateDialog"
        >
          + {{ display(t('apiKeys.add')) }}
        </button>
      </div>
      <div class="apikey-search-box">
        <input
          v-model="search"
          type="search"
          class="apikey-search-input"
          :placeholder="display(t('apiKeys.searchPlaceholder'))"
        />
      </div>
      <div v-if="listError" class="apikey-inline-error" role="alert">{{ display(listError) }}</div>
      <div class="apikey-list-scroll">
        <div v-if="loadingList && !items.length" class="apikey-empty-hint">
          {{ display(t('apiKeys.loading')) }}
        </div>
        <div v-else-if="!filteredKeys.length" class="apikey-empty-hint">
          {{ display(items.length ? t('apiKeys.noMatch') : t('apiKeys.emptyList')) }}
        </div>
        <button
          v-for="item in filteredKeys"
          :key="item.id"
          type="button"
          class="apikey-list-item"
          :class="{ active: item.id === activeKeyId }"
          @click="selectKey(item.id)"
        >
          <div class="apikey-item-top">
            <span class="apikey-item-name">{{ item.name }}</span>
            <span v-if="item.tag" class="apikey-item-tag">{{ item.tag }}</span>
          </div>
          <div class="apikey-item-bottom">
            <code class="apikey-item-mask">{{ item.masked_key || t('apiKeys.noSecretSet') }}</code>
            <span v-if="canManage" class="apikey-item-actions">
              <span
                role="button"
                tabindex="0"
                class="apikey-icon-btn"
                :title="display(t('apiKeys.edit'))"
                @click="openEditDialog(item, $event)"
                @keydown.enter.stop="openEditDialog(item)"
              >✎</span>
              <span
                role="button"
                tabindex="0"
                class="apikey-icon-btn danger"
                :title="display(t('apiKeys.delete'))"
                @click="removeKey(item, $event)"
                @keydown.enter.stop="removeKey(item)"
              >×</span>
            </span>
          </div>
        </button>
      </div>
    </aside>

    <!-- Middle column: Bound Markdown Note -->
    <div class="apikey-note-col">
      <template v-if="activeKey">
        <div class="apikey-col-head">
          <div class="apikey-note-heading">
            <strong>{{ activeKey.name }}</strong>
            <span class="apikey-note-badge">{{ display(t('apiKeys.noteSuffix')) }}</span>
          </div>
          <div class="apikey-note-controls">
            <div class="apikey-mode-group" role="tablist">
              <button
                type="button"
                role="tab"
                class="text-button apikey-mode-btn"
                :class="{ active: noteMode === 'preview' }"
                :aria-selected="noteMode === 'preview'"
                @click="noteMode = 'preview'"
              >{{ display(t('apiKeys.preview')) }}</button>
              <button
                type="button"
                role="tab"
                class="text-button apikey-mode-btn"
                :class="{ active: noteMode === 'edit' }"
                :aria-selected="noteMode === 'edit'"
                @click="noteMode = 'edit'"
              >{{ display(t('apiKeys.editNote')) }}</button>
            </div>
            <button
              type="button"
              class="text-button apikey-small-btn"
              :disabled="noteLoading"
              @click="loadNote(activeKey.id)"
            >{{ display(t('apiKeys.refreshNote')) }}</button>
            <button
              v-if="noteDirty || noteMode === 'edit'"
              type="button"
              class="primary-button apikey-small-btn"
              :disabled="noteSaving || !noteDirty"
              @click="saveNote(false)"
            >{{ display(noteSaving ? t('apiKeys.saving') : t('apiKeys.saveNote')) }}</button>
          </div>
        </div>

        <div class="apikey-meta-bar">
          <span>{{ display(t('apiKeys.fingerprint')) }}: <code>{{ activeKey.masked_key || '-' }}</code></span>
          <span v-if="activeKey.base_url">{{ display(t('apiKeys.baseUrlLabel')) }}: <code>{{ activeKey.base_url }}</code></span>
          <span class="apikey-egress-tag">{{ display(t('apiKeys.localEgressHint')) }}</span>
          <span v-if="noteStatus" class="apikey-note-status">{{ display(noteStatus) }}</span>
        </div>

        <div v-if="noteError" class="apikey-inline-error" role="alert">
          <span>{{ display(noteError) }}</span>
          <button v-if="noteConflict" type="button" class="text-button apikey-small-btn" @click="saveNote(true)">
            {{ display(t('apiKeys.forceOverwrite')) }}
          </button>
        </div>

        <div class="apikey-note-body">
          <div v-if="noteLoading" class="apikey-empty-hint">{{ display(t('apiKeys.loading')) }}</div>
          <div
            v-else-if="noteMode === 'preview'"
            class="apikey-genui-preview"
          >
            <GenUIBlock
              v-if="noteGenUICode"
              :code="noteGenUICode"
              :complete="true"
              :state-key="`apikey-note:${activeKey.id}`"
              @send="handleNoteAISend"
            />
            <div v-else class="apikey-empty-stage">
              <p>{{ display(t('apiKeys.emptyNote')) }}</p>
              <button
                type="button"
                class="primary-button apikey-small-btn"
                @click="handleNoteAISend(t('apiKeys.aiPromptStatusNoteCmd'))"
              >✦ {{ display(t('apiKeys.aiPromptStatusNote')) }}</button>
            </div>
          </div>
          <textarea
            v-else
            v-model="noteContent"
            class="apikey-note-editor"
            :placeholder="display(t('apiKeys.notePlaceholder'))"
            @keydown="handleNoteKeydown"
          />
        </div>
      </template>
      <div v-else class="apikey-empty-stage">
        <p>{{ display(t('apiKeys.selectOrCreate')) }}</p>
        <button v-if="canManage" type="button" class="primary-button" @click="openCreateDialog">
          + {{ display(t('apiKeys.add')) }}
        </button>
      </div>
    </div>

    <!-- Right column: Reused AI Assistant -->
    <div class="apikey-ai-col">
      <div
        class="apikey-ai-resize-handle"
        :class="{ 'is-dragging': isResizingAI }"
        role="separator"
        tabindex="0"
        aria-orientation="vertical"
        :aria-label="display(t('ai.resizePanel'))"
        :aria-valuenow="aiPanelWidth"
        :aria-valuemin="AI_MIN_WIDTH"
        :aria-valuemax="aiMaxWidth"
        @pointerdown.prevent="dragAIWidth"
        @keydown.left.prevent="setAIPanelWidth(aiPanelWidth + 20)"
        @keydown.right.prevent="setAIPanelWidth(aiPanelWidth - 20)"
      />
      <MachineAIPanel
        v-if="activeKey"
        ref="aiPanelRef"
        scope="apikey"
        :api-key-id="activeKey.id"
        :api-key-name="activeKey.name"
        :active="active"
        :can-manage="canManage"
        @system-changed="handleNoteChangedFromAI"
      />
      <div v-else class="apikey-empty-stage">
        <p>{{ display(t('apiKeys.aiSelectHint')) }}</p>
      </div>
    </div>

    <!-- Create / Edit Key Dialog -->
    <div v-if="editorOpen" class="apikey-modal-backdrop" @click.self="editorOpen = false">
      <form class="apikey-modal" @submit.prevent="submitKeyForm">
        <div class="apikey-modal-head">
          <strong>{{ display(editingId ? t('apiKeys.editTitle') : t('apiKeys.createTitle')) }}</strong>
          <button type="button" class="text-button" @click="editorOpen = false">×</button>
        </div>
        <div v-if="editorError" class="apikey-inline-error" role="alert">{{ display(editorError) }}</div>
        <div class="apikey-form-body">
          <label class="apikey-field">
            <span>{{ display(t('apiKeys.nameLabel')) }} *</span>
            <input v-model="formName" required maxlength="80" :placeholder="display(t('apiKeys.namePlaceholder'))" />
          </label>
          <div class="apikey-field-row">
            <label class="apikey-field">
              <span>{{ display(t('apiKeys.tagLabel')) }}</span>
              <input v-model="formTag" maxlength="32" :placeholder="display(t('apiKeys.tagPlaceholder'))" />
            </label>
            <label class="apikey-field">
              <span>{{ display(t('apiKeys.baseUrlLabel')) }}</span>
              <input v-model="formBaseURL" maxlength="512" placeholder="https://api.openai.com" />
            </label>
          </div>
          <label class="apikey-field">
            <span>{{ display(t('apiKeys.keySecretLabel')) }}</span>
            <input
              v-model="formKey"
              type="password"
              autocomplete="new-password"
              :placeholder="display(editingId ? t('apiKeys.keepExistingPlaceholder') : t('apiKeys.keyPlaceholder'))"
            />
          </label>
          <label class="apikey-field">
            <span>{{ display(t('apiKeys.secondSecretLabel')) }}</span>
            <input
              v-model="formSecret"
              type="password"
              autocomplete="new-password"
              :placeholder="display(editingId ? t('apiKeys.keepExistingPlaceholder') : t('apiKeys.secondSecretPlaceholder'))"
            />
          </label>
          <label v-if="editingId" class="apikey-checkbox-field">
            <input v-model="formClearSecret" type="checkbox" />
            <span>{{ display(t('apiKeys.clearSecondSecret')) }}</span>
          </label>
          <label class="apikey-field">
            <span>{{ display(t('apiKeys.remarkLabel')) }}</span>
            <input v-model="formRemark" maxlength="500" :placeholder="display(t('apiKeys.remarkPlaceholder'))" />
          </label>
        </div>
        <div class="apikey-modal-foot">
          <button type="button" class="text-button" @click="editorOpen = false">{{ display(t('apiKeys.cancel')) }}</button>
          <button type="submit" class="primary-button" :disabled="savingKey">
            {{ display(savingKey ? t('apiKeys.saving') : t('apiKeys.save')) }}
          </button>
        </div>
      </form>
    </div>
  </section>
</template>

<style scoped>
.apikey-workspace {
  display: grid;
  grid-template-columns: 230px minmax(240px, 1fr) var(--apikey-ai-width, 500px);
  height: 100%;
  min-height: 0;
  border: 1px solid var(--line, var(--border));
  border-radius: var(--radius-md, 10px);
  background: var(--panel, var(--surface));
  overflow: hidden;
}

.apikey-workspace.is-resizing {
  user-select: none;
  cursor: col-resize;
}

.apikey-list-col,
.apikey-note-col,
.apikey-ai-col {
  display: flex;
  flex-direction: column;
  min-width: 0;
  min-height: 0;
  border-right: 1px solid var(--line, var(--border));
}

.apikey-ai-col {
  position: relative;
  border-right: none;
}

.apikey-ai-resize-handle {
  position: absolute;
  top: 0;
  bottom: 0;
  left: -4px;
  width: 8px;
  cursor: col-resize;
  z-index: 15;
  touch-action: none;
}

.apikey-ai-resize-handle::after {
  content: '';
  position: absolute;
  top: 0;
  bottom: 0;
  left: 3px;
  width: 2px;
  background: transparent;
  transition: background-color 0.15s ease;
}

.apikey-ai-resize-handle:hover::after,
.apikey-ai-resize-handle:focus-visible::after,
.apikey-ai-resize-handle.is-dragging::after {
  background: var(--accent, #2563eb);
}

.apikey-ai-col :deep(.ai-composer-top) {
  flex-wrap: nowrap;
  overflow-x: auto;
  scrollbar-width: none;
}

.apikey-ai-col :deep(.ai-composer-top::-webkit-scrollbar) {
  display: none;
}

.apikey-ai-col :deep(.ai-composer-top > .ai-pill),
.apikey-ai-col :deep(.ai-quick-prompts),
.apikey-ai-col :deep(.ai-quick-chip) {
  flex-shrink: 0;
  white-space: nowrap;
}

.apikey-ai-col :deep(.ai-quick-prompts) {
  flex-wrap: nowrap;
}

.apikey-ai-col :deep(.ai-composer-foot) {
  flex-wrap: nowrap;
  align-items: center;
}

.apikey-ai-col :deep(.ai-composer-controls) {
  flex-wrap: nowrap;
  min-width: 0;
}

.apikey-ai-col :deep(.ai-composer-controls .ai-ghost-select),
.apikey-ai-col :deep(.ai-genui-toggle),
.apikey-ai-col :deep(.ai-composer-foot .ai-attach-btn),
.apikey-ai-col :deep(.ai-context-tokens-btn) {
  flex-shrink: 0;
  white-space: nowrap;
}

.apikey-ai-col :deep(.ai-model-select) {
  max-width: 120px;
  overflow: hidden;
  text-overflow: ellipsis;
}

.apikey-col-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 10px 12px;
  border-bottom: 1px solid var(--line, var(--border));
  background: var(--surface-subtle, transparent);
  flex-shrink: 0;
}

.apikey-add-btn,
.apikey-small-btn {
  padding: 4px 10px;
  font-size: 12px;
  min-height: 28px;
}

.apikey-search-box {
  padding: 8px 10px;
  border-bottom: 1px solid var(--line, var(--border));
  flex-shrink: 0;
}

.apikey-search-input {
  width: 100%;
  padding: 6px 9px;
  border: 1px solid var(--line, var(--border));
  border-radius: 6px;
  background: var(--bg, transparent);
  color: var(--ink, inherit);
  font-size: 12px;
}

.apikey-list-scroll {
  flex: 1;
  overflow-y: auto;
  padding: 8px;
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.apikey-list-item {
  width: 100%;
  text-align: left;
  padding: 9px 10px;
  border: 1px solid transparent;
  border-radius: 8px;
  background: transparent;
  color: var(--ink, inherit);
  cursor: pointer;
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.apikey-list-item:hover {
  background: var(--surface-hover, rgba(128, 128, 128, 0.08));
}

.apikey-list-item.active {
  background: var(--accent-soft, rgba(37, 99, 235, 0.12));
  border-color: var(--accent, #2563eb);
}

.apikey-item-top {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 6px;
}

.apikey-item-name {
  font-weight: 600;
  font-size: 13px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.apikey-item-tag {
  font-size: 10.5px;
  padding: 1px 6px;
  border-radius: 999px;
  background: var(--surface-hover, rgba(128, 128, 128, 0.12));
  color: var(--muted);
  white-space: nowrap;
}

.apikey-item-bottom {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 6px;
  font-size: 11px;
  color: var(--muted);
}

.apikey-item-mask {
  font-size: 11px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.apikey-item-actions {
  display: inline-flex;
  gap: 4px;
  opacity: 0.7;
}

.apikey-list-item:hover .apikey-item-actions,
.apikey-list-item.active .apikey-item-actions {
  opacity: 1;
}

.apikey-icon-btn {
  padding: 0 4px;
  border-radius: 4px;
  cursor: pointer;
  font-size: 12px;
}

.apikey-icon-btn:hover {
  background: var(--surface-hover, rgba(128, 128, 128, 0.16));
}

.apikey-icon-btn.danger:hover {
  color: var(--danger, #dc2626);
}

.apikey-note-heading {
  display: flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
}

.apikey-note-heading strong {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.apikey-note-badge {
  font-size: 11px;
  color: var(--muted);
  white-space: nowrap;
}

.apikey-note-controls {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-shrink: 0;
}

.apikey-mode-group {
  display: inline-flex;
  border: 1px solid var(--line, var(--border));
  border-radius: 6px;
  overflow: hidden;
}

.apikey-mode-btn {
  padding: 3px 9px;
  font-size: 12px;
  border-radius: 0;
  min-height: 26px;
}

.apikey-mode-btn.active {
  background: var(--accent-soft, rgba(37, 99, 235, 0.14));
  color: var(--accent, #2563eb);
  font-weight: 600;
}

.apikey-meta-bar {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 10px;
  padding: 6px 12px;
  border-bottom: 1px solid var(--line, var(--border));
  font-size: 11.5px;
  color: var(--muted);
  flex-shrink: 0;
}

.apikey-egress-tag {
  padding: 1px 7px;
  border-radius: 999px;
  background: rgba(22, 163, 74, 0.12);
  color: #16a34a;
  font-size: 11px;
}

.apikey-note-status {
  margin-left: auto;
  color: var(--accent, #2563eb);
}

.apikey-note-body {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  display: flex;
  flex-direction: column;
}

.apikey-genui-preview {
  flex: 1;
  min-height: 0;
  padding: 14px 16px;
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.apikey-genui-preview :deep(.genui-root) {
  margin: 0;
}

.apikey-note-editor {
  flex: 1;
  width: 100%;
  min-height: 100%;
  border: none;
  outline: none;
  resize: none;
  padding: 14px 16px;
  background: transparent;
  color: var(--ink, inherit);
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
  font-size: 13px;
  line-height: 1.6;
}

.apikey-empty-hint {
  padding: 16px 10px;
  text-align: center;
  color: var(--muted);
  font-size: 12px;
}

.apikey-empty-stage {
  flex: 1;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 10px;
  color: var(--muted);
  padding: 24px;
  text-align: center;
}

.apikey-inline-error {
  margin: 8px 10px 0;
  padding: 6px 10px;
  border-radius: 6px;
  background: rgba(220, 38, 38, 0.12);
  color: var(--danger, #dc2626);
  font-size: 12px;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}

.apikey-modal-backdrop {
  position: fixed;
  inset: 0;
  background: rgba(0, 0, 0, 0.45);
  display: grid;
  place-items: center;
  z-index: 60;
  padding: 16px;
}

.apikey-modal {
  width: min(500px, 100%);
  background: var(--panel, var(--surface, #fff));
  border: 1px solid var(--line, var(--border));
  border-radius: 12px;
  box-shadow: 0 16px 40px rgba(0, 0, 0, 0.25);
  overflow: hidden;
}

.apikey-modal-head,
.apikey-modal-foot {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 12px 16px;
  border-bottom: 1px solid var(--line, var(--border));
}

.apikey-modal-foot {
  border-bottom: none;
  border-top: 1px solid var(--line, var(--border));
  justify-content: flex-end;
  gap: 8px;
}

.apikey-form-body {
  padding: 14px 16px;
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.apikey-field-row {
  display: grid;
  grid-template-columns: 1fr 1.5fr;
  gap: 10px;
}

.apikey-field {
  display: flex;
  flex-direction: column;
  gap: 4px;
  font-size: 12px;
}

.apikey-field span {
  color: var(--muted);
}

.apikey-field input {
  padding: 7px 10px;
  border: 1px solid var(--line, var(--border));
  border-radius: 6px;
  background: var(--bg, transparent);
  color: var(--ink, inherit);
  font-size: 13px;
}

.apikey-checkbox-field {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: 12px;
  color: var(--muted);
}

@media (max-width: 1080px) {
  .apikey-workspace {
    grid-template-columns: 210px minmax(220px, 1fr) var(--apikey-ai-width, 480px);
  }
}

@media (max-width: 860px) {
  .apikey-workspace {
    grid-template-columns: 1fr;
    height: auto;
    overflow: visible;
  }
  .apikey-ai-resize-handle {
    display: none;
  }
  .apikey-list-col,
  .apikey-note-col,
  .apikey-ai-col {
    border-right: none;
    border-bottom: 1px solid var(--line, var(--border));
    min-height: 280px;
  }
  .apikey-ai-col {
    min-height: 420px;
    border-bottom: none;
  }
}
</style>
