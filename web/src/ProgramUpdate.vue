<script setup lang="ts">
import { t, msg, display, formatDate } from './i18n'
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { api } from './api'
import {
  native,
  onDesktopEvent,
  type DesktopUpdateProbe,
  type DesktopUpdateProgress,
} from './desktop'

interface WebPackageInfo {
  available: boolean
  filename: string
  package_type?: string
  download_path: string
  download_url: string
  source_url?: string
  title?: string
  notes?: string
  size?: number
  sha256?: string
  modified_at?: string
  server_version: string
}

const props = defineProps<{ enabled?: boolean; inline?: boolean }>()

const currentVersion = ref('')
const dialog = ref<HTMLDialogElement>()
const updateUrl = ref('')
const defaultUrl = ref('')
const savedCustomUrl = ref('')
const probe = ref<DesktopUpdateProbe | null>(null)
const checking = ref(false)
const updating = ref(false)
const error = ref('')
const notice = ref('')
const copied = ref(false)
const progress = ref<DesktopUpdateProgress | null>(null)

let stopped = false
let copyTimer: ReturnType<typeof setTimeout> | undefined
let unsubscribeProgress: (() => void) | undefined

const message = (e: unknown) => (e instanceof Error ? e.message : String(e))

const effectiveUrl = computed(() => updateUrl.value.trim() || defaultUrl.value.trim())

const downloadHref = computed(() => probe.value?.url || effectiveUrl.value)

const downloadFilename = computed(() => {
  if (probe.value?.filename) return probe.value.filename
  try {
    const u = new URL(downloadHref.value)
    const base = u.pathname.split('/').pop()
    if (base) return base
  } catch { /* fallback */ }
  return 'ssh-gateway-windows-amd64.zip'
})

const canRestoreDefault = computed(
  () => !!defaultUrl.value && updateUrl.value.trim() !== defaultUrl.value.trim(),
)

const formattedSize = computed(() => {
  const bytes = probe.value?.size ?? 0
  if (!bytes) return ''
  if (bytes >= 1024 * 1024) return `${(bytes / (1024 * 1024)).toFixed(2)} MB`
  if (bytes >= 1024) return `${(bytes / 1024).toFixed(1)} KB`
  return `${bytes} B`
})

const progressPhaseText = computed(() => {
  switch (progress.value?.phase) {
    case 'downloading':
      return t('update.phaseDownloading')
    case 'verifying':
      return t('update.phaseVerifying')
    case 'extracting':
      return t('update.phaseExtracting')
    case 'installing':
      return t('update.phaseInstalling')
    case 'restarting':
      return t('update.phaseRestarting')
    default:
      return t('update.updating')
  }
})

const progressBytesText = computed(() => {
  const p = progress.value
  if (!p || p.phase !== 'downloading') return ''
  const dl = `${(p.downloaded / (1024 * 1024)).toFixed(2)} MB`
  if (p.total > 0) {
    return `${dl} / ${(p.total / (1024 * 1024)).toFixed(2)} MB (${p.percent}%)`
  }
  return dl
})

async function loadConfig() {
  error.value = ''
  notice.value = ''
  if (native) {
    try {
      const cfg = await native.GetUpdateConfig()
      if (stopped) return
      currentVersion.value = cfg.current_version || currentVersion.value
      defaultUrl.value = cfg.default_url || ''
      savedCustomUrl.value = cfg.custom_url || ''
      updateUrl.value = cfg.effective_url || ''
    } catch (e) {
      if (!stopped) error.value = message(e)
    }
    return
  }
  const fallback =
    typeof window !== 'undefined'
      ? `${window.location.origin}/downloads/ssh-gateway-windows-amd64.zip`
      : '/downloads/ssh-gateway-windows-amd64.zip'
  defaultUrl.value = fallback
  if (!updateUrl.value) updateUrl.value = fallback
}

async function checkNow() {
  if (!props.enabled || checking.value || updating.value) return
  checking.value = true
  error.value = ''
  notice.value = ''
  try {
    if (native) {
      const target = effectiveUrl.value
      if (!target) {
        error.value = msg('update.urlRequired')
        return
      }
      if (target !== defaultUrl.value && target !== savedCustomUrl.value) {
        const saved = await native.SaveUpdateURL(target)
        if (!stopped) {
          savedCustomUrl.value = saved.custom_url || ''
          defaultUrl.value = saved.default_url || defaultUrl.value
        }
      } else if (target === defaultUrl.value && savedCustomUrl.value) {
        const saved = await native.SaveUpdateURL('')
        if (!stopped) savedCustomUrl.value = saved.custom_url || ''
      }
      const result = await native.ProbeUpdate(target)
      if (stopped) return
      probe.value = result
      if (!result.available) {
        notice.value = msg('update.notAvailable')
      } else if (result.up_to_date) {
        notice.value = msg('update.alreadyUpToDate')
      } else {
        notice.value = msg('update.packageReady')
      }
    } else {
      const pkg = await api<WebPackageInfo>('/update/package')
      if (stopped) return
      const resolvedUrl = pkg.download_url || pkg.source_url || ''
      if (resolvedUrl) {
        const prevDefault = defaultUrl.value
        defaultUrl.value = resolvedUrl
        if (!updateUrl.value.trim() || updateUrl.value.trim() === prevDefault) {
          updateUrl.value = resolvedUrl
        }
      }
      probe.value = {
        url: pkg.download_url || effectiveUrl.value,
        filename: pkg.filename,
        title: pkg.title,
        notes: pkg.notes,
        package_type: pkg.package_type,
        available: pkg.available,
        up_to_date: false,
        size: pkg.size,
        sha256: pkg.sha256,
        modified_at: pkg.modified_at,
        server_version: pkg.server_version,
      }
      notice.value = pkg.available ? msg('update.packageReady') : msg('update.notAvailable')
    }
  } catch (e) {
    if (!stopped) error.value = message(e)
  } finally {
    if (!stopped) checking.value = false
  }
}

async function applyUpdate() {
  if (!native || updating.value) return
  const target = effectiveUrl.value
  if (!target) {
    error.value = msg('update.urlRequired')
    return
  }
  updating.value = true
  error.value = ''
  notice.value = ''
  progress.value = { phase: 'downloading', downloaded: 0, total: 0, percent: 0 }
  try {
    if (target !== defaultUrl.value && target !== savedCustomUrl.value) {
      const saved = await native.SaveUpdateURL(target)
      if (!stopped) savedCustomUrl.value = saved.custom_url || ''
    } else if (target === defaultUrl.value && savedCustomUrl.value) {
      const saved = await native.SaveUpdateURL('')
      if (!stopped) savedCustomUrl.value = saved.custom_url || ''
    }
    await native.ApplyManualUpdate(target)
    if (!stopped) {
      progress.value = { phase: 'restarting', downloaded: 0, total: 0, percent: 100 }
      notice.value = msg('update.restartingNotice')
    }
  } catch (e) {
    if (!stopped) {
      error.value = message(e)
      progress.value = null
    }
  } finally {
    if (!stopped) updating.value = false
  }
}

async function restoreDefault() {
  if (!defaultUrl.value) return
  updateUrl.value = defaultUrl.value
  if (native && savedCustomUrl.value) {
    try {
      const saved = await native.SaveUpdateURL('')
      if (!stopped) savedCustomUrl.value = saved.custom_url || ''
    } catch (e) {
      if (!stopped) error.value = message(e)
    }
  }
}

async function copyUrl() {
  const url = effectiveUrl.value
  if (!url) return
  try {
    if (navigator.clipboard?.writeText) {
      await navigator.clipboard.writeText(url)
    }
    copied.value = true
    clearTimeout(copyTimer)
    copyTimer = setTimeout(() => { copied.value = false }, 2000)
  } catch { /* ignore clipboard failure */ }
}

async function show() {
  if (!props.enabled) return
  probe.value = null
  progress.value = null
  error.value = ''
  notice.value = ''
  dialog.value?.showModal()
  await loadConfig()
  if (effectiveUrl.value) {
    await checkNow()
  }
}

function close() {
  if (updating.value) return
  dialog.value?.close()
}

defineExpose({ show })

onMounted(async () => {
  if (native) {
    unsubscribeProgress = onDesktopEvent('desktop:update-progress', event => {
      if (!stopped) progress.value = event as unknown as DesktopUpdateProgress
    })
  }
  try {
    const result = native ? await native.Info() : await api<{ version: string }>('/version')
    if (!stopped) currentVersion.value = result.version || currentVersion.value
  } catch { /* 版本请求失败不影响登录和连接。 */ }
})

onBeforeUnmount(() => {
  stopped = true
  clearTimeout(copyTimer)
  unsubscribeProgress?.()
})
</script>

<template>
  <section class="program-update" :aria-label="t('text.ec5658d4a5d2')">
    <div class="version-status" :class="{ 'sidebar-version': inline }">
      <button
        type="button"
        class="current-version"
        :disabled="!enabled"
        :aria-label="display(t('text.1b9e9d2bae45', [currentVersion || t('text.4d8c1c5b4283')]))"
        :title="display(enabled ? t('update.clickToOpen') : t('text.9ff53bd778b6'))"
        @click="show"
      >
        <template v-if="inline">
          <span class="version-label">{{ t('text.ec5658d4a5d2') }}</span>
          <span class="version-number" :title="currentVersion ? `v${currentVersion}` : ''">{{ display(currentVersion ? `v${currentVersion}` : t('text.4d8c1c5b4283')) }}</span>
        </template>
        <template v-else>{{ t('text.837bc9576721') }} {{ display(currentVersion || t('text.4d8c1c5b4283')) }}</template>
      </button>
    </div>

    <Teleport to="body">
    <dialog ref="dialog" class="small-dialog update-dialog" :aria-label="t('update.title')">
      <div class="dialog-heading">
        <h2>{{ t('update.title') }}</h2>
        <button type="button" class="close-button" :disabled="updating" :aria-label="t('text.341755549ed3')" @click="close">×</button>
      </div>
      <div class="dialog-content update-dialog-body">
        <div class="update-version-row">
          <span class="muted">{{ t('text.837bc9576721') }}</span>
          <code>{{ display(currentVersion ? `v${currentVersion}` : t('text.4d8c1c5b4283')) }}</code>
        </div>

        <label class="update-url-field">
          <span>{{ t('update.downloadUrlLabel') }}</span>
          <input
            v-model="updateUrl"
            type="url"
            :disabled="updating"
            :placeholder="t('update.downloadUrlPlaceholder')"
            autocomplete="off"
            spellcheck="false"
          />
        </label>

        <div class="update-url-actions">
          <button type="button" class="text-button" :disabled="!effectiveUrl" @click="copyUrl">
            {{ display(copied ? t('update.copiedUrl') : t('update.copyUrl')) }}
          </button>
          <button v-if="canRestoreDefault" type="button" class="text-button" :disabled="updating" @click="restoreDefault">
            {{ t('update.restoreDefaultUrl') }}
          </button>
        </div>

        <div v-if="probe" class="update-meta-card">
          <div class="update-meta-status">
            <span class="badge" :class="{ 'status-good': probe.available && !probe.up_to_date }">
              {{ display(probe.available ? (probe.up_to_date ? t('update.statusUpToDate') : t('update.statusAvailable')) : t('update.statusMissing')) }}
            </span>
            <strong v-if="probe.title" class="update-meta-title">{{ display(probe.title) }}</strong>
          </div>
          <dl v-if="probe.available" class="update-meta-list">
            <div v-if="probe.server_version">
              <dt>{{ t('update.onlineVersion') }}</dt>
              <dd><code>{{ display(`v${probe.server_version.replace(/^v/i, '')}`) }}</code></dd>
            </div>
            <div v-if="probe.filename">
              <dt>{{ t('update.fileName') }}</dt>
              <dd><code>{{ display(probe.filename) }}</code></dd>
            </div>
            <div v-if="formattedSize">
              <dt>{{ t('update.fileSize') }}</dt>
              <dd>{{ display(formattedSize) }}</dd>
            </div>
            <div v-if="probe.modified_at">
              <dt>{{ t('update.updatedAt') }}</dt>
              <dd>{{ display(formatDate(probe.modified_at)) }}</dd>
            </div>
            <div v-if="probe.sha256">
              <dt>SHA-256</dt>
              <dd><code class="sha-code" :title="probe.sha256">{{ display(probe.sha256.slice(0, 16)) }}…</code></dd>
            </div>
          </dl>
          <p v-if="probe.available && probe.notes" class="update-meta-notes">{{ display(probe.notes) }}</p>
        </div>

        <div v-if="progress" class="update-progress-box" role="status">
          <div class="update-progress-header">
            <span>{{ display(progressPhaseText) }}</span>
            <span v-if="progressBytesText" class="muted">{{ display(progressBytesText) }}</span>
          </div>
          <progress
            class="update-progress-bar"
            :value="progress.total > 0 || progress.phase !== 'downloading' ? progress.percent : undefined"
            max="100"
          />
        </div>

        <p v-if="error" class="error" role="alert">{{ display(error) }}</p>
        <p v-else-if="notice" class="hint" role="status">{{ display(notice) }}</p>
        <p class="hint">{{ display(native ? t('update.desktopHint') : t('update.webHint')) }}</p>
      </div>

      <div class="dialog-footer">
        <button type="button" :disabled="updating" @click="close">{{ t('feature.close') }}</button>
        <button type="button" :disabled="checking || updating || !effectiveUrl" @click="checkNow">
          {{ display(checking ? t('text.6b72c3d6855c') : t('update.checkNow')) }}
        </button>
        <button
          v-if="native"
          type="button"
          class="primary"
          :disabled="updating || checking || !effectiveUrl"
          @click="applyUpdate"
        >
          {{ display(updating ? t('update.updating') : t('update.installNow')) }}
        </button>
        <a
          v-else-if="downloadHref"
          class="button primary"
          :href="downloadHref"
          :download="downloadFilename"
          target="_blank"
          rel="noopener noreferrer"
        >{{ t('update.downloadPackage') }}</a>
      </div>
    </dialog>
    </Teleport>
  </section>
</template>

<style scoped>
.version-status {
  position: fixed;
  left: 16px;
  bottom: 12px;
  z-index: var(--z-status);
  display: flex;
  gap: 8px;
  flex-wrap: wrap;
  justify-content: flex-start;
  max-width: calc(100vw - 32px);
}

.version-status .current-version {
  font-size: 12px;
  padding: 5px 10px;
  border-radius: var(--radius-sm, 6px);
  background: var(--bg-surface);
  border: 1px solid var(--border-subtle);
  color: var(--text-secondary);
  box-shadow: var(--shadow-sm);
  cursor: pointer;
}

.version-status .current-version:disabled {
  opacity: 1;
  cursor: default;
}

.sidebar-version {
  position: static;
  margin-top: 14px;
  padding-top: 12px;
  border-top: 1px solid var(--border-subtle);
  max-width: 100%;
  flex-direction: column;
  align-items: flex-start;
  gap: 8px;
}

.sidebar-version .current-version {
  padding: 0;
  border: 0;
  border-radius: 0;
  background: transparent;
  box-shadow: none;
  color: inherit;
  font-size: 11px;
  text-align: left;
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  gap: 5px;
  width: 100%;
  min-width: 0;
}

.version-label {
  font-size: 11px;
  color: var(--text-muted);
  white-space: nowrap;
  flex-shrink: 0;
}

.version-number {
  display: block;
  max-width: 100%;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  padding: 2px 8px;
  border: 1px solid var(--border-default);
  border-radius: var(--radius-xs, 5px);
  background: var(--bg-subtle);
  color: var(--text-secondary);
  font-family: var(--font-mono);
  font-size: 11px;
  font-weight: 600;
  transition:
    border-color 140ms ease,
    background-color 140ms ease,
    color 140ms ease;
}

.current-version:hover .version-number {
  border-color: var(--accent-border);
  background: var(--accent-soft);
  color: var(--accent-text);
}

.update-dialog {
  width: min(520px, calc(100vw - 24px));
}

.update-dialog-body {
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.update-version-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  font-size: 13px;
}

.update-url-field {
  display: flex;
  flex-direction: column;
  gap: 6px;
  font-size: 13px;
}

.update-url-field input {
  width: 100%;
  font-family: var(--font-mono);
  font-size: 12px;
}

.update-url-actions {
  display: flex;
  flex-wrap: wrap;
  gap: 10px;
  margin-top: -4px;
}

.update-meta-card {
  padding: 10px 12px;
  border: 1px solid var(--border-default);
  border-radius: var(--radius-md, 8px);
  background: var(--bg-subtle);
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.update-meta-status {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
}

.update-meta-title {
  font-size: 13px;
  color: var(--text-primary);
}

.update-meta-notes {
  margin: 0;
  font-size: 12px;
  line-height: 1.5;
  color: var(--text-secondary);
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}

.update-meta-list {
  margin: 0;
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(140px, 1fr));
  gap: 8px 12px;
  font-size: 12px;
}

.update-meta-list dt {
  color: var(--text-muted);
  margin-bottom: 2px;
}

.update-meta-list dd {
  margin: 0;
  color: var(--text-primary);
  overflow-wrap: anywhere;
}

.sha-code {
  font-family: var(--font-mono);
  font-size: 11px;
}

.update-progress-box {
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.update-progress-header {
  display: flex;
  justify-content: space-between;
  gap: 8px;
  font-size: 12px;
}

.update-progress-bar {
  width: 100%;
  height: 8px;
}

.dialog-footer a.button {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  text-decoration: none;
  padding: 7px 14px;
  border-radius: var(--radius-sm, 6px);
  font-size: 13px;
  font-weight: 500;
}
</style>
