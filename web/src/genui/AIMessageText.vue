<script setup lang="ts">
import { computed } from 'vue'
import { renderMarkdown } from '../markdown'
import GenUIBlock from './GenUIBlock.vue'
import { segmentMessage } from './segment'

const props = defineProps<{
  text: string
  messageId: string
  blockIndex: number
  streaming?: boolean
  disabled?: boolean
}>()

const emit = defineEmits<{
  send: [text: string]
  fillTerminal: [command: string]
  openTerminal: [targetId: string]
}>()

const segments = computed(() => segmentMessage(props.text))
const hasUI = computed(() => segments.value.some(s => s.kind === 'ui'))
</script>

<template>
  <div
    v-if="!hasUI"
    class="ai-msg-text ai-md"
    v-html="renderMarkdown(text)"
  />
  <div v-else class="ai-msg-segments">
    <template v-for="(seg, idx) in segments" :key="idx">
      <div
        v-if="seg.kind === 'text'"
        class="ai-msg-text ai-md"
        v-html="renderMarkdown(seg.text)"
      />
      <GenUIBlock
        v-else
        :code="seg.code"
        :complete="seg.complete && !streaming"
        :state-key="`${messageId}:${blockIndex}:${seg.fenceIndex}`"
        :disabled="disabled"
        @send="emit('send', $event)"
        @fill-terminal="emit('fillTerminal', $event)"
        @open-terminal="emit('openTerminal', $event)"
      />
    </template>
  </div>
</template>
