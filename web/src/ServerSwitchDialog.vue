<script setup lang="ts">
import { computed, ref } from 'vue'
import { t, msg, display } from './i18n'
import type { DesktopInfo, RemoteServerEntry } from './desktop'
import { formatServerHost, normalizeServerURL } from './server-endpoints'

const props = defineProps<{
  desktopInfo?: DesktopInfo
  recentServers: RemoteServerEntry[]
}>()

const emit = defineEmits<{
  useLocal: []
  useRemote: [entry: RemoteServerEntry]
  removeRecent: [url: string]
}>()

const dialog = ref<HTMLDialogElement>()
const urlInput = ref('')
const labelInput = ref('')
const insecureTLS = ref(false)
const formError = ref('')

const parsedInput = computed(() => normalizeServerURL(urlInput.value))
const isHTTP = computed(() => parsedInput.value.protocol === 'http:')
const isHTTPS = computed(() => parsedInput.value.protocol === 'https:')

const isRemoteActive = computed(() => props.desktopInfo?.mode === 'remote')
const localStatusText = computed(() => {
  if (!isRemoteActive.value) return msg('server.statusCurrent')
  return props.desktopInfo?.local_initialized ? msg('server.statusBackground') : msg('server.statusSetup')
})

function open(initial?: Partial<RemoteServerEntry>) {
  formError.value = ''
  if (initial?.url) {
    urlInput.value = initial.url
    labelInput.value = initial.label || ''
    insecureTLS.value = !!initial.insecure_tls
  } else if (props.desktopInfo?.server_url) {
    urlInput.value = props.desktopInfo.server_url
    labelInput.value = props.desktopInfo.server_label || ''
    insecureTLS.value = !!props.desktopInfo.insecure_tls
  } else {
    urlInput.value = ''
    labelInput.value = ''
    insecureTLS.value = false
  }
  dialog.value?.showModal()
}

function close() {
  dialog.value?.close()
}

function submit() {
  formError.value = ''
  const norm = normalizeServerURL(urlInput.value)
  if (!norm.url) {
    formError.value = msg(norm.errorKey || 'server.urlInvalid')
    return
  }
  const entry: RemoteServerEntry = {
    url: norm.url,
    label: labelInput.value.trim().slice(0, 64),
    insecure_tls: norm.protocol === 'https:' ? insecureTLS.value : false,
  }
  close()
  emit('useRemote', entry)
}

function pickLocal() {
  close()
  emit('useLocal')
}

function pickRecent(entry: RemoteServerEntry) {
  close()
  emit('useRemote', entry)
}

function fillRecent(entry: RemoteServerEntry) {
  urlInput.value = entry.url
  labelInput.value = entry.label || ''
  insecureTLS.value = !!entry.insecure_tls
  formError.value = ''
}

defineExpose({ open, close })
</script>

<template>
  <dialog ref="dialog" class="small-dialog server-switch-dialog" :aria-label="t('server.switchTitle')" @close="formError = ''">
    <div class="dialog-heading">
      <h2>{{ t('server.switchTitle') }}</h2>
      <button type="button" class="close-button" :aria-label="t('feature.close')" @click="close">×</button>
    </div>
    <div class="dialog-content server-switch-body">
      <div class="server-local-card">
        <div class="server-local-meta">
          <strong>{{ t('server.modeLocal') }}</strong>
          <small class="muted">{{ display(localStatusText) }}</small>
        </div>
        <button type="button" :disabled="!isRemoteActive" @click="pickLocal">
          {{ isRemoteActive ? (desktopInfo?.local_initialized ? t('server.switchToLocal') : t('server.enableLocal')) : t('server.statusCurrent') }}
        </button>
      </div>

      <form class="server-remote-form" @submit.prevent="submit">
        <label>
          {{ t('server.addressLabel') }}
          <input
            v-model="urlInput"
            type="url"
            inputmode="url"
            autocomplete="url"
            required
            :placeholder="t('server.addressPlaceholder')"
          />
        </label>
        <label>
          {{ t('server.labelOptional') }}
          <input v-model="labelInput" maxlength="64" :placeholder="t('server.labelPlaceholder')" />
        </label>
        <p v-if="isHTTP" class="hint server-http-warning">{{ t('server.httpWarning') }}</p>
        <label v-if="isHTTPS" class="checkbox-label">
          <input v-model="insecureTLS" type="checkbox" />
          <span>{{ t('server.insecureTlsLabel') }}</span>
        </label>
        <p v-if="isHTTPS && insecureTLS" class="hint server-tls-warning">{{ t('server.insecureTlsWarning') }}</p>
        <p v-if="formError" class="error" role="alert">{{ display(formError) }}</p>
        <div class="server-form-actions">
          <button type="button" @click="close">{{ t('text.2cd0f3be8738') }}</button>
          <button type="submit" class="primary">{{ t('server.connectAction') }}</button>
        </div>
      </form>

      <div v-if="recentServers.length" class="server-recent-section">
        <div class="server-recent-heading">{{ t('server.recentTitle') }}</div>
        <ul class="server-recent-list">
          <li v-for="item in recentServers" :key="item.url" class="server-recent-item">
            <button
              type="button"
              class="server-recent-main"
              :title="item.url"
              @click="pickRecent(item)"
            >
              <span class="server-recent-name">{{ display(item.label || formatServerHost(item.url)) }}</span>
              <small class="muted server-recent-url">{{ display(item.url) }}<template v-if="item.insecure_tls"> · {{ t('server.insecureTlsTag') }}</template></small>
            </button>
            <button type="button" class="server-recent-edit" :title="t('server.fillForm')" :aria-label="t('server.fillForm')" @click="fillRecent(item)">✎</button>
            <button type="button" class="server-recent-remove" :title="t('server.removeRecent')" :aria-label="t('server.removeRecent')" @click="emit('removeRecent', item.url)">×</button>
          </li>
        </ul>
      </div>
    </div>
  </dialog>
</template>
