<script setup lang="ts">
import { computed } from 'vue'
import { t } from './i18n'
import { renderMarkdown } from './markdown'

const props = defineProps<{
  path: string
  content: string
  isNote?: boolean
}>()

export type TextPreviewKind = 'markdown' | 'json' | 'csv' | 'html' | ''

const kind = computed<TextPreviewKind>(() => {
  if (props.isNote) return 'markdown'
  const lower = props.path.toLowerCase()
  if (/\.(md|markdown|mdx)$/i.test(lower)) return 'markdown'
  if (/\.json$/i.test(lower)) return 'json'
  if (/\.(csv|tsv)$/i.test(lower)) return 'csv'
  if (/\.(html?|xhtml)$/i.test(lower)) return 'html'
  return ''
})

const markdownHtml = computed(() => (kind.value === 'markdown' ? renderMarkdown(props.content) : ''))

const jsonState = computed(() => {
  if (kind.value !== 'json') return { formatted: '', error: '' }
  try {
    const parsed = JSON.parse(props.content)
    return { formatted: JSON.stringify(parsed, null, 2), error: '' }
  } catch (e) {
    return { formatted: '', error: e instanceof Error ? e.message : 'Invalid JSON' }
  }
})

function parseDelimited(text: string, delimiter: string): string[][] {
  const rows: string[][] = []
  let row: string[] = []
  let field = ''
  let inQuotes = false
  const src = text.replace(/\r\n/g, '\n')
  for (let i = 0; i < src.length; i++) {
    const ch = src[i]
    if (inQuotes) {
      if (ch === '"' && src[i + 1] === '"') {
        field += '"'
        i++
      } else if (ch === '"') {
        inQuotes = false
      } else {
        field += ch
      }
    } else if (ch === '"') {
      inQuotes = true
    } else if (ch === delimiter) {
      row.push(field)
      field = ''
    } else if (ch === '\n') {
      row.push(field)
      if (row.some(cell => cell !== '')) rows.push(row)
      row = []
      field = ''
      if (rows.length >= 500) break
    } else {
      field += ch
    }
  }
  row.push(field)
  if (row.some(cell => cell !== '')) rows.push(row)
  return rows
}

const csvRows = computed(() => {
  if (kind.value !== 'csv') return []
  const delimiter = props.path.toLowerCase().endsWith('.tsv') ? '\t' : ','
  return parseDelimited(props.content, delimiter)
})
</script>

<template>
  <section class="text-file-preview" :aria-label="t('files.preview')">
    <div v-if="kind === 'markdown'" class="md-preview" v-html="markdownHtml || `<p class='md-empty'>${t('files.previewEmpty')}</p>`" />

    <div v-else-if="kind === 'json'" class="json-preview">
      <p v-if="jsonState.error" class="preview-parse-error" role="alert">{{ jsonState.error }}</p>
      <pre v-else><code>{{ jsonState.formatted }}</code></pre>
    </div>

    <div v-else-if="kind === 'csv'" class="csv-preview">
      <p v-if="!csvRows.length" class="md-empty">{{ t('files.previewEmpty') }}</p>
      <table v-else>
        <thead>
          <tr>
            <th v-for="(cell, idx) in csvRows[0]" :key="idx">{{ cell }}</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="(row, rIdx) in csvRows.slice(1)" :key="rIdx">
            <td v-for="(_, cIdx) in csvRows[0]" :key="cIdx">{{ row[cIdx] ?? '' }}</td>
          </tr>
        </tbody>
      </table>
    </div>

    <iframe
      v-else-if="kind === 'html'"
      class="html-sandbox-preview"
      sandbox=""
      :srcdoc="content"
      :title="path"
    />
  </section>
</template>

<style scoped>
.text-file-preview {
  flex: 1;
  min-height: 0;
  overflow: auto;
  background: var(--surface);
  color: var(--text);
}

.md-preview {
  padding: 14px 18px;
  font-size: 13px;
  line-height: 1.65;
  word-break: break-word;
}

.md-preview :deep(h1),
.md-preview :deep(h2),
.md-preview :deep(h3),
.md-preview :deep(h4) {
  margin: 14px 0 8px;
  line-height: 1.3;
  font-weight: 700;
}

.md-preview :deep(h1) { font-size: 1.45em; border-bottom: 1px solid var(--border); padding-bottom: 6px; }
.md-preview :deep(h2) { font-size: 1.25em; border-bottom: 1px solid var(--border); padding-bottom: 4px; }
.md-preview :deep(h3) { font-size: 1.1em; }
.md-preview :deep(p) { margin: 8px 0; }
.md-preview :deep(ul),
.md-preview :deep(ol) { margin: 8px 0; padding-left: 22px; }
.md-preview :deep(blockquote) {
  margin: 8px 0;
  padding: 6px 12px;
  border-left: 2px solid var(--border-strong, var(--border));
  background: var(--subtle);
  color: var(--muted);
}
.md-preview :deep(code) {
  font-family: var(--font-mono);
  font-size: 12px;
  padding: 1px 5px;
  border-radius: 4px;
  background: var(--tabs);
}
.md-preview :deep(pre) {
  margin: 10px 0;
  padding: 10px 12px;
  border-radius: 8px;
  background: var(--subtle);
  border: 1px solid var(--border);
  overflow-x: auto;
}
.md-preview :deep(pre code) { padding: 0; background: transparent; }
.md-preview :deep(table),
.csv-preview table {
  width: 100%;
  border-collapse: collapse;
  font-size: 12px;
  margin: 8px 0;
}
.md-preview :deep(th),
.md-preview :deep(td),
.csv-preview th,
.csv-preview td {
  border: 1px solid var(--border);
  padding: 5px 8px;
  text-align: left;
  vertical-align: top;
}
.md-preview :deep(th),
.csv-preview th {
  background: var(--subtle);
  font-weight: 600;
  position: sticky;
  top: 0;
}
.md-preview :deep(a) { color: var(--accent); text-decoration: underline; }
.md-empty { color: var(--muted); padding: 14px 16px; margin: 0; }

.json-preview {
  padding: 12px 16px;
}
.json-preview pre {
  margin: 0;
  font-family: var(--font-mono);
  font-size: 12px;
  line-height: 1.55;
  white-space: pre-wrap;
  word-break: break-word;
}
.preview-parse-error {
  margin: 0;
  padding: 8px 10px;
  border-radius: 6px;
  color: var(--danger-text, #be123c);
  background: var(--danger-bg, #fff1f2);
  border: 1px solid var(--danger-border, #fecdd3);
}

.csv-preview {
  padding: 10px 14px;
  overflow: auto;
}

.html-sandbox-preview {
  width: 100%;
  height: 100%;
  min-height: 180px;
  border: 0;
  background: #ffffff;
  display: block;
}
</style>
