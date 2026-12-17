<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { msg, t, display } from './i18n'
import {
  createUnifiedAISession,
  deleteUnifiedAISession,
  listAllAISessions,
  type AISession,
} from './ai-api'
import MachineAIPanel from './MachineAIPanel.vue'
import './machine.css'

const props = defineProps<{
  active: boolean
  canManage: boolean
}>()

const emit = defineEmits<{
  systemChanged: []
}>()

const sessions = ref<AISession[]>([])
const activeSessionId = ref('')
const loadingList = ref(false)
const hasLoaded = ref(false)
const creating = ref(false)
const error = ref('')
const sidebarOpen = ref(false)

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
  } catch (e) {
    error.value = e instanceof Error ? e.message : msg('ai.saveFailed')
  } finally {
    creating.value = false
  }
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

function handleSessionUpdated(updated: AISession) {
  const existing = sessions.value.find(s => s.id === updated.id)
  const merged: AISession = existing ? { ...existing, ...updated } : updated
  const rest = sessions.value.filter(s => s.id !== merged.id)
  sessions.value = [merged, ...rest].sort((a, b) => (b.updated_at || '').localeCompare(a.updated_at || ''))
}

watch(() => props.active, (isActive) => {
  if (isActive && !hasLoaded.value) void loadSessions(true)
})

onMounted(() => {
  if (props.active && !hasLoaded.value) void loadSessions(true)
})

defineExpose({ refresh: () => loadSessions() })
</script>

<template>
  <section v-show="active" class="ai-workspace-shell" :aria-label="t('ai.nav')">
    <aside v-if="sidebarOpen" class="ai-workspace-sidebar">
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
          @click="activeSessionId = item.id"
          @keydown.enter="activeSessionId = item.id"
        >
          <div class="ai-session-card-head">
            <span class="ai-session-card-title" :title="display(item.title)">{{ display(item.title) }}</span>
            <button
              type="button"
              class="ai-session-delete-btn"
              :title="t('ai.deleteSession')"
              :aria-label="t('ai.deleteSession')"
              @click="removeSession($event, item.id)"
            >×</button>
          </div>
          <div class="ai-session-card-meta">
            <span class="ai-scope-badge system">{{ t('ai.scopeSystem') }}</span>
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
            <span class="ai-scope-badge system">{{ t('ai.scopeSystem') }}</span>
          </template>
          <strong v-else class="ai-workspace-title">{{ t('ai.nav') }}</strong>
        </div>
      </div>

      <div v-if="activeSession" class="ai-workspace-pane">
        <MachineAIPanel
          :key="activeSession.id"
          scope="system"
          :external-session-id="activeSession.id"
          :active="active"
          :can-manage="canManage"
          @session-updated="handleSessionUpdated"
          @system-changed="emit('systemChanged')"
        />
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
.ai-workspace-sidebar {
  width: 268px;
  flex-shrink: 0;
  display: flex;
  flex-direction: column;
  border-right: 1px solid var(--border-subtle);
  background: var(--bg-subtle);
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
  padding: 0 14px;
  border-bottom: 1px solid var(--border-subtle);
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  flex-shrink: 0;
}
.ai-workspace-head-left {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
}
.ai-toggle-list-btn {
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
  padding: 32px;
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
</style>
