import type { Action, Binding, UiNode, Value } from './core'

export type Tone = 'neutral' | 'good' | 'warn' | 'bad' | 'info'

export function asRecord(v: Value | undefined): Readonly<Record<string, Value>> | null {
  if (typeof v !== 'object' || v === null || Array.isArray(v) || 'kind' in v) return null
  return v as Readonly<Record<string, Value>>
}

export function isPlainObject(v: Value | undefined): v is Readonly<Record<string, Value>> {
  return asRecord(v) !== null
}

export function isNode(v: Value | undefined): v is UiNode {
  return typeof v === 'object' && v !== null && !Array.isArray(v) && (v as UiNode).kind === 'node'
}

export function isBinding(v: Value | undefined): v is Binding {
  return typeof v === 'object' && v !== null && !Array.isArray(v) && (v as Binding).kind === 'binding'
}

export function isAction(v: Value | undefined): v is Action {
  return typeof v === 'object' && v !== null && !Array.isArray(v) && (v as Action).kind === 'action'
}

export function asText(v: Value | undefined, fallback = ''): string {
  if (v === undefined || v === null) return fallback
  if (typeof v === 'string') return v
  if (typeof v === 'number' || typeof v === 'boolean') return String(v)
  return fallback
}

export function asNum(v: Value | undefined, fallback = 0): number {
  if (typeof v === 'number' && Number.isFinite(v)) return v
  if (typeof v === 'string' && v.trim() !== '') {
    const n = Number(v)
    if (Number.isFinite(n)) return n
  }
  return fallback
}

export function asOptNum(v: Value | undefined): number | null {
  if (typeof v === 'number' && Number.isFinite(v)) return v
  return null
}

export function asBool(v: Value | undefined, fallback = false): boolean {
  if (typeof v === 'boolean') return v
  return fallback
}

export function asList(v: Value | undefined): readonly Value[] {
  return Array.isArray(v) ? v : []
}

export function asNodes(v: Value | undefined): UiNode[] {
  if (isNode(v)) return [v]
  if (!Array.isArray(v)) return []
  return v.filter((item): item is UiNode => isNode(item))
}

export function asActions(v: Value | undefined): Action[] {
  if (isAction(v)) return [v]
  if (!Array.isArray(v)) return []
  return v.filter((item): item is Action => isAction(item))
}

export function asTone(v: Value | undefined): Tone {
  switch (v) {
    case 'good':
    case 'warn':
    case 'bad':
    case 'info':
    case 'neutral':
      return v
    default:
      return 'neutral'
  }
}

export function severityTone(sev: string): Tone {
  switch (sev.toLowerCase()) {
    case 'critical':
    case 'error':
    case 'high':
    case 'bad':
    case 'failed':
    case 'off-track':
      return 'bad'
    case 'warn':
    case 'warning':
    case 'medium':
    case 'at-risk':
      return 'warn'
    case 'info':
    case 'low':
    case 'current':
      return 'info'
    case 'good':
    case 'ok':
    case 'pass':
    case 'passed':
    case 'done':
    case 'fixed':
    case 'on-track':
      return 'good'
    default:
      return 'neutral'
  }
}

export function asPairs(v: Value | undefined): [string, Value][] {
  if (Array.isArray(v)) {
    const out: [string, Value][] = []
    for (const item of v) {
      if (Array.isArray(item) && item.length >= 2) {
        out.push([asText(item[0]), item[1] ?? null])
      } else {
        const obj = asRecord(item)
        if (obj) {
          const k = asText(obj.key ?? obj.label ?? obj.name)
          const val = obj.value ?? null
          if (k) out.push([k, val])
        }
      }
    }
    return out
  }
  const obj = asRecord(v)
  if (obj) {
    return Object.entries(obj)
  }
  return []
}

export interface NormalizedOption {
  value: string
  label: string
  detail?: string
}

export function asOptions(v: Value | undefined): NormalizedOption[] {
  return asList(v)
    .map((item): NormalizedOption | null => {
      if (typeof item === 'string' || typeof item === 'number') {
        const s = String(item)
        return { value: s, label: s }
      }
      const obj = asRecord(item)
      if (obj) {
        const value = asText(obj.value ?? obj.label ?? obj.title)
        const label = asText(obj.label ?? obj.title ?? obj.value)
        const detail = asText(obj.detail) || undefined
        if (!value && !label) return null
        return { value: value || label, label: label || value, detail }
      }
      return null
    })
    .filter((o): o is NormalizedOption => o !== null)
}

export interface NormalizedSeries {
  name: string
  values: number[]
  tone: Tone
}

export function normalizeChartSeries(raw: Value | undefined): NormalizedSeries[] {
  if (Array.isArray(raw)) {
    // Either numbers[] or [{ name, values, tone? }]
    if (raw.length > 0 && typeof raw[0] === 'number') {
      return [{ name: '', values: raw.map(v => asNum(v, 0)), tone: 'info' }]
    }
    const out: NormalizedSeries[] = []
    for (const item of raw) {
      const obj = asRecord(item)
      if (obj) {
        out.push({
          name: asText(obj.name ?? obj.label),
          values: asList(obj.values ?? obj.data).map(v => asNum(v, 0)),
          tone: asTone(obj.tone),
        })
      }
    }
    return out
  }
  const rec = asRecord(raw)
  if (rec) {
    const out: NormalizedSeries[] = []
    for (const [name, entry] of Object.entries(rec)) {
      if (Array.isArray(entry)) {
        out.push({ name, values: entry.map(v => asNum(v, 0)), tone: 'neutral' })
      } else {
        const obj = asRecord(entry)
        if (obj) {
          out.push({
            name,
            values: asList(obj.values ?? obj.data).map(v => asNum(v, 0)),
            tone: asTone(obj.tone),
          })
        }
      }
    }
    return out
  }
  return []
}

export function toneColor(tone: Tone, index = 0): string {
  switch (tone) {
    case 'good':
      return 'var(--genui-good, #0ea5e9)'
    case 'warn':
      return 'var(--genui-warn, #d97706)'
    case 'bad':
      return 'var(--genui-bad, #e11d48)'
    case 'info':
      return 'var(--accent, #3b5bfd)'
    default: {
      const palette = [
        'var(--accent, #3b5bfd)',
        '#0ea5e9',
        '#8b5cf6',
        '#f59e0b',
        '#10b981',
        '#ec4899',
      ]
      return palette[index % palette.length]
    }
  }
}

export function formatCompactNum(n: number, unit = ''): string {
  if (!Number.isFinite(n)) return '0'
  const rounded = Math.abs(n) >= 100 ? Math.round(n) : Math.round(n * 100) / 100
  return unit ? `${rounded}${unit}` : String(rounded)
}
