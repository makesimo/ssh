import { api } from './api'
import { native } from './desktop'
import { errorMessage, localizeReply } from './i18n'

export type AIProtocol = 'openai-compat' | 'anthropic-compat' | 'gemini-compat'
export type AIEngineMode = 'auto' | 'pi' | 'builtin'
export type AIMode = 'chat' | 'readonly' | 'ask' | 'full'
export type AIThinking = 'off' | 'low' | 'medium' | 'high'
export type AIScope = 'machine' | 'system' | 'apikey'

export interface AIModelView {
  id: string
  name: string
  protocol: AIProtocol
  model: string
  api_url: string
  supports_thinking: boolean
  has_api_key: boolean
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
  return api<{ session: AISession; items: AIMessage[] }>(
    `/targets/${encodeURIComponent(targetId)}/ai/sessions/${encodeURIComponent(sessionId)}/messages`,
  )
}

export function sendAIMessage(
  targetId: string,
  sessionId: string,
  input: { content: string; images?: AIImage[]; model_id?: string; thinking?: AIThinking; mode?: AIMode; genui?: boolean; terminal_output?: string },
  query?: string,
) {
  const qs = query ? `?${query}` : ''
  return api<{ session: AISession; user_message: AIMessage; assistant_msg: AIMessage; engine: string }>(
    `/targets/${encodeURIComponent(targetId)}/ai/sessions/${encodeURIComponent(sessionId)}/messages${qs}`,
    'POST',
    input,
  )
}

export interface AIStreamHandlers {
  onUser?: (data: { session: AISession; user_message: AIMessage }) => void
  onTool?: (trace: AIToolTrace) => void
  onThinking?: (delta: string) => void
  onDelta?: (delta: string) => void
  onDone?: (data: { session: AISession; user_message: AIMessage; assistant_msg: AIMessage; engine: string }) => void
}

export async function sendAIMessageStream(
  targetId: string,
  sessionId: string,
  input: { content: string; images?: AIImage[]; model_id?: string; thinking?: AIThinking; mode?: AIMode; genui?: boolean; terminal_output?: string },
  handlers: AIStreamHandlers,
  query?: string,
  signal?: AbortSignal,
) {
  if (native) {
    const res = await sendAIMessage(targetId, sessionId, input, query)
    handlers.onDone?.(res)
    return res
  }
  const qs = query ? `?${query}` : ''
  const response = await fetch(
    `/api/targets/${encodeURIComponent(targetId)}/ai/sessions/${encodeURIComponent(sessionId)}/messages${qs}`,
    {
      method: 'POST',
      headers: {
        'Content-Type': 'application/json',
        Accept: 'text/event-stream',
      },
      credentials: 'same-origin',
      body: JSON.stringify(input),
      signal,
    },
  )
  const contentType = (response.headers.get('content-type') || '').toLowerCase()
  if (!response.ok) {
    if (response.status === 423) window.dispatchEvent(new Event('credentials-locked'))
    if (response.status === 401) window.dispatchEvent(new Event('session-expired'))
    let payload: unknown = null
    try {
      payload = await response.json()
    } catch {
      payload = { error: `HTTP ${response.status}` }
    }
    throw new Error(errorMessage(payload))
  }
  if (!contentType.includes('text/event-stream') || !response.body) {
    const data = localizeReply(await response.json()) as {
      session: AISession
      user_message: AIMessage
      assistant_msg: AIMessage
      engine: string
    }
    handlers.onDone?.(data)
    return data
  }

  const reader = response.body.getReader()
  const decoder = new TextDecoder()
  let buffer = ''
  let doneData: { session: AISession; user_message: AIMessage; assistant_msg: AIMessage; engine: string } | null = null
  let streamError = ''

  const processBlock = (block: string) => {
    let eventName = 'message'
    const dataLines: string[] = []
    for (const rawLine of block.split('\n')) {
      const line = rawLine.replace(/\r$/, '')
      if (line.startsWith('event:')) {
        eventName = line.slice(6).trim()
      } else if (line.startsWith('data:')) {
        dataLines.push(line.slice(5).trimStart())
      }
    }
    if (!dataLines.length) return
    const rawData = dataLines.join('\n')
    let parsed: any
    try {
      parsed = JSON.parse(rawData)
    } catch {
      return
    }
    switch (eventName) {
      case 'user':
        handlers.onUser?.(localizeReply(parsed) as { session: AISession; user_message: AIMessage })
        break
      case 'tool':
        handlers.onTool?.(localizeReply(parsed) as AIToolTrace)
        break
      case 'thinking':
        if (typeof parsed?.delta === 'string' && parsed.delta) {
          handlers.onThinking?.(parsed.delta)
        }
        break
      case 'delta':
        if (typeof parsed?.delta === 'string' && parsed.delta) {
          handlers.onDelta?.(parsed.delta)
        }
        break
      case 'done':
        doneData = localizeReply(parsed) as {
          session: AISession
          user_message: AIMessage
          assistant_msg: AIMessage
          engine: string
        }
        handlers.onDone?.(doneData)
        break
      case 'error':
        streamError = typeof parsed?.error === 'string' && parsed.error ? parsed.error : 'AI stream error'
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

  if (streamError) {
    throw new Error(streamError)
  }
  if (!doneData) {
    throw new Error('AI stream ended unexpectedly')
  }
  return doneData
}

export function decideAIApproval(
  targetId: string,
  sessionId: string,
  messageId: string,
  decision: 'approve' | 'reject',
  query?: string,
) {
  const qs = query ? `?${query}` : ''
  return api<{ approval: AIApproval; followup: AIMessage }>(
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
  return api<{ session: AISession; items: AIMessage[] }>(`/ai/sessions/${encodeURIComponent(sessionId)}/messages`)
}

export function sendUnifiedAIMessage(
  sessionId: string,
  input: { content: string; images?: AIImage[]; model_id?: string; thinking?: AIThinking; mode?: AIMode; genui?: boolean },
) {
  return api<{ session: AISession; user_message: AIMessage; assistant_msg: AIMessage; engine: string }>(
    `/ai/sessions/${encodeURIComponent(sessionId)}/messages`,
    'POST',
    input,
  )
}

export async function sendUnifiedAIMessageStream(
  sessionId: string,
  input: { content: string; images?: AIImage[]; model_id?: string; thinking?: AIThinking; mode?: AIMode; genui?: boolean },
  handlers: AIStreamHandlers,
  signal?: AbortSignal,
) {
  if (native) {
    const res = await sendUnifiedAIMessage(sessionId, input)
    handlers.onDone?.(res)
    return res
  }
  const response = await fetch(`/api/ai/sessions/${encodeURIComponent(sessionId)}/messages`, {
    method: 'POST',
    headers: {
      'Content-Type': 'application/json',
      Accept: 'text/event-stream',
    },
    credentials: 'same-origin',
    body: JSON.stringify(input),
    signal,
  })
  const contentType = (response.headers.get('content-type') || '').toLowerCase()
  if (!response.ok) {
    if (response.status === 423) window.dispatchEvent(new Event('credentials-locked'))
    if (response.status === 401) window.dispatchEvent(new Event('session-expired'))
    let payload: unknown = null
    try {
      payload = await response.json()
    } catch {
      payload = { error: `HTTP ${response.status}` }
    }
    throw new Error(errorMessage(payload))
  }
  if (!contentType.includes('text/event-stream') || !response.body) {
    const data = localizeReply(await response.json()) as {
      session: AISession
      user_message: AIMessage
      assistant_msg: AIMessage
      engine: string
    }
    handlers.onDone?.(data)
    return data
  }

  const reader = response.body.getReader()
  const decoder = new TextDecoder()
  let buffer = ''
  let doneData: { session: AISession; user_message: AIMessage; assistant_msg: AIMessage; engine: string } | null = null
  let streamError = ''

  const processBlock = (block: string) => {
    let eventName = 'message'
    const dataLines: string[] = []
    for (const rawLine of block.split('\n')) {
      const line = rawLine.replace(/\r$/, '')
      if (line.startsWith('event:')) eventName = line.slice(6).trim()
      else if (line.startsWith('data:')) dataLines.push(line.slice(5).trimStart())
    }
    if (!dataLines.length) return
    let parsed: any
    try {
      parsed = JSON.parse(dataLines.join('\n'))
    } catch {
      return
    }
    switch (eventName) {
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
        doneData = localizeReply(parsed) as {
          session: AISession
          user_message: AIMessage
          assistant_msg: AIMessage
          engine: string
        }
        handlers.onDone?.(doneData)
        break
      case 'error':
        streamError = typeof parsed?.error === 'string' && parsed.error ? parsed.error : 'AI stream error'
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

  if (streamError) throw new Error(streamError)
  if (!doneData) throw new Error('AI stream ended unexpectedly')
  return doneData
}

export function decideUnifiedAIApproval(
  sessionId: string,
  messageId: string,
  decision: 'approve' | 'reject',
) {
  return api<{ approval: AIApproval; followup: AIMessage }>(
    `/ai/sessions/${encodeURIComponent(sessionId)}/approvals/${encodeURIComponent(messageId)}`,
    'POST',
    { decision },
  )
}
