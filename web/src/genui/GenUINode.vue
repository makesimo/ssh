<script setup lang="ts">
import { computed, inject, ref } from 'vue'
import { t } from '../i18n'
import { renderMarkdown } from '../markdown'
import { formMessage, type UiNode, type Value } from './core'
import GenUIChart from './GenUIChart.vue'
import { genUIRuntimeKey } from './runtime'
import {
  asActions,
  asBool,
  asList,
  asNodes,
  asNum,
  asOptNum,
  asOptions,
  asPairs,
  asRecord,
  asText,
  asTone,
  formatCompactNum,
  isBinding,
  isNode,
  normalizeChartSeries,
  severityTone,
  toneColor,
} from './values'

defineOptions({ name: 'GenUINode' })

const props = defineProps<{
  node: UiNode
}>()

const runtime = inject(genUIRuntimeKey)!
const activeTab = ref(0)

const p = computed(() => props.node.props)
const children = computed(() => asNodes(p.value.children))

const tabLabels = computed(() => asList(p.value.labels).map(v => asText(v)))
const tabChildren = computed(() => asNodes(p.value.children))

const tableColumns = computed(() => asList(p.value.columns).map(v => asText(v)))
const tableRows = computed(() =>
  asList(p.value.rows).map(row => (Array.isArray(row) ? row : [row])),
)

const kvPairs = computed(() => asPairs(p.value.pairs))

const listItems = computed(() =>
  asList(p.value.items).map(item => {
    const obj = asRecord(item)
    if (obj) {
      return {
        title: asText(obj.title ?? obj.label ?? obj.name),
        detail: asText(obj.detail ?? obj.note),
        value: asText(obj.value),
        tone: asTone(obj.tone),
        actions: asActions(obj.action),
      }
    }
    return { title: asText(item), detail: '', value: '', tone: 'neutral' as const, actions: [] }
  }),
)

const stepItems = computed(() =>
  asList(p.value.items).map(item => {
    const obj = asRecord(item)
    if (obj) {
      return {
        title: asText(obj.title ?? obj.name),
        detail: asText(obj.detail),
        status: asText(obj.status),
      }
    }
    return { title: asText(item), detail: '', status: '' }
  }),
)

const timelineItems = computed(() =>
  asList(p.value.items).map(item => {
    const obj = asRecord(item)
    if (obj) {
      return {
        time: asText(obj.time),
        title: asText(obj.title),
        detail: asText(obj.detail),
        tone: asTone(obj.tone),
      }
    }
    return { time: '', title: asText(item), detail: '', tone: 'neutral' as const }
  }),
)

const findingItems = computed(() =>
  asList(p.value.items).map(item => {
    const obj = asRecord(item)
    if (obj) {
      const severity = asText(obj.severity, 'info')
      return {
        severity,
        tone: severityTone(severity),
        title: asText(obj.title ?? obj.message),
        file: asText(obj.file),
        line: asOptNum(obj.line),
        detail: asText(obj.detail),
        fix: asText(obj.fix),
        status: asText(obj.status),
      }
    }
    return {
      severity: 'info',
      tone: 'info' as const,
      title: asText(item),
      file: '',
      line: null,
      detail: '',
      fix: '',
      status: '',
    }
  }),
)

const statusItems = computed(() =>
  asList(p.value.items).map(item => {
    const obj = asRecord(item)
    if (obj) {
      const status = asText(obj.status, 'on-track')
      return {
        name: asText(obj.name ?? obj.title),
        status,
        tone: severityTone(status),
        progress: asOptNum(obj.progress),
        owner: asText(obj.owner),
        due: asText(obj.due),
        note: asText(obj.note ?? obj.detail),
      }
    }
    return { name: asText(item), status: '', tone: 'neutral' as const, progress: null, owner: '', due: '', note: '' }
  }),
)

const planSteps = computed(() =>
  asList(p.value.steps).map(item => {
    const obj = asRecord(item)
    if (obj) {
      return {
        title: asText(obj.title),
        detail: asText(obj.detail),
        files: asList(obj.files).map(f => asText(f)).filter(Boolean),
        risk: asText(obj.risk),
        estimate: asText(obj.estimate),
      }
    }
    return { title: asText(item), detail: '', files: [], risk: '', estimate: '' }
  }),
)

const segmentedParts = computed(() => {
  const unit = asText(p.value.unit)
  const raw = asList(p.value.parts)
    .map((item, idx) => {
      const obj = asRecord(item)
      if (!obj) return null
      const val = Math.max(0, asNum(obj.value, 0))
      return {
        label: asText(obj.label),
        value: val,
        tone: asTone(obj.tone),
        color: toneColor(asTone(obj.tone), idx),
      }
    })
    .filter((x): x is NonNullable<typeof x> => x !== null)
  const total = raw.reduce((acc, x) => acc + x.value, 0) || 1
  return raw.map(x => ({
    ...x,
    pct: (x.value / total) * 100,
    display: formatCompactNum(x.value, unit),
  }))
})

const progressData = computed(() => {
  const max = asOptNum(p.value.max) ?? 100
  const val = asNum(p.value.value, 0)
  const pct = max > 0 ? Math.max(0, Math.min(100, (val / max) * 100)) : 0
  const display =
    p.value.max !== undefined
      ? `${formatCompactNum(val)} / ${formatCompactNum(max)}`
      : `${Math.round(pct)}%`
  return { pct, display, tone: asTone(p.value.tone) }
})

const chartType = computed<'bar' | 'line' | 'area' | 'pie'>(() => {
  const raw = asText(p.value.type, 'bar').toLowerCase()
  if (raw === 'line' || raw === 'area' || raw === 'pie') return raw
  return 'bar'
})

const chartLabels = computed(() => asList(p.value.labels).map(v => asText(v)))
const chartSeries = computed(() => normalizeChartSeries(p.value.series))

const binding = computed(() => (isBinding(p.value.value) ? p.value.value : null))
const options = computed(() => asOptions(p.value.options))

const checklistSelected = computed(() => {
  const val = binding.value?.value
  return Array.isArray(val) ? val.map(v => asText(v)) : []
})

function toggleChecklist(optValue: string) {
  if (!binding.value) return
  const set = new Set(checklistSelected.value)
  if (set.has(optValue)) set.delete(optValue)
  else set.add(optValue)
  runtime.setValue(binding.value.name, [...set])
}

function updateBinding(val: Value) {
  if (!binding.value) return
  runtime.setValue(binding.value.name, val)
}

function stepNumber(delta: number) {
  if (!binding.value) return
  const cur = asNum(binding.value.value, 0)
  const min = asOptNum(p.value.min)
  const max = asOptNum(p.value.max)
  let next = cur + delta
  if (min !== null) next = Math.max(min, next)
  if (max !== null) next = Math.min(max, next)
  runtime.setValue(binding.value.name, next)
}

function onButtonClick() {
  if (runtime.disabled.value) return
  const actions = asActions(p.value.action)
  if (actions.length > 0) {
    void runtime.runActions(actions)
    return
  }
  const label = asText(p.value.label)
  if (label) runtime.send(label)
}

function onFormSubmit() {
  if (runtime.disabled.value) return
  const msg = formMessage(props.node)
  runtime.send(msg || asText(p.value.submit, t('ai.genuiSubmit')))
}

function onPlanApprove() {
  if (runtime.disabled.value) return
  const label = asText(p.value.submit, t('ai.genuiApprovePlan'))
  runtime.send(label)
}

const jsonFormatted = computed(() => {
  try {
    return JSON.stringify(p.value.value ?? null, null, 2)
  } catch {
    return String(p.value.value ?? '')
  }
})

const diffLines = computed(() =>
  asText(p.value.patch)
    .replace(/\r\n/g, '\n')
    .split('\n')
    .map(line => {
      if (line.startsWith('+++') || line.startsWith('---') || line.startsWith('@@')) return { line, cls: 'is-meta' }
      if (line.startsWith('+')) return { line, cls: 'is-add' }
      if (line.startsWith('-')) return { line, cls: 'is-del' }
      return { line, cls: '' }
    }),
)

const sourceLinks = computed(() =>
  asList(p.value.links)
    .map(item => {
      if (typeof item === 'string') return { url: item, title: item, note: '' }
      const obj = asRecord(item)
      if (obj) {
        const url = asText(obj.url)
        return { url, title: asText(obj.title) || url, note: asText(obj.note) }
      }
      return null
    })
    .filter((x): x is { url: string; title: string; note: string } => !!x && /^https?:\/\//i.test(x.url)),
)

const gridStyle = computed(() => {
  const cols = asOptNum(p.value.columns)
  if (cols && cols >= 1 && cols <= 6) {
    return { gridTemplateColumns: `repeat(auto-fit, minmax(${Math.max(110, Math.floor(420 / cols))}px, 1fr))` }
  }
  return undefined
})
</script>

<template>
  <!-- Error / Loading -->
  <div v-if="node.type === 'Error'" class="genui-callout is-bad" role="alert">
    <div class="genui-callout-body">{{ asText(p.message) }}</div>
  </div>
  <div v-else-if="node.type === 'Loading'" class="genui-callout is-info">
    <div class="genui-callout-body">{{ asText(p.path) }}…</div>
  </div>

  <!-- Layout -->
  <section v-else-if="node.type === 'Card'" class="genui-card">
    <header v-if="asText(p.title)" class="genui-card-head">{{ asText(p.title) }}</header>
    <div class="genui-card-body">
      <GenUINode v-for="child in children" :key="child.key" :node="child" />
    </div>
  </section>

  <div v-else-if="node.type === 'Row'" class="genui-row">
    <div v-for="child in children" :key="child.key" class="genui-row-item">
      <GenUINode :node="child" />
    </div>
  </div>

  <div v-else-if="node.type === 'Stack'" class="genui-stack">
    <GenUINode v-for="child in children" :key="child.key" :node="child" />
  </div>

  <div v-else-if="node.type === 'Grid' || node.type === 'Carousel'" class="genui-grid" :style="gridStyle">
    <GenUINode v-for="child in children" :key="child.key" :node="child" />
  </div>

  <div v-else-if="node.type === 'Tabs'" class="genui-tabs">
    <div class="genui-tabs-bar" role="tablist">
      <button
        v-for="(lbl, idx) in tabLabels"
        :key="idx"
        type="button"
        role="tab"
        class="genui-tab-btn"
        :class="{ active: activeTab === idx }"
        :aria-selected="activeTab === idx"
        @click="activeTab = idx"
      >{{ lbl }}</button>
    </div>
    <div v-if="tabChildren[activeTab]" class="genui-tabs-panel">
      <GenUINode :node="tabChildren[activeTab]" />
    </div>
  </div>

  <details v-else-if="node.type === 'Details'" class="genui-details" :open="asBool(p.open)">
    <summary class="genui-details-summary">{{ asText(p.title) }}</summary>
    <div class="genui-details-body">
      <GenUINode v-for="child in children" :key="child.key" :node="child" />
    </div>
  </details>

  <hr v-else-if="node.type === 'Divider'" class="genui-divider" />

  <!-- Content -->
  <div
    v-else-if="node.type === 'Text'"
    class="genui-text ai-md"
    :class="`tone-${asTone(p.tone)}`"
    v-html="renderMarkdown(asText(p.text))"
  />

  <div v-else-if="node.type === 'Callout'" class="genui-callout" :class="`is-${asTone(p.tone)}`">
    <strong v-if="asText(p.title)" class="genui-callout-title">{{ asText(p.title) }}</strong>
    <div class="genui-callout-body ai-md" v-html="renderMarkdown(asText(p.text))" />
  </div>

  <div v-else-if="node.type === 'Metric'" class="genui-metric" :class="`is-${asTone(p.tone)}`">
    <span class="genui-metric-label">{{ asText(p.label) }}</span>
    <strong class="genui-metric-val">{{ asText(p.value) }}</strong>
    <span v-if="asText(p.note)" class="genui-metric-note">{{ asText(p.note) }}</span>
  </div>

  <span v-else-if="node.type === 'Badge'" class="genui-badge" :class="`is-${asTone(p.tone)}`">
    {{ asText(p.text) }}
  </span>

  <dl v-else-if="node.type === 'KeyValue'" class="genui-kv">
    <div v-for="([k, val], idx) in kvPairs" :key="idx" class="genui-kv-row">
      <dt>{{ k }}</dt>
      <dd>
        <GenUINode v-if="isNode(val)" :node="val" />
        <span v-else>{{ asText(val) }}</span>
      </dd>
    </div>
  </dl>

  <ul v-else-if="node.type === 'List'" class="genui-list">
    <li v-for="(item, idx) in listItems" :key="idx" class="genui-list-item">
      <div class="genui-list-main">
        <div class="genui-list-title">{{ item.title }}</div>
        <div v-if="item.detail" class="genui-list-detail">{{ item.detail }}</div>
      </div>
      <span v-if="item.value" class="genui-badge" :class="`is-${item.tone}`">{{ item.value }}</span>
      <button
        v-if="item.actions.length"
        type="button"
        class="genui-mini-btn"
        :disabled="runtime.disabled.value"
        @click="runtime.runActions(item.actions)"
      >{{ t('ai.genuiRunAction') }}</button>
    </li>
  </ul>

  <div v-else-if="node.type === 'Draft'" class="genui-draft">
    <div class="genui-draft-head">
      <strong>{{ asText(p.title, 'Draft') }}</strong>
      <button type="button" class="genui-mini-btn" @click="runtime.copy(asText(p.markdown))">{{ t('ai.genuiCopy') }}</button>
    </div>
    <div class="genui-draft-body ai-md" v-html="renderMarkdown(asText(p.markdown))" />
  </div>

  <div v-else-if="node.type === 'File'" class="genui-file-chip">
    <code>{{ asText(p.path) }}<template v-if="asOptNum(p.line)">:{{ asOptNum(p.line) }}</template></code>
  </div>

  <ul v-else-if="node.type === 'Sources'" class="genui-sources">
    <li v-for="(s, idx) in sourceLinks" :key="idx">
      <a :href="s.url" target="_blank" rel="noopener noreferrer">{{ s.title }}</a>
      <span v-if="s.note" class="genui-list-detail"> — {{ s.note }}</span>
    </li>
  </ul>

  <!-- Data -->
  <div v-else-if="node.type === 'Table'" class="genui-table-wrap">
    <table class="genui-table">
      <thead>
        <tr>
          <th v-for="(col, cIdx) in tableColumns" :key="cIdx">{{ col }}</th>
        </tr>
      </thead>
      <tbody>
        <tr v-for="(row, rIdx) in tableRows" :key="rIdx">
          <td v-for="(cell, cIdx) in row" :key="cIdx">
            <GenUINode v-if="isNode(cell)" :node="cell" />
            <span v-else>{{ asText(cell) }}</span>
          </td>
        </tr>
      </tbody>
    </table>
  </div>

  <GenUIChart
    v-else-if="node.type === 'Chart'"
    :kind="chartType"
    :labels="chartLabels"
    :series="chartSeries"
    :unit="asText(p.unit)"
    :stacked="asBool(p.stacked)"
  />

  <GenUIChart
    v-else-if="node.type === 'Sparkline'"
    kind="sparkline"
    :values="asList(p.values).map(v => asNum(v, 0))"
    :tone="asTone(p.tone)"
  />

  <GenUIChart
    v-else-if="node.type === 'Gauge'"
    kind="gauge"
    :value="asNum(p.value, 0)"
    :min="asOptNum(p.min) ?? 0"
    :max="asOptNum(p.max) ?? 100"
    :label="asText(p.label)"
    :tone="asTone(p.tone)"
  />

  <div v-else-if="node.type === 'Progress'" class="genui-progress">
    <div v-if="asText(p.label) || progressData.display" class="genui-progress-head">
      <span>{{ asText(p.label) }}</span>
      <span>{{ progressData.display }}</span>
    </div>
    <div class="genui-progress-track">
      <div class="genui-progress-fill" :class="`is-${progressData.tone}`" :style="{ width: `${progressData.pct}%` }" />
    </div>
  </div>

  <div v-else-if="node.type === 'SegmentedBar'" class="genui-segbar">
    <div class="genui-segbar-track">
      <div
        v-for="(part, idx) in segmentedParts"
        :key="idx"
        class="genui-segbar-part"
        :style="{ width: `${part.pct}%`, background: part.color }"
        :title="`${part.label}: ${part.display}`"
      />
    </div>
    <div class="genui-legend is-row">
      <div v-for="(part, idx) in segmentedParts" :key="idx" class="genui-legend-item">
        <span class="genui-legend-dot" :style="{ background: part.color }" />
        <span class="genui-legend-name">{{ part.label }}</span>
        <span class="genui-legend-val">{{ part.display }}</span>
      </div>
    </div>
  </div>

  <ol v-else-if="node.type === 'Steps'" class="genui-steps">
    <li v-for="(st, idx) in stepItems" :key="idx" class="genui-step" :class="st.status ? `is-${severityTone(st.status)}` : ''">
      <span class="genui-step-num">{{ idx + 1 }}</span>
      <div class="genui-step-body">
        <div class="genui-step-title">
          <span>{{ st.title }}</span>
          <span v-if="st.status" class="genui-badge" :class="`is-${severityTone(st.status)}`">{{ st.status }}</span>
        </div>
        <div v-if="st.detail" class="genui-step-detail">{{ st.detail }}</div>
      </div>
    </li>
  </ol>

  <ul v-else-if="node.type === 'Timeline'" class="genui-timeline">
    <li v-for="(ev, idx) in timelineItems" :key="idx" class="genui-tl-item">
      <span class="genui-tl-dot" :class="`is-${ev.tone}`" />
      <div class="genui-tl-body">
        <div class="genui-tl-head">
          <strong>{{ ev.title }}</strong>
          <span v-if="ev.time" class="genui-tl-time">{{ ev.time }}</span>
        </div>
        <div v-if="ev.detail" class="genui-step-detail">{{ ev.detail }}</div>
      </div>
    </li>
  </ul>

  <div v-else-if="node.type === 'Code'" class="genui-code">
    <div class="genui-code-head">
      <span>{{ asText(p.language, 'code') }}</span>
      <div class="genui-code-actions">
        <button
          v-if="['sh', 'bash', 'shell', 'zsh'].includes(asText(p.language).toLowerCase())"
          type="button"
          class="genui-mini-btn"
          @click="runtime.fillTerminal(asText(p.code))"
        >{{ t('ai.fillTerminal') }}</button>
        <button type="button" class="genui-mini-btn" @click="runtime.copy(asText(p.code))">{{ t('ai.genuiCopy') }}</button>
      </div>
    </div>
    <pre class="genui-code-pre"><code>{{ asText(p.code) }}</code></pre>
  </div>

  <div v-else-if="node.type === 'Logs'" class="genui-logs">
    <div v-if="asText(p.command) || p.exit !== undefined" class="genui-code-head">
      <span class="genui-mono-trunc">$ {{ asText(p.command, 'output') }}</span>
      <span
        v-if="asOptNum(p.exit) !== null"
        class="genui-badge"
        :class="asOptNum(p.exit) === 0 ? 'is-good' : 'is-bad'"
      >exit {{ asOptNum(p.exit) }}</span>
    </div>
    <pre class="genui-code-pre">{{ asText(p.output) }}</pre>
  </div>

  <div v-else-if="node.type === 'Findings'" class="genui-findings">
    <div v-if="asText(p.title)" class="genui-subhead">{{ asText(p.title) }}</div>
    <div v-for="(f, idx) in findingItems" :key="idx" class="genui-finding-item" :class="`is-${f.tone}`">
      <div class="genui-finding-head">
        <span class="genui-badge" :class="`is-${f.tone}`">{{ f.severity }}</span>
        <strong class="genui-finding-title">{{ f.title }}</strong>
        <code v-if="f.file" class="genui-finding-loc">{{ f.file }}<template v-if="f.line">:{{ f.line }}</template></code>
      </div>
      <div v-if="f.detail" class="genui-step-detail">{{ f.detail }}</div>
      <div v-if="f.fix" class="genui-finding-fix">
        <span>{{ f.fix }}</span>
      </div>
    </div>
  </div>

  <div v-else-if="node.type === 'Status'" class="genui-status-list">
    <div v-for="(item, idx) in statusItems" :key="idx" class="genui-status-row">
      <div class="genui-status-head">
        <strong>{{ item.name }}</strong>
        <span class="genui-badge" :class="`is-${item.tone}`">{{ item.status }}</span>
      </div>
      <div v-if="item.progress !== null" class="genui-progress-track">
        <div class="genui-progress-fill" :class="`is-${item.tone}`" :style="{ width: `${Math.max(0, Math.min(100, item.progress))}%` }" />
      </div>
      <div v-if="item.note || item.owner || item.due" class="genui-step-detail">
        <span v-if="item.owner">{{ item.owner }}</span>
        <span v-if="item.due"> · {{ item.due }}</span>
        <span v-if="item.note">{{ item.owner || item.due ? ' · ' : '' }}{{ item.note }}</span>
      </div>
    </div>
  </div>

  <div v-else-if="node.type === 'Plan'" class="genui-plan">
    <ol class="genui-steps">
      <li v-for="(st, idx) in planSteps" :key="idx" class="genui-step">
        <span class="genui-step-num">{{ idx + 1 }}</span>
        <div class="genui-step-body">
          <div class="genui-step-title">
            <span>{{ st.title }}</span>
            <span v-if="st.risk" class="genui-badge" :class="`is-${severityTone(st.risk)}`">{{ st.risk }}</span>
            <span v-if="st.estimate" class="genui-badge is-neutral">{{ st.estimate }}</span>
          </div>
          <div v-if="st.detail" class="genui-step-detail">{{ st.detail }}</div>
          <div v-if="st.files.length" class="genui-plan-files">
            <code v-for="(file, fIdx) in st.files" :key="fIdx">{{ file }}</code>
          </div>
        </div>
      </li>
    </ol>
    <div class="genui-actions-row">
      <button type="button" class="genui-btn is-primary" :disabled="runtime.disabled.value" @click="onPlanApprove">
        {{ asText(p.submit, t('ai.genuiApprovePlan')) }}
      </button>
    </div>
  </div>

  <div v-else-if="node.type === 'Diff'" class="genui-code">
    <pre class="genui-diff-pre"><span v-for="(dl, idx) in diffLines" :key="idx" class="genui-diff-line" :class="dl.cls">{{ dl.line }}</span></pre>
  </div>

  <details v-else-if="node.type === 'Json'" class="genui-details" open>
    <summary class="genui-details-summary">{{ asText(p.label, 'JSON') }}</summary>
    <pre class="genui-code-pre">{{ jsonFormatted }}</pre>
  </details>

  <!-- Inputs -->
  <label v-else-if="node.type === 'Slider' && binding" class="genui-field">
    <div class="genui-field-head">
      <span>{{ asText(p.label) }}</span>
      <span class="genui-field-val">{{ asNum(binding.value, 0) }}</span>
    </div>
    <input
      type="range"
      class="genui-range"
      :min="asNum(p.min, 0)"
      :max="asNum(p.max, 100)"
      :step="asOptNum(p.step) ?? 1"
      :value="asNum(binding.value, 0)"
      @input="updateBinding(Number(($event.target as HTMLInputElement).value))"
    />
  </label>

  <div v-else-if="node.type === 'Stepper' && binding" class="genui-field">
    <span v-if="asText(p.label)" class="genui-field-label">{{ asText(p.label) }}</span>
    <div class="genui-stepper">
      <button type="button" class="genui-btn is-secondary" @click="stepNumber(-(asOptNum(p.step) ?? 1))">−</button>
      <span class="genui-stepper-val">{{ asNum(binding.value, 0) }}</span>
      <button type="button" class="genui-btn is-secondary" @click="stepNumber(asOptNum(p.step) ?? 1)">+</button>
    </div>
  </div>

  <label v-else-if="node.type === 'Toggle' && binding" class="genui-toggle">
    <input
      type="checkbox"
      :checked="asBool(binding.value)"
      @change="updateBinding(($event.target as HTMLInputElement).checked)"
    />
    <span>{{ asText(p.label) }}</span>
  </label>

  <div v-else-if="(node.type === 'Choice' || node.type === 'Radio') && binding" class="genui-field">
    <span v-if="asText(p.label)" class="genui-field-label">{{ asText(p.label) }}</span>
    <div class="genui-choice-group" :class="{ 'is-vertical': node.type === 'Radio' }">
      <button
        v-for="opt in options"
        :key="opt.value"
        type="button"
        class="genui-choice-btn"
        :class="{ active: asText(binding.value) === opt.value }"
        :aria-pressed="asText(binding.value) === opt.value"
        @click="updateBinding(opt.value)"
      >
        <span>{{ opt.label }}</span>
        <small v-if="opt.detail">{{ opt.detail }}</small>
      </button>
    </div>
  </div>

  <label v-else-if="node.type === 'Select' && binding" class="genui-field">
    <span v-if="asText(p.label)" class="genui-field-label">{{ asText(p.label) }}</span>
    <select
      class="genui-input"
      :value="asText(binding.value)"
      @change="updateBinding(($event.target as HTMLSelectElement).value)"
    >
      <option v-for="opt in options" :key="opt.value" :value="opt.value">{{ opt.label }}</option>
    </select>
  </label>

  <div v-else-if="node.type === 'Checklist' && binding" class="genui-field">
    <span v-if="asText(p.label)" class="genui-field-label">{{ asText(p.label) }}</span>
    <div class="genui-checklist">
      <label v-for="opt in options" :key="opt.value" class="genui-toggle">
        <input
          type="checkbox"
          :checked="checklistSelected.includes(opt.value)"
          @change="toggleChecklist(opt.value)"
        />
        <span>{{ opt.label }}</span>
      </label>
    </div>
  </div>

  <label v-else-if="node.type === 'Input' && binding" class="genui-field">
    <span v-if="asText(p.label)" class="genui-field-label">{{ asText(p.label) }}</span>
    <input
      type="text"
      class="genui-input"
      :value="asText(binding.value)"
      :placeholder="asText(p.placeholder)"
      @input="updateBinding(($event.target as HTMLInputElement).value)"
    />
  </label>

  <label v-else-if="node.type === 'TextArea' && binding" class="genui-field">
    <span v-if="asText(p.label)" class="genui-field-label">{{ asText(p.label) }}</span>
    <textarea
      class="genui-input genui-textarea"
      rows="3"
      :value="asText(binding.value)"
      :placeholder="asText(p.placeholder)"
      @input="updateBinding(($event.target as HTMLTextAreaElement).value)"
    />
  </label>

  <label v-else-if="node.type === 'DateInput' && binding" class="genui-field">
    <span v-if="asText(p.label)" class="genui-field-label">{{ asText(p.label) }}</span>
    <input
      type="date"
      class="genui-input"
      :value="asText(binding.value)"
      @input="updateBinding(($event.target as HTMLInputElement).value)"
    />
  </label>

  <div v-else-if="node.type === 'Rating' && binding" class="genui-field">
    <span v-if="asText(p.label)" class="genui-field-label">{{ asText(p.label) }}</span>
    <div class="genui-rating">
      <button
        v-for="n in (asOptNum(p.max) ?? 5)"
        :key="n"
        type="button"
        class="genui-star-btn"
        :class="{ active: n <= asNum(binding.value, 0) }"
        @click="updateBinding(n)"
      >★</button>
    </div>
  </div>

  <button
    v-else-if="node.type === 'Button'"
    type="button"
    class="genui-btn"
    :class="`is-${asText(p.variant, 'secondary')}`"
    :disabled="runtime.disabled.value"
    @click="onButtonClick"
  >{{ asText(p.label) }}</button>

  <form v-else-if="node.type === 'Form'" class="genui-form" @submit.prevent="onFormSubmit">
    <GenUINode v-for="child in children" :key="child.key" :node="child" />
    <div class="genui-actions-row">
      <button type="submit" class="genui-btn is-primary" :disabled="runtime.disabled.value">
        {{ asText(p.submit, t('ai.genuiSubmit')) }}
      </button>
    </div>
  </form>

  <div v-else-if="node.type === 'FollowUps'" class="genui-followups">
    <button
      v-for="(prompt, idx) in asList(p.prompts).map(v => asText(v)).filter(Boolean)"
      :key="idx"
      type="button"
      class="genui-followup-chip"
      :disabled="runtime.disabled.value"
      @click="runtime.send(prompt)"
    >{{ prompt }}</button>
  </div>

  <!-- Graceful fallback for any other catalog component -->
  <div v-else class="genui-callout is-neutral">
    <strong class="genui-callout-title">{{ node.type }}</strong>
    <div v-if="children.length" class="genui-stack">
      <GenUINode v-for="child in children" :key="child.key" :node="child" />
    </div>
    <pre v-else class="genui-code-pre">{{ JSON.stringify(p, null, 2) }}</pre>
  </div>
</template>
