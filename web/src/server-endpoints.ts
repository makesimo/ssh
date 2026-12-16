export type ServerURLErrorKey = 'server.urlRequired' | 'server.urlInvalid' | 'server.urlSchemeInvalid'

export function normalizeServerURL(raw: string): { url: string; protocol?: 'http:' | 'https:'; errorKey?: ServerURLErrorKey } {
  const trimmed = raw.trim()
  if (!trimmed) return { url: '', errorKey: 'server.urlRequired' }
  let parsed: URL
  try {
    parsed = new URL(trimmed)
  } catch {
    return { url: '', errorKey: 'server.urlInvalid' }
  }
  const protocol = parsed.protocol.toLowerCase()
  if (protocol !== 'http:' && protocol !== 'https:') {
    return { url: '', errorKey: 'server.urlSchemeInvalid' }
  }
  if (!parsed.hostname || parsed.username || parsed.password || parsed.search || parsed.hash) {
    return { url: '', errorKey: 'server.urlInvalid' }
  }
  const cleanPath = parsed.pathname.replace(/\/+$/, '')
  return {
    url: `${protocol}//${parsed.host}${cleanPath}`,
    protocol: protocol as 'http:' | 'https:',
  }
}

export function formatServerHost(raw: string): string {
  try {
    const parsed = new URL(raw)
    const path = parsed.pathname.replace(/\/+$/, '')
    return `${parsed.host}${path}`
  } catch {
    return raw
  }
}
