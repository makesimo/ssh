<script setup lang="ts">
import { nextTick, ref, watch } from 'vue'
import { display, t } from './i18n'
import { confirmRequest, finishConfirm } from './confirm'

const dialog = ref<HTMLDialogElement>()
const accept = ref<HTMLButtonElement>()
const cancel = ref<HTMLButtonElement>()
const checked = ref(false)

watch(confirmRequest, async request => {
  if (!request) {
    if (dialog.value?.open) dialog.value.close()
    return
  }
  checked.value = !!request.checkboxDefault
  await nextTick()
  if (!dialog.value) return
  if (dialog.value.open) dialog.value.close()
  dialog.value.showModal()
  // Destructive actions default to Cancel so Enter never deletes by accident.
  ;(request.danger ? cancel.value : accept.value)?.focus()
})
</script>

<template>
  <Teleport to="body">
    <dialog
      ref="dialog"
      class="small-dialog confirm-dialog"
      aria-labelledby="confirm-dialog-title"
      aria-describedby="confirm-dialog-message"
      @cancel.prevent="finishConfirm(false)"
    >
      <template v-if="confirmRequest">
        <div class="dialog-heading">
          <h2 id="confirm-dialog-title">{{ display(confirmRequest.title) || t('confirm.title') }}</h2>
        </div>
        <div class="dialog-content confirm-body">
          <p id="confirm-dialog-message" class="confirm-message">{{ display(confirmRequest.message) }}</p>
          <label v-if="confirmRequest.checkboxLabel" class="confirm-checkbox" data-confirm-checkbox>
            <input v-model="checked" type="checkbox" />
            <span>{{ display(confirmRequest.checkboxLabel) }}</span>
          </label>
        </div>
        <div class="dialog-footer">
          <button ref="cancel" type="button" @click="finishConfirm(false)">{{ t('confirm.cancel') }}</button>
          <button
            ref="accept"
            type="button"
            :class="confirmRequest.danger ? 'danger' : 'primary'"
            @click="finishConfirm(true, checked)"
          >
            {{ display(confirmRequest.confirmText) || t('confirm.accept') }}
          </button>
        </div>
      </template>
    </dialog>
  </Teleport>
</template>

<style scoped>
.confirm-dialog {
  width: min(440px, calc(100vw - 28px));
}

.confirm-body {
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.confirm-message {
  margin: 0;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  line-height: 1.6;
  color: var(--text-secondary);
}

.confirm-checkbox {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  margin: 0;
  padding: 8px 10px;
  border-radius: var(--radius-xs, 6px);
  border: 1px solid var(--border-subtle);
  background: var(--bg-subtle);
  font-size: 13px;
  font-weight: 500;
  color: var(--text-primary);
  cursor: pointer;
  user-select: none;
}

.confirm-checkbox input[type='checkbox'] {
  width: 15px;
  height: 15px;
  min-width: 15px;
  margin: 0;
  accent-color: var(--accent, #2563eb);
  cursor: pointer;
}
</style>
