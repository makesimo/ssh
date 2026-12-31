import { api } from './api'
import { native } from './desktop'
import { errorMessage, localizeReply } from './i18n'

export type AIProtocol = 'openai-compat' | 'anthropic-compat' | 'gemini-compat'
export type AIEngineMode = 'auto' | 'pi' | 'builtin'
export type AIMode = 'chat' | 'readonly' | 'ask' | 'full'
export type AIThinking = 'off' | 'low' | 'medium' | 'high'
export type AIScope = 'machine' | 'system' | 'apikey'
export type AIRunStatus = 'idle' | 'running' | 'waiting_approval' | 'error'

export interface AIModelView {
  id: string
  name: string
  protocol: AIProtocol
  model: string
  api_url: string
  supports_thinking: boolean
  has_api_key: boolean
  masked_api_key?: string
}

export interface AIModelInput {
  id?: string
  name: string
  protocol: AIProtocol
  model: string
  api_url: string
  supports_thinking: boolean
  api_key?: string
  clear_api_key?: boolean
}

export interface AISettingsView {
  engine_mode?: AIEngineMode
  pi_path: string
  pi_detected: boolean
  pi_version?: string
  deny_list: string[]
  models: AIModelView[]
}

export interface AIModelOption {
  id: string
  name: string
  protocol: AIProtocol
  model: string
  supports_thinking: boolean
  ready: boolean
}

export interface AIModelCatalog {
  pi_detected: boolean
  models: AIModelOption[]
}

export interface AIToolTrace {
  name: string
  command: string
  status: string
  output: string
  write?: boolean
  redacted?: boolean
  image?: AIImage
}

export interface AIBlock {
  type: 'text' | 'thinking' | 'tool'
  text?: string
  tool?: AIToolTrace
}

export interface AIApproval {
  kind: 'readonly' | 'write'
  state: 'pending' | 'approved' | 'rejected'
  title: string
  impact: string
  tool_name: string
  command: string
  target_id?: string
  target_name?: string
  output?: string
  decided_at?: string
}

export interface AISession {
  id: string
  scope?: AIScope
  target_id: string
  target_name?: string
  title: string
  model_id: string
  thinking: AIThinking
  mode: AIMode
  genui: boolean
  input_tokens?: number
  output_tokens?: number
  total_tokens?: number
  context_tokens?: number
  run_status?: AIRunStatus
  active_run_id?: string
  last_error?: string
  created_at: string
  updated_at: string
}

export interface AIImage {
  name?: string
  mime_type: string
  data: string
}

export interface AIMessage {
  id: string
  session_id: string
  role: 'user' | 'assistant'
  content: string
  images?: AIImage[]
  model_label?: string
  thinking?: string
  tools?: AIToolTrace[]
  blocks?: AIBlock[]
  approval?: AIApproval | null
  created_at: string
}

export interface AIRunSnapshot {
  run_id: string
  session_id: string
  kind: 'message' | 'approval'
  status: 'running' | 'done' | 'stopped' | 'error'
  seq: number
  model_label?: string
  thinking?: string
  content?: string
  tools?: AIToolTrace[]
  blocks?: AIBlock[]
  user_message?: AIMessage
  assistant_msg?: AIMessage
  approval?: AIApproval
  approval_message_id?: string
  session?: AISession
  engine?: string
  error?: string
  started_at: string
  updated_at: string
  finished_at?: string
}

export interface AISessionStatusEvent {
  session_id: string
  scope: AIScope
  target_id?: string
  run_status: AIRunStatus
  active_run_id?: string
  last_error?: string
  updated_at: string
}

export function getAISettings() {
  return api<AISettingsView>('/ai/settings')
}

export function saveAISettings(input: { engine_mode?: AIEngineMode; pi_path: string; deny_list: string[]; models: AIModelInput[] }) {
  return api<AISettingsView>('/ai/settings', 'PUT', input)
}

export function testAISettings(input: {
  engine_mode?: AIEngineMode
  pi_path?: string
  protocol?: AIProtocol
  model?: string
  api_url?: string
  api_key?: string
  model_id?: string
}) {
  return api<{ ok: boolean; engine: string; pi_detected: boolean; pi_version?: string }>('/ai/test', 'POST', input)
}

export function listAIModels() {
  return api<AIModelCatalog>('/ai/models')
}

export function listAISessions(targetId: string) {
  return api<{ items: AISession[] }>(`/targets/${encodeURIComponent(targetId)}/ai/sessions`)
}

export function createAISession(
  targetId: string,
  input?: Partial<Pick<AISession, 'title' | 'model_id' | 'thinking' | 'mode' | 'genui'>>,
) {
  return api<AISession>(`/targets/${encodeURIComponent(targetId)}/ai/sessions`, 'POST', input || {})
}

export function updateAISession(
  targetId: string,
  sessionId: string,
  input: Partial<Pick<AISession, 'title' | 'model_id' | 'thinking' | 'mode' | 'genui'>>,
) {
  return api<AISession>(`/targets/${encodeURIComponent(targetId)}/ai/sessions/${encodeURIComponent(sessionId)}`, 'PATCH', input)
}

export function deleteAISession(targetId: string, sessionId: string) {
  return api<{ ok: boolean }>(`/targets/${encodeURIComponent(targetId)}/ai/sessions/${encodeURIComponent(sessionId)}`, 'DELETE')
}

export function listAIMessages(targetId: string, sessionId: string) {
  return api<{ session: AISession; items: AIMessage[]; run?: AIRunSnapshot }>(
    `/targets/${encodeURIComponent(targetId)}/ai/sessions/${encodeURIComponent(sessionId)}/messages`,
  )
}

export function startAIMessageRun(
  targetId: string,
  sessionId: string,
  input: { content: string; images?: AIImage[]; model_id?: string; thinking?: AIThinking; mode?: AIMode; genui?: boolean; terminal_output?: string },
  query?: string,
) {
  const qs = query ? `async=1&${query}` : 'async=1'
  return api<{ session: AISession; user_message: AIMessage; run: AIRunSnapshot }>(
    `/targets/${encodeURIComponent(targetId)}/ai/sessions/${encodeURIComponent(sessionId)}/messages?${qs}`,
    'POST',
    input,
  )
}

export function getAIRun(targetId: string, sessionId: string) {
  return api<{ session: AISession; run?: AIRunSnapshot }>(
    `/targets/${encodeURIComponent(targetId)}/ai/sessions/${encodeURIComponent(sessionId)}/run`,
  )
}

export function stopAIRun(targetId: string, sessionId: string) {
  return api<{ ok: boolean; stopped: boolean; run?: AIRunSnapshot; session?: AISession; assistant_msg?: AIMessage }>(
    `/targets/${encodeURIComponent(targetId)}/ai/sessions/${encodeURIComponent(sessionId)}/stop`,
    'POST',
    {},
  )
}

export function decideAIApproval(
  targetId: string,
  sessionId: string,
  messageId: string,
  decision: 'approve' | 'reject',
  query?: string,
  asyncMode = false,
) {
  const parts: string[] = []
  if (asyncMode && decision === 'approve') parts.push('async=1')
  if (query) parts.push(query)
  const qs = parts.length ? `?${parts.join('&')}` : ''
  return api<{ approval?: AIApproval; followup?: AIMessage; status?: string; run?: AIRunSnapshot }>(
    `/targets/${encodeURIComponent(targetId)}/ai/sessions/${encodeURIComponent(sessionId)}/approvals/${encodeURIComponent(messageId)}${qs}`,
    'POST',
    { decision },
  )
}

export function listAllAISessions(params?: { scope?: string; target_id?: string; q?: string }) {
  const qs = new URLSearchParams()
  if (params?.scope) qs.set('scope', params.scope)
  if (params?.target_id) qs.set('target_id', params.target_id)
  if (params?.q) qs.set('q', params.q)
  const suffix = qs.toString() ? `?${qs.toString()}` : ''
  return api<{ items: AISession[] }>(`/ai/sessions${suffix}`)
}

export function createUnifiedAISession(input: {
  scope: AIScope
  target_id?: string
  title?: string
  model_id?: string
  thinking?: AIThinking
  mode?: AIMode
  genui?: boolean
}) {
  return api<AISession>('/ai/sessions', 'POST', input)
}

export function updateUnifiedAISession(
  sessionId: string,
  input: Partial<Pick<AISession, 'title' | 'model_id' | 'thinking' | 'mode' | 'genui'>>,
) {
  return api<AISession>(`/ai/sessions/${encodeURIComponent(sessionId)}`, 'PATCH', input)
}

export function deleteUnifiedAISession(sessionId: string) {
  return api<{ ok: boolean }>(`/ai/sessions/${encodeURIComponent(sessionId)}`, 'DELETE')
}

export function listUnifiedAIMessages(sessionId: string) {
  return api<{ session: AISession; items: AIMessage[]; run?: AIRunSnapshot }>(`/ai/sessions/${encodeURIComponent(sessionId)}/messages`)
}

export function startUnifiedAIMessageRun(
  sessionId: string,
  input: { content: string; images?: AIImage[]; model_id?: string; thinking?: AIThinking; mode?: AIMode; genui?: boolean },
) {
  return api<{ session: AISession; user_message: AIMessage; run: AIRunSnapshot }>(
    `/ai/sessions/${encodeURIComponent(sessionId)}/messages?async=1`,
    'POST',
    input,
  )
}

export function getUnifiedAIRun(sessionId: string) {
  return api<{ session: AISession; run?: AIRunSnapshot }>(`/ai/sessions/${encodeURIComponent(sessionId)}/run`)
}

export function stopUnifiedAIRun(sessionId: string) {
  return api<{ ok: boolean; stopped: boolean; run?: AIRunSnapshot; session?: AISession; assistant_msg?: AIMessage }>(
    `/ai/sessions/${encodeURIComponent(sessionId)}/stop`,
    'POST',
    {},
  )
}

export function decideUnifiedAIApproval(
  sessionId: string,
  messageId: string,
  decision: 'approve' | 'reject',
  asyncMode = false,
) {
  const qs = asyncMode && decision === 'approve' ? '?async=1' : ''
  return api<{ approval?: AIApproval; followup?: AIMessage; status?: string; run?: AIRunSnapshot }>(
    `/ai/sessions/${encodeURIComponent(sessionId)}/approvals/${encodeURIComponent(messageId)}${qs}`,
    'POST',
    { decision },
  )
}

export interface AIRunDonePayload {
  run_id?: string
  session?: AISession
  user_message?: AIMessage
  assistant_msg?: AIMessage
  approval?: AIApproval
  approval_id?: string
  engine?: string
}

export interface AIRunStoppedPayload {
  run_id?: string
  session?: AISession
  user_message?: AIMessage
  assistant_msg?: AIMessage
}

export interface AIRunEventHandlers {
  onSnapshot?: (snap: AIRunSnapshot) => void
  onUser?: (data: { session: AISession; user_message: AIMessage }) => void
  onTool?: (trace: AIToolTrace) => void
  onThinking?: (delta: string) => void
  onDelta?: (delta: string) => void
  onDone?: (data: AIRunDonePayload) => void
  onStopped?: (data: AIRunStoppedPayload) => void
  onError?: (error: string, session?: AISession) => void
  onIdle?: (data: { session_id: string; run_status: AIRunStatus; last_error?: string }) => void
}

function sleepAbortable(ms: number, signal?: AbortSignal): Promise<boolean> {
  if (signal?.aborted) return Promise.resolve(false)
  return new Promise(resolve => {
    const timer = window.setTimeout(() => {
      signal?.removeEventListener('abort', onAbort)
      resolve(true)
    }, ms)
    const onAbort = () => {
      window.clearTimeout(timer)
      resolve(false)
    }
    signal?.addEventListener('abort', onAbort, { once: true })
  })
}

async function pollNativeAIRun(
  opts: { unified: boolean; targetId?: string; sessionId: string; signal?: AbortSignal },
  handlers: AIRunEventHandlers,
) {
  let lastSeq = -1
  while (!opts.signal?.aborted) {
    try {
      const res = opts.unified
        ? await getUnifiedAIRun(opts.sessionId)
        : await getAIRun(opts.targetId!, opts.sessionId)
      if (opts.signal?.aborted) return
      const run = res.run
      if (!run) {
        handlers.onIdle?.({
          session_id: opts.sessionId,
          run_status: res.session.run_status || 'idle',
          last_error: res.session.last_error,
        })
        return
      }
      if (run.seq !== lastSeq) {
        lastSeq = run.seq
        handlers.onSnapshot?.(run)
      }
      if (run.status === 'done') {
        handlers.onDone?.({
          run_id: run.run_id,
          session: run.session || res.session,
          user_message: run.user_message,
          assistant_msg: run.assistant_msg,
          approval: run.approval,
          approval_id: run.approval_message_id,
          engine: run.engine,
        })
        return
      }
      if (run.status === 'stopped') {
        handlers.onStopped?.({
          run_id: run.run_id,
          session: run.session || res.session,
          user_message: run.user_message,
          assistant_msg: run.assistant_msg,
        })
        return
      }
      if (run.status === 'error') {
        handlers.onError?.(run.error || 'AI execution failed', run.session || res.session)
        return
      }
    } catch (e) {
      if (opts.signal?.aborted) return
      handlers.onError?.(e instanceof Error ? e.message : 'AI run poll failed')
      return
    }
    const ok = await sleepAbortable(350, opts.signal)
    if (!ok) return
  }
}

export async function subscribeAIRunEvents(
  opts: { unified: boolean; targetId?: string; sessionId: string; afterSeq?: number; signal?: AbortSignal },
  handlers: AIRunEventHandlers,
) {
  if (native) {
    await pollNativeAIRun(opts, handlers)
    return
  }

  let lastSeq = Math.max(0, Math.floor(opts.afterSeq || 0))
  let retryDelay = 600
  const maxRetries = 12

  for (let attempt = 0; attempt <= maxRetries; attempt++) {
    if (opts.signal?.aborted) return
    const basePath = opts.unified
      ? `/api/ai/sessions/${encodeURIComponent(opts.sessionId)}/events`
      : `/api/targets/${encodeURIComponent(opts.targetId!)}/ai/sessions/${encodeURIComponent(opts.sessionId)}/events`
    const url = lastSeq > 0 ? `${basePath}?after_seq=${lastSeq}` : basePath

    let terminal = false
    try {
      const response = await fetch(url, {
        method: 'GET',
        headers: { Accept: 'text/event-stream' },
        credentials: 'same-origin',
        signal: opts.signal,
      })
      if (!response.ok) {
        if (response.status === 423) window.dispatchEvent(new Event('credentials-locked'))
        if (response.status === 401) window.dispatchEvent(new Event('session-expired'))
        let payload: unknown = null
        try {
          payload = await response.json()
        } catch {
          payload = { error: `HTTP ${response.status}` }
        }
        handlers.onError?.(errorMessage(payload))
        return
      }
      if (!response.body) return

      retryDelay = 600
      const reader = response.body.getReader()
      const decoder = new TextDecoder()
      let buffer = ''

      const processBlock = (block: string) => {
        let eventName = 'message'
        let eventId = 0
        const dataLines: string[] = []
        for (const rawLine of block.split('\n')) {
          const line = rawLine.replace(/\r$/, '')
          if (!line || line.startsWith(':')) continue
          if (line.startsWith('id:')) {
            const parsedId = Number(line.slice(3).trim())
            if (Number.isFinite(parsedId) && parsedId > 0) eventId = parsedId
          } else if (line.startsWith('event:')) {
            eventName = line.slice(6).trim()
          } else if (line.startsWith('data:')) {
            dataLines.push(line.slice(5).trimStart())
          }
        }
        if (eventId > lastSeq) lastSeq = eventId
        if (!dataLines.length) return
        let parsed: any
        try {
          parsed = JSON.parse(dataLines.join('\n'))
        } catch {
          return
        }
        switch (eventName) {
          case 'snapshot': {
            const snap = localizeReply(parsed) as AIRunSnapshot
            if (snap.seq > lastSeq) lastSeq = snap.seq
            handlers.onSnapshot?.(snap)
            break
          }
          case 'user':
            handlers.onUser?.(localizeReply(parsed) as { session: AISession; user_message: AIMessage })
            break
          case 'tool':
            handlers.onTool?.(localizeReply(parsed) as AIToolTrace)
            break
          case 'thinking':
            if (typeof parsed?.delta === 'string' && parsed.delta) handlers.onThinking?.(parsed.delta)
            break
          case 'delta':
            if (typeof parsed?.delta === 'string' && parsed.delta) handlers.onDelta?.(parsed.delta)
            break
          case 'done':
            terminal = true
            handlers.onDone?.(localizeReply(parsed) as AIRunDonePayload)
            break
          case 'stopped':
            terminal = true
            handlers.onStopped?.(localizeReply(parsed) as AIRunStoppedPayload)
            break
          case 'error':
            terminal = true
            handlers.onError?.(
              typeof parsed?.error === 'string' && parsed.error ? parsed.error : 'AI stream error',
              parsed?.session ? (localizeReply(parsed.session) as AISession) : undefined,
            )
            break
          case 'idle':
            terminal = true
            handlers.onIdle?.(localizeReply(parsed) as { session_id: string; run_status: AIRunStatus; last_error?: string })
            break
        }
      }

      while (true) {
        const { done, value } = await reader.read()
        if (done) break
        buffer += decoder.decode(value, { stream: true })
        let idx: number
        while ((idx = buffer.indexOf('\n\n')) !== -1) {
          const block = buffer.slice(0, idx)
          buffer = buffer.slice(idx + 2)
          if (block.trim()) processBlock(block)
        }
      }
      buffer += decoder.decode()
      if (buffer.trim()) processBlock(buffer)
      if (terminal || opts.signal?.aborted) return
    } catch {
      if (opts.signal?.aborted) return
    }

    const ok = await sleepAbortable(retryDelay, opts.signal)
    if (!ok) return
    retryDelay = Math.min(3000, Math.round(retryDelay * 1.6))
  }
}

export async function subscribeAISessionStatuses(
  onStatus: (ev: AISessionStatusEvent) => void,
  signal?: AbortSignal,
) {
  if (native) return
  let retryDelay = 1000
  while (!signal?.aborted) {
    try {
      const response = await fetch('/api/ai/sessions/status-stream', {
        method: 'GET',
        headers: { Accept: 'text/event-stream' },
        credentials: 'same-origin',
        signal,
      })
      if (!response.ok) {
        if (response.status === 401) {
          window.dispatchEvent(new Event('session-expired'))
          return
        }
        if (response.status === 423) {
          window.dispatchEvent(new Event('credentials-locked'))
          return
        }
        throw new Error(`HTTP ${response.status}`)
      }
      if (!response.body) return
      retryDelay = 1000
      const reader = response.body.getReader()
      const decoder = new TextDecoder()
      let buffer = ''

      const processBlock = (block: string) => {
        let eventName = 'message'
        const dataLines: string[] = []
        for (const rawLine of block.split('\n')) {
          const line = rawLine.replace(/\r$/, '')
          if (!line || line.startsWith(':')) continue
          if (line.startsWith('event:')) eventName = line.slice(6).trim()
          else if (line.startsWith('data:')) dataLines.push(line.slice(5).trimStart())
        }
        if (eventName !== 'status' || !dataLines.length) return
        try {
          const parsed = localizeReply(JSON.parse(dataLines.join('\n'))) as AISessionStatusEvent
          if (parsed?.session_id) onStatus(parsed)
        } catch {}
      }

      while (true) {
        const { done, value } = await reader.read()
        if (done) break
        buffer += decoder.decode(value, { stream: true })
        let idx: number
        while ((idx = buffer.indexOf('\n\n')) !== -1) {
          const block = buffer.slice(0, idx)
          buffer = buffer.slice(idx + 2)
          if (block.trim()) processBlock(block)
        }
      }
    } catch {
      if (signal?.aborted) return
    }
    const ok = await sleepAbortable(retryDelay, signal)
    if (!ok) return
    retryDelay = Math.min(8000, Math.round(retryDelay * 1.5))
  }
}
