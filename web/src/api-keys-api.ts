import { api } from './api'

export interface APIKeyItem {
  id: string
  name: string
  tag: string
  base_url: string
  remark: string
  masked_key: string
  has_key: boolean
  has_secret: boolean
  extra_keys: string[]
  note_version: string
  created_at: string
  updated_at: string
}

export interface APIKeyInput {
  name: string
  tag: string
  base_url: string
  remark: string
  key?: string
  secret?: string
  clear_secret?: boolean
  notes?: string
  locale?: string
}

export interface APIKeyNoteResult {
  content: string
  version: string
}

export function listAPIKeys() {
  return api<{ items: APIKeyItem[] }>('/keys')
}

export function createAPIKey(input: APIKeyInput) {
  return api<APIKeyItem>('/keys', 'POST', input)
}

export function updateAPIKey(id: string, input: APIKeyInput) {
  return api<APIKeyItem>(`/keys/${encodeURIComponent(id)}`, 'PUT', input)
}

export function deleteAPIKey(id: string) {
  return api<{ deleted: boolean }>(`/keys/${encodeURIComponent(id)}`, 'DELETE')
}

export function readAPIKeyNote(id: string) {
  return api<APIKeyNoteResult>(`/keys/${encodeURIComponent(id)}/notes`, 'POST', { op: 'read' })
}

export function writeAPIKeyNote(id: string, content: string, version: string, overwrite = false) {
  return api<APIKeyNoteResult>(`/keys/${encodeURIComponent(id)}/notes`, 'POST', { op: 'write', content, version, overwrite })
}
