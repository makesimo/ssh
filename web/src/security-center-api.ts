import { api } from './api'

export interface SecurityCustomRule {
  id: string
  cve?: string
  title: string
  severity: 'critical' | 'high' | 'medium' | 'low'
  description?: string
  os?: string
  package?: string
  version_lt?: string
  target_field?: '' | 'sshd_config' | 'kernel' | 'ports' | 'os_release' | 'users'
  match_regex?: string
  not_match_regex?: string
  fix_command?: string
  fix_explanation?: string
  date_added?: string
}

export interface SecuritySource {
  id: string
  name: string
  kind: 'osv' | 'cisa_kev' | 'custom_url' | 'custom_json'
  url: string
  rules?: SecurityCustomRule[]
  enabled: boolean
  builtin: boolean
  last_sync_at?: string
  last_error?: string
  item_count: number
  daily_added: number
  monthly_added: number
  created_at: string
  updated_at: string
}

export interface SecuritySourceInput {
  id?: string
  name: string
  kind: 'osv' | 'cisa_kev' | 'custom_url' | 'custom_json'
  url?: string
  rules?: SecurityCustomRule[]
  enabled?: boolean
}

export interface SecurityPolicy {
  id: string
  name: string
  enabled: boolean
  interval_minutes: number
  include_gateway: boolean
  target_mode: 'none' | 'all' | 'tags' | 'ids'
  target_tags: string[]
  target_ids: string[]
  tunnel_mode: 'none' | 'all' | 'ids'
  tunnel_ids: string[]
  ai_assist: boolean
  ai_model_id?: string
  last_run_at?: string
  next_run_at?: string
  last_run_id?: string
  created_at: string
  updated_at: string
}

export interface SecurityPolicyInput {
  id?: string
  name: string
  enabled: boolean
  interval_minutes: number
  include_gateway: boolean
  target_mode: 'none' | 'all' | 'tags' | 'ids'
  target_tags?: string[]
  target_ids?: string[]
  tunnel_mode: 'none' | 'all' | 'ids'
  tunnel_ids?: string[]
  ai_assist: boolean
  ai_model_id?: string
}

export interface SecurityAuditCheck {
  key: string
  status: 'passed' | 'finding' | 'warning' | 'skipped'
  finding_count?: number
  detail_code?: string
  args?: string[]
  detail?: string
}

export interface SecurityAssetAudit {
  asset_type: 'gateway' | 'target' | 'tunnel'
  asset_id: string
  asset_name: string
  status: 'verified' | 'partial' | 'failed'
  os_distro?: string
  kernel?: string
  pkg_manager?: string
  osv_ecosystem?: string
  login_user?: string
  collected_packages?: number
  analyzed_packages?: number
  finding_count: number
  warning_count: number
  error?: string
  checks: SecurityAuditCheck[]
}

export interface SecurityRunReport {
  package_scope?: string
  min_severity?: string
  kev_only?: boolean
  kev_catalog_len: number
  osv_enabled: boolean
  custom_rules: number
  warning_count: number
  assets: SecurityAssetAudit[]
}

export interface SecurityRun {
  id: string
  policy_id?: string
  policy_name?: string
  trigger_type: 'manual' | 'scheduled'
  status: 'running' | 'completed' | 'partial' | 'failed'
  asset_count: number
  finding_count: number
  warning_count?: number
  critical_count: number
  high_count: number
  medium_count: number
  low_count: number
  kev_count: number
  summary?: string
  has_report?: boolean
  report?: SecurityRunReport
  started_at: string
  finished_at?: string
}

export interface SecurityFinding {
  id: string
  fingerprint: string
  run_id?: string
  asset_type: 'target' | 'tunnel' | 'gateway'
  asset_id: string
  asset_name: string
  os_distro?: string
  category: 'package_vuln' | 'baseline' | 'custom_rule'
  source_id?: string
  vuln_id: string
  cve_ids: string[]
  is_kev: boolean
  kev_due_date?: string
  severity: 'critical' | 'high' | 'medium' | 'low'
  title: string
  description?: string
  package_name?: string
  installed_version?: string
  fixed_version?: string
  evidence?: string
  fix_kind: 'package_upgrade' | 'command' | 'ai_command' | 'gateway_setting' | 'manual'
  fix_command?: string
  fix_explanation?: string
  ai_assessment?: string
  status: 'open' | 'executing' | 'fixed' | 'failed' | 'ignored'
  last_exec_output?: string
  last_exec_at?: string
  verified_at?: string
  first_seen_at: string
  last_seen_at: string
}

export interface SecurityCheckScope {
  osv_packages: boolean
  cisa_kev: boolean
  distro_upgrades: boolean
  host_baseline: boolean
  gateway_baseline: boolean
  custom_rules: boolean
  min_severity: 'low' | 'medium' | 'high' | 'critical'
  kev_only: boolean
  package_scope: 'priority' | 'all' | 'custom'
  package_names: string[]
}

export interface SecurityInspectionScope {
  configured: boolean
  include_gateway: boolean
  target_mode: 'none' | 'all' | 'tags' | 'ids'
  target_tags: string[]
  target_ids: string[]
  tunnel_mode: 'none' | 'all' | 'ids'
  tunnel_ids: string[]
  concurrency?: number
  check_scope: SecurityCheckScope
  updated_at?: string
}

export interface SecurityInspectProgress {
  running: boolean
  run_id?: string
  policy_name?: string
  trigger_type?: string
  phase?: string
  current_asset?: string
  current_step?: string
  total_assets: number
  completed_assets: number
  failed_assets: number
  findings_so_far: number
  warning_count?: number
  started_at?: string
  finished_at?: string
  logs?: string[]
}

export interface SecurityIntelItem {
  source_id: string
  source_name?: string
  source_kind?: string
  item_id: string
  cve_id?: string
  title: string
  severity: 'critical' | 'high' | 'medium' | 'low'
  product?: string
  description?: string
  remediation?: string
  is_kev: boolean
  published_date?: string
  due_date?: string
  ai_assessment?: string
  first_seen_at: string
  updated_at: string
}

export interface SecurityIntelPage {
  items: SecurityIntelItem[]
  total: number
  page: number
  page_size: number
  daily_added: number
  monthly_added: number
}

export interface SecurityAssetSummary {
  asset_type: 'target' | 'tunnel' | 'gateway'
  asset_id: string
  asset_name: string
  os_distro?: string
  open_total: number
  critical_open: number
  high_open: number
  medium_open: number
  low_open: number
  kev_open: number
  pkg_vuln_open: number
  baseline_open: number
  custom_open: number
  fixed_total: number
}

export interface SecurityOverview {
  open_total: number
  critical_open: number
  high_open: number
  medium_open: number
  low_open: number
  kev_open: number
  fixed_total: number
  failed_total: number
  ignored_total: number
  enabled_feeds: number
  kev_catalog_len: number
  intel_total?: number
  intel_daily_added?: number
  intel_monthly_added?: number
  active_policies: number
  notify_channels?: number
  scope_configured?: boolean
  scope?: SecurityInspectionScope
  progress?: SecurityInspectProgress
  asset_summaries?: SecurityAssetSummary[]
  running: boolean
  last_run?: SecurityRun
}

export interface SecurityNotifyTriggers {
  on_new_critical_high: boolean
  on_any_new_risk: boolean
  on_inspect_failed: boolean
  on_remediation_done: boolean
  dedup_mode: 'state_change' | 'every_run'
}

export interface SecurityWebhookConfigView {
  enabled: boolean
  provider: 'wecom' | 'feishu' | 'dingtalk' | 'slack' | 'custom'
  url: string
  has_secret: boolean
}

export interface SecurityWebhookConfigInput {
  enabled: boolean
  provider: 'wecom' | 'feishu' | 'dingtalk' | 'slack' | 'custom'
  url: string
  secret?: string
  clear_secret?: boolean
}

export interface SecuritySMTPConfigView {
  enabled: boolean
  host: string
  port: number
  tls_mode: 'implicit_tls' | 'starttls' | 'none'
  insecure_skip_verify: boolean
  username: string
  has_password: boolean
  from: string
  to: string[]
  subject_prefix: string
}

export interface SecuritySMTPConfigInput {
  enabled: boolean
  host: string
  port: number
  tls_mode: 'implicit_tls' | 'starttls' | 'none'
  insecure_skip_verify: boolean
  username: string
  password?: string
  clear_password?: boolean
  from: string
  to: string[]
  subject_prefix: string
}

export interface SecurityNotificationSettingsView {
  triggers: SecurityNotifyTriggers
  webhook: SecurityWebhookConfigView
  smtp: SecuritySMTPConfigView
}

export interface SecurityNotificationSettingsInput {
  triggers: SecurityNotifyTriggers
  webhook: SecurityWebhookConfigInput
  smtp: SecuritySMTPConfigInput
}

export interface SecurityNotificationRecord {
  id: string
  event_type: 'risk_alert' | 'inspect_failed' | 'remediation_done' | 'test'
  channel: 'webhook' | 'smtp'
  status: 'sent' | 'failed'
  title: string
  summary?: string
  error?: string
  created_at: string
}

export function getSecurityOverview() {
  return api<SecurityOverview>('/security-center/overview')
}

export function listSecuritySources() {
  return api<{ items: SecuritySource[] }>('/security-center/sources')
}

export function saveSecuritySource(input: SecuritySourceInput) {
  if (input.id) {
    return api<{ item: SecuritySource }>(`/security-center/sources/${encodeURIComponent(input.id)}`, 'PUT', input)
  }
  return api<{ item: SecuritySource }>('/security-center/sources', 'POST', input)
}

export function deleteSecuritySource(id: string) {
  return api<{ ok: boolean }>(`/security-center/sources/${encodeURIComponent(id)}`, 'DELETE')
}

export function syncSecuritySource(id: string) {
  return api<{ item: SecuritySource }>(`/security-center/sources/${encodeURIComponent(id)}/sync`, 'POST', {})
}

export function listSecurityPolicies() {
  return api<{ items: SecurityPolicy[] }>('/security-center/policies')
}

export function saveSecurityPolicy(input: SecurityPolicyInput) {
  if (input.id) {
    return api<{ item: SecurityPolicy }>(`/security-center/policies/${encodeURIComponent(input.id)}`, 'PUT', input)
  }
  return api<{ item: SecurityPolicy }>('/security-center/policies', 'POST', input)
}

export function deleteSecurityPolicy(id: string) {
  return api<{ ok: boolean }>(`/security-center/policies/${encodeURIComponent(id)}`, 'DELETE')
}

export function runSecurityPolicyNow(id: string) {
  return api<{ run: SecurityRun }>(`/security-center/policies/${encodeURIComponent(id)}/run`, 'POST', {})
}

export function runAdhocSecurityInspection(body: Record<string, unknown> = {}) {
  return api<{ run: SecurityRun }>('/security-center/inspect', 'POST', body)
}

export function listSecurityRuns() {
  return api<{ items: SecurityRun[] }>('/security-center/runs')
}

export function getSecurityRun(id: string) {
  return api<{ run: SecurityRun }>(`/security-center/runs/${encodeURIComponent(id)}`)
}

export function listSecurityFindings(params: {
  status?: string
  severity?: string
  category?: string
  asset_type?: string
  asset_id?: string
  kev?: boolean
  q?: string
  page?: number
  page_size?: number
}) {
  const qs = new URLSearchParams()
  if (params.status) qs.set('status', params.status)
  if (params.severity) qs.set('severity', params.severity)
  if (params.category && params.category !== 'all') qs.set('category', params.category)
  if (params.asset_type) qs.set('asset_type', params.asset_type)
  if (params.asset_id) qs.set('asset_id', params.asset_id)
  if (params.kev) qs.set('kev', '1')
  if (params.q) qs.set('q', params.q)
  if (params.page && params.page > 1) qs.set('page', String(params.page))
  if (params.page_size) qs.set('page_size', String(params.page_size))
  const suffix = qs.toString() ? `?${qs.toString()}` : ''
  return api<{ items: SecurityFinding[]; total: number; page: number; page_size: number }>(`/security-center/findings${suffix}`)
}

export function updateSecurityFindingStatus(id: string, status: 'open' | 'ignored') {
  return api<{ item: SecurityFinding }>(`/security-center/findings/${encodeURIComponent(id)}`, 'PATCH', { status })
}

export function aiAnalyzeSecurityFinding(id: string, modelID = '', force = false) {
  return api<{ item: SecurityFinding }>(`/security-center/findings/${encodeURIComponent(id)}/ai-analyze`, 'POST', {
    model_id: modelID,
    force,
  })
}

export function aiPlanSecurityFinding(id: string, modelID = '') {
  return api<{ item: SecurityFinding }>(`/security-center/findings/${encodeURIComponent(id)}/ai-plan`, 'POST', { model_id: modelID })
}

export function remediateSecurityFinding(id: string, command = '', confirmed = true) {
  return api<{ item: SecurityFinding }>(`/security-center/findings/${encodeURIComponent(id)}/remediate`, 'POST', {
    confirmed,
    command,
  })
}

export interface SecurityPackageGroup {
  group_key: string
  asset_type: 'target' | 'tunnel' | 'gateway'
  asset_id: string
  asset_name: string
  os_distro?: string
  package_name: string
  pkg_manager?: string
  current_version?: string
  target_version?: string
  highest_severity: 'critical' | 'high' | 'medium' | 'low'
  has_kev: boolean
  finding_count: number
  finding_ids: string[]
  vuln_ids: string[]
  cve_ids: string[]
  representative_title: string
  single_command?: string
  findings: SecurityFinding[]
}

export interface SecurityBaselineAction {
  finding_ids: string[]
  vuln_id: string
  title: string
  severity: 'critical' | 'high' | 'medium' | 'low'
  fix_command?: string
  fix_explanation?: string
  can_auto_fix: boolean
  findings?: SecurityFinding[]
}

export interface SecurityAssetRemediationPlan {
  asset_key: string
  asset_type: 'target' | 'tunnel' | 'gateway'
  asset_id: string
  asset_name: string
  os_distro?: string
  pkg_manager?: string
  total_findings: number
  pkg_findings: number
  baseline_findings: number
  highest_severity: 'critical' | 'high' | 'medium' | 'low'
  has_kev: boolean
  package_groups: SecurityPackageGroup[]
  package_names: string[]
  merged_pkg_command?: string
  merged_pkg_explanation?: string
  baseline_actions: SecurityBaselineAction[]
}

export interface SecurityRemediationPlan {
  total_findings: number
  total_assets: number
  total_package_groups: number
  total_baseline_items: number
  resolvable_by_pkg_upgrade: number
  merged_command_count: number
  assets: SecurityAssetRemediationPlan[]
}

export interface SecurityAssetExecutionResult {
  asset_key: string
  asset_name: string
  executed_commands: number
  fixed_count: number
  failed_count: number
  summary: string
}

export interface SecurityConsolidatedResult {
  items: SecurityFinding[]
  fixed_count: number
  failed_count: number
  executed_commands: number
  asset_results: SecurityAssetExecutionResult[]
}

export function batchRemediateSecurityFindings(
  ids: string[],
  confirmed = true,
  commandOverrides?: Record<string, string>,
) {
  return api<SecurityConsolidatedResult>(
    '/security-center/findings/batch-remediate',
    'POST',
    {
      confirmed,
      ids,
      ...(commandOverrides && Object.keys(commandOverrides).length > 0
        ? { command_overrides: commandOverrides }
        : {}),
    },
  )
}

export function fetchSecurityRemediationPlan(params?: {
  ids?: string[]
  status?: string
  severity?: string
  category?: string
  asset_type?: string
  asset_id?: string
  kev_only?: boolean
  query?: string
}) {
  return api<SecurityRemediationPlan>('/security-center/remediation-plan', 'POST', params ?? {})
}

export function clearSecurityFindings(assetID = '') {
  const suffix = assetID ? `?asset_id=${encodeURIComponent(assetID)}` : ''
  return api<{ deleted: number }>(`/security-center/findings${suffix}`, 'DELETE')
}

export function getSecurityNotifications() {
  return api<{ settings: SecurityNotificationSettingsView; history: SecurityNotificationRecord[] }>(
    '/security-center/notifications',
  )
}

export function saveSecurityNotifications(input: SecurityNotificationSettingsInput) {
  return api<{ settings: SecurityNotificationSettingsView }>(
    '/security-center/notifications',
    'PUT',
    input,
  )
}

export function testSecurityNotification(
  channel: 'webhook' | 'smtp' | 'all',
  settings?: SecurityNotificationSettingsInput,
) {
  return api<{ ok: boolean; records: SecurityNotificationRecord[] }>(
    '/security-center/notifications/test',
    'POST',
    settings ? { channel, settings } : { channel },
  )
}

export function getSecurityScope() {
  return api<{ scope: SecurityInspectionScope }>('/security-center/scope')
}

export function saveSecurityScope(scope: SecurityInspectionScope) {
  return api<{ scope: SecurityInspectionScope }>('/security-center/scope', 'PUT', scope)
}

export function getSecurityProgress() {
  return api<{ progress: SecurityInspectProgress }>('/security-center/progress')
}

export function listSecurityIntel(params: {
  source_id?: string
  q?: string
  window?: 'all' | 'daily' | 'monthly'
  page?: number
  page_size?: number
}) {
  const qs = new URLSearchParams()
  if (params.source_id && params.source_id !== 'all') qs.set('source_id', params.source_id)
  if (params.q) qs.set('q', params.q)
  if (params.window && params.window !== 'all') qs.set('window', params.window)
  if (params.page && params.page > 1) qs.set('page', String(params.page))
  if (params.page_size) qs.set('page_size', String(params.page_size))
  const suffix = qs.toString() ? `?${qs.toString()}` : ''
  return api<SecurityIntelPage>(`/security-center/intel${suffix}`)
}

export function aiTranslateSecurityIntel(
  sourceID: string,
  itemID: string,
  modelID = '',
  force = false,
) {
  return api<{ item: SecurityIntelItem }>('/security-center/intel/ai-translate', 'POST', {
    source_id: sourceID,
    item_id: itemID,
    model_id: modelID,
    force,
  })
}
