<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, reactive, ref, watch } from 'vue'
import { display, formatDate, locale, msg, t } from './i18n'
import { confirmAction } from './confirm'
import Pagination from './Pagination.vue'
import type { PageChange } from './pagination'
import type { TargetOption } from './api'
import type { TunnelOption } from './tunnels'
import { listAIModels, type AIModelOption } from './ai-api'
import {
  aiAnalyzeSecurityFinding,
  aiPlanSecurityFinding,
  aiTranslateSecurityIntel,
  batchRemediateSecurityFindings,
  clearSecurityFindings,
  deleteSecurityPolicy,
  deleteSecuritySource,
  fetchSecurityRemediationPlan,
  getSecurityNotifications,
  getSecurityOverview,
  getSecurityProgress,
  listSecurityFindings,
  listSecurityIntel,
  listSecurityPolicies,
  listSecurityRuns,
  listSecuritySources,
  remediateSecurityFinding,
  runAdhocSecurityInspection,
  runSecurityPolicyNow,
  saveSecurityNotifications,
  saveSecurityPolicy,
  saveSecurityScope,
  saveSecuritySource,
  syncSecuritySource,
  testSecurityNotification,
  updateSecurityFindingStatus,
  type SecurityAssetSummary,
  type SecurityConsolidatedResult,
  type SecurityCustomRule,
  type SecurityFinding,
  type SecurityInspectProgress,
  type SecurityInspectionScope,
  type SecurityIntelItem,
  type SecurityNotificationRecord,
  type SecurityNotificationSettingsInput,
  type SecurityNotificationSettingsView,
  type SecurityOverview,
  type SecurityPackageGroup,
  type SecurityPolicy,
  type SecurityRemediationPlan,
  type SecurityRun,
  type SecuritySource,
} from './security-center-api'

const props = defineProps<{
  active: boolean
  targets: TargetOption[]
  tunnels: TunnelOption[]
}>()

const emit = defineEmits<{
  (e: 'overview-change', overview: SecurityOverview): void
}>()

const subTab = ref<'findings' | 'sources' | 'policies' | 'notifications'>('findings')
const loading = ref(false)
const loaded = ref(false)
const busy = ref('')
const pageError = ref('')
const pageNotice = ref('')

const overview = ref<SecurityOverview>({
  open_total: 0,
  critical_open: 0,
  high_open: 0,
  medium_open: 0,
  low_open: 0,
  kev_open: 0,
  fixed_total: 0,
  failed_total: 0,
  ignored_total: 0,
  enabled_feeds: 0,
  kev_catalog_len: 0,
  intel_total: 0,
  intel_daily_added: 0,
  intel_monthly_added: 0,
  active_policies: 0,
  notify_channels: 0,
  scope_configured: false,
  running: false,
})

const liveProgress = ref<SecurityInspectProgress | null>(null)
const showProgressLogs = ref(false)
const showAssetSummary = ref(true)
let progressTimer: ReturnType<typeof setInterval> | undefined

function stopProgressPolling() {
  if (progressTimer !== undefined) {
    clearInterval(progressTimer)
    progressTimer = undefined
  }
}

function startProgressPolling() {
  stopProgressPolling()
  progressTimer = setInterval(async () => {
    try {
      const res = await getSecurityProgress()
      liveProgress.value = res.progress
      overview.value.running = !!res.progress.running
      if (!res.progress.running && !busy.value) {
        stopProgressPolling()
        void refresh()
      }
    } catch {
      // ignore transient poll errors
    }
  }, 700)
}

onBeforeUnmount(() => {
  stopProgressPolling()
})

const progressPercent = computed(() => {
  const p = liveProgress.value
  if (!p) return 0
  if (!p.running && p.phase === 'completed') return 100
  if (p.total_assets <= 0) return p.running ? 15 : 0
  const done = p.completed_assets + p.failed_assets
  return Math.min(100, Math.round((done / p.total_assets) * 100))
})

function progressPhaseLabel(phase?: string): string {
  switch (phase) {
    case 'preparing':
      return t('securityCenter.phasePreparing')
    case 'gateway':
      return t('securityCenter.phaseGateway')
    case 'targets':
      return t('securityCenter.phaseTargets')
    case 'tunnels':
      return t('securityCenter.phaseTunnels')
    case 'ai_triage':
      return t('securityCenter.phaseAITriage')
    case 'notifying':
      return t('securityCenter.phaseNotifying')
    case 'completed':
      return t('securityCenter.phaseCompleted')
    default:
      return t('securityCenter.phasePreparing')
  }
}

// Explicit Target & Vulnerability Scope Dialog
const scopeDialog = ref<HTMLDialogElement>()
const scopeBusy = ref(false)
const scopeError = ref('')
const scopeHint = ref('')
const scopePackageNamesText = ref('')
const scopeForm = reactive<SecurityInspectionScope>({
  configured: false,
  include_gateway: true,
  target_mode: 'ids',
  target_tags: [],
  target_ids: [],
  tunnel_mode: 'none',
  tunnel_ids: [],
  concurrency: 4,
  check_scope: {
    osv_packages: true,
    cisa_kev: true,
    distro_upgrades: true,
    host_baseline: true,
    gateway_baseline: true,
    custom_rules: true,
    min_severity: 'low',
    kev_only: false,
    package_scope: 'priority',
    package_names: [],
  },
})

function syncScopeFormFromOverview(sc?: SecurityInspectionScope) {
  if (!sc) return
  scopeForm.configured = sc.configured
  scopeForm.include_gateway = sc.configured ? sc.include_gateway : true
  scopeForm.target_mode = sc.configured ? sc.target_mode : (props.targets.length > 0 ? 'ids' : 'none')
  scopeForm.target_tags = [...(sc.target_tags || [])]
  scopeForm.target_ids = [...(sc.target_ids || [])]
  scopeForm.tunnel_mode = sc.configured ? sc.tunnel_mode : 'none'
  scopeForm.tunnel_ids = [...(sc.tunnel_ids || [])]
  scopeForm.concurrency = sc.concurrency && sc.concurrency > 0 ? sc.concurrency : 4
  const cs = sc.check_scope
  if (cs) {
    scopeForm.check_scope.osv_packages = cs.osv_packages
    scopeForm.check_scope.cisa_kev = cs.cisa_kev
    scopeForm.check_scope.distro_upgrades = cs.distro_upgrades
    scopeForm.check_scope.host_baseline = cs.host_baseline
    scopeForm.check_scope.gateway_baseline = cs.gateway_baseline
    scopeForm.check_scope.custom_rules = cs.custom_rules
    scopeForm.check_scope.min_severity = cs.min_severity || 'low'
    scopeForm.check_scope.kev_only = !!cs.kev_only
    scopeForm.check_scope.package_scope = cs.package_scope || 'priority'
    scopeForm.check_scope.package_names = [...(cs.package_names || [])]
    scopePackageNamesText.value = (cs.package_names || []).join(', ')
  }
}

async function openScopeDialog(promptText = '') {
  scopeError.value = ''
  scopeHint.value = promptText
  syncScopeFormFromOverview(overview.value.scope)
  await nextTick()
  if (scopeDialog.value && !scopeDialog.value.open) {
    scopeDialog.value.showModal()
  }
}

function buildScopePayload(): SecurityInspectionScope {
  const pkgNames = scopePackageNamesText.value
    .split(/[\n,;，；\s]+/)
    .map(s => s.trim())
    .filter(Boolean)
  return {
    configured: true,
    include_gateway: scopeForm.include_gateway,
    target_mode: scopeForm.target_mode,
    target_tags: [...scopeForm.target_tags],
    target_ids: [...scopeForm.target_ids],
    tunnel_mode: scopeForm.tunnel_mode,
    tunnel_ids: [...scopeForm.tunnel_ids],
    concurrency: Math.min(20, Math.max(1, Math.round(Number(scopeForm.concurrency) || 4))),
    check_scope: {
      ...scopeForm.check_scope,
      package_names: pkgNames,
    },
  }
}

async function submitScopeForm(andInspect = false) {
  if (scopeBusy.value) return
  scopeBusy.value = true
  scopeError.value = ''
  try {
    const res = await saveSecurityScope(buildScopePayload())
    overview.value.scope_configured = res.scope.configured
    overview.value.scope = res.scope
    scopeDialog.value?.close()
    pageNotice.value = msg('securityCenter.scopeSavedNotice')
    if (andInspect) {
      await triggerImmediateInspect()
    }
  } catch (error) {
    scopeError.value = errorText(error)
  } finally {
    scopeBusy.value = false
  }
}

const activeTargetScopeSummary = computed(() => {
  const sc = overview.value.scope
  if (!sc || !sc.configured) return t('securityCenter.scopeNotSetShort')
  const parts: string[] = []
  if (sc.include_gateway) parts.push(t('securityCenter.assetGateway'))
  if (sc.target_mode === 'all') parts.push(t('securityCenter.scopeAllTargets'))
  else if (sc.target_mode === 'tags') parts.push(`${t('securityCenter.scopeTagTargets')}: ${sc.target_tags.join(', ')}`)
  else if (sc.target_mode === 'ids') parts.push(t('securityCenter.scopeSelectedTargets', [String(sc.target_ids.length)]))
  if (sc.tunnel_mode === 'all') parts.push(t('securityCenter.scopeAllTunnels'))
  else if (sc.tunnel_mode === 'ids') parts.push(t('securityCenter.scopeSelectedTunnels', [String(sc.tunnel_ids.length)]))
  const conc = sc.concurrency && sc.concurrency > 0 ? sc.concurrency : 4
  parts.push(t('securityCenter.scopeConcurrencyBadge', [String(conc)]))
  return parts.join(' · ') || '—'
})

const activeCheckScopeSummary = computed(() => {
  const cs = overview.value.scope?.check_scope
  if (!cs) return '—'
  const cats: string[] = []
  if (cs.osv_packages) cats.push(t('securityCenter.checkCatOSVShort'))
  if (cs.cisa_kev) cats.push('CISA KEV')
  if (cs.distro_upgrades) cats.push(t('securityCenter.checkCatUpgradesShort'))
  if (cs.host_baseline) cats.push(t('securityCenter.checkCatHostBaseShort'))
  if (cs.gateway_baseline) cats.push(t('securityCenter.checkCatGWBaseShort'))
  if (cs.custom_rules) cats.push(t('securityCenter.checkCatCustomShort'))
  const extra: string[] = []
  extra.push(t('securityCenter.minSevSummary', [severityLabel(cs.min_severity)]))
  if (cs.kev_only) extra.push(t('securityCenter.filterKEVOnly'))
  if (cs.package_scope === 'all') extra.push(t('securityCenter.pkgScopeAllShort'))
  else if (cs.package_scope === 'custom') extra.push(t('securityCenter.pkgScopeCustomShort', [String(cs.package_names?.length || 0)]))
  else extra.push(t('securityCenter.pkgScopePriorityShort'))
  return `${cats.join(' · ')} (${extra.join(' · ')})`
})

// Vulnerability Intel Catalog browser state
const intelItems = ref<SecurityIntelItem[]>([])
const intelTotal = ref(0)
const intelPage = ref(1)
const intelPageSize = ref(20)
const intelDailyAdded = ref(0)
const intelMonthlyAdded = ref(0)
const intelSourceFilter = ref('all')
const intelWindowFilter = ref<'all' | 'daily' | 'monthly'>('all')
const intelQuery = ref('')
const intelLoading = ref(false)
const intelCatalogEl = ref<HTMLElement>()

const intelDialog = ref<HTMLDialogElement>()
const activeIntel = ref<SecurityIntelItem | null>(null)
const intelAIBusy = ref(false)
const intelAIError = ref('')

function vulnExternalURL(vulnID?: string, cveIDs?: string[]): string {
  const cves = (cveIDs || []).map(c => c.trim().toUpperCase()).filter(c => /^CVE-\d{4}-\d{4,}$/.test(c))
  if (cves.length > 0) {
    return `https://nvd.nist.gov/vuln/detail/${encodeURIComponent(cves[0])}`
  }
  const id = (vulnID || '').trim().toUpperCase()
  if (/^CVE-\d{4}-\d{4,}$/.test(id)) {
    return `https://nvd.nist.gov/vuln/detail/${encodeURIComponent(id)}`
  }
  if (id.startsWith('UBUNTU-CVE-')) {
    return `https://ubuntu.com/security/${encodeURIComponent(id.slice('UBUNTU-'.length))}`
  }
  if (/^(GHSA-|DEBIAN-|DSA-|DLA-|ALSA-|RLSA-|OSV-|PYSEC-|GO-)/.test(id)) {
    return `https://osv.dev/vulnerability/${encodeURIComponent(vulnID!.trim())}`
  }
  return ''
}

function displayIntelTitle(item: SecurityIntelItem): string {
  if (locale.value === 'zh-CN' && !hasChineseChars(item.title)) {
    const kind = classifyEnglishVulnTypeZh(`${item.title} ${item.description || ''}`)
    const sev = severityLabel(item.severity)
    if (item.product) {
      return `${item.product}：${sev}${kind}`
    }
    return `${item.cve_id || item.item_id}：${sev}${kind}`
  }
  return display(item.title)
}

function extractIntelAssessmentSummary(text: string): string {
  const lines = text
    .split(/\r?\n/)
    .map(line =>
      line
        .replace(/^\s*#{1,6}\s*/, '')
        .replace(/^\s*[-*•]\s+/, '')
        .replace(/\*\*(.*?)\*\*/g, '$1')
        .replace(/__(.*?)__/g, '$1')
        .replace(/`([^`]+)`/g, '$1')
        .trim(),
    )
    .filter(Boolean)
  if (lines.length === 0) return ''
  const isPureHeading = (line: string) =>
    /^(\d+[.、)）]\s*)?[^。，；！？,.;:：]{1,20}[：:]?$/.test(line)
  const contentLine = lines.find(line => !isPureHeading(line))
  return contentLine || lines[0]
}

function displayIntelNote(item: SecurityIntelItem): string {
  if (locale.value === 'zh-CN') {
    if (item.ai_assessment) {
      return extractIntelAssessmentSummary(item.ai_assessment)
    }
    const parts: string[] = []
    if (item.is_kev) {
      parts.push('CISA KEV 在野利用高危目录条目')
    }
    if (item.remediation && hasChineseChars(item.remediation)) {
      parts.push(item.remediation)
    } else if (item.product) {
      parts.push(`影响组件 ${item.product}，请点击查看中文详情或官方修复建议`)
    }
    return parts.join(' · ')
  }
  return display(item.remediation || '')
}

let backdropPointerDownDialog: HTMLDialogElement | null = null

function isOutsideDialogRect(dialog: HTMLDialogElement, clientX: number, clientY: number): boolean {
  const rect = dialog.getBoundingClientRect()
  return clientX < rect.left || clientX > rect.right || clientY < rect.top || clientY > rect.bottom
}

function onDialogPointerDown(event: MouseEvent) {
  const dialog = event.currentTarget as HTMLDialogElement | null
  if (dialog && event.target === dialog && isOutsideDialogRect(dialog, event.clientX, event.clientY)) {
    backdropPointerDownDialog = dialog
  } else {
    backdropPointerDownDialog = null
  }
}

function onDialogBackdropClick(event: MouseEvent, onClose?: () => void) {
  const dialog = event.currentTarget as HTMLDialogElement | null
  if (!dialog || event.target !== dialog) return
  if (event.clientX === 0 && event.clientY === 0) return
  const startedOnBackdrop = backdropPointerDownDialog === dialog
  backdropPointerDownDialog = null
  if (!startedOnBackdrop || !isOutsideDialogRect(dialog, event.clientX, event.clientY)) return
  if (onClose) {
    onClose()
  } else {
    dialog.close()
  }
}

async function openIntelDialog(item: SecurityIntelItem) {
  activeIntel.value = item
  intelAIError.value = ''
  if (!selectedAIModel.value && aiModels.value.length > 0) {
    selectedAIModel.value = aiModels.value[0].id
  }
  await nextTick()
  if (intelDialog.value && !intelDialog.value.open) {
    intelDialog.value.showModal()
  }
}

async function runIntelAITranslate(force = false) {
  if (!activeIntel.value || intelAIBusy.value) return
  intelAIBusy.value = true
  intelAIError.value = ''
  try {
    const res = await aiTranslateSecurityIntel(
      activeIntel.value.source_id,
      activeIntel.value.item_id,
      selectedAIModel.value,
      force,
    )
    activeIntel.value = res.item
    const idx = intelItems.value.findIndex(
      x => x.source_id === res.item.source_id && x.item_id === res.item.item_id,
    )
    if (idx >= 0) intelItems.value[idx] = res.item
  } catch (error) {
    intelAIError.value = errorText(error)
  } finally {
    intelAIBusy.value = false
  }
}

async function loadIntelCatalog(page = intelPage.value) {
  intelLoading.value = true
  try {
    const res = await listSecurityIntel({
      source_id: intelSourceFilter.value,
      window: intelWindowFilter.value,
      q: intelQuery.value.trim(),
      page,
      page_size: intelPageSize.value,
    })
    intelItems.value = res.items || []
    intelTotal.value = res.total || 0
    intelPage.value = res.page || 1
    intelDailyAdded.value = res.daily_added || 0
    intelMonthlyAdded.value = res.monthly_added || 0
  } finally {
    intelLoading.value = false
  }
}

function onIntelPageChange(change: PageChange) {
  intelPageSize.value = change.pageSize
  intelPage.value = change.page
  void loadIntelCatalog(change.page)
}

function browseSourceIntel(sourceID: string) {
  intelSourceFilter.value = sourceID
  intelWindowFilter.value = 'all'
  intelPage.value = 1
  void loadIntelCatalog(1)
  void nextTick(() => {
    intelCatalogEl.value?.scrollIntoView({ behavior: 'smooth', block: 'nearest' })
  })
}

function displayIntelSourceName(item: SecurityIntelItem): string {
  if (item.source_id === 'osv' && item.source_name === 'OSV.dev 系统包漏洞库') return t('securityCenter.builtinOSV')
  if (item.source_id === 'cisa-kev' && item.source_name === 'CISA KEV 高危在野利用目录') return t('securityCenter.builtinKEV')
  return display(item.source_name || item.source_id)
}

const findings = ref<SecurityFinding[]>([])
const findingsTotal = ref(0)
const findingsPage = ref(1)
const findingsPageSize = ref(20)
const sources = ref<SecuritySource[]>([])
const policies = ref<SecurityPolicy[]>([])
const runs = ref<SecurityRun[]>([])
const aiModels = ref<AIModelOption[]>([])
const notifyHistory = ref<SecurityNotificationRecord[]>([])
const notifyLoaded = ref(false)
const notifyBusy = ref('')
const notifyHasWebhookSecret = ref(false)
const notifyHasSMTPPassword = ref(false)
const smtpToText = ref('')

const notifyForm = reactive<{
  triggers: {
    on_new_critical_high: boolean
    on_any_new_risk: boolean
    on_inspect_failed: boolean
    on_remediation_done: boolean
    dedup_mode: 'state_change' | 'every_run'
  }
  webhook: {
    enabled: boolean
    provider: 'wecom' | 'feishu' | 'dingtalk' | 'slack' | 'custom'
    url: string
    secret: string
    clear_secret: boolean
  }
  smtp: {
    enabled: boolean
    host: string
    port: number
    tls_mode: 'implicit_tls' | 'starttls' | 'none'
    insecure_skip_verify: boolean
    username: string
    password: string
    clear_password: boolean
    from: string
    subject_prefix: string
  }
}>({
  triggers: {
    on_new_critical_high: true,
    on_any_new_risk: false,
    on_inspect_failed: true,
    on_remediation_done: false,
    dedup_mode: 'state_change',
  },
  webhook: {
    enabled: false,
    provider: 'wecom',
    url: '',
    secret: '',
    clear_secret: false,
  },
  smtp: {
    enabled: false,
    host: '',
    port: 465,
    tls_mode: 'implicit_tls',
    insecure_skip_verify: false,
    username: '',
    password: '',
    clear_password: false,
    from: '',
    subject_prefix: '[SSH Gateway Security]',
  },
})

function applyNotifySettingsView(view: SecurityNotificationSettingsView) {
  notifyForm.triggers.on_new_critical_high = view.triggers.on_new_critical_high
  notifyForm.triggers.on_any_new_risk = view.triggers.on_any_new_risk
  notifyForm.triggers.on_inspect_failed = view.triggers.on_inspect_failed
  notifyForm.triggers.on_remediation_done = view.triggers.on_remediation_done
  notifyForm.triggers.dedup_mode = view.triggers.dedup_mode || 'state_change'

  notifyForm.webhook.enabled = view.webhook.enabled
  notifyForm.webhook.provider = view.webhook.provider || 'wecom'
  notifyForm.webhook.url = view.webhook.url || ''
  notifyForm.webhook.secret = ''
  notifyForm.webhook.clear_secret = false
  notifyHasWebhookSecret.value = view.webhook.has_secret

  notifyForm.smtp.enabled = view.smtp.enabled
  notifyForm.smtp.host = view.smtp.host || ''
  notifyForm.smtp.port = view.smtp.port || 465
  notifyForm.smtp.tls_mode = view.smtp.tls_mode || 'implicit_tls'
  notifyForm.smtp.insecure_skip_verify = view.smtp.insecure_skip_verify
  notifyForm.smtp.username = view.smtp.username || ''
  notifyForm.smtp.password = ''
  notifyForm.smtp.clear_password = false
  notifyHasSMTPPassword.value = view.smtp.has_password
  notifyForm.smtp.from = view.smtp.from || ''
  smtpToText.value = (view.smtp.to || []).join(', ')
  notifyForm.smtp.subject_prefix = view.smtp.subject_prefix || '[SSH Gateway Security]'
  notifyLoaded.value = true
}

function buildNotifyInput(): SecurityNotificationSettingsInput {
  const recipients = smtpToText.value
    .split(/[\n,;，；]+/)
    .map(s => s.trim())
    .filter(Boolean)
  return {
    triggers: { ...notifyForm.triggers },
    webhook: {
      enabled: notifyForm.webhook.enabled,
      provider: notifyForm.webhook.provider,
      url: notifyForm.webhook.url.trim(),
      secret: notifyForm.webhook.secret,
      clear_secret: notifyForm.webhook.clear_secret,
    },
    smtp: {
      enabled: notifyForm.smtp.enabled,
      host: notifyForm.smtp.host.trim(),
      port: Number(notifyForm.smtp.port) || 465,
      tls_mode: notifyForm.smtp.tls_mode,
      insecure_skip_verify: notifyForm.smtp.insecure_skip_verify,
      username: notifyForm.smtp.username.trim(),
      password: notifyForm.smtp.password,
      clear_password: notifyForm.smtp.clear_password,
      from: notifyForm.smtp.from.trim(),
      to: recipients,
      subject_prefix: notifyForm.smtp.subject_prefix.trim(),
    },
  }
}

const enabledNotifyChannelsCount = computed(() => {
  if (notifyLoaded.value) {
    return (notifyForm.webhook.enabled ? 1 : 0) + (notifyForm.smtp.enabled ? 1 : 0)
  }
  return overview.value.notify_channels ?? 0
})

function onSMTPTLSModeChange() {
  if (notifyForm.smtp.tls_mode === 'implicit_tls' && (notifyForm.smtp.port === 587 || notifyForm.smtp.port === 25)) {
    notifyForm.smtp.port = 465
  } else if (notifyForm.smtp.tls_mode === 'starttls' && (notifyForm.smtp.port === 465 || notifyForm.smtp.port === 25)) {
    notifyForm.smtp.port = 587
  } else if (notifyForm.smtp.tls_mode === 'none' && (notifyForm.smtp.port === 465 || notifyForm.smtp.port === 587)) {
    notifyForm.smtp.port = 25
  }
}

function notifyEventLabel(ev: string): string {
  switch (ev) {
    case 'risk_alert':
      return t('securityCenter.notifyEventRisk')
    case 'inspect_failed':
      return t('securityCenter.notifyEventFailed')
    case 'remediation_done':
      return t('securityCenter.notifyEventRemediate')
    case 'test':
      return t('securityCenter.notifyEventTest')
    default:
      return ev
  }
}

function notifyChannelLabel(ch: string): string {
  return ch === 'smtp' ? t('securityCenter.notifyChannelSMTP') : t('securityCenter.notifyChannelWebhook')
}

function displayNotifyTitle(rec: SecurityNotificationRecord): string {
  if (locale.value === 'en' && rec.event_type === 'test' && rec.title === '安全中心通知通道连通性测试') {
    return t('securityCenter.notifyTestBuiltinTitle')
  }
  return display(rec.title)
}

// Findings filters
const filterStatus = ref<'open' | 'failed' | 'fixed' | 'ignored' | 'all'>('all')
const filterSeverity = ref<'all' | 'critical' | 'high' | 'medium' | 'low'>('all')
const filterCategory = ref<'all' | 'package_vuln' | 'baseline' | 'custom_rule'>('all')
const filterAssetType = ref<'all' | 'target' | 'tunnel' | 'gateway'>('all')
const filterAssetID = ref('')
const filterKEVOnly = ref(false)
const filterQuery = ref('')

const assetSummaries = computed(() => overview.value.asset_summaries || [])

const activeFilteredAssetName = computed(() => {
  if (!filterAssetID.value) return ''
  const found = assetSummaries.value.find(a => a.asset_id === filterAssetID.value)
  if (!found) return filterAssetID.value
  return displayAssetSummaryName(found)
})

function displayAssetSummaryName(a: SecurityAssetSummary): string {
  if (a.asset_type === 'gateway' && a.asset_name === 'SSH Gateway 网关自身') {
    return t('securityCenter.gatewaySelfAsset')
  }
  return display(a.asset_name)
}

function applyStatFilter(kind: 'open' | 'critical' | 'high' | 'kev' | 'fixed') {
  subTab.value = 'findings'
  filterAssetID.value = ''
  filterAssetType.value = 'all'
  filterCategory.value = 'all'
  if (kind === 'open') {
    const already = filterStatus.value === 'open' && filterSeverity.value === 'all' && !filterKEVOnly.value
    filterStatus.value = already ? 'all' : 'open'
    filterSeverity.value = 'all'
    filterKEVOnly.value = false
  } else if (kind === 'critical' || kind === 'high') {
    const already = filterStatus.value === 'open' && filterSeverity.value === kind && !filterKEVOnly.value
    filterStatus.value = already ? 'all' : 'open'
    filterSeverity.value = already ? 'all' : kind
    filterKEVOnly.value = false
  } else if (kind === 'kev') {
    const already = filterKEVOnly.value
    filterKEVOnly.value = !already
    filterStatus.value = already ? 'all' : 'open'
    filterSeverity.value = 'all'
  } else if (kind === 'fixed') {
    const already = filterStatus.value === 'fixed'
    filterStatus.value = already ? 'all' : 'fixed'
    filterSeverity.value = 'all'
    filterKEVOnly.value = false
  }
}

function selectAssetFilter(
  a: SecurityAssetSummary,
  category: 'all' | 'package_vuln' | 'baseline' | 'custom_rule' = 'all',
  severity: 'all' | 'critical' | 'high' = 'all',
) {
  subTab.value = 'findings'
  const sameAsset = filterAssetID.value === a.asset_id
  const sameCat = filterCategory.value === category
  const sameSev = filterSeverity.value === severity
  if (sameAsset && sameCat && sameSev) {
    filterAssetID.value = ''
    filterAssetType.value = 'all'
    filterCategory.value = 'all'
    filterSeverity.value = 'all'
    return
  }
  filterAssetID.value = a.asset_id
  filterAssetType.value = a.asset_type
  filterCategory.value = category
  filterSeverity.value = severity
  filterKEVOnly.value = false
  if (filterStatus.value === 'fixed' || filterStatus.value === 'ignored') {
    filterStatus.value = 'open'
  }
}

function clearAssetFilter() {
  filterAssetID.value = ''
  filterAssetType.value = 'all'
}

const selectedFindingIDs = ref<string[]>([])

const availableTags = computed(() => {
  const set = new Set<string>()
  for (const item of props.targets) {
    for (const tag of item.tags || []) {
      if (tag.trim()) set.add(tag.trim())
    }
  }
  return Array.from(set).sort()
})

const actionableFindings = computed(() =>
  findings.value.filter(
    f => (f.status === 'open' || f.status === 'failed') && !!f.fix_command?.trim(),
  ),
)

const allActionableSelected = computed(
  () =>
    actionableFindings.value.length > 0 &&
    actionableFindings.value.every(f => selectedFindingIDs.value.includes(f.id)),
)

function toggleSelectAllActionable(event: Event) {
  const checked = (event.target as HTMLInputElement).checked
  if (checked) {
    selectedFindingIDs.value = actionableFindings.value.map(f => f.id)
  } else {
    selectedFindingIDs.value = []
  }
}

function toggleSelectFinding(id: string, event: Event) {
  const checked = (event.target as HTMLInputElement).checked
  if (checked) {
    if (!selectedFindingIDs.value.includes(id)) {
      selectedFindingIDs.value = [...selectedFindingIDs.value, id]
    }
  } else {
    selectedFindingIDs.value = selectedFindingIDs.value.filter(x => x !== id)
  }
}

function errorText(error: unknown): string {
  return error instanceof Error ? error.message : String(error)
}

// Localized display helpers for built-in seeded records
function displaySourceName(src: SecuritySource): string {
  if (src.id === 'osv' && src.name === 'OSV.dev 系统包漏洞库') return t('securityCenter.builtinOSV')
  if (src.id === 'cisa-kev' && src.name === 'CISA KEV 高危在野利用目录') return t('securityCenter.builtinKEV')
  return display(src.name)
}

function displayPolicyName(name?: string, id?: string): string {
  if (!name) return '—'
  if ((id === 'default-policy' || !id) && name === '默认全量安全巡检策略') return t('securityCenter.builtinDefaultPolicy')
  if (name === '手动即时安全巡检') return t('securityCenter.manualAdhocPolicy')
  return display(name)
}

function displayAssetName(item: SecurityFinding): string {
  if (item.asset_type === 'gateway' && item.asset_name === 'SSH Gateway 网关自身') {
    return t('securityCenter.gatewaySelfAsset')
  }
  return display(item.asset_name)
}

const builtinRuleTitles: Record<string, () => string> = {
  'GW-BASE-MASTER-PWD': () => t('securityCenter.ruleTitle.GW-BASE-MASTER-PWD'),
  'GW-BASE-HTTP-ORIGIN': () => t('securityCenter.ruleTitle.GW-BASE-HTTP-ORIGIN'),
  'GW-BASE-OPEN-SOURCES': () => t('securityCenter.ruleTitle.GW-BASE-OPEN-SOURCES'),
  'GW-BASE-LEGACY-SSH': () => t('securityCenter.ruleTitle.GW-BASE-LEGACY-SSH'),
  'SSH-BASE-EMPTY-PASS': () => t('securityCenter.ruleTitle.SSH-BASE-EMPTY-PASS'),
  'SSH-BASE-ROOT-PASS': () => t('securityCenter.ruleTitle.SSH-BASE-ROOT-PASS'),
  'HOST-BASE-EXTRA-UID0': () => t('securityCenter.ruleTitle.HOST-BASE-EXTRA-UID0'),
  'HOST-BASE-SHADOW-EMPTY': () => t('securityCenter.ruleTitle.HOST-BASE-SHADOW-EMPTY'),
  'WIN-BASE-FIREWALL': () => t('securityCenter.ruleTitle.WIN-BASE-FIREWALL'),
  'WIN-BASE-SMB1': () => t('securityCenter.ruleTitle.WIN-BASE-SMB1'),
  'WIN-BASE-GUEST': () => t('securityCenter.ruleTitle.WIN-BASE-GUEST'),
}

const builtinRuleDescs: Record<string, () => string> = {
  'GW-BASE-MASTER-PWD': () => t('securityCenter.ruleDesc.GW-BASE-MASTER-PWD'),
  'GW-BASE-HTTP-ORIGIN': () => t('securityCenter.ruleDesc.GW-BASE-HTTP-ORIGIN'),
  'GW-BASE-OPEN-SOURCES': () => t('securityCenter.ruleDesc.GW-BASE-OPEN-SOURCES'),
  'GW-BASE-LEGACY-SSH': () => t('securityCenter.ruleDesc.GW-BASE-LEGACY-SSH'),
  'SSH-BASE-EMPTY-PASS': () => t('securityCenter.ruleDesc.SSH-BASE-EMPTY-PASS'),
  'SSH-BASE-ROOT-PASS': () => t('securityCenter.ruleDesc.SSH-BASE-ROOT-PASS'),
  'HOST-BASE-EXTRA-UID0': () => t('securityCenter.ruleDesc.HOST-BASE-EXTRA-UID0'),
  'HOST-BASE-SHADOW-EMPTY': () => t('securityCenter.ruleDesc.HOST-BASE-SHADOW-EMPTY'),
  'WIN-BASE-FIREWALL': () => t('securityCenter.ruleDesc.WIN-BASE-FIREWALL'),
  'WIN-BASE-SMB1': () => t('securityCenter.ruleDesc.WIN-BASE-SMB1'),
  'WIN-BASE-GUEST': () => t('securityCenter.ruleDesc.WIN-BASE-GUEST'),
}

function hasChineseChars(text?: string): boolean {
  return !!text && /[\u4e00-\u9fff]/.test(text)
}

function classifyEnglishVulnTypeZh(text: string): string {
  const lower = text.toLowerCase()
  if (/remote code execution|\brce\b|arbitrary code|execute arbitrary/.test(lower)) return '远程代码执行（RCE）漏洞'
  if (/privilege escalation|elevate privileges|gain privileges|root privileges/.test(lower)) return '权限提升漏洞'
  if (/man-in-the-middle|\bmitm\b|verify host keys|host key|certificate verification|spoof/.test(lower)) return '中间人攻击 / 身份校验绕过漏洞'
  if (/buffer overflow|heap overflow|stack overflow|out-of-bounds|use-after-free|memory corruption|double free/.test(lower)) return '内存越界 / 缓冲区溢出漏洞'
  if (/denial of service|\bdos\b|infinite loop|crash|null pointer|resource exhaustion/.test(lower)) return '拒绝服务（DoS / 崩溃）漏洞'
  if (/authentication bypass|bypass authentication|improper authentication|unauthorized access/.test(lower)) return '身份认证绕过漏洞'
  if (/sql injection|command injection|code injection|injection/.test(lower)) return '注入攻击漏洞'
  if (/path traversal|directory traversal|arbitrary file/.test(lower)) return '路径穿越 / 任意文件访问漏洞'
  if (/information disclosure|sensitive information|leak|exposure|read arbitrary/.test(lower)) return '敏感信息泄露漏洞'
  if (/race condition|signal handler/.test(lower)) return '竞态条件漏洞'
  if (/luks|cryptographic|cipher|signature|encryption|\btls\b|\bssl\b|decrypt/.test(lower)) return '加密或密钥校验缺陷'
  return '已知安全漏洞'
}

function findingCategoryLabel(category: string): string {
  switch (category) {
    case 'package_vuln':
      return t('securityCenter.catPackageVuln')
    case 'baseline':
      return t('securityCenter.catBaseline')
    case 'custom_rule':
      return t('securityCenter.catCustomRule')
    default:
      return category
  }
}

function displayFindingTitle(item: SecurityFinding): string {
  if (locale.value === 'en' && builtinRuleTitles[item.vuln_id]) {
    return builtinRuleTitles[item.vuln_id]()
  }
  if (locale.value === 'zh-CN' && !hasChineseChars(item.title)) {
    const vulnKind = classifyEnglishVulnTypeZh(`${item.title} ${item.description || ''}`)
    const sevText = severityLabel(item.severity)
    if (item.package_name) {
      return `${item.package_name} 存在${sevText}${vulnKind}`
    }
    return `${item.vuln_id}：${sevText}${vulnKind}`
  }
  return display(item.title)
}

function displayFindingChineseNote(item: SecurityFinding): string {
  if (locale.value !== 'zh-CN' || hasChineseChars(item.title)) {
    return ''
  }
  const parts: string[] = []
  if (item.is_kev) {
    parts.push('已被列入 CISA KEV 在野利用目录，存在真实攻击利用风险，请优先处理')
  }
  if (item.package_name) {
    if (item.fixed_version) {
      parts.push(`当前版本 ${item.installed_version || '未知'} 受该漏洞影响，官方已发布修复版本 ${item.fixed_version}，建议确认后升级软件包`)
    } else {
      parts.push(`当前安装软件包 ${item.package_name}（${item.installed_version || '未知'}）命中漏洞情报，建议核查发行版安全更新或通过 AI 研判处置`)
    }
  } else {
    parts.push('建议结合资产暴露面核查配置或点击「详情 / AI」获取中文研判与修复方案')
  }
  return parts.join('；') + '。'
}

function displayFindingOrigTitle(item: SecurityFinding): string {
  if (locale.value !== 'zh-CN' || hasChineseChars(item.title)) {
    return ''
  }
  return display(item.title)
}

function displayFindingDesc(item: SecurityFinding): string {
  if (locale.value === 'en' && builtinRuleDescs[item.vuln_id]) {
    return builtinRuleDescs[item.vuln_id]()
  }
  return display(item.description || '')
}

function severityLabel(sev: string): string {
  switch (sev) {
    case 'critical':
      return t('securityCenter.sevCritical')
    case 'high':
      return t('securityCenter.sevHigh')
    case 'medium':
      return t('securityCenter.sevMedium')
    default:
      return t('securityCenter.sevLow')
  }
}

function statusLabel(st: string): string {
  switch (st) {
    case 'open':
      return t('securityCenter.statusOpen')
    case 'executing':
      return t('securityCenter.statusExecuting')
    case 'fixed':
      return t('securityCenter.statusFixed')
    case 'failed':
      return t('securityCenter.statusFailed')
    case 'ignored':
      return t('securityCenter.statusIgnored')
    default:
      return st
  }
}

function assetTypeLabel(at: string): string {
  switch (at) {
    case 'target':
      return t('securityCenter.assetTarget')
    case 'tunnel':
      return t('securityCenter.assetTunnel')
    case 'gateway':
      return t('securityCenter.assetGateway')
    default:
      return at
  }
}

function sourceKindLabel(kind: string): string {
  switch (kind) {
    case 'osv':
      return t('securityCenter.kindOSV')
    case 'cisa_kev':
      return t('securityCenter.kindKEV')
    case 'custom_url':
      return t('securityCenter.kindCustomURL')
    case 'custom_json':
      return t('securityCenter.kindCustomJSON')
    default:
      return kind
  }
}

function formatInterval(minutes: number): string {
  if (minutes % 1440 === 0) return t('securityCenter.everyDays', [String(minutes / 1440)])
  if (minutes % 60 === 0) return t('securityCenter.everyHours', [String(minutes / 60)])
  return t('securityCenter.everyMinutes', [String(minutes)])
}

function policyScopeSummary(p: SecurityPolicy): string {
  const parts: string[] = []
  if (p.include_gateway) parts.push(t('securityCenter.assetGateway'))
  if (p.target_mode === 'all') parts.push(t('securityCenter.scopeAllTargets'))
  else if (p.target_mode === 'tags') parts.push(`${t('securityCenter.scopeTagTargets')}: ${p.target_tags.join(', ')}`)
  else if (p.target_mode === 'ids') parts.push(t('securityCenter.scopeSelectedTargets', [String(p.target_ids.length)]))
  if (p.tunnel_mode === 'all') parts.push(t('securityCenter.scopeAllTunnels'))
  else if (p.tunnel_mode === 'ids') parts.push(t('securityCenter.scopeSelectedTunnels', [String(p.tunnel_ids.length)]))
  return parts.join(' · ') || '—'
}

async function loadFindingsOnly(page = findingsPage.value) {
  const [res, planRes] = await Promise.all([
    listSecurityFindings({
      status: filterStatus.value,
      severity: filterSeverity.value,
      category: filterCategory.value,
      asset_type: filterAssetType.value,
      asset_id: filterAssetID.value,
      kev: filterKEVOnly.value,
      q: filterQuery.value.trim(),
      page,
      page_size: findingsPageSize.value,
    }),
    fetchSecurityRemediationPlan({
      status: filterStatus.value,
      severity: filterSeverity.value,
      category: filterCategory.value,
      asset_type: filterAssetType.value,
      asset_id: filterAssetID.value,
      kev_only: filterKEVOnly.value,
      query: filterQuery.value.trim(),
    }).catch(() => null),
  ])
  findings.value = res.items || []
  findingsTotal.value = res.total ?? findings.value.length
  findingsPage.value = res.page || 1
  if (planRes) {
    groupedPlan.value = planRes
  }
  const validSet = new Set(allKnownActionableIDs.value)
  selectedFindingIDs.value = selectedFindingIDs.value.filter(id => validSet.has(id))
}

function onFindingsPageChange(change: PageChange) {
  findingsPageSize.value = change.pageSize
  findingsPage.value = change.page
  void loadFindingsOnly(change.page).catch(err => {
    pageError.value = errorText(err)
  })
}

function onGroupedPageChange(change: PageChange) {
  groupedPageSize.value = change.pageSize
  groupedPage.value = change.page
}

async function refresh() {
  loading.value = true
  pageError.value = ''
  try {
    const [ov, fRes, planRes, sRes, pRes, rRes, nRes, mRes] = await Promise.all([
      getSecurityOverview(),
      listSecurityFindings({
        status: filterStatus.value,
        severity: filterSeverity.value,
        category: filterCategory.value,
        asset_type: filterAssetType.value,
        asset_id: filterAssetID.value,
        kev: filterKEVOnly.value,
        q: filterQuery.value.trim(),
        page: findingsPage.value,
        page_size: findingsPageSize.value,
      }),
      fetchSecurityRemediationPlan({
        status: filterStatus.value,
        severity: filterSeverity.value,
        category: filterCategory.value,
        asset_type: filterAssetType.value,
        asset_id: filterAssetID.value,
        kev_only: filterKEVOnly.value,
        query: filterQuery.value.trim(),
      }).catch(() => null),
      listSecuritySources(),
      listSecurityPolicies(),
      listSecurityRuns(),
      getSecurityNotifications(),
      listAIModels().catch(() => ({ pi_detected: false, models: [] as AIModelOption[] })),
    ])
    overview.value = ov
    if (ov.progress) {
      liveProgress.value = ov.progress
    }
    if (ov.running) {
      startProgressPolling()
    }
    emit('overview-change', ov)
    findings.value = fRes.items || []
    findingsTotal.value = fRes.total ?? findings.value.length
    findingsPage.value = fRes.page || 1
    groupedPlan.value = planRes
    sources.value = sRes.items || []
    policies.value = pRes.items || []
    runs.value = rRes.items || []
    applyNotifySettingsView(nRes.settings)
    notifyHistory.value = nRes.history || []
    aiModels.value = (mRes.models || []).filter(m => m.ready)
    await loadIntelCatalog(intelPage.value).catch(() => {})
    const validSet = new Set(allKnownActionableIDs.value)
    selectedFindingIDs.value = selectedFindingIDs.value.filter(id => validSet.has(id))
    loaded.value = true
  } catch (error) {
    pageError.value = errorText(error)
  } finally {
    loading.value = false
  }
}

watch(
  () => props.active,
  active => {
    if (active && !loaded.value && !loading.value) {
      void refresh()
    }
  },
  { immediate: true },
)

let searchDebounce: ReturnType<typeof setTimeout> | undefined
watch([filterStatus, filterSeverity, filterCategory, filterAssetType, filterAssetID, filterKEVOnly], () => {
  if (!props.active) return
  findingsPage.value = 1
  groupedPage.value = 1
  void loadFindingsOnly(1).catch(err => {
    pageError.value = errorText(err)
  })
})
watch(filterQuery, () => {
  if (!props.active) return
  clearTimeout(searchDebounce)
  searchDebounce = setTimeout(() => {
    findingsPage.value = 1
    groupedPage.value = 1
    void loadFindingsOnly(1).catch(err => {
      pageError.value = errorText(err)
    })
  }, 220)
})

let intelSearchDebounce: ReturnType<typeof setTimeout> | undefined
watch([intelSourceFilter, intelWindowFilter], () => {
  if (!props.active) return
  intelPage.value = 1
  void loadIntelCatalog(1).catch(() => {})
})
watch(intelQuery, () => {
  if (!props.active) return
  clearTimeout(intelSearchDebounce)
  intelSearchDebounce = setTimeout(() => {
    intelPage.value = 1
    void loadIntelCatalog(1).catch(() => {})
  }, 220)
})

// Immediate Inspection
async function triggerImmediateInspect(policyID = '') {
  if (busy.value) return
  if (!policyID && !overview.value.scope_configured) {
    await openScopeDialog(msg('securityCenter.scopeRequiredPrompt'))
    return
  }
  busy.value = policyID ? `run-policy:${policyID}` : 'inspect-now'
  pageError.value = ''
  pageNotice.value = ''
  showProgressLogs.value = true
  liveProgress.value = {
    running: true,
    policy_name: policyID ? '' : t('securityCenter.manualAdhocPolicy'),
    phase: 'preparing',
    current_step: t('securityCenter.phasePreparing'),
    total_assets: 0,
    completed_assets: 0,
    failed_assets: 0,
    findings_so_far: 0,
    logs: [],
  }
  startProgressPolling()
  try {
    const res = policyID
      ? await runSecurityPolicyNow(policyID)
      : await runAdhocSecurityInspection({})
    stopProgressPolling()
    showProgressLogs.value = false
    await refresh()
    pageNotice.value = msg('securityCenter.inspectDoneNotice', [
      String(res.run.asset_count),
      String(res.run.finding_count),
    ])
    subTab.value = 'findings'
  } catch (error) {
    stopProgressPolling()
    pageError.value = errorText(error)
  } finally {
    busy.value = ''
  }
}

// Finding Detail & Human-Confirmed Remediation Dialog
const detailDialog = ref<HTMLDialogElement>()
const activeFinding = ref<SecurityFinding | null>(null)
const editFixCommand = ref('')
const selectedAIModel = ref('')
const detailBusy = ref('')
const detailError = ref('')
const detailNotice = ref('')
const confirmExecuteCheck = ref(false)

async function openFindingDialog(item: SecurityFinding, focusRemediate = false) {
  activeFinding.value = item
  editFixCommand.value = item.fix_command || ''
  detailError.value = ''
  detailNotice.value = ''
  confirmExecuteCheck.value = focusRemediate
  if (!selectedAIModel.value && aiModels.value.length > 0) {
    selectedAIModel.value = aiModels.value[0].id
  }
  await nextTick()
  if (detailDialog.value && !detailDialog.value.open) {
    detailDialog.value.showModal()
  }
}

function closeFindingDialog() {
  detailDialog.value?.close()
  activeFinding.value = null
  detailError.value = ''
  detailNotice.value = ''
}

async function runAITriage() {
  if (!activeFinding.value || detailBusy.value) return
  detailBusy.value = 'ai-analyze'
  detailError.value = ''
  detailNotice.value = ''
  try {
    const res = await aiAnalyzeSecurityFinding(activeFinding.value.id, selectedAIModel.value)
    activeFinding.value = res.item
    await refresh()
    detailNotice.value = msg('securityCenter.aiAnalyzeSuccess')
  } catch (error) {
    detailError.value = errorText(error)
  } finally {
    detailBusy.value = ''
  }
}

async function runAIPlanFix() {
  if (!activeFinding.value || detailBusy.value) return
  detailBusy.value = 'ai-plan'
  detailError.value = ''
  detailNotice.value = ''
  try {
    const res = await aiPlanSecurityFinding(activeFinding.value.id, selectedAIModel.value)
    activeFinding.value = res.item
    editFixCommand.value = res.item.fix_command || ''
    await refresh()
    detailNotice.value = msg('securityCenter.aiPlanSuccess')
  } catch (error) {
    detailError.value = errorText(error)
  } finally {
    detailBusy.value = ''
  }
}

async function confirmAndExecuteFix() {
  const item = activeFinding.value
  if (!item || detailBusy.value) return
  const cmd = editFixCommand.value.trim()
  if (!cmd) {
    detailError.value = msg('securityCenter.commandRequired')
    return
  }
  if (!confirmExecuteCheck.value) {
    detailError.value = msg('securityCenter.confirmCheckboxRequired')
    return
  }
  detailBusy.value = 'remediate'
  detailError.value = ''
  detailNotice.value = ''
  try {
    const res = await remediateSecurityFinding(item.id, cmd, true)
    activeFinding.value = res.item
    await refresh()
    if (res.item.status === 'fixed') {
      detailNotice.value = msg('securityCenter.remediateFixedNotice')
      pageNotice.value = msg('securityCenter.remediateFixedNotice')
    } else {
      detailError.value = msg('securityCenter.remediateFailedNotice')
    }
    await nextTick()
    detailDialog.value?.querySelector('.sec-exec-log-box')?.scrollIntoView({ block: 'nearest' })
  } catch (error) {
    detailError.value = errorText(error)
  } finally {
    detailBusy.value = ''
  }
}

async function toggleIgnoreFinding(item: SecurityFinding) {
  if (busy.value) return
  const nextStatus = item.status === 'ignored' ? 'open' : 'ignored'
  busy.value = `status:${item.id}`
  pageError.value = ''
  try {
    const res = await updateSecurityFindingStatus(item.id, nextStatus)
    if (activeFinding.value?.id === item.id) {
      activeFinding.value = res.item
    }
    await refresh()
  } catch (error) {
    pageError.value = errorText(error)
  } finally {
    busy.value = ''
  }
}

// Grouped Package View & Consolidated Remediation Plan
type GroupedFindingRow =
  | { kind: 'package'; key: string; group: SecurityPackageGroup; actionableIDs: string[] }
  | { kind: 'finding'; key: string; finding: SecurityFinding }

const findingsViewMode = ref<'grouped' | 'detail'>('grouped')
const groupedPlan = ref<SecurityRemediationPlan | null>(null)
const groupedPage = ref(1)
const groupedPageSize = ref(20)
const expandedGroupKeys = ref<string[]>([])

const groupedRows = computed<GroupedFindingRow[]>(() => {
  const plan = groupedPlan.value
  if (!plan?.assets?.length) return []
  const rows: GroupedFindingRow[] = []
  for (const asset of plan.assets) {
    for (const pg of asset.package_groups || []) {
      const actionableIDs = (pg.findings || [])
        .filter(f => (f.status === 'open' || f.status === 'failed') && !!f.fix_command)
        .map(f => f.id)
      rows.push({ kind: 'package', key: pg.group_key, group: pg, actionableIDs })
    }
    for (const ba of asset.baseline_actions || []) {
      for (const f of ba.findings || []) {
        rows.push({ kind: 'finding', key: `finding:${f.id}`, finding: f })
      }
    }
  }
  return rows
})

const groupedTotal = computed(() => groupedRows.value.length)
const pagedGroupedRows = computed(() => {
  const start = (groupedPage.value - 1) * groupedPageSize.value
  return groupedRows.value.slice(start, start + groupedPageSize.value)
})

const allKnownActionableIDs = computed<string[]>(() => {
  const ids = new Set<string>()
  for (const f of actionableFindings.value) {
    ids.add(f.id)
  }
  for (const row of groupedRows.value) {
    if (row.kind === 'package') {
      for (const id of row.actionableIDs) ids.add(id)
    } else if ((row.finding.status === 'open' || row.finding.status === 'failed') && row.finding.fix_command) {
      ids.add(row.finding.id)
    }
  }
  return Array.from(ids)
})

const allGroupedActionableSelected = computed(() => {
  const ids = allKnownActionableIDs.value
  return ids.length > 0 && ids.every(id => selectedFindingIDs.value.includes(id))
})

function toggleSelectAllGrouped(ev: Event) {
  const checked = (ev.target as HTMLInputElement).checked
  selectedFindingIDs.value = checked ? [...allKnownActionableIDs.value] : []
}

function isGroupSelected(row: { actionableIDs: string[] }): boolean {
  return row.actionableIDs.length > 0 && row.actionableIDs.every(id => selectedFindingIDs.value.includes(id))
}

function toggleSelectGroup(row: { actionableIDs: string[] }, ev: Event) {
  const checked = (ev.target as HTMLInputElement).checked
  const set = new Set(selectedFindingIDs.value)
  for (const id of row.actionableIDs) {
    if (checked) set.add(id)
    else set.delete(id)
  }
  selectedFindingIDs.value = Array.from(set)
}

function isGroupExpanded(key: string): boolean {
  return expandedGroupKeys.value.includes(key)
}

function toggleExpandGroup(key: string) {
  if (expandedGroupKeys.value.includes(key)) {
    expandedGroupKeys.value = expandedGroupKeys.value.filter(k => k !== key)
  } else {
    expandedGroupKeys.value = [...expandedGroupKeys.value, key]
  }
}

const consolidatedDialog = ref<HTMLDialogElement>()
const consolidatedPlan = ref<SecurityRemediationPlan | null>(null)
const consolidatedCmdOverrides = reactive<Record<string, string>>({})
const consolidatedConfirmed = ref(false)
const consolidatedBusy = ref(false)
const consolidatedError = ref('')
const consolidatedResult = ref<SecurityConsolidatedResult | null>(null)
const consolidatedTargetIDs = ref<string[]>([])

async function openConsolidatedPlanDialog(explicitIDs?: string[]) {
  if (busy.value || consolidatedBusy.value) return
  consolidatedError.value = ''
  consolidatedResult.value = null
  consolidatedConfirmed.value = false
  consolidatedBusy.value = true
  try {
    const plan = explicitIDs && explicitIDs.length > 0
      ? await fetchSecurityRemediationPlan({ ids: explicitIDs })
      : await fetchSecurityRemediationPlan({
          status: 'open',
          severity: filterSeverity.value,
          category: filterCategory.value,
          asset_type: filterAssetType.value,
          asset_id: filterAssetID.value,
          kev_only: filterKEVOnly.value,
          query: filterQuery.value.trim(),
        })
    consolidatedPlan.value = plan
    for (const key of Object.keys(consolidatedCmdOverrides)) {
      delete consolidatedCmdOverrides[key]
    }
    const targetIDs: string[] = []
    for (const asset of plan.assets || []) {
      if (asset.merged_pkg_command) {
        consolidatedCmdOverrides[asset.asset_key] = asset.merged_pkg_command
      }
      for (const pg of asset.package_groups || []) {
        for (const f of pg.findings || []) {
          if ((f.status === 'open' || f.status === 'failed') && (f.fix_command || asset.merged_pkg_command)) {
            targetIDs.push(f.id)
          }
        }
      }
      for (const ba of asset.baseline_actions || []) {
        if (ba.can_auto_fix) {
          for (const id of ba.finding_ids || []) {
            targetIDs.push(id)
          }
        }
      }
    }
    consolidatedTargetIDs.value = Array.from(new Set(targetIDs))
    await nextTick()
    if (!consolidatedDialog.value?.open) {
      consolidatedDialog.value?.showModal()
    }
  } catch (error) {
    pageError.value = errorText(error)
  } finally {
    consolidatedBusy.value = false
  }
}

async function executeConsolidatedPlan() {
  if (consolidatedBusy.value) return
  if (!consolidatedConfirmed.value) {
    consolidatedError.value = msg('securityCenter.confirmCheckboxRequired')
    return
  }
  if (!consolidatedTargetIDs.value.length) {
    consolidatedError.value = msg('securityCenter.planNoAutoFixable')
    return
  }
  consolidatedBusy.value = true
  consolidatedError.value = ''
  try {
    const overrides: Record<string, string> = {}
    for (const asset of consolidatedPlan.value?.assets || []) {
      const cmd = (consolidatedCmdOverrides[asset.asset_key] || '').trim()
      if (cmd && cmd !== (asset.merged_pkg_command || '').trim()) {
        overrides[asset.asset_key] = cmd
      }
    }
    const res = await batchRemediateSecurityFindings(consolidatedTargetIDs.value, true, overrides)
    consolidatedResult.value = res
    selectedFindingIDs.value = []
    await refresh()
    pageNotice.value = msg('securityCenter.consolidatedDoneNotice', [
      String(res.executed_commands),
      String(res.fixed_count),
      String(res.failed_count),
    ])
  } catch (error) {
    consolidatedError.value = errorText(error)
  } finally {
    consolidatedBusy.value = false
  }
}

async function runBatchRemediate() {
  if (!selectedFindingIDs.value.length || busy.value) return
  await openConsolidatedPlanDialog(selectedFindingIDs.value)
}

async function handleClearFindings() {
  if (busy.value) return
  const targetAssetID = filterAssetID.value.trim()
  const promptText = targetAssetID && activeFilteredAssetName.value
    ? display(msg('securityCenter.clearAssetFindingsConfirm', [activeFilteredAssetName.value]))
    : display(msg('securityCenter.clearAllFindingsConfirm'))
  const ok = await confirmAction(promptText, { danger: true })
  if (!ok) return
  busy.value = 'clear-findings'
  pageError.value = ''
  pageNotice.value = ''
  try {
    const res = await clearSecurityFindings(targetAssetID)
    selectedFindingIDs.value = []
    expandedGroupKeys.value = []
    findingsPage.value = 1
    groupedPage.value = 1
    if (targetAssetID) {
      filterAssetID.value = ''
    }
    await refresh()
    pageNotice.value = msg('securityCenter.clearFindingsDoneNotice', [String(res.deleted)])
  } catch (error) {
    pageError.value = errorText(error)
  } finally {
    busy.value = ''
  }
}

// Security Sources Management
const sourceDialog = ref<HTMLDialogElement>()
const sourceForm = reactive({
  id: '',
  builtin: false,
  name: '',
  kind: 'custom_url' as 'osv' | 'cisa_kev' | 'custom_url' | 'custom_json',
  url: '',
  rulesText: '',
  enabled: true,
})
const sourceBusy = ref(false)
const sourceError = ref('')

const sampleCustomRules: SecurityCustomRule[] = [
  {
    id: 'CUSTOM-CVE-2024-6387',
    cve: 'CVE-2024-6387',
    title: 'OpenSSH regreSSHion RCE',
    severity: 'critical',
    description: 'OpenSSH server signal handler race condition vulnerability',
    os: 'linux',
    package: 'openssh-server',
    version_lt: '1:9.8p1-1',
    fix_command: '',
    fix_explanation: 'Upgrade openssh-server via system package manager',
  },
]

async function openSourceDialog(src?: SecuritySource) {
  sourceError.value = ''
  if (src) {
    sourceForm.id = src.id
    sourceForm.builtin = src.builtin
    sourceForm.name = src.name
    sourceForm.kind = src.kind
    sourceForm.url = src.url || ''
    sourceForm.rulesText = src.rules?.length ? JSON.stringify(src.rules, null, 2) : '[]'
    sourceForm.enabled = src.enabled
  } else {
    sourceForm.id = ''
    sourceForm.builtin = false
    sourceForm.name = ''
    sourceForm.kind = 'custom_json'
    sourceForm.url = ''
    sourceForm.rulesText = JSON.stringify(sampleCustomRules, null, 2)
    sourceForm.enabled = true
  }
  await nextTick()
  if (sourceDialog.value && !sourceDialog.value.open) {
    sourceDialog.value.showModal()
  }
}

function insertSampleRules() {
  sourceForm.rulesText = JSON.stringify(sampleCustomRules, null, 2)
}

async function submitSourceForm() {
  if (sourceBusy.value) return
  sourceError.value = ''
  let parsedRules: SecurityCustomRule[] | undefined
  if (sourceForm.kind === 'custom_json') {
    try {
      const raw = JSON.parse(sourceForm.rulesText || '[]')
      parsedRules = Array.isArray(raw) ? raw : Array.isArray(raw?.rules) ? raw.rules : null
      if (!parsedRules) {
        sourceError.value = msg('securityCenter.rulesInvalidJSON')
        return
      }
    } catch {
      sourceError.value = msg('securityCenter.rulesInvalidJSON')
      return
    }
  }
  sourceBusy.value = true
  try {
    await saveSecuritySource({
      id: sourceForm.id || undefined,
      name: sourceForm.name.trim(),
      kind: sourceForm.kind,
      url: sourceForm.kind === 'custom_json' ? '' : sourceForm.url.trim(),
      rules: parsedRules,
      enabled: sourceForm.enabled,
    })
    sourceDialog.value?.close()
    await refresh()
    pageNotice.value = msg('securityCenter.sourceSavedNotice')
  } catch (error) {
    sourceError.value = errorText(error)
  } finally {
    sourceBusy.value = false
  }
}

async function handleSyncSource(src: SecuritySource) {
  if (busy.value) return
  busy.value = `sync:${src.id}`
  pageError.value = ''
  pageNotice.value = ''
  try {
    const res = await syncSecuritySource(src.id)
    await refresh()
    pageNotice.value = msg('securityCenter.sourceSyncedNotice', [
      displaySourceName(res.item),
      String(res.item.item_count),
    ])
  } catch (error) {
    await refresh()
    pageError.value = errorText(error)
  } finally {
    busy.value = ''
  }
}

async function handleToggleSource(src: SecuritySource) {
  if (busy.value) return
  busy.value = `toggle-src:${src.id}`
  pageError.value = ''
  try {
    await saveSecuritySource({
      id: src.id,
      name: src.name,
      kind: src.kind,
      url: src.url,
      rules: src.rules,
      enabled: !src.enabled,
    })
    await refresh()
  } catch (error) {
    pageError.value = errorText(error)
  } finally {
    busy.value = ''
  }
}

async function handleDeleteSource(src: SecuritySource) {
  if (src.builtin || busy.value) return
  const ok = await confirmAction(
    display(msg('securityCenter.deleteSourceConfirm', [src.name])),
    { danger: true },
  )
  if (!ok) return
  busy.value = `del-src:${src.id}`
  pageError.value = ''
  try {
    await deleteSecuritySource(src.id)
    await refresh()
    pageNotice.value = msg('securityCenter.sourceDeletedNotice')
  } catch (error) {
    pageError.value = errorText(error)
  } finally {
    busy.value = ''
  }
}

// Inspection Policies Management
const policyDialog = ref<HTMLDialogElement>()
const policyForm = reactive({
  id: '',
  name: '',
  enabled: true,
  interval_minutes: 720,
  include_gateway: true,
  target_mode: 'all' as 'none' | 'all' | 'tags' | 'ids',
  target_tags: [] as string[],
  target_ids: [] as string[],
  tunnel_mode: 'all' as 'none' | 'all' | 'ids',
  tunnel_ids: [] as string[],
  ai_assist: false,
  ai_model_id: '',
})
const policyBusy = ref(false)
const policyError = ref('')

async function openPolicyDialog(p?: SecurityPolicy) {
  policyError.value = ''
  if (p) {
    policyForm.id = p.id
    policyForm.name = p.name
    policyForm.enabled = p.enabled
    policyForm.interval_minutes = p.interval_minutes
    policyForm.include_gateway = p.include_gateway
    policyForm.target_mode = p.target_mode
    policyForm.target_tags = [...(p.target_tags || [])]
    policyForm.target_ids = [...(p.target_ids || [])]
    policyForm.tunnel_mode = p.tunnel_mode
    policyForm.tunnel_ids = [...(p.tunnel_ids || [])]
    policyForm.ai_assist = p.ai_assist
    policyForm.ai_model_id = p.ai_model_id || ''
  } else {
    policyForm.id = ''
    policyForm.name = ''
    policyForm.enabled = true
    policyForm.interval_minutes = 720
    policyForm.include_gateway = true
    policyForm.target_mode = 'all'
    policyForm.target_tags = []
    policyForm.target_ids = []
    policyForm.tunnel_mode = 'all'
    policyForm.tunnel_ids = []
    policyForm.ai_assist = false
    policyForm.ai_model_id = aiModels.value[0]?.id || ''
  }
  await nextTick()
  if (policyDialog.value && !policyDialog.value.open) {
    policyDialog.value.showModal()
  }
}

function toggleArrayItem(arr: string[], value: string) {
  const idx = arr.indexOf(value)
  if (idx >= 0) arr.splice(idx, 1)
  else arr.push(value)
}

async function submitPolicyForm() {
  if (policyBusy.value) return
  policyError.value = ''
  policyBusy.value = true
  try {
    await saveSecurityPolicy({
      id: policyForm.id || undefined,
      name: policyForm.name.trim(),
      enabled: policyForm.enabled,
      interval_minutes: Number(policyForm.interval_minutes) || 720,
      include_gateway: policyForm.include_gateway,
      target_mode: policyForm.target_mode,
      target_tags: policyForm.target_tags,
      target_ids: policyForm.target_ids,
      tunnel_mode: policyForm.tunnel_mode,
      tunnel_ids: policyForm.tunnel_ids,
      ai_assist: policyForm.ai_assist,
      ai_model_id: policyForm.ai_model_id,
    })
    policyDialog.value?.close()
    await refresh()
    pageNotice.value = msg('securityCenter.policySavedNotice')
  } catch (error) {
    policyError.value = errorText(error)
  } finally {
    policyBusy.value = false
  }
}

async function handleTogglePolicy(p: SecurityPolicy) {
  if (busy.value) return
  busy.value = `toggle-pol:${p.id}`
  pageError.value = ''
  try {
    await saveSecurityPolicy({
      id: p.id,
      name: p.name,
      enabled: !p.enabled,
      interval_minutes: p.interval_minutes,
      include_gateway: p.include_gateway,
      target_mode: p.target_mode,
      target_tags: p.target_tags,
      target_ids: p.target_ids,
      tunnel_mode: p.tunnel_mode,
      tunnel_ids: p.tunnel_ids,
      ai_assist: p.ai_assist,
      ai_model_id: p.ai_model_id,
    })
    await refresh()
  } catch (error) {
    pageError.value = errorText(error)
  } finally {
    busy.value = ''
  }
}

async function handleDeletePolicy(p: SecurityPolicy) {
  if (p.id === 'default-policy' || busy.value) return
  const ok = await confirmAction(
    display(msg('securityCenter.deletePolicyConfirm', [p.name])),
    { danger: true },
  )
  if (!ok) return
  busy.value = `del-pol:${p.id}`
  pageError.value = ''
  try {
    await deleteSecurityPolicy(p.id)
    await refresh()
    pageNotice.value = msg('securityCenter.policyDeletedNotice')
  } catch (error) {
    pageError.value = errorText(error)
  } finally {
    busy.value = ''
  }
}

async function submitNotifySettings() {
  if (notifyBusy.value || busy.value) return
  notifyBusy.value = 'save'
  pageError.value = ''
  pageNotice.value = ''
  try {
    const res = await saveSecurityNotifications(buildNotifyInput())
    applyNotifySettingsView(res.settings)
    const ov = await getSecurityOverview()
    overview.value = ov
    emit('overview-change', ov)
    pageNotice.value = msg('securityCenter.notifySavedNotice')
  } catch (error) {
    pageError.value = errorText(error)
  } finally {
    notifyBusy.value = ''
  }
}

async function handleTestNotify(channel: 'webhook' | 'smtp') {
  if (notifyBusy.value || busy.value) return
  notifyBusy.value = `test-${channel}`
  pageError.value = ''
  pageNotice.value = ''
  try {
    await testSecurityNotification(channel, buildNotifyInput())
    const nRes = await getSecurityNotifications()
    notifyHistory.value = nRes.history || []
    pageNotice.value =
      channel === 'webhook'
        ? msg('securityCenter.notifyWebhookTestOk')
        : msg('securityCenter.notifySMTPTestOk')
  } catch (error) {
    pageError.value = errorText(error)
    const nRes = await getSecurityNotifications().catch(() => null)
    if (nRes) notifyHistory.value = nRes.history || []
  } finally {
    notifyBusy.value = ''
  }
}

defineExpose({ refresh })
</script>

<template>
  <section v-if="active" class="security-workspace">
    <div class="page-heading">
      <div>
        <h1>{{ t('securityCenter.title') }}</h1>
        <p class="muted">{{ t('securityCenter.subtitle') }}</p>
      </div>
      <div class="page-heading-actions">
        <button
          v-if="subTab === 'sources'"
          type="button"
          data-add-security-source
          :disabled="!!busy"
          @click="openSourceDialog()"
        >
          {{ t('securityCenter.addSource') }}
        </button>
        <button
          v-if="subTab === 'policies'"
          type="button"
          data-add-security-policy
          :disabled="!!busy"
          @click="openPolicyDialog()"
        >
          {{ t('securityCenter.addPolicy') }}
        </button>
        <button
          type="button"
          data-open-scope-dialog
          :disabled="!!busy"
          @click="openScopeDialog()"
        >
          {{ t('securityCenter.scopeSettingsBtn') }}
        </button>
        <button
          type="button"
          class="primary"
          data-run-security-inspect
          :disabled="!!busy || overview.running"
          @click="triggerImmediateInspect()"
        >
          {{ busy === 'inspect-now' || overview.running ? t('securityCenter.inspecting') : t('securityCenter.inspectNow') }}
        </button>
      </div>
    </div>

    <!-- Unconfigured Scope Prompt OR Unified Status & Scope Strip -->
    <div v-if="loaded && !overview.scope_configured" class="sec-scope-alert" role="status" data-scope-unconfigured-banner>
      <div class="sec-scope-alert-text">
        <strong>{{ t('securityCenter.scopeUnconfiguredTitle') }}</strong>
        <span>{{ t('securityCenter.scopeUnconfiguredDesc') }}</span>
      </div>
      <button type="button" class="primary" data-open-scope-dialog-banner @click="openScopeDialog()">
        {{ t('securityCenter.configureScopeNowBtn') }}
      </button>
    </div>
    <section
      v-else-if="(loaded && overview.scope_configured) || (liveProgress && (liveProgress.running || liveProgress.run_id))"
      class="sec-status-strip"
      :class="{ 'is-running': liveProgress?.running }"
      data-scope-summary-bar
      data-inspect-progress-card
    >
      <div class="sec-status-strip-row">
        <div class="sec-status-strip-main">
          <template v-if="liveProgress && (liveProgress.running || liveProgress.run_id)">
            <span class="status-pill" :class="liveProgress.running ? 'sec-st-open' : 'sec-st-fixed'">
              <i></i>{{ liveProgress.running ? t('securityCenter.progressRunning') : progressPhaseLabel(liveProgress.phase) }}
            </span>
            <span v-if="liveProgress.current_asset" class="badge">{{ display(liveProgress.current_asset) }}</span>
            <span class="sec-status-nums">
              {{ display(`${liveProgress.completed_assets + liveProgress.failed_assets} / ${liveProgress.total_assets}`) }}
              · {{ t('securityCenter.progressFindings', [String(liveProgress.findings_so_far)]) }}
            </span>
            <span v-if="liveProgress.failed_assets > 0" class="sec-sync-err">
              {{ t('securityCenter.progressFailed', [String(liveProgress.failed_assets)]) }}
            </span>
            <span v-if="loaded && overview.scope_configured" class="sec-scope-sep" aria-hidden="true">|</span>
          </template>
          <span
            v-if="loaded && overview.scope_configured"
            class="sec-status-scope-text muted"
            :title="`${t('securityCenter.scopeTargetsLabel')}: ${activeTargetScopeSummary} | ${t('securityCenter.scopeChecksLabel')}: ${activeCheckScopeSummary}`"
          >
            {{ activeTargetScopeSummary }} · {{ activeCheckScopeSummary }}
          </span>
        </div>
        <div class="sec-status-strip-actions">
          <button
            v-if="liveProgress?.logs?.length"
            type="button"
            class="inline-link"
            data-toggle-progress-logs
            @click="showProgressLogs = !showProgressLogs"
          >
            {{ showProgressLogs ? t('securityCenter.hideProgressLogs') : t('securityCenter.showProgressLogs') }}
          </button>
          <button v-if="loaded && overview.scope_configured" type="button" class="inline-link" @click="openScopeDialog()">
            {{ t('securityCenter.editScopeLink') }}
          </button>
        </div>
      </div>
      <div
        v-if="liveProgress?.running"
        class="sec-progress-bar-track"
        role="progressbar"
        :aria-valuenow="progressPercent"
        aria-valuemin="0"
        aria-valuemax="100"
      >
        <div class="sec-progress-bar-fill" :style="{ width: `${progressPercent}%` }"></div>
      </div>
      <div v-if="liveProgress?.running && liveProgress.current_step" class="sec-progress-step muted" data-progress-step-text>
        {{ display(liveProgress.current_step) }}
      </div>
      <pre v-if="showProgressLogs && liveProgress?.logs?.length" class="sec-progress-logs" data-progress-logs>{{ liveProgress.logs.join('\n') }}</pre>
    </section>

    <div v-if="pageError" class="notice notice-error" role="alert">
      <span>{{ display(pageError) }}</span>
      <button type="button" :aria-label="t('feature.close')" @click="pageError = ''">×</button>
    </div>
    <div v-if="pageNotice" class="notice" role="status">
      <span>{{ display(pageNotice) }}</span>
      <button type="button" :aria-label="t('feature.close')" @click="pageNotice = ''">×</button>
    </div>

    <!-- Compact Interactive Metrics Strip (click to filter) -->
    <div class="security-stats">
      <button
        type="button"
        class="sec-stat-card sec-stat-clickable"
        :class="{ 'is-selected': subTab === 'findings' && filterStatus === 'open' && filterSeverity === 'all' && !filterKEVOnly && !filterAssetID }"
        data-stat-open
        @click="applyStatFilter('open')"
      >
        <span class="sec-stat-label">{{ t('securityCenter.statOpen') }}</span>
        <strong class="sec-stat-value">{{ display(overview.open_total) }}</strong>
      </button>
      <div
        class="sec-stat-card sec-stat-split"
        :class="{
          'is-critical': overview.critical_open > 0 || overview.high_open > 0,
          'is-selected': subTab === 'findings' && (filterSeverity === 'critical' || filterSeverity === 'high'),
        }"
      >
        <span class="sec-stat-label">{{ t('securityCenter.statCritHigh') }}</span>
        <span class="sec-stat-split-values">
          <button
            type="button"
            class="sec-stat-inline-btn"
            :class="{ active: filterSeverity === 'critical' }"
            data-stat-critical
            :title="t('securityCenter.sevCritical')"
            @click="applyStatFilter('critical')"
          >{{ display(overview.critical_open) }}</button>
          <span class="muted">/</span>
          <button
            type="button"
            class="sec-stat-inline-btn"
            :class="{ active: filterSeverity === 'high' }"
            data-stat-high
            :title="t('securityCenter.sevHigh')"
            @click="applyStatFilter('high')"
          >{{ display(overview.high_open) }}</button>
        </span>
      </div>
      <button
        type="button"
        class="sec-stat-card sec-stat-clickable"
        :class="{ 'is-kev': overview.kev_open > 0, 'is-selected': subTab === 'findings' && filterKEVOnly }"
        data-stat-kev
        @click="applyStatFilter('kev')"
      >
        <span class="sec-stat-label">{{ t('securityCenter.statKEV') }}</span>
        <strong class="sec-stat-value">{{ display(overview.kev_open) }}</strong>
      </button>
      <button
        type="button"
        class="sec-stat-card sec-stat-clickable"
        :class="{ 'is-good': overview.fixed_total > 0, 'is-selected': subTab === 'findings' && filterStatus === 'fixed' }"
        data-stat-fixed
        @click="applyStatFilter('fixed')"
      >
        <span class="sec-stat-label">{{ t('securityCenter.statFixed') }}</span>
        <strong class="sec-stat-value">{{ display(overview.fixed_total) }}</strong>
      </button>
    </div>

    <!-- Section Sub-tabs -->
    <div class="sec-subtabs" role="tablist" :aria-label="t('securityCenter.title')">
      <button
        type="button"
        role="tab"
        data-sec-tab="findings"
        :aria-selected="subTab === 'findings'"
        :class="{ active: subTab === 'findings' }"
        @click="subTab = 'findings'"
      >
        {{ t('securityCenter.tabFindings') }}
        <span class="badge">{{ display(overview.open_total) }}</span>
      </button>
      <button
        type="button"
        role="tab"
        data-sec-tab="sources"
        :aria-selected="subTab === 'sources'"
        :class="{ active: subTab === 'sources' }"
        @click="subTab = 'sources'"
      >
        {{ t('securityCenter.tabSources') }}
        <span class="badge">{{ display(sources.length) }}</span>
      </button>
      <button
        type="button"
        role="tab"
        data-sec-tab="policies"
        :aria-selected="subTab === 'policies'"
        :class="{ active: subTab === 'policies' }"
        @click="subTab = 'policies'"
      >
        {{ t('securityCenter.tabPolicies') }}
        <span class="badge">{{ display(policies.length) }}</span>
      </button>
      <button
        type="button"
        role="tab"
        data-sec-tab="notifications"
        :aria-selected="subTab === 'notifications'"
        :class="{ active: subTab === 'notifications' }"
        @click="subTab = 'notifications'"
      >
        {{ t('securityCenter.tabNotifications') }}
        <span class="badge">{{ display(enabledNotifyChannelsCount) }}</span>
      </button>
    </div>

    <!-- TAB 1: Findings & Remediation -->
    <template v-if="subTab === 'findings'">
      <section class="connection-list">
      <div class="list-toolbar sec-toolbar">
        <div class="sec-toolbar-left">
          <strong>{{ t('securityCenter.findingsListTitle') }}</strong>
          <span class="badge">{{ display(findingsTotal) }}</span>
          <div class="sec-view-switch" role="group" :aria-label="t('securityCenter.viewModeLabel')">
            <button
              type="button"
              data-view-mode="grouped"
              :class="{ active: findingsViewMode === 'grouped' }"
              @click="findingsViewMode = 'grouped'"
            >
              {{ t('securityCenter.viewGrouped') }}
            </button>
            <button
              type="button"
              data-view-mode="detail"
              :class="{ active: findingsViewMode === 'detail' }"
              @click="findingsViewMode = 'detail'"
            >
              {{ t('securityCenter.viewDetail') }}
            </button>
          </div>
          <button
            v-if="overview.open_total > 0"
            type="button"
            class="sec-plan-trigger-btn"
            data-open-global-plan
            :disabled="!!busy || consolidatedBusy"
            @click="openConsolidatedPlanDialog()"
          >
            {{ t('securityCenter.globalPlanBtn') }}
          </button>
          <button
            v-if="findingsTotal > 0 || overview.open_total > 0"
            type="button"
            class="sec-clear-findings-btn"
            data-clear-findings
            :disabled="!!busy || consolidatedBusy || overview.running"
            @click="handleClearFindings"
          >
            {{ t('securityCenter.clearFindingsBtn') }}
          </button>
          <span v-if="activeFilteredAssetName" class="badge sec-active-asset-chip">
            {{ t('securityCenter.filteredAssetPrefix') }} {{ activeFilteredAssetName }}
            <button type="button" class="sec-chip-clear" :aria-label="t('feature.close')" @click="clearAssetFilter">×</button>
          </span>
          <button
            v-if="assetSummaries.length > 0"
            type="button"
            class="inline-link sec-asset-toggle-link"
            data-toggle-asset-summary
            @click="showAssetSummary = !showAssetSummary"
          >
            {{ t('securityCenter.assetSummaryTitle') }} ({{ display(assetSummaries.length) }}) · {{ showAssetSummary ? t('securityCenter.collapseBtn') : t('securityCenter.expandBtn') }}
          </button>
          <button
            v-if="selectedFindingIDs.length > 0"
            type="button"
            class="primary sec-batch-btn"
            data-batch-remediate
            :disabled="!!busy || consolidatedBusy"
            @click="runBatchRemediate"
          >
            {{ display(t('securityCenter.batchFixAction', [String(selectedFindingIDs.length)])) }}
          </button>
        </div>
        <div class="connection-filters sec-filters">
          <label class="checkbox-label sec-kev-toggle">
            <input v-model="filterKEVOnly" type="checkbox" />
            <span>{{ t('securityCenter.filterKEVOnly') }}</span>
          </label>
          <span class="polished-select">
            <select v-model="filterStatus" :aria-label="t('securityCenter.filterStatus')">
              <option value="all">{{ t('securityCenter.statusAll') }}</option>
              <option value="open">{{ t('securityCenter.statusOpen') }}</option>
              <option value="failed">{{ t('securityCenter.statusFailed') }}</option>
              <option value="fixed">{{ t('securityCenter.statusFixed') }}</option>
              <option value="ignored">{{ t('securityCenter.statusIgnored') }}</option>
            </select>
          </span>
          <span class="polished-select">
            <select v-model="filterSeverity" :aria-label="t('securityCenter.filterSeverity')">
              <option value="all">{{ t('securityCenter.sevAll') }}</option>
              <option value="critical">{{ t('securityCenter.sevCritical') }}</option>
              <option value="high">{{ t('securityCenter.sevHigh') }}</option>
              <option value="medium">{{ t('securityCenter.sevMedium') }}</option>
              <option value="low">{{ t('securityCenter.sevLow') }}</option>
            </select>
          </span>
          <span class="polished-select">
            <select v-model="filterCategory" data-filter-category :aria-label="t('securityCenter.filterCategory')">
              <option value="all">{{ t('securityCenter.catAll') }}</option>
              <option value="package_vuln">{{ t('securityCenter.catPackageVuln') }}</option>
              <option value="baseline">{{ t('securityCenter.catBaseline') }}</option>
              <option value="custom_rule">{{ t('securityCenter.catCustomRule') }}</option>
            </select>
          </span>
          <span class="polished-select">
            <select v-model="filterAssetType" :aria-label="t('securityCenter.filterAsset')">
              <option value="all">{{ t('securityCenter.assetAll') }}</option>
              <option value="target">{{ t('securityCenter.assetTarget') }}</option>
              <option value="tunnel">{{ t('securityCenter.assetTunnel') }}</option>
              <option value="gateway">{{ t('securityCenter.assetGateway') }}</option>
            </select>
          </span>
          <input
            v-model="filterQuery"
            class="search"
            :aria-label="t('securityCenter.searchPlaceholder')"
            :placeholder="t('securityCenter.searchPlaceholder')"
          />
        </div>
      </div>

      <!-- Integrated Compact Per-Asset Vulnerability Strip -->
      <div v-if="assetSummaries.length > 0 && showAssetSummary" class="sec-asset-strip" data-asset-summary-section>
        <div class="sec-asset-summary-grid">
          <div
            v-for="asset in assetSummaries"
            :key="`${asset.asset_type}:${asset.asset_id}`"
            class="sec-asset-card"
            :class="{ 'is-selected': filterAssetID === asset.asset_id }"
            :data-asset-summary-card="asset.asset_id"
            :title="`${displayAssetSummaryName(asset)} · ${assetTypeLabel(asset.asset_type)}${asset.os_distro ? ' · ' + asset.os_distro : ''}`"
          >
            <button
              type="button"
              class="sec-asset-card-head"
              @click="selectAssetFilter(asset, 'all', 'all')"
            >
              <strong class="sec-asset-name">{{ displayAssetSummaryName(asset) }}</strong>
              <span class="sec-asset-total" :class="{ 'is-danger': asset.critical_open > 0 || asset.kev_open > 0 }">
                {{ display(asset.open_total) }}
              </span>
            </button>
            <div class="sec-asset-card-cats">
              <button
                v-if="asset.pkg_vuln_open > 0"
                type="button"
                class="sec-cat-pill"
                :class="{ active: filterAssetID === asset.asset_id && filterCategory === 'package_vuln' }"
                :data-asset-cat="`${asset.asset_id}:package_vuln`"
                @click="selectAssetFilter(asset, 'package_vuln', 'all')"
              >
                {{ t('securityCenter.catPackageShort') }}<strong>{{ display(asset.pkg_vuln_open) }}</strong>
              </button>
              <button
                v-if="asset.baseline_open > 0"
                type="button"
                class="sec-cat-pill"
                :class="{ active: filterAssetID === asset.asset_id && filterCategory === 'baseline' }"
                :data-asset-cat="`${asset.asset_id}:baseline`"
                @click="selectAssetFilter(asset, 'baseline', 'all')"
              >
                {{ t('securityCenter.catBaselineShort') }}<strong>{{ display(asset.baseline_open) }}</strong>
              </button>
              <button
                v-if="asset.custom_open > 0"
                type="button"
                class="sec-cat-pill"
                :class="{ active: filterAssetID === asset.asset_id && filterCategory === 'custom_rule' }"
                :data-asset-cat="`${asset.asset_id}:custom_rule`"
                @click="selectAssetFilter(asset, 'custom_rule', 'all')"
              >
                {{ t('securityCenter.catCustomShort') }}<strong>{{ display(asset.custom_open) }}</strong>
              </button>
              <button
                v-if="asset.critical_open > 0"
                type="button"
                class="sec-cat-pill is-crit"
                :class="{ active: filterAssetID === asset.asset_id && filterSeverity === 'critical' }"
                @click="selectAssetFilter(asset, 'all', 'critical')"
              >
                {{ t('securityCenter.sevCritical') }}<strong>{{ display(asset.critical_open) }}</strong>
              </button>
              <button
                v-if="asset.high_open > 0"
                type="button"
                class="sec-cat-pill is-high"
                :class="{ active: filterAssetID === asset.asset_id && filterSeverity === 'high' }"
                @click="selectAssetFilter(asset, 'all', 'high')"
              >
                {{ t('securityCenter.sevHigh') }}<strong>{{ display(asset.high_open) }}</strong>
              </button>
              <span v-if="asset.open_total === 0" class="muted sec-asset-clean">✓ 0</span>
            </div>
          </div>
        </div>
      </div>

      <div v-if="loaded && findings.length === 0" class="empty-state">
        <div class="empty-icon">✓</div>
        <h2>{{ t('securityCenter.emptyFindingsTitle') }}</h2>
        <p class="muted">{{ t('securityCenter.emptyFindingsDesc') }}</p>
        <button type="button" :disabled="!!busy" @click="triggerImmediateInspect()">
          {{ t('securityCenter.inspectNow') }}
        </button>
      </div>

      <!-- Grouped by Package View (Default) -->
      <template v-else-if="findingsViewMode === 'grouped'">
        <div class="table-scroll">
          <table class="sec-findings-table sec-grouped-table">
            <thead>
              <tr>
                <th class="sec-check-col">
                  <input
                    type="checkbox"
                    :aria-label="t('securityCenter.selectAll')"
                    :checked="allGroupedActionableSelected"
                    :disabled="allKnownActionableIDs.length === 0"
                    @change="toggleSelectAllGrouped"
                  />
                </th>
                <th class="sec-sev-col">{{ t('securityCenter.colSeverity') }}</th>
                <th class="sec-vuln-col">{{ t('securityCenter.colPkgOrBaseline') }}</th>
                <th class="sec-asset-col">{{ t('securityCenter.colAsset') }}</th>
                <th class="sec-status-col">{{ t('securityCenter.colStatus') }}</th>
                <th class="actions-heading sec-actions-col">{{ t('securityCenter.colActions') }}</th>
              </tr>
            </thead>
            <tbody>
              <template v-for="row in pagedGroupedRows" :key="row.key">
                <!-- Package Group Row -->
                <template v-if="row.kind === 'package'">
                  <tr
                    class="sec-pkg-group-row"
                    :data-pkg-group="row.group.group_key"
                    :data-pkg-name="row.group.package_name"
                  >
                    <td class="sec-check-col">
                      <input
                        type="checkbox"
                        :aria-label="row.group.package_name"
                        :checked="isGroupSelected(row)"
                        :disabled="row.actionableIDs.length === 0"
                        @change="toggleSelectGroup(row, $event)"
                      />
                    </td>
                    <td class="sec-sev-col">
                      <div class="sec-sev-cell">
                        <span class="sec-sev-badge" :class="`sev-${row.group.highest_severity}`">{{ severityLabel(row.group.highest_severity) }}</span>
                        <span v-if="row.group.has_kev" class="sec-kev-badge" title="CISA Known Exploited Vulnerability">KEV</span>
                      </div>
                    </td>
                    <td class="sec-vuln-col">
                      <div class="sec-vuln-cell">
                        <div class="sec-pkg-head-line">
                          <button
                            type="button"
                            class="sec-vuln-trigger sec-pkg-title-btn"
                            data-expand-pkg-group
                            @click="toggleExpandGroup(row.key)"
                          >
                            <strong class="sec-vuln-title">{{ display(row.group.package_name) }}</strong>
                          </button>
                          <span class="badge sec-pkg-count-badge">
                            {{ t('securityCenter.pkgVulnCount', [String(row.group.finding_count)]) }}
                          </span>
                          <span v-if="row.group.current_version || row.group.target_version" class="sec-pkg-tag">
                            <code>{{ display(row.group.current_version || '?') }}</code>
                            <template v-if="row.group.target_version"> → <code>{{ display(row.group.target_version) }}</code></template>
                          </span>
                        </div>
                        <span v-if="row.group.findings[0]" class="sec-vuln-zh-note">
                          {{ displayFindingTitle(row.group.findings[0]) }}
                        </span>
                        <div class="sec-vuln-meta">
                          <span class="badge sec-cat-tag">{{ t('securityCenter.catPackageVuln') }}</span>
                          <span v-for="cve in row.group.cve_ids.slice(0, 3)" :key="cve" class="badge">{{ display(cve) }}</span>
                          <span v-if="row.group.cve_ids.length > 3" class="badge muted">+{{ display(row.group.cve_ids.length - 3) }}</span>
                          <button
                            type="button"
                            class="inline-link sec-expand-cves-btn"
                            data-toggle-group-cves
                            @click="toggleExpandGroup(row.key)"
                          >
                            {{ isGroupExpanded(row.key) ? t('securityCenter.collapseCVEsBtn') : t('securityCenter.expandCVEsBtn', [String(row.group.finding_count)]) }}
                          </button>
                        </div>
                      </div>
                    </td>
                    <td class="sec-asset-col">
                      <div class="sec-asset-cell">
                        <strong>{{ displayAssetName(row.group.findings[0]) }}</strong>
                        <small class="muted">{{ assetTypeLabel(row.group.asset_type) }}<template v-if="row.group.os_distro"> · {{ display(row.group.os_distro) }}</template></small>
                      </div>
                    </td>
                    <td class="sec-status-col">
                      <div class="sec-status-cell">
                        <span class="status-pill" :class="`sec-st-${row.group.findings[0]?.status || 'open'}`">
                          <i></i>{{ statusLabel(row.group.findings[0]?.status || 'open') }}
                        </span>
                        <small v-if="row.group.findings[0]?.first_seen_at" class="sec-date-line muted">
                          {{ t('securityCenter.discoveredPrefix') }} {{ display(formatDate(row.group.findings[0].first_seen_at)) }}
                        </small>
                      </div>
                    </td>
                    <td class="sec-actions-col">
                      <div class="row-actions">
                        <button
                          v-if="row.actionableIDs.length > 0"
                          type="button"
                          class="primary"
                          data-upgrade-pkg-group
                          :disabled="!!busy || consolidatedBusy"
                          @click="openConsolidatedPlanDialog(row.actionableIDs)"
                        >
                          {{ t('securityCenter.upgradePkgBtn') }}
                        </button>
                        <button
                          type="button"
                          @click="toggleExpandGroup(row.key)"
                        >
                          {{ isGroupExpanded(row.key) ? t('securityCenter.collapseBtn') : t('securityCenter.detailBtn') }}
                        </button>
                      </div>
                    </td>
                  </tr>
                  <!-- Expanded CVE sub-rows -->
                  <tr v-if="isGroupExpanded(row.key)" class="sec-pkg-subrow" :data-pkg-expanded="row.group.group_key">
                    <td colspan="6">
                      <div class="sec-pkg-sublist">
                        <div
                          v-for="sub in row.group.findings"
                          :key="sub.id"
                          class="sec-pkg-subitem"
                          :data-sub-vuln-id="sub.vuln_id"
                        >
                          <div class="sec-pkg-subitem-left">
                            <span class="sec-sev-badge" :class="`sev-${sub.severity}`">{{ severityLabel(sub.severity) }}</span>
                            <span v-if="sub.is_kev" class="sec-kev-badge">KEV</span>
                            <button
                              type="button"
                              class="sec-vuln-trigger sec-subitem-title"
                              data-open-finding-title
                              @click="openFindingDialog(sub, false)"
                            >
                              <strong>{{ displayFindingTitle(sub) }}</strong>
                            </button>
                            <code>{{ display(sub.vuln_id) }}</code>
                            <span v-if="sub.fixed_version" class="muted">→ {{ display(sub.fixed_version) }}</span>
                          </div>
                          <div class="sec-pkg-subitem-actions">
                            <button type="button" class="inline-link" @click="openFindingDialog(sub, false)">
                              {{ t('securityCenter.detailBtn') }}
                            </button>
                            <button
                              v-if="sub.status !== 'fixed'"
                              type="button"
                              class="inline-link"
                              :disabled="!!busy"
                              @click="toggleIgnoreFinding(sub)"
                            >
                              {{ sub.status === 'ignored' ? t('securityCenter.reopenBtn') : t('securityCenter.ignoreBtn') }}
                            </button>
                          </div>
                        </div>
                      </div>
                    </td>
                  </tr>
                </template>

                <!-- Standalone Baseline / Custom Rule Row -->
                <tr v-else :data-finding-id="row.finding.id" :data-vuln-id="row.finding.vuln_id">
                  <td class="sec-check-col">
                    <input
                      type="checkbox"
                      :aria-label="displayFindingTitle(row.finding)"
                      :checked="selectedFindingIDs.includes(row.finding.id)"
                      :disabled="!(row.finding.status === 'open' || row.finding.status === 'failed') || !row.finding.fix_command"
                      @change="toggleSelectFinding(row.finding.id, $event)"
                    />
                  </td>
                  <td class="sec-sev-col">
                    <div class="sec-sev-cell">
                      <span class="sec-sev-badge" :class="`sev-${row.finding.severity}`">{{ severityLabel(row.finding.severity) }}</span>
                      <span v-if="row.finding.is_kev" class="sec-kev-badge" title="CISA Known Exploited Vulnerability">KEV</span>
                    </div>
                  </td>
                  <td class="sec-vuln-col">
                    <div class="sec-vuln-cell">
                      <button
                        type="button"
                        class="sec-vuln-trigger"
                        data-open-finding-title
                        @click="openFindingDialog(row.finding, false)"
                      >
                        <strong class="sec-vuln-title">{{ displayFindingTitle(row.finding) }}</strong>
                        <span v-if="displayFindingChineseNote(row.finding)" class="sec-vuln-zh-note">{{ displayFindingChineseNote(row.finding) }}</span>
                      </button>
                      <div class="sec-vuln-meta">
                        <span class="badge sec-cat-tag">{{ findingCategoryLabel(row.finding.category) }}</span>
                        <code>{{ display(row.finding.vuln_id) }}</code>
                        <span v-if="row.finding.ai_assessment" class="badge sec-ai-tag">AI</span>
                      </div>
                    </div>
                  </td>
                  <td class="sec-asset-col">
                    <div class="sec-asset-cell">
                      <strong>{{ displayAssetName(row.finding) }}</strong>
                      <small class="muted">{{ assetTypeLabel(row.finding.asset_type) }}<template v-if="row.finding.os_distro"> · {{ display(row.finding.os_distro) }}</template></small>
                    </div>
                  </td>
                  <td class="sec-status-col">
                    <div class="sec-status-cell">
                      <span class="status-pill" :class="`sec-st-${row.finding.status}`">
                        <i></i>{{ statusLabel(row.finding.status) }}
                      </span>
                      <small v-if="row.finding.first_seen_at" class="sec-date-line muted" data-finding-discovered>
                        {{ t('securityCenter.discoveredPrefix') }} {{ display(formatDate(row.finding.first_seen_at)) }}
                      </small>
                      <small v-if="row.finding.verified_at" class="sec-date-line sec-date-fixed" data-finding-fixed>
                        {{ t('securityCenter.fixedDatePrefix') }} {{ display(formatDate(row.finding.verified_at)) }}
                      </small>
                    </div>
                  </td>
                  <td class="sec-actions-col">
                    <div class="row-actions">
                      <button
                        v-if="(row.finding.status === 'open' || row.finding.status === 'failed') && row.finding.fix_kind !== 'gateway_setting'"
                        type="button"
                        class="primary"
                        data-remediate-finding
                        :disabled="!!busy"
                        @click="openFindingDialog(row.finding, true)"
                      >
                        {{ t('securityCenter.confirmFixBtn') }}
                      </button>
                      <button
                        type="button"
                        data-inspect-finding
                        @click="openFindingDialog(row.finding, false)"
                      >
                        {{ t('securityCenter.detailBtn') }}
                      </button>
                      <button
                        v-if="row.finding.status !== 'fixed'"
                        type="button"
                        :disabled="!!busy"
                        @click="toggleIgnoreFinding(row.finding)"
                      >
                        {{ row.finding.status === 'ignored' ? t('securityCenter.reopenBtn') : t('securityCenter.ignoreBtn') }}
                      </button>
                    </div>
                  </td>
                </tr>
              </template>
            </tbody>
          </table>
        </div>
        <Pagination
          :page="groupedPage"
          :page-size="groupedPageSize"
          :total="groupedTotal"
          :loading="loading"
          :label="t('securityCenter.findingsListTitle')"
          @change="onGroupedPageChange"
        />
      </template>

      <!-- Detail CVE View -->
      <template v-else>
      <div class="table-scroll">
        <table class="sec-findings-table">
          <thead>
            <tr>
              <th class="sec-check-col">
                <input
                  type="checkbox"
                  :aria-label="t('securityCenter.selectAll')"
                  :checked="allActionableSelected"
                  :disabled="actionableFindings.length === 0"
                  @change="toggleSelectAllActionable"
                />
              </th>
              <th class="sec-sev-col">{{ t('securityCenter.colSeverity') }}</th>
              <th class="sec-vuln-col">{{ t('securityCenter.colVuln') }}</th>
              <th class="sec-asset-col">{{ t('securityCenter.colAsset') }}</th>
              <th class="sec-status-col">{{ t('securityCenter.colStatus') }}</th>
              <th class="actions-heading sec-actions-col">{{ t('securityCenter.colActions') }}</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="item in findings" :key="item.id" :data-finding-id="item.id" :data-vuln-id="item.vuln_id">
              <td class="sec-check-col">
                <input
                  type="checkbox"
                  :aria-label="displayFindingTitle(item)"
                  :checked="selectedFindingIDs.includes(item.id)"
                  :disabled="!(item.status === 'open' || item.status === 'failed') || !item.fix_command"
                  @change="toggleSelectFinding(item.id, $event)"
                />
              </td>
              <td class="sec-sev-col">
                <div class="sec-sev-cell">
                  <span class="sec-sev-badge" :class="`sev-${item.severity}`">{{ severityLabel(item.severity) }}</span>
                  <span v-if="item.is_kev" class="sec-kev-badge" title="CISA Known Exploited Vulnerability">KEV</span>
                </div>
              </td>
              <td class="sec-vuln-col">
                <div class="sec-vuln-cell">
                  <button
                    type="button"
                    class="sec-vuln-trigger"
                    data-open-finding-title
                    @click="openFindingDialog(item, false)"
                  >
                    <strong class="sec-vuln-title">{{ displayFindingTitle(item) }}</strong>
                    <span v-if="displayFindingChineseNote(item)" class="sec-vuln-zh-note">{{ displayFindingChineseNote(item) }}</span>
                  </button>
                  <div class="sec-vuln-meta">
                    <span class="badge sec-cat-tag">{{ findingCategoryLabel(item.category) }}</span>
                    <code>{{ display(item.vuln_id) }}</code>
                    <span v-for="cve in item.cve_ids" :key="cve" class="badge">{{ display(cve) }}</span>
                    <span v-if="item.package_name" class="sec-pkg-tag">
                      {{ display(item.package_name) }}:
                      <code>{{ display(item.installed_version || '?') }}</code>
                      <template v-if="item.fixed_version"> → <code>{{ display(item.fixed_version) }}</code></template>
                    </span>
                    <span v-if="item.ai_assessment" class="badge sec-ai-tag">AI</span>
                  </div>
                </div>
              </td>
              <td class="sec-asset-col">
                <div class="sec-asset-cell">
                  <strong>{{ displayAssetName(item) }}</strong>
                  <small class="muted">{{ assetTypeLabel(item.asset_type) }}<template v-if="item.os_distro"> · {{ display(item.os_distro) }}</template></small>
                </div>
              </td>
              <td class="sec-status-col">
                <div class="sec-status-cell">
                  <span class="status-pill" :class="`sec-st-${item.status}`">
                    <i></i>{{ statusLabel(item.status) }}
                  </span>
                  <small v-if="item.first_seen_at" class="sec-date-line muted" data-finding-discovered>
                    {{ t('securityCenter.discoveredPrefix') }} {{ display(formatDate(item.first_seen_at)) }}
                  </small>
                  <small v-if="item.verified_at" class="sec-date-line sec-date-fixed" data-finding-fixed>
                    {{ t('securityCenter.fixedDatePrefix') }} {{ display(formatDate(item.verified_at)) }}
                  </small>
                </div>
              </td>
              <td class="sec-actions-col">
                <div class="row-actions">
                  <button
                    v-if="(item.status === 'open' || item.status === 'failed') && item.fix_kind !== 'gateway_setting'"
                    type="button"
                    class="primary"
                    data-remediate-finding
                    :disabled="!!busy"
                    @click="openFindingDialog(item, true)"
                  >
                    {{ t('securityCenter.confirmFixBtn') }}
                  </button>
                  <button
                    type="button"
                    data-inspect-finding
                    @click="openFindingDialog(item, false)"
                  >
                    {{ t('securityCenter.detailBtn') }}
                  </button>
                  <button
                    v-if="item.status !== 'fixed'"
                    type="button"
                    :disabled="!!busy"
                    @click="toggleIgnoreFinding(item)"
                  >
                    {{ item.status === 'ignored' ? t('securityCenter.reopenBtn') : t('securityCenter.ignoreBtn') }}
                  </button>
                </div>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
      <Pagination
        :page="findingsPage"
        :page-size="findingsPageSize"
        :total="findingsTotal"
        :loading="loading"
        :label="t('securityCenter.findingsListTitle')"
        @change="onFindingsPageChange"
      />
      </template>
      </section>
    </template>

    <!-- TAB 2: Vulnerability Feeds / Sources & Intel Catalog -->
    <template v-else-if="subTab === 'sources'">
      <div class="sec-intel-stats">
        <div class="sec-stat-card">
          <span class="sec-stat-label">{{ t('securityCenter.intelStatFeeds') }}</span>
          <strong class="sec-stat-value">{{ display(`${overview.enabled_feeds} / ${sources.length}`) }}</strong>
        </div>
        <div class="sec-stat-card">
          <span class="sec-stat-label">{{ t('securityCenter.intelStatTotal') }}</span>
          <strong class="sec-stat-value" data-intel-total-count>{{ display(overview.intel_total ?? 0) }}</strong>
        </div>
        <div class="sec-stat-card" :class="{ 'is-good': (overview.intel_daily_added ?? 0) > 0 }">
          <span class="sec-stat-label">{{ t('securityCenter.intelStatDaily') }}</span>
          <strong class="sec-stat-value" data-intel-daily-count>+{{ display(overview.intel_daily_added ?? 0) }}</strong>
        </div>
        <div class="sec-stat-card">
          <span class="sec-stat-label">{{ t('securityCenter.intelStatMonthly') }}</span>
          <strong class="sec-stat-value" data-intel-monthly-count>+{{ display(overview.intel_monthly_added ?? 0) }}</strong>
        </div>
      </div>

      <section class="connection-list">
        <div class="list-toolbar">
          <div>
            <strong>{{ t('securityCenter.sourcesListTitle') }}</strong>
            <span class="badge">{{ display(sources.length) }}</span>
          </div>
          <button type="button" data-add-security-source-inline :disabled="!!busy" @click="openSourceDialog()">
            {{ t('securityCenter.addSource') }}
          </button>
        </div>
        <div class="table-scroll">
          <table>
            <thead>
              <tr>
                <th>{{ t('securityCenter.colSourceName') }}</th>
                <th>{{ t('securityCenter.colSourceKind') }}</th>
                <th>{{ t('securityCenter.colSourceEndpoint') }}</th>
                <th>{{ t('securityCenter.colSourceStats') }}</th>
                <th>{{ t('securityCenter.colSourceSync') }}</th>
                <th>{{ t('securityCenter.colStatus') }}</th>
                <th class="actions-heading">{{ t('securityCenter.colActions') }}</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="src in sources" :key="src.id" :data-source-id="src.id">
                <td>
                  <strong>{{ displaySourceName(src) }}</strong>
                  <span v-if="src.builtin" class="badge" style="margin-left: 6px">{{ t('securityCenter.builtinBadge') }}</span>
                </td>
                <td>{{ sourceKindLabel(src.kind) }}</td>
                <td class="sec-url-cell">
                  <code v-if="src.url">{{ display(src.url) }}</code>
                  <span v-else class="muted">{{ t('securityCenter.inlineRulesCount', [String(src.item_count)]) }}</span>
                </td>
                <td>
                  <div class="sec-source-growth">
                    <strong>{{ display(src.item_count) }}</strong>
                    <small class="muted">
                      {{ t('securityCenter.sourceDailyMonthly', [String(src.daily_added ?? 0), String(src.monthly_added ?? 0)]) }}
                    </small>
                  </div>
                </td>
                <td>
                  <div v-if="src.last_sync_at">
                    <div>{{ display(formatDate(src.last_sync_at)) }}</div>
                    <small class="muted">{{ t('securityCenter.syncedItems', [String(src.item_count)]) }}</small>
                  </div>
                  <span v-else class="muted">{{ t('securityCenter.neverSynced') }}</span>
                  <div v-if="src.last_error" class="sec-sync-err" :title="src.last_error">{{ display(src.last_error) }}</div>
                </td>
                <td>
                  <span class="status-pill" :class="{ disabled: !src.enabled }">
                    <i></i>{{ src.enabled ? t('securityCenter.enabled') : t('securityCenter.disabled') }}
                  </span>
                </td>
                <td>
                  <div class="row-actions">
                    <button
                      type="button"
                      data-browse-source
                      @click="browseSourceIntel(src.id)"
                    >
                      {{ t('securityCenter.viewIntelBtn') }}
                    </button>
                    <button
                      type="button"
                      data-sync-source
                      :disabled="!!busy"
                      @click="handleSyncSource(src)"
                    >
                      {{ busy === `sync:${src.id}` ? t('securityCenter.syncing') : t('securityCenter.syncNow') }}
                    </button>
                    <button type="button" data-edit-source :disabled="!!busy" @click="openSourceDialog(src)">
                      {{ t('securityCenter.configureBtn') }}
                    </button>
                    <button type="button" :disabled="!!busy" @click="handleToggleSource(src)">
                      {{ src.enabled ? t('securityCenter.disableBtn') : t('securityCenter.enableBtn') }}
                    </button>
                    <button
                      v-if="!src.builtin"
                      type="button"
                      class="danger-text"
                      data-delete-source
                      :disabled="!!busy"
                      @click="handleDeleteSource(src)"
                    >
                      {{ t('securityCenter.deleteBtn') }}
                    </button>
                  </div>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
      </section>

      <!-- Browsable Vulnerability Intelligence Catalog -->
      <section ref="intelCatalogEl" class="connection-list sec-intel-catalog" data-intel-catalog>
        <div class="list-toolbar sec-toolbar">
          <div class="sec-toolbar-left">
            <strong>{{ t('securityCenter.intelCatalogTitle') }}</strong>
            <span class="badge">{{ display(intelTotal) }}</span>
            <small class="muted">
              {{ t('securityCenter.sourceDailyMonthly', [String(intelDailyAdded), String(intelMonthlyAdded)]) }}
            </small>
          </div>
          <div class="connection-filters sec-filters">
            <span class="polished-select">
              <select v-model="intelSourceFilter" data-intel-source-filter :aria-label="t('securityCenter.colSourceName')">
                <option value="all">{{ t('securityCenter.intelAllSources') }}</option>
                <option v-for="src in sources" :key="src.id" :value="src.id">{{ displaySourceName(src) }}</option>
              </select>
            </span>
            <span class="polished-select">
              <select v-model="intelWindowFilter" data-intel-window-filter :aria-label="t('securityCenter.intelWindowLabel')">
                <option value="all">{{ t('securityCenter.intelWindowAll') }}</option>
                <option value="daily">{{ t('securityCenter.intelWindowDaily') }}</option>
                <option value="monthly">{{ t('securityCenter.intelWindowMonthly') }}</option>
              </select>
            </span>
            <input
              v-model="intelQuery"
              class="search"
              data-intel-search
              :aria-label="t('securityCenter.intelSearchPlaceholder')"
              :placeholder="t('securityCenter.intelSearchPlaceholder')"
            />
          </div>
        </div>

        <div v-if="!intelLoading && intelItems.length === 0" class="empty-state">
          <p class="muted">{{ t('securityCenter.intelEmptyHint') }}</p>
        </div>
        <div v-else class="table-scroll">
          <table class="sec-intel-table">
            <thead>
              <tr>
                <th class="sec-intel-id-col">{{ t('securityCenter.colIntelID') }}</th>
                <th class="sec-intel-sev-col">{{ t('securityCenter.colSeverity') }}</th>
                <th class="sec-intel-title-col">{{ t('securityCenter.colIntelTitle') }}</th>
                <th class="sec-intel-product-col">{{ t('securityCenter.colIntelProduct') }}</th>
                <th class="sec-intel-date-col">{{ t('securityCenter.colIntelDate') }}</th>
                <th class="sec-intel-source-col">{{ t('securityCenter.colSourceName') }}</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="it in intelItems" :key="`${it.source_id}:${it.item_id}`" :data-intel-item="it.item_id">
                <td class="sec-intel-id-col">
                  <div class="sec-sev-cell">
                    <a
                      v-if="vulnExternalURL(it.item_id, it.cve_id ? [it.cve_id] : [])"
                      class="sec-intel-id-link"
                      :href="vulnExternalURL(it.item_id, it.cve_id ? [it.cve_id] : [])"
                      target="_blank"
                      rel="noopener noreferrer"
                    >
                      <code>{{ display(it.cve_id || it.item_id) }} ↗</code>
                    </a>
                    <code v-else>{{ display(it.cve_id || it.item_id) }}</code>
                    <span v-if="it.is_kev" class="sec-kev-badge">KEV</span>
                  </div>
                </td>
                <td class="sec-intel-sev-col">
                  <span class="sec-sev-badge" :class="`sev-${it.severity}`">{{ severityLabel(it.severity) }}</span>
                </td>
                <td class="sec-intel-title-col">
                  <button
                    type="button"
                    class="sec-vuln-trigger"
                    data-open-intel-detail
                    @click="openIntelDialog(it)"
                  >
                    <strong class="sec-vuln-title">{{ displayIntelTitle(it) }}</strong>
                    <span v-if="displayIntelNote(it)" class="sec-vuln-zh-note">{{ displayIntelNote(it) }}</span>
                  </button>
                </td>
                <td class="sec-intel-product-col">{{ display(it.product || '—') }}</td>
                <td class="sec-intel-date-col">{{ display(it.published_date || formatDate(it.first_seen_at)) }}</td>
                <td class="sec-intel-source-col">
                  <div class="sec-intel-source-cell">
                    <span class="badge">{{ displayIntelSourceName(it) }}</span>
                    <button type="button" class="inline-link" data-intel-detail-btn @click="openIntelDialog(it)">
                      {{ t('securityCenter.intelDetailBtn') }}
                    </button>
                  </div>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
        <Pagination
          :page="intelPage"
          :page-size="intelPageSize"
          :total="intelTotal"
          :loading="intelLoading"
          :label="t('securityCenter.intelCatalogTitle')"
          @change="onIntelPageChange"
        />
      </section>
    </template>

    <!-- TAB 3: Inspection Policies & Runs -->
    <template v-else-if="subTab === 'policies'">
      <section class="connection-list">
        <div class="list-toolbar">
          <div>
            <strong>{{ t('securityCenter.policiesListTitle') }}</strong>
            <span class="badge">{{ display(policies.length) }}</span>
          </div>
          <button type="button" data-add-security-policy-inline :disabled="!!busy" @click="openPolicyDialog()">
            {{ t('securityCenter.addPolicy') }}
          </button>
        </div>
        <div class="table-scroll">
          <table>
            <thead>
              <tr>
                <th>{{ t('securityCenter.colPolicyName') }}</th>
                <th>{{ t('securityCenter.colPolicyInterval') }}</th>
                <th>{{ t('securityCenter.colPolicyScope') }}</th>
                <th>{{ t('securityCenter.colPolicyNextRun') }}</th>
                <th>{{ t('securityCenter.colStatus') }}</th>
                <th class="actions-heading">{{ t('securityCenter.colActions') }}</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="p in policies" :key="p.id" :data-policy-id="p.id">
                <td>
                  <strong>{{ displayPolicyName(p.name, p.id) }}</strong>
                  <span v-if="p.ai_assist" class="badge sec-ai-tag" style="margin-left: 6px">{{ t('securityCenter.aiAutoBadge') }}</span>
                </td>
                <td>{{ formatInterval(p.interval_minutes) }}</td>
                <td>{{ policyScopeSummary(p) }}</td>
                <td>
                  <div v-if="p.enabled && p.next_run_at">{{ display(formatDate(p.next_run_at)) }}</div>
                  <span v-else class="muted">—</span>
                  <small v-if="p.last_run_at" class="muted" style="display: block">
                    {{ t('securityCenter.lastRunPrefix') }} {{ display(formatDate(p.last_run_at)) }}
                  </small>
                </td>
                <td>
                  <span class="status-pill" :class="{ disabled: !p.enabled }">
                    <i></i>{{ p.enabled ? t('securityCenter.enabled') : t('securityCenter.disabled') }}
                  </span>
                </td>
                <td>
                  <div class="row-actions">
                    <button
                      type="button"
                      data-run-policy
                      :disabled="!!busy || overview.running"
                      @click="triggerImmediateInspect(p.id)"
                    >
                      {{ t('securityCenter.runPolicyNow') }}
                    </button>
                    <button type="button" data-edit-policy :disabled="!!busy" @click="openPolicyDialog(p)">
                      {{ t('securityCenter.editBtn') }}
                    </button>
                    <button type="button" :disabled="!!busy" @click="handleTogglePolicy(p)">
                      {{ p.enabled ? t('securityCenter.disableBtn') : t('securityCenter.enableBtn') }}
                    </button>
                    <button
                      v-if="p.id !== 'default-policy'"
                      type="button"
                      class="danger-text"
                      data-delete-policy
                      :disabled="!!busy"
                      @click="handleDeletePolicy(p)"
                    >
                      {{ t('securityCenter.deleteBtn') }}
                    </button>
                  </div>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
      </section>

      <section class="connection-list" style="margin-top: 16px">
        <div class="list-toolbar">
          <div>
            <strong>{{ t('securityCenter.runsHistoryTitle') }}</strong>
            <span class="badge">{{ display(runs.length) }}</span>
          </div>
        </div>
        <div v-if="runs.length === 0" class="empty-state">
          <p class="muted">{{ t('securityCenter.noRunsYet') }}</p>
        </div>
        <div v-else class="table-scroll">
          <table>
            <thead>
              <tr>
                <th>{{ t('securityCenter.colRunTime') }}</th>
                <th>{{ t('securityCenter.colRunPolicy') }}</th>
                <th>{{ t('securityCenter.colRunTrigger') }}</th>
                <th>{{ t('securityCenter.colRunAssets') }}</th>
                <th>{{ t('securityCenter.colRunFindings') }}</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="r in runs" :key="r.id">
                <td>{{ display(formatDate(r.started_at)) }}</td>
                <td>{{ displayPolicyName(r.policy_name, r.policy_id) }}</td>
                <td>
                  <span class="badge">
                    {{ r.trigger_type === 'scheduled' ? t('securityCenter.triggerScheduled') : t('securityCenter.triggerManual') }}
                  </span>
                </td>
                <td>{{ display(r.asset_count) }}</td>
                <td>
                  <strong>{{ display(r.finding_count) }}</strong>
                  <small class="muted" style="margin-left: 6px">
                    ({{ t('securityCenter.sevCritical') }} {{ display(r.critical_count) }} / {{ t('securityCenter.sevHigh') }} {{ display(r.high_count) }} / KEV {{ display(r.kev_count) }})
                  </small>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
      </section>
    </template>

    <!-- TAB 4: Alert Notifications (Webhook + SMTP Email + History) -->
    <template v-else-if="subTab === 'notifications'">
      <form class="sec-notify-layout" @submit.prevent="submitNotifySettings">
        <section class="connection-list sec-notify-card">
          <div class="list-toolbar">
            <div>
              <strong>{{ t('securityCenter.notifyTriggersTitle') }}</strong>
            </div>
          </div>
          <div class="sec-notify-body">
            <div class="sec-trigger-checks">
              <label class="checkbox-label">
                <input v-model="notifyForm.triggers.on_new_critical_high" type="checkbox" data-trigger-crit-high />
                <span>{{ t('securityCenter.triggerCritHigh') }}</span>
              </label>
              <label class="checkbox-label">
                <input v-model="notifyForm.triggers.on_any_new_risk" type="checkbox" data-trigger-any-risk />
                <span>{{ t('securityCenter.triggerAnyRisk') }}</span>
              </label>
              <label class="checkbox-label">
                <input v-model="notifyForm.triggers.on_inspect_failed" type="checkbox" data-trigger-inspect-failed />
                <span>{{ t('securityCenter.triggerInspectFailed') }}</span>
              </label>
              <label class="checkbox-label">
                <input v-model="notifyForm.triggers.on_remediation_done" type="checkbox" data-trigger-remediation-done />
                <span>{{ t('securityCenter.triggerRemediationDone') }}</span>
              </label>
            </div>
            <label class="sec-dedup-select">
              {{ t('securityCenter.notifyDedupLabel') }}
              <span class="polished-select">
                <select v-model="notifyForm.triggers.dedup_mode" data-notify-dedup>
                  <option value="state_change">{{ t('securityCenter.dedupStateChange') }}</option>
                  <option value="every_run">{{ t('securityCenter.dedupEveryRun') }}</option>
                </select>
              </span>
            </label>
          </div>
        </section>

        <div class="sec-notify-channels-grid">
          <!-- Webhook Channel Card -->
          <section class="connection-list sec-notify-card">
            <div class="list-toolbar sec-channel-header">
              <label class="checkbox-label sec-channel-toggle">
                <input v-model="notifyForm.webhook.enabled" type="checkbox" data-webhook-enabled />
                <strong>{{ t('securityCenter.webhookCardTitle') }}</strong>
              </label>
              <button
                type="button"
                data-test-webhook
                :disabled="!!notifyBusy || !notifyForm.webhook.url.trim()"
                @click="handleTestNotify('webhook')"
              >
                {{ notifyBusy === 'test-webhook' ? t('securityCenter.testingBtn') : t('securityCenter.testWebhookBtn') }}
              </button>
            </div>
            <div class="sec-notify-body">
              <label>
                {{ t('securityCenter.webhookProviderLabel') }}
                <span class="polished-select">
                  <select v-model="notifyForm.webhook.provider" data-webhook-provider>
                    <option value="wecom">{{ t('securityCenter.providerWeCom') }}</option>
                    <option value="feishu">{{ t('securityCenter.providerFeishu') }}</option>
                    <option value="dingtalk">{{ t('securityCenter.providerDingTalk') }}</option>
                    <option value="slack">{{ t('securityCenter.providerSlack') }}</option>
                    <option value="custom">{{ t('securityCenter.providerCustom') }}</option>
                  </select>
                </span>
              </label>
              <label>
                {{ t('securityCenter.webhookURLLabel') }}
                <input
                  v-model="notifyForm.webhook.url"
                  type="url"
                  data-webhook-url
                  :placeholder="t('securityCenter.webhookURLPlaceholder')"
                />
              </label>
              <label>
                {{ t('securityCenter.webhookSecretLabel') }}
                <input
                  v-model="notifyForm.webhook.secret"
                  type="password"
                  autocomplete="new-password"
                  data-webhook-secret
                  :placeholder="
                    notifyHasWebhookSecret && !notifyForm.webhook.clear_secret
                      ? t('securityCenter.secretSavedPlaceholder')
                      : t('securityCenter.webhookSecretPlaceholder')
                  "
                />
              </label>
              <label v-if="notifyHasWebhookSecret" class="checkbox-label">
                <input v-model="notifyForm.webhook.clear_secret" type="checkbox" />
                <span>{{ t('securityCenter.clearSavedSecret') }}</span>
              </label>
              <p class="hint">{{ t('securityCenter.webhookHint') }}</p>
            </div>
          </section>

          <!-- SMTP Email Channel Card -->
          <section class="connection-list sec-notify-card">
            <div class="list-toolbar sec-channel-header">
              <label class="checkbox-label sec-channel-toggle">
                <input v-model="notifyForm.smtp.enabled" type="checkbox" data-smtp-enabled />
                <strong>{{ t('securityCenter.smtpCardTitle') }}</strong>
              </label>
              <button
                type="button"
                data-test-smtp
                :disabled="!!notifyBusy || !notifyForm.smtp.host.trim() || !notifyForm.smtp.from.trim() || !smtpToText.trim()"
                @click="handleTestNotify('smtp')"
              >
                {{ notifyBusy === 'test-smtp' ? t('securityCenter.testingBtn') : t('securityCenter.testSMTPBtn') }}
              </button>
            </div>
            <div class="sec-notify-body">
              <div class="form-grid">
                <label>
                  {{ t('securityCenter.smtpHostLabel') }}
                  <input
                    v-model="notifyForm.smtp.host"
                    data-smtp-host
                    placeholder="smtp.example.com"
                  />
                </label>
                <label>
                  {{ t('securityCenter.smtpTLSLabel') }}
                  <span class="polished-select">
                    <select v-model="notifyForm.smtp.tls_mode" data-smtp-tls @change="onSMTPTLSModeChange">
                      <option value="implicit_tls">{{ t('securityCenter.smtpTLSImplicit') }}</option>
                      <option value="starttls">{{ t('securityCenter.smtpTLSStartTLS') }}</option>
                      <option value="none">{{ t('securityCenter.smtpTLSNone') }}</option>
                    </select>
                  </span>
                </label>
              </div>
              <div class="form-grid">
                <label>
                  {{ t('securityCenter.smtpPortLabel') }}
                  <input
                    v-model.number="notifyForm.smtp.port"
                    type="number"
                    min="1"
                    max="65535"
                    data-smtp-port
                  />
                </label>
                <label>
                  {{ t('securityCenter.smtpUsernameLabel') }}
                  <input
                    v-model="notifyForm.smtp.username"
                    data-smtp-username
                    :placeholder="t('securityCenter.smtpUsernamePlaceholder')"
                  />
                </label>
              </div>
              <div class="form-grid">
                <label>
                  {{ t('securityCenter.smtpPasswordLabel') }}
                  <input
                    v-model="notifyForm.smtp.password"
                    type="password"
                    autocomplete="new-password"
                    data-smtp-password
                    :placeholder="
                      notifyHasSMTPPassword && !notifyForm.smtp.clear_password
                        ? t('securityCenter.secretSavedPlaceholder')
                        : t('securityCenter.smtpPasswordPlaceholder')
                    "
                  />
                </label>
                <label>
                  {{ t('securityCenter.smtpFromLabel') }}
                  <input
                    v-model="notifyForm.smtp.from"
                    data-smtp-from
                    placeholder="SSH Gateway <sec-alert@example.com>"
                  />
                </label>
              </div>
              <label v-if="notifyHasSMTPPassword" class="checkbox-label">
                <input v-model="notifyForm.smtp.clear_password" type="checkbox" />
                <span>{{ t('securityCenter.clearSavedPassword') }}</span>
              </label>
              <label>
                {{ t('securityCenter.smtpToLabel') }}
                <input
                  v-model="smtpToText"
                  data-smtp-to
                  :placeholder="t('securityCenter.smtpToPlaceholder')"
                />
              </label>
              <div class="form-grid">
                <label>
                  {{ t('securityCenter.smtpPrefixLabel') }}
                  <input
                    v-model="notifyForm.smtp.subject_prefix"
                    maxlength="96"
                    data-smtp-prefix
                  />
                </label>
                <label class="checkbox-label sec-smtp-skip-check">
                  <input v-model="notifyForm.smtp.insecure_skip_verify" type="checkbox" data-smtp-skip-verify />
                  <span>{{ t('securityCenter.smtpSkipVerifyLabel') }}</span>
                </label>
              </div>
            </div>
          </section>
        </div>

        <div class="sec-notify-actions">
          <button type="submit" class="primary" data-save-notifications :disabled="!!notifyBusy">
            {{ notifyBusy === 'save' ? t('securityCenter.savingBtn') : t('securityCenter.saveNotifyBtn') }}
          </button>
        </div>
      </form>

      <section class="connection-list" style="margin-top: 16px">
        <div class="list-toolbar">
          <div>
            <strong>{{ t('securityCenter.notifyHistoryTitle') }}</strong>
            <span class="badge">{{ display(notifyHistory.length) }}</span>
          </div>
        </div>
        <div v-if="notifyHistory.length === 0" class="empty-state">
          <p class="muted">{{ t('securityCenter.notifyHistoryEmpty') }}</p>
        </div>
        <div v-else class="table-scroll">
          <table class="sec-notify-history-table">
            <thead>
              <tr>
                <th>{{ t('securityCenter.colNotifyTime') }}</th>
                <th>{{ t('securityCenter.colNotifyChannel') }}</th>
                <th>{{ t('securityCenter.colNotifyEvent') }}</th>
                <th>{{ t('securityCenter.colStatus') }}</th>
                <th>{{ t('securityCenter.colNotifyDetail') }}</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="rec in notifyHistory" :key="rec.id" :data-notify-record="rec.channel">
                <td>{{ display(formatDate(rec.created_at)) }}</td>
                <td><span class="badge">{{ notifyChannelLabel(rec.channel) }}</span></td>
                <td>{{ notifyEventLabel(rec.event_type) }}</td>
                <td>
                  <span class="status-pill" :class="rec.status === 'sent' ? 'sec-st-fixed' : 'sec-st-failed'">
                    <i></i>{{ rec.status === 'sent' ? t('securityCenter.notifyStatusSent') : t('securityCenter.notifyStatusFailed') }}
                  </span>
                </td>
                <td>
                  <div class="sec-vuln-cell">
                    <strong>{{ displayNotifyTitle(rec) }}</strong>
                    <small v-if="rec.error" class="sec-sync-err">{{ display(rec.error) }}</small>
                    <small v-else-if="rec.summary" class="muted">{{ display(rec.summary) }}</small>
                  </div>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
      </section>
    </template>

    <!-- Finding Detail, AI Assessment & Human-Confirmed Auto-Remediation Dialog -->
    <dialog
      ref="detailDialog"
      class="sec-dialog sec-detail-dialog"
      :aria-label="t('securityCenter.detailDialogTitle')"
      @mousedown="onDialogPointerDown"
      @click="onDialogBackdropClick($event, closeFindingDialog)"
    >
      <div class="dialog-heading">
        <h2>{{ t('securityCenter.detailDialogTitle') }}</h2>
        <button type="button" class="close-button" :aria-label="t('feature.close')" @click="closeFindingDialog">×</button>
      </div>
      <div v-if="activeFinding" class="dialog-content sec-dialog-body">
        <div class="sec-detail-header">
          <div class="sec-sev-cell">
            <span class="sec-sev-badge" :class="`sev-${activeFinding.severity}`">{{ severityLabel(activeFinding.severity) }}</span>
            <span v-if="activeFinding.is_kev" class="sec-kev-badge">CISA KEV</span>
            <span class="status-pill" :class="`sec-st-${activeFinding.status}`">
              <i></i>{{ statusLabel(activeFinding.status) }}
            </span>
            <a
              v-if="vulnExternalURL(activeFinding.vuln_id, activeFinding.cve_ids)"
              class="inline-link"
              :href="vulnExternalURL(activeFinding.vuln_id, activeFinding.cve_ids)"
              target="_blank"
              rel="noopener noreferrer"
              data-detail-external-link
            >
              {{ t('securityCenter.openOfficialAdvisory') }} ↗
            </a>
          </div>
          <h3>{{ displayFindingTitle(activeFinding) }}</h3>
          <p v-if="displayFindingChineseNote(activeFinding)" class="sec-vuln-zh-note">{{ displayFindingChineseNote(activeFinding) }}</p>
          <p v-if="displayFindingOrigTitle(activeFinding)" class="muted sec-pre-line">
            <strong>{{ t('securityCenter.origSummaryPrefix') }}</strong>{{ displayFindingOrigTitle(activeFinding) }}
          </p>
          <p v-if="activeFinding.description" class="muted sec-pre-line">{{ displayFindingDesc(activeFinding) }}</p>
        </div>

        <div class="sec-kv-grid">
          <div>
            <span class="muted">{{ t('securityCenter.colAsset') }}</span>
            <strong>{{ displayAssetName(activeFinding) }} ({{ assetTypeLabel(activeFinding.asset_type) }})</strong>
          </div>
          <div>
            <span class="muted">{{ t('securityCenter.fieldVulnID') }}</span>
            <code>{{ display(activeFinding.vuln_id) }}</code>
          </div>
          <div v-if="activeFinding.package_name">
            <span class="muted">{{ t('securityCenter.fieldPackage') }}</span>
            <code>{{ display(activeFinding.package_name) }} ({{ display(activeFinding.installed_version) }} → {{ display(activeFinding.fixed_version || 'latest') }})</code>
          </div>
          <div v-if="activeFinding.evidence">
            <span class="muted">{{ t('securityCenter.fieldEvidence') }}</span>
            <code>{{ display(activeFinding.evidence) }}</code>
          </div>
          <div>
            <span class="muted">{{ t('securityCenter.fieldDiscoveredAt') }}</span>
            <span>{{ display(formatDate(activeFinding.first_seen_at)) }}</span>
          </div>
          <div>
            <span class="muted">{{ t('securityCenter.fieldFixedAt') }}</span>
            <span>{{ activeFinding.verified_at ? display(formatDate(activeFinding.verified_at)) : '—' }}</span>
          </div>
        </div>

        <!-- Optional AI Triage & Plan Section -->
        <div class="sec-ai-box">
          <div class="sec-ai-box-header">
            <strong>{{ t('securityCenter.aiSectionTitle') }}</strong>
            <div class="sec-ai-controls">
              <span v-if="aiModels.length > 1" class="polished-select">
                <select v-model="selectedAIModel" :aria-label="t('securityCenter.aiModelLabel')">
                  <option v-for="m in aiModels" :key="m.id" :value="m.id">{{ display(m.name) }}</option>
                </select>
              </span>
              <button
                type="button"
                data-ai-analyze
                :disabled="!!detailBusy"
                @click="runAITriage"
              >
                {{ detailBusy === 'ai-analyze' ? t('securityCenter.aiRunning') : t('securityCenter.aiAnalyzeBtn') }}
              </button>
              <button
                v-if="activeFinding.asset_type !== 'gateway'"
                type="button"
                data-ai-plan
                :disabled="!!detailBusy"
                @click="runAIPlanFix"
              >
                {{ detailBusy === 'ai-plan' ? t('securityCenter.aiRunning') : t('securityCenter.aiPlanBtn') }}
              </button>
            </div>
          </div>
          <p v-if="activeFinding.ai_assessment" class="sec-ai-result" data-ai-assessment-text>{{ display(activeFinding.ai_assessment) }}</p>
          <p v-else class="hint">{{ t('securityCenter.aiEmptyHint') }}</p>
        </div>

        <!-- Remediation Command & Explicit Confirmation -->
        <div class="sec-remediate-box">
          <strong>{{ t('securityCenter.fixPlanTitle') }}</strong>
          <p v-if="activeFinding.fix_explanation" class="hint">{{ display(activeFinding.fix_explanation) }}</p>

          <label v-if="activeFinding.fix_kind !== 'gateway_setting'">
            {{ t('securityCenter.fixCommandLabel') }}
            <textarea
              v-model="editFixCommand"
              rows="4"
              class="sec-cmd-editor"
              data-fix-command-input
              :placeholder="t('securityCenter.fixCommandPlaceholder')"
              :readonly="activeFinding.status === 'fixed'"
            ></textarea>
          </label>

          <label
            v-if="activeFinding.status !== 'fixed' && activeFinding.fix_kind !== 'gateway_setting'"
            class="checkbox-label sec-confirm-check"
          >
            <input v-model="confirmExecuteCheck" type="checkbox" data-confirm-remediate-check />
            <span>{{ t('securityCenter.confirmCheckText') }}</span>
          </label>
        </div>

        <!-- Execution & Re-verification Output -->
        <div v-if="activeFinding.last_exec_output" class="sec-exec-log-box">
          <strong>
            {{ t('securityCenter.execOutputTitle') }}
            <small v-if="activeFinding.verified_at" class="muted"> · {{ t('securityCenter.verifiedAt') }} {{ display(formatDate(activeFinding.verified_at)) }}</small>
          </strong>
          <pre data-remediate-output>{{ display(activeFinding.last_exec_output) }}</pre>
        </div>

        <p v-if="detailError" class="error" role="alert">{{ display(detailError) }}</p>
        <p v-if="detailNotice" class="notice" role="status">{{ display(detailNotice) }}</p>
      </div>
      <div class="dialog-footer">
        <button
          v-if="activeFinding && activeFinding.status !== 'fixed' && activeFinding.fix_kind !== 'gateway_setting'"
          type="button"
          class="primary"
          data-execute-confirmed-fix
          :disabled="!!detailBusy || !confirmExecuteCheck || !editFixCommand.trim()"
          @click="confirmAndExecuteFix"
        >
          {{ detailBusy === 'remediate' ? t('securityCenter.remediating') : t('securityCenter.executeFixAndVerifyBtn') }}
        </button>
        <button type="button" @click="closeFindingDialog">{{ t('feature.close') }}</button>
      </div>
    </dialog>

    <!-- Add / Configure Security Source Dialog -->
    <dialog
      ref="sourceDialog"
      class="sec-dialog"
      :aria-label="t('securityCenter.sourceDialogTitle')"
      @mousedown="onDialogPointerDown"
      @click="onDialogBackdropClick($event)"
    >
      <div class="dialog-heading">
        <h2>{{ sourceForm.id ? t('securityCenter.editSourceTitle') : t('securityCenter.sourceDialogTitle') }}</h2>
        <button type="button" class="close-button" :aria-label="t('feature.close')" @click="sourceDialog?.close()">×</button>
      </div>
      <form class="dialog-content sec-dialog-body" @submit.prevent="submitSourceForm">
        <label>
          {{ t('securityCenter.sourceNameLabel') }}
          <input
            v-model="sourceForm.name"
            required
            maxlength="120"
            :disabled="sourceForm.builtin"
            :placeholder="t('securityCenter.sourceNamePlaceholder')"
          />
        </label>
        <label v-if="!sourceForm.builtin">
          {{ t('securityCenter.sourceKindLabel') }}
          <span class="polished-select">
            <select v-model="sourceForm.kind">
              <option value="custom_json">{{ t('securityCenter.kindCustomJSON') }}</option>
              <option value="custom_url">{{ t('securityCenter.kindCustomURL') }}</option>
            </select>
          </span>
        </label>
        <label v-if="sourceForm.kind !== 'custom_json'">
          {{ t('securityCenter.sourceURLLabel') }}
          <input
            v-model="sourceForm.url"
            type="url"
            required
            placeholder="https://example.com/security-feed.json"
          />
        </label>
        <div v-else class="sec-rules-editor-wrap">
          <div class="sec-rules-header">
            <label for="sec-custom-rules-json">{{ t('securityCenter.sourceRulesLabel') }}</label>
            <button type="button" class="inline-link" @click="insertSampleRules">{{ t('securityCenter.insertSampleRules') }}</button>
          </div>
          <textarea
            id="sec-custom-rules-json"
            v-model="sourceForm.rulesText"
            rows="9"
            class="sec-cmd-editor"
            required
          ></textarea>
        </div>
        <label class="checkbox-label">
          <input v-model="sourceForm.enabled" type="checkbox" />
          <span>{{ t('securityCenter.sourceEnabledLabel') }}</span>
        </label>
        <p v-if="sourceError" class="error" role="alert">{{ display(sourceError) }}</p>
        <div class="dialog-footer" style="padding: 8px 0 0">
          <button type="submit" class="primary" data-save-security-source :disabled="sourceBusy">
            {{ t('securityCenter.saveBtn') }}
          </button>
          <button type="button" @click="sourceDialog?.close()">{{ t('confirm.cancel') }}</button>
        </div>
      </form>
    </dialog>

    <!-- Add / Edit Inspection Policy Dialog -->
    <dialog
      ref="policyDialog"
      class="sec-dialog"
      :aria-label="t('securityCenter.policyDialogTitle')"
      @mousedown="onDialogPointerDown"
      @click="onDialogBackdropClick($event)"
    >
      <div class="dialog-heading">
        <h2>{{ policyForm.id ? t('securityCenter.editPolicyTitle') : t('securityCenter.policyDialogTitle') }}</h2>
        <button type="button" class="close-button" :aria-label="t('feature.close')" @click="policyDialog?.close()">×</button>
      </div>
      <form class="dialog-content sec-dialog-body" @submit.prevent="submitPolicyForm">
        <div class="form-grid">
          <label>
            {{ t('securityCenter.policyNameLabel') }}
            <input
              v-model="policyForm.name"
              required
              maxlength="120"
              :placeholder="t('securityCenter.policyNamePlaceholder')"
            />
          </label>
          <label>
            {{ t('securityCenter.policyIntervalLabel') }}
            <span class="polished-select">
              <select v-model.number="policyForm.interval_minutes">
                <option :value="60">{{ formatInterval(60) }}</option>
                <option :value="360">{{ formatInterval(360) }}</option>
                <option :value="720">{{ formatInterval(720) }}</option>
                <option :value="1440">{{ formatInterval(1440) }}</option>
                <option :value="10080">{{ formatInterval(10080) }}</option>
              </select>
            </span>
          </label>
        </div>

        <label class="checkbox-label">
          <input v-model="policyForm.include_gateway" type="checkbox" />
          <span>{{ t('securityCenter.policyIncludeGateway') }}</span>
        </label>

        <div class="form-grid">
          <label>
            {{ t('securityCenter.policyTargetModeLabel') }}
            <span class="polished-select">
              <select v-model="policyForm.target_mode">
                <option value="all">{{ t('securityCenter.scopeAllTargets') }}</option>
                <option value="tags">{{ t('securityCenter.scopeTagTargets') }}</option>
                <option value="ids">{{ t('securityCenter.scopePickTargets') }}</option>
                <option value="none">{{ t('securityCenter.scopeNone') }}</option>
              </select>
            </span>
          </label>
          <label>
            {{ t('securityCenter.policyTunnelModeLabel') }}
            <span class="polished-select">
              <select v-model="policyForm.tunnel_mode">
                <option value="all">{{ t('securityCenter.scopeAllTunnels') }}</option>
                <option value="ids">{{ t('securityCenter.scopePickTunnels') }}</option>
                <option value="none">{{ t('securityCenter.scopeNone') }}</option>
              </select>
            </span>
          </label>
        </div>

        <div v-if="policyForm.target_mode === 'tags'" class="sec-picker-box">
          <span class="muted">{{ t('securityCenter.pickTagsHint') }}</span>
          <div v-if="availableTags.length" class="sec-chip-grid">
            <label v-for="tag in availableTags" :key="tag" class="checkbox-label">
              <input
                type="checkbox"
                :checked="policyForm.target_tags.includes(tag)"
                @change="toggleArrayItem(policyForm.target_tags, tag)"
              />
              <span>{{ display(tag) }}</span>
            </label>
          </div>
          <p v-else class="hint">{{ t('securityCenter.noTagsAvailable') }}</p>
        </div>

        <div v-if="policyForm.target_mode === 'ids'" class="sec-picker-box">
          <span class="muted">{{ t('securityCenter.pickTargetsHint') }}</span>
          <div class="sec-chip-grid">
            <label v-for="item in targets" :key="item.id" class="checkbox-label">
              <input
                type="checkbox"
                :checked="policyForm.target_ids.includes(item.id)"
                @change="toggleArrayItem(policyForm.target_ids, item.id)"
              />
              <span>{{ display(item.name) }}</span>
            </label>
          </div>
        </div>

        <div v-if="policyForm.tunnel_mode === 'ids'" class="sec-picker-box">
          <span class="muted">{{ t('securityCenter.pickTunnelsHint') }}</span>
          <div class="sec-chip-grid">
            <label v-for="tun in tunnels" :key="tun.id" class="checkbox-label">
              <input
                type="checkbox"
                :checked="policyForm.tunnel_ids.includes(tun.id)"
                @change="toggleArrayItem(policyForm.tunnel_ids, tun.id)"
              />
              <span>{{ display(tun.name) }}</span>
            </label>
          </div>

          <div class="sec-concurrency-row">
            <label class="sec-concurrency-field">
              <span>{{ t('securityCenter.scopeConcurrencyLabel') }}</span>
              <input
                v-model.number="scopeForm.concurrency"
                type="number"
                min="1"
                max="20"
                step="1"
                data-scope-concurrency
              />
            </label>
            <div class="sec-concurrency-presets" role="group" :aria-label="t('securityCenter.scopeConcurrencyLabel')">
              <button
                v-for="n in [1, 4, 8, 12]"
                :key="n"
                type="button"
                class="sec-cat-pill"
                :class="{ active: scopeForm.concurrency === n }"
                @click="scopeForm.concurrency = n"
              >
                {{ display(n) }}
              </button>
            </div>
            <span class="hint">{{ t('securityCenter.scopeConcurrencyHint') }}</span>
          </div>
        </div>

        <label class="checkbox-label">
          <input v-model="policyForm.ai_assist" type="checkbox" />
          <span>{{ t('securityCenter.policyAIAssistLabel') }}</span>
        </label>

        <label class="checkbox-label">
          <input v-model="policyForm.enabled" type="checkbox" />
          <span>{{ t('securityCenter.policyEnabledLabel') }}</span>
        </label>

        <p v-if="policyError" class="error" role="alert">{{ display(policyError) }}</p>
        <div class="dialog-footer" style="padding: 8px 0 0">
          <button type="submit" class="primary" data-save-security-policy :disabled="policyBusy">
            {{ t('securityCenter.saveBtn') }}
          </button>
          <button type="button" @click="policyDialog?.close()">{{ t('confirm.cancel') }}</button>
        </div>
      </form>
    </dialog>

    <!-- Configure Target & Vulnerability Inspection Scope Dialog -->
    <dialog
      ref="scopeDialog"
      class="sec-dialog sec-detail-dialog"
      data-scope-dialog
      :aria-label="t('securityCenter.scopeDialogTitle')"
      @mousedown="onDialogPointerDown"
      @click="onDialogBackdropClick($event)"
    >
      <div class="dialog-heading">
        <h2>{{ t('securityCenter.scopeDialogTitle') }}</h2>
        <button type="button" class="close-button" :aria-label="t('feature.close')" @click="scopeDialog?.close()">×</button>
      </div>
      <form class="dialog-content sec-dialog-body" @submit.prevent="submitScopeForm(false)">
        <p v-if="scopeHint" class="notice" role="status">{{ display(scopeHint) }}</p>

        <div class="sec-picker-box">
          <strong>{{ t('securityCenter.scopeSectionTargets') }}</strong>
          <label class="checkbox-label">
            <input v-model="scopeForm.include_gateway" type="checkbox" data-scope-include-gateway />
            <span>{{ t('securityCenter.policyIncludeGateway') }}</span>
          </label>
          <div class="form-grid">
            <label>
              {{ t('securityCenter.policyTargetModeLabel') }}
              <span class="polished-select">
                <select v-model="scopeForm.target_mode" data-scope-target-mode>
                  <option value="ids">{{ t('securityCenter.scopePickTargets') }}</option>
                  <option value="tags">{{ t('securityCenter.scopeTagTargets') }}</option>
                  <option value="all">{{ t('securityCenter.scopeAllTargets') }}</option>
                  <option value="none">{{ t('securityCenter.scopeNone') }}</option>
                </select>
              </span>
            </label>
            <label>
              {{ t('securityCenter.policyTunnelModeLabel') }}
              <span class="polished-select">
                <select v-model="scopeForm.tunnel_mode" data-scope-tunnel-mode>
                  <option value="none">{{ t('securityCenter.scopeNone') }}</option>
                  <option value="ids">{{ t('securityCenter.scopePickTunnels') }}</option>
                  <option value="all">{{ t('securityCenter.scopeAllTunnels') }}</option>
                </select>
              </span>
            </label>
          </div>

          <div v-if="scopeForm.target_mode === 'tags'" class="sec-chip-grid">
            <label v-for="tag in availableTags" :key="tag" class="checkbox-label">
              <input
                type="checkbox"
                :checked="scopeForm.target_tags.includes(tag)"
                @change="toggleArrayItem(scopeForm.target_tags, tag)"
              />
              <span>{{ display(tag) }}</span>
            </label>
            <span v-if="!availableTags.length" class="hint">{{ t('securityCenter.noTagsAvailable') }}</span>
          </div>

          <div v-if="scopeForm.target_mode === 'ids'" class="sec-chip-grid">
            <label v-for="item in targets" :key="item.id" class="checkbox-label">
              <input
                type="checkbox"
                :data-scope-target-id="item.id"
                :checked="scopeForm.target_ids.includes(item.id)"
                @change="toggleArrayItem(scopeForm.target_ids, item.id)"
              />
              <span>{{ display(item.name) }}</span>
            </label>
          </div>

          <div v-if="scopeForm.tunnel_mode === 'ids'" class="sec-chip-grid">
            <label v-for="tun in tunnels" :key="tun.id" class="checkbox-label">
              <input
                type="checkbox"
                :checked="scopeForm.tunnel_ids.includes(tun.id)"
                @change="toggleArrayItem(scopeForm.tunnel_ids, tun.id)"
              />
              <span>{{ display(tun.name) }}</span>
            </label>
          </div>

          <div class="sec-concurrency-row">
            <label class="sec-concurrency-field">
              <span>{{ t('securityCenter.scopeConcurrencyLabel') }}</span>
              <input
                v-model.number="scopeForm.concurrency"
                type="number"
                min="1"
                max="20"
                step="1"
                data-scope-concurrency
              />
            </label>
            <div class="sec-concurrency-presets" role="group" :aria-label="t('securityCenter.scopeConcurrencyLabel')">
              <button
                v-for="n in [1, 4, 8, 12]"
                :key="n"
                type="button"
                class="sec-cat-pill"
                :class="{ active: scopeForm.concurrency === n }"
                @click="scopeForm.concurrency = n"
              >
                {{ display(n) }}
              </button>
            </div>
            <span class="hint">{{ t('securityCenter.scopeConcurrencyHint') }}</span>
          </div>
        </div>

        <div class="sec-picker-box">
          <strong>{{ t('securityCenter.scopeSectionChecks') }}</strong>
          <div class="sec-trigger-checks">
            <label class="checkbox-label">
              <input v-model="scopeForm.check_scope.osv_packages" type="checkbox" data-check-osv />
              <span>{{ t('securityCenter.checkCatOSV') }}</span>
            </label>
            <label class="checkbox-label">
              <input v-model="scopeForm.check_scope.cisa_kev" type="checkbox" data-check-kev />
              <span>{{ t('securityCenter.checkCatKEV') }}</span>
            </label>
            <label class="checkbox-label">
              <input v-model="scopeForm.check_scope.distro_upgrades" type="checkbox" data-check-upgrades />
              <span>{{ t('securityCenter.checkCatUpgrades') }}</span>
            </label>
            <label class="checkbox-label">
              <input v-model="scopeForm.check_scope.host_baseline" type="checkbox" data-check-host-base />
              <span>{{ t('securityCenter.checkCatHostBase') }}</span>
            </label>
            <label class="checkbox-label">
              <input v-model="scopeForm.check_scope.gateway_baseline" type="checkbox" data-check-gw-base />
              <span>{{ t('securityCenter.checkCatGWBase') }}</span>
            </label>
            <label class="checkbox-label">
              <input v-model="scopeForm.check_scope.custom_rules" type="checkbox" data-check-custom />
              <span>{{ t('securityCenter.checkCatCustom') }}</span>
            </label>
          </div>

          <div class="form-grid">
            <label>
              {{ t('securityCenter.checkMinSevLabel') }}
              <span class="polished-select">
                <select v-model="scopeForm.check_scope.min_severity" data-check-min-severity>
                  <option value="low">{{ t('securityCenter.minSevLow') }}</option>
                  <option value="medium">{{ t('securityCenter.minSevMedium') }}</option>
                  <option value="high">{{ t('securityCenter.minSevHigh') }}</option>
                  <option value="critical">{{ t('securityCenter.minSevCritical') }}</option>
                </select>
              </span>
            </label>
            <label>
              {{ t('securityCenter.checkPkgScopeLabel') }}
              <span class="polished-select">
                <select v-model="scopeForm.check_scope.package_scope" data-check-pkg-scope>
                  <option value="priority">{{ t('securityCenter.pkgScopePriority') }}</option>
                  <option value="all">{{ t('securityCenter.pkgScopeAll') }}</option>
                  <option value="custom">{{ t('securityCenter.pkgScopeCustom') }}</option>
                </select>
              </span>
            </label>
          </div>

          <label v-if="scopeForm.check_scope.package_scope === 'custom'">
            {{ t('securityCenter.checkPkgNamesLabel') }}
            <input
              v-model="scopePackageNamesText"
              data-check-pkg-names
              placeholder="openssh-server, openssl, nginx, sudo"
            />
          </label>

          <label class="checkbox-label">
            <input v-model="scopeForm.check_scope.kev_only" type="checkbox" data-check-kev-only />
            <span>{{ t('securityCenter.checkKEVOnlyLabel') }}</span>
          </label>
        </div>

        <p v-if="scopeError" class="error" role="alert">{{ display(scopeError) }}</p>
        <div class="dialog-footer" style="padding: 8px 0 0">
          <button type="submit" data-save-scope :disabled="scopeBusy">
            {{ t('securityCenter.saveScopeBtn') }}
          </button>
          <button type="button" class="primary" data-save-and-inspect :disabled="scopeBusy" @click="submitScopeForm(true)">
            {{ t('securityCenter.saveAndInspectBtn') }}
          </button>
          <button type="button" @click="scopeDialog?.close()">{{ t('confirm.cancel') }}</button>
        </div>
      </form>
    </dialog>

    <!-- Vulnerability Intel Item Detail & AI Chinese Translation Dialog -->
    <dialog
      ref="intelDialog"
      class="sec-dialog sec-detail-dialog"
      data-intel-detail-dialog
      :aria-label="t('securityCenter.intelDetailTitle')"
      @mousedown="onDialogPointerDown"
      @click="onDialogBackdropClick($event)"
    >
      <div class="dialog-heading">
        <h2>{{ t('securityCenter.intelDetailTitle') }}</h2>
        <button type="button" class="close-button" :aria-label="t('feature.close')" @click="intelDialog?.close()">×</button>
      </div>
      <div v-if="activeIntel" class="dialog-content sec-dialog-body">
        <div class="sec-detail-header">
          <div class="sec-sev-cell">
            <span class="sec-sev-badge" :class="`sev-${activeIntel.severity}`">{{ severityLabel(activeIntel.severity) }}</span>
            <span v-if="activeIntel.is_kev" class="sec-kev-badge">CISA KEV</span>
            <span class="badge">{{ displayIntelSourceName(activeIntel) }}</span>
            <a
              v-if="vulnExternalURL(activeIntel.item_id, activeIntel.cve_id ? [activeIntel.cve_id] : [])"
              class="inline-link"
              :href="vulnExternalURL(activeIntel.item_id, activeIntel.cve_id ? [activeIntel.cve_id] : [])"
              target="_blank"
              rel="noopener noreferrer"
            >
              {{ t('securityCenter.openOfficialAdvisory') }} ↗
            </a>
          </div>
          <h3>{{ displayIntelTitle(activeIntel) }}</h3>
          <p v-if="displayIntelNote(activeIntel)" class="sec-vuln-zh-note">{{ displayIntelNote(activeIntel) }}</p>
        </div>

        <div class="sec-kv-grid">
          <div>
            <span class="muted">{{ t('securityCenter.colIntelID') }}</span>
            <code>{{ display(activeIntel.cve_id || activeIntel.item_id) }}</code>
          </div>
          <div>
            <span class="muted">{{ t('securityCenter.colIntelProduct') }}</span>
            <strong>{{ display(activeIntel.product || '—') }}</strong>
          </div>
          <div>
            <span class="muted">{{ t('securityCenter.colIntelDate') }}</span>
            <span>{{ display(activeIntel.published_date || formatDate(activeIntel.first_seen_at)) }}</span>
          </div>
          <div v-if="activeIntel.due_date">
            <span class="muted">{{ t('securityCenter.intelDueDateLabel') }}</span>
            <span>{{ display(activeIntel.due_date) }}</span>
          </div>
        </div>

        <div class="sec-ai-box">
          <div class="sec-ai-box-header">
            <strong>{{ t('securityCenter.intelAISectionTitle') }}</strong>
            <div class="sec-ai-controls">
              <button
                type="button"
                data-intel-ai-translate
                :disabled="intelAIBusy"
                @click="runIntelAITranslate(!!activeIntel.ai_assessment)"
              >
                {{ intelAIBusy ? t('securityCenter.aiRunning') : (activeIntel.ai_assessment ? t('securityCenter.intelAIReTranslateBtn') : t('securityCenter.intelAITranslateBtn')) }}
              </button>
            </div>
          </div>
          <p v-if="activeIntel.ai_assessment" class="sec-ai-result" data-intel-ai-text>{{ display(activeIntel.ai_assessment) }}</p>
          <p v-else class="hint">{{ t('securityCenter.intelAIEmptyHint') }}</p>
          <p v-if="intelAIError" class="error" role="alert">{{ display(intelAIError) }}</p>
        </div>

        <div v-if="activeIntel.description || activeIntel.remediation" class="sec-picker-box">
          <strong>{{ t('securityCenter.intelRawAdvisoryTitle') }}</strong>
          <p v-if="activeIntel.title" class="muted sec-pre-line">{{ display(activeIntel.title) }}</p>
          <p v-if="activeIntel.description" class="muted sec-pre-line">{{ display(activeIntel.description) }}</p>
          <p v-if="activeIntel.remediation" class="muted sec-pre-line"><strong>{{ t('securityCenter.intelRemediationPrefix') }}</strong>{{ display(activeIntel.remediation) }}</p>
        </div>
      </div>
      <div class="dialog-footer">
        <button type="button" @click="intelDialog?.close()">{{ t('feature.close') }}</button>
      </div>
    </dialog>

    <!-- Consolidated Global / Batch Remediation Plan & Confirmation Dialog -->
    <dialog
      ref="consolidatedDialog"
      class="sec-dialog sec-plan-dialog"
      data-consolidated-dialog
      :aria-label="t('securityCenter.planDialogTitle')"
      @mousedown="onDialogPointerDown"
      @click="onDialogBackdropClick($event)"
    >
      <div class="dialog-heading">
        <h2>{{ t('securityCenter.planDialogTitle') }}</h2>
        <button type="button" class="close-button" :aria-label="t('feature.close')" @click="consolidatedDialog?.close()">×</button>
      </div>
      <div v-if="consolidatedPlan" class="dialog-content sec-dialog-body">
        <div class="sec-plan-summary-strip" data-consolidated-summary>
          <div class="sec-plan-metric">
            <span class="muted">{{ t('securityCenter.planAssetsLabel') }}</span>
            <strong>{{ display(consolidatedPlan.total_assets) }}</strong>
          </div>
          <div class="sec-plan-metric">
            <span class="muted">{{ t('securityCenter.planPackagesLabel') }}</span>
            <strong>{{ display(consolidatedPlan.total_package_groups) }}</strong>
          </div>
          <div class="sec-plan-metric">
            <span class="muted">{{ t('securityCenter.planFindingsLabel') }}</span>
            <strong>{{ display(consolidatedPlan.total_findings) }}</strong>
          </div>
          <div class="sec-plan-metric">
            <span class="muted">{{ t('securityCenter.planMergedCmdsLabel') }}</span>
            <strong>{{ display(consolidatedPlan.merged_command_count) }}</strong>
          </div>
        </div>

        <p v-if="!consolidatedPlan.assets.length" class="muted">{{ t('securityCenter.planEmptyText') }}</p>

        <div v-for="asset in consolidatedPlan.assets" :key="asset.asset_key" class="sec-plan-asset-card" :data-plan-asset="asset.asset_id">
          <div class="sec-plan-asset-head">
            <div>
              <strong>{{ display(asset.asset_type === 'gateway' ? t('securityCenter.gatewaySelfAsset') : asset.asset_name) }}</strong>
              <span class="muted"> · {{ assetTypeLabel(asset.asset_type) }}<template v-if="asset.os_distro"> · {{ display(asset.os_distro) }}</template></span>
            </div>
            <span class="badge">
              {{ t('securityCenter.planAssetSummary', [String(asset.package_groups.length), String(asset.total_findings)]) }}
            </span>
          </div>

          <div v-if="asset.package_groups.length" class="sec-plan-pkg-list">
            <div v-for="pg in asset.package_groups" :key="pg.group_key" class="sec-plan-pkg-chip">
              <span class="sec-sev-badge" :class="`sev-${pg.highest_severity}`">{{ severityLabel(pg.highest_severity) }}</span>
              <strong>{{ display(pg.package_name) }}</strong>
              <span class="muted">{{ t('securityCenter.pkgVulnCount', [String(pg.finding_count)]) }}</span>
              <code v-if="pg.target_version">{{ display(pg.current_version || '?') }} → {{ display(pg.target_version) }}</code>
            </div>
          </div>

          <div v-if="asset.merged_pkg_command" class="sec-plan-cmd-box">
            <label>
              <span class="muted">{{ t('securityCenter.planMergedPkgCmdLabel') }}</span>
              <textarea
                v-model="consolidatedCmdOverrides[asset.asset_key]"
                class="sec-cmd-textarea"
                rows="2"
                data-consolidated-cmd
              ></textarea>
            </label>
          </div>

          <div v-if="asset.baseline_actions.length" class="sec-plan-baseline-list">
            <div v-for="ba in asset.baseline_actions" :key="ba.vuln_id + ba.title" class="sec-plan-baseline-item">
              <span class="sec-sev-badge" :class="`sev-${ba.severity}`">{{ severityLabel(ba.severity) }}</span>
              <span>{{ display(ba.title) }}</span>
              <code v-if="ba.fix_command">{{ display(ba.fix_command) }}</code>
              <span v-else class="muted">{{ t('securityCenter.planManualOnly') }}</span>
            </div>
          </div>
        </div>

        <label v-if="consolidatedTargetIDs.length > 0" class="checkbox-label sec-confirm-box">
          <input v-model="consolidatedConfirmed" type="checkbox" data-confirm-consolidated-checkbox />
          <span>{{ t('securityCenter.planConfirmCheckbox', [String(consolidatedTargetIDs.length)]) }}</span>
        </label>

        <p v-if="consolidatedError" class="error" role="alert">{{ display(consolidatedError) }}</p>

        <div v-if="consolidatedResult" class="sec-exec-log-box" data-consolidated-result>
          <strong>{{ t('securityCenter.consolidatedDoneNotice', [String(consolidatedResult.executed_commands), String(consolidatedResult.fixed_count), String(consolidatedResult.failed_count)]) }}</strong>
          <div v-for="ar in consolidatedResult.asset_results" :key="ar.asset_key" class="sec-plan-res-line">
            <strong>{{ display(ar.asset_name) }}：</strong>{{ display(ar.summary) }}
          </div>
        </div>
      </div>
      <div class="dialog-footer">
        <button
          v-if="consolidatedTargetIDs.length > 0"
          type="button"
          class="primary"
          data-execute-consolidated-fix
          :disabled="!consolidatedConfirmed || consolidatedBusy"
          @click="executeConsolidatedPlan"
        >
          {{ consolidatedBusy ? t('securityCenter.remediating') : t('securityCenter.planExecuteBtn', [String(consolidatedTargetIDs.length)]) }}
        </button>
        <button type="button" @click="consolidatedDialog?.close()">{{ t('feature.close') }}</button>
      </div>
    </dialog>
  </section>
</template>

<style scoped>
.security-workspace {
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.security-stats {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 8px;
}

.sec-stat-card {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 8px 13px;
  border-radius: 10px;
  border: 1px solid var(--border);
  background: var(--surface);
  min-height: 40px;
}

.sec-stat-label {
  font-size: 12px;
  color: var(--muted);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.sec-stat-value {
  font-size: 16px;
  font-weight: 700;
  font-variant-numeric: tabular-nums;
}

.sec-stat-card.is-critical .sec-stat-value {
  color: #dc2626;
}
.sec-stat-card.is-kev .sec-stat-value {
  color: #b91c1c;
}
.sec-stat-card.is-good .sec-stat-value {
  color: #16a34a;
}

.sec-stat-clickable {
  cursor: pointer;
  width: 100%;
  text-align: left;
}

.sec-stat-clickable:hover:not(:disabled) {
  border-color: var(--accent, #2563eb);
  background: var(--bg-hover, var(--surface));
}

.sec-stat-card.is-selected {
  border-color: var(--accent, #2563eb);
  box-shadow: 0 0 0 1px var(--accent, #2563eb);
}

.sec-stat-split-values {
  display: inline-flex;
  align-items: center;
  gap: 4px;
}

.sec-stat-inline-btn {
  padding: 2px 6px;
  min-height: 24px;
  border-radius: 6px;
  border: 1px solid transparent;
  background: transparent;
  font-size: 15px;
  font-weight: 700;
  font-variant-numeric: tabular-nums;
  color: inherit;
}

.sec-stat-card.is-critical .sec-stat-inline-btn {
  color: #dc2626;
}

.sec-stat-inline-btn:hover:not(:disabled),
.sec-stat-inline-btn.active {
  background: var(--accent-soft, rgba(37, 99, 235, 0.12));
  border-color: var(--accent, #2563eb);
}

.sec-asset-strip {
  border-bottom: 1px solid var(--border);
  background: var(--bg-subtle, rgba(148, 163, 184, 0.04));
}

.sec-asset-toggle-link {
  font-size: 12px !important;
  padding: 0 4px !important;
}

.sec-asset-summary-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(220px, 1fr));
  gap: 6px;
  padding: 8px 14px;
  max-height: 136px;
  overflow-y: auto;
}

.sec-asset-card {
  display: flex;
  flex-direction: column;
  gap: 4px;
  padding: 5px 8px;
  border-radius: 7px;
  border: 1px solid var(--border);
  background: var(--surface);
}

.sec-asset-card.is-selected {
  border-color: var(--accent, #2563eb);
  box-shadow: 0 0 0 1px var(--accent, #2563eb);
}

.sec-asset-card-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 6px;
  width: 100%;
  padding: 0 !important;
  min-height: 18px;
  font-size: 12px !important;
  border: 0;
  background: transparent;
  text-align: left;
  cursor: pointer;
}

.sec-asset-card-head:hover:not(:disabled) {
  background: transparent;
  border-color: transparent;
}

.sec-asset-name {
  font-size: 12.5px;
  line-height: 1.3;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  min-width: 0;
}

.sec-asset-total {
  flex-shrink: 0;
  padding: 0 6px;
  border-radius: 999px;
  background: var(--bg-muted, rgba(148, 163, 184, 0.2));
  font-size: 11px;
  font-weight: 700;
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
}

.sec-asset-total.is-danger {
  background: rgba(220, 38, 38, 0.15);
  color: #dc2626;
}

.sec-asset-card-cats {
  display: flex;
  flex-wrap: wrap;
  gap: 4px;
}

.sec-cat-pill {
  display: inline-flex;
  align-items: center;
  gap: 2px;
  padding: 1px 6px !important;
  min-height: 18px;
  border-radius: 999px;
  border: 1px solid var(--border);
  background: var(--bg-subtle, transparent);
  font-size: 11px !important;
  line-height: 1.25;
  white-space: nowrap;
  cursor: pointer;
}

.sec-asset-clean {
  font-size: 11px;
}

.sec-cat-pill.active,
.sec-cat-pill:hover:not(:disabled) {
  border-color: var(--accent, #2563eb);
  background: var(--accent-soft, rgba(37, 99, 235, 0.12));
  color: var(--accent-text, var(--accent, #2563eb));
}

.sec-cat-pill.is-crit strong {
  color: #dc2626;
}

.sec-cat-pill.is-high strong {
  color: #ea580c;
}

.sec-badge-danger {
  background: rgba(220, 38, 38, 0.15);
  color: #dc2626;
}

.sec-active-asset-chip {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  background: var(--accent-soft, rgba(37, 99, 235, 0.14));
  color: var(--accent-text, var(--accent, #2563eb));
}

.sec-chip-clear {
  padding: 0 3px;
  min-height: 16px;
  border: 0;
  background: transparent;
  color: inherit;
  cursor: pointer;
}

.sec-subtabs {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
}

.sec-subtabs button {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  padding: 6px 14px;
  border-radius: 8px;
  font-size: 13px;
  transition: none;
}

.sec-subtabs button.active,
.sec-subtabs button.active:hover:not(:disabled) {
  background: var(--accent-soft, rgba(37, 99, 235, 0.12));
  border-color: var(--accent, #2563eb);
  color: var(--accent-text, var(--accent, #2563eb));
  font-weight: 650;
  box-shadow: inset 0 -2px 0 var(--accent, #2563eb);
}

.sec-toolbar {
  flex-wrap: wrap;
  gap: 10px;
}

.sec-toolbar-left {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}

.sec-batch-btn {
  padding: 4px 10px;
  font-size: 12px;
}

.sec-filters {
  flex-wrap: wrap;
}

.sec-kev-toggle {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  margin: 0;
  font-size: 12px;
  white-space: nowrap;
  cursor: pointer;
}

.sec-kev-toggle input[type='checkbox'] {
  width: auto;
  margin: 0;
}

.sec-check-col {
  width: 36px;
  min-width: 36px;
  text-align: center;
}

.sec-sev-col {
  width: 108px;
  min-width: 96px;
  white-space: nowrap;
}

.sec-vuln-col {
  min-width: 320px;
}

.sec-asset-col {
  width: 185px;
  min-width: 150px;
}

.sec-status-col {
  width: 162px;
  min-width: 145px;
}

.sec-status-cell {
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  gap: 3px;
}

.sec-date-line {
  font-size: 11px;
  line-height: 1.3;
  white-space: nowrap;
}

.sec-date-fixed {
  color: #16a34a;
}

.sec-vuln-trigger {
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  gap: 3px;
  width: 100%;
  padding: 0;
  border: 0;
  background: transparent;
  text-align: left;
  color: inherit;
  cursor: pointer;
  font-weight: inherit;
}

.sec-vuln-trigger:hover:not(:disabled) {
  background: transparent;
  border-color: transparent;
}

.sec-vuln-trigger:hover .sec-vuln-title {
  color: var(--accent, #2563eb);
  text-decoration: underline;
}

.sec-vuln-ext-link {
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  gap: 3px;
  color: inherit;
  text-decoration: none;
}

.sec-vuln-ext-link:hover .sec-vuln-title {
  color: var(--accent, #2563eb);
  text-decoration: underline;
}

.sec-ext-arrow {
  font-size: 11px;
  color: var(--accent, #2563eb);
}

.sec-intel-id-link {
  color: inherit;
  text-decoration: none;
}

.sec-intel-id-link:hover code {
  color: var(--accent, #2563eb);
  text-decoration: underline;
}

.sec-actions-col {
  width: 215px;
  white-space: nowrap;
}

.sec-sev-cell {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  flex-wrap: nowrap;
}

.sec-sev-badge {
  display: inline-block;
  padding: 2px 8px;
  border-radius: 999px;
  font-size: 11px;
  font-weight: 700;
  white-space: nowrap;
}

.sec-sev-badge.sev-critical {
  background: rgba(220, 38, 38, 0.15);
  color: #dc2626;
}
.sec-sev-badge.sev-high {
  background: rgba(234, 88, 12, 0.15);
  color: #ea580c;
}
.sec-sev-badge.sev-medium {
  background: rgba(202, 138, 4, 0.15);
  color: #ca8a04;
}
.sec-sev-badge.sev-low {
  background: rgba(100, 116, 139, 0.16);
  color: var(--muted);
}

.sec-kev-badge {
  display: inline-block;
  padding: 2px 6px;
  border-radius: 4px;
  background: #dc2626;
  color: #fff;
  font-size: 10px;
  font-weight: 700;
  letter-spacing: 0.03em;
}

.sec-vuln-cell {
  display: flex;
  flex-direction: column;
  gap: 4px;
  max-width: 680px;
}

.sec-vuln-title {
  font-size: 13.5px;
  line-height: 1.4;
}

.sec-vuln-zh-note {
  margin: 0;
  font-size: 12.5px;
  line-height: 1.45;
  color: var(--text-secondary, var(--muted));
}

.sec-vuln-orig-en {
  font-size: 11.5px;
  line-height: 1.35;
  color: var(--muted);
  display: -webkit-box;
  -webkit-line-clamp: 2;
  -webkit-box-orient: vertical;
  overflow: hidden;
}

.sec-cat-tag {
  font-weight: 500;
}

.sec-vuln-meta {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 6px;
  font-size: 12px;
}

.sec-pkg-tag {
  color: var(--muted);
}

.sec-ai-tag {
  background: rgba(124, 58, 237, 0.14);
  color: #7c3aed;
}

.sec-asset-cell {
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.status-pill.sec-st-open i {
  background: #eab308;
}
.status-pill.sec-st-failed i {
  background: #dc2626;
}
.status-pill.sec-st-fixed i {
  background: #16a34a;
}
.status-pill.sec-st-ignored {
  opacity: 0.7;
}
.status-pill.sec-st-ignored i {
  background: #94a3b8;
}

.sec-url-cell {
  max-width: 300px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.sec-sync-err {
  color: #dc2626;
  font-size: 11px;
  max-width: 240px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.sec-dialog {
  width: min(680px, calc(100vw - 24px));
  max-width: 100%;
}

.sec-detail-dialog {
  width: min(760px, calc(100vw - 24px));
}

.sec-dialog-body {
  display: flex;
  flex-direction: column;
  gap: 12px;
  max-height: min(74vh, 680px);
  overflow-y: auto;
}

.sec-detail-header h3 {
  margin: 6px 0 4px;
  font-size: 16px;
}

.sec-pre-line {
  white-space: pre-line;
  margin: 0;
  font-size: 13px;
}

.sec-kv-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(220px, 1fr));
  gap: 8px 14px;
  padding: 10px 12px;
  border-radius: 8px;
  border: 1px solid var(--border);
  font-size: 12px;
}

.sec-kv-grid > div {
  display: flex;
  flex-direction: column;
  gap: 2px;
  word-break: break-word;
}

.sec-ai-box,
.sec-remediate-box,
.sec-exec-log-box {
  padding: 10px 12px;
  border-radius: 8px;
  border: 1px solid var(--border);
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.sec-ai-box-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  flex-wrap: wrap;
}

.sec-ai-controls {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
}

.sec-ai-result {
  margin: 0;
  font-size: 13px;
  white-space: pre-line;
  line-height: 1.5;
}

.sec-cmd-editor {
  width: 100%;
  font-family: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace;
  font-size: 12px;
  line-height: 1.45;
  resize: vertical;
}

.sec-confirm-check {
  font-weight: 600;
}

.sec-exec-log-box pre {
  margin: 0;
  padding: 8px 10px;
  border-radius: 6px;
  background: rgba(15, 23, 42, 0.06);
  font-size: 12px;
  white-space: pre-wrap;
  word-break: break-word;
  max-height: 200px;
  overflow-y: auto;
}

.sec-rules-editor-wrap {
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.sec-rules-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}

.sec-picker-box {
  padding: 8px 10px;
  border-radius: 8px;
  border: 1px solid var(--border);
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.sec-chip-grid {
  display: flex;
  flex-wrap: wrap;
  gap: 8px 14px;
  max-height: 140px;
  overflow-y: auto;
}

.sec-notify-layout {
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.sec-notify-channels-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 12px;
  align-items: start;
}

.sec-notify-card {
  margin: 0;
}

.sec-channel-header {
  flex-wrap: wrap;
  gap: 8px;
}

.sec-channel-toggle {
  margin: 0;
  cursor: pointer;
}

.sec-notify-body {
  padding: 12px 16px 16px;
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.sec-trigger-checks {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 8px 16px;
}

.sec-dedup-select {
  max-width: 480px;
}

.sec-smtp-skip-check {
  align-self: end;
  padding-bottom: 6px;
}

.sec-notify-actions {
  display: flex;
  justify-content: flex-end;
}

.sec-scope-alert {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
  padding: 12px 16px;
  border-radius: 10px;
  border: 1px solid rgba(217, 119, 6, 0.45);
  background: rgba(245, 158, 11, 0.1);
}

.sec-scope-alert-text {
  display: flex;
  flex-direction: column;
  gap: 2px;
  font-size: 13px;
}

.sec-status-strip {
  display: flex;
  flex-direction: column;
  gap: 6px;
  padding: 7px 12px;
  border-radius: 9px;
  border: 1px solid var(--border);
  background: var(--surface);
  font-size: 12px;
}

.sec-status-strip.is-running {
  border-color: var(--accent, #2563eb);
}

.sec-status-strip-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  min-height: 22px;
}

.sec-status-strip-main {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
  flex: 1;
  overflow: hidden;
}

.sec-status-nums {
  white-space: nowrap;
  font-variant-numeric: tabular-nums;
  font-weight: 500;
}

.sec-status-scope-text {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  min-width: 0;
}

.sec-status-strip-actions {
  display: flex;
  align-items: center;
  gap: 10px;
  flex-shrink: 0;
}

.sec-status-strip-actions .inline-link {
  padding: 0 !important;
  font-size: 12px !important;
}

.sec-scope-sep {
  opacity: 0.35;
  flex-shrink: 0;
}

.sec-progress-bar-track {
  width: 100%;
  height: 5px;
  border-radius: 999px;
  background: var(--bg-muted, rgba(148, 163, 184, 0.25));
  overflow: hidden;
}

.sec-progress-bar-fill {
  height: 100%;
  border-radius: 999px;
  background: var(--accent, #2563eb);
  transition: width 220ms ease;
}

.sec-progress-step {
  font-size: 12px;
}

.sec-progress-logs {
  margin: 0;
  padding: 8px 10px;
  border-radius: 6px;
  background: rgba(15, 23, 42, 0.05);
  font-size: 11.5px;
  line-height: 1.45;
  max-height: 140px;
  overflow-y: auto;
  white-space: pre-wrap;
  word-break: break-word;
}

.sec-intel-stats {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 8px;
}

.sec-source-growth {
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.sec-intel-catalog {
  margin-top: 14px;
}

.sec-intel-catalog .sec-intel-table {
  min-width: 1180px;
}

.sec-intel-id-col {
  width: 195px;
  white-space: nowrap;
}

.sec-intel-sev-col {
  width: 82px;
  white-space: nowrap;
}

.sec-intel-title-col {
  min-width: 360px;
}

.sec-intel-product-col {
  width: 145px;
}

.sec-intel-date-col {
  width: 180px;
  white-space: normal;
  overflow-wrap: break-word;
}

.sec-intel-source-col {
  width: 215px;
}

.sec-intel-source-cell {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
}

.sec-view-switch {
  display: inline-flex;
  align-items: center;
  border: 1px solid var(--border);
  border-radius: 7px;
  overflow: hidden;
  background: var(--bg-subtle, transparent);
}

.sec-view-switch button {
  padding: 3px 9px !important;
  min-height: 24px;
  font-size: 12px !important;
  border: 0 !important;
  border-radius: 0 !important;
  background: transparent;
  transition: none !important;
}

.sec-view-switch button.active,
.sec-view-switch button.active:hover:not(:disabled) {
  background: var(--accent, #2563eb);
  color: #fff;
}

.sec-plan-trigger-btn {
  padding: 3px 9px !important;
  min-height: 26px;
  font-size: 12px !important;
  border-color: var(--accent, #2563eb);
  color: var(--accent-text, var(--accent, #2563eb));
}

.sec-clear-findings-btn {
  padding: 3px 9px !important;
  min-height: 26px;
  font-size: 12px !important;
  color: var(--danger, #dc2626);
}

.sec-pkg-head-line {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
}

.sec-pkg-title-btn {
  width: auto !important;
}

.sec-pkg-count-badge {
  background: rgba(37, 99, 235, 0.12);
  color: var(--accent-text, var(--accent, #2563eb));
  font-weight: 600;
}

.sec-expand-cves-btn {
  padding: 0 2px !important;
  font-size: 12px !important;
}

.sec-pkg-subrow td {
  padding: 0 !important;
  background: var(--bg-subtle, rgba(148, 163, 184, 0.05));
}

.sec-pkg-sublist {
  display: flex;
  flex-direction: column;
  gap: 6px;
  padding: 8px 16px 10px 44px;
  border-top: 1px dashed var(--border);
}

.sec-pkg-subitem {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  font-size: 12.5px;
}

.sec-pkg-subitem-left {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
  min-width: 0;
}

.sec-subitem-title {
  width: auto !important;
  display: inline !important;
}

.sec-pkg-subitem-actions {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-shrink: 0;
}

.sec-pkg-subitem-actions .inline-link {
  padding: 0 !important;
  font-size: 12px !important;
}

.sec-plan-dialog {
  width: min(820px, 94vw);
}

.sec-plan-summary-strip {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 8px;
}

.sec-plan-metric {
  display: flex;
  flex-direction: column;
  gap: 2px;
  padding: 8px 10px;
  border-radius: 8px;
  border: 1px solid var(--border);
  background: var(--bg-subtle, rgba(148, 163, 184, 0.06));
  font-size: 12px;
}

.sec-plan-metric strong {
  font-size: 17px;
  font-variant-numeric: tabular-nums;
}

.sec-plan-asset-card {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 10px 12px;
  border-radius: 9px;
  border: 1px solid var(--border);
  background: var(--surface);
}

.sec-plan-asset-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  flex-wrap: wrap;
  font-size: 13px;
}

.sec-plan-pkg-list {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
}

.sec-plan-pkg-chip {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  padding: 3px 8px;
  border-radius: 7px;
  border: 1px solid var(--border);
  background: var(--bg-subtle, rgba(148, 163, 184, 0.06));
  font-size: 12px;
}

.sec-plan-cmd-box label {
  display: flex;
  flex-direction: column;
  gap: 4px;
  font-size: 12px;
}

.sec-plan-baseline-list {
  display: flex;
  flex-direction: column;
  gap: 5px;
}

.sec-plan-baseline-item {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
  font-size: 12px;
}

.sec-plan-res-line {
  margin-top: 4px;
  font-size: 12.5px;
}

.sec-concurrency-row {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
  padding-top: 4px;
}

.sec-concurrency-field {
  display: inline-flex !important;
  flex-direction: row !important;
  align-items: center;
  gap: 8px;
  font-size: 12.5px;
}

.sec-concurrency-field input {
  width: 72px;
}

.sec-concurrency-presets {
  display: inline-flex;
  align-items: center;
  gap: 4px;
}

@media (max-width: 960px) {
  .security-stats,
  .sec-intel-stats,
  .sec-plan-summary-strip {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
  .sec-notify-channels-grid,
  .sec-trigger-checks {
    grid-template-columns: 1fr;
  }
}

@media (max-width: 520px) {
  .security-stats,
  .sec-intel-stats {
    grid-template-columns: 1fr;
  }
}
</style>
