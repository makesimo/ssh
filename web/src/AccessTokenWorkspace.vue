<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, reactive, ref, watch } from 'vue'
import { api } from './api'
import { native } from './desktop'
import { display, formatDate, msg, t } from './i18n'
import { copyText } from './relay-access'
import { theme } from './theme'
import {
  buildAccessTokenPrompt,
  defaultApiBase,
  type AccessToken,
  type AccessTokenCreateResult,
} from './access-tokens'

const props = defineProps<{ active: boolean }>()
const emit = defineEmits<{ copied: [message: string] }>()

const monthOptions = [1, 2, 3, 6, 12]
const items = ref<AccessToken[]>([])
const loading = ref(false)
const loaded = ref(false)
const busy = ref('')
const pageError = ref('')
const pageNotice = ref('')
const createError = ref('')
const form = reactive({ name: '', months: 1 })

const promptDialog = ref<HTMLDialogElement>()
const selectedItem = ref<AccessToken | null>(null)
const revealedToken = ref('')
const showToken = ref(false)
const apiBase = ref(defaultApiBase())
const dialogError = ref('')
const dialogNotice = ref('')

const promptText = computed(() =>
  selectedItem.value && revealedToken.value
    ? buildAccessTokenPrompt(selectedItem.value, revealedToken.value, apiBase.value)
    : '',
)

function errorText(error: unknown, fallback: Parameters<typeof msg>[0]) {
  return error instanceof Error ? error.message : msg(fallback)
}

async function refresh() {
  loading.value = true
  pageError.value = ''
  try {
    const result = await api<{ items: AccessToken[] }>('/access-tokens')
    items.value = result.items || []
    loaded.value = true
  } catch (error) {
    pageError.value = errorText(error, 'token.loadFailed')
  } finally {
    loading.value = false
  }
}

async function openDialogWithToken(item: AccessToken, token: string, error = '') {
  selectedItem.value = item
  revealedToken.value = token
  showToken.value = false
  dialogError.value = error
  dialogNotice.value = ''
  if (!apiBase.value.trim()) apiBase.value = defaultApiBase()
  await nextTick()
  if (!promptDialog.value?.open) promptDialog.value?.showModal()
}

async function createToken() {
  busy.value = 'create'
  createError.value = ''
  pageNotice.value = ''
  try {
    const result = await api<AccessTokenCreateResult>('/access-tokens', 'POST', {
      name: form.name.trim(),
      months: Number(form.months),
    })
    form.name = ''
    form.months = 1
    pageNotice.value = msg('token.createdNotice', [result.item.name])
    await refresh()
    await openDialogWithToken(result.item, result.token)
  } catch (error) {
    createError.value = errorText(error, 'text.6309a3bb5ba4')
  } finally {
    busy.value = ''
  }
}

async function reveal(item: AccessToken): Promise<string> {
  const result = await api<{ token: string }>(`/access-tokens/${encodeURIComponent(item.id)}/reveal`, 'POST', {})
  return result.token
}

async function copyPromptFor(item: AccessToken) {
  busy.value = `copy:${item.id}`
  pageError.value = ''
  try {
    const token = await reveal(item)
    const text = buildAccessTokenPrompt(item, token, apiBase.value)
    try {
      await copyText(text)
      emit('copied', msg('token.promptCopied'))
    } catch (error) {
      await openDialogWithToken(item, token, errorText(error, 'text.753d8bb0da99'))
    }
  } catch (error) {
    pageError.value = errorText(error, 'token.loadFailed')
  } finally {
    busy.value = ''
  }
}

async function viewPrompt(item: AccessToken) {
  busy.value = `view:${item.id}`
  pageError.value = ''
  try {
    const token = await reveal(item)
    await openDialogWithToken(item, token)
  } catch (error) {
    pageError.value = errorText(error, 'token.loadFailed')
  } finally {
    busy.value = ''
  }
}

async function copyDialogPrompt() {
  if (!promptText.value) return
  dialogError.value = ''
  try {
    await copyText(promptText.value, promptDialog.value?.open ? promptDialog.value : document.body)
    dialogNotice.value = msg('token.promptCopied')
    emit('copied', msg('token.promptCopied'))
  } catch (error) {
    dialogError.value = errorText(error, 'text.753d8bb0da99')
  }
}

async function copyDialogToken() {
  if (!revealedToken.value) return
  dialogError.value = ''
  try {
    await copyText(revealedToken.value, promptDialog.value?.open ? promptDialog.value : document.body)
    dialogNotice.value = msg('token.tokenCopied')
    emit('copied', msg('token.tokenCopied'))
  } catch (error) {
    dialogError.value = errorText(error, 'text.753d8bb0da99')
  }
}

async function renew(item: AccessToken) {
  busy.value = `renew:${item.id}`
  pageError.value = ''
  pageNotice.value = ''
  try {
    const updated = await api<AccessToken>(`/access-tokens/${encodeURIComponent(item.id)}/renew`, 'POST', { months: 1 })
    pageNotice.value = msg('token.renewedNotice', [updated.name])
    if (selectedItem.value?.id === updated.id) selectedItem.value = updated
    await refresh()
  } catch (error) {
    pageError.value = errorText(error, 'text.ec99e5c45d64')
  } finally {
    busy.value = ''
  }
}

async function revoke(item: AccessToken) {
  if (!window.confirm(display(msg('token.revokeConfirm', [item.name])))) return
  busy.value = `revoke:${item.id}`
  pageError.value = ''
  pageNotice.value = ''
  try {
    await api(`/access-tokens/${encodeURIComponent(item.id)}`, 'DELETE')
    if (selectedItem.value?.id === item.id) close()
    pageNotice.value = msg('token.revokedNotice', [item.name])
    await refresh()
  } catch (error) {
    pageError.value = errorText(error, 'text.c228558cf257')
  } finally {
    busy.value = ''
  }
}

function clearDialog() {
  selectedItem.value = null
  revealedToken.value = ''
  showToken.value = false
  dialogError.value = ''
  dialogNotice.value = ''
}

function close() {
  promptDialog.value?.close()
  clearDialog()
}

watch(() => props.active, active => {
  if (active) void refresh()
}, { immediate: true })

onBeforeUnmount(clearDialog)
defineExpose({ close })
</script>

<template>
  <section v-show="active" class="token-workspace">
    <div class="page-heading">
      <div>
        <h1>{{ t('token.nav') }}</h1>
        <p class="muted">{{ t('token.subtitle') }}</p>
      </div>
    </div>

    <div v-if="pageNotice" class="notice" role="status">
      <span>{{ display(pageNotice) }}</span>
      <button :aria-label="t('text.d301bc125833')" @click="pageNotice = ''">×</button>
    </div>
    <p v-if="pageError" class="error" role="alert">{{ display(pageError) }}</p>

    <section class="connection-list token-create-card" :aria-label="t('token.createTitle')">
      <div class="list-toolbar">
        <strong>{{ t('token.createTitle') }}</strong>
      </div>
      <form class="token-create-form" @submit.prevent="createToken">
        <label class="token-name-field">
          {{ t('token.nameLabel') }}
          <input
            v-model="form.name"
            required
            maxlength="64"
            autocomplete="off"
            :disabled="!!busy"
            :placeholder="t('token.namePlaceholder')"
          />
        </label>
        <div class="token-months-field">
          <label for="access-token-months">{{ t('token.validityLabel') }}</label>
          <select id="access-token-months" v-model.number="form.months" :disabled="!!busy">
            <option v-for="month in monthOptions" :key="month" :value="month">
              {{ t('token.monthsOption', [month]) }}
            </option>
          </select>
        </div>
        <div class="token-create-action">
          <button class="primary" :disabled="!!busy || !form.name.trim()">
            {{ display(busy === 'create' ? t('token.generating') : t('token.generate')) }}
          </button>
        </div>
      </form>
      <p v-if="createError" class="error token-inline-error" role="alert">{{ display(createError) }}</p>
    </section>

    <section class="connection-list" :aria-label="t('token.listTitle')">
      <div class="list-toolbar">
        <div>
          <strong>{{ t('token.listTitle') }}</strong>
          <span class="badge">{{ display(items.length) }}</span>
        </div>
      </div>
      <div class="table-scroll">
        <table>
          <thead>
            <tr>
              <th>{{ t('token.colName') }}</th>
              <th>{{ t('token.colStatus') }}</th>
              <th>{{ t('token.colExpires') }}</th>
              <th>{{ t('token.colLastUsed') }}</th>
              <th class="actions-heading">{{ t('text.ed31fbb483ee') }}</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="item in items" :key="item.id">
              <td>
                <div class="token-name-cell">
                  <strong>{{ display(item.name) }}</strong>
                  <code class="token-prefix">{{ display(item.prefix) }}…</code>
                </div>
              </td>
              <td>
                <span class="status-pill" :class="{ disabled: !item.active }">
                  <i></i>{{ display(item.active ? t('token.active') : t('token.expired')) }}
                </span>
              </td>
              <td>{{ display(formatDate(item.expires_at)) }}</td>
              <td class="muted">{{ display(item.last_used_at ? formatDate(item.last_used_at) : t('token.neverUsed')) }}</td>
              <td>
                <div class="row-actions">
                  <button class="primary" :disabled="!!busy" @click="copyPromptFor(item)">{{ t('token.copyPrompt') }}</button>
                  <button :disabled="!!busy" @click="viewPrompt(item)">{{ t('token.viewPrompt') }}</button>
                  <button :disabled="!!busy" @click="renew(item)">{{ t('token.renewMonth') }}</button>
                  <button class="danger-text" :disabled="!!busy" @click="revoke(item)">{{ t('token.revoke') }}</button>
                </div>
              </td>
            </tr>
          </tbody>
        </table>
        <p v-if="loaded && !loading && !items.length" class="empty-state">{{ t('token.empty') }}</p>
      </div>
    </section>

    <dialog
      ref="promptDialog"
      class="token-prompt-dialog"
      :aria-label="t('token.dialogTitle')"
      :data-theme="theme"
      @close="clearDialog"
    >
      <div class="dialog-heading">
        <div>
          <h2>{{ t('token.dialogTitle') }}</h2>
          <p v-if="selectedItem" class="hint token-dialog-meta">
            {{ t('token.dialogMeta', [selectedItem.name, formatDate(selectedItem.expires_at)]) }}
          </p>
        </div>
        <button class="close-button" :aria-label="t('token.closeDialog')" @click="close">×</button>
      </div>
      <div v-if="selectedItem" class="dialog-content">
        <p v-if="!selectedItem.active" class="error" role="alert">{{ t('token.expiredHint') }}</p>
        <p v-if="native" class="hint">{{ t('token.desktopApiHint') }}</p>
        <div class="token-field-group">
          <label for="access-token-secret">{{ t('token.secretLabel') }}</label>
          <div class="input-action">
            <input id="access-token-secret" :type="showToken ? 'text' : 'password'" :value="revealedToken" readonly autocomplete="off" />
            <button type="button" @click="showToken = !showToken">
              {{ display(showToken ? t('token.hideToken') : t('token.showToken')) }}
            </button>
            <button type="button" @click="copyDialogToken">{{ t('token.copyToken') }}</button>
          </div>
        </div>
        <label>
          {{ t('token.apiBaseLabel') }}
          <input
            v-model="apiBase"
            type="url"
            autocomplete="off"
            spellcheck="false"
            :placeholder="t('token.apiBasePlaceholder')"
          />
        </label>
        <p class="hint">{{ t('token.apiBaseHint') }}</p>
        <label>
          {{ t('token.promptLabel') }}
          <textarea class="token-prompt-text" :value="display(promptText)" readonly rows="14" spellcheck="false" />
        </label>
        <p v-if="dialogError" class="error" role="alert">{{ display(dialogError) }}</p>
        <p v-if="dialogNotice" class="notice" role="status">{{ display(dialogNotice) }}</p>
      </div>
      <div class="dialog-footer">
        <button type="button" @click="close">{{ t('text.3fd47edce45b') }}</button>
        <button type="button" :disabled="!revealedToken" @click="copyDialogToken">{{ t('token.copyToken') }}</button>
        <button type="button" class="primary" :disabled="!promptText" @click="copyDialogPrompt">
          {{ t('token.copyPrompt') }}
        </button>
      </div>
    </dialog>
  </section>
</template>

<style scoped>
.token-create-card { margin-bottom: 18px; }
.token-create-form {
  display: grid;
  grid-template-columns: minmax(0, 1.8fr) minmax(140px, 0.8fr) auto;
  gap: 14px;
  align-items: end;
  padding: 16px 20px;
}
.token-months-field,
.token-field-group { display: flex; flex-direction: column; gap: 7px; }
.token-field-group { margin-bottom: 12px; }
.token-field-group > label { margin-bottom: 0; }
.token-create-form select {
  width: 100%;
  min-width: 0;
  border: 1px solid #d8e1df;
  border-radius: 7px;
  padding: 9px 12px;
  background: #fff;
  color: inherit;
  font: inherit;
}
.token-create-action button { white-space: nowrap; height: 40px; }
.token-inline-error { margin: 0 20px 16px; }
.token-name-cell { display: flex; flex-direction: column; gap: 3px; min-width: 0; }
.token-prefix { font-size: 12px; color: #607a71; }
.token-prompt-dialog {
  width: min(720px, calc(100vw - 28px));
  max-height: 90vh;
  max-height: 90dvh;
  padding: 0;
  overflow: hidden;
  border: 1px solid #d6e3df;
}
.token-prompt-dialog[open] { display: flex; flex-direction: column; }
.token-prompt-dialog > .dialog-content { overflow: auto; min-height: 0; }
.token-prompt-dialog > .dialog-heading,
.token-prompt-dialog > .dialog-footer { flex-shrink: 0; }
.token-dialog-meta { margin: 4px 0 0; }
.token-prompt-dialog label { margin-bottom: 12px; }
.token-prompt-text { font-family: monospace; font-size: 12px; line-height: 1.55; }
:global(:root[data-theme='dark']) .token-create-form select {
  background: #1d2b2e;
  border-color: #3e5356;
  color: #dce7e5;
}
:global(:root[data-theme='dark']) .token-prefix { color: #a8bbba; }
:global(:root[data-theme='dark']) .token-prompt-dialog { border-color: #3e5356; }
@media (max-width: 760px) {
  .token-create-form { grid-template-columns: 1fr; padding: 14px 16px; }
  .token-create-action button { width: 100%; }
}
</style>
