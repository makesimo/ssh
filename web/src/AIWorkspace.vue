<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { readQueryParam, writeQueryParams } from './url-query'
import { msg, t, display } from './i18n'
import {
  createUnifiedAISession,
  deleteUnifiedAISession,
  listAllAISessions,
  subscribeAISessionStatuses,
  type AIRunStatus,
  type AISession,
  type AISessionStatusEvent,
} from './ai-api'
import MachineAIPanel from './MachineAIPanel.vue'
import './machine.css'

const props = defineProps<{
  active: boolean
  canManage: boolean
  floating?: boolean
  mobile?: boolean
}>()

const emit = defineEmits<{
  systemChanged: []
  minimize: []
  openFullPage: []
  openDesktop: []
}>()

const FLOATING_SIZE_STORAGE_KEY = 'ssh-gateway:ai-floating-size'
const FLOATING_DEFAULT_WIDTH = 420
const FLOATING_DEFAULT_HEIGHT = 560
const FLOATING_MIN_WIDTH = 340
const FLOATING_MIN_HEIGHT = 360
const FLOATING_VIEWPORT_MARGIN = 24

function clampFloatingSize(width: number, height: number) {
  const vw = typeof window !== 'undefined' ? window.innerWidth : 1280
  const vh = typeof window !== 'undefined' ? window.innerHeight : 800
  const maxW = Math.max(FLOATING_MIN_WIDTH, vw - FLOATING_VIEWPORT_MARGIN)
  const maxH = Math.max(FLOATING_MIN_HEIGHT, vh - FLOATING_VIEWPORT_MARGIN)
  const minW = Math.min(FLOATING_MIN_WIDTH, maxW)
  const minH = Math.min(FLOATING_MIN_HEIGHT, maxH)
  return {
    width: Math.round(Math.max(minW, Math.min(maxW, width))),
    height: Math.round(Math.max(minH, Math.min(maxH, height))),
  }
}

function loadFloatingSize() {
  try {
    const raw = localStorage.getItem(FLOATING_SIZE_STORAGE_KEY)
    if (raw) {
      const parsed = JSON.parse(raw) as { width?: unknown; height?: unknown }
      const w = Number(parsed?.width)
      const h = Number(parsed?.height)
      if (Number.isFinite(w) && Number.isFinite(h) && w > 0 && h > 0) {
        return clampFloatingSize(w, h)
      }
    }
  } catch {}
  return clampFloatingSize(FLOATING_DEFAULT_WIDTH, FLOATING_DEFAULT_HEIGHT)
}

function saveFloatingSize(size: { width: number; height: number }) {
  try {
    localStorage.setItem(FLOATING_SIZE_STORAGE_KEY, JSON.stringify(size))
  } catch {}
}

const sessions = ref<AISession[]>([])
const activeSessionId = ref(readQueryParam('session'))
watch(activeSessionId, session => {
  if (!props.floating) writeQueryParams({ session })
})
const loadingList = ref(false)
const hasLoaded = ref(false)
const creating = ref(false)
const error = ref('')
const pageSidebarOpen = ref(true)
const floatingSidebarOpen = ref(false)
const mobileSidebarOpen = ref(false)
const floatingSize = ref(loadFloatingSize())
const resizing = ref(false)
let statusStreamAbort: AbortController | null = null

const sidebarOpen = computed({
  get: () => (props.floating ? floatingSidebarOpen.value : props.mobile ? mobileSidebarOpen.value : pageSidebarOpen.value),
  set: (next: boolean) => {
    if (props.floating) floatingSidebarOpen.value = next
    else if (props.mobile) mobileSidebarOpen.value = next
    else pageSidebarOpen.value = next
  },
})

const isOverlaySidebar = computed(() => (!!props.floating && floatingSize.value.width < 640) || !!props.mobile)

const shellStyle = computed(() => {
  if (!props.floating) return undefined
  return {
    width: `${floatingSize.value.width}px`,
    height: `${floatingSize.value.height}px`,
  }
})

type ResizeEdge = 'w' | 'n' | 'nw'
let stopResizeDrag: (() => void) | undefined

function startResize(edge: ResizeEdge, event: PointerEvent) {
  if (!props.floating || event.button !== 0) return
  event.preventDefault()
  const handle = event.currentTarget as HTMLElement
  try {
    handle.setPointerCapture?.(event.pointerId)
  } catch {}
  const startX = event.clientX
  const startY = event.clientY
  const startW = floatingSize.value.width
  const startH = floatingSize.value.height
  resizing.value = true

  const onMove = (next: PointerEvent) => {
    const dx = startX - next.clientX
    const dy = startY - next.clientY
    const nextW = edge === 'n' ? startW : startW + dx
    const nextH = edge === 'w' ? startH : startH + dy
    const clamped = clampFloatingSize(nextW, nextH)
    floatingSize.value = clamped
    saveFloatingSize(clamped)
  }

  const cleanup = () => {
    resizing.value = false
    window.removeEventListener('pointermove', onMove)
    window.removeEventListener('pointerup', cleanup)
    window.removeEventListener('pointercancel', cleanup)
    stopResizeDrag = undefined
  }

  stopResizeDrag?.()
  stopResizeDrag = cleanup
  window.addEventListener('pointermove', onMove)
  window.addEventListener('pointerup', cleanup, { once: true })
  window.addEventListener('pointercancel', cleanup, { once: true })
}

function onViewportResize() {
  floatingSize.value = clampFloatingSize(floatingSize.value.width, floatingSize.value.height)
}

const activeSession = computed(() => sessions.value.find(s => s.id === activeSessionId.value) || null)

function formatRelativeTime(iso: string): string {
  if (!iso) return ''
  const ts = new Date(iso).getTime()
  if (Number.isNaN(ts)) return ''
  const diff = Date.now() - ts
  const mins = Math.floor(diff / 60000)
  if (mins < 1) return t('ai.timeJustNow')
  if (mins < 60) return t('ai.timeMinutesAgo', [mins])
  const hrs = Math.floor(mins / 60)
  if (hrs < 24) return t('ai.timeHoursAgo', [hrs])
  const days = Math.floor(hrs / 24)
  if (days < 7) return t('ai.timeDaysAgo', [days])
  return iso.slice(5, 10)
}

async function loadSessions(selectFirstIfEmpty = false) {
  loadingList.value = true
  error.value = ''
  try {
    const res = await listAllAISessions({ scope: 'system' })
    sessions.value = res.items || []
    hasLoaded.value = true
    if (activeSessionId.value && !sessions.value.some(s => s.id === activeSessionId.value)) {
      activeSessionId.value = sessions.value[0]?.id || ''
    } else if (selectFirstIfEmpty && !activeSessionId.value && sessions.value.length > 0) {
      activeSessionId.value = sessions.value[0].id
    }
  } catch (e) {
    error.value = e instanceof Error ? e.message : msg('ai.loadFailed')
  } finally {
    loadingList.value = false
  }
}

async function createSystemSession() {
  if (creating.value || !props.canManage) return
  creating.value = true
  error.value = ''
  try {
    const created = await createUnifiedAISession({
      scope: 'system',
      title: t('ai.systemSessionTitle'),
      mode: 'readonly',
    })
    sessions.value = [created, ...sessions.value.filter(s => s.id !== created.id)]
    activeSessionId.value = created.id
    if (isOverlaySidebar.value) sidebarOpen.value = false
  } catch (e) {
    error.value = e instanceof Error ? e.message : msg('ai.saveFailed')
  } finally {
    creating.value = false
  }
}

function selectSession(id: string) {
  activeSessionId.value = id
  if (isOverlaySidebar.value) sidebarOpen.value = false
}

async function removeSession(event: MouseEvent, id: string) {
  event.stopPropagation()
  error.value = ''
  try {
    await deleteUnifiedAISession(id)
    const next = sessions.value.filter(s => s.id !== id)
    sessions.value = next
    if (activeSessionId.value === id) {
      activeSessionId.value = next[0]?.id || ''
    }
  } catch (e) {
    error.value = e instanceof Error ? e.message : msg('ai.saveFailed')
  }
}

function statusBadgeLabel(status?: AIRunStatus): string {
  switch (status) {
    case 'running': return t('ai.statusRunning')
    case 'waiting_approval': return t('ai.statusWaitingApproval')
    case 'error': return t('ai.statusError')
    default: return ''
  }
}

function handleSessionUpdated(updated: AISession) {
  const existing = sessions.value.find(s => s.id === updated.id)
  const merged: AISession = existing ? { ...existing, ...updated } : updated
  const rest = sessions.value.filter(s => s.id !== merged.id)
  sessions.value = [merged, ...rest].sort((a, b) => (b.updated_at || '').localeCompare(a.updated_at || ''))
}

function handleStatusEvent(ev: AISessionStatusEvent) {
  if (ev.scope !== 'system') return
  const existing = sessions.value.find(s => s.id === ev.session_id)
  if (!existing) {
    if (props.active) void loadSessions(false)
    return
  }
  sessions.value = sessions.value.map(s => (
    s.id === ev.session_id
      ? {
          ...s,
          run_status: ev.run_status,
          active_run_id: ev.active_run_id || '',
          last_error: ev.last_error || '',
          updated_at: ev.updated_at || s.updated_at,
        }
      : s
  ))
}

function onVisibilityChange() {
  if (document.visibilityState === 'visible' && props.active) {
    void loadSessions(false)
  }
}

watch(() => props.active, (isActive) => {
  if (isActive && !hasLoaded.value) void loadSessions(true)
})

onMounted(() => {
  window.addEventListener('resize', onViewportResize)
  document.addEventListener('visibilitychange', onVisibilityChange)
  const controller = new AbortController()
  statusStreamAbort = controller
  void subscribeAISessionStatuses(handleStatusEvent, controller.signal)
  if (props.active && !hasLoaded.value) void loadSessions(true)
})

onBeforeUnmount(() => {
  stopResizeDrag?.()
  statusStreamAbort?.abort()
  statusStreamAbort = null
  window.removeEventListener('resize', onViewportResize)
  document.removeEventListener('visibilitychange', onVisibilityChange)
})

defineExpose({ refresh: () => loadSessions() })
</script>

<template>
  <section
    v-show="active"
    class="ai-workspace-shell"
    :class="{
      'is-floating': floating,
      'is-mobile': mobile && !floating,
      'is-resizing': resizing,
      'has-overlay-sidebar': isOverlaySidebar,
    }"
    :style="shellStyle"
    :aria-label="t('ai.nav')"
  >
    <template v-if="floating">
      <div
        class="ai-resize-handle ai-resize-handle-n"
        :title="t('ai.floatingResize')"
        aria-hidden="true"
        @pointerdown="startResize('n', $event)"
      />
      <div
        class="ai-resize-handle ai-resize-handle-w"
        :title="t('ai.floatingResize')"
        aria-hidden="true"
        @pointerdown="startResize('w', $event)"
      />
      <div
        class="ai-resize-handle ai-resize-handle-nw"
        :title="t('ai.floatingResize')"
        aria-hidden="true"
        @pointerdown="startResize('nw', $event)"
      />
    </template>

    <div
      v-if="sidebarOpen && isOverlaySidebar"
      class="ai-sidebar-backdrop"
      :class="{ 'mobile-subdrawer-backdrop': mobile && !floating }"
      aria-hidden="true"
      @click="sidebarOpen = false"
    />

    <aside
      v-if="sidebarOpen"
      class="ai-workspace-sidebar"
      :class="{ 'is-overlay': isOverlaySidebar, 'mobile-subdrawer': mobile && !floating }"
    >
      <div v-if="mobile && !floating" class="ai-mobile-drawer-head">
        <strong>{{ t('ai.nav') }}</strong>
        <button
          type="button"
          class="ai-head-icon-btn"
          :aria-label="t('ai.hideSessionList')"
          @click="sidebarOpen = false"
        >×</button>
      </div>
      <div class="ai-workspace-controls">
        <button
          v-if="canManage"
          type="button"
          class="primary ai-new-system-btn"
          :disabled="creating"
          @click="createSystemSession"
        >＋ {{ t('ai.newSystemSession') }}</button>
      </div>

      <p v-if="error" class="error ai-workspace-err" role="alert">{{ display(error) }}</p>

      <div class="ai-session-list">
        <div v-if="loadingList && !sessions.length" class="ai-list-empty">{{ t('ai.loadingSessions') }}</div>
        <div v-else-if="!sessions.length" class="ai-list-empty">{{ t('ai.noSessionsYet') }}</div>
        <div
          v-for="item in sessions"
          v-else
          :key="item.id"
          role="button"
          tabindex="0"
          class="ai-session-card"
          :class="{ active: item.id === activeSessionId }"
          @click="selectSession(item.id)"
          @keydown.enter="selectSession(item.id)"
        >
          <div class="ai-session-card-head">
            <span class="ai-session-card-title-wrap">
              <span
                v-if="item.run_status && item.run_status !== 'idle'"
                class="ai-status-dot"
                :class="item.run_status"
                :title="statusBadgeLabel(item.run_status)"
              />
              <span class="ai-session-card-title" :title="display(item.title)">{{ display(item.title) }}</span>
            </span>
            <button
              type="button"
              class="ai-session-delete-btn"
              :title="t('ai.deleteSession')"
              :aria-label="t('ai.deleteSession')"
              @click="removeSession($event, item.id)"
            >×</button>
          </div>
          <div class="ai-session-card-meta">
            <span class="ai-session-card-badges">
              <span
                v-if="item.run_status && item.run_status !== 'idle'"
                class="ai-run-status-pill"
                :class="item.run_status"
              >{{ display(statusBadgeLabel(item.run_status)) }}</span>
            </span>
            <span class="ai-session-time">{{ display(formatRelativeTime(item.updated_at)) }}</span>
          </div>
        </div>
      </div>
    </aside>

    <div class="ai-workspace-main">
      <div class="ai-workspace-head">
        <div class="ai-workspace-head-left">
          <button
            type="button"
            class="ai-toggle-list-btn"
            :aria-expanded="sidebarOpen"
            :title="t(sidebarOpen ? 'ai.hideSessionList' : 'ai.showSessionList')"
            @click="sidebarOpen = !sidebarOpen"
          >{{ sidebarOpen ? '◧' : '☰' }}</button>
          <template v-if="activeSession">
            <strong class="ai-workspace-title">{{ display(activeSession.title) }}</strong>
            <span v-if="!mobile" class="ai-scope-badge system">{{ t('ai.scopeSystem') }}</span>
            <span
              v-if="activeSession.run_status && activeSession.run_status !== 'idle'"
              class="ai-run-status-pill"
              :class="activeSession.run_status"
            >{{ display(statusBadgeLabel(activeSession.run_status)) }}</span>
          </template>
          <strong v-else class="ai-workspace-title">{{ t('ai.nav') }}</strong>
        </div>
        <div v-if="floating" class="ai-workspace-head-actions">
          <button
            type="button"
            class="ai-head-icon-btn ai-floating-fullpage-btn"
            :title="t('ai.floatingFullPage')"
            :aria-label="t('ai.floatingFullPage')"
            @click="emit('openFullPage')"
          >
            <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M15 3h6v6"/><path d="M10 14 21 3"/><path d="M18 13v6a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h6"/></svg>
          </button>
          <button
            type="button"
            class="ai-head-icon-btn ai-floating-minimize-btn"
            :title="t('ai.floatingMinimize')"
            :aria-label="t('ai.floatingMinimize')"
            @click="emit('minimize')"
          >
            <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" aria-hidden="true"><path d="M5 12h14"/></svg>
          </button>
        </div>
        <div v-else-if="mobile" class="ai-workspace-head-actions">
          <button
            v-if="canManage"
            type="button"
            class="ai-head-icon-btn ai-mobile-new-btn"
            :disabled="creating"
            :title="t('ai.newSystemSession')"
            :aria-label="t('ai.newSystemSession')"
            @click="createSystemSession"
          >＋</button>
        </div>
      </div>

      <div v-if="activeSession" class="ai-workspace-pane">
        <MachineAIPanel
          scope="system"
          :external-session-id="activeSession.id"
          :active="active"
          :can-manage="canManage"
          @session-updated="handleSessionUpdated"
          @system-changed="emit('systemChanged')"
        />
      </div>
      <div v-else-if="!hasLoaded" class="ai-workspace-empty" aria-busy="true">
        <div class="table-skeleton"><div class="skeleton-row"></div><div class="skeleton-row"></div></div>
      </div>
      <div v-else class="ai-workspace-empty">
        <h2>{{ t('ai.emptyWorkspaceTitle') }}</h2>
        <p class="muted">{{ t('ai.systemWelcomeSub') }}</p>
        <div v-if="canManage" class="ai-workspace-empty-actions">
          <button type="button" class="primary" :disabled="creating" @click="createSystemSession">{{ t('ai.newSystemSession') }}</button>
        </div>
      </div>
    </div>
  </section>
</template>

<style scoped>
.ai-workspace-shell {
  position: relative;
  display: flex;
  flex: 1;
  min-height: 0;
  height: 100%;
  border: 1px solid var(--border-subtle);
  border-radius: var(--radius-md);
  background: var(--bg-surface);
  overflow: hidden;
  box-shadow: var(--shadow-xs);
}
.ai-workspace-shell.is-floating {
  position: fixed;
  right: 20px;
  bottom: 20px;
  z-index: 50;
  flex: none;
  max-width: calc(100vw - 24px);
  max-height: calc(100vh - 24px);
  border: 1px solid var(--border-strong);
  border-radius: var(--radius-lg, 12px);
  box-shadow: 0 18px 48px rgba(15, 23, 42, 0.22), 0 4px 12px rgba(15, 23, 42, 0.08);
}
.ai-workspace-shell.is-resizing {
  user-select: none;
}
.ai-resize-handle {
  position: absolute;
  z-index: 12;
  touch-action: none;
}
.ai-resize-handle-n {
  top: 0;
  left: 14px;
  right: 0;
  height: 6px;
  cursor: ns-resize;
}
.ai-resize-handle-w {
  top: 14px;
  left: 0;
  bottom: 0;
  width: 6px;
  cursor: ew-resize;
}
.ai-resize-handle-nw {
  top: 0;
  left: 0;
  width: 14px;
  height: 14px;
  cursor: nwse-resize;
}
.ai-resize-handle-nw::after {
  content: '';
  position: absolute;
  top: 4px;
  left: 4px;
  width: 7px;
  height: 7px;
  border-top: 2px solid var(--border-strong);
  border-left: 2px solid var(--border-strong);
  border-top-left-radius: 2px;
  opacity: 0.45;
  transition: opacity var(--duration-fast) var(--ease), border-color var(--duration-fast) var(--ease);
}
.ai-resize-handle-nw:hover::after,
.ai-workspace-shell.is-resizing .ai-resize-handle-nw::after {
  opacity: 1;
  border-color: var(--accent);
}
.ai-sidebar-backdrop {
  position: absolute;
  inset: 0;
  z-index: 6;
  background: rgba(15, 23, 42, 0.24);
}
.ai-workspace-sidebar {
  width: 268px;
  flex-shrink: 0;
  display: flex;
  flex-direction: column;
  border-right: 1px solid var(--border-subtle);
  background: var(--bg-subtle);
}
.ai-workspace-shell.is-floating .ai-workspace-sidebar {
  width: 224px;
}
.ai-workspace-sidebar.is-overlay {
  position: absolute;
  top: 0;
  left: 0;
  bottom: 0;
  z-index: 8;
  width: min(244px, 78%);
  box-shadow: 8px 0 24px rgba(15, 23, 42, 0.16);
}
.ai-workspace-controls {
  padding: 12px;
  border-bottom: 1px solid var(--border-subtle);
}
.ai-new-system-btn {
  width: 100%;
  height: 34px;
  padding: 0 12px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  font-size: 13px;
}
.ai-workspace-err {
  margin: 8px 12px 0;
  font-size: 12px;
}
.ai-session-list {
  flex: 1;
  overflow-y: auto;
  padding: 8px;
  display: flex;
  flex-direction: column;
  gap: 4px;
}
.ai-list-empty {
  padding: 28px 12px;
  text-align: center;
  font-size: 12px;
  color: var(--text-muted);
}
.ai-session-card {
  padding: 9px 10px;
  border-radius: var(--radius-sm);
  border: 1px solid transparent;
  cursor: pointer;
  transition: background var(--duration-fast) var(--ease), border-color var(--duration-fast) var(--ease);
}
.ai-session-card:hover {
  background: var(--bg-hover);
  border-color: var(--border-subtle);
}
.ai-session-card.active {
  background: var(--bg-selected);
  border-color: var(--accent-border);
}
.ai-session-card-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 6px;
}
.ai-session-card-title-wrap {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
}
.ai-status-dot {
  width: 7px;
  height: 7px;
  border-radius: 50%;
  flex-shrink: 0;
}
.ai-status-dot.running {
  background: var(--accent);
}
.ai-status-dot.waiting_approval {
  background: #d97706;
}
.ai-status-dot.error {
  background: var(--danger-text);
}
.ai-session-card-badges {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  min-width: 0;
}
.ai-run-status-pill {
  padding: 1px 6px;
  border-radius: 999px;
  font-size: 10.5px;
  font-weight: 600;
  flex-shrink: 0;
}
.ai-run-status-pill.running {
  background: var(--accent-soft);
  color: var(--accent-text);
}
.ai-run-status-pill.waiting_approval {
  background: rgba(217, 119, 6, 0.16);
  color: #b45309;
}
:global([data-theme='dark']) .ai-run-status-pill.waiting_approval {
  color: #fbbf24;
}
.ai-run-status-pill.error {
  background: var(--danger-bg);
  color: var(--danger-text);
}
.ai-session-card-title {
  font-size: 13px;
  font-weight: 600;
  color: var(--text-primary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.ai-session-delete-btn {
  width: 22px;
  height: 22px;
  padding: 0;
  border: none;
  background: transparent;
  color: var(--text-muted);
  opacity: 0;
  border-radius: var(--radius-xs);
  flex-shrink: 0;
}
.ai-session-card:hover .ai-session-delete-btn,
.ai-session-card.active .ai-session-delete-btn,
.ai-session-delete-btn:focus-visible {
  opacity: 1;
}
.ai-session-delete-btn:hover {
  background: var(--danger-bg);
  color: var(--danger-text);
}
.ai-session-card-meta {
  margin-top: 6px;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 6px;
  font-size: 11px;
  color: var(--text-muted);
}
.ai-scope-badge {
  display: inline-flex;
  align-items: center;
  max-width: 170px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  padding: 1px 7px;
  border-radius: var(--radius-xs);
  font-size: 11px;
  font-weight: 500;
}
.ai-scope-badge.system {
  background: var(--accent-soft);
  color: var(--accent-text);
}
.ai-session-time {
  flex-shrink: 0;
}
.ai-workspace-main {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  overflow: hidden;
}
.ai-workspace-head {
  height: 44px;
  padding: 0 12px;
  border-bottom: 1px solid var(--border-subtle);
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  flex-shrink: 0;
}
.ai-workspace-head-left {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
}
.ai-workspace-head-actions {
  display: flex;
  align-items: center;
  gap: 4px;
  flex-shrink: 0;
}
.ai-toggle-list-btn,
.ai-head-icon-btn {
  width: 28px;
  height: 28px;
  padding: 0;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex-shrink: 0;
}
.ai-workspace-title {
  font-size: 13px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.ai-workspace-pane {
  flex: 1;
  min-height: 0;
  display: flex;
  flex-direction: column;
  overflow: hidden;
}
.ai-workspace-pane :deep(.machine-ai-panel) {
  height: 100%;
  min-height: 0;
  flex: 1;
}
.ai-workspace-empty {
  flex: 1;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  padding: 28px 20px;
  text-align: center;
  gap: 10px;
}
.ai-workspace-empty h2 {
  margin: 0;
  font-size: 16px;
}
.ai-workspace-empty-actions {
  display: flex;
  gap: 8px;
  margin-top: 6px;
}
@media (max-width: 820px) {
  .ai-workspace-sidebar {
    width: 220px;
  }
}
@media (max-width: 600px) {
  .ai-workspace-shell.is-floating {
    right: 12px;
    bottom: 12px;
  }
}

.ai-workspace-shell.is-mobile {
  border: 0;
  border-radius: 0;
  box-shadow: none;
  height: 100%;
}
.ai-workspace-shell.is-mobile .ai-workspace-head {
  height: auto;
  min-height: 44px;
  padding: 0 10px;
  gap: 8px;
}
.ai-workspace-shell.is-mobile .ai-workspace-title {
  font-size: 14.5px;
}
.ai-workspace-shell.is-mobile .ai-toggle-list-btn,
.ai-workspace-shell.is-mobile .ai-head-icon-btn {
  width: 34px;
  height: 34px;
  font-size: 16px;
}
.ai-mobile-drawer-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 10px 12px;
  border-bottom: 1px solid var(--border-subtle);
  font-size: 15px;
}
.ai-workspace-shell.is-mobile .ai-new-system-btn {
  height: 40px;
  font-size: 14px;
}
.ai-workspace-shell.is-mobile .ai-session-card {
  padding: 11px 12px;
}
.ai-workspace-shell.is-mobile .ai-session-card-title {
  font-size: 14px;
}
.ai-workspace-shell.is-mobile .ai-session-delete-btn {
  opacity: 0.78;
  width: 32px;
  height: 32px;
  font-size: 16px;
}
.ai-workspace-shell.is-mobile .ai-workspace-empty {
  padding: 32px 24px;
}
.ai-workspace-shell.is-mobile .ai-workspace-empty h2 {
  font-size: 18px;
}
.ai-workspace-shell.is-mobile .ai-workspace-empty-actions button {
  min-height: 42px;
  padding: 0 20px;
  font-size: 14.5px;
}
</style>
