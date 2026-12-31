import { api } from './api'

export type BatchScriptType = 'sh' | 'python' | 'powershell'
export type BatchTargetMode = 'none' | 'all' | 'tags' | 'ids'
export type BatchTunnelMode = 'none' | 'all' | 'ids'
export type BatchScheduleKind = 'interval' | 'cron'
export type BatchIntervalUnit = 'minute' | 'hour' | 'day'
export type BatchRunStatus = 'running' | 'completed' | 'partial' | 'failed' | 'canceled'
export type BatchRunItemStatus = 'pending' | 'running' | 'success' | 'failed' | 'timeout' | 'canceled'

export interface BatchJob {
  id: string
  name: string
  description?: string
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
  cron_expr?: string
  timeout_seconds: number
  max_concurrency: number
  enabled: boolean
  last_run_id?: string
  last_run_status?: BatchRunStatus | ''
  last_run_at?: string
  next_run_at?: string
  created_at: string
  updated_at: string
}

export interface BatchJobInput {
  id?: string
  name: string
  description?: string
  script_type: BatchScriptType
  script_content: string
  target_mode: BatchTargetMode
  target_tags?: string[]
  target_ids?: string[]
  tunnel_mode: BatchTunnelMode
  tunnel_ids?: string[]
  repeat_enabled: boolean
  schedule_kind?: BatchScheduleKind
  interval_value?: number
  interval_unit?: BatchIntervalUnit
  cron_expr?: string
  timeout_seconds?: number
  max_concurrency?: number
  enabled?: boolean
}

export interface BatchRunItem {
  id: string
  run_id: string
  asset_type: 'target' | 'tunnel'
  asset_id: string
  asset_name: string
  asset_host?: string
  asset_os?: string
  status: BatchRunItemStatus
  exit_code?: number | null
  output: string
  error_message?: string
  duration_ms: number
  started_at?: string
  finished_at?: string
}

export interface BatchRun {
  id: string
  job_id?: string
  job_name: string
  script_type: BatchScriptType
  script_content?: string
  trigger_type: 'manual' | 'scheduled'
  triggered_by?: string
  status: BatchRunStatus
  total_count: number
  pending_count: number
  running_count: number
  success_count: number
  failed_count: number
  canceled_count: number
  timeout_seconds: number
  max_concurrency: number
  summary?: string
  started_at: string
  finished_at?: string
  items?: BatchRunItem[]
}

export interface BatchExecSummary {
  total_jobs: number
  scheduled_jobs: number
  running_runs: number
  total_runs: number
  recent_failed_runs: number
}

export function getBatchExecSummary(): Promise<BatchExecSummary> {
  return api<BatchExecSummary>('/batch-exec/summary')
}

export function saveBatchJob(input: BatchJobInput): Promise<BatchJob> {
  if (input.id) {
    return api<BatchJob>(`/batch-exec/jobs/${encodeURIComponent(input.id)}`, 'PUT', input)
  }
  return api<BatchJob>('/batch-exec/jobs', 'POST', input)
}

export function setBatchJobEnabled(id: string, enabled: boolean): Promise<BatchJob> {
  return api<BatchJob>(`/batch-exec/jobs/${encodeURIComponent(id)}/enabled`, 'PATCH', { enabled })
}

export function deleteBatchJob(id: string): Promise<{ ok: boolean }> {
  return api<{ ok: boolean }>(`/batch-exec/jobs/${encodeURIComponent(id)}`, 'DELETE')
}

export function runBatchJobNow(id: string): Promise<BatchRun> {
  return api<BatchRun>(`/batch-exec/jobs/${encodeURIComponent(id)}/run`, 'POST', {})
}

export function previewBatchCron(cronExpr: string): Promise<{ next_runs: string[] }> {
  return api<{ next_runs: string[] }>('/batch-exec/cron-preview', 'POST', { cron_expr: cronExpr })
}

export function getBatchRunDetail(id: string): Promise<BatchRun> {
  return api<BatchRun>(`/batch-exec/runs/${encodeURIComponent(id)}`)
}

export function cancelBatchRun(id: string): Promise<BatchRun> {
  return api<BatchRun>(`/batch-exec/runs/${encodeURIComponent(id)}/cancel`, 'POST', {})
}

export function deleteBatchRun(id: string): Promise<{ ok: boolean }> {
  return api<{ ok: boolean }>(`/batch-exec/runs/${encodeURIComponent(id)}`, 'DELETE')
}
