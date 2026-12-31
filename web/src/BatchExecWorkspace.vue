<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, reactive, ref, watch } from 'vue'
import { display, formatDate, msg, t } from './i18n'
import { confirmAction } from './confirm'
import { readQueryParam, writeQueryParams } from './url-query'
import Pagination from './Pagination.vue'
import { useServerPage, watchPageScroll } from './pagination'
import type { TargetOption } from './api'
import type { TunnelOption } from './tunnels'
import {
  cancelBatchRun,
  deleteBatchJob,
  deleteBatchRun,
  getBatchExecSummary,
  getBatchRunDetail,
  previewBatchCron,
  runBatchJobNow,
  saveBatchJob,
  setBatchJobEnabled,
  type BatchExecSummary,
  type BatchIntervalUnit,
  type BatchJob,
  type BatchJobInput,
  type BatchRun,
  type BatchRunItem,
  type BatchRunStatus,
  type BatchScheduleKind,
  type BatchScriptType,
  type BatchTargetMode,
  type BatchTunnelMode,
} from './batch-exec-api'

const props = defineProps<{
  active: boolean
  targets: TargetOption[]
  tunnels: TunnelOption[]
}>()

const emit = defineEmits<{
  (e: 'summary-change', summary: BatchExecSummary): void
}>()

const initialSubTab = readQueryParam('batch_tab')
const subTab = ref<'jobs' | 'runs'>(initialSubTab === 'runs' ? 'runs' : 'jobs')

const jobSearch = ref(readQueryParam('bj_q'))
const jobScriptFilter = ref(readQueryParam('bj_st'))
const jobRepeatFilter = ref(readQueryParam('bj_rep'))

const runSearch = ref(readQueryParam('br_q'))
const runJobFilter = ref(readQueryParam('br_job'))
const runStatusFilter = ref(readQueryParam('br_st'))

watch([subTab, jobSearch, jobScriptFilter, jobRepeatFilter, runSearch, runJobFilter, runStatusFilter], () => {
  if (!props.active) return
  writeQueryParams({
    batch_tab: subTab.value === 'runs' ? 'runs' : '',
    bj_q: jobSearch.value.trim(),
    bj_st: jobScriptFilter.value,
    bj_rep: jobRepeatFilter.value,
    br_q: runSearch.value.trim(),
    br_job: runJobFilter.value,
    br_st: runStatusFilter.value,
  })
})

const summary = ref<BatchExecSummary>({
  total_jobs: 0,
  scheduled_jobs: 0,
  running_runs: 0,
  total_runs: 0,
  recent_failed_runs: 0,
})

const jobList = useServerPage<BatchJob>('/batch-exec/jobs', () => ({
  q: jobSearch.value.trim(),
  script_type: jobScriptFilter.value,
  repeat: jobRepeatFilter.value,
}))

const runList = useServerPage<BatchRun>('/batch-exec/runs', () => ({
  q: runSearch.value.trim(),
  job_id: runJobFilter.value,
  status: runStatusFilter.value,
}))

const jobScroll = ref<HTMLElement>()
const runScroll = ref<HTMLElement>()
watchPageScroll(jobList, jobScroll)
watchPageScroll(runList, runScroll)

const busy = ref('')
const pageError = ref('')

// Job Editor Dialog
const editorDialog = ref<HTMLDialogElement>()
const editingJobID = ref('')
const editorError = ref('')
const targetPickerSearch = ref('')
const tunnelPickerSearch = ref('')
const cronPreviewTimes = ref<string[]>([])
const cronPreviewError = ref('')
let cronPreviewTimer: ReturnType<typeof setTimeout> | undefined

const form = reactive<{
  name: string
  description: string
  script_type: BatchScriptType
  script_content: string
  target_mode: BatchTargetMode
  target_tags: string[]
  target_ids: string[]
  tunnel_mode: BatchTunnelMode
  tunnel_ids: string[]
  repeat_enabled: boolean
  schedule_kind: BatchScheduleKind
  interval_value: number
  interval_unit: BatchIntervalUnit
  cron_expr: string
  timeout_seconds: number
  max_concurrency: number
  enabled: boolean
}>({
  name: '',
  description: '',
  script_type: 'sh',
  script_content: '',
  target_mode: 'all',
  target_tags: [],
  target_ids: [],
  tunnel_mode: 'none',
  tunnel_ids: [],
  repeat_enabled: false,
  schedule_kind: 'interval',
  interval_value: 60,
  interval_unit: 'minute',
  cron_expr: '0 2 * * *',
  timeout_seconds: 60,
  max_concurrency: 5,
  enabled: true,
})

// Run Detail Dialog
const runDialog = ref<HTMLDialogElement>()
const activeRun = ref<BatchRun | null>(null)
const selectedItemID = ref('')
const runDetailLoading = ref(false)
const runDetailError = ref('')
const copiedOutput = ref(false)
let copiedOutputTimer: ReturnType<typeof setTimeout> | undefined
let runDetailPollTimer: ReturnType<typeof setInterval> | undefined
let runsListPollTimer: ReturnType<typeof setInterval> | undefined

const availableTags = computed(() => {
  const set = new Set<string>()
  for (const item of props.targets) {
    for (const tag of item.tags || []) {
      const cleaned = tag.trim()
      if (cleaned) set.add(cleaned)
    }
  }
  return Array.from(set).sort((a, b) => a.localeCompare(b))
})

const filteredTargetOptions = computed(() => {
  const q = targetPickerSearch.value.trim().toLowerCase()
  if (!q) return props.targets
  return props.targets.filter(item =>
    item.name.toLowerCase().includes(q) ||
    item.host.toLowerCase().includes(q) ||
    (item.tags || []).some(tag => tag.toLowerCase().includes(q)),
  )
})

const filteredTunnelOptions = computed(() => {
  const q = tunnelPickerSearch.value.trim().toLowerCase()
  if (!q) return props.tunnels
  return props.tunnels.filter(item => item.name.toLowerCase().includes(q))
})

const enabledTargetCount = computed(() => props.targets.filter(item => item.enabled).length)
const onlineTunnelCount = computed(() => props.tunnels.filter(item => item.enabled && item.online).length)

const matchedTagTargetCount = computed(() => {
  if (!form.target_tags.length) return 0
  const set = new Set(form.target_tags)
  return props.targets.filter(item => item.enabled && (item.tags || []).some(tag => set.has(tag))).length
})

const selectedRunItem = computed<BatchRunItem | null>(() => {
  const items = activeRun.value?.items || []
  if (!items.length) return null
  return items.find(item => item.id === selectedItemID.value) || items[0]
})

const activeRunCompletedCount = computed(() => {
  const r = activeRun.value
  if (!r) return 0
  return r.success_count + r.failed_count + r.canceled_count
})

const scriptPlaceholder = computed(() => {
  if (form.script_type === 'python') {
    return 'import platform\nprint(platform.node(), platform.system())'
  }
  if (form.script_type === 'powershell') {
    return 'Write-Output "$env:COMPUTERNAME $(Get-Date -Format o)"'
  }
  return 'hostname && uptime'
})

const cronPresets = computed(() => [
  { label: t('batchExec.presetEvery15m'), expr: '*/15 * * * *' },
  { label: t('batchExec.presetHourly'), expr: '0 * * * *' },
  { label: t('batchExec.presetDaily2am'), expr: '0 2 * * *' },
  { label: t('batchExec.presetWeeklyMon'), expr: '0 3 * * 1' },
])

function message(err: unknown): string {
  return err instanceof Error ? err.message : msg('text.e113c7d13e87')
}

function scriptTypeLabel(kind: BatchScriptType): string {
  if (kind === 'python') return 'Python'
  if (kind === 'powershell') return 'PowerShell'
  return 'Shell'
}

function runStatusLabel(status: BatchRunStatus | ''): string {
  switch (status) {
    case 'running': return t('batchExec.statusRunning')
    case 'completed': return t('batchExec.statusCompleted')
    case 'partial': return t('batchExec.statusPartial')
    case 'failed': return t('batchExec.statusFailed')
    case 'canceled': return t('batchExec.statusCanceled')
    default: return '—'
  }
}

function runStatusTone(status: BatchRunStatus | ''): string {
  switch (status) {
    case 'running': return 'is-running'
    case 'completed': return 'is-success'
    case 'partial': return 'is-warn'
    case 'failed': return 'is-danger'
    case 'canceled': return 'is-neutral'
    default: return 'is-neutral'
  }
}

function itemStatusLabel(status: BatchRunItem['status']): string {
  switch (status) {
    case 'pending': return t('batchExec.itemPending')
    case 'running': return t('batchExec.itemRunning')
    case 'success': return t('batchExec.itemSuccess')
    case 'failed': return t('batchExec.itemFailed')
    case 'timeout': return t('batchExec.itemTimeout')
    case 'canceled': return t('batchExec.itemCanceled')
    default: return status
  }
}

function itemStatusTone(status: BatchRunItem['status']): string {
  switch (status) {
    case 'running': return 'is-running'
    case 'success': return 'is-success'
    case 'failed':
    case 'timeout': return 'is-danger'
    default: return 'is-neutral'
  }
}

function formatDuration(ms: number): string {
  if (!ms || ms < 0) return '—'
  if (ms < 1000) return `${ms} ms`
  const sec = ms / 1000
  if (sec < 60) return `${sec.toFixed(1)} s`
  const min = Math.floor(sec / 60)
  const rem = Math.round(sec % 60)
  return `${min}m ${rem}s`
}

function runDurationText(run: BatchRun): string {
  if (!run.started_at) return '—'
  const start = new Date(run.started_at).getTime()
  const end = run.finished_at ? new Date(run.finished_at).getTime() : Date.now()
  if (Number.isNaN(start) || Number.isNaN(end) || end < start) return '—'
  return formatDuration(end - start)
}

function formatScopeSummary(job: BatchJob): string {
  const parts: string[] = []
  if (job.target_mode === 'all') {
    parts.push(t('batchExec.scopeAllTargets'))
  } else if (job.target_mode === 'tags') {
    parts.push(t('batchExec.scopeTagsSummary', [job.target_tags.join(', ')]))
  } else if (job.target_mode === 'ids') {
    parts.push(t('batchExec.scopeTargetIdsSummary', [String(job.target_ids.length)]))
  }
  if (job.tunnel_mode === 'all') {
    parts.push(t('batchExec.scopeAllTunnels'))
  } else if (job.tunnel_mode === 'ids') {
    parts.push(t('batchExec.scopeTunnelIdsSummary', [String(job.tunnel_ids.length)]))
  }
  return parts.join(' + ') || '—'
}

function formatScheduleSummary(job: BatchJob): string {
  if (!job.repeat_enabled) return t('batchExec.repeatOff')
  if (job.schedule_kind === 'cron') {
    return `Cron: ${job.cron_expr || ''}`
  }
  const unitKey = job.interval_unit === 'day'
    ? 'batchExec.unitDay'
    : job.interval_unit === 'hour'
      ? 'batchExec.unitHour'
      : 'batchExec.unitMinute'
  return t('batchExec.everyInterval', [String(job.interval_value), t(unitKey)])
}

async function refreshSummary() {
  try {
    const res = await getBatchExecSummary()
    summary.value = res
    emit('summary-change', res)
  } catch { /* non-blocking */ }
}

async function refresh(background = false) {
  pageError.value = ''
  await Promise.all([
    refreshSummary(),
    subTab.value === 'jobs'
      ? (background ? jobList.refresh() : jobList.load())
      : (background ? runList.refresh() : runList.load()),
  ])
}

let filterTimer: ReturnType<typeof setTimeout> | undefined
watch([jobSearch, jobScriptFilter, jobRepeatFilter], () => {
  if (!props.active || subTab.value !== 'jobs') return
  clearTimeout(filterTimer)
  filterTimer = setTimeout(() => { void jobList.load(1) }, 160)
})

watch([runSearch, runJobFilter, runStatusFilter], () => {
  if (!props.active || subTab.value !== 'runs') return
  clearTimeout(filterTimer)
  filterTimer = setTimeout(() => { void runList.load(1) }, 160)
})

watch(() => props.active, (active) => {
  if (active) {
    void refresh(false)
    if (!jobList.loaded) void jobList.load(1)
    if (subTab.value === 'runs' && !runList.loaded) void runList.load(1)
    syncRunsPolling()
  } else {
    stopRunsPolling()
    stopRunDetailPolling()
  }
}, { immediate: true })

watch(subTab, (next) => {
  if (!props.active) return
  if (next === 'jobs') {
    void jobList.load()
  } else {
    void runList.load()
  }
  syncRunsPolling()
})

function syncRunsPolling() {
  const shouldPoll = props.active && (
    summary.value.running_runs > 0 ||
    runList.items.some(item => item.status === 'running') ||
    jobList.items.some(item => item.last_run_status === 'running')
  )
  if (shouldPoll && !runsListPollTimer) {
    runsListPollTimer = setInterval(() => {
      void refreshSummary()
      if (subTab.value === 'runs') {
        void runList.refresh()
      } else {
        void jobList.refresh()
      }
    }, 2000)
  } else if (!shouldPoll && runsListPollTimer) {
    stopRunsPolling()
  }
}

function stopRunsPolling() {
  if (runsListPollTimer) {
    clearInterval(runsListPollTimer)
    runsListPollTimer = undefined
  }
}

watch(
  () => [summary.value.running_runs, runList.items.map(r => r.status).join(','), jobList.items.map(j => j.last_run_status).join(',')],
  () => { syncRunsPolling() },
)

function openCreateJob() {
  editingJobID.value = ''
  editorError.value = ''
  targetPickerSearch.value = ''
  tunnelPickerSearch.value = ''
  Object.assign(form, {
    name: '',
    description: '',
    script_type: 'sh' as BatchScriptType,
    script_content: '',
    target_mode: props.targets.length > 0 ? 'all' : (props.tunnels.length > 0 ? 'none' : 'all'),
    target_tags: [],
    target_ids: [],
    tunnel_mode: props.targets.length === 0 && props.tunnels.length > 0 ? 'all' : 'none',
    tunnel_ids: [],
    repeat_enabled: false,
    schedule_kind: 'interval' as BatchScheduleKind,
    interval_value: 60,
    interval_unit: 'minute' as BatchIntervalUnit,
    cron_expr: '0 2 * * *',
    timeout_seconds: 60,
    max_concurrency: 5,
    enabled: true,
  })
  cronPreviewTimes.value = []
  cronPreviewError.value = ''
  editorDialog.value?.showModal()
}

function openEditJob(job: BatchJob) {
  editingJobID.value = job.id
  editorError.value = ''
  targetPickerSearch.value = ''
  tunnelPickerSearch.value = ''
  Object.assign(form, {
    name: job.name,
    description: job.description || '',
    script_type: job.script_type,
    script_content: job.script_content,
    target_mode: job.target_mode,
    target_tags: [...(job.target_tags || [])],
    target_ids: [...(job.target_ids || [])],
    tunnel_mode: job.tunnel_mode || 'none',
    tunnel_ids: [...(job.tunnel_ids || [])],
    repeat_enabled: job.repeat_enabled,
    schedule_kind: job.schedule_kind || 'interval',
    interval_value: job.interval_value || 60,
    interval_unit: job.interval_unit || 'minute',
    cron_expr: job.cron_expr || '0 2 * * *',
    timeout_seconds: job.timeout_seconds || 60,
    max_concurrency: job.max_concurrency || 5,
    enabled: job.enabled,
  })
  cronPreviewTimes.value = []
  cronPreviewError.value = ''
  if (form.repeat_enabled && form.schedule_kind === 'cron') {
    scheduleCronPreview()
  }
  editorDialog.value?.showModal()
}

function closeEditor() {
  if (busy.value === 'save') return
  editorDialog.value?.close()
}

function toggleArrayItem(list: string[], value: string) {
  const idx = list.indexOf(value)
  if (idx >= 0) list.splice(idx, 1)
  else list.push(value)
}

function applyCronPreset(expr: string) {
  form.cron_expr = expr
  scheduleCronPreview()
}

function scheduleCronPreview() {
  clearTimeout(cronPreviewTimer)
  if (!form.repeat_enabled || form.schedule_kind !== 'cron') {
    cronPreviewTimes.value = []
    cronPreviewError.value = ''
    return
  }
  const expr = form.cron_expr.trim()
  if (!expr) {
    cronPreviewTimes.value = []
    cronPreviewError.value = ''
    return
  }
  cronPreviewTimer = setTimeout(async () => {
    try {
      const res = await previewBatchCron(expr)
      if (form.cron_expr.trim() === expr) {
        cronPreviewTimes.value = res.next_runs || []
        cronPreviewError.value = ''
      }
    } catch (err) {
      if (form.cron_expr.trim() === expr) {
        cronPreviewTimes.value = []
        cronPreviewError.value = message(err)
      }
    }
  }, 220)
}

watch(() => [form.repeat_enabled, form.schedule_kind, form.cron_expr], () => {
  if (editorDialog.value?.open) scheduleCronPreview()
})

function handleScriptTab(event: KeyboardEvent) {
  if (event.key !== 'Tab') return
  event.preventDefault()
  const el = event.target as HTMLTextAreaElement
  const start = el.selectionStart
  const end = el.selectionEnd
  form.script_content = form.script_content.slice(0, start) + '  ' + form.script_content.slice(end)
  void nextTick(() => {
    el.selectionStart = el.selectionEnd = start + 2
  })
}

async function submitJob() {
  if (busy.value) return
  editorError.value = ''
  busy.value = 'save'
  try {
    const payload: BatchJobInput = {
      id: editingJobID.value || undefined,
      name: form.name.trim(),
      description: form.description.trim(),
      script_type: form.script_type,
      script_content: form.script_content,
      target_mode: form.target_mode,
      target_tags: form.target_mode === 'tags' ? form.target_tags : [],
      target_ids: form.target_mode === 'ids' ? form.target_ids : [],
      tunnel_mode: form.tunnel_mode,
      tunnel_ids: form.tunnel_mode === 'ids' ? form.tunnel_ids : [],
      repeat_enabled: form.repeat_enabled,
      schedule_kind: form.schedule_kind,
      interval_value: Number(form.interval_value) || 60,
      interval_unit: form.interval_unit,
      cron_expr: form.schedule_kind === 'cron' ? form.cron_expr.trim() : '',
      timeout_seconds: Number(form.timeout_seconds) || 60,
      max_concurrency: Number(form.max_concurrency) || 5,
      enabled: form.enabled,
    }
    await saveBatchJob(payload)
    editorDialog.value?.close()
    await Promise.all([jobList.load(editingJobID.value ? jobList.page : 1), refreshSummary()])
  } catch (err) {
    editorError.value = message(err)
  } finally {
    busy.value = ''
  }
}

async function toggleEnabled(job: BatchJob) {
  if (busy.value) return
  busy.value = `toggle:${job.id}`
  pageError.value = ''
  try {
    const updated = await setBatchJobEnabled(job.id, !job.enabled)
    const idx = jobList.items.findIndex(item => item.id === job.id)
    if (idx >= 0) jobList.items[idx] = updated
    await refreshSummary()
  } catch (err) {
    pageError.value = message(err)
  } finally {
    busy.value = ''
  }
}

async function removeJob(job: BatchJob) {
  if (busy.value) return
  const ok = await confirmAction(t('batchExec.deleteJobConfirm', [job.name]), {
    title: t('batchExec.deleteJobTitle'),
    confirmText: t('text.2f9daa828907'),
    danger: true,
  })
  if (!ok) return
  busy.value = `delete:${job.id}`
  pageError.value = ''
  try {
    await deleteBatchJob(job.id)
    await Promise.all([jobList.load(), refreshSummary()])
  } catch (err) {
    pageError.value = message(err)
  } finally {
    busy.value = ''
  }
}

async function triggerRunNow(job: BatchJob) {
  if (busy.value) return
  busy.value = `run:${job.id}`
  pageError.value = ''
  try {
    const started = await runBatchJobNow(job.id)
    await openRunDetail(started.id, started)
    void Promise.all([refreshSummary(), jobList.refresh(), runList.loaded ? runList.refresh() : Promise.resolve()])
  } catch (err) {
    pageError.value = message(err)
  } finally {
    busy.value = ''
  }
}

function stopRunDetailPolling() {
  if (runDetailPollTimer) {
    clearInterval(runDetailPollTimer)
    runDetailPollTimer = undefined
  }
}

async function fetchRunDetail(runID: string, initial = false) {
  if (initial) runDetailLoading.value = true
  try {
    const detail = await getBatchRunDetail(runID)
    activeRun.value = detail
    runDetailError.value = ''
    if (!selectedItemID.value || !(detail.items || []).some(i => i.id === selectedItemID.value)) {
      selectedItemID.value = detail.items?.[0]?.id || ''
    }
    if (detail.status !== 'running') {
      stopRunDetailPolling()
      void Promise.all([refreshSummary(), jobList.loaded ? jobList.refresh() : Promise.resolve(), runList.loaded ? runList.refresh() : Promise.resolve()])
    }
  } catch (err) {
    runDetailError.value = message(err)
    stopRunDetailPolling()
  } finally {
    if (initial) runDetailLoading.value = false
  }
}

async function openRunDetail(runID: string, seed?: BatchRun) {
  stopRunDetailPolling()
  runDetailError.value = ''
  copiedOutput.value = false
  if (seed) {
    activeRun.value = seed
    selectedItemID.value = seed.items?.[0]?.id || ''
  } else {
    activeRun.value = null
    selectedItemID.value = ''
  }
  await nextTick()
  if (runDialog.value && !runDialog.value.open) {
    runDialog.value.showModal()
  }
  await fetchRunDetail(runID, !seed)
  if (activeRun.value?.status === 'running') {
    runDetailPollTimer = setInterval(() => {
      if (runDialog.value?.open && activeRun.value?.id === runID) {
        void fetchRunDetail(runID, false)
      } else {
        stopRunDetailPolling()
      }
    }, 1000)
  }
}

function closeRunDetail() {
  stopRunDetailPolling()
  runDialog.value?.close()
}

async function cancelActiveRun(runID: string) {
  if (busy.value) return
  busy.value = `cancel:${runID}`
  pageError.value = ''
  runDetailError.value = ''
  try {
    const updated = await cancelBatchRun(runID)
    if (activeRun.value?.id === runID) {
      activeRun.value = updated
    }
    await Promise.all([
      refreshSummary(),
      runList.loaded ? runList.refresh() : Promise.resolve(),
      jobList.loaded ? jobList.refresh() : Promise.resolve(),
    ])
  } catch (err) {
    if (runDialog.value?.open) runDetailError.value = message(err)
    else pageError.value = message(err)
  } finally {
    busy.value = ''
  }
}

async function removeRun(run: BatchRun) {
  if (busy.value) return
  const ok = await confirmAction(t('batchExec.deleteRunConfirm', [run.job_name]), {
    title: t('batchExec.deleteRunTitle'),
    confirmText: t('text.2f9daa828907'),
    danger: true,
  })
  if (!ok) return
  busy.value = `delrun:${run.id}`
  pageError.value = ''
  try {
    await deleteBatchRun(run.id)
    if (activeRun.value?.id === run.id) closeRunDetail()
    await Promise.all([runList.load(), refreshSummary()])
  } catch (err) {
    pageError.value = message(err)
  } finally {
    busy.value = ''
  }
}

async function copySelectedOutput() {
  const text = selectedRunItem.value?.output || ''
  if (!text) return
  try {
    await navigator.clipboard.writeText(text)
    copiedOutput.value = true
    clearTimeout(copiedOutputTimer)
    copiedOutputTimer = setTimeout(() => { copiedOutput.value = false }, 2000)
  } catch { /* ignore */ }
}

function filterRunsByJob(jobID: string) {
  runJobFilter.value = jobID
  subTab.value = 'runs'
}

onBeforeUnmount(() => {
  clearTimeout(filterTimer)
  clearTimeout(cronPreviewTimer)
  clearTimeout(copiedOutputTimer)
  stopRunsPolling()
  stopRunDetailPolling()
})

defineExpose({ refresh })
</script>

<template>
  <section v-if="active" class="batch-workspace">
    <div class="page-heading">
      <div>
        <h1>{{ t('batchExec.title') }}</h1>
      </div>
      <div class="page-heading-actions">
        <button type="button" class="primary" data-batch-create-btn @click="openCreateJob">
          {{ t('batchExec.createJob') }}
        </button>
      </div>
    </div>

    <div class="batch-tabs" role="tablist" :aria-label="t('batchExec.title')">
      <button
        type="button"
        role="tab"
        class="batch-tab-btn"
        :class="{ active: subTab === 'jobs' }"
        :aria-selected="subTab === 'jobs'"
        data-batch-tab="jobs"
        @click="subTab = 'jobs'"
      >
        <span>{{ t('batchExec.jobsTab') }}</span>
        <span class="batch-tab-count">{{ display(summary.total_jobs) }}</span>
      </button>
      <button
        type="button"
        role="tab"
        class="batch-tab-btn"
        :class="{ active: subTab === 'runs' }"
        :aria-selected="subTab === 'runs'"
        data-batch-tab="runs"
        @click="subTab = 'runs'"
      >
        <span>{{ t('batchExec.runsTab') }}</span>
        <span v-if="summary.running_runs > 0" class="batch-tab-running" data-batch-running-badge>
          {{ display(summary.running_runs) }}
        </span>
      </button>
    </div>

    <div v-if="pageError" class="notice notice-error" role="alert">
      <span>{{ display(pageError) }}</span>
      <button type="button" :aria-label="t('text.d301bc125833')" @click="pageError = ''">×</button>
    </div>

    <!-- Jobs Tab -->
    <section v-if="subTab === 'jobs'" class="connection-list">
      <div class="list-toolbar">
        <div><strong>{{ t('batchExec.jobsHeading') }}</strong></div>
        <div class="connection-filters">
          <span class="polished-select">
            <select v-model="jobScriptFilter" :aria-label="t('batchExec.scriptTypeLabel')">
              <option value="">{{ t('batchExec.allScripts') }}</option>
              <option value="sh">Shell (sh)</option>
              <option value="python">Python (python3)</option>
              <option value="powershell">PowerShell (Windows)</option>
            </select>
          </span>
          <span class="polished-select">
            <select v-model="jobRepeatFilter" :aria-label="t('batchExec.repeatFilterLabel')">
              <option value="">{{ t('batchExec.allSchedules') }}</option>
              <option value="repeat">{{ t('batchExec.repeatOn') }}</option>
              <option value="once">{{ t('batchExec.repeatOff') }}</option>
            </select>
          </span>
          <input
            v-model="jobSearch"
            class="search"
            :aria-label="t('batchExec.searchJobs')"
            :placeholder="t('batchExec.searchJobsPlaceholder')"
          />
        </div>
      </div>

      <div v-if="!jobList.loaded" class="table-skeleton" aria-busy="true">
        <div class="skeleton-row"></div>
        <div class="skeleton-row"></div>
        <div class="skeleton-row"></div>
      </div>
      <div v-else-if="jobList.items.length === 0 && !jobSearch && !jobScriptFilter && !jobRepeatFilter" class="empty-state">
        <h2>{{ t('batchExec.jobsEmptyTitle') }}</h2>
        <p class="muted">{{ t('batchExec.jobsEmptyHint') }}</p>
        <button type="button" class="primary" @click="openCreateJob">{{ t('batchExec.createJob') }}</button>
      </div>
      <div v-else-if="jobList.items.length === 0" class="empty-state">
        <p>{{ t('batchExec.jobsNoMatch') }}</p>
        <button type="button" @click="jobSearch = ''; jobScriptFilter = ''; jobRepeatFilter = ''">{{ t('text.ee32f25f7050') }}</button>
      </div>
      <div v-else ref="jobScroll" class="table-scroll">
        <table class="batch-table" data-batch-jobs-table>
          <thead>
            <tr>
              <th>{{ t('batchExec.colJobName') }}</th>
              <th>{{ t('batchExec.colScriptType') }}</th>
              <th>{{ t('batchExec.colScope') }}</th>
              <th>{{ t('batchExec.colSchedule') }}</th>
              <th>{{ t('batchExec.colLastRun') }}</th>
              <th>{{ t('batchExec.colEnabled') }}</th>
              <th class="actions-heading">{{ t('text.ed31fbb483ee') }}</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="job in jobList.items" :key="job.id" :data-batch-job-row="job.name">
              <td>
                <div class="batch-job-name-cell">
                  <strong>{{ display(job.name) }}</strong>
                  <small v-if="job.description" class="muted">{{ display(job.description) }}</small>
                </div>
              </td>
              <td>
                <span class="batch-script-pill">{{ scriptTypeLabel(job.script_type) }}</span>
              </td>
              <td>
                <span class="batch-scope-text">{{ display(formatScopeSummary(job)) }}</span>
              </td>
              <td>
                <div class="batch-schedule-cell">
                  <span>{{ display(formatScheduleSummary(job)) }}</span>
                  <small v-if="job.repeat_enabled && job.enabled && job.next_run_at" class="muted batch-num">
                    {{ t('batchExec.nextRunAt', [formatDate(job.next_run_at)]) }}
                  </small>
                </div>
              </td>
              <td>
                <div v-if="job.last_run_id" class="batch-lastrun-cell">
                  <button
                    type="button"
                    class="batch-status-link"
                    @click="openRunDetail(job.last_run_id)"
                  >
                    <span class="batch-status-pill" :class="runStatusTone(job.last_run_status || '')">
                      {{ runStatusLabel(job.last_run_status || '') }}
                    </span>
                  </button>
                  <small v-if="job.last_run_at" class="muted batch-num">{{ display(formatDate(job.last_run_at)) }}</small>
                </div>
                <span v-else class="muted">—</span>
              </td>
              <td>
                <label class="batch-switch-label" :title="job.enabled ? t('text.8a4ef3e48e4e') : t('text.bc5a87a757a5')">
                  <input
                    type="checkbox"
                    :checked="job.enabled"
                    :disabled="busy === `toggle:${job.id}`"
                    :aria-label="`${job.name} ${t('batchExec.colEnabled')}`"
                    @change="toggleEnabled(job)"
                  />
                </label>
              </td>
              <td>
                <div class="row-actions">
                  <button
                    type="button"
                    data-batch-run-now
                    :disabled="!!busy"
                    @click="triggerRunNow(job)"
                  >
                    {{ t('batchExec.runNow') }}
                  </button>
                  <button
                    type="button"
                    :disabled="!!busy"
                    @click="filterRunsByJob(job.id)"
                  >
                    {{ t('batchExec.viewHistory') }}
                  </button>
                  <button
                    type="button"
                    data-batch-edit-job
                    :disabled="!!busy"
                    @click="openEditJob(job)"
                  >
                    {{ t('text.051836569928') }}
                  </button>
                  <button
                    type="button"
                    class="danger-text"
                    data-batch-delete-job
                    :disabled="!!busy"
                    @click="removeJob(job)"
                  >
                    {{ t('text.2f9daa828907') }}
                  </button>
                </div>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
      <p v-if="jobList.error" class="error" role="alert">
        {{ display(jobList.error) }}
        <button type="button" @click="jobList.retry">{{ t('text.b8784c8dd563') }}</button>
      </p>
      <Pagination :label="t('batchExec.jobsTab')" v-bind="jobList" @change="jobList.change($event, jobScroll)" />
    </section>

    <!-- Runs Tab -->
    <section v-else class="connection-list">
      <div class="list-toolbar">
        <div><strong>{{ t('batchExec.runsHeading') }}</strong></div>
        <div class="connection-filters">
          <span class="polished-select">
            <select v-model="runJobFilter" :aria-label="t('batchExec.filterByJob')">
              <option value="">{{ t('batchExec.allJobs') }}</option>
              <option v-for="job in jobList.items" :key="job.id" :value="job.id">{{ display(job.name) }}</option>
            </select>
          </span>
          <span class="polished-select">
            <select v-model="runStatusFilter" :aria-label="t('batchExec.filterByStatus')">
              <option value="">{{ t('batchExec.allStatuses') }}</option>
              <option value="running">{{ t('batchExec.statusRunning') }}</option>
              <option value="completed">{{ t('batchExec.statusCompleted') }}</option>
              <option value="partial">{{ t('batchExec.statusPartial') }}</option>
              <option value="failed">{{ t('batchExec.statusFailed') }}</option>
              <option value="canceled">{{ t('batchExec.statusCanceled') }}</option>
            </select>
          </span>
          <input
            v-model="runSearch"
            class="search"
            :aria-label="t('batchExec.searchRuns')"
            :placeholder="t('batchExec.searchRunsPlaceholder')"
          />
        </div>
      </div>

      <div v-if="!runList.loaded" class="table-skeleton" aria-busy="true">
        <div class="skeleton-row"></div>
        <div class="skeleton-row"></div>
        <div class="skeleton-row"></div>
      </div>
      <div v-else-if="runList.items.length === 0 && !runSearch && !runJobFilter && !runStatusFilter" class="empty-state">
        <h2>{{ t('batchExec.runsEmptyTitle') }}</h2>
        <p class="muted">{{ t('batchExec.runsEmptyHint') }}</p>
      </div>
      <div v-else-if="runList.items.length === 0" class="empty-state">
        <p>{{ t('batchExec.runsNoMatch') }}</p>
        <button type="button" @click="runSearch = ''; runJobFilter = ''; runStatusFilter = ''">{{ t('text.ee32f25f7050') }}</button>
      </div>
      <div v-else ref="runScroll" class="table-scroll">
        <table class="batch-table batch-runs-table" data-batch-runs-table>
          <thead>
            <tr>
              <th>{{ t('batchExec.colJobName') }}</th>
              <th>{{ t('batchExec.colScriptType') }}</th>
              <th>{{ t('batchExec.colTrigger') }}</th>
              <th>{{ t('batchExec.colStatus') }}</th>
              <th class="batch-num-col">{{ t('batchExec.colHostsResult') }}</th>
              <th class="batch-num-col">{{ t('batchExec.colStartedAt') }}</th>
              <th class="batch-num-col">{{ t('batchExec.colDuration') }}</th>
              <th class="actions-heading">{{ t('text.ed31fbb483ee') }}</th>
            </tr>
          </thead>
          <tbody>
            <tr
              v-for="run in runList.items"
              :key="run.id"
              class="batch-clickable-row"
              :data-batch-run-row="run.id"
              @click="openRunDetail(run.id)"
            >
              <td>
                <strong>{{ display(run.job_name) }}</strong>
              </td>
              <td>
                <span class="batch-script-pill">{{ scriptTypeLabel(run.script_type) }}</span>
              </td>
              <td>
                <span class="muted">{{ run.trigger_type === 'scheduled' ? t('batchExec.triggerScheduled') : t('batchExec.triggerManual') }}</span>
              </td>
              <td>
                <span class="batch-status-pill" :class="runStatusTone(run.status)">
                  {{ runStatusLabel(run.status) }}
                </span>
              </td>
              <td class="batch-num-col batch-num">
                <span>{{ display(run.success_count) }} / {{ display(run.total_count) }}</span>
                <span v-if="run.failed_count > 0" class="batch-fail-count">
                  ({{ t('batchExec.failedCountShort', [String(run.failed_count)]) }})
                </span>
              </td>
              <td class="batch-num-col batch-num">
                {{ display(formatDate(run.started_at)) }}
              </td>
              <td class="batch-num-col batch-num">
                {{ display(runDurationText(run)) }}
              </td>
              <td @click.stop>
                <div class="row-actions">
                  <button type="button" data-batch-open-run @click="openRunDetail(run.id)">
                    {{ t('batchExec.viewDetail') }}
                  </button>
                  <button
                    v-if="run.status === 'running'"
                    type="button"
                    class="danger-text"
                    data-batch-cancel-run
                    :disabled="busy === `cancel:${run.id}`"
                    @click="cancelActiveRun(run.id)"
                  >
                    {{ t('batchExec.cancelRun') }}
                  </button>
                  <button
                    v-else
                    type="button"
                    class="danger-text"
                    data-batch-delete-run
                    :disabled="!!busy"
                    @click="removeRun(run)"
                  >
                    {{ t('text.2f9daa828907') }}
                  </button>
                </div>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
      <p v-if="runList.error" class="error" role="alert">
        {{ display(runList.error) }}
        <button type="button" @click="runList.retry">{{ t('text.b8784c8dd563') }}</button>
      </p>
      <Pagination :label="t('batchExec.runsTab')" v-bind="runList" @change="runList.change($event, runScroll)" />
    </section>

    <!-- Job Editor Dialog -->
    <dialog ref="editorDialog" class="batch-job-dialog" aria-labelledby="batch-job-dialog-title">
      <div class="dialog-heading">
        <h2 id="batch-job-dialog-title">
          {{ editingJobID ? t('batchExec.editJobTitle') : t('batchExec.createJobTitle') }}
        </h2>
        <button type="button" class="close-button" :aria-label="t('text.6709e98b7aab')" @click="closeEditor">×</button>
      </div>
      <form class="batch-job-form" @submit.prevent="submitJob">
        <div class="dialog-content batch-job-body">
          <div class="form-grid">
            <label>
              {{ t('batchExec.jobNameLabel') }}
              <input v-model="form.name" required maxlength="120" :placeholder="t('batchExec.jobNamePlaceholder')" data-batch-name-input />
            </label>
            <label>
              {{ t('batchExec.jobDescLabel') }}
              <input v-model="form.description" maxlength="500" :placeholder="t('batchExec.jobDescPlaceholder')" />
            </label>
          </div>

          <div class="batch-field-group">
            <span class="batch-field-label">{{ t('batchExec.scriptTypeLabel') }}</span>
            <div class="batch-segmented" role="radiogroup" :aria-label="t('batchExec.scriptTypeLabel')">
              <button
                type="button"
                role="radio"
                :aria-checked="form.script_type === 'sh'"
                :class="{ active: form.script_type === 'sh' }"
                data-batch-script-type="sh"
                @click="form.script_type = 'sh'"
              >Shell (sh)</button>
              <button
                type="button"
                role="radio"
                :aria-checked="form.script_type === 'python'"
                :class="{ active: form.script_type === 'python' }"
                data-batch-script-type="python"
                @click="form.script_type = 'python'"
              >Python (python3)</button>
              <button
                type="button"
                role="radio"
                :aria-checked="form.script_type === 'powershell'"
                :class="{ active: form.script_type === 'powershell' }"
                data-batch-script-type="powershell"
                @click="form.script_type = 'powershell'"
              >PowerShell (Windows)</button>
            </div>
          </div>

          <label>
            {{ t('batchExec.scriptContentLabel') }}
            <textarea
              v-model="form.script_content"
              class="batch-script-editor"
              rows="7"
              required
              spellcheck="false"
              :placeholder="scriptPlaceholder"
              data-batch-script-input
              @keydown="handleScriptTab"
            />
          </label>

          <!-- Target Scope -->
          <div class="batch-section-divider"></div>
          <div class="batch-field-group">
            <span class="batch-field-label">{{ t('batchExec.targetScopeLabel') }}</span>
            <div class="batch-segmented" role="radiogroup" :aria-label="t('batchExec.targetScopeLabel')">
              <button type="button" role="radio" :aria-checked="form.target_mode === 'none'" :class="{ active: form.target_mode === 'none' }" data-batch-target-mode="none" @click="form.target_mode = 'none'">{{ t('batchExec.modeNone') }}</button>
              <button type="button" role="radio" :aria-checked="form.target_mode === 'all'" :class="{ active: form.target_mode === 'all' }" data-batch-target-mode="all" @click="form.target_mode = 'all'">{{ t('batchExec.modeAllTargets', [String(enabledTargetCount)]) }}</button>
              <button type="button" role="radio" :aria-checked="form.target_mode === 'tags'" :class="{ active: form.target_mode === 'tags' }" data-batch-target-mode="tags" @click="form.target_mode = 'tags'">{{ t('batchExec.modeTags') }}</button>
              <button type="button" role="radio" :aria-checked="form.target_mode === 'ids'" :class="{ active: form.target_mode === 'ids' }" data-batch-target-mode="ids" @click="form.target_mode = 'ids'">{{ t('batchExec.modeTargetIds') }}</button>
            </div>

            <div v-if="form.target_mode === 'tags'" class="batch-picker-box">
              <div v-if="availableTags.length" class="batch-tag-checks">
                <label v-for="tag in availableTags" :key="tag" class="batch-check-pill" :class="{ checked: form.target_tags.includes(tag) }">
                  <input
                    type="checkbox"
                    :checked="form.target_tags.includes(tag)"
                    :data-batch-tag-option="tag"
                    @change="toggleArrayItem(form.target_tags, tag)"
                  />
                  <span>{{ display(tag) }}</span>
                </label>
              </div>
              <p v-else class="muted">{{ t('batchExec.noTagsAvailable') }}</p>
              <p v-if="form.target_tags.length" class="hint">{{ t('batchExec.matchedTagHosts', [String(matchedTagTargetCount)]) }}</p>
            </div>

            <div v-if="form.target_mode === 'ids'" class="batch-picker-box">
              <input
                v-if="targets.length > 6"
                v-model="targetPickerSearch"
                class="batch-picker-search"
                :placeholder="t('batchExec.searchHostsPlaceholder')"
              />
              <div v-if="filteredTargetOptions.length" class="batch-host-checks">
                <label v-for="item in filteredTargetOptions" :key="item.id" class="batch-host-option">
                  <input
                    type="checkbox"
                    :checked="form.target_ids.includes(item.id)"
                    :data-batch-target-option="item.id"
                    @change="toggleArrayItem(form.target_ids, item.id)"
                  />
                  <span class="batch-host-option-name">{{ display(item.name) }}</span>
                  <span class="batch-host-option-meta">{{ display(item.host) }}</span>
                  <span v-if="item.os_type === 'windows'" class="batch-os-tag">Windows</span>
                  <span v-if="!item.enabled" class="batch-disabled-tag">{{ t('text.bc5a87a757a5') }}</span>
                </label>
              </div>
              <p v-else class="muted">{{ t('batchExec.noHostsAvailable') }}</p>
            </div>
          </div>

          <!-- Tunnel Scope -->
          <div class="batch-field-group">
            <span class="batch-field-label">{{ t('batchExec.tunnelScopeLabel') }}</span>
            <div class="batch-segmented" role="radiogroup" :aria-label="t('batchExec.tunnelScopeLabel')">
              <button type="button" role="radio" :aria-checked="form.tunnel_mode === 'none'" :class="{ active: form.tunnel_mode === 'none' }" data-batch-tunnel-mode="none" @click="form.tunnel_mode = 'none'">{{ t('batchExec.modeNone') }}</button>
              <button type="button" role="radio" :aria-checked="form.tunnel_mode === 'all'" :class="{ active: form.tunnel_mode === 'all' }" data-batch-tunnel-mode="all" @click="form.tunnel_mode = 'all'">{{ t('batchExec.modeAllTunnels', [String(onlineTunnelCount)]) }}</button>
              <button type="button" role="radio" :aria-checked="form.tunnel_mode === 'ids'" :class="{ active: form.tunnel_mode === 'ids' }" data-batch-tunnel-mode="ids" @click="form.tunnel_mode = 'ids'">{{ t('batchExec.modeTunnelIds') }}</button>
            </div>

            <div v-if="form.tunnel_mode === 'ids'" class="batch-picker-box">
              <input
                v-if="tunnels.length > 6"
                v-model="tunnelPickerSearch"
                class="batch-picker-search"
                :placeholder="t('batchExec.searchTunnelsPlaceholder')"
              />
              <div v-if="filteredTunnelOptions.length" class="batch-host-checks">
                <label v-for="tun in filteredTunnelOptions" :key="tun.id" class="batch-host-option">
                  <input
                    type="checkbox"
                    :checked="form.tunnel_ids.includes(tun.id)"
                    :data-batch-tunnel-option="tun.id"
                    @change="toggleArrayItem(form.tunnel_ids, tun.id)"
                  />
                  <span class="batch-host-option-name">{{ display(tun.name) }}</span>
                  <span v-if="tun.os_type === 'windows'" class="batch-os-tag">Windows</span>
                  <span class="batch-tunnel-state" :class="{ online: tun.online }">
                    {{ tun.online ? t('tunnel.statusOnline') : t('tunnel.statusOffline') }}
                  </span>
                </label>
              </div>
              <p v-else class="muted">{{ t('batchExec.noTunnelsAvailable') }}</p>
            </div>
          </div>

          <!-- Schedule -->
          <div class="batch-section-divider"></div>
          <div class="batch-field-group">
            <label class="checkbox-label">
              <input v-model="form.repeat_enabled" type="checkbox" data-batch-repeat-toggle />
              <span>{{ t('batchExec.enableRepeatLabel') }}</span>
            </label>

            <template v-if="form.repeat_enabled">
              <div class="batch-segmented" role="radiogroup" :aria-label="t('batchExec.scheduleKindLabel')">
                <button type="button" role="radio" :aria-checked="form.schedule_kind === 'interval'" :class="{ active: form.schedule_kind === 'interval' }" data-batch-schedule-kind="interval" @click="form.schedule_kind = 'interval'">{{ t('batchExec.scheduleInterval') }}</button>
                <button type="button" role="radio" :aria-checked="form.schedule_kind === 'cron'" :class="{ active: form.schedule_kind === 'cron' }" data-batch-schedule-kind="cron" @click="form.schedule_kind = 'cron'">{{ t('batchExec.scheduleCron') }}</button>
              </div>

              <div v-if="form.schedule_kind === 'interval'" class="batch-interval-row">
                <span>{{ t('batchExec.everyPrefix') }}</span>
                <input
                  v-model.number="form.interval_value"
                  type="number"
                  min="1"
                  max="525600"
                  required
                  class="batch-interval-num"
                  data-batch-interval-value
                />
                <span class="polished-select">
                  <select v-model="form.interval_unit" :aria-label="t('batchExec.intervalUnitLabel')" data-batch-interval-unit>
                    <option value="minute">{{ t('batchExec.unitMinute') }}</option>
                    <option value="hour">{{ t('batchExec.unitHour') }}</option>
                    <option value="day">{{ t('batchExec.unitDay') }}</option>
                  </select>
                </span>
              </div>

              <div v-else class="batch-cron-box">
                <label>
                  {{ t('batchExec.cronExprLabel') }}
                  <input
                    v-model="form.cron_expr"
                    class="batch-mono-input"
                    required
                    placeholder="0 2 * * *"
                    data-batch-cron-input
                  />
                </label>
                <div class="batch-cron-presets">
                  <button
                    v-for="preset in cronPresets"
                    :key="preset.expr"
                    type="button"
                    class="batch-preset-btn"
                    @click="applyCronPreset(preset.expr)"
                  >
                    {{ display(preset.label) }}
                  </button>
                </div>
                <p v-if="cronPreviewError" class="error">{{ display(cronPreviewError) }}</p>
                <div v-else-if="cronPreviewTimes.length" class="batch-cron-preview">
                  <span class="muted">{{ t('batchExec.cronNextPreview') }}</span>
                  <span v-for="ts in cronPreviewTimes" :key="ts" class="batch-num">{{ display(formatDate(ts)) }}</span>
                </div>
              </div>
            </template>
          </div>

          <!-- Runtime Limits -->
          <div class="batch-section-divider"></div>
          <div class="form-grid">
            <label>
              {{ t('batchExec.timeoutLabel') }}
              <input v-model.number="form.timeout_seconds" type="number" min="5" max="3600" required data-batch-timeout-input />
            </label>
            <label>
              {{ t('batchExec.concurrencyLabel') }}
              <input v-model.number="form.max_concurrency" type="number" min="1" max="50" required data-batch-concurrency-input />
            </label>
          </div>

          <p v-if="editorError" class="error" role="alert">{{ display(editorError) }}</p>
        </div>

        <div class="dialog-footer">
          <button type="button" :disabled="busy === 'save'" @click="closeEditor">{{ t('text.2cd0f3be8738') }}</button>
          <button type="submit" class="primary" :disabled="busy === 'save'" data-batch-save-btn>
            {{ busy === 'save' ? t('text.7281e973958f') : t('batchExec.saveJob') }}
          </button>
        </div>
      </form>
    </dialog>

    <!-- Run Detail Dialog -->
    <dialog ref="runDialog" class="batch-run-dialog" aria-labelledby="batch-run-dialog-title" @close="stopRunDetailPolling">
      <div class="dialog-heading">
        <div class="batch-run-heading">
          <h2 id="batch-run-dialog-title">{{ display(activeRun?.job_name || t('batchExec.runDetailTitle')) }}</h2>
          <span v-if="activeRun" class="batch-status-pill" :class="runStatusTone(activeRun.status)" data-batch-detail-status>
            {{ runStatusLabel(activeRun.status) }}
          </span>
        </div>
        <div class="batch-run-heading-actions">
          <button
            v-if="activeRun?.status === 'running'"
            type="button"
            class="danger"
            data-batch-detail-cancel
            :disabled="busy === `cancel:${activeRun.id}`"
            @click="cancelActiveRun(activeRun.id)"
          >
            {{ t('batchExec.cancelRun') }}
          </button>
          <button type="button" class="close-button" :aria-label="t('text.6709e98b7aab')" @click="closeRunDetail">×</button>
        </div>
      </div>

      <div class="batch-run-body">
        <p v-if="runDetailError" class="error" role="alert">{{ display(runDetailError) }}</p>
        <div v-else-if="runDetailLoading && !activeRun" class="table-skeleton" aria-busy="true">
          <div class="skeleton-row"></div>
          <div class="skeleton-row"></div>
        </div>
        <template v-else-if="activeRun">
          <div class="batch-run-meta-bar">
            <span class="batch-script-pill">{{ scriptTypeLabel(activeRun.script_type) }}</span>
            <span class="batch-num">
              {{ t('batchExec.progressSummary', [
                String(activeRunCompletedCount),
                String(activeRun.total_count),
                String(activeRun.success_count),
                String(activeRun.failed_count),
              ]) }}
            </span>
            <span class="muted batch-num">{{ display(formatDate(activeRun.started_at)) }}</span>
            <span class="muted batch-num">{{ display(runDurationText(activeRun)) }}</span>
          </div>

          <details v-if="activeRun.script_content" class="batch-script-snapshot">
            <summary>{{ t('batchExec.viewExecutedScript') }}</summary>
            <pre class="batch-code-pre">{{ activeRun.script_content }}</pre>
          </details>

          <div class="batch-run-split">
            <div class="batch-run-hosts" role="listbox" :aria-label="t('batchExec.hostResultsList')">
              <button
                v-for="item in activeRun.items || []"
                :key="item.id"
                type="button"
                role="option"
                class="batch-host-item"
                :class="{ active: selectedRunItem?.id === item.id }"
                :aria-selected="selectedRunItem?.id === item.id"
                :data-batch-host-item="item.asset_name"
                @click="selectedItemID = item.id"
              >
                <div class="batch-host-item-top">
                  <span class="batch-host-item-name">{{ display(item.asset_name) }}</span>
                  <span class="batch-status-pill" :class="itemStatusTone(item.status)">
                    {{ itemStatusLabel(item.status) }}
                  </span>
                </div>
                <div class="batch-host-item-bottom">
                  <span class="muted">{{ item.asset_type === 'tunnel' ? t('batchExec.assetTunnel') : display(item.asset_host || '—') }}</span>
                  <span class="muted batch-num">
                    <template v-if="item.exit_code !== null && item.exit_code !== undefined">
                      exit {{ display(item.exit_code) }}
                    </template>
                    <template v-else-if="item.duration_ms > 0">
                      {{ display(formatDuration(item.duration_ms)) }}
                    </template>
                  </span>
                </div>
              </button>
            </div>

            <div class="batch-run-log-pane">
              <template v-if="selectedRunItem">
                <div class="batch-log-header">
                  <div class="batch-log-title">
                    <strong>{{ display(selectedRunItem.asset_name) }}</strong>
                    <span v-if="selectedRunItem.asset_os" class="batch-os-tag">{{ display(selectedRunItem.asset_os) }}</span>
                    <span v-if="selectedRunItem.exit_code !== null && selectedRunItem.exit_code !== undefined" class="muted batch-num">
                      {{ t('batchExec.exitCodeLabel', [String(selectedRunItem.exit_code)]) }}
                    </span>
                    <span v-if="selectedRunItem.duration_ms > 0" class="muted batch-num">
                      {{ display(formatDuration(selectedRunItem.duration_ms)) }}
                    </span>
                  </div>
                  <button
                    v-if="selectedRunItem.output"
                    type="button"
                    class="batch-copy-log-btn"
                    @click="copySelectedOutput"
                  >
                    {{ copiedOutput ? t('batchExec.copiedLog') : t('batchExec.copyLog') }}
                  </button>
                </div>

                <p v-if="selectedRunItem.error_message" class="batch-item-error" role="alert">
                  {{ display(selectedRunItem.error_message) }}
                </p>

                <pre class="batch-output-pre" data-batch-item-output>{{ selectedRunItem.output || (selectedRunItem.status === 'pending' ? t('batchExec.outputPending') : selectedRunItem.status === 'running' ? t('batchExec.outputRunning') : t('batchExec.outputEmpty')) }}</pre>
              </template>
              <div v-else class="empty-state">
                <p class="muted">{{ t('batchExec.noHostItems') }}</p>
              </div>
            </div>
          </div>
        </template>
      </div>

      <div class="dialog-footer">
        <button type="button" @click="closeRunDetail">{{ t('text.3fd47edce45b') }}</button>
      </div>
    </dialog>
  </section>
</template>

<style scoped>
.batch-workspace {
  display: flex;
  flex-direction: column;
  gap: 16px;
}

.batch-tabs {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  padding: 4px;
  background: var(--bg-subtle);
  border: 1px solid var(--border-subtle);
  border-radius: var(--radius-sm);
  align-self: flex-start;
}

.batch-tab-btn {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  padding: 6px 14px;
  border: 1px solid transparent;
  border-radius: var(--radius-xs);
  background: transparent;
  color: var(--text-secondary);
  font-size: var(--font-size-md);
  font-weight: 500;
  cursor: pointer;
  min-height: 32px;
}

.batch-tab-btn:hover {
  color: var(--text-primary);
  background: var(--bg-hover);
}

.batch-tab-btn.active {
  background: var(--bg-surface);
  color: var(--text-primary);
  border-color: var(--border-default);
  box-shadow: var(--shadow-xs);
}

.batch-tab-count {
  font-size: var(--font-size-xs);
  color: var(--text-muted);
  font-variant-numeric: tabular-nums;
}

.batch-tab-running {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  min-width: 18px;
  height: 18px;
  padding: 0 5px;
  border-radius: var(--radius-full);
  background: var(--accent-soft);
  color: var(--accent-text);
  font-size: var(--font-size-xs);
  font-weight: 600;
  font-variant-numeric: tabular-nums;
}

.batch-job-name-cell,
.batch-schedule-cell,
.batch-lastrun-cell {
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.batch-script-pill {
  display: inline-flex;
  align-items: center;
  padding: 2px 8px;
  border-radius: var(--radius-xs);
  background: var(--neutral-pill-bg);
  border: 1px solid var(--neutral-pill-border);
  color: var(--neutral-pill-text);
  font-family: var(--font-mono);
  font-size: var(--font-size-xs);
  white-space: nowrap;
}

.batch-status-link {
  display: inline-flex;
  padding: 0;
  border: none;
  background: transparent;
  cursor: pointer;
  align-self: flex-start;
}

.batch-status-pill {
  display: inline-flex;
  align-items: center;
  padding: 2px 9px;
  border-radius: var(--radius-full);
  font-size: var(--font-size-xs);
  font-weight: 500;
  white-space: nowrap;
  border: 1px solid transparent;
}

.batch-status-pill.is-running {
  background: var(--accent-soft);
  color: var(--accent-text);
  border-color: var(--accent-border);
}

.batch-status-pill.is-success {
  background: var(--success-bg);
  color: var(--success-text);
  border-color: var(--success-border);
}

.batch-status-pill.is-warn {
  background: var(--warning-bg);
  color: var(--warning-text);
  border-color: var(--warning-border);
}

.batch-status-pill.is-danger {
  background: var(--danger-bg);
  color: var(--danger-text);
  border-color: var(--danger-border);
}

.batch-status-pill.is-neutral {
  background: var(--neutral-pill-bg);
  color: var(--neutral-pill-text);
  border-color: var(--neutral-pill-border);
}

.batch-num {
  font-variant-numeric: tabular-nums;
}

.batch-num-col {
  text-align: right;
  white-space: nowrap;
}

.batch-fail-count {
  color: var(--danger-text);
  margin-left: 4px;
}

.batch-switch-label {
  display: inline-flex;
  flex-direction: row;
  align-items: center;
  cursor: pointer;
}

.batch-clickable-row {
  cursor: pointer;
}

@media (hover: hover) {
  .batch-clickable-row:hover td {
    background: var(--bg-hover);
  }
}

/* Editor Dialog */
.batch-job-dialog {
  width: min(760px, calc(100vw - 32px));
  max-height: min(88vh, 860px);
  padding: 0;
}

.batch-job-form {
  display: flex;
  flex-direction: column;
  max-height: calc(min(88vh, 860px) - 58px);
}

.batch-job-body {
  overflow-y: auto;
  display: flex;
  flex-direction: column;
  gap: 16px;
  scrollbar-width: thin;
}

.batch-field-group {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.batch-field-label {
  font-size: var(--font-size-md);
  font-weight: 550;
  color: var(--text-primary);
}

.batch-segmented {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
}

.batch-segmented button {
  padding: 6px 12px;
  border: 1px solid var(--border-default);
  border-radius: var(--radius-xs);
  background: var(--bg-input-subtle);
  color: var(--text-secondary);
  font-size: var(--font-size-sm);
  cursor: pointer;
  min-height: 32px;
}

.batch-segmented button.active {
  background: var(--accent-soft);
  border-color: var(--accent);
  color: var(--accent-text);
}

.batch-script-editor,
.batch-mono-input {
  font-family: var(--font-mono);
  font-size: var(--font-size-sm);
  line-height: 1.5;
}

.batch-section-divider {
  height: 1px;
  background: var(--border-subtle);
}

.batch-picker-box {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 12px;
  background: var(--bg-subtle);
  border-radius: var(--radius-sm);
}

.batch-picker-search {
  max-width: 280px;
}

.batch-tag-checks {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
}

.batch-check-pill {
  display: inline-flex;
  flex-direction: row;
  align-items: center;
  gap: 6px;
  padding: 4px 10px;
  border: 1px solid var(--border-default);
  border-radius: var(--radius-xs);
  background: var(--bg-surface);
  font-size: var(--font-size-sm);
  font-weight: 400;
  cursor: pointer;
}

.batch-check-pill.checked {
  border-color: var(--accent);
  background: var(--accent-soft);
  color: var(--accent-text);
}

.batch-host-checks {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(220px, 1fr));
  gap: 6px;
  max-height: 180px;
  overflow-y: auto;
  scrollbar-width: thin;
}

.batch-host-option {
  display: flex;
  flex-direction: row;
  align-items: center;
  gap: 8px;
  padding: 6px 8px;
  border-radius: var(--radius-xs);
  background: var(--bg-surface);
  font-size: var(--font-size-sm);
  font-weight: 400;
  cursor: pointer;
  min-width: 0;
}

.batch-host-option-name {
  color: var(--text-primary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.batch-host-option-meta {
  color: var(--text-muted);
  font-size: var(--font-size-xs);
  font-family: var(--font-mono);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  margin-left: auto;
}

.batch-os-tag,
.batch-disabled-tag {
  font-size: var(--font-size-2xs);
  padding: 1px 6px;
  border-radius: var(--radius-xs);
  background: var(--neutral-pill-bg);
  color: var(--neutral-pill-text);
  white-space: nowrap;
}

.batch-tunnel-state {
  font-size: var(--font-size-xs);
  color: var(--text-muted);
  margin-left: auto;
  white-space: nowrap;
}

.batch-tunnel-state.online {
  color: var(--success-text);
}

.batch-interval-row {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}

.batch-interval-num {
  width: 96px;
}

.batch-cron-box {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.batch-cron-presets {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
}

.batch-preset-btn {
  padding: 4px 10px;
  font-size: var(--font-size-xs);
  min-height: 28px;
}

.batch-cron-preview {
  display: flex;
  flex-wrap: wrap;
  gap: 10px;
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
}

/* Run Detail Dialog */
.batch-run-dialog {
  width: min(980px, calc(100vw - 32px));
  max-height: min(88vh, 840px);
  padding: 0;
}

.batch-run-heading {
  display: flex;
  align-items: center;
  gap: 10px;
  min-width: 0;
}

.batch-run-heading h2 {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.batch-run-heading-actions {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-shrink: 0;
}

.batch-run-body {
  padding: 16px 20px;
  display: flex;
  flex-direction: column;
  gap: 12px;
  max-height: calc(min(88vh, 840px) - 118px);
  overflow: hidden;
}

.batch-run-meta-bar {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 12px;
  font-size: var(--font-size-sm);
}

.batch-script-snapshot summary {
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
  cursor: pointer;
  user-select: none;
}

.batch-code-pre {
  margin: 8px 0 0;
  padding: 10px 12px;
  border-radius: var(--radius-xs);
  background: var(--bg-subtle);
  font-family: var(--font-mono);
  font-size: var(--font-size-xs);
  max-height: 140px;
  overflow: auto;
  white-space: pre-wrap;
  word-break: break-word;
}

.batch-run-split {
  display: grid;
  grid-template-columns: 270px minmax(0, 1fr);
  gap: 14px;
  min-height: 320px;
  flex: 1;
  overflow: hidden;
}

.batch-run-hosts {
  display: flex;
  flex-direction: column;
  gap: 6px;
  overflow-y: auto;
  padding-right: 4px;
  scrollbar-width: thin;
}

.batch-host-item {
  display: flex;
  flex-direction: column;
  gap: 4px;
  width: 100%;
  text-align: left;
  padding: 9px 11px;
  border: 1px solid var(--border-subtle);
  border-radius: var(--radius-xs);
  background: var(--bg-surface);
  cursor: pointer;
}

.batch-host-item:hover {
  background: var(--bg-hover);
}

.batch-host-item.active {
  background: var(--bg-selected);
  border-color: var(--accent);
}

.batch-host-item-top,
.batch-host-item-bottom {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  font-size: var(--font-size-sm);
}

.batch-host-item-name {
  color: var(--text-primary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.batch-host-item-bottom {
  font-size: var(--font-size-xs);
}

.batch-run-log-pane {
  display: flex;
  flex-direction: column;
  gap: 8px;
  min-width: 0;
  overflow: hidden;
}

.batch-log-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  flex-wrap: wrap;
}

.batch-log-title {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
  font-size: var(--font-size-sm);
}

.batch-copy-log-btn {
  padding: 4px 10px;
  font-size: var(--font-size-xs);
  min-height: 28px;
}

.batch-item-error {
  margin: 0;
  padding: 8px 10px;
  border-radius: var(--radius-xs);
  background: var(--danger-bg);
  color: var(--danger-text);
  font-size: var(--font-size-sm);
}

.batch-output-pre {
  margin: 0;
  padding: 12px 14px;
  flex: 1;
  min-height: 240px;
  overflow: auto;
  border-radius: var(--radius-sm);
  background: var(--bg-well, #0f172a);
  color: #e2e8f0;
  font-family: var(--font-mono);
  font-size: var(--font-size-sm);
  line-height: 1.55;
  white-space: pre-wrap;
  word-break: break-word;
  scrollbar-width: thin;
}

:root:not([data-theme='dark']) .batch-output-pre {
  background: #0f172a;
  color: #e2e8f0;
}

@media (max-width: 760px) {
  .batch-run-split {
    grid-template-columns: 1fr;
    overflow-y: auto;
  }

  .batch-run-hosts {
    max-height: 180px;
  }

  .batch-output-pre {
    min-height: 180px;
  }
}
</style>
