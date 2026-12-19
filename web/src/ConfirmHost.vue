<script setup lang="ts">
import { nextTick, ref, watch } from 'vue'
import { display, t } from './i18n'
import { confirmRequest, finishConfirm } from './confirm'

const dialog = ref<HTMLDialogElement>()
const accept = ref<HTMLButtonElement>()
const cancel = ref<HTMLButtonElement>()

watch(confirmRequest, async request => {
  if (!request) {
    if (dialog.value?.open) dialog.value.close()
    return
  }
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
        <p id="confirm-dialog-message" class="dialog-content confirm-message">{{ display(confirmRequest.message) }}</p>
        <div class="dialog-footer">
          <button ref="cancel" type="button" @click="finishConfirm(false)">{{ t('confirm.cancel') }}</button>
          <button
            ref="accept"
            type="button"
            :class="confirmRequest.danger ? 'danger' : 'primary'"
            @click="finishConfirm(true)"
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

.confirm-message {
  margin: 0;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  line-height: 1.6;
  color: var(--text-secondary);
}
</style>
