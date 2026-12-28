<script setup lang="ts">
import { computed, provide, ref, toRef, watch } from 'vue'
import { t } from '../i18n'
import {
  compile,
  compileStreaming,
  evaluate,
  formatDiagnostics,
  initialState,
  type Action,
  type Value,
} from './core'
import GenUINode from './GenUINode.vue'
import { genUIRuntimeKey } from './runtime'

const props = defineProps<{
  code: string
  complete: boolean
  stateKey: string
  disabled?: boolean
  variant?: 'chat' | 'dashboard'
}>()

const emit = defineEmits<{
  send: [text: string]
  fillTerminal: [command: string]
  openTerminal: [targetId: string]
}>()

const showSource = ref(false)
const feedback = ref('')
let feedbackTimer: ReturnType<typeof setTimeout> | null = null

function flash(message: string) {
  feedback.value = message
  if (feedbackTimer) clearTimeout(feedbackTimer)
  feedbackTimer = setTimeout(() => {
    feedback.value = ''
  }, 1800)
}

function storageKey(k: string) {
  return `ssh-gateway:genui:${k}`
}

function readStoredState(k: string): Record<string, Value> {
  try {
    const raw = localStorage.getItem(storageKey(k))
    if (!raw) return {}
    const parsed = JSON.parse(raw)
    if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
      return parsed as Record<string, Value>
    }
  } catch {
    // Ignore storage errors
  }
  return {}
}

const changedState = ref<Record<string, Value>>(readStoredState(props.stateKey))

watch(
  () => props.stateKey,
  nextKey => {
    changedState.value = readStoredState(nextKey)
  },
)

const compiled = computed(() =>
  props.complete ? compile(props.code) : compileStreaming(props.code),
)

const baseState = computed(() =>
  compiled.value.program ? initialState(compiled.value.program) : {},
)

const mergedState = computed<Record<string, Value>>(() => {
  const out: Record<string, Value> = {}
  for (const [k, v] of Object.entries(baseState.value)) {
    out[k] = Object.prototype.hasOwnProperty.call(changedState.value, k)
      ? changedState.value[k]
      : v
  }
  return out
})

const evaluated = computed(() => {
  if (!compiled.value.program) {
    return { roots: [], diagnostics: [] }
  }
  return evaluate(compiled.value.program, mergedState.value)
})

const errorText = computed(() => {
  if (!props.complete) return ''
  const diags = [...compiled.value.diagnostics, ...evaluated.value.diagnostics].filter(
    d => d.severity === 'error',
  )
  return diags.length ? formatDiagnostics(diags) : ''
})

function setValue(name: string, value: Value) {
  if (!Object.prototype.hasOwnProperty.call(baseState.value, name)) return
  const next = { ...changedState.value, [name]: value }
  changedState.value = next
  try {
    localStorage.setItem(storageKey(props.stateKey), JSON.stringify(next))
  } catch {
    // Ignore quota errors
  }
}

async function copyText(text: string) {
  try {
    await navigator.clipboard.writeText(text)
    flash(t('ai.genuiCopied'))
  } catch {
    flash(t('ai.genuiCopyFailed'))
  }
}

function triggerFillTerminal(command: string) {
  emit('fillTerminal', command)
  flash(t('ai.genuiFilledTerminal'))
}

async function runActions(actions: readonly Action[]) {
  for (const action of actions) {
    switch (action.type) {
      case 'set':
        setValue(action.name, action.value)
        break
      case 'send':
      case 'queue':
        emit('send', action.text)
        break
      case 'fillTerminal':
        triggerFillTerminal(action.command)
        break
      case 'openTerminal':
        emit('openTerminal', action.targetId)
        break
      case 'copy':
        await copyText(action.text)
        break
      case 'openUrl':
        if (/^https?:\/\//i.test(action.url)) {
          window.open(action.url, '_blank', 'noopener,noreferrer')
        }
        break
    }
  }
}

provide(genUIRuntimeKey, {
  setValue,
  runActions,
  send(text: string) {
    emit('send', text)
  },
  fillTerminal: triggerFillTerminal,
  copy(text: string) {
    void copyText(text)
  },
  disabled: toRef(() => !!props.disabled || !props.complete),
})
</script>

<template>
  <div class="genui-block" :class="{ 'is-streaming': !complete, 'is-dashboard': variant === 'dashboard' }">
    <template v-if="showSource">
      <pre class="genui-code-pre genui-source-pre"><code>{{ code }}</code></pre>
    </template>

    <template v-else-if="evaluated.roots.length > 0">
      <div class="genui-roots">
        <GenUINode v-for="root in evaluated.roots" :key="root.key" :node="root" />
      </div>
      <details v-if="errorText" class="genui-diag-details">
        <summary>{{ t('ai.genuiRenderWarning') }}</summary>
        <pre class="genui-diag-pre">{{ errorText }}</pre>
      </details>
    </template>

    <template v-else-if="!complete">
      <div class="genui-streaming-placeholder">{{ t('ai.genuiStreaming') }}</div>
    </template>

    <template v-else>
      <div class="genui-fallback">
        <div class="genui-callout is-warn">
          <strong class="genui-callout-title">{{ t('ai.genuiParseFailed') }}</strong>
          <pre v-if="errorText" class="genui-diag-pre">{{ errorText }}</pre>
        </div>
        <pre class="genui-code-pre genui-source-pre"><code>{{ code }}</code></pre>
      </div>
    </template>

    <div class="genui-block-footer">
      <span v-if="!complete" class="genui-block-tag">{{ t('ai.genuiStreaming') }}</span>
      <span v-if="feedback" class="genui-block-toast" role="status">{{ feedback }}</span>
      <button
        type="button"
        class="genui-mini-btn"
        :aria-pressed="showSource"
        @click="showSource = !showSource"
      >{{ showSource ? t('ai.genuiView') : t('ai.genuiSource') }}</button>
    </div>
  </div>
</template>
