<script setup lang="ts">
import { msg, t, display } from './i18n'
import { computed, inject, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { api, type Target } from './api'
import { machineConnectionKey } from './machine-connection'
import { openMachineWindow } from './open-machine-window'
import AIMessageText from './genui/AIMessageText.vue'
import './genui/genui.css'
import {
  createAISession,
  createUnifiedAISession,
  decideAIApproval,
  decideUnifiedAIApproval,
  deleteAISession,
  deleteUnifiedAISession,
  listAllAISessions,
  listAIMessages,
  listAIModels,
  listAISessions,
  listUnifiedAIMessages,
  sendAIMessageStream,
  sendUnifiedAIMessageStream,
  updateAISession,
  updateUnifiedAISession,
  type AIBlock,
  type AIImage,
  type AIMessage,
  type AIMode,
  type AIModelOption,
  type AIScope,
  type AISession,
  type AIThinking,
  type AIToolTrace,
} from './ai-api'

const props = defineProps<{
  target?: Target
  scope?: AIScope
  apiKeyId?: string
  apiKeyName?: string
  externalSessionId?: string
  selection?: string
  active?: boolean
  canManage?: boolean
}>()

const emit = defineEmits<{
  fillTerminal: [command: string]
  sessionUpdated: [session: AISession]
  systemChanged: []
}>()

const isExternal = computed(() => !!props.externalSessionId)
const effectiveScope = computed<AIScope>(() => props.scope || (props.target ? 'machine' : 'system'))
const useUnifiedApi = computed(() => isExternal.value || effectiveScope.value === 'apikey')
const composerStorageId = computed(() => props.target?.id || (effectiveScope.value === 'apikey' ? `apikey:${props.apiKeyId || 'none'}` : effectiveScope.value === 'system' ? 'system' : 'default'))

const sharedID = inject(machineConnectionKey, computed(() => ''))

const models = ref<AIModelOption[]>([])
type QuickShortcutItem = { id: string; name: string; command: string; category?: string; fillOnly?: boolean }
const aiShortcuts = ref<QuickShortcutItem[]>([])
const inputEl = ref<HTMLTextAreaElement>()
const sessions = ref<AISession[]>([])
const activeSessionId = ref(props.externalSessionId || '')
const messages = ref<AIMessage[]>([])
const openTools = ref<Record<string, boolean>>({})
const openToolGroups = ref<Record<string, boolean>>({})

const selectedModelId = ref('')
const thinking = ref<AIThinking>('medium')
const mode = ref<AIMode>('readonly')
const genui = ref(true)

const input = ref('')
const pendingImages = ref<(AIImage & { id: string; preview: string })[]>([])
const imageInputEl = ref<HTMLInputElement>()
const morePromptsOpen = ref(false)
const loading = ref(false)
const sending = ref(false)
const streamingMsg = ref<AIMessage | null>(null)
const streamingBlocks = computed(() => (streamingMsg.value ? displayBlocks(streamingMsg.value) : []))
const decidingId = ref('')
let activeAbort: AbortController | null = null
const error = ref('')
const streamEl = ref<HTMLElement>()
const stickToBottom = ref(true)
const showScrollBottomBtn = ref(false)
let savedScrollTop = 0
const SCROLL_BOTTOM_THRESHOLD = 32
const COMPOSER_MIN_HEIGHT = 40
const COMPOSER_DEFAULT_HEIGHT = 48
const composerHeightKey = (id: string) => `ssh-gateway:ai-composer-height:${id}`
const computeComposerMaxHeight = () => Math.max(160, Math.floor(window.innerHeight * 0.55))
const composerMaxHeight = ref(computeComposerMaxHeight())
const composerHeight = ref(COMPOSER_DEFAULT_HEIGHT)

function readComposerHeight(id: string): number {
  const maxH = computeComposerMaxHeight()
  composerMaxHeight.value = maxH
  if (!id) return COMPOSER_DEFAULT_HEIGHT
  try {
    const raw = localStorage.getItem(composerHeightKey(id))
    const n = Number(raw)
    if (Number.isFinite(n) && n >= COMPOSER_MIN_HEIGHT) {
      return Math.min(maxH, Math.round(n))
    }
  } catch {}
  return COMPOSER_DEFAULT_HEIGHT
}

function setComposerHeight(value: number) {
  const maxH = computeComposerMaxHeight()
  composerMaxHeight.value = maxH
  const next = Math.max(COMPOSER_MIN_HEIGHT, Math.min(maxH, Math.round(value)))
  composerHeight.value = next
  try {
    localStorage.setItem(composerHeightKey(composerStorageId.value), String(next))
  } catch {}
}

let stopComposerDrag: (() => void) | undefined
function dragComposerHeight(event: PointerEvent) {
  if (event.button !== 0) return
  const handle = event.currentTarget as HTMLElement
  handle.setPointerCapture(event.pointerId)
  const startY = event.clientY
  const startHeight = composerHeight.value
  const move = (next: PointerEvent) => setComposerHeight(startHeight + (startY - next.clientY))
  stopComposerDrag?.()
  stopComposerDrag = () => {
    handle.removeEventListener('pointermove', move)
    handle.removeEventListener('pointerup', stopComposerDrag!)
    handle.removeEventListener('pointercancel', stopComposerDrag!)
  }
  handle.addEventListener('pointermove', move)
  handle.addEventListener('pointerup', stopComposerDrag, { once: true })
  handle.addEventListener('pointercancel', stopComposerDrag, { once: true })
}

const activeModel = computed(() => models.value.find(m => m.id === selectedModelId.value) || models.value[0])
const thinkingSupported = computed(() => !!activeModel.value?.supports_thinking)
type PromptUsageRecord = Record<string, { count: number; lastUsed: number }>
const PROMPT_USAGE_STORAGE_PREFIX = 'ssh-gateway:ai-prompt-usage:'
const MAX_VISIBLE_QUICK_SHORTCUTS = 3

function loadPromptUsage(scope: AIScope): PromptUsageRecord {
  try {
    const raw = localStorage.getItem(`${PROMPT_USAGE_STORAGE_PREFIX}${scope}`)
    if (!raw) return {}
    const parsed = JSON.parse(raw) as Record<string, unknown>
    const out: PromptUsageRecord = {}
    for (const [k, v] of Object.entries(parsed || {})) {
      if (v && typeof v === 'object') {
        const rec = v as { count?: unknown; lastUsed?: unknown }
        const count = Number(rec.count)
        const lastUsed = Number(rec.lastUsed)
        if (Number.isFinite(count) && count > 0) {
          out[k] = { count: Math.floor(count), lastUsed: Number.isFinite(lastUsed) ? lastUsed : 0 }
        }
      }
    }
    return out
  } catch {
    return {}
  }
}

function savePromptUsage(scope: AIScope, usage: PromptUsageRecord) {
  try {
    localStorage.setItem(`${PROMPT_USAGE_STORAGE_PREFIX}${scope}`, JSON.stringify(usage))
  } catch {}
}

const promptUsage = ref<PromptUsageRecord>(loadPromptUsage(effectiveScope.value))
watch(effectiveScope, (scope) => {
  promptUsage.value = loadPromptUsage(scope)
})

function recordPromptUsage(id: string) {
  const scope = effectiveScope.value
  const prev = promptUsage.value[id]
  const next: PromptUsageRecord = {
    ...promptUsage.value,
    [id]: {
      count: (prev?.count || 0) + 1,
      lastUsed: Date.now(),
    },
  }
  promptUsage.value = next
  savePromptUsage(scope, next)
}

const systemQuickShortcuts = computed<QuickShortcutItem[]>(() => [
  { id: 'sys-targets', name: t('ai.sysPromptTargets'), command: t('ai.sysPromptTargetsCmd'), category: t('ai.sysPromptCatQuery') },
  { id: 'sys-mappings', name: t('ai.sysPromptMappings'), command: t('ai.sysPromptMappingsCmd'), category: t('ai.sysPromptCatQuery') },
  { id: 'sys-api-keys', name: t('ai.sysPromptApiKeys'), command: t('ai.sysPromptApiKeysCmd'), category: t('ai.sysPromptCatQuery') },
  { id: 'sys-users', name: t('ai.sysPromptUsers'), command: t('ai.sysPromptUsersCmd'), category: t('ai.sysPromptCatQuery') },
  { id: 'sys-connect-terminal', name: t('ai.sysPromptConnectTerminal'), command: t('ai.sysPromptConnectTerminalCmd'), category: t('ai.sysPromptCatWrite'), fillOnly: true },
  { id: 'sys-add-target', name: t('ai.sysPromptAddTarget'), command: t('ai.sysPromptAddTargetCmd'), category: t('ai.sysPromptCatWrite'), fillOnly: true },
  { id: 'sys-add-mapping', name: t('ai.sysPromptAddMapping'), command: t('ai.sysPromptAddMappingCmd'), category: t('ai.sysPromptCatWrite'), fillOnly: true },
  { id: 'sys-add-api-key', name: t('ai.sysPromptAddApiKey'), command: t('ai.sysPromptAddApiKeyCmd'), category: t('ai.sysPromptCatWrite'), fillOnly: true },
  { id: 'sys-edit-api-key', name: t('ai.sysPromptEditApiKey'), command: t('ai.sysPromptEditApiKeyCmd'), category: t('ai.sysPromptCatWrite'), fillOnly: true },
  { id: 'sys-add-user', name: t('ai.sysPromptAddUser'), command: t('ai.sysPromptAddUserCmd'), category: t('ai.sysPromptCatWrite'), fillOnly: true },
  { id: 'sys-edit-target', name: t('ai.sysPromptEditTarget'), command: t('ai.sysPromptEditTargetCmd'), category: t('ai.sysPromptCatWrite'), fillOnly: true },
])
const apiKeyQuickShortcuts = computed<QuickShortcutItem[]>(() => [
  { id: 'key-status-note', name: t('apiKeys.aiPromptStatusNote'), command: t('apiKeys.aiPromptStatusNoteCmd') },
  { id: 'key-check-conn', name: t('apiKeys.aiPromptCheckConn'), command: t('apiKeys.aiPromptCheckConnCmd') },
  { id: 'key-tidy-note', name: t('apiKeys.aiPromptTidyNote'), command: t('apiKeys.aiPromptTidyNoteCmd') },
])
const orderedAIShortcuts = computed<QuickShortcutItem[]>(() => {
  let base: QuickShortcutItem[]
  if (effectiveScope.value === 'system') {
    base = systemQuickShortcuts.value
  } else if (effectiveScope.value === 'apikey') {
    base = apiKeyQuickShortcuts.value
  } else {
    const isNoteShortcut = (item: { name: string; category?: string }) =>
      item.name === '写笔记' || item.name === '记笔记' || item.category === '笔记'
    base = [...aiShortcuts.value].sort((a, b) => Number(isNoteShortcut(b)) - Number(isNoteShortcut(a)))
  }
  const usage = promptUsage.value
  return base
    .map((item, index) => ({ item, index, u: usage[item.id] }))
    .sort((a, b) => {
      const ca = a.u?.count || 0
      const cb = b.u?.count || 0
      if (cb !== ca) return cb - ca
      const la = a.u?.lastUsed || 0
      const lb = b.u?.lastUsed || 0
      if (lb !== la) return lb - la
      return a.index - b.index
    })
    .map(entry => entry.item)
})
const visibleAIShortcuts = computed(() => orderedAIShortcuts.value.slice(0, MAX_VISIBLE_QUICK_SHORTCUTS))
const overflowAIShortcuts = computed(() => orderedAIShortcuts.value.slice(MAX_VISIBLE_QUICK_SHORTCUTS))
function triggerShortcut(item: QuickShortcutItem) {
  morePromptsOpen.value = false
  recordPromptUsage(item.id)
  if (item.fillOnly) {
    input.value = item.command
    void nextTick(() => inputEl.value?.focus())
    return
  }
  void send(item.command)
}

async function openTargetTerminal(targetId: string) {
  error.value = ''
  try {
    await openMachineWindow(targetId)
  } catch (e) {
    error.value = e instanceof Error ? e.message : String(e)
  }
}

function buildQuery() {
  const q = new URLSearchParams()
  if (props.selection) q.set('connection', props.selection)
  if (sharedID.value) q.set('shared', sharedID.value)
  return q.toString()
}

function formatTime(iso: string) {
  if (!iso) return ''
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return ''
  return d.toTimeString().slice(0, 5)
}

function thinkingLabel(level?: string) {
  switch (level) {
    case 'low': return t('ai.thinkingLow')
    case 'medium': return t('ai.thinkingMedium')
    case 'high': return t('ai.thinkingHigh')
    default: return t('ai.thinkingOff')
  }
}

function messageMeta(m: AIMessage) {
  if (!m.model_label) return 'AI'
  if (m.thinking && m.thinking !== 'off') {
    return `${m.model_label} · ${t('ai.thinkingShort')}: ${thinkingLabel(m.thinking)}`
  }
  return m.model_label
}

function messageBlocks(m: AIMessage): AIBlock[] {
  if (m.blocks?.length) return m.blocks
  const out: AIBlock[] = []
  for (const tool of m.tools || []) {
    out.push({ type: 'tool', tool })
  }
  if (m.content) {
    out.push({ type: 'text', text: m.content })
  }
  return out
}

type ToolGroupItem =
  | { kind: 'tool'; tool: AIToolTrace }
  | { kind: 'thinking'; text: string }

type DisplayBlock =
  | { type: 'text'; text: string }
  | { type: 'thinking'; text: string }
  | { type: 'tool'; tool: AIToolTrace }
  | { type: 'tool-group'; items: ToolGroupItem[]; tools: AIToolTrace[]; thinkingCount: number }

function displayBlocks(m: AIMessage): DisplayBlock[] {
  const raw = messageBlocks(m)
  const processItems: ToolGroupItem[] = []
  const textBlocks: DisplayBlock[] = []
  for (const b of raw) {
    if (b.type === 'tool' && b.tool) {
      processItems.push({ kind: 'tool', tool: b.tool })
    } else if (b.type === 'thinking' && b.text) {
      const last = processItems[processItems.length - 1]
      if (last && last.kind === 'thinking') {
        last.text += b.text
      } else {
        processItems.push({ kind: 'thinking', text: b.text })
      }
    } else if (b.type === 'text' && b.text) {
      textBlocks.push({ type: 'text', text: b.text })
    }
  }
  const out: DisplayBlock[] = []
  if (processItems.length > 0) {
    const tools = processItems
      .filter((item): item is { kind: 'tool'; tool: AIToolTrace } => item.kind === 'tool')
      .map(item => item.tool)
    const thinkingItems = processItems.filter(
      (item): item is { kind: 'thinking'; text: string } => item.kind === 'thinking',
    )
    if (tools.length === 0) {
      out.push({ type: 'thinking', text: thinkingItems.map(item => item.text).join('\n\n') })
    } else if (tools.length === 1 && thinkingItems.length === 0) {
      out.push({ type: 'tool', tool: tools[0] })
    } else {
      out.push({
        type: 'tool-group',
        items: processItems,
        tools,
        thinkingCount: thinkingItems.length,
      })
    }
  }
  out.push(...textBlocks)
  return out
}

function toolGroupHasError(tools: AIToolTrace[]) {
  return tools.some(item => item.status === 'error' || item.status === 'blocked' || item.write)
}

function toggleToolGroup(key: string) {
  openToolGroups.value = { ...openToolGroups.value, [key]: !openToolGroups.value[key] }
}

function stopGeneration() {
  activeAbort?.abort()
}

function updateScrollState() {
  const el = streamEl.value
  if (!el) {
    stickToBottom.value = true
    showScrollBottomBtn.value = false
    return
  }
  if (el.clientHeight === 0) return
  savedScrollTop = el.scrollTop
  const distance = el.scrollHeight - el.scrollTop - el.clientHeight
  const atBottom = distance <= SCROLL_BOTTOM_THRESHOLD
  stickToBottom.value = atBottom
  showScrollBottomBtn.value = !atBottom && el.scrollHeight > el.clientHeight + SCROLL_BOTTOM_THRESHOLD
}

async function scrollToBottom(force = false) {
  if (!force && !stickToBottom.value) {
    await nextTick()
    updateScrollState()
    return
  }
  if (force) stickToBottom.value = true
  await nextTick()
  if (!force && !stickToBottom.value) {
    updateScrollState()
    return
  }
  if (streamEl.value) {
    streamEl.value.scrollTop = streamEl.value.scrollHeight
  }
  updateScrollState()
}

function jumpToBottom() {
  stickToBottom.value = true
  const el = streamEl.value
  if (!el) return
  el.scrollTop = el.scrollHeight
  updateScrollState()
}

async function refreshModels() {
  try {
    const shortcutsPromise = effectiveScope.value === 'machine' && props.target?.id
      ? api<{ items: { id: string; name: string; command: string; category?: string }[] }>(
          `/shortcuts?applicable_to=${encodeURIComponent(props.target.id)}&kind=ai_prompt&page=1&page_size=50`,
        ).catch(() => ({ items: [] }))
      : Promise.resolve({ items: [] })
    const [catalog, shortcutsRes] = await Promise.all([
      listAIModels(),
      shortcutsPromise,
    ])
    models.value = catalog.models || []
    aiShortcuts.value = shortcutsRes.items || []
    if (!selectedModelId.value || !models.value.some(m => m.id === selectedModelId.value)) {
      selectedModelId.value = models.value[0]?.id || ''
    }
  } catch (e) {
    error.value = e instanceof Error ? e.message : msg('ai.loadFailed')
  }
}

async function loadMessages(sessionId: string) {
  if (!sessionId) {
    messages.value = []
    stickToBottom.value = true
    showScrollBottomBtn.value = false
    return
  }
  loading.value = true
  error.value = ''
  try {
    const res = useUnifiedApi.value
      ? await listUnifiedAIMessages(sessionId)
      : await listAIMessages(props.target!.id, sessionId)
    messages.value = res.items || []
    if (res.session) {
      sessions.value = [res.session, ...sessions.value.filter(s => s.id !== res.session.id)]
    }
    if (res.session.model_id && models.value.some(m => m.id === res.session.model_id)) {
      selectedModelId.value = res.session.model_id
    }
    thinking.value = (res.session.thinking as AIThinking) || 'medium'
    mode.value = (res.session.mode as AIMode) || 'readonly'
    genui.value = !!res.session.genui
    await scrollToBottom(true)
  } catch (e) {
    error.value = e instanceof Error ? e.message : msg('ai.loadFailed')
  } finally {
    loading.value = false
  }
}

async function loadWorkspace() {
  loading.value = true
  error.value = ''
  if (isExternal.value) {
    activeSessionId.value = props.externalSessionId || ''
  }
  try {
    await refreshModels()
    if (isExternal.value) {
      activeSessionId.value = props.externalSessionId || ''
      if (activeSessionId.value) {
        await loadMessages(activeSessionId.value)
      } else {
        messages.value = []
      }
      return
    }
    if (effectiveScope.value === 'apikey') {
      if (!props.apiKeyId) {
        sessions.value = []
        activeSessionId.value = ''
        messages.value = []
        return
      }
      const res = await listAllAISessions({ scope: 'apikey', target_id: props.apiKeyId })
      sessions.value = res.items || []
      if (sessions.value.length) {
        activeSessionId.value = sessions.value[0].id
        await loadMessages(activeSessionId.value)
      } else {
        activeSessionId.value = ''
        messages.value = []
        genui.value = true
      }
      return
    }
    if (!props.target?.id) {
      sessions.value = []
      activeSessionId.value = ''
      messages.value = []
      return
    }
    const res = await listAISessions(props.target.id)
    sessions.value = res.items || []
    if (sessions.value.length) {
      activeSessionId.value = sessions.value[0].id
      await loadMessages(activeSessionId.value)
    } else {
      activeSessionId.value = ''
      messages.value = []
      genui.value = true
    }
  } catch (e) {
    error.value = e instanceof Error ? e.message : msg('ai.loadFailed')
  } finally {
    loading.value = false
  }
}

async function createSessionInternal() {
  if (effectiveScope.value === 'apikey') {
    if (!props.apiKeyId) return null
    const created = await createUnifiedAISession({
      scope: 'apikey',
      target_id: props.apiKeyId,
      title: props.apiKeyName || t('ai.newSessionTitle'),
      model_id: selectedModelId.value || models.value[0]?.id || '',
      thinking: thinking.value,
      mode: mode.value,
      genui: genui.value,
    })
    sessions.value = [created, ...sessions.value]
    activeSessionId.value = created.id
    genui.value = !!created.genui
    messages.value = []
    return created
  }
  if (!props.target?.id) return null
  const created = await createAISession(props.target.id, {
    title: t('ai.newSessionTitle'),
    model_id: selectedModelId.value || models.value[0]?.id || '',
    thinking: thinking.value,
    mode: mode.value,
    genui: genui.value,
  })
  sessions.value = [created, ...sessions.value]
  activeSessionId.value = created.id
  genui.value = !!created.genui
  messages.value = []
  return created
}

async function createNewSession() {
  if (sending.value) return
  error.value = ''
  genui.value = true
  try {
    await createSessionInternal()
  } catch (e) {
    error.value = e instanceof Error ? e.message : msg('ai.saveFailed')
  }
}

async function removeCurrentSession() {
  if (!activeSessionId.value || sending.value) return
  error.value = ''
  const deleting = activeSessionId.value
  try {
    if (effectiveScope.value === 'apikey') {
      await deleteUnifiedAISession(deleting)
    } else {
      if (!props.target?.id) return
      await deleteAISession(props.target.id, deleting)
    }
    sessions.value = sessions.value.filter(s => s.id !== deleting)
    if (sessions.value.length) {
      activeSessionId.value = sessions.value[0].id
      await loadMessages(activeSessionId.value)
    } else {
      activeSessionId.value = ''
      messages.value = []
      genui.value = true
    }
  } catch (e) {
    error.value = e instanceof Error ? e.message : msg('ai.saveFailed')
  }
}

async function persistSessionPrefs() {
  if (!activeSessionId.value) return
  try {
    const payload = {
      model_id: selectedModelId.value,
      thinking: thinkingSupported.value ? thinking.value : 'off',
      mode: mode.value,
      genui: genui.value,
    }
    const updated = useUnifiedApi.value
      ? await updateUnifiedAISession(activeSessionId.value, payload)
      : await updateAISession(props.target!.id, activeSessionId.value, payload)
    sessions.value = sessions.value.map(s => (s.id === updated.id ? updated : s))
    emit('sessionUpdated', updated)
  } catch {
    // Preference sync failure will be retried on next send.
  }
}

function toggleGenUI() {
  if (sending.value) return
  genui.value = !genui.value
  void persistSessionPrefs()
}

const allowedImageTypes = new Set(['image/png', 'image/jpeg', 'image/webp', 'image/gif'])
const maxImages = 4
const maxImageBytes = 4 * 1024 * 1024

function readImageFile(file: File): Promise<{ name: string; mime_type: string; data: string; preview: string }> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader()
    reader.onerror = () => reject(new Error(msg('ai.imageReadFailed')))
    reader.onload = () => {
      const result = typeof reader.result === 'string' ? reader.result : ''
      const comma = result.indexOf(',')
      if (comma < 0) {
        reject(new Error(msg('ai.imageReadFailed')))
        return
      }
      resolve({
        name: file.name || 'image.png',
        mime_type: file.type || 'image/png',
        data: result.slice(comma + 1),
        preview: result,
      })
    }
    reader.readAsDataURL(file)
  })
}

async function addImageFiles(files: FileList | File[]) {
  const list = Array.from(files)
  if (!list.length) return
  error.value = ''
  for (const file of list) {
    if (pendingImages.value.length >= maxImages) {
      error.value = msg('ai.imageLimitExceeded')
      break
    }
    if (!allowedImageTypes.has(file.type)) {
      error.value = msg('ai.imageTypeUnsupported')
      continue
    }
    if (file.size > maxImageBytes) {
      error.value = msg('ai.imageTooLarge')
      continue
    }
    try {
      const loaded = await readImageFile(file)
      pendingImages.value = [
        ...pendingImages.value,
        { id: `${Date.now()}-${Math.random().toString(16).slice(2, 6)}`, ...loaded },
      ]
    } catch (e) {
      error.value = e instanceof Error ? e.message : msg('ai.imageReadFailed')
    }
  }
}

function onImagePicked(event: Event) {
  const target = event.target as HTMLInputElement
  if (target.files?.length) void addImageFiles(target.files)
  target.value = ''
}

function onInputPaste(event: ClipboardEvent) {
  const items = event.clipboardData?.items
  if (!items) return
  const files: File[] = []
  for (const item of Array.from(items)) {
    if (item.kind === 'file' && item.type.startsWith('image/')) {
      const f = item.getAsFile()
      if (f) files.push(f)
    }
  }
  if (files.length) {
    event.preventDefault()
    void addImageFiles(files)
  }
}

function removePendingImage(id: string) {
  pendingImages.value = pendingImages.value.filter(img => img.id !== id)
}

function imageDataURL(img: AIImage) {
  return `data:${img.mime_type};base64,${img.data}`
}

async function send(overridePrompt?: string) {
  const text = (overridePrompt !== undefined ? overridePrompt : input.value).trim()
  const imagesToSend = overridePrompt === undefined ? pendingImages.value.map(({ name, mime_type, data }) => ({ name, mime_type, data })) : []
  if ((!text && !imagesToSend.length) || sending.value) return
  if (!models.value.length) {
    error.value = msg('ai.noGlobalModel')
    return
  }
  error.value = ''
  sending.value = true
  try {
    if (!activeSessionId.value) {
      await createSessionInternal()
    }
    if (!activeSessionId.value) return
    morePromptsOpen.value = false
    if (overridePrompt === undefined) {
      input.value = ''
      pendingImages.value = []
    }

    const controller = new AbortController()
    activeAbort = controller
    const tempUserId = `pending-user-${Date.now()}`
    let committedUserId = ''
    const tempUserMsg: AIMessage = {
      id: tempUserId,
      session_id: activeSessionId.value,
      role: 'user',
      content: text,
      images: imagesToSend.length ? imagesToSend : undefined,
      created_at: new Date().toISOString(),
    }
    messages.value = [...messages.value, tempUserMsg]
    streamingMsg.value = {
      id: `streaming-${Date.now()}`,
      session_id: activeSessionId.value,
      role: 'assistant',
      content: '',
      model_label: activeModel.value?.name || 'AI',
      thinking: thinkingSupported.value ? thinking.value : 'off',
      tools: [],
      blocks: [],
      created_at: new Date().toISOString(),
    }
    await scrollToBottom(true)

    const streamHandlers = {
      onUser(data: { session: AISession; user_message: AIMessage }) {
        committedUserId = data.user_message.id
        sessions.value = [data.session, ...sessions.value.filter(s => s.id !== data.session.id)]
        messages.value = messages.value.map(m => (m.id === tempUserId ? data.user_message : m))
        emit('sessionUpdated', data.session)
        void scrollToBottom()
      },
      onTool(trace: AIToolTrace) {
        if (!streamingMsg.value) return
        streamingMsg.value = {
          ...streamingMsg.value,
          tools: [...(streamingMsg.value.tools || []), trace],
          blocks: [...(streamingMsg.value.blocks || []), { type: 'tool', tool: trace }],
        }
        if ((effectiveScope.value === 'system' || effectiveScope.value === 'apikey') && trace.write) emit('systemChanged')
        void scrollToBottom()
      },
      onThinking(delta: string) {
        if (!streamingMsg.value) return
        const prevBlocks = streamingMsg.value.blocks ? [...streamingMsg.value.blocks] : []
        const last = prevBlocks[prevBlocks.length - 1]
        if (last && last.type === 'thinking') {
          prevBlocks[prevBlocks.length - 1] = { type: 'thinking', text: (last.text || '') + delta }
        } else {
          prevBlocks.push({ type: 'thinking', text: delta })
        }
        streamingMsg.value = {
          ...streamingMsg.value,
          blocks: prevBlocks,
        }
        void scrollToBottom()
      },
      onDelta(delta: string) {
        if (!streamingMsg.value) return
        const prevBlocks = streamingMsg.value.blocks ? [...streamingMsg.value.blocks] : []
        const last = prevBlocks[prevBlocks.length - 1]
        if (last && last.type === 'text') {
          prevBlocks[prevBlocks.length - 1] = { type: 'text', text: (last.text || '') + delta }
        } else {
          prevBlocks.push({ type: 'text', text: delta })
        }
        streamingMsg.value = {
          ...streamingMsg.value,
          content: streamingMsg.value.content + delta,
          blocks: prevBlocks,
        }
        void scrollToBottom()
      },
      onDone(res: { session: AISession; user_message: AIMessage; assistant_msg: AIMessage; engine: string }) {
        sessions.value = [res.session, ...sessions.value.filter(s => s.id !== res.session.id)]
        const withoutTemp = messages.value.filter(m => m.id !== tempUserId && m.id !== committedUserId && m.id !== res.user_message.id)
        messages.value = [...withoutTemp, res.user_message, res.assistant_msg]
        streamingMsg.value = null
        emit('sessionUpdated', res.session)
        if ((effectiveScope.value === 'system' || effectiveScope.value === 'apikey') && res.assistant_msg.tools?.some(t => t.write)) {
          emit('systemChanged')
        }
        void scrollToBottom()
      },
    }
    const payload = {
      content: text,
      images: imagesToSend.length ? imagesToSend : undefined,
      model_id: selectedModelId.value || models.value[0]?.id,
      thinking: thinkingSupported.value ? thinking.value : 'off',
      mode: mode.value,
      genui: genui.value,
    }
    if (useUnifiedApi.value) {
      await sendUnifiedAIMessageStream(activeSessionId.value, payload, streamHandlers, controller.signal)
    } else {
      await sendAIMessageStream(props.target!.id, activeSessionId.value, payload, streamHandlers, buildQuery(), controller.signal)
    }
  } catch (e) {
    const aborted = e instanceof DOMException ? e.name === 'AbortError' : (e instanceof Error && e.name === 'AbortError')
    if (aborted) {
      const partial = streamingMsg.value
      if (partial && (partial.blocks?.length || partial.content.trim())) {
        const stoppedNote = t('ai.stoppedNote')
        const blocks = [...(partial.blocks || []), { type: 'text' as const, text: `*${stoppedNote}*` }]
        messages.value = [
          ...messages.value,
          {
            ...partial,
            id: `stopped-${Date.now()}`,
            content: partial.content ? `${partial.content}\n\n*${stoppedNote}*` : `*${stoppedNote}*`,
            blocks,
          },
        ]
      }
      streamingMsg.value = null
    } else {
      streamingMsg.value = null
      error.value = e instanceof Error ? e.message : msg('ai.sendFailed')
    }
  } finally {
    activeAbort = null
    streamingMsg.value = null
    sending.value = false
  }
}

async function handleApproval(messageId: string, decision: 'approve' | 'reject') {
  if (!activeSessionId.value || decidingId.value) return
  decidingId.value = messageId
  error.value = ''
  try {
    const res = useUnifiedApi.value
      ? await decideUnifiedAIApproval(activeSessionId.value, messageId, decision)
      : await decideAIApproval(props.target!.id, activeSessionId.value, messageId, decision, buildQuery())
    messages.value = messages.value.map(m => (m.id === messageId ? { ...m, approval: res.approval } : m))
    if (res.followup) {
      messages.value = [...messages.value, res.followup]
    }
    if ((effectiveScope.value === 'system' || effectiveScope.value === 'apikey') && decision === 'approve') {
      emit('systemChanged')
    }
    await scrollToBottom()
  } catch (e) {
    error.value = e instanceof Error ? e.message : msg('ai.approvalFailed')
  } finally {
    decidingId.value = ''
  }
}

function toggleTool(key: string) {
  openTools.value = { ...openTools.value, [key]: !openTools.value[key] }
}

const activeSession = computed(() => sessions.value.find(s => s.id === activeSessionId.value) || null)
const tokensPopoverOpen = ref(false)
const tokensPopoverStyle = ref<Record<string, string>>({})
const composerBoxEl = ref<HTMLElement>()
const activeContextTokens = computed(() => {
  const s = activeSession.value
  if (!s) return 0
  const ctx = Math.max(0, Math.round(Number(s.context_tokens) || 0))
  if (ctx > 0) return ctx
  return Math.max(0, Math.round(Number(s.total_tokens) || 0))
})
const activeContextLimit = computed(() => 400_000)
const activeContextRemaining = computed(() => Math.max(0, activeContextLimit.value - activeContextTokens.value))
const activeContextPct = computed(() => {
  const limit = activeContextLimit.value
  if (!limit) return 0
  return Math.min(100, Math.round((activeContextTokens.value / limit) * 100))
})
function formatTokensK(n?: number) {
  const value = Math.max(0, Math.round(Number(n) || 0))
  if (value === 0) return '0k'
  const k = Math.max(0.1, value / 1000)
  return `${k.toFixed(1).replace(/\.0$/, '')}k`
}
const sessionTokensTitle = computed(() => {
  const s = activeSession.value
  const ctx = `${formatTokensK(activeContextTokens.value)} / ${formatTokensK(activeContextLimit.value)}`
  const total = formatTokensK(s?.total_tokens)
  const input = formatTokensK(s?.input_tokens)
  const output = formatTokensK(s?.output_tokens)
  return t('ai.sessionTokensTooltip', [ctx, total, input, output])
})
function toggleTokensPopover(event: MouseEvent) {
  if (tokensPopoverOpen.value) {
    tokensPopoverOpen.value = false
    return
  }
  const anchor = composerBoxEl.value || (event.currentTarget as HTMLElement | null)
  if (anchor) {
    const rect = anchor.getBoundingClientRect()
    const bottom = Math.max(12, window.innerHeight - rect.top + 8)
    const right = Math.max(12, window.innerWidth - rect.right)
    tokensPopoverStyle.value = { bottom: `${Math.round(bottom)}px`, right: `${Math.round(right)}px` }
  }
  tokensPopoverOpen.value = true
}
function onGlobalTokensPopoverClick(event: MouseEvent) {
  if (!tokensPopoverOpen.value) return
  const el = event.target as HTMLElement | null
  if (el?.closest('.ai-tokens-wrap')) return
  tokensPopoverOpen.value = false
}
function onGlobalTokensPopoverKey(event: KeyboardEvent) {
  if (event.key === 'Escape' && tokensPopoverOpen.value) tokensPopoverOpen.value = false
}

function onInputKeydown(event: KeyboardEvent) {
  if (event.key === 'Enter' && !event.shiftKey && !event.isComposing) {
    event.preventDefault()
    void send()
  }
}

async function submitPrompt(prompt: string) {
  if (!sessions.value.length && !models.value.length) {
    await loadWorkspace()
  }
  await send(prompt)
}

watch(() => [props.target?.id, props.apiKeyId, props.externalSessionId, props.scope] as const, () => {
  activeAbort?.abort()
  pendingImages.value = []
  morePromptsOpen.value = false
  tokensPopoverOpen.value = false
  composerHeight.value = readComposerHeight(composerStorageId.value)
  void loadWorkspace()
})

watch(() => props.active, (isActive) => {
  if (isActive) {
    void refreshModels()
    void nextTick(() => {
      const el = streamEl.value
      if (!el) return
      el.scrollTop = stickToBottom.value ? el.scrollHeight : savedScrollTop
      updateScrollState()
    })
  } else {
    if (streamEl.value && streamEl.value.clientHeight > 0) {
      savedScrollTop = streamEl.value.scrollTop
    }
    tokensPopoverOpen.value = false
  }
})

onMounted(() => {
  composerHeight.value = readComposerHeight(composerStorageId.value)
  window.addEventListener('click', onGlobalTokensPopoverClick)
  window.addEventListener('keydown', onGlobalTokensPopoverKey)
  void loadWorkspace()
})

onBeforeUnmount(() => {
  stopComposerDrag?.()
  window.removeEventListener('click', onGlobalTokensPopoverClick)
  window.removeEventListener('keydown', onGlobalTokensPopoverKey)
  activeAbort?.abort()
})

defineExpose({ submitPrompt, refreshModels })
</script>

<template>
  <section class="machine-ai-panel" :aria-label="t('ai.panelLabel')">
    <div v-if="!isExternal" class="ai-session-bar">
      <select
        v-model="activeSessionId"
        class="ai-select ai-session-select"
        :aria-label="t('ai.selectSession')"
        :disabled="loading || sending || !sessions.length"
        @change="loadMessages(activeSessionId)"
      >
        <option v-if="!sessions.length" value="">{{ t('ai.emptySessionOption') }}</option>
        <option v-for="s in sessions" :key="s.id" :value="s.id">{{ display(s.title) }}</option>
      </select>
      <button type="button" class="ai-icon-btn" :title="t('ai.newSession')" :disabled="sending" @click="createNewSession">＋</button>
      <button
        v-if="activeSessionId"
        type="button"
        class="ai-icon-btn"
        :title="t('ai.deleteSession')"
        :aria-label="t('ai.deleteSession')"
        :disabled="sending"
        @click="removeCurrentSession"
      >×</button>
    </div>

    <div class="ai-stream-wrap">
      <div ref="streamEl" class="ai-chat-stream" @scroll="updateScrollState">
        <div v-if="!models.length" class="ai-empty-state">
        <p>{{ t('ai.noGlobalModel') }}</p>
        <small>{{ display(canManage ? t('ai.noGlobalModelAdminHint') : t('ai.noGlobalModelUserHint')) }}</small>
      </div>
      <div v-else-if="!messages.length && !loading" class="ai-empty-state">
        <p>{{ display(effectiveScope === 'system' ? t('ai.systemWelcomeMessage') : effectiveScope === 'apikey' ? t('apiKeys.aiWelcome', [apiKeyName || activeSession?.target_name || '']) : t('ai.welcomeMessage', [target?.name || activeSession?.target_name || ''])) }}</p>
        <small>{{ display(effectiveScope === 'system' ? t('ai.systemWelcomeSub') : effectiveScope === 'apikey' ? t('apiKeys.aiWelcomeSub') : t('ai.welcomeSub')) }}</small>
      </div>

      <article v-for="m in messages" :key="m.id" class="ai-msg" :class="m.role === 'user' ? 'ai-msg-user' : 'ai-msg-assistant'">
        <div v-if="m.role === 'assistant'" class="ai-msg-meta">
          <span>✦ {{ display(messageMeta(m)) }}</span>
          <span>{{ display(formatTime(m.created_at)) }}</span>
        </div>

        <div class="ai-msg-bubble">
          <div v-if="m.images?.length" class="ai-msg-images">
            <a
              v-for="(img, idx) in m.images"
              :key="idx"
              :href="imageDataURL(img)"
              target="_blank"
              rel="noopener"
              class="ai-msg-img-link"
              :title="display(img.name || t('ai.imageAlt'))"
            >
              <img :src="imageDataURL(img)" :alt="display(img.name || t('ai.imageAlt'))" />
            </a>
          </div>
          <template v-if="m.role === 'assistant'">
            <div class="ai-blocks">
              <template v-for="(block, bIdx) in displayBlocks(m)" :key="bIdx">
                <div v-if="block.type === 'tool-group'" class="ai-tool-group" :class="{ open: !!openToolGroups[`${m.id}:${bIdx}`] }">
                  <button
                    type="button"
                    class="ai-tool-group-head"
                    :aria-expanded="!!openToolGroups[`${m.id}:${bIdx}`]"
                    @click="toggleToolGroup(`${m.id}:${bIdx}`)"
                  >
                    <span class="ai-tool-group-chevron" aria-hidden="true">{{ openToolGroups[`${m.id}:${bIdx}`] ? '▾' : '▸' }}</span>
                    <span class="ai-tool-group-label">{{
                      display(
                        block.thinkingCount > 0
                          ? t('ai.toolGroupWithThinking', [block.tools.length])
                          : t('ai.toolGroupSummary', [block.tools.length]),
                      )
                    }}</span>
                    <span class="ai-pill" :class="toolGroupHasError(block.tools) ? 'danger' : 'ok'">
                      {{ display(openToolGroups[`${m.id}:${bIdx}`] ? t('ai.collapseTools') : t('ai.expandTools')) }}
                    </span>
                  </button>
                  <div v-if="openToolGroups[`${m.id}:${bIdx}`]" class="ai-tool-group-body">
                    <template v-for="(item, tIdx) in block.items" :key="tIdx">
                      <details v-if="item.kind === 'thinking'" class="ai-thinking-block in-group">
                        <summary class="ai-thinking-summary">
                          <span class="ai-thinking-label">{{ t('ai.thinkingBlockTitle') }}</span>
                          <span class="ai-thinking-chars">{{ display(t('ai.thinkingBlockChars', [item.text.length])) }}</span>
                        </summary>
                        <pre class="ai-thinking-body">{{ display(item.text) }}</pre>
                      </details>
                      <div v-else class="ai-tool-card">
                        <button
                          type="button"
                          class="ai-tool-head"
                          :aria-expanded="!!openTools[`${m.id}:${bIdx}:${tIdx}`]"
                          @click="toggleTool(`${m.id}:${bIdx}:${tIdx}`)"
                        >
                          <span class="ai-tool-cmd">{{ display(item.tool.name) }} · {{ display(item.tool.command) }}</span>
                          <span class="ai-pill" :class="item.tool.write ? 'danger' : item.tool.redacted ? 'accent' : 'ok'">{{ display(item.tool.status) }}</span>
                        </button>
                        <pre v-if="openTools[`${m.id}:${bIdx}:${tIdx}`]" class="ai-tool-out">{{ display(item.tool.output) }}</pre>
                        <img
                          v-if="item.tool.image?.data"
                          class="ai-tool-screenshot"
                          :src="`data:${item.tool.image.mime_type || 'image/jpeg'};base64,${item.tool.image.data}`"
                          :alt="display(item.tool.image.name || 'desktop screenshot')"
                        />
                      </div>
                    </template>
                  </div>
                </div>
                <div v-else-if="block.type === 'tool'" class="ai-tool-card">
                  <button
                    type="button"
                    class="ai-tool-head"
                    :aria-expanded="!!openTools[`${m.id}:${bIdx}`]"
                    @click="toggleTool(`${m.id}:${bIdx}`)"
                  >
                    <span class="ai-tool-head-main">
                      <span class="ai-tool-group-chevron" aria-hidden="true">{{ openTools[`${m.id}:${bIdx}`] ? '▾' : '▸' }}</span>
                      <span class="ai-tool-cmd">{{ display(block.tool.name) }}</span>
                    </span>
                    <span class="ai-pill" :class="block.tool.write ? 'danger' : block.tool.redacted ? 'accent' : 'ok'">{{ display(block.tool.status) }}</span>
                  </button>
                  <div v-if="openTools[`${m.id}:${bIdx}`]" class="ai-tool-detail">
                    <div class="ai-tool-cmd-full">$ {{ display(block.tool.command) }}</div>
                    <pre class="ai-tool-out">{{ display(block.tool.output) }}</pre>
                    <img
                      v-if="block.tool.image?.data"
                      class="ai-tool-screenshot"
                      :src="`data:${block.tool.image.mime_type || 'image/jpeg'};base64,${block.tool.image.data}`"
                      :alt="display(block.tool.image.name || 'desktop screenshot')"
                    />
                  </div>
                </div>
                <details v-else-if="block.type === 'thinking' && block.text" class="ai-thinking-block">
                  <summary class="ai-thinking-summary">
                    <span class="ai-thinking-label">{{ t('ai.thinkingBlockTitle') }}</span>
                    <span class="ai-thinking-chars">{{ display(t('ai.thinkingBlockChars', [block.text.length])) }}</span>
                  </summary>
                  <pre class="ai-thinking-body">{{ display(block.text) }}</pre>
                </details>
                <AIMessageText
                  v-else-if="block.type === 'text' && block.text"
                  :text="block.text"
                  :message-id="m.id"
                  :block-index="bIdx"
                  :streaming="false"
                  :disabled="sending"
                  @send="send($event)"
                  @fill-terminal="emit('fillTerminal', $event)"
                  @open-terminal="openTargetTerminal($event)"
                />
              </template>
            </div>
          </template>
          <div v-else class="ai-msg-text">{{ display(m.content) }}</div>

          <div v-if="m.approval" class="ai-approval-card" :class="m.approval.state">
            <div class="ai-approval-head">
              <strong>{{ display(m.approval.title) }}</strong>
              <span v-if="m.approval.target_id && m.approval.target_id !== props.target?.id" class="ai-pill neutral">
                {{ display(m.approval.target_name || m.approval.target_id) }}
              </span>
              <span class="ai-pill" :class="m.approval.state === 'approved' ? 'ok' : m.approval.state === 'rejected' ? 'neutral' : 'warn'">
                {{
                  display(
                    m.approval.state === 'approved'
                      ? t('ai.approvalApproved')
                      : m.approval.state === 'rejected'
                        ? t('ai.approvalRejected')
                        : m.approval.kind === 'readonly'
                          ? t('ai.approvalPendingRead')
                          : t('ai.approvalPendingWrite'),
                  )
                }}
              </span>
            </div>
            <p v-if="m.approval.impact" class="ai-approval-impact">{{ display(m.approval.impact) }}</p>
            <pre class="ai-approval-cmd">{{ display(m.approval.command) }}</pre>
            <div v-if="m.approval.state === 'pending'" class="ai-approval-actions">
              <button
                type="button"
                class="primary"
                :disabled="decidingId === m.id"
                @click="handleApproval(m.id, 'approve')"
              >{{ display(decidingId === m.id ? t('ai.executing') : t('ai.approveRun')) }}</button>
              <button
                v-if="effectiveScope !== 'system' && target && (!m.approval.target_id || m.approval.target_id === target.id)"
                type="button"
                :disabled="decidingId === m.id"
                @click="emit('fillTerminal', m.approval.command)"
              >{{ t('ai.fillTerminal') }}</button>
              <button
                type="button"
                :disabled="decidingId === m.id"
                @click="handleApproval(m.id, 'reject')"
              >{{ t('ai.rejectAction') }}</button>
            </div>
          </div>
        </div>
      </article>

      <article v-if="streamingMsg" class="ai-msg ai-msg-assistant ai-msg-streaming">
        <div class="ai-msg-meta">
          <span>✦ {{ display(messageMeta(streamingMsg)) }}</span>
          <span v-if="streamingBlocks.length">{{ t('ai.analyzing') }}</span>
        </div>
        <div class="ai-msg-bubble">
          <div v-if="streamingBlocks.length" class="ai-blocks">
            <template v-for="(block, bIdx) in streamingBlocks" :key="bIdx">
              <div v-if="block.type === 'tool-group'" class="ai-tool-group" :class="{ open: !!openToolGroups[`${streamingMsg.id}:${bIdx}`] }">
                <button
                  type="button"
                  class="ai-tool-group-head"
                  :aria-expanded="!!openToolGroups[`${streamingMsg.id}:${bIdx}`]"
                  @click="toggleToolGroup(`${streamingMsg.id}:${bIdx}`)"
                >
                  <span class="ai-tool-group-chevron" aria-hidden="true">{{ openToolGroups[`${streamingMsg.id}:${bIdx}`] ? '▾' : '▸' }}</span>
                  <span class="ai-tool-group-label">{{
                    display(
                      block.thinkingCount > 0
                        ? t('ai.toolGroupWithThinking', [block.tools.length])
                        : t('ai.toolGroupSummary', [block.tools.length]),
                    )
                  }}</span>
                  <span class="ai-pill" :class="toolGroupHasError(block.tools) ? 'danger' : 'ok'">
                    {{ display(openToolGroups[`${streamingMsg.id}:${bIdx}`] ? t('ai.collapseTools') : t('ai.expandTools')) }}
                  </span>
                </button>
                <div v-if="openToolGroups[`${streamingMsg.id}:${bIdx}`]" class="ai-tool-group-body">
                  <template v-for="(item, tIdx) in block.items" :key="tIdx">
                    <details v-if="item.kind === 'thinking'" class="ai-thinking-block in-group is-live">
                      <summary class="ai-thinking-summary">
                        <span class="ai-thinking-label">{{ t('ai.thinkingBlockTitle') }}</span>
                        <span class="ai-thinking-chars">{{ display(t('ai.thinkingBlockChars', [item.text.length])) }}</span>
                      </summary>
                      <pre class="ai-thinking-body">{{ display(item.text) }}</pre>
                    </details>
                    <div v-else class="ai-tool-card">
                      <button
                        type="button"
                        class="ai-tool-head"
                        :aria-expanded="!!openTools[`${streamingMsg.id}:${bIdx}:${tIdx}`]"
                        @click="toggleTool(`${streamingMsg.id}:${bIdx}:${tIdx}`)"
                      >
                        <span class="ai-tool-cmd">{{ display(item.tool.name) }} · {{ display(item.tool.command) }}</span>
                        <span class="ai-pill" :class="item.tool.write ? 'danger' : item.tool.redacted ? 'accent' : 'ok'">{{ display(item.tool.status) }}</span>
                      </button>
                      <pre v-if="openTools[`${streamingMsg.id}:${bIdx}:${tIdx}`]" class="ai-tool-out">{{ display(item.tool.output) }}</pre>
                      <img
                        v-if="item.tool.image?.data"
                        class="ai-tool-screenshot"
                        :src="`data:${item.tool.image.mime_type || 'image/jpeg'};base64,${item.tool.image.data}`"
                        :alt="display(item.tool.image.name || 'desktop screenshot')"
                      />
                    </div>
                  </template>
                </div>
              </div>
              <div v-else-if="block.type === 'tool'" class="ai-tool-card">
                <button
                  type="button"
                  class="ai-tool-head"
                  :aria-expanded="!!openTools[`${streamingMsg.id}:${bIdx}`]"
                  @click="toggleTool(`${streamingMsg.id}:${bIdx}`)"
                >
                  <span class="ai-tool-head-main">
                    <span class="ai-tool-group-chevron" aria-hidden="true">{{ openTools[`${streamingMsg.id}:${bIdx}`] ? '▾' : '▸' }}</span>
                    <span class="ai-tool-cmd">{{ display(block.tool.name) }}</span>
                  </span>
                  <span class="ai-pill" :class="block.tool.write ? 'danger' : block.tool.redacted ? 'accent' : 'ok'">{{ display(block.tool.status) }}</span>
                </button>
                <div v-if="openTools[`${streamingMsg.id}:${bIdx}`]" class="ai-tool-detail">
                  <div class="ai-tool-cmd-full">$ {{ display(block.tool.command) }}</div>
                  <pre class="ai-tool-out">{{ display(block.tool.output) }}</pre>
                </div>
              </div>
              <details v-else-if="block.type === 'thinking' && block.text" class="ai-thinking-block is-live">
                <summary class="ai-thinking-summary">
                  <span class="ai-thinking-label">{{ t('ai.thinkingBlockStreaming') }}</span>
                  <span class="ai-thinking-chars">{{ display(t('ai.thinkingBlockChars', [block.text.length])) }}</span>
                </summary>
                <pre class="ai-thinking-body">{{ display(block.text) }}</pre>
              </details>
              <AIMessageText
                v-else-if="block.type === 'text' && block.text"
                :text="block.text"
                :message-id="streamingMsg.id"
                :block-index="bIdx"
                :streaming="true"
                :disabled="true"
                @send="send($event)"
                @fill-terminal="emit('fillTerminal', $event)"
                @open-terminal="openTargetTerminal($event)"
              />
            </template>
          </div>
          <div v-else class="ai-thinking-inline">{{ t('ai.analyzing') }}</div>
        </div>
      </article>
      <div v-else-if="sending" class="ai-thinking-indicator">{{ t('ai.analyzing') }}</div>
      </div>
      <button
        v-if="showScrollBottomBtn"
        type="button"
        class="ai-scroll-bottom-btn"
        :title="t('ai.scrollToBottom')"
        :aria-label="t('ai.scrollToBottom')"
        @click="jumpToBottom"
      >
        <svg width="16" height="16" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
          <path d="M8 3v9.5" />
          <path d="M4.2 8.8 8 12.6l3.8-3.8" />
        </svg>
      </button>
    </div>

    <p v-if="error" class="ai-error" role="alert">{{ display(error) }}</p>

    <div
      class="ai-composer-resize-handle"
      role="separator"
      tabindex="0"
      aria-orientation="horizontal"
      :aria-label="t('ai.resizeComposer')"
      :aria-valuenow="composerHeight"
      :aria-valuemin="COMPOSER_MIN_HEIGHT"
      :aria-valuemax="composerMaxHeight"
      @pointerdown.prevent="dragComposerHeight"
      @keydown.up.prevent="setComposerHeight(composerHeight + 20)"
      @keydown.down.prevent="setComposerHeight(composerHeight - 20)"
    />

    <div class="ai-composer">
      <div v-if="orderedAIShortcuts.length || mode === 'full'" class="ai-composer-top">
        <span v-if="mode === 'full'" class="ai-pill danger">{{ t('ai.fullModeBanner') }}</span>
        <div v-if="orderedAIShortcuts.length" class="ai-quick-prompts" :aria-label="t('shortcut.kindAI')">
          <button
            v-for="item in visibleAIShortcuts"
            :key="item.id"
            type="button"
            class="ai-quick-chip is-prompt"
            :title="display(item.command)"
            :disabled="sending"
            @click="triggerShortcut(item)"
          >✦ {{ display(item.name) }}</button>
          <div v-if="overflowAIShortcuts.length" class="ai-more-wrap">
            <button
              type="button"
              class="ai-quick-chip ai-more-trigger"
              :aria-expanded="morePromptsOpen"
              :disabled="sending"
              @click="morePromptsOpen = !morePromptsOpen"
            >{{ t('ai.morePrompts') }} ({{ display(overflowAIShortcuts.length) }}) ▾</button>
            <div v-if="morePromptsOpen" class="ai-more-menu" role="menu">
              <button
                v-for="item in overflowAIShortcuts"
                :key="item.id"
                type="button"
                role="menuitem"
                class="ai-more-item"
                :title="display(item.command)"
                :disabled="sending"
                @click="triggerShortcut(item)"
              >
                <span>✦ {{ display(item.name) }}</span>
                <small v-if="item.category">{{ display(item.category) }}</small>
              </button>
            </div>
          </div>
        </div>
      </div>
      <div ref="composerBoxEl" class="ai-composer-box">
        <div v-if="pendingImages.length" class="ai-pending-images">
          <div v-for="img in pendingImages" :key="img.id" class="ai-pending-thumb">
            <img :src="img.preview" :alt="display(img.name || t('ai.imageAlt'))" />
            <button type="button" class="ai-thumb-remove" :aria-label="t('ai.removeImage')" @click="removePendingImage(img.id)">×</button>
          </div>
        </div>
        <div class="ai-composer-main">
          <textarea
            ref="inputEl"
            v-model="input"
            class="ai-composer-input"
            :style="{ height: `${composerHeight}px` }"
            :aria-label="t('ai.inputLabel')"
            :placeholder="t('ai.inputPlaceholder')"
            rows="2"
            @keydown="onInputKeydown"
            @paste="onInputPaste"
          />
          <button
            v-if="sending"
            type="button"
            class="ai-send-btn ai-stop-btn"
            :title="t('ai.stopHint')"
            @click="stopGeneration"
          >■ {{ t('ai.stop') }}</button>
          <button
            v-else
            type="button"
            class="ai-send-btn primary"
            :disabled="(!input.trim() && !pendingImages.length) || !models.length"
            @click="send()"
          >{{ t('ai.send') }}</button>
        </div>
        <div class="ai-composer-foot">
          <div class="ai-composer-controls">
            <select
              v-model="selectedModelId"
              class="ai-ghost-select ai-model-select"
              :aria-label="t('ai.selectModel')"
              :disabled="!models.length || sending"
              @change="persistSessionPrefs"
            >
              <option v-if="!models.length" value="">{{ t('ai.noModelsShort') }}</option>
              <option v-for="m in models" :key="m.id" :value="m.id">{{ display(m.name) }}</option>
            </select>
            <select
              v-model="thinking"
              class="ai-ghost-select"
              :aria-label="t('ai.selectThinking')"
              :disabled="!thinkingSupported || sending"
              @change="persistSessionPrefs"
            >
              <option value="off">{{ t('ai.thinkingOffOption') }}</option>
              <option value="low">{{ t('ai.thinkingLowOption') }}</option>
              <option value="medium">{{ t('ai.thinkingMediumOption') }}</option>
              <option value="high">{{ t('ai.thinkingHighOption') }}</option>
            </select>
            <select
              v-model="mode"
              class="ai-ghost-select"
              :class="{ 'is-full': mode === 'full' }"
              :aria-label="t('ai.selectMode')"
              :disabled="sending"
              @change="persistSessionPrefs"
            >
              <option value="chat">{{ t('ai.modeChat') }}</option>
              <option value="readonly">{{ t('ai.modeReadonly') }}</option>
              <option value="ask">{{ t('ai.modeAsk') }}</option>
              <option value="full">{{ t('ai.modeFull') }}</option>
            </select>
            <button
              type="button"
              class="ai-genui-toggle"
              :aria-pressed="genui"
              :title="display(genui ? t('ai.genuiToggleHintOn') : t('ai.genuiToggleHintOff'))"
              :disabled="sending"
              @click="toggleGenUI"
            >✦ {{ t('ai.genuiToggleBtn') }}</button>
          </div>
          <div class="ai-composer-foot-actions">
            <input
              ref="imageInputEl"
              type="file"
              accept="image/png,image/jpeg,image/webp,image/gif"
              multiple
              class="ai-hidden-file"
              :aria-label="t('ai.uploadImageInput')"
              @change="onImagePicked"
            />
            <button type="button" class="ai-attach-btn" :title="t('ai.attachImageHint')" :disabled="sending || pendingImages.length >= 4" @click="imageInputEl?.click()">
              {{ t('ai.attachImageBtn') }}
            </button>
            <div v-if="activeSession" class="ai-tokens-wrap">
              <button
                type="button"
                class="ai-context-tokens-btn"
                :aria-expanded="tokensPopoverOpen"
                :title="display(sessionTokensTitle)"
                @click.stop="toggleTokensPopover($event)"
              >{{ display(formatTokensK(activeContextTokens)) }} / {{ display(formatTokensK(activeContextLimit)) }}</button>
              <div v-if="tokensPopoverOpen" class="ai-tokens-popover" :style="tokensPopoverStyle" role="dialog" :aria-label="t('ai.contextTokensTitle')" @click.stop>
                <div class="ai-tokens-popover-title">
                  <span>{{ t('ai.contextTokensTitle') }}</span>
                  <span class="ai-tokens-pct">{{ display(activeContextPct) }}%</span>
                </div>
                <div class="ai-tokens-bar" aria-hidden="true">
                  <div class="ai-tokens-bar-fill" :class="{ warn: activeContextPct >= 70, bad: activeContextPct >= 90 }" :style="{ width: `${activeContextPct}%` }" />
                </div>
                <div class="ai-tokens-row">
                  <span>{{ t('ai.contextTokensCurrent') }}</span>
                  <strong>{{ display(formatTokensK(activeContextTokens)) }} / {{ display(formatTokensK(activeContextLimit)) }}</strong>
                </div>
                <div class="ai-tokens-row">
                  <span>{{ t('ai.contextTokensRemaining') }}</span>
                  <strong>{{ display(formatTokensK(activeContextRemaining)) }}</strong>
                </div>
                <div class="ai-tokens-divider" />
                <div class="ai-tokens-row">
                  <span>{{ t('ai.contextTokensTotal') }}</span>
                  <span>{{ display(formatTokensK(activeSession.total_tokens)) }}</span>
                </div>
                <div class="ai-tokens-row">
                  <span>{{ t('ai.contextTokensInput') }}</span>
                  <span>{{ display(formatTokensK(activeSession.input_tokens)) }}</span>
                </div>
                <div class="ai-tokens-row">
                  <span>{{ t('ai.contextTokensOutput') }}</span>
                  <span>{{ display(formatTokensK(activeSession.output_tokens)) }}</span>
                </div>
                <div class="ai-tokens-hint">{{ t('ai.contextAutoCompactHint') }}</div>
              </div>
            </div>
          </div>
        </div>
      </div>
    </div>
  </section>
</template>
