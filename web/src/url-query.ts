export function readQueryParam(key: string): string {
  try {
    return new URLSearchParams(window.location.search).get(key) || ''
  } catch {
    return ''
  }
}

export function writeQueryParams(updates: Record<string, string | null | undefined>) {
  try {
    const url = new URL(window.location.href)
    let changed = false
    for (const [key, value] of Object.entries(updates)) {
      const normalized = value ? value.trim() : ''
      const current = url.searchParams.get(key) || ''
      if (normalized === current) continue
      changed = true
      if (normalized) {
        url.searchParams.set(key, normalized)
      } else {
        url.searchParams.delete(key)
      }
    }
    if (changed) {
      window.history.replaceState(window.history.state, '', `${url.pathname}${url.search}${url.hash}`)
    }
  } catch { /* ignore history errors in restricted frames */ }
}
