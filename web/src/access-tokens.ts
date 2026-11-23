import { msg } from './i18n'
import { native } from './desktop'

export interface AccessToken {
  id: string
  name: string
  prefix: string
  created_at: string
  expires_at: string
  last_used_at?: string
  active: boolean
  has_note?: boolean
  note_updated_at?: string
}

export interface AccessTokenNote {
  content: string
  updated_at?: string
}

export interface AccessTokenCreateResult {
  token: string
  item: AccessToken
}

export function defaultApiBase(): string {
  if (!native && typeof window !== 'undefined' && /^https?:\/\//i.test(window.location.origin)) {
    return window.location.origin
  }
  return 'http://127.0.0.1:8080'
}

export function normalizeApiBase(value: string): string {
  const cleaned = value.trim().replace(/\/+$/, '')
  return cleaned || defaultApiBase()
}

export function buildAccessTokenPrompt(item: AccessToken, token: string, apiBase: string): string {
  const base = normalizeApiBase(apiBase)
  const expiresISO = Number.isNaN(Date.parse(item.expires_at))
    ? item.expires_at
    : new Date(item.expires_at).toISOString()
  return [
    msg('token.promptIntro'),
    msg('token.promptAuth', [base, item.name, token, expiresISO]),
    msg('token.promptEndpoints', [base, token]),
    msg('token.promptReadable'),
    msg('token.promptConnect'),
  ].join('\n\n')
}
