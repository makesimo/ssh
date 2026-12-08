<script setup lang="ts">
import { computed } from 'vue'
import { formatCompactNum, toneColor, type NormalizedSeries, type Tone } from './values'

const props = defineProps<{
  kind: 'bar' | 'line' | 'area' | 'pie' | 'sparkline' | 'gauge'
  labels?: string[]
  series?: NormalizedSeries[]
  values?: number[]
  unit?: string
  stacked?: boolean
  tone?: Tone
  value?: number
  min?: number
  max?: number
  label?: string
}>()

const chartLabels = computed(() => props.labels || [])
const chartSeries = computed(() => props.series || [])

const maxVal = computed(() => {
  if (props.kind === 'bar' && props.stacked) {
    const count = Math.max(chartLabels.value.length, ...chartSeries.value.map(s => s.values.length), 0)
    let m = 0
    for (let i = 0; i < count; i++) {
      let sum = 0
      for (const s of chartSeries.value) sum += Math.max(0, s.values[i] ?? 0)
      if (sum > m) m = sum
    }
    return m || 1
  }
  let m = 0
  for (const s of chartSeries.value) {
    for (const v of s.values) {
      if (v > m) m = v
    }
  }
  return m || 1
})

const lineGeometry = computed(() => {
  const w = 360
  const h = 150
  const padL = 36
  const padR = 12
  const padT = 12
  const padB = 26
  const plotW = w - padL - padR
  const plotH = h - padT - padB
  const count = Math.max(chartLabels.value.length, ...chartSeries.value.map(s => s.values.length), 1)
  const stepX = count > 1 ? plotW / (count - 1) : 0
  const max = maxVal.value
  const seriesPaths = chartSeries.value.map((s, idx) => {
    const pts = s.values.map((v, i) => {
      const x = count > 1 ? padL + i * stepX : padL + plotW / 2
      const y = padT + plotH - (Math.max(0, v) / max) * plotH
      return { x, y, v, label: chartLabels.value[i] ?? String(i + 1) }
    })
    const d = pts.map((p, i) => `${i === 0 ? 'M' : 'L'}${p.x.toFixed(1)},${p.y.toFixed(1)}`).join(' ')
    const areaD =
      pts.length > 0
        ? `${d} L${pts[pts.length - 1].x.toFixed(1)},${(padT + plotH).toFixed(1)} L${pts[0].x.toFixed(1)},${(padT + plotH).toFixed(1)} Z`
        : ''
    return {
      name: s.name,
      color: toneColor(s.tone, idx),
      d,
      areaD,
      pts,
    }
  })
  const ticks = [0, 0.5, 1].map(r => ({
    y: padT + plotH - r * plotH,
    text: formatCompactNum(max * r, props.unit),
  }))
  const xLabels = chartLabels.value.map((lbl, i) => ({
    x: count > 1 ? padL + i * stepX : padL + plotW / 2,
    text: lbl,
  }))
  return { w, h, padL, padT, plotH, padB, seriesPaths, ticks, xLabels }
})

const barGeometry = computed(() => {
  const w = 360
  const h = 156
  const padL = 36
  const padR = 10
  const padT = 12
  const padB = 28
  const plotW = w - padL - padR
  const plotH = h - padT - padB
  const count = Math.max(chartLabels.value.length, ...chartSeries.value.map(s => s.values.length), 1)
  const groupW = plotW / count
  const max = maxVal.value
  const bars: { x: number; y: number; w: number; h: number; color: string; title: string }[] = []

  if (props.stacked) {
    const bw = Math.max(8, Math.min(34, groupW * 0.62))
    for (let i = 0; i < count; i++) {
      let accY = padT + plotH
      chartSeries.value.forEach((s, sIdx) => {
        const val = Math.max(0, s.values[i] ?? 0)
        const bh = (val / max) * plotH
        accY -= bh
        bars.push({
          x: padL + i * groupW + (groupW - bw) / 2,
          y: accY,
          w: bw,
          h: Math.max(0, bh),
          color: toneColor(s.tone, sIdx),
          title: `${chartLabels.value[i] ?? i + 1}${s.name ? ` · ${s.name}` : ''}: ${formatCompactNum(val, props.unit)}`,
        })
      })
    }
  } else {
    const sCount = Math.max(1, chartSeries.value.length)
    const innerW = Math.min(48, groupW * 0.72)
    const gap = sCount > 1 ? 2 : 0
    const bw = Math.max(5, (innerW - gap * (sCount - 1)) / sCount)
    for (let i = 0; i < count; i++) {
      const startX = padL + i * groupW + (groupW - (bw * sCount + gap * (sCount - 1))) / 2
      chartSeries.value.forEach((s, sIdx) => {
        const val = Math.max(0, s.values[i] ?? 0)
        const bh = (val / max) * plotH
        bars.push({
          x: startX + sIdx * (bw + gap),
          y: padT + plotH - bh,
          w: bw,
          h: Math.max(0, bh),
          color: toneColor(s.tone, sIdx),
          title: `${chartLabels.value[i] ?? i + 1}${s.name ? ` · ${s.name}` : ''}: ${formatCompactNum(val, props.unit)}`,
        })
      })
    }
  }

  const ticks = [0, 0.5, 1].map(r => ({
    y: padT + plotH - r * plotH,
    text: formatCompactNum(max * r, props.unit),
  }))
  const xLabels = chartLabels.value.map((lbl, i) => ({
    x: padL + i * groupW + groupW / 2,
    text: lbl,
  }))
  return { w, h, padL, padT, plotH, bars, ticks, xLabels }
})

const pieSlices = computed(() => {
  const vals = chartSeries.value[0]?.values || []
  const total = vals.reduce((a, b) => a + Math.max(0, b), 0) || 1
  const cx = 64
  const cy = 64
  const r = 52
  let angle = -Math.PI / 2
  return vals.map((rawVal, idx) => {
    const v = Math.max(0, rawVal)
    const frac = v / total
    const sweep = frac * Math.PI * 2
    const x1 = cx + r * Math.cos(angle)
    const y1 = cy + r * Math.sin(angle)
    angle += sweep
    const x2 = cx + r * Math.cos(angle)
    const y2 = cy + r * Math.sin(angle)
    const largeArc = sweep > Math.PI ? 1 : 0
    const d =
      frac >= 0.9999
        ? `M ${cx} ${cy - r} A ${r} ${r} 0 1 1 ${cx - 0.01} ${cy - r} Z`
        : `M ${cx} ${cy} L ${x1.toFixed(2)} ${y1.toFixed(2)} A ${r} ${r} 0 ${largeArc} 1 ${x2.toFixed(2)} ${y2.toFixed(2)} Z`
    return {
      d,
      color: toneColor('neutral', idx),
      label: chartLabels.value[idx] ?? `#${idx + 1}`,
      value: formatCompactNum(v, props.unit),
      pct: `${Math.round(frac * 100)}%`,
    }
  })
})

const sparkPath = computed(() => {
  const vals = props.values || []
  if (!vals.length) return ''
  const w = 140
  const h = 32
  const min = Math.min(...vals)
  const max = Math.max(...vals)
  const span = max - min || 1
  const step = vals.length > 1 ? (w - 4) / (vals.length - 1) : 0
  return vals
    .map((v, i) => {
      const x = 2 + i * step
      const y = h - 4 - ((v - min) / span) * (h - 8)
      return `${i === 0 ? 'M' : 'L'}${x.toFixed(1)},${y.toFixed(1)}`
    })
    .join(' ')
})

const gaugeData = computed(() => {
  const min = props.min ?? 0
  const max = props.max ?? 100
  const raw = props.value ?? 0
  const clamped = Math.max(min, Math.min(max, raw))
  const ratio = max > min ? (clamped - min) / (max - min) : 0
  const r = 44
  const c = Math.PI * r
  return {
    ratio,
    offset: c * (1 - ratio),
    dash: c,
    display: formatCompactNum(raw, props.unit || (max === 100 && min === 0 ? '%' : '')),
    color: toneColor(props.tone || (ratio >= 0.85 ? 'bad' : ratio >= 0.65 ? 'warn' : 'info')),
  }
})
</script>

<template>
  <div v-if="kind === 'sparkline'" class="genui-sparkline">
    <svg viewBox="0 0 140 32" class="genui-spark-svg" aria-hidden="true">
      <path :d="sparkPath" fill="none" :stroke="toneColor(tone || 'info')" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" />
    </svg>
  </div>

  <div v-else-if="kind === 'gauge'" class="genui-gauge">
    <svg viewBox="0 0 120 72" class="genui-gauge-svg" role="img" :aria-label="label || gaugeData.display">
      <path d="M 16 60 A 44 44 0 0 1 104 60" fill="none" stroke="var(--border)" stroke-width="9" stroke-linecap="round" />
      <path
        d="M 16 60 A 44 44 0 0 1 104 60"
        fill="none"
        :stroke="gaugeData.color"
        stroke-width="9"
        stroke-linecap="round"
        :stroke-dasharray="gaugeData.dash"
        :stroke-dashoffset="gaugeData.offset"
      />
      <text x="60" y="54" text-anchor="middle" class="genui-gauge-value">{{ gaugeData.display }}</text>
    </svg>
    <div v-if="label" class="genui-gauge-label">{{ label }}</div>
  </div>

  <div v-else-if="kind === 'pie'" class="genui-pie-wrap">
    <svg viewBox="0 0 128 128" class="genui-pie-svg" role="img" aria-label="Pie chart">
      <path v-for="(s, idx) in pieSlices" :key="idx" :d="s.d" :fill="s.color">
        <title>{{ s.label }}: {{ s.value }} ({{ s.pct }})</title>
      </path>
    </svg>
    <div class="genui-legend">
      <div v-for="(s, idx) in pieSlices" :key="idx" class="genui-legend-item">
        <span class="genui-legend-dot" :style="{ background: s.color }" />
        <span class="genui-legend-name">{{ s.label }}</span>
        <span class="genui-legend-val">{{ s.value }} ({{ s.pct }})</span>
      </div>
    </div>
  </div>

  <div v-else-if="kind === 'line' || kind === 'area'" class="genui-chart-box">
    <svg :viewBox="`0 0 ${lineGeometry.w} ${lineGeometry.h}`" class="genui-chart-svg">
      <g v-for="(tk, i) in lineGeometry.ticks" :key="i">
        <line :x1="lineGeometry.padL" :y1="tk.y" :x2="lineGeometry.w - 10" :y2="tk.y" class="genui-grid-line" />
        <text :x="lineGeometry.padL - 5" :y="tk.y + 3" text-anchor="end" class="genui-axis-text">{{ tk.text }}</text>
      </g>
      <g v-for="(s, idx) in lineGeometry.seriesPaths" :key="idx">
        <path v-if="kind === 'area' && s.areaD" :d="s.areaD" :fill="s.color" opacity="0.16" />
        <path :d="s.d" fill="none" :stroke="s.color" stroke-width="2" stroke-linejoin="round" stroke-linecap="round" />
        <circle v-for="(p, pIdx) in s.pts" :key="pIdx" :cx="p.x" :cy="p.y" r="3" :fill="s.color">
          <title>{{ p.label }}{{ s.name ? ` · ${s.name}` : '' }}: {{ formatCompactNum(p.v, unit) }}</title>
        </circle>
      </g>
      <text
        v-for="(xl, i) in lineGeometry.xLabels"
        :key="i"
        :x="xl.x"
        :y="lineGeometry.h - 6"
        text-anchor="middle"
        class="genui-axis-text"
      >{{ xl.text.slice(0, 10) }}</text>
    </svg>
    <div v-if="chartSeries.some(s => s.name)" class="genui-legend is-row">
      <div v-for="(s, idx) in chartSeries" :key="idx" class="genui-legend-item">
        <span class="genui-legend-dot" :style="{ background: toneColor(s.tone, idx) }" />
        <span class="genui-legend-name">{{ s.name }}</span>
      </div>
    </div>
  </div>

  <div v-else class="genui-chart-box">
    <svg :viewBox="`0 0 ${barGeometry.w} ${barGeometry.h}`" class="genui-chart-svg">
      <g v-for="(tk, i) in barGeometry.ticks" :key="i">
        <line :x1="barGeometry.padL" :y1="tk.y" :x2="barGeometry.w - 10" :y2="tk.y" class="genui-grid-line" />
        <text :x="barGeometry.padL - 5" :y="tk.y + 3" text-anchor="end" class="genui-axis-text">{{ tk.text }}</text>
      </g>
      <rect
        v-for="(b, idx) in barGeometry.bars"
        :key="idx"
        :x="b.x"
        :y="b.y"
        :width="b.w"
        :height="b.h"
        rx="3"
        :fill="b.color"
      >
        <title>{{ b.title }}</title>
      </rect>
      <text
        v-for="(xl, i) in barGeometry.xLabels"
        :key="i"
        :x="xl.x"
        :y="barGeometry.h - 7"
        text-anchor="middle"
        class="genui-axis-text"
      >{{ xl.text.slice(0, 10) }}</text>
    </svg>
    <div v-if="chartSeries.some(s => s.name)" class="genui-legend is-row">
      <div v-for="(s, idx) in chartSeries" :key="idx" class="genui-legend-item">
        <span class="genui-legend-dot" :style="{ background: toneColor(s.tone, idx) }" />
        <span class="genui-legend-name">{{ s.name }}</span>
      </div>
    </div>
  </div>
</template>
