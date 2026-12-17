<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import { t, display } from './i18n'

export type UploadConflictPolicy = 'overwrite' | 'skip'

export interface UploadConfirmPayload {
  files: File[]
  policy: UploadConflictPolicy
  existingNames: string[]
}

const MAX_FILE_SIZE = 1024 ** 3

const props = defineProps<{
  open: boolean
  directory: string
  existingNames: string[]
}>()

const emit = defineEmits<{
  close: []
  confirm: [payload: UploadConfirmPayload]
}>()

const dialog = ref<HTMLDialogElement>()
const fileInput = ref<HTMLInputElement>()
const queue = ref<File[]>([])
const policy = ref<UploadConflictPolicy>('overwrite')
const dragging = ref(false)
const dropNotice = ref('')
let dragDepth = 0

const existingSet = computed(() => new Set(props.existingNames))

watch(
  () => props.open,
  async (isOpen) => {
    if (isOpen) {
      queue.value = []
      policy.value = 'overwrite'
      dragging.value = false
      dropNotice.value = ''
      dragDepth = 0
      await nextTick()
      if (dialog.value && !dialog.value.open) dialog.value.showModal()
    } else {
      if (dialog.value?.open) dialog.value.close()
    }
  },
)

const totalSize = computed(() => queue.value.reduce((sum, f) => sum + f.size, 0))

const conflictCount = computed(
  () => queue.value.filter((f) => f.size <= MAX_FILE_SIZE && existingSet.value.has(f.name)).length,
)

const runnableFiles = computed(() =>
  queue.value.filter(
    (f) => f.size <= MAX_FILE_SIZE && !(existingSet.value.has(f.name) && policy.value === 'skip'),
  ),
)

function formatSize(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`
  if (bytes < 1024 ** 2) return `${(bytes / 1024).toFixed(1)} KB`
  if (bytes < 1024 ** 3) return `${(bytes / 1024 ** 2).toFixed(1)} MB`
  return `${(bytes / 1024 ** 3).toFixed(2)} GB`
}

function addFiles(files: File[]) {
  if (!files.length) return
  const next = [...queue.value]
  for (const file of files) {
    const idx = next.findIndex((item) => item.name === file.name)
    if (idx >= 0) next[idx] = file
    else next.push(file)
  }
  queue.value = next
}

function openPicker() {
  fileInput.value?.click()
}

function onFileChange(event: Event) {
  const input = event.target as HTMLInputElement
  const files = input.files ? Array.from(input.files) : []
  input.value = ''
  dropNotice.value = ''
  addFiles(files)
}

function onDragEnter(event: DragEvent) {
  event.preventDefault()
  dragDepth++
  dragging.value = true
}

function onDragOver(event: DragEvent) {
  event.preventDefault()
  if (event.dataTransfer) event.dataTransfer.dropEffect = 'copy'
  dragging.value = true
}

function onDragLeave(event: DragEvent) {
  event.preventDefault()
  dragDepth = Math.max(0, dragDepth - 1)
  if (dragDepth === 0) dragging.value = false
}

function onDrop(event: DragEvent) {
  event.preventDefault()
  dragDepth = 0
  dragging.value = false
  dropNotice.value = ''

  const dt = event.dataTransfer
  if (!dt) return

  const dropped: File[] = []
  let skippedDirectory = false

  if (dt.items && dt.items.length > 0) {
    for (const item of Array.from(dt.items)) {
      if (item.kind !== 'file') continue
      const entry = typeof item.webkitGetAsEntry === 'function' ? item.webkitGetAsEntry() : null
      if (entry?.isDirectory) {
        skippedDirectory = true
        continue
      }
      const file = item.getAsFile()
      if (file) dropped.push(file)
    }
  } else if (dt.files && dt.files.length > 0) {
    dropped.push(...Array.from(dt.files))
  }

  if (skippedDirectory) dropNotice.value = t('files.uploadFoldersUnsupported')
  addFiles(dropped)
}

function removeFile(name: string) {
  queue.value = queue.value.filter((f) => f.name !== name)
}

function clearQueue() {
  queue.value = []
  dropNotice.value = ''
}

function statusOf(file: File): { label: string; kind: 'danger' | 'warn' | 'muted' | 'neutral' } {
  if (file.size > MAX_FILE_SIZE) return { label: t('files.uploadTooLarge'), kind: 'danger' }
  if (existingSet.value.has(file.name)) {
    return policy.value === 'overwrite'
      ? { label: t('files.uploadWillOverwrite'), kind: 'warn' }
      : { label: t('files.uploadWillSkip'), kind: 'muted' }
  }
  return { label: t('files.uploadPending'), kind: 'neutral' }
}

function close() {
  emit('close')
}

function confirm() {
  if (runnableFiles.value.length === 0) return
  emit('confirm', {
    files: [...queue.value],
    policy: policy.value,
    existingNames: [...props.existingNames],
  })
}
</script>

<template>
  <dialog
    ref="dialog"
    class="machine-dialog file-upload-dialog"
    :aria-label="t('files.uploadDialogTitle')"
    @cancel.prevent="close"
  >
    <template v-if="open">
      <header class="file-upload-header">
        <div class="file-upload-heading">
          <h3>{{ t('files.uploadDialogTitle') }}</h3>
          <div class="file-upload-target">
            <span>{{ t('files.uploadTargetDir') }}</span>
            <code class="file-upload-path" :title="display(directory)">{{ display(directory) }}</code>
          </div>
        </div>
        <button
          type="button"
          class="file-upload-close"
          :aria-label="t('text.2cd0f3be8738')"
          @click="close"
        >
          ×
        </button>
      </header>

      <div class="file-upload-body">
        <div
          class="upload-dropzone"
          :class="{ 'is-dragover': dragging }"
          role="button"
          tabindex="0"
          :aria-label="t('files.uploadDropHint')"
          @click="openPicker"
          @keydown.enter.prevent="openPicker"
          @keydown.space.prevent="openPicker"
          @dragenter="onDragEnter"
          @dragover="onDragOver"
          @dragleave="onDragLeave"
          @drop="onDrop"
        >
          <p class="upload-dropzone-title">{{ t('files.uploadDropTitle') }}</p>
          <p class="upload-dropzone-sub">{{ t('files.uploadDropSub') }}</p>
          <button type="button" class="upload-pick-btn" @click.stop="openPicker">
            {{ t('files.uploadSelectFiles') }}
          </button>
          <input
            ref="fileInput"
            type="file"
            multiple
            hidden
            @change="onFileChange"
          />
        </div>

        <p v-if="dropNotice" class="upload-inline-notice" role="status">
          {{ display(dropNotice) }}
        </p>

        <div v-if="conflictCount > 0" class="upload-conflict-bar">
          <span>{{ display(t('files.uploadConflictSummary', [conflictCount])) }}</span>
          <div class="upload-policy-group" role="radiogroup" :aria-label="t('files.uploadConflictPolicy')">
            <button
              type="button"
              role="radio"
              :aria-checked="policy === 'overwrite'"
              :class="{ active: policy === 'overwrite' }"
              @click="policy = 'overwrite'"
            >
              {{ t('files.uploadPolicyOverwrite') }}
            </button>
            <button
              type="button"
              role="radio"
              :aria-checked="policy === 'skip'"
              :class="{ active: policy === 'skip' }"
              @click="policy = 'skip'"
            >
              {{ t('files.uploadPolicySkip') }}
            </button>
          </div>
        </div>

        <div class="upload-queue-toolbar">
          <span>{{
            queue.length
              ? display(t('files.uploadQueueSummary', [queue.length, formatSize(totalSize)]))
              : t('files.uploadQueueEmptyLabel')
          }}</span>
          <button
            v-if="queue.length > 0"
            type="button"
            class="upload-clear-btn"
            @click="clearQueue"
          >
            {{ t('files.uploadClearList') }}
          </button>
        </div>

        <div class="upload-queue-list">
          <p v-if="queue.length === 0" class="upload-queue-empty">
            {{ t('files.uploadQueueEmptyHint') }}
          </p>
          <ul v-else class="upload-queue-items">
            <li v-for="file in queue" :key="file.name" class="upload-queue-item">
              <div class="upload-item-main">
                <span class="upload-item-name" :title="file.name">{{ file.name }}</span>
                <span class="upload-item-size">{{ formatSize(file.size) }}</span>
              </div>
              <div class="upload-item-side">
                <span class="upload-item-badge" :class="`is-${statusOf(file).kind}`">
                  {{ display(statusOf(file).label) }}
                </span>
                <button
                  type="button"
                  class="upload-item-remove"
                  :aria-label="display(t('files.uploadRemoveFile', [file.name]))"
                  @click="removeFile(file.name)"
                >
                  ×
                </button>
              </div>
            </li>
          </ul>
        </div>
      </div>

      <footer class="file-upload-footer">
        <span class="file-upload-hint">
          {{
            queue.length > 0 && runnableFiles.length === 0
              ? t('files.uploadNoRunnableFiles')
              : t('files.uploadConfirmHint')
          }}
        </span>
        <div class="file-upload-actions">
          <button type="button" @click="close">{{ t('text.2cd0f3be8738') }}</button>
          <button
            type="button"
            class="primary"
            :disabled="runnableFiles.length === 0"
            @click="confirm"
          >
            {{
              runnableFiles.length > 0
                ? display(t('files.uploadConfirmCount', [runnableFiles.length]))
                : t('files.uploadConfirm')
            }}
          </button>
        </div>
      </footer>
    </template>
  </dialog>
</template>
