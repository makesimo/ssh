<script setup lang="ts">
import { msg, t, display } from './i18n'
import { computed, inject, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { api, type Target } from './api'
import { machineConnectionKey } from './machine-connection'
import AIMessageText from './genui/AIMessageText.vue'
import './genui/genui.css'
import {
  createAISession,
  decideAIApproval,
  deleteAISession,
  listAIMessages,
  listAIModels,
  listAISessions,
  sendAIMessageStream,
  updateAISession,
  type AIBlock,
  type AIImage,
  type AIMessage,
  type AIMode,
  type AIModelOption,
  type AISession,
  type AIThinking,
  type AIToolTrace,
} from './ai-api'

const props = defineProps<{
  target: Target
  selection?: string
  active?: boolean
  canManage?: boolean
}>()

const emit = defineEmits<{
  fillTerminal: [command: string]
}>()

const sharedID = inject(machineConnectionKey, computed(() => ''))

const models = ref<AIModelOption[]>([])
const aiShortcuts = ref<{ id: string; name: string; command: string; category?: string }[]>([])
const sessions = ref<AISession[]>([])
const activeSessionId = ref('')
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
const decidingId = ref('')
let activeAbort: AbortController | null = null
const error = ref('')
const streamEl = ref<HTMLElement>()
const stickToBottom = ref(true)
const showScrollBottomBtn = ref(false)
const SCROLL_BOTTOM_THRESHOLD = 32

const activeModel = computed(() => models.value.find(m => m.id === selectedModelId.value) || models.value[0])
const thinkingSupported = computed(() => !!activeModel.value?.supports_thinking)
const visibleAIShortcuts = computed(() => aiShortcuts.value.slice(0, 4))
const overflowAIShortcuts = computed(() => aiShortcuts.value.slice(4))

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

type DisplayBlock =
  | { type: 'text'; text: string }
  | { type: 'tool'; tool: AIToolTrace }
  | { type: 'tool-group'; tools: AIToolTrace[] }

function displayBlocks(m: AIMessage): DisplayBlock[] {
  const raw = messageBlocks(m)
  const out: DisplayBlock[] = []
  let pendingTools: AIToolTrace[] = []
  const flushTools = () => {
    if (pendingTools.length === 1) {
      out.push({ type: 'tool', tool: pendingTools[0] })
    } else if (pendingTools.length > 1) {
      out.push({ type: 'tool-group', tools: pendingTools })
    }
    pendingTools = []
  }
  for (const b of raw) {
    if (b.type === 'tool' && b.tool) {
      pendingTools.push(b.tool)
    } else if (b.type === 'text' && b.text) {
      flushTools()
      out.push({ type: 'text', text: b.text })
    }
  }
  flushTools()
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
    const [catalog, shortcutsRes] = await Promise.all([
      listAIModels(),
      api<{ items: { id: string; name: string; command: string; category?: string }[] }>(
        `/shortcuts?applicable_to=${encodeURIComponent(props.target.id)}&kind=ai_prompt&page=1&page_size=50`,
      ).catch(() => ({ items: [] })),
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
    const res = await listAIMessages(props.target.id, sessionId)
    messages.value = res.items || []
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
  try {
    await refreshModels()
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
    await deleteAISession(props.target.id, deleting)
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
    const updated = await updateAISession(props.target.id, activeSessionId.value, {
      model_id: selectedModelId.value,
      thinking: thinkingSupported.value ? thinking.value : 'off',
      mode: mode.value,
      genui: genui.value,
    })
    sessions.value = sessions.value.map(s => (s.id === updated.id ? updated : s))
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

    await sendAIMessageStream(
      props.target.id,
      activeSessionId.value,
      {
        content: text,
        images: imagesToSend.length ? imagesToSend : undefined,
        model_id: selectedModelId.value || models.value[0]?.id,
        thinking: thinkingSupported.value ? thinking.value : 'off',
        mode: mode.value,
        genui: genui.value,
      },
      {
        onUser(data) {
          committedUserId = data.user_message.id
          sessions.value = [data.session, ...sessions.value.filter(s => s.id !== data.session.id)]
          messages.value = messages.value.map(m => (m.id === tempUserId ? data.user_message : m))
          void scrollToBottom()
        },
        onTool(trace: AIToolTrace) {
          if (!streamingMsg.value) return
          streamingMsg.value = {
            ...streamingMsg.value,
            tools: [...(streamingMsg.value.tools || []), trace],
            blocks: [...(streamingMsg.value.blocks || []), { type: 'tool', tool: trace }],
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
        onDone(res) {
          sessions.value = [res.session, ...sessions.value.filter(s => s.id !== res.session.id)]
          const withoutTemp = messages.value.filter(m => m.id !== tempUserId && m.id !== committedUserId && m.id !== res.user_message.id)
          messages.value = [...withoutTemp, res.user_message, res.assistant_msg]
          streamingMsg.value = null
          void scrollToBottom()
        },
      },
      buildQuery(),
      controller.signal,
    )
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
    const res = await decideAIApproval(props.target.id, activeSessionId.value, messageId, decision, buildQuery())
    messages.value = messages.value.map(m => (m.id === messageId ? { ...m, approval: res.approval } : m))
    if (res.followup) {
      messages.value = [...messages.value, res.followup]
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

watch(() => props.target.id, () => {
  activeAbort?.abort()
  pendingImages.value = []
  morePromptsOpen.value = false
  void loadWorkspace()
})

watch(() => props.active, (isActive) => {
  if (isActive) void refreshModels()
})

onMounted(() => {
  void loadWorkspace()
})

onBeforeUnmount(() => {
  activeAbort?.abort()
})

defineExpose({ submitPrompt, refreshModels })
</script>

<template>
  <section class="machine-ai-panel" :aria-label="t('ai.panelLabel')">
    <div class="ai-session-bar">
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
        <p>{{ display(t('ai.welcomeMessage', [target.name])) }}</p>
        <small>{{ t('ai.welcomeSub') }}</small>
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
                    <span class="ai-tool-group-label">{{ display(t('ai.toolGroupSummary', [block.tools.length])) }}</span>
                    <span class="ai-pill" :class="toolGroupHasError(block.tools) ? 'danger' : 'ok'">
                      {{ display(openToolGroups[`${m.id}:${bIdx}`] ? t('ai.collapseTools') : t('ai.expandTools')) }}
                    </span>
                  </button>
                  <div v-if="openToolGroups[`${m.id}:${bIdx}`]" class="ai-tool-group-body">
                    <div v-for="(tool, tIdx) in block.tools" :key="tIdx" class="ai-tool-card">
                      <button
                        type="button"
                        class="ai-tool-head"
                        :aria-expanded="!!openTools[`${m.id}:${bIdx}:${tIdx}`]"
                        @click="toggleTool(`${m.id}:${bIdx}:${tIdx}`)"
                      >
                        <span class="ai-tool-cmd">{{ display(tool.name) }} · {{ display(tool.command) }}</span>
                        <span class="ai-pill" :class="tool.write ? 'danger' : tool.redacted ? 'accent' : 'ok'">{{ display(tool.status) }}</span>
                      </button>
                      <pre v-if="openTools[`${m.id}:${bIdx}:${tIdx}`]" class="ai-tool-out">{{ display(tool.output) }}</pre>
                    </div>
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
                  </div>
                </div>
                <AIMessageText
                  v-else-if="block.type === 'text' && block.text"
                  :text="block.text"
                  :message-id="m.id"
                  :block-index="bIdx"
                  :streaming="false"
                  :disabled="sending"
                  @send="send($event)"
                  @fill-terminal="emit('fillTerminal', $event)"
                />
              </template>
            </div>
          </template>
          <div v-else class="ai-msg-text">{{ display(m.content) }}</div>

          <div v-if="m.approval" class="ai-approval-card" :class="m.approval.state">
            <div class="ai-approval-head">
              <strong>{{ display(m.approval.title) }}</strong>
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
          <span>{{ t('ai.analyzing') }}</span>
        </div>
        <div class="ai-msg-bubble">
          <div v-if="displayBlocks(streamingMsg).length" class="ai-blocks">
            <template v-for="(block, bIdx) in displayBlocks(streamingMsg)" :key="bIdx">
              <div v-if="block.type === 'tool-group'" class="ai-tool-group" :class="{ open: !!openToolGroups[`${streamingMsg.id}:${bIdx}`] }">
                <button
                  type="button"
                  class="ai-tool-group-head"
                  :aria-expanded="!!openToolGroups[`${streamingMsg.id}:${bIdx}`]"
                  @click="toggleToolGroup(`${streamingMsg.id}:${bIdx}`)"
                >
                  <span class="ai-tool-group-chevron" aria-hidden="true">{{ openToolGroups[`${streamingMsg.id}:${bIdx}`] ? '▾' : '▸' }}</span>
                  <span class="ai-tool-group-label">{{ display(t('ai.toolGroupSummary', [block.tools.length])) }}</span>
                  <span class="ai-pill" :class="toolGroupHasError(block.tools) ? 'danger' : 'ok'">
                    {{ display(openToolGroups[`${streamingMsg.id}:${bIdx}`] ? t('ai.collapseTools') : t('ai.expandTools')) }}
                  </span>
                </button>
                <div v-if="openToolGroups[`${streamingMsg.id}:${bIdx}`]" class="ai-tool-group-body">
                  <div v-for="(tool, tIdx) in block.tools" :key="tIdx" class="ai-tool-card">
                    <button
                      type="button"
                      class="ai-tool-head"
                      :aria-expanded="!!openTools[`${streamingMsg.id}:${bIdx}:${tIdx}`]"
                      @click="toggleTool(`${streamingMsg.id}:${bIdx}:${tIdx}`)"
                    >
                      <span class="ai-tool-cmd">{{ display(tool.name) }} · {{ display(tool.command) }}</span>
                      <span class="ai-pill" :class="tool.write ? 'danger' : tool.redacted ? 'accent' : 'ok'">{{ display(tool.status) }}</span>
                    </button>
                    <pre v-if="openTools[`${streamingMsg.id}:${bIdx}:${tIdx}`]" class="ai-tool-out">{{ display(tool.output) }}</pre>
                  </div>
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
              <AIMessageText
                v-else-if="block.type === 'text' && block.text"
                :text="block.text"
                :message-id="streamingMsg.id"
                :block-index="bIdx"
                :streaming="true"
                :disabled="true"
                @send="send($event)"
                @fill-terminal="emit('fillTerminal', $event)"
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
        <svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
          <path d="M8 3v9.5" />
          <path d="M4.2 8.8 8 12.6l3.8-3.8" />
        </svg>
      </button>
    </div>

    <p v-if="error" class="ai-error" role="alert">{{ display(error) }}</p>

    <div class="ai-composer">
      <div v-if="aiShortcuts.length || mode === 'full'" class="ai-composer-top">
        <span v-if="mode === 'full'" class="ai-pill danger">{{ t('ai.fullModeBanner') }}</span>
        <div v-if="aiShortcuts.length" class="ai-quick-prompts" :aria-label="t('shortcut.kindAI')">
          <button
            v-for="item in visibleAIShortcuts"
            :key="item.id"
            type="button"
            class="ai-quick-chip is-prompt"
            :title="display(item.command)"
            :disabled="sending"
            @click="send(item.command)"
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
                @click="send(item.command)"
              >
                <span>✦ {{ display(item.name) }}</span>
                <small v-if="item.category">{{ display(item.category) }}</small>
              </button>
            </div>
          </div>
        </div>
      </div>
      <div class="ai-composer-box">
        <div v-if="pendingImages.length" class="ai-pending-images">
          <div v-for="img in pendingImages" :key="img.id" class="ai-pending-thumb">
            <img :src="img.preview" :alt="display(img.name || t('ai.imageAlt'))" />
            <button type="button" class="ai-thumb-remove" :aria-label="t('ai.removeImage')" @click="removePendingImage(img.id)">×</button>
          </div>
        </div>
        <div class="ai-composer-main">
          <textarea
            v-model="input"
            class="ai-composer-input"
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
            :disabled="!input.trim() && !pendingImages.length"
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
          </div>
        </div>
      </div>
    </div>
  </section>
</template>
