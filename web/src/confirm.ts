import { readonly, ref } from 'vue'

export interface ConfirmRequest {
  message: string
  title?: string
  confirmText?: string
  danger?: boolean
}

const pending = ref<ConfirmRequest | null>(null)
let settle: ((accepted: boolean) => void) | undefined

/** The request currently shown by ConfirmHost; null when no confirmation is open. */
export const confirmRequest = readonly(pending)

/**
 * Asks the user to confirm an action with the themed application dialog.
 * Resolves false when the dialog is cancelled, dismissed, or replaced by a newer request.
 */
export function confirmAction(message: string, options: Omit<ConfirmRequest, 'message'> = {}): Promise<boolean> {
  settle?.(false)
  pending.value = { ...options, message }
  return new Promise(resolve => {
    settle = resolve
  })
}

export function finishConfirm(accepted: boolean) {
  const done = settle
  settle = undefined
  pending.value = null
  done?.(accepted)
}
