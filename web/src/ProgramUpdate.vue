<script setup lang="ts">
import { t, display } from './i18n'
import { onBeforeUnmount, onMounted, ref } from 'vue'
import { api } from './api'
import { native } from './desktop'
defineProps<{ enabled?: boolean; inline?: boolean }>()
const currentVersion = ref('')
let stopped = false
onMounted(async () => {
  try {
    const result = native ? await native.Info() : await api<{ version: string }>('/version')
    if (!stopped) currentVersion.value = result.version || currentVersion.value
  } catch { /* 版本请求失败不影响登录和连接。 */ }
})
onBeforeUnmount(() => { stopped = true })
</script>

<template>
  <section class="program-update" :aria-label="t('text.ec5658d4a5d2')">
    <div class="version-status" :class="{ 'sidebar-version': inline }">
      <div class="current-version" :aria-label="display(t('text.1b9e9d2bae45', [currentVersion || t('text.4d8c1c5b4283')]))">
        <template v-if="inline"><span class="version-label">{{ t('text.ec5658d4a5d2') }}</span><span class="version-number" :title="currentVersion ? `v${currentVersion}` : ''">{{ display(currentVersion ? `v${currentVersion}` : t('text.4d8c1c5b4283')) }}</span></template>
        <template v-else>{{ t('text.837bc9576721') }} {{ display(currentVersion || t('text.4d8c1c5b4283')) }}</template>
      </div>
    </div>
  </section>
</template>

<style scoped>
.version-status {
  position: fixed;
  left: 16px;
  bottom: 12px;
  z-index: 500;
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

.sidebar-version .new-version,
.new-version {
  color: var(--accent-text);
  font-weight: 600;
}

.sidebar-version .new-version:hover {
  text-decoration: underline;
  text-underline-offset: 3px;
}

.release-notes {
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  font-family: var(--font-mono);
  font-size: 12px;
  line-height: 1.6;
  max-height: 240px;
  overflow-y: auto;
  padding: 12px 14px;
  margin: 10px 0;
  border: 1px solid var(--border-default);
  border-radius: var(--radius-md);
  background: var(--bg-subtle);
  color: var(--text-primary);
}

.dialog-footer a {
  align-self: center;
  font-weight: 600;
}
</style>
