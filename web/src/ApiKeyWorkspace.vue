<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, useId, watch } from 'vue'
import { readQueryParam, writeQueryParams } from './url-query'
import { display, locale, msg, t } from './i18n'
import { confirmAction } from './confirm'
import GenUIBlock from './genui/GenUIBlock.vue'
import './genui/genui.css'
import MachineAIPanel from './MachineAIPanel.vue'
import './machine.css'
import {
  listAllAISessions,
  subscribeAISessionStatuses,
  type AIRunStatus,
  type AISession,
  type AISessionStatusEvent,
} from './ai-api'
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
  mobile?: boolean
}>()

const mobilePane = ref<'dashboard' | 'ai'>('dashboard')

// Unified Key Selector dropdown state
const selectorOpen = ref(false)
const selectorListId = useId()
const selectorTriggerEl = ref<HTMLButtonElement>()
const selectorPanelEl = ref<HTMLElement>()
const searchInputEl = ref<HTMLInputElement>()
const highlightedIndex = ref(0)
const selectorPanelStyle = ref<Record<string, string>>({})

const items = ref<APIKeyItem[]>([])
const keySessions = ref<AISession[]>([])
const activeKeyId = ref(readQueryParam('key'))
let statusStreamAbort: AbortController | null = null
const search = ref('')
const loadingList = ref(false)
const hasLoaded = ref(false)
const listError = ref('')

// Note state
const noteMode = ref<'preview' | 'edit'>(readQueryParam('key_mode') === 'edit' ? 'edit' : 'preview')
watch([activeKeyId, noteMode], ([key, mode]) => {
  writeQueryParams({ key, key_mode: mode === 'edit' ? 'edit' : '' })
})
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
const formShowKey = ref(false)
const formShowSecret = ref(false)

const editingItem = computed(() => items.value.find(item => item.id === editingId.value) || null)

function maskSecretPreview(raw: string): string {
  const trimmed = raw.trim()
  if (!trimmed) return ''
  const chars = Array.from(trimmed)
  if (chars.length <= 4) return '•'.repeat(chars.length)
  if (chars.length <= 10) return `${chars.slice(0, 2).join('')}••••${chars.slice(-2).join('')}`
  return `${chars.slice(0, 4).join('')}••••${chars.slice(-4).join('')}`
}

// Resizable AI column state (persisted)
const AI_WIDTH_STORAGE_KEY = 'ssh-gateway:apikey-ai-width'
const AI_MIN_WIDTH = 480
const AI_DEFAULT_WIDTH = 500
const NOTE_MIN_WIDTH = 320
const workspaceEl = ref<HTMLElement>()
const isResizingAI = ref(false)

function computeAIMaxWidth(): number {
  const totalWidth = workspaceEl.value?.clientWidth || Math.max(960, window.innerWidth - 100)
  return Math.max(AI_MIN_WIDTH, Math.floor(totalWidth - NOTE_MIN_WIDTH))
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

function updateSelectorPanelPosition() {
  if (props.mobile || !workspaceEl.value || !selectorTriggerEl.value) {
    selectorPanelStyle.value = {}
    return
  }
  const wsRect = workspaceEl.value.getBoundingClientRect()
  const trigRect = selectorTriggerEl.value.getBoundingClientRect()
  const maxAvailable = Math.max(200, Math.floor(wsRect.width - 20))
  const panelWidth = Math.min(360, Math.min(maxAvailable, Math.max(280, maxAvailable)))
  const rawLeft = trigRect.left - wsRect.left
  const maxLeft = Math.max(10, wsRect.width - panelWidth - 10)
  const left = Math.max(10, Math.min(rawLeft, maxLeft))
  const top = Math.max(40, trigRect.bottom - wsRect.top + 6)
  selectorPanelStyle.value = {
    top: `${Math.round(top)}px`,
    left: `${Math.round(left)}px`,
    width: `${Math.round(panelWidth)}px`,
  }
}

function handleWindowResize() {
  const maxWidth = computeAIMaxWidth()
  aiMaxWidth.value = maxWidth
  if (aiPanelWidth.value > maxWidth) {
    aiPanelWidth.value = Math.max(AI_MIN_WIDTH, maxWidth)
  }
  if (selectorOpen.value) {
    updateSelectorPanelPosition()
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
  if (props.mobile) mobilePane.value = 'ai'
  void aiPanelRef.value?.submitPrompt(prompt)
}

const filteredKeys = computed(() => {
  const q = search.value.trim().toLowerCase()
  if (!q) return items.value
  return items.value.filter(k =>
    `${k.name} ${k.tag} ${k.base_url} ${k.remark} ${k.masked_key}`.toLowerCase().includes(q),
  )
})

function keyRunStatus(keyId: string): AIRunStatus {
  const related = keySessions.value.filter(s => s.scope === 'apikey' && s.target_id === keyId)
  if (related.some(s => s.run_status === 'running')) return 'running'
  if (related.some(s => s.run_status === 'waiting_approval')) return 'waiting_approval'
  if (related.some(s => s.run_status === 'error')) return 'error'
  return 'idle'
}

const activeKeyStatus = computed<AIRunStatus>(() => (
  activeKey.value ? keyRunStatus(activeKey.value.id) : 'idle'
))

const backgroundKeyStatus = computed<{ status: AIRunStatus; count: number; names: string } | null>(() => {
  const others = items.value.filter(k => k.id !== activeKeyId.value)
  const running = others.filter(k => keyRunStatus(k.id) === 'running')
  if (running.length) return { status: 'running', count: running.length, names: running.map(k => k.name).join(', ') }
  const waiting = others.filter(k => keyRunStatus(k.id) === 'waiting_approval')
  if (waiting.length) return { status: 'waiting_approval', count: waiting.length, names: waiting.map(k => k.name).join(', ') }
  const errored = others.filter(k => keyRunStatus(k.id) === 'error')
  if (errored.length) return { status: 'error', count: errored.length, names: errored.map(k => k.name).join(', ') }
  return null
})

function statusBadgeLabel(status: AIRunStatus): string {
  switch (status) {
    case 'running': return t('ai.statusRunning')
    case 'waiting_approval': return t('ai.statusWaitingApproval')
    case 'error': return t('ai.statusError')
    default: return ''
  }
}

function backgroundStatusLabel(info: { status: AIRunStatus; count: number }): string {
  switch (info.status) {
    case 'running': return t('apiKeys.runningOtherHint', [info.count])
    case 'waiting_approval': return t('apiKeys.waitingOtherHint', [info.count])
    case 'error': return t('apiKeys.errorOtherHint', [info.count])
    default: return ''
  }
}

function openSelector() {
  selectorOpen.value = true
  const idx = filteredKeys.value.findIndex(k => k.id === activeKeyId.value)
  highlightedIndex.value = idx >= 0 ? idx : 0
  void nextTick(() => {
    updateSelectorPanelPosition()
    if (!props.mobile) {
      searchInputEl.value?.focus()
    }
  })
}

function closeSelector(restoreFocus = false) {
  if (!selectorOpen.value) return
  selectorOpen.value = false
  search.value = ''
  if (restoreFocus) {
    void nextTick(() => selectorTriggerEl.value?.focus())
  }
}

function toggleSelector() {
  if (selectorOpen.value) {
    closeSelector(false)
  } else {
    openSelector()
  }
}

function moveHighlight(delta: number) {
  const count = filteredKeys.value.length
  if (!count) return
  highlightedIndex.value = (highlightedIndex.value + delta + count) % count
}

function selectHighlighted() {
  const target = filteredKeys.value[highlightedIndex.value]
  if (target) {
    void selectKey(target.id)
  }
}

function handleDocumentPointerDown(event: PointerEvent) {
  if (!selectorOpen.value) return
  const target = event.target as Node | null
  if (!target) return
  if (selectorPanelEl.value?.contains(target) || selectorTriggerEl.value?.contains(target)) return
  if (document.querySelector('dialog[open]')?.contains(target)) return
  closeSelector(false)
}

function handleDocumentKeydown(event: KeyboardEvent) {
  if (!selectorOpen.value) return
  if (event.key !== 'Escape') return
  if (editorOpen.value || document.querySelector('dialog[open]')) return
  event.preventDefault()
  closeSelector(true)
}

async function loadKeySessions() {
  try {
    const res = await listAllAISessions({ scope: 'apikey' })
    keySessions.value = res.items || []
  } catch {}
}

function handleStatusEvent(ev: AISessionStatusEvent) {
  if (ev.scope !== 'apikey') return
  const existing = keySessions.value.find(s => s.id === ev.session_id)
  if (!existing) {
    if (props.active) void loadKeySessions()
    return
  }
  keySessions.value = keySessions.value.map(s => (
    s.id === ev.session_id
      ? {
          ...s,
          run_status: ev.run_status,
          active_run_id: ev.active_run_id || '',
          last_error: ev.last_error || '',
          updated_at: ev.updated_at || s.updated_at,
        }
      : s
  ))
}

function handleKeySessionUpdated(updated: AISession) {
  if (updated.scope !== 'apikey') return
  keySessions.value = [updated, ...keySessions.value.filter(s => s.id !== updated.id)]
}

function onVisibilityChange() {
  if (document.visibilityState === 'visible' && props.active) {
    void loadKeySessions()
  }
}

async function loadKeys(selectFirstIfEmpty = false) {
  loadingList.value = true
  listError.value = ''
  try {
    const [res] = await Promise.all([listAPIKeys(), loadKeySessions()])
    items.value = res.items || []
    hasLoaded.value = true
    if (activeKeyId.value && !items.value.some(k => k.id === activeKeyId.value)) {
      activeKeyId.value = items.value[0]?.id || ''
    } else if (selectFirstIfEmpty && !activeKeyId.value && items.value.length > 0) {
      activeKeyId.value = items.value[0].id
    }
    if (activeKeyId.value && !noteVersion.value && !noteLoading.value) {
      void loadNote(activeKeyId.value)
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
    if (errText.includes('409') || errText.includes('修改') || errText.includes('modified') || errText.includes('changed')) {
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
  closeSelector(false)
  if (id === activeKeyId.value) return
  if (noteDirty.value && !(await confirmAction(t('apiKeys.unsavedSwitchConfirm'), { danger: true }))) return
  activeKeyId.value = id
}

function openCreateDialog() {
  closeSelector(false)
  editingId.value = ''
  formName.value = ''
  formTag.value = ''
  formBaseURL.value = ''
  formRemark.value = ''
  formKey.value = ''
  formSecret.value = ''
  formClearSecret.value = false
  formShowKey.value = false
  formShowSecret.value = false
  editorError.value = ''
  editorOpen.value = true
}

function openEditDialog(item: APIKeyItem, event?: MouseEvent) {
  event?.stopPropagation()
  closeSelector(false)
  editingId.value = item.id
  formName.value = item.name
  formTag.value = item.tag
  formBaseURL.value = item.base_url
  formRemark.value = item.remark
  formKey.value = ''
  formSecret.value = ''
  formClearSecret.value = false
  formShowKey.value = false
  formShowSecret.value = false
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
      locale: editingId.value ? undefined : locale.value,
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
  closeSelector(false)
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

watch(filteredKeys, next => {
  if (highlightedIndex.value >= next.length) {
    highlightedIndex.value = 0
  }
})

watch(() => props.mobile, () => {
  closeSelector(false)
})

watch(activeKeyId, id => {
  void loadNote(id)
})

watch(() => props.active, isActive => {
  if (!isActive) {
    closeSelector(false)
    return
  }
  void nextTick(handleWindowResize)
  if (!hasLoaded.value) {
    void loadKeys(true)
  }
})

onMounted(() => {
  window.addEventListener('resize', handleWindowResize)
  document.addEventListener('visibilitychange', onVisibilityChange)
  document.addEventListener('pointerdown', handleDocumentPointerDown)
  document.addEventListener('keydown', handleDocumentKeydown)
  const controller = new AbortController()
  statusStreamAbort = controller
  void subscribeAISessionStatuses(handleStatusEvent, controller.signal)
  handleWindowResize()
  if (props.active) {
    void loadKeys(true)
  }
})

onBeforeUnmount(() => {
  stopAIDrag?.()
  statusStreamAbort?.abort()
  statusStreamAbort = null
  window.removeEventListener('resize', handleWindowResize)
  document.removeEventListener('visibilitychange', onVisibilityChange)
  document.removeEventListener('pointerdown', handleDocumentPointerDown)
  document.removeEventListener('keydown', handleDocumentKeydown)
})

defineExpose({
  refresh: () => Promise.all([loadKeys(true), activeKeyId.value ? loadNote(activeKeyId.value) : Promise.resolve()]),
})
</script>

<template>
  <section
    ref="workspaceEl"
    class="apikey-workspace"
    :class="{ 'is-resizing': isResizingAI, 'is-mobile': mobile }"
    :style="workspaceStyle"
    :aria-label="display(t('apiKeys.nav'))"
  >
    <!-- Mobile top bar with integrated Key Selector -->
    <header v-if="mobile" class="apikey-mobile-head">
      <div class="apikey-mobile-head-left">
        <button
          ref="selectorTriggerEl"
          type="button"
          class="apikey-selector-trigger is-mobile"
          :class="{ 'is-open': selectorOpen, 'is-empty': !activeKey }"
          aria-haspopup="listbox"
          :aria-expanded="selectorOpen"
          :aria-controls="selectorListId"
          :aria-label="display(t('apiKeys.switchKey'))"
          @click="toggleSelector"
          @keydown.down.prevent="openSelector"
        >
          <span class="apikey-selector-icon" aria-hidden="true">
            <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"><circle cx="8" cy="15" r="4"/><path d="M10.85 12.15 19 4"/><path d="m18 5 2 2"/><path d="m15 8 2 2"/></svg>
          </span>
          <span
            v-if="activeKeyStatus !== 'idle'"
            class="apikey-status-dot"
            :class="activeKeyStatus"
          />
          <strong class="apikey-mobile-title">{{ activeKey ? activeKey.name : display(t('apiKeys.selectKey')) }}</strong>
          <span
            v-if="activeKeyStatus !== 'idle'"
            class="apikey-run-pill"
            :class="activeKeyStatus"
          >{{ display(statusBadgeLabel(activeKeyStatus)) }}</span>
          <span
            v-else-if="backgroundKeyStatus"
            class="apikey-run-pill apikey-bg-status-pill"
            :class="backgroundKeyStatus.status"
            :title="backgroundKeyStatus.names"
          >
            <span class="apikey-status-dot" :class="backgroundKeyStatus.status" />
            <span>{{ display(backgroundStatusLabel(backgroundKeyStatus)) }}</span>
          </span>
          <svg class="apikey-selector-chevron" width="13" height="13" viewBox="0 0 16 16" fill="none" aria-hidden="true">
            <path d="m4 6 4 4 4-4" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" />
          </svg>
        </button>
      </div>
      <div class="apikey-mobile-head-actions">
        <button
          v-if="canManage"
          type="button"
          class="apikey-mobile-icon-btn apikey-mobile-add-btn"
          :title="display(t('apiKeys.add'))"
          :aria-label="display(t('apiKeys.add'))"
          @click="openCreateDialog"
        >＋</button>
      </div>
    </header>

    <!-- Mobile Dashboard / AI sub-tab switcher -->
    <div v-if="mobile && activeKey" class="apikey-mobile-tabs" role="tablist">
      <button
        type="button"
        role="tab"
        class="apikey-mobile-tab-btn"
        :class="{ active: mobilePane === 'dashboard' }"
        :aria-selected="mobilePane === 'dashboard'"
        @click="mobilePane = 'dashboard'"
      >{{ display(t('apiKeys.mobileTabDashboard')) }}</button>
      <button
        type="button"
        role="tab"
        class="apikey-mobile-tab-btn"
        :class="{ active: mobilePane === 'ai' }"
        :aria-selected="mobilePane === 'ai'"
        @click="mobilePane = 'ai'"
      >
        <span>{{ display(t('apiKeys.mobileTabAI')) }}</span>
        <span
          v-if="activeKeyStatus !== 'idle'"
          class="apikey-status-dot"
          :class="activeKeyStatus"
        />
      </button>
    </div>

    <!-- Mobile dropdown backdrop -->
    <div
      v-if="mobile && selectorOpen"
      class="apikey-selector-backdrop"
      @click="closeSelector(false)"
    />

    <!-- Floating Key Selector Panel (shared for desktop & mobile) -->
    <div
      v-if="selectorOpen"
      ref="selectorPanelEl"
      class="apikey-selector-panel"
      :class="{ 'is-mobile': mobile }"
      :style="mobile ? undefined : selectorPanelStyle"
      @keydown.down.prevent="moveHighlight(1)"
      @keydown.up.prevent="moveHighlight(-1)"
    >
      <div class="apikey-search-box">
        <input
          ref="searchInputEl"
          v-model="search"
          type="search"
          class="apikey-search-input"
          :placeholder="display(t('apiKeys.searchPlaceholder'))"
          @keydown.enter.prevent="selectHighlighted"
        />
      </div>
      <div v-if="listError" class="apikey-inline-error" role="alert">{{ display(listError) }}</div>
      <div :id="selectorListId" class="apikey-selector-list" role="listbox" :aria-label="display(t('apiKeys.listTitle'))">
        <div v-if="loadingList && !items.length" class="apikey-empty-hint">
          {{ display(t('apiKeys.loading')) }}
        </div>
        <div v-else-if="!filteredKeys.length" class="apikey-empty-hint">
          {{ display(items.length ? t('apiKeys.noMatch') : t('apiKeys.emptyList')) }}
        </div>
        <button
          v-for="(item, idx) in filteredKeys"
          :key="item.id"
          type="button"
          role="option"
          class="apikey-list-item"
          :class="{ active: item.id === activeKeyId, highlighted: idx === highlightedIndex }"
          :aria-selected="item.id === activeKeyId"
          @mouseenter="highlightedIndex = idx"
          @click="selectKey(item.id)"
        >
          <div class="apikey-item-top">
            <span class="apikey-item-name-wrap">
              <span
                v-if="keyRunStatus(item.id) !== 'idle'"
                class="apikey-status-dot"
                :class="keyRunStatus(item.id)"
                :title="statusBadgeLabel(keyRunStatus(item.id))"
              />
              <span v-else-if="item.id === activeKeyId" class="apikey-item-check" aria-hidden="true">✓</span>
              <span class="apikey-item-name">{{ item.name }}</span>
            </span>
            <span class="apikey-item-top-badges">
              <span
                v-if="keyRunStatus(item.id) !== 'idle'"
                class="apikey-run-pill"
                :class="keyRunStatus(item.id)"
              >{{ display(statusBadgeLabel(keyRunStatus(item.id))) }}</span>
              <span v-if="item.tag" class="apikey-item-tag">{{ item.tag }}</span>
            </span>
          </div>
          <div class="apikey-item-bottom">
            <code class="apikey-item-mask">{{ item.masked_key || t('apiKeys.noSecretSet') }}</code>
            <span v-if="canManage" class="apikey-item-actions">
              <span
                role="button"
                tabindex="0"
                class="apikey-icon-btn"
                :title="display(t('apiKeys.edit'))"
                :aria-label="display(t('apiKeys.edit'))"
                @click="openEditDialog(item, $event)"
                @keydown.enter.stop.prevent="openEditDialog(item)"
              >✎</span>
              <span
                role="button"
                tabindex="0"
                class="apikey-icon-btn danger"
                :title="display(t('apiKeys.delete'))"
                :aria-label="display(t('apiKeys.delete'))"
                @click="removeKey(item, $event)"
                @keydown.enter.stop.prevent="removeKey(item)"
              >×</span>
            </span>
          </div>
        </button>
      </div>
      <div v-if="canManage" class="apikey-selector-foot">
        <button type="button" class="apikey-selector-add-btn" @click="openCreateDialog">
          + {{ display(t('apiKeys.add')) }}
        </button>
      </div>
    </div>

    <!-- Left column: Bound State Dashboard (with distinct tinted backdrop) -->
    <div v-show="!mobile || mobilePane === 'dashboard' || !activeKey" class="apikey-note-col">
      <!-- Desktop / Dashboard Header -->
      <div v-if="!mobile || activeKey" class="apikey-col-head">
        <div v-if="!mobile" class="apikey-head-left">
          <button
            ref="selectorTriggerEl"
            type="button"
            class="apikey-selector-trigger"
            :class="{ 'is-open': selectorOpen, 'is-empty': !activeKey }"
            aria-haspopup="listbox"
            :aria-expanded="selectorOpen"
            :aria-controls="selectorListId"
            :aria-label="display(t('apiKeys.switchKey'))"
            @click="toggleSelector"
            @keydown.down.prevent="openSelector"
          >
            <span class="apikey-selector-icon" aria-hidden="true">
              <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"><circle cx="8" cy="15" r="4"/><path d="M10.85 12.15 19 4"/><path d="m18 5 2 2"/><path d="m15 8 2 2"/></svg>
            </span>
            <span
              v-if="activeKeyStatus !== 'idle'"
              class="apikey-status-dot"
              :class="activeKeyStatus"
            />
            <span class="apikey-selector-name">{{ activeKey ? activeKey.name : display(t('apiKeys.selectKey')) }}</span>
            <span v-if="activeKey?.tag" class="apikey-selector-tag">{{ activeKey.tag }}</span>
            <span
              v-if="activeKeyStatus !== 'idle'"
              class="apikey-run-pill"
              :class="activeKeyStatus"
            >{{ display(statusBadgeLabel(activeKeyStatus)) }}</span>
            <span
              v-else-if="backgroundKeyStatus"
              class="apikey-run-pill apikey-bg-status-pill"
              :class="backgroundKeyStatus.status"
              :title="backgroundKeyStatus.names"
            >
              <span class="apikey-status-dot" :class="backgroundKeyStatus.status" />
              <span>{{ display(backgroundStatusLabel(backgroundKeyStatus)) }}</span>
            </span>
            <svg class="apikey-selector-chevron" width="13" height="13" viewBox="0 0 16 16" fill="none" aria-hidden="true">
              <path d="m4 6 4 4 4-4" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" />
            </svg>
          </button>

          <button
            v-if="canManage && activeKey"
            type="button"
            class="apikey-head-icon-btn"
            :title="display(t('apiKeys.edit'))"
            :aria-label="display(t('apiKeys.edit'))"
            @click="openEditDialog(activeKey)"
          >
            <svg width="13.5" height="13.5" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M12 20h9"/><path d="M16.5 3.5a2.121 2.121 0 1 1 3 3L7 19l-4 1 1-4L16.5 3.5z"/></svg>
          </button>

          <button
            v-if="canManage"
            type="button"
            class="apikey-add-btn"
            @click="openCreateDialog"
          >+ {{ display(t('apiKeys.add')) }}</button>
        </div>

        <div v-if="activeKey" class="apikey-note-controls">
          <div class="apikey-mode-group" role="tablist">
            <button
              type="button"
              role="tab"
              class="apikey-mode-btn"
              :class="{ active: noteMode === 'preview' }"
              :aria-selected="noteMode === 'preview'"
              @click="noteMode = 'preview'"
            >{{ display(t('apiKeys.preview')) }}</button>
            <button
              type="button"
              role="tab"
              class="apikey-mode-btn"
              :class="{ active: noteMode === 'edit' }"
              :aria-selected="noteMode === 'edit'"
              @click="noteMode = 'edit'"
            >{{ display(t('apiKeys.editNote')) }}</button>
          </div>
          <button
            type="button"
            class="apikey-small-btn"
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

      <div v-if="listError && !selectorOpen" class="apikey-inline-error" role="alert">{{ display(listError) }}</div>

      <template v-if="activeKey">
        <div class="apikey-meta-bar">
          <span>{{ display(t('apiKeys.fingerprint')) }}: <code>{{ activeKey.masked_key || '-' }}</code></span>
          <span v-if="activeKey.base_url">{{ display(t('apiKeys.baseUrlLabel')) }}: <code>{{ activeKey.base_url }}</code></span>
          <span class="muted">{{ display(t('apiKeys.localEgressHint')) }}</span>
          <span v-if="noteStatus" class="apikey-note-status">{{ display(noteStatus) }}</span>
        </div>

        <div v-if="noteError" class="apikey-inline-error" role="alert">
          <span>{{ display(noteError) }}</span>
          <button v-if="noteConflict" type="button" class="apikey-small-btn" @click="saveNote(true)">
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
              variant="dashboard"
              :state-key="`apikey-note:${activeKey.id}`"
              @send="handleNoteAISend"
            />
            <div v-else-if="!hasLoaded" class="apikey-empty-stage" aria-busy="true">
        <div class="table-skeleton"><div class="skeleton-row"></div><div class="skeleton-row"></div></div>
      </div>
      <div v-else class="apikey-empty-stage">
              <p>{{ display(t('apiKeys.emptyNote')) }}</p>
              <button
                type="button"
                class="primary-button apikey-small-btn"
                @click="handleNoteAISend(t('apiKeys.aiPromptStatusNoteCmd'))"
              >{{ display(t('apiKeys.aiPromptStatusNote')) }}</button>
            </div>
          </div>
          <div v-else class="apikey-note-editor-wrap">
            <textarea
              v-model="noteContent"
              class="apikey-note-editor"
              :placeholder="display(t('apiKeys.notePlaceholder'))"
              @keydown="handleNoteKeydown"
            />
          </div>
        </div>
      </template>
      <div v-else-if="!hasLoaded" class="apikey-empty-stage" aria-busy="true">
        <div class="table-skeleton"><div class="skeleton-row"></div><div class="skeleton-row"></div></div>
      </div>
      <div v-else class="apikey-empty-stage">
        <p>{{ display(t('apiKeys.selectOrCreate')) }}</p>
        <button v-if="canManage" type="button" class="primary-button apikey-empty-add-btn" @click="openCreateDialog">
          + {{ display(t('apiKeys.add')) }}
        </button>
      </div>
    </div>

    <!-- Right column: Reused AI Assistant -->
    <div v-show="!mobile || (mobilePane === 'ai' && !!activeKey)" class="apikey-ai-col">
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
        @session-updated="handleKeySessionUpdated"
        @system-changed="handleNoteChangedFromAI"
      />
      <div v-else-if="!hasLoaded" class="apikey-empty-stage" aria-busy="true">
        <div class="table-skeleton"><div class="skeleton-row"></div><div class="skeleton-row"></div></div>
      </div>
      <div v-else class="apikey-empty-stage">
        <p>{{ display(t('apiKeys.aiSelectHint')) }}</p>
      </div>
    </div>

    <!-- Create / Edit Key Dialog -->
    <div v-if="editorOpen" class="apikey-modal-backdrop" @click.self="editorOpen = false">
      <form class="apikey-modal" @submit.prevent="submitKeyForm">
        <div class="apikey-modal-head">
          <strong>{{ display(editingId ? t('apiKeys.editTitle') : t('apiKeys.createTitle')) }}</strong>
          <button type="button" class="apikey-modal-close" :aria-label="display(t('apiKeys.cancel'))" @click="editorOpen = false">×</button>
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
            <div class="apikey-secret-input-row">
              <input
                v-model="formKey"
                :type="formShowKey ? 'text' : 'password'"
                autocomplete="new-password"
                :placeholder="display(editingId ? t('apiKeys.keepExistingPlaceholder') : t('apiKeys.keyPlaceholder'))"
              />
              <button
                type="button"
                class="apikey-secret-toggle"
                :disabled="!formKey"
                @click="formShowKey = !formShowKey"
              >{{ display(formShowKey ? t('setup.hidePassword') : t('setup.showPassword')) }}</button>
            </div>
            <small v-if="formKey.trim()" class="apikey-secret-preview">
              {{ display(t('apiKeys.maskedPreview', [maskSecretPreview(formKey), String(Array.from(formKey.trim()).length)])) }}
            </small>
            <small v-else-if="editingItem?.masked_key" class="apikey-secret-preview">
              {{ display(t('apiKeys.savedPreview', [editingItem.masked_key])) }}
            </small>
          </label>
          <label class="apikey-field">
            <span>{{ display(t('apiKeys.secondSecretLabel')) }}</span>
            <div class="apikey-secret-input-row">
              <input
                v-model="formSecret"
                :type="formShowSecret ? 'text' : 'password'"
                autocomplete="new-password"
                :placeholder="display(editingId ? t('apiKeys.keepExistingPlaceholder') : t('apiKeys.secondSecretPlaceholder'))"
              />
              <button
                type="button"
                class="apikey-secret-toggle"
                :disabled="!formSecret"
                @click="formShowSecret = !formShowSecret"
              >{{ display(formShowSecret ? t('setup.hidePassword') : t('setup.showPassword')) }}</button>
            </div>
            <small v-if="formSecret.trim()" class="apikey-secret-preview">
              {{ display(t('apiKeys.maskedPreview', [maskSecretPreview(formSecret), String(Array.from(formSecret.trim()).length)])) }}
            </small>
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
          <button type="button" class="apikey-modal-cancel" @click="editorOpen = false">{{ display(t('apiKeys.cancel')) }}</button>
          <button type="submit" class="primary-button apikey-modal-save" :disabled="savingKey">
            {{ display(savingKey ? t('apiKeys.saving') : t('apiKeys.save')) }}
          </button>
        </div>
      </form>
    </div>
  </section>
</template>

<style scoped>
/* Two-column layout: Tinted Dashboard (left) + Neutral AI Assistant (right) */
.apikey-workspace {
  --surface: var(--bg-surface, #ffffff);
  --subtle: var(--bg-subtle, #f8f9fc);
  --text: var(--text-primary, #0f172a);
  --muted: var(--text-muted, #64748b);
  --border: var(--border-default, #d5dbe8);

  /* Dashboard distinctive tinted palette (Light: Soft Whisper Slate vs crisp White AI pane) */
  --apikey-dash-bg: #f6f8fc;
  --apikey-dash-head-bg: transparent;
  --apikey-dash-meta-bg: transparent;
  --apikey-dash-border: #e1e7f2;
  --apikey-dash-tile-border: #dce3f0;
  --apikey-ai-surface: #ffffff;
  --apikey-ai-stream-bg: #fcfdff;

  position: relative;
  display: grid;
  grid-template-columns: minmax(320px, 1fr) var(--apikey-ai-width, 500px);
  height: 100%;
  min-height: 0;
  border: 1px solid var(--border-default);
  border-radius: var(--radius-md, 12px);
  background: var(--bg-surface);
  box-shadow: var(--shadow-xs);
  overflow: hidden;
  color: var(--text-primary);
}

:root[data-theme='dark'] .apikey-workspace {
  --surface: var(--bg-surface, #171c28);
  --subtle: var(--bg-subtle, #1e2535);
  --text: var(--text-primary, #f5f7fb);
  --muted: var(--text-muted, #7e8aa1);
  --border: var(--border-default, #3e4451);

  /* Dashboard distinctive tinted palette (Unified Charcoal-Slate vs Deep Recessed AI stream) */
  --apikey-dash-bg: #161d2b;
  --apikey-dash-head-bg: transparent;
  --apikey-dash-meta-bg: transparent;
  --apikey-dash-border: #2e384b;
  --apikey-dash-tile-border: #364257;
  --apikey-ai-surface: #12161f;
  --apikey-ai-stream-bg: #0a0c11;
}

.apikey-workspace.is-resizing {
  user-select: none;
  cursor: col-resize;
}

.apikey-note-col,
.apikey-ai-col {
  display: flex;
  flex-direction: column;
  min-width: 0;
  min-height: 0;
}

.apikey-note-col {
  background: var(--apikey-dash-bg);
  border-right: 1px solid var(--apikey-dash-border);
}

.apikey-ai-col {
  position: relative;
  background: var(--apikey-ai-surface);
}

.apikey-ai-col :deep(.machine-ai-panel) {
  background: var(--apikey-ai-surface);
}

.apikey-ai-col :deep(.ai-session-bar),
.apikey-ai-col :deep(.ai-composer) {
  background: var(--apikey-ai-surface);
}

.apikey-workspace:not(.is-mobile) .apikey-ai-col :deep(.ai-session-bar) {
  min-height: 51px;
  padding: 9px 10px;
}

.apikey-ai-col :deep(.ai-chat-stream) {
  background: var(--apikey-ai-stream-bg);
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
  background: var(--accent, #3b5bfd);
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

/* Dashboard Header & Key Selector */
.apikey-col-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 8px 10px;
  min-height: 51px;
  padding: 9px 14px;
  border-bottom: 1px solid var(--apikey-dash-border);
  background: var(--apikey-dash-head-bg);
  flex-shrink: 0;
}

.apikey-head-left {
  display: flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
  flex: 1 1 220px;
}

.apikey-selector-trigger {
  display: inline-flex;
  align-items: center;
  gap: 7px;
  min-width: 140px;
  max-width: min(320px, 100%);
  height: 32px;
  min-height: 32px;
  padding: 0 10px;
  border: 1px solid var(--apikey-dash-border);
  border-radius: 8px;
  background: var(--bg-surface);
  color: var(--text-primary);
  font-size: 13px;
  font-weight: 600;
  box-shadow: var(--shadow-xs);
  cursor: pointer;
  flex: 0 1 auto;
  transition: border-color 140ms ease, background-color 140ms ease, box-shadow 140ms ease;
}

.apikey-selector-trigger:hover {
  border-color: var(--accent-border);
  background: var(--bg-surface);
}

.apikey-selector-trigger:focus-visible,
.apikey-selector-trigger.is-open {
  outline: none;
  border-color: var(--accent);
  box-shadow: 0 0 0 3px var(--accent-ring);
}

.apikey-selector-trigger.is-empty .apikey-selector-name {
  color: var(--text-muted);
  font-weight: 500;
}

.apikey-selector-icon {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  color: var(--accent-text);
  flex-shrink: 0;
}

.apikey-selector-name {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  min-width: 0;
}

.apikey-selector-tag {
  font-size: 10.5px;
  font-weight: 500;
  padding: 1px 6px;
  border-radius: 999px;
  background: var(--accent-soft);
  color: var(--accent-text);
  white-space: nowrap;
  flex-shrink: 0;
}

.apikey-selector-chevron {
  margin-left: auto;
  color: var(--text-muted);
  flex-shrink: 0;
  transition: transform 160ms ease;
}

.apikey-selector-trigger.is-open .apikey-selector-chevron {
  transform: rotate(180deg);
  color: var(--accent-text);
}

.apikey-head-icon-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 30px;
  height: 30px;
  min-height: 30px;
  padding: 0;
  border: 1px solid var(--apikey-dash-border);
  border-radius: 7px;
  background: var(--bg-surface);
  color: var(--text-secondary);
  flex-shrink: 0;
}

.apikey-head-icon-btn:hover {
  border-color: var(--accent-border);
  color: var(--accent-text);
  background: var(--accent-soft);
}

.apikey-add-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 4px;
  height: 30px;
  min-height: 30px;
  padding: 0 10px;
  border: 1px solid var(--accent-border);
  border-radius: 7px;
  background: var(--accent-soft);
  color: var(--accent-text);
  font-size: 12px;
  font-weight: 600;
  white-space: nowrap;
  flex-shrink: 0;
}

.apikey-add-btn:hover {
  background: var(--accent-soft-hover);
  border-color: var(--accent);
}

/* Floating Key Selector Popover Panel */
.apikey-selector-backdrop {
  position: absolute;
  inset: 0;
  background: rgba(15, 23, 42, 0.34);
  z-index: 35;
}

.apikey-selector-panel {
  position: absolute;
  z-index: 40;
  display: flex;
  flex-direction: column;
  max-height: min(400px, 60vh);
  background: var(--bg-surface);
  border: 1px solid var(--border-default);
  border-radius: 10px;
  box-shadow: var(--shadow-md);
  overflow: hidden;
}

.apikey-selector-panel.is-mobile {
  top: 50px;
  left: 10px;
  right: 10px;
  width: auto;
  max-height: min(440px, calc(100% - 64px));
}

.apikey-search-box {
  padding: 8px 10px;
  border-bottom: 1px solid var(--border-subtle);
  flex-shrink: 0;
  background: var(--bg-subtle);
}

.apikey-search-input {
  width: 100%;
  height: 30px;
  min-height: 30px;
  padding: 0 9px;
  border: 1px solid var(--border-default);
  border-radius: 6px;
  background: var(--bg-input);
  color: var(--text-primary);
  font-size: 12px;
}

.apikey-search-input:focus {
  outline: none;
  border-color: var(--accent);
  box-shadow: 0 0 0 2px var(--accent-ring);
}

.apikey-selector-list {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  padding: 6px;
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.apikey-selector-foot {
  padding: 6px;
  border-top: 1px solid var(--border-subtle);
  background: var(--bg-subtle);
  flex-shrink: 0;
}

.apikey-selector-add-btn {
  width: 100%;
  height: 30px;
  min-height: 30px;
  padding: 0 10px;
  border: 1px dashed var(--accent-border);
  border-radius: 7px;
  background: transparent;
  color: var(--accent-text);
  font-size: 12px;
  font-weight: 600;
  text-align: center;
}

.apikey-selector-add-btn:hover {
  background: var(--accent-soft);
  border-style: solid;
}

.apikey-list-item {
  width: 100%;
  flex-shrink: 0;
  text-align: left;
  padding: 8px 10px;
  border: 1px solid transparent;
  border-radius: 8px;
  background: transparent;
  color: var(--text-primary);
  cursor: pointer;
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.apikey-list-item:hover,
.apikey-list-item.highlighted {
  background: var(--bg-hover);
}

.apikey-list-item.active {
  background: var(--accent-soft);
  border-color: var(--accent-border);
}

.apikey-item-top {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 6px;
}

.apikey-item-name-wrap {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
}

.apikey-item-check {
  color: var(--accent-text);
  font-size: 12px;
  font-weight: 700;
  flex-shrink: 0;
}

.apikey-item-top-badges {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  flex-shrink: 0;
}

.apikey-status-dot {
  width: 7px;
  height: 7px;
  border-radius: 50%;
  flex-shrink: 0;
}

.apikey-status-dot.running {
  background: var(--accent);
}

.apikey-status-dot.waiting_approval {
  background: #d97706;
}

.apikey-status-dot.error {
  background: var(--danger-text);
}

.apikey-run-pill {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  padding: 1px 6px;
  border-radius: 999px;
  font-size: 10.5px;
  font-weight: 600;
  white-space: nowrap;
  flex-shrink: 0;
}

.apikey-run-pill.running {
  background: var(--accent-soft);
  color: var(--accent-text);
}

.apikey-run-pill.waiting_approval {
  background: var(--warning-bg);
  color: var(--warning-text);
}

.apikey-run-pill.error {
  background: var(--danger-bg);
  color: var(--danger-text);
}

.apikey-bg-status-pill .apikey-status-dot {
  width: 6px;
  height: 6px;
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
  background: var(--neutral-pill-bg);
  border: 1px solid var(--neutral-pill-border);
  color: var(--neutral-pill-text);
  white-space: nowrap;
}

.apikey-item-bottom {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 6px;
  font-size: 11px;
  color: var(--text-muted);
}

.apikey-item-mask {
  font-size: 11px;
  color: var(--text-muted);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.apikey-item-actions {
  display: inline-flex;
  gap: 4px;
  opacity: 0.72;
  flex-shrink: 0;
}

.apikey-list-item:hover .apikey-item-actions,
.apikey-list-item.active .apikey-item-actions,
.apikey-list-item.highlighted .apikey-item-actions {
  opacity: 1;
}

.apikey-icon-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  min-width: 22px;
  height: 22px;
  padding: 0 5px;
  border-radius: 4px;
  cursor: pointer;
  font-size: 12px;
  color: var(--text-secondary);
}

.apikey-icon-btn:hover {
  background: var(--bg-muted);
  color: var(--text-primary);
}

.apikey-icon-btn.danger:hover {
  background: var(--danger-bg);
  color: var(--danger-text);
}

/* Dashboard Controls */
.apikey-note-badge {
  display: inline-flex;
  align-items: center;
  height: 22px;
  padding: 0 8px;
  border-radius: 999px;
  background: var(--accent-soft);
  border: 1px solid var(--accent-border);
  color: var(--accent-text);
  font-size: 11px;
  font-weight: 600;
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
  padding: 2px;
  border: 1px solid var(--apikey-dash-border);
  border-radius: 7px;
  background: var(--bg-subtle);
  gap: 2px;
}

.apikey-mode-btn {
  height: 24px;
  min-height: 24px;
  padding: 0 9px;
  font-size: 12px;
  font-weight: 500;
  border: none;
  border-radius: 5px;
  background: transparent;
  color: var(--text-secondary);
}

.apikey-mode-btn:hover {
  color: var(--text-primary);
}

.apikey-mode-btn.active {
  background: var(--bg-surface);
  color: var(--accent-text);
  box-shadow: var(--shadow-xs);
}

.apikey-small-btn {
  height: 28px;
  min-height: 28px;
  padding: 0 10px;
  font-size: 12px;
  font-weight: 500;
  border-radius: 7px;
  border: 1px solid var(--apikey-dash-border);
  background: var(--bg-surface);
  color: var(--text-secondary);
  white-space: nowrap;
}

.apikey-small-btn:hover:not(:disabled) {
  border-color: var(--accent-border);
  color: var(--text-primary);
}

.apikey-small-btn.primary-button {
  background: var(--accent);
  border-color: var(--accent);
  color: #ffffff;
}

.apikey-small-btn.primary-button:hover:not(:disabled) {
  background: var(--accent-hover);
  border-color: var(--accent-hover);
  color: #ffffff;
}

/* Dashboard Meta Strip */
.apikey-meta-bar {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px 12px;
  padding: 6px 14px;
  border-bottom: 1px solid var(--apikey-dash-border);
  background: var(--apikey-dash-meta-bg);
  font-size: 11.5px;
  color: var(--text-secondary);
  flex-shrink: 0;
}

.apikey-meta-bar code {
  font-size: 11.5px;
  color: var(--text-primary);
}

.apikey-egress-tag {
  padding: 1px 8px;
  border-radius: 999px;
  background: var(--success-bg);
  border: 1px solid var(--success-border);
  color: var(--success-text);
  font-size: 11px;
  font-weight: 500;
}

.apikey-note-status {
  margin-left: auto;
  color: var(--accent-text);
  font-weight: 500;
}

/* Dashboard Tinted Body & Elevated Card */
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
  padding: 20px 26px;
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.apikey-genui-preview :deep(.genui-root) {
  margin: 0;
}

.apikey-note-editor-wrap {
  flex: 1;
  min-height: 0;
  padding: 0;
  display: flex;
  flex-direction: column;
}

.apikey-note-editor {
  flex: 1;
  width: 100%;
  min-height: 100%;
  border: none;
  border-radius: 0;
  outline: none;
  resize: none;
  padding: 14px 16px;
  background: transparent;
  color: var(--text-primary);
  font-family: var(--font-mono);
  font-size: 13px;
  line-height: 1.6;
}

.apikey-empty-hint {
  padding: 18px 10px;
  text-align: center;
  color: var(--text-muted);
  font-size: 12px;
}

.apikey-empty-stage {
  flex: 1;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 10px;
  color: var(--text-muted);
  padding: 24px;
  text-align: center;
}

.apikey-empty-add-btn {
  height: 32px;
  min-height: 32px;
  padding: 0 14px;
  font-size: 12.5px;
  border-radius: 8px;
}

.apikey-inline-error {
  margin: 8px 12px 0;
  padding: 7px 10px;
  border-radius: 7px;
  background: var(--danger-bg);
  border: 1px solid var(--danger-border);
  color: var(--danger-text);
  font-size: 12px;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}

/* Create / Edit Modal */
.apikey-modal-backdrop {
  position: fixed;
  inset: 0;
  background: var(--bg-backdrop, rgba(15, 23, 42, 0.48));
  display: grid;
  place-items: center;
  z-index: 60;
  padding: 16px;
}

.apikey-modal {
  width: min(500px, 100%);
  background: var(--bg-surface);
  color: var(--text-primary);
  border: 1px solid var(--border-default);
  border-radius: 12px;
  box-shadow: var(--shadow-lg);
  overflow: hidden;
}

.apikey-modal-head,
.apikey-modal-foot {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 12px 16px;
  border-bottom: 1px solid var(--border-subtle);
}

.apikey-modal-foot {
  border-bottom: none;
  border-top: 1px solid var(--border-subtle);
  justify-content: flex-end;
  gap: 8px;
}

.apikey-modal-close {
  width: 28px;
  height: 28px;
  min-height: 28px;
  padding: 0;
  border: none;
  border-radius: 6px;
  background: transparent;
  color: var(--text-muted);
  font-size: 16px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
}

.apikey-modal-close:hover {
  background: var(--bg-hover);
  color: var(--text-primary);
}

.apikey-secret-input-row {
  display: flex;
  align-items: center;
  gap: 8px;
}

.apikey-secret-input-row input {
  flex: 1 1 auto;
  min-width: 0;
}

.apikey-secret-toggle {
  flex: 0 0 auto;
  height: 32px;
  padding: 0 10px;
  border: 1px solid var(--border);
  border-radius: 6px;
  background: var(--subtle);
  color: var(--text);
  font-size: 12px;
  cursor: pointer;
}

.apikey-secret-toggle:disabled {
  opacity: 0.45;
  cursor: not-allowed;
}

.apikey-secret-preview {
  display: block;
  margin-top: 2px;
  font-size: 11px;
  font-family: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace;
  color: var(--muted);
}

.apikey-modal-cancel,
.apikey-modal-save {
  height: 32px;
  min-height: 32px;
  padding: 0 14px;
  font-size: 12.5px;
  border-radius: 8px;
}

.apikey-modal-cancel {
  border: 1px solid var(--border-default);
  background: var(--bg-surface);
  color: var(--text-secondary);
}

.apikey-modal-cancel:hover {
  background: var(--bg-hover);
  color: var(--text-primary);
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
  color: var(--text-secondary);
}

.apikey-field input {
  height: 34px;
  min-height: 34px;
  padding: 0 10px;
  border: 1px solid var(--border-default);
  border-radius: 7px;
  background: var(--bg-input);
  color: var(--text-primary);
  font-size: 13px;
}

.apikey-field input:focus {
  outline: none;
  border-color: var(--accent);
  box-shadow: 0 0 0 2px var(--accent-ring);
}

.apikey-checkbox-field {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: 12px;
  color: var(--text-secondary);
}

@media (max-width: 860px) {
  .apikey-workspace:not(.is-mobile) {
    grid-template-columns: 1fr;
    height: auto;
    overflow: visible;
  }
  .apikey-workspace:not(.is-mobile) .apikey-ai-resize-handle {
    display: none;
  }
  .apikey-workspace:not(.is-mobile) .apikey-note-col,
  .apikey-workspace:not(.is-mobile) .apikey-ai-col {
    border-right: none;
    border-bottom: 1px solid var(--apikey-dash-border);
    min-height: 300px;
  }
  .apikey-workspace:not(.is-mobile) .apikey-ai-col {
    min-height: 420px;
    border-bottom: none;
  }
}

/* Mobile-adapted full-screen API Keys layout */
.apikey-workspace.is-mobile {
  position: relative;
  display: flex;
  flex-direction: column;
  height: 100%;
  min-height: 0;
  border: 0;
  border-radius: 0;
  box-shadow: none;
  overflow: hidden;
}

.apikey-mobile-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  min-height: 46px;
  padding: 6px 10px;
  border-bottom: 1px solid var(--apikey-dash-border);
  background: var(--apikey-dash-head-bg);
  flex-shrink: 0;
}

.apikey-mobile-head-left {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
  flex: 1;
}

.apikey-selector-trigger.is-mobile {
  width: 100%;
  max-width: 100%;
  min-width: 0;
  height: 34px;
  min-height: 34px;
}

.apikey-mobile-title {
  font-size: 14px;
  font-weight: 600;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  min-width: 0;
}

.apikey-mobile-head-actions {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  flex-shrink: 0;
}

.apikey-mobile-icon-btn {
  width: 34px;
  height: 34px;
  min-height: 34px;
  padding: 0;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  border-radius: var(--radius-sm, 8px);
  border: 1px solid var(--apikey-dash-border);
  background: var(--bg-surface);
  color: var(--accent-text);
  font-size: 16px;
  line-height: 1;
  flex-shrink: 0;
}

.apikey-mobile-tabs {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: 6px;
  padding: 6px 10px;
  border-bottom: 1px solid var(--apikey-dash-border);
  background: var(--apikey-dash-meta-bg);
  flex-shrink: 0;
}

.apikey-mobile-tab-btn {
  height: 34px;
  min-height: 34px;
  padding: 0 10px;
  border-radius: 8px;
  border: 1px solid transparent;
  background: transparent;
  color: var(--text-secondary);
  font-size: 13.5px;
  font-weight: 500;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 6px;
}

.apikey-mobile-tab-btn.active {
  background: var(--bg-surface);
  border-color: var(--apikey-dash-border);
  color: var(--accent-text);
  box-shadow: var(--shadow-xs);
}

.apikey-workspace.is-mobile .apikey-list-item {
  padding: 10px 12px;
}

.apikey-workspace.is-mobile .apikey-item-name {
  font-size: 14px;
}

.apikey-workspace.is-mobile .apikey-item-actions {
  opacity: 0.9;
  gap: 6px;
}

.apikey-workspace.is-mobile .apikey-icon-btn {
  min-width: 28px;
  height: 28px;
  font-size: 14px;
}

.apikey-workspace.is-mobile .apikey-note-col,
.apikey-workspace.is-mobile .apikey-ai-col {
  flex: 1;
  min-height: 0;
  border-right: none;
  overflow: hidden;
}

.apikey-workspace.is-mobile .apikey-ai-resize-handle {
  display: none;
}

.apikey-workspace.is-mobile .apikey-note-col .apikey-col-head {
  min-height: 0;
  padding: 8px 10px;
  justify-content: flex-end;
}

.apikey-workspace.is-mobile .apikey-note-controls {
  width: 100%;
  justify-content: flex-end;
  gap: 6px;
}

.apikey-workspace.is-mobile .apikey-note-controls .apikey-note-badge {
  display: none;
}

.apikey-workspace.is-mobile .apikey-mode-btn {
  height: 28px;
  min-height: 28px;
  padding: 0 10px;
  font-size: 12.5px;
}

.apikey-workspace.is-mobile .apikey-small-btn {
  height: 30px;
  min-height: 30px;
  padding: 0 10px;
  font-size: 12.5px;
}

.apikey-workspace.is-mobile .apikey-meta-bar {
  padding: 6px 10px;
  gap: 6px 10px;
  overflow-wrap: anywhere;
}

.apikey-workspace.is-mobile .apikey-meta-bar code {
  word-break: break-all;
}

.apikey-workspace.is-mobile .apikey-note-body {
  -webkit-overflow-scrolling: touch;
  overscroll-behavior: contain;
}

.apikey-workspace.is-mobile .apikey-genui-preview {
  padding: 10px 10px max(14px, env(safe-area-inset-bottom));
  overflow-x: hidden;
}

.apikey-workspace.is-mobile .apikey-note-editor-wrap {
  padding: 0;
}

.apikey-workspace.is-mobile .apikey-note-editor {
  padding: 12px 10px max(16px, env(safe-area-inset-bottom));
  font-size: 14px;
}

.apikey-workspace.is-mobile .apikey-modal {
  max-height: calc(100dvh - 32px);
  display: flex;
  flex-direction: column;
}

.apikey-workspace.is-mobile .apikey-form-body {
  overflow-y: auto;
  -webkit-overflow-scrolling: touch;
}

.apikey-workspace.is-mobile .apikey-field-row {
  grid-template-columns: 1fr;
}

.apikey-workspace.is-mobile .apikey-field input,
.apikey-workspace.is-mobile .apikey-search-input {
  font-size: 16px;
}
</style>
