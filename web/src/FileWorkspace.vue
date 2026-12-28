<script setup lang="ts">
import { msg, t, display, errorMessage } from './i18n'
import { machineConnectionKey } from './machine-connection'
import { onPageLeave } from './page-lifecycle'
import { connectionQuery } from './connection-query'
import { inject } from 'vue'
import { connectionErrorsKey } from './connection-errors'
import ChevronIcon from './ChevronIcon.vue'
import { randomID } from './random-id'
import { copyText } from './relay-access'
import { editorSession } from './editor-session'
import {
  ref,
  shallowRef,
  reactive,
  watch,
  onMounted,
  onBeforeUnmount,
  nextTick,
  computed,
} from 'vue'
import type { Target } from './api'
import { native, onDesktopEvent } from './desktop'
import {
  machineAPI,
  MachineError,
  parentPath,
  baseName,
  joinPath,
  errorText,
  type FileEntry,
  type Directory,
  type LocateResult,
  type FileContent,
} from './machine-api'
import { monaco, language } from './monaco'
import FilePreview from './FilePreview.vue'
import TextFilePreview from './TextFilePreview.vue'
import GenUIBlock from './genui/GenUIBlock.vue'
import './genui/genui.css'
import FileTreeNode from './FileTreeNode.vue'
import FileEntryIcon from './FileEntryIcon.vue'
import DecisionDialog from './DecisionDialog.vue'
import FileUploadDialog, { type UploadConfirmPayload } from './FileUploadDialog.vue'
import { useDecision } from './decision'
const props = defineProps<{
  target: Target
  workspaceKey: string
  theme: string
  showTree: boolean
  terminalConnected?: boolean
  workspaceActive?: boolean
}>()
const emit = defineEmits<{
  activity: [dirty: number, transferring: boolean]
  terminal: [path: string, newTerminal: boolean]
  openTerminal: []
  openEditor: []
  openTree: []
  dashboardSend: [prompt: string]
  dashboardFillTerminal: [command: string]
}>()
const isWorkspaceActive = computed(() => props.workspaceActive !== false)
const { decision, finish, ask } = useDecision()
const root = ref(''),
  selected = ref(''),
  childrenByPath = reactive<Record<string, FileEntry[]>>({}),
  expanded = reactive(new Set<string>()),
  loading = reactive(new Set<string>())
const systemRoot: FileEntry = {
  name: '/',
  path: '/',
  kind: 'directory',
  size: 0,
  modified: '',
}
const treeElement = ref<HTMLElement>()
const pathInput = ref('')
const pathInputElement = ref<HTMLInputElement>()
const pathError = ref('')
const jumpingPath = ref(false)
const deleting = ref(false)
const renaming = ref(false)
const directoryError = ref('')
const connectionErrors = inject(connectionErrorsKey)
watch(directoryError, message => {
  if (message) connectionErrors?.report('directory', message)
  else connectionErrors?.recover('directory')
})
interface PreviewDocument {
  path: string
  content: { mime: string; data: string } | null
  error: string
}
const previews = ref<PreviewDocument[]>([])
const lastOpenedDirectory = ref('')
const previewPath = ref('')
const previewExtensions = /\.(png|jpe?g|gif|webp|bmp|ico|svg|avif|pdf|mp3|wav|ogg|flac|m4a|mp4|webm|mov)$/i
const textPreviewExtensions = /\.(md|markdown|mdx|json|csv|tsv|html?|xhtml)$/i
const textPreviewPaths = reactive(new Set<string>())
const error = ref(''),
  note = ref(''),
  menu = ref<{ x: number; y: number; entry: FileEntry | null } | null>(null)
const tabMenu = ref<{ x: number; y: number; kind: 'doc' | 'preview'; path: string; isNote: boolean } | null>(null)
const menuElement = ref<HTMLElement>()
const tabMenuElement = ref<HTMLElement>()
const favoritesExpanded = ref(false)
const favorites = ref<FileEntry[]>([]),
  favoriteKey = `ssh-gateway:favorites:${props.target.id}`
const uploadDialogOpen = ref(false),
  uploadDirectory = ref(''),
  uploadExistingNames = ref<string[]>([])
let uploadListPromise: Promise<string[]> | null = null
const transfer = ref<{ label: string; progress: number } | null>(null)
let transferCancel: (() => void) | undefined
let controller = new AbortController()
let noteController = new AbortController()
const sharedConnection = inject(machineConnectionKey)
const sharedID = () => sharedConnection?.value || ''
const directoryKey = `ssh-gateway:last-directory:${props.target.id}`
const directoryCookie = `ssh-gateway-directory-${encodeURIComponent(props.target.id)}`
function savedDirectory() {
 try {
  const cookie = document.cookie.split('; ').find(value => value.startsWith(directoryCookie + '='))?.slice(directoryCookie.length + 1)
  const path = (cookie ? decodeURIComponent(cookie) : localStorage.getItem(directoryKey)) || '/'
  return path.startsWith('/') ? path : '/'
 } catch { return '/' }
}
function rememberDirectory(path: string) {
 try { localStorage.setItem(directoryKey, path) } catch {}
 if (path.length < 2000) document.cookie = `${directoryCookie}=${encodeURIComponent(path)}; Path=/; Max-Age=31536000; SameSite=Strict`
}
async function listWithFallback(path: string, fallback: boolean): Promise<Directory> {
 for (;;) {
  try { return await call<Directory>({ op: 'list', path }) }
  catch (error) {
   if (!fallback || !(error instanceof MachineError) || error.status !== 404 || !path || path === '/') throw error
   delete childrenByPath[path]
   expanded.delete(path)
   path = parentPath(path)
   delete childrenByPath[path]
  }
 }
}
function refreshCurrentDirectory() { return navigate(lastOpenedDirectory.value || root.value || savedDirectory(), true, true) }

let requestedPath = ''
const resolvedPaths = new Map<string, string>()
let directoryEpoch = 0,
  disposed = false
interface Document {
  path: string
  model: monaco.editor.ITextModel
  saved: string
  version: string
  view: monaco.editor.ICodeEditorViewState | null
  subscription: monaco.IDisposable
  saving: boolean
  local?: boolean
  loaded?: boolean
  refreshing?: boolean
  location?: string
}
const documents = shallowRef<Document[]>([]),
  activePath = ref(''),
  revision = ref(0),
  editorElement = ref<HTMLElement>()
let editor: monaco.editor.IStandaloneCodeEditor | undefined
const pending = new Map<string, Promise<void>>()
const rememberedEditor = editorSession(props.workspaceKey)
let restoringTabs = false, tabsRestored = false
let tabSelection = 0
function rememberTabs() {
  if (disposed || restoringTabs || !tabsRestored) return
  rememberedEditor.write({
    files: [
      ...documents.value.filter(doc => !doc.local).map(doc => ({ path: doc.path, preview: false })),
      ...previews.value.map(doc => ({ path: doc.path, preview: true })),
    ].slice(0, 50),
    active: previewPath.value || activePath.value,
  })
}
watch(() => [documents.value.map(doc => doc.path), previews.value.map(doc => doc.path), activePath.value, previewPath.value], rememberTabs, { deep: true })
async function restoreTabs() {
  if (!editor || !sharedID() || restoringTabs || tabsRestored || disposed) return
  restoringTabs = true
  const connection = sharedID(), requested = requestedPath, selection = tabSelection
  const stored = rememberedEditor.read()
  try {
    for (const file of stored.files) {
      if (disposed || connection !== sharedID()) return
      await open({ name: baseName(file.path), path: file.path, kind: 'file', size: 0, modified: '' }, { background: true, restoring: true, preview: file.preview })
    }
    if (disposed || connection !== sharedID()) return
    tabsRestored = true
    // A user selecting another tab while files load takes precedence over restoration.
    if (requestedPath === requested && tabSelection === selection) {
      const preview = previews.value.find(doc => doc.path === stored.active)
      const document = documents.value.find(doc => doc.path === stored.active)
      if (preview) activatePreview(preview)
      else if (document) activate(document)
    }
  } finally {
    restoringTabs = false
    rememberTabs()
    if (!disposed && sharedID() && connection !== sharedID()) void restoreTabs()
  }
}
const active = computed(() =>
  documents.value.find((d) => d.path === activePath.value),
)
const dirtyCount = computed(() => {
  revision.value
  return documents.value.filter((d) => d.model.getValue() !== d.saved).length
})
function dirty(d: Document) {
  revision.value
  return d.model.getValue() !== d.saved
}
watch(
  [dirtyCount, transfer],
  () => emit('activity', dirtyCount.value, !!transfer.value),
  { immediate: true },
)
function call<T>(body: unknown) {
  if (!sharedID()) return Promise.reject(new Error(msg('text.01f6e4f38c77')))
  return machineAPI<T>(props.target.id, 'files', body, controller.signal, sharedID())
}
// 系统树始终以 / 为根，当前目录只决定定位和空白处文件操作的目标。
async function expandAncestorsAndApply(
  target: Directory,
  epoch: number,
  options: { reveal?: boolean; selectedPath?: string } = {},
): Promise<boolean> {
  const ancestors = ['/']
  let cursor = ''
  for (const part of target.path.split('/').filter(Boolean)) {
    cursor += '/' + part
    ancestors.push(cursor)
  }
  const directories: { ancestor: string; data: Directory | null }[] = []
  for (const ancestor of ancestors) {
    if (disposed || epoch !== directoryEpoch || controller.signal.aborted) return false
    const data =
      ancestor === target.path
        ? target
        : childrenByPath[ancestor]
          ? null
          : await call<Directory>({ op: 'list', path: ancestor })
    if (disposed || epoch !== directoryEpoch || controller.signal.aborted) return false
    directories.push({ ancestor, data })
  }
  for (const { ancestor, data } of directories) {
    if (data) childrenByPath[ancestor] = data.entries
    expanded.add(ancestor)
  }
  lastOpenedDirectory.value = target.path
  root.value = target.path
  rememberDirectory(target.path)
  selected.value = options.selectedPath || target.path
  if (options.reveal ?? true) await revealSelected()
  return true
}
async function navigate(path = '/', reveal = true, fallback = false) {
  const epoch = ++directoryEpoch
  directoryError.value = ''
  pathError.value = ''
  jumpingPath.value = false
  loading.add('$root')
  try {
    const target = await listWithFallback(path, fallback)
    if (epoch !== directoryEpoch) return
    const applied = await expandAncestorsAndApply(target, epoch, { reveal })
    if (applied) pathInput.value = target.path
  } catch (e) {
    if (!disposed && epoch === directoryEpoch)
      directoryError.value = errorText(e)
  } finally {
    if (epoch === directoryEpoch) loading.delete('$root')
  }
}
function resetPathInput() {
  pathInput.value = root.value || ''
  pathError.value = ''
  pathInputElement.value?.blur()
}
async function jumpToPath() {
  if (!sharedID()) return
  const raw = pathInput.value.trim()
  pathError.value = ''
  if (!raw) {
    pathInput.value = root.value || ''
    return
  }
  const isWindowsDrivePath = /^[a-zA-Z]:([\\/].*)?$/.test(raw)
  if (
    raw.includes('\0') ||
    raw.length > 4096 ||
    (raw !== '~' && !raw.startsWith('~/') && !raw.startsWith('/') && !isWindowsDrivePath)
  ) {
    pathError.value = msg('files.invalidJumpPath')
    return
  }
  const epoch = ++directoryEpoch
  jumpingPath.value = true
  loading.add('$root')
  try {
    const result = await call<LocateResult>({ op: 'locate', path: raw })
    if (disposed || epoch !== directoryEpoch) return
    const targetPath =
      result.kind === 'directory' ? result.path : result.target || result.path
    const applied = await expandAncestorsAndApply(
      { path: result.path, entries: result.entries },
      epoch,
      { reveal: true, selectedPath: targetPath },
    )
    if (!applied) return
    pathInput.value = result.path
    if (result.kind !== 'directory' && result.target) {
      const entry = result.entries.find((item) => item.path === result.target) || {
        name: baseName(result.target),
        path: result.target,
        kind: result.kind,
        size: 0,
        modified: '',
      }
      await open(entry)
    }
  } catch (e) {
    if (
      !disposed &&
      epoch === directoryEpoch &&
      !(e instanceof DOMException && e.name === 'AbortError')
    ) {
      pathError.value = errorText(e)
    }
  } finally {
    if (epoch === directoryEpoch) {
      loading.delete('$root')
      jumpingPath.value = false
    }
  }
}
watch(root, (next) => {
  if (document.activeElement !== pathInputElement.value) pathInput.value = next
  pathError.value = ''
})
async function revealSelected() {
  await nextTick()
  treeElement.value
    ?.querySelector('.tree-row.selected')
    ?.scrollIntoView({ block: 'nearest' })
}
function selectEntry(entry: FileEntry) {
  selected.value = entry.path
  root.value = entry.kind === 'directory' ? entry.path : parentPath(entry.path)
  pathInput.value = root.value
  pathError.value = ''
  rememberDirectory(root.value)
}
async function toggle(entry: FileEntry) {
  selectEntry(entry)
  if (expanded.has(entry.path)) {
    expanded.delete(entry.path)
    return
  }
  lastOpenedDirectory.value = entry.path
  expanded.add(entry.path)
  if (childrenByPath[entry.path] || loading.has(entry.path)) return
  loading.add(entry.path)
  directoryError.value = ''
  const epoch = directoryEpoch
  try {
    const data = await call<Directory>({ op: 'list', path: entry.path })
    if (epoch === directoryEpoch) childrenByPath[entry.path] = data.entries
  } catch (e) {
    if (epoch === directoryEpoch) {
      directoryError.value = errorText(e)
      expanded.delete(entry.path)
    }
  } finally {
    loading.delete(entry.path)
  }
}
async function refreshDirectory(path: string) {
  const epoch = directoryEpoch
  loading.add(path)
  try {
    const data = await call<Directory>({ op: 'list', path })
    if (epoch === directoryEpoch) childrenByPath[path] = data.entries
  } finally { loading.delete(path) }
}
let favoriteQueue = Promise.resolve()
function updateFavorites(op: 'read' | 'add' | 'remove' | 'import', entries: FileEntry[] = []) {
  const task = favoriteQueue.then(async () => {
    const result = await machineAPI<FileEntry[]>(props.target.id, 'favorites', {
      op, entries: entries.map(({ path, kind }) => ({ path, kind })),
    }, noteController.signal)
    if (!disposed) favorites.value = result
  })
  favoriteQueue = task.catch(() => {})
  return task
}
async function favorite(entry: FileEntry) {
  try {
    await favoriteQueue
    await updateFavorites(favorites.value.some(f => f.path === entry.path) ? 'remove' : 'add', [entry])
  } catch (e) { if (!disposed) error.value = errorText(e) }
}
async function loadFavorites() {
  try {
    await updateFavorites('read')
    let stored: unknown
    try { stored = JSON.parse(localStorage.getItem(favoriteKey) || '[]') } catch { return }
    if (!Array.isArray(stored)) return
    const legacy = stored.filter(e => typeof e?.path === 'string' && e.path.startsWith('/') && ['file', 'directory', 'link'].includes(e.kind))
    if (legacy.length) await updateFavorites('import', legacy)
    // Keep the old copy on failure, so migration can be retried safely.
    localStorage.removeItem(favoriteKey)
  } catch (e) { if (!disposed) error.value = errorText(e) }
}
async function locate(entry: FileEntry) {
  await navigate(
    entry.kind === 'directory' ? entry.path : parentPath(entry.path),
  )
  if (directoryError.value) return
  selected.value = entry.path
  await revealSelected()
  if (entry.kind !== 'directory') await open(entry)
}
function context(event: MouseEvent, entry: FileEntry | null) {
  tabMenu.value = null
  selected.value = entry?.path || ''
  menu.value = {
    x: Math.min(event.clientX, window.innerWidth - 220),
    y: Math.max(52, Math.min(event.clientY, window.innerHeight - 410)),
    entry,
  }
  void nextTick(() => {
    const bounds = menuElement.value?.getBoundingClientRect()
    if (!menu.value || !bounds) return
    menu.value.x = Math.max(8, Math.min(menu.value.x, window.innerWidth - bounds.width - 8))
    menu.value.y = Math.max(8, Math.min(menu.value.y, window.innerHeight - bounds.height - 8))
  })
}
function openTabMenu(event: MouseEvent, target: { kind: 'doc' | 'preview'; path: string; isNote: boolean }) {
  menu.value = null
  tabMenu.value = {
    x: Math.min(event.clientX, window.innerWidth - 210),
    y: Math.max(48, Math.min(event.clientY, window.innerHeight - 160)),
    ...target,
  }
  void nextTick(() => {
    const bounds = tabMenuElement.value?.getBoundingClientRect()
    if (!tabMenu.value || !bounds) return
    tabMenu.value.x = Math.max(8, Math.min(tabMenu.value.x, window.innerWidth - bounds.width - 8))
    tabMenu.value.y = Math.max(8, Math.min(tabMenu.value.y, window.innerHeight - bounds.height - 8))
  })
}
function hideMenu() {
  menu.value = null
  tabMenu.value = null
}
function canTextPreviewDoc(doc: Document | undefined): boolean {
  if (!doc) return false
  return !!doc.local || textPreviewExtensions.test(doc.path)
}
const canTextPreviewActive = computed(() => {
  if (previewPath.value || !active.value) return false
  return canTextPreviewDoc(active.value)
})
const activeTextPreviewOn = computed(() => {
  if (!canTextPreviewActive.value || !active.value) return false
  return textPreviewPaths.has(active.value.path)
})
const tabMenuDoc = computed(() => {
  if (!tabMenu.value || tabMenu.value.kind !== 'doc') return undefined
  return documents.value.find(d => d.path === tabMenu.value!.path)
})
const tabMenuCanTogglePreview = computed(() => {
  return canTextPreviewDoc(tabMenuDoc.value)
})
const tabMenuPreviewOn = computed(() => {
  if (!tabMenu.value || !tabMenuCanTogglePreview.value) return false
  return textPreviewPaths.has(tabMenu.value.path)
})
const activeTextContent = computed(() => {
  void revision.value
  return active.value?.model.getValue() ?? ''
})
function extractGenUICode(raw: string): string {
  const trimmed = raw.trim()
  if (!trimmed) return ''
  const fenced = trimmed.match(/^```(?:ui)?[ \t]*\r?\n([\s\S]*?)\r?\n```$/i)
  return fenced ? fenced[1].trim() : trimmed
}
const activeLocalDashboardCode = computed(() => {
  if (!active.value?.local) return ''
  return extractGenUICode(activeTextContent.value)
})
watch(isWorkspaceActive, visible => {
  if (visible) {
    void nextTick(() => editor?.layout())
  }
})
function toggleTextPreview() {
  if (!active.value || !canTextPreviewActive.value) return
  if (textPreviewPaths.has(active.value.path)) {
    textPreviewPaths.delete(active.value.path)
    void nextTick(() => editor?.layout())
  } else {
    textPreviewPaths.add(active.value.path)
  }
}
function refreshTabFromMenu() {
  const doc = tabMenuDoc.value
  tabMenu.value = null
  if (!doc || doc.saving || doc.refreshing) return
  activate(doc)
  emit('openEditor')
  void refreshDocument(doc)
}
function toggleTextPreviewFromTabMenu() {
  const current = tabMenu.value
  tabMenu.value = null
  if (!current || current.kind !== 'doc') return
  const doc = documents.value.find(d => d.path === current.path)
  if (!doc || !canTextPreviewDoc(doc)) return
  activate(doc)
  emit('openEditor')
  if (textPreviewPaths.has(doc.path)) {
    textPreviewPaths.delete(doc.path)
    void nextTick(() => editor?.layout())
  } else {
    textPreviewPaths.add(doc.path)
  }
}
const tabMenuHasOthers = computed(() => {
  if (!tabMenu.value) return false
  const keepPath = tabMenu.value.path
  const otherDocs = documents.value.some(d => !d.local && !(tabMenu.value!.kind === 'doc' && d.path === keepPath))
  const otherPreviews = previews.value.some(p => !(tabMenu.value!.kind === 'preview' && p.path === keepPath))
  return otherDocs || otherPreviews
})
const tabMenuHasAnyClosable = computed(() => {
  return documents.value.some(d => !d.local) || previews.value.length > 0
})
async function copyPathFromTabMenu() {
  const current = tabMenu.value
  tabMenu.value = null
  if (!current || current.isNote) return
  let copied = false
  if (navigator.clipboard?.writeText) {
    try {
      await navigator.clipboard.writeText(current.path)
      copied = true
    } catch {
      // Fall back to textarea selection copy when clipboard permission is unavailable (e.g., plain HTTP LAN).
    }
  }
  if (!copied) {
    try {
      const ta = document.createElement('textarea')
      ta.value = current.path
      ta.setAttribute('readonly', '')
      ta.style.position = 'fixed'
      ta.style.opacity = '0'
      document.body.appendChild(ta)
      ta.select()
      copied = document.execCommand('copy')
      ta.remove()
    } catch {
      copied = false
    }
  }
  if (copied) {
    note.value = msg('files.pathCopied', [current.path])
  } else {
    error.value = msg('files.copyPathFailed')
  }
}
async function revealInTreeFromTabMenu() {
  const current = tabMenu.value
  tabMenu.value = null
  if (!current || current.isNote) return
  emit('openTree')
  const raw = current.path
  const epoch = ++directoryEpoch
  loading.add('$root')
  try {
    const result = await call<LocateResult>({ op: 'locate', path: raw })
    if (disposed || epoch !== directoryEpoch) return
    const targetPath = result.kind === 'directory' ? result.path : result.target || result.path
    const applied = await expandAncestorsAndApply(
      { path: result.path, entries: result.entries },
      epoch,
      { reveal: true, selectedPath: targetPath },
    )
    if (applied) {
      pathInput.value = result.path
      return
    }
  } catch {
    // Fall back to highlighting the entry in the already loaded tree.
  } finally {
    if (epoch === directoryEpoch) loading.delete('$root')
  }
  if (!disposed) {
    selected.value = raw
    await revealSelected()
  }
}
async function closeCurrentFromTabMenu() {
  const current = tabMenu.value
  tabMenu.value = null
  if (!current || current.isNote) return
  if (current.kind === 'preview') {
    const p = previews.value.find(item => item.path === current.path)
    if (p) closePreview(p)
    return
  }
  const d = documents.value.find(item => item.path === current.path)
  if (d) await closeDoc(d)
}
async function closeOtherTabsFromMenu() {
  const current = tabMenu.value
  tabMenu.value = null
  if (!current) return
  for (const p of [...previews.value]) {
    if (current.kind === 'preview' && p.path === current.path) continue
    closePreview(p)
  }
  for (const d of [...documents.value]) {
    if (d.local) continue
    if (current.kind === 'doc' && d.path === current.path) continue
    await closeDoc(d)
  }
  if (current.kind === 'preview') {
    const p = previews.value.find(item => item.path === current.path)
    if (p) activatePreview(p)
  } else {
    const d = documents.value.find(item => item.path === current.path)
    if (d) activate(d)
  }
}
async function closeAllFileTabsFromMenu() {
  tabMenu.value = null
  for (const p of [...previews.value]) closePreview(p)
  for (const d of [...documents.value]) {
    if (d.local) continue
    await closeDoc(d)
  }
  const noteDoc = documents.value.find(d => d.local)
  if (noteDoc) activate(noteDoc)
}
function activate(d: Document) {
  ++tabSelection
  previewPath.value = ''
  if (!d.local) lastOpenedDirectory.value = parentPath(d.path)
  requestedPath = d.path
  if (active.value && editor) active.value.view = editor.saveViewState()
  activePath.value = d.path
  editor?.setModel(d.model)
  editor?.updateOptions({ readOnly: !!d.local && !d.loaded })
  if (d.view) editor?.restoreViewState(d.view)
  editor?.focus()
}
function activatePreview(doc: PreviewDocument) {
  ++tabSelection
  if (!previewPath.value && active.value && editor) active.value.view = editor.saveViewState()
  requestedPath = doc.path
  previewPath.value = doc.path
  lastOpenedDirectory.value = parentPath(doc.path)
  error.value = ''
  note.value = ''
}
function closePreview(doc: PreviewDocument) {
  const index = previews.value.indexOf(doc)
  previews.value = previews.value.filter(item => item !== doc)
  if (previewPath.value !== doc.path) return
  const next = previews.value[Math.min(index, previews.value.length - 1)]
  if (next) activatePreview(next)
  else {
    previewPath.value = ''
    if (active.value) activate(active.value)
    else requestedPath = ''
  }
}
function documentName(doc: Document) {
  return doc.local ? msg('text.b778e307964f') : baseName(doc.path)
}
function documentCall<T>(doc: Document, body: Record<string, unknown>) {
  return doc.local
    ? machineAPI<T>(props.target.id, 'notes', body, noteController.signal)
    : call<T>({ ...body, path: doc.path })
}
async function refreshDocument(doc = active.value, confirmed = false) {
  if (!doc || doc.saving || doc.refreshing) return
  if (dirty(doc) && !confirmed) {
    const answer = await ask({
      title: msg('text.adea6b99fe8d'),
      message: msg('text.3da3b2883854', [documentName(doc)]),
      choices: [msg('text.847fc4ef7be9')],
    })
    if (answer.choice !== 0 || disposed) return
  }
  const localVersion = doc.model.getAlternativeVersionId()
  doc.refreshing = true
  revision.value++
  error.value = ''
  note.value = ''
  try {
    const data = await documentCall<FileContent>(doc, { op: 'read' })
    if (disposed || doc.model.isDisposed()) return
    if (doc.model.getAlternativeVersionId() !== localVersion) {
      error.value = msg('text.f073032be03a')
      return
    }
    doc.model.setValue(data.content)
    doc.saved = data.content
    doc.version = data.version
    doc.location = doc.local ? undefined : data.path
    doc.loaded = true
    if (active.value === doc) editor?.updateOptions({ readOnly: false })
  } catch (e) {
    if (!disposed) error.value = errorText(e)
  } finally {
    doc.refreshing = false
    revision.value++
  }
}
function openLocalNote() {
  const model = monaco.editor.createModel(
    '',
    'javascript',
    monaco.Uri.from({
      scheme: 'local-note',
      authority: props.target.id,
      path: '/note.md',
    }),
  )
  const doc: Document = {
    path: 'local-note:note.md',
    local: true,
    loaded: false,
    model,
    saved: '',
    version: '',
    view: null,
    saving: false,
    subscription: model.onDidChangeContent(() => revision.value++),
  }
  textPreviewPaths.add(doc.path)
  documents.value = [doc, ...documents.value]
  activate(doc)
  void refreshDocument(doc)
}
async function open(entry: FileEntry, options: { background?: boolean; restoring?: boolean; preview?: boolean } = {}) {
  if (entry.kind === 'directory') {
    await navigate(entry.path)
    return
  }
  if (!options.background && !options.restoring) emit('openEditor')
  if (!options.background) lastOpenedDirectory.value = parentPath(entry.path)
  if (options.preview ?? previewExtensions.test(entry.path)) {
    let doc = previews.value.find(item => item.path === entry.path)
    if (doc) { if (!options.background) activatePreview(doc); return }
    previews.value.push({ path: entry.path, content: null, error: '' })
    doc = previews.value[previews.value.length - 1]!
    if (!options.background) activatePreview(doc)
    try {
      const result = await call<{ path: string; mime: string; data: string }>({ op: 'preview', path: entry.path })
      if (!disposed && previews.value.includes(doc)) doc.content = result
    } catch (e) {
      if (!disposed && previews.value.includes(doc)) {
        if (options.restoring) closePreview(doc)
        else doc.error = errorText(e)
      }
    }
    return
  }
  if (!options.background) {
    previewPath.value = ''
    requestedPath = entry.path
  }
  const existing = documents.value.find(
    (d) => d.path === (resolvedPaths.get(entry.path) || entry.path),
  )
  if (existing) {
    if (!options.background) activate(existing)
    return
  }
  if (pending.has(entry.path)) {
    await pending.get(entry.path)
    const loaded = documents.value.find(
      (d) => d.path === (resolvedPaths.get(entry.path) || entry.path),
    )
    if (loaded && !options.background && requestedPath === entry.path) activate(loaded)
    return
  }
  const task = (async () => {
    error.value = ''
    try {
      const data = await call<FileContent>({ op: 'read', path: entry.path })
      if (disposed) return
      resolvedPaths.set(entry.path, data.path)
      const duplicate = documents.value.find((d) => d.path === data.path)
      if (duplicate) {
        if (!options.background && requestedPath === entry.path) activate(duplicate)
        return
      }
      const model = monaco.editor.createModel(
        data.content,
        language(data.path),
        monaco.Uri.from({
          scheme: 'ssh',
          authority: props.target.id,
          path: data.path,
          // Keep model identities unique so path changes can preserve undo history.
          query: randomID(),
        }),
      )
      const doc: Document = {
        path: data.path,
        model,
        saved: data.content,
        version: data.version,
        view: null,
        subscription: model.onDidChangeContent(() => revision.value++),
        saving: false,
      }
      documents.value = [...documents.value, doc]
      if (textPreviewExtensions.test(data.path)) textPreviewPaths.add(data.path)
      if (!options.background && requestedPath === entry.path) activate(doc)
      revision.value++
    } catch (e) {
      if (options.restoring) return
      error.value = errorText(e)
      if (e instanceof MachineError && [413, 422].includes(e.status)) {
        const result = await ask({
          title: msg('text.bfa12df5657d'),
          message: error.value,
          choices: [msg('text.3926d1bb98be')],
        })
        if (result.choice === 0) await download(entry.path)
      }
    }
  })()
  pending.set(entry.path, task)
  try {
    await task
  } finally {
    pending.delete(entry.path)
  }
}
async function save(doc = active.value, overwrite = false): Promise<boolean> {
  if (!doc || doc.saving || doc.refreshing || (doc.local && !doc.loaded))
    return false
  doc.saving = true
  revision.value++
  const content = doc.model.getValue()
  error.value = ''
  try {
    const result = await documentCall<{ version: string }>(doc, {
      op: 'write',
      content,
      version: doc.version,
      overwrite,
    })
    doc.saved = content
    doc.version = result.version
    note.value = ''
    return true
  } catch (e) {
    error.value = errorText(e)
    if (e instanceof MachineError && e.status === 409) {
      doc.saving = false
      const answer = await ask({
        title: msg('text.12e5b9314b5f'),
        message: msg('text.51ae249cc93d', [documentName(doc)]),
        choices: [
          doc.local ? msg('text.57b9d705ba84') : msg('text.7d1a1268f196'),
          msg('text.e6acc7ea5d68'),
        ],
      })
      if (answer.choice === 0) return await save(doc, true)
      if (answer.choice === 1) {
        await refreshDocument(doc, true)
      }
    }
    return false
  } finally {
    doc.saving = false
    revision.value++
  }
}
function disposeDoc(doc: Document) {
  const index = documents.value.indexOf(doc)
  documents.value = documents.value.filter((d) => d !== doc)
  textPreviewPaths.delete(doc.path)
  if (activePath.value === doc.path) {
    editor?.setModel(null)
    activePath.value = ''
    const next = documents.value[Math.min(index, documents.value.length - 1)]
    if (next) activate(next)
  }
  doc.subscription.dispose()
  doc.model.dispose()
  revision.value++
}
async function closeDoc(doc: Document) {
  if (doc.local || doc.saving || doc.refreshing) return
  if (dirty(doc)) {
    const answer = await ask({
      title: msg('text.493941a2b199'),
      message: doc.path,
      choices: [msg('text.ed8bcd6d9ed6'), msg('text.0711cc459572')],
    })
    if (answer.choice < 0) return
    if (answer.choice === 0 && (!(await save(doc)) || dirty(doc))) return
  }
  disposeDoc(doc)
}
async function create(directory: boolean, destination: string) {
  const result = await ask({
    title: directory ? msg('text.84244abc71de') : msg('text.6ddd1eaccab1'),
    message: msg('text.82220682a6fa', [destination]),
    choices: [msg('text.50ef2f4cf6a4')],
    input: '',
  })
  if (result.choice < 0) return
  const name = result.text.trim()
  if (!name || name === '.' || name === '..' || /[\/\0]/.test(name)) {
    error.value = msg('text.c39d8e23e029')
    return
  }
  try {
    await call({ op: 'create', path: joinPath(destination, name), directory })
    await refreshDirectory(destination)
  } catch (e) {
    error.value = errorText(e)
  }
}
async function copyEntry(entry: FileEntry, fullPath: boolean) {
  error.value = ''
  try {
    await copyText(fullPath ? entry.path : entry.name)
    note.value = msg(fullPath ? 'files.pathCopied' : 'files.nameCopied')
  } catch (e) { error.value = errorText(e) }
}
async function rename(entry: FileEntry) {
  if (entry.path === '/' || deleting.value || renaming.value || !sharedID()) return
  const within = (path: string) => path === entry.path || path.startsWith(entry.path + '/')
  const affected = documents.value.filter(doc => !doc.local && !entry.link && within(doc.path))
  if (affected.some(doc => doc.saving || doc.refreshing) || [...pending.keys()].some(within) || previews.value.some(doc => within(doc.path) && !doc.content && !doc.error)) {
    error.value = msg('files.renameBusy')
    return
  }
  const answer = await ask({ title: msg('files.rename'), message: entry.path, input: entry.name, choices: [msg('files.rename')] })
  if (answer.choice < 0 || answer.text === entry.name) return
  const name = answer.text
  if (!name.trim() || name === '.' || name === '..' || /[\/\0]/.test(name)) {
    error.value = msg('text.c39d8e23e029')
    return
  }
  renaming.value = true
  error.value = ''
  try {
    const result = await call<{ path: string }>({ op: 'rename', path: entry.path, name })
    const moved = (path: string) => within(path) ? result.path + path.slice(entry.path.length) : path
    // Invalidate responses for old paths, but keep already loaded subtrees expanded.
    ++directoryEpoch
    for (const path of loading) if (!childrenByPath[path]) expanded.delete(path)
    loading.clear()
    const cached = Object.entries(childrenByPath)
    for (const path of Object.keys(childrenByPath)) delete childrenByPath[path]
    for (const [path, entries] of cached) childrenByPath[moved(path)] = entries.map(item => ({ ...item, path: moved(item.path), name: baseName(moved(item.path)) }))
    const expandedPaths = [...expanded]
    expanded.clear()
    for (const path of expandedPaths) expanded.add(moved(path))
    for (const doc of affected) {
      doc.path = moved(doc.path)
      if (doc.location) doc.location = moved(doc.location)
      monaco.editor.setModelLanguage(doc.model, language(doc.path))
    }
    documents.value = [...documents.value]
    previews.value = previews.value.map(doc => ({ ...doc, path: moved(doc.path) }))
    if (!entry.link) activePath.value = moved(activePath.value)
    previewPath.value = moved(previewPath.value)
    requestedPath = moved(requestedPath)
    const aliases = [...resolvedPaths]
    resolvedPaths.clear()
    for (const [path, resolved] of aliases) resolvedPaths.set(moved(path), entry.link ? resolved : moved(resolved))
    selected.value = moved(selected.value)
    root.value = moved(root.value)
    lastOpenedDirectory.value = moved(lastOpenedDirectory.value)
    rememberDirectory(root.value)
    revision.value++
    note.value = msg('files.renamed')
    await refreshDirectory(parentPath(result.path))
    const oldFavorites = favorites.value.filter(item => within(item.path))
    if (oldFavorites.length) {
      // Add the replacements first, so a failed favorites update does not lose saved entries.
      await updateFavorites('add', oldFavorites.map(item => ({ ...item, path: moved(item.path) })))
      await updateFavorites('remove', oldFavorites)
    }
  } catch (e) { error.value = errorText(e) }
  finally { renaming.value = false }
}
async function remove(entry: FileEntry) {
  if (entry.path === '/' || !sharedID() || deleting.value || renaming.value) return
  const affected = documents.value.filter(
    (d) =>
      !d.local &&
      !entry.link &&
      (d.path === entry.path || d.path.startsWith(entry.path + '/')),
  )
  if (affected.some((d) => d.saving)) {
    error.value = msg('text.506b31a8e621')
    return
  }
  const answer = await ask({
    title: msg('text.b5b5231a4d76') + (entry.kind === 'directory' ? msg('text.52daa71ebc31') : msg('text.39932f24fe11')),
    message: `${entry.path}${entry.link ? msg('text.d5bb882a1961') : entry.kind === 'directory' ? msg('text.37278acec02d') : ''}${affected.some((d) => dirty(d)) ? msg('text.0bc92eb653c7') : ''}`,
    choices: [msg('text.a3ea3c17b401')],
  })
  if (answer.choice < 0) return
  deleting.value = true
  error.value = ''
  try {
    await call({ op: 'delete', path: entry.path })
    const withinDeleted = (path: string) => path === entry.path || path.startsWith(entry.path + '/')
    // Ignore directory responses started before deletion and discard stale subtrees.
    ++directoryEpoch
    loading.clear()
    for (const path of Object.keys(childrenByPath)) {
      if (withinDeleted(path)) delete childrenByPath[path]
    }
    for (const path of expanded) if (withinDeleted(path)) expanded.delete(path)
    for (const [path, resolved] of resolvedPaths) {
      if (withinDeleted(path) || (!entry.link && withinDeleted(resolved))) resolvedPaths.delete(path)
    }
    affected.forEach(disposeDoc)
    for (const doc of [...previews.value]) if (withinDeleted(doc.path)) closePreview(doc)
    const parent = parentPath(entry.path)
    if (withinDeleted(selected.value)) selected.value = parent
    if (withinDeleted(root.value)) {
      root.value = parent
      rememberDirectory(parent)
    }
    if (withinDeleted(lastOpenedDirectory.value)) lastOpenedDirectory.value = parent
    await refreshDirectory(parent)
    await updateFavorites('remove', favorites.value.filter(
      f => withinDeleted(f.path),
    ))
  } catch (e) {
    error.value = errorText(e)
  } finally {
    deleting.value = false
  }
}
async function menuAction(action: string) {
  const item = menu.value?.entry
  const destination =
    item?.kind === 'directory'
      ? item.path
      : item
        ? parentPath(item.path)
        : root.value
  hideMenu()
  if (!destination) return
  if (action === 'new-terminal' || action === 'enter-directory') emit('terminal', destination, action === 'new-terminal')
  if (action === 'favorite' && item) favorite(item)
  if (action === 'open' && item) await open(item)
  if (action === 'download' && item) await download(item.path)
  if (action === 'copy-name' && item) await copyEntry(item, false)
  if (action === 'copy-path' && item) await copyEntry(item, true)
  if (action === 'rename' && item) await rename(item)
  if (action === 'delete' && item) await remove(item)
  if (action === 'file' || action === 'directory')
    await create(action === 'directory', destination)
  if (action === 'refresh')
    try {
      directoryError.value = ''
      await refreshDirectory(destination)
    } catch (e) {
      directoryError.value = errorText(e)
    }
  if (action === 'upload') {
    if (transfer.value) return
    uploadDirectory.value = destination
    if (native) await nativeTransfer('upload', destination)
    else await openUploadDialog(destination)
  }
}
async function nativeTransfer(mode: 'upload' | 'download', path: string) {
  if (transfer.value) return
  const id = randomID()
  transfer.value = {
    label: mode === 'upload' ? msg('text.bb5caa9c5976') : msg('text.3926d1bb98be'),
    progress: 0,
  }
  transferCancel = () => {
    void native!.CancelWork(id)
  }
  const off = onDesktopEvent('file-progress', (event) => {
    if (event.id === id && transfer.value)
      transfer.value.progress = Number(event.data) || 0
  })
  let askingOverwrite = false
  const offConfirm = onDesktopEvent('file:confirm-overwrite', async event => {
    if (event.id !== id) return
    askingOverwrite = true
    const answer = await ask({ title: msg('text.e64e8419ca18'), message: event.data || path, choices: [msg('text.e4b715a60c85')] })
    askingOverwrite = false
    await native!.ConfirmOverwrite(id, answer.choice === 0).catch(e => { error.value = errorText(e) })
  })
  try {
    await native!.TransferFileConnection(id, props.target.id, mode, path, connectionQuery(props.target.id, '', sharedID()))
    note.value = msg('text.305eef7a84a9')
    if (mode === 'upload') await refreshDirectory(path)
  } catch (e) {
    error.value = errorText(e)
  } finally {
    offConfirm()
    if (askingOverwrite) finish(-1, '')
    off()
    transfer.value = null
    transferCancel = undefined
  }
}
async function openUploadDialog(destination: string) {
  uploadDirectory.value = destination
  uploadExistingNames.value = (childrenByPath[destination] || []).map((e) => e.name)
  uploadDialogOpen.value = true
  uploadListPromise = call<Directory>({ op: 'list', path: destination })
    .then((data) => {
      const names = data.entries.map((e) => e.name)
      if (uploadDirectory.value === destination) uploadExistingNames.value = names
      return names
    })
    .catch(() => uploadExistingNames.value)
}
async function uploadFiles(payload: UploadConfirmPayload) {
  uploadDialogOpen.value = false
  if (transfer.value) return
  const destination = uploadDirectory.value
  const latestNames = uploadListPromise ? await uploadListPromise : payload.existingNames
  uploadListPromise = null
  const existingSet = new Set(latestNames)

  let skippedCount = 0
  const toUpload: File[] = []
  for (const file of payload.files) {
    if (file.size > 1024 ** 3) continue
    if (existingSet.has(file.name) && payload.policy === 'skip') {
      skippedCount++
      continue
    }
    toUpload.push(file)
  }
  if (toUpload.length === 0) return

  let aborted = false
  let sessionExpired = false
  let uploadedCount = 0
  const failures: string[] = []
  let activeXhr: XMLHttpRequest | null = null

  transferCancel = () => {
    aborted = true
    activeXhr?.abort()
  }

  try {
    for (let i = 0; i < toUpload.length; i++) {
      if (aborted) break
      const file = toUpload[i]
      const overwrite = existingSet.has(file.name) && payload.policy === 'overwrite'
      transfer.value = {
        label:
          toUpload.length === 1
            ? msg('text.925f3a4fb62d', [file.name])
            : msg('files.uploadProgressBatch', [i + 1, toUpload.length, file.name]),
        progress: 0,
      }
      const xhr = new XMLHttpRequest()
      activeXhr = xhr
      try {
        await new Promise<void>((resolve, reject) => {
          xhr.open(
            'PUT',
            `/api/targets/${encodeURIComponent(props.target.id)}/transfer?path=${encodeURIComponent(joinPath(destination, file.name))}&overwrite=${overwrite}${connectionQuery(props.target.id, '&', sharedID())}`,
          )
          xhr.setRequestHeader('Content-Type', 'application/octet-stream')
          xhr.upload.onprogress = (e) => {
            if (transfer.value && e.lengthComputable)
              transfer.value.progress = Math.round((e.loaded / e.total) * 100)
          }
          xhr.onload = () => {
            if (xhr.status === 401) {
              sessionExpired = true
              window.dispatchEvent(new Event('session-expired'))
            }
            if (xhr.status >= 200 && xhr.status < 300) {
              resolve()
              return
            }
            let message = msg('text.f9338a3940df', [xhr.status])
            try {
              message = errorMessage(JSON.parse(xhr.responseText))
            } catch {}
            reject(new Error(message))
          }
          xhr.onerror = () => reject(new Error(msg('text.43180a174bfa')))
          xhr.onabort = () => reject(new Error(msg('text.2e6b43128bf1')))
          xhr.send(file)
        })
        uploadedCount++
      } catch (e) {
        if (aborted) break
        failures.push(errorText(e))
        if (sessionExpired) break
      } finally {
        activeXhr = null
      }
    }
    if (uploadedCount > 0) await refreshDirectory(destination)
    if (aborted) {
      error.value = msg('text.2e6b43128bf1')
    } else if (failures.length > 0) {
      error.value =
        failures.length === 1 && toUpload.length === 1
          ? failures[0]
          : msg('files.uploadPartialFailed', [uploadedCount, failures.length, failures[0]])
    } else if (toUpload.length === 1 && skippedCount === 0) {
      note.value = msg('text.52c6b886b559')
    } else if (skippedCount > 0) {
      note.value = msg('files.uploadBatchDoneSkipped', [uploadedCount, skippedCount])
    } else {
      note.value = msg('files.uploadBatchDone', [uploadedCount])
    }
  } finally {
    transfer.value = null
    transferCancel = undefined
  }
}
async function download(path: string) {
  if (native) {
    await nativeTransfer('download', path)
    return
  }
  const link = document.createElement('a')
  link.href = `/api/targets/${encodeURIComponent(props.target.id)}/transfer?path=${encodeURIComponent(path)}${connectionQuery(props.target.id, '&', sharedID())}`
  link.download = baseName(path)
  document.body.append(link)
  link.click()
  link.remove()
  note.value = msg('text.2b3611793ca2')
}
async function saveAll() {
  for (const doc of documents.value) {
    if (doc.saving) return false
    if (dirty(doc) && !(await save(doc))) return false
  }
  return !documents.value.some((d) => dirty(d))
}
async function syncLocalDashboardFromAI() {
  const localDoc = documents.value.find((d) => d.local)
  if (!localDoc || localDoc.saving) return
  if (dirty(localDoc)) {
    note.value = msg('machineDashboard.aiUpdatedDirtyHint')
    return
  }
  await refreshDocument(localDoc, true)
  if (!error.value) {
    note.value = msg('machineDashboard.aiSynced')
  }
}
defineExpose({
  saveAll,
  dirtyCount,
  transferring: computed(() => !!transfer.value),
  syncLocalDashboardFromAI,
})
onMounted(async () => {
  void loadFavorites()
  await nextTick()
  editor = monaco.editor.create(editorElement.value!, {
    automaticLayout: true,
    editContext: false,
    // Monaco 0.55 的词语高亮延迟任务在快速切 model 时会产生未处理取消。
    occurrencesHighlight: 'off',
    minimap: { enabled: false },
    fontSize: 14,
    scrollBeyondLastLine: false,
    model: null,
    theme: props.theme === 'dark' ? 'vs-dark' : 'vs',
  })
  editor.addCommand(monaco.KeyMod.CtrlCmd | monaco.KeyCode.KeyS, () => {
    void save()
  })
  openLocalNote()
  if (sharedID()) {
    void navigate(root.value || savedDirectory(), true, true)
    void restoreTabs()
  }
  window.addEventListener('click', hideMenu)
  window.addEventListener('keydown', escapeMenu)
})
watch(() => sharedID(), () => {
  ++directoryEpoch
  controller.abort()
  controller = new AbortController()
  transferCancel?.()
  for (const path of Object.keys(childrenByPath)) delete childrenByPath[path]
  expanded.clear()
  loading.clear()
  directoryError.value = ''
  pathError.value = ''
  jumpingPath.value = false
  if (sharedID()) {
    void navigate(root.value || savedDirectory(), true, true)
    void restoreTabs()
  }
})
function escapeMenu(e: KeyboardEvent) {
  if (e.key === 'Escape') hideMenu()
}
watch(
  () => props.theme,
  (theme) => monaco.editor.setTheme(theme === 'dark' ? 'vs-dark' : 'vs'),
)
onPageLeave(() => {
  rememberTabs()
  disposed = true
  noteController.abort()
  ++directoryEpoch
  controller.abort()
  transferCancel?.()
}, () => {
  disposed = false
  noteController = new AbortController()
  controller = new AbortController()
  loading.clear()
  jumpingPath.value = false
})
onBeforeUnmount(() => {
  rememberTabs()
  disposed = true
  noteController.abort()
  controller.abort()
  transferCancel?.()
  finish(-1)
  window.removeEventListener('click', hideMenu)
  window.removeEventListener('keydown', escapeMenu)
  editor?.dispose()
  documents.value.forEach((d) => {
    d.subscription.dispose()
    d.model.dispose()
  })
})
</script>
<template>
  <aside v-show="showTree" class="files-left machine-card">
    <button class="favorites-heading" :aria-expanded="favoritesExpanded" :aria-label="t('text.a1afe0530ef9')" @click="favoritesExpanded = !favoritesExpanded">
      <ChevronIcon :direction="favoritesExpanded ? 'down' : 'right'" /><strong>{{ t('text.a1afe0530ef9') }}</strong><small>{{ display(favorites.length) }} {{ t('text.49ccde43a154') }}</small>
    </button>
    <div v-show="favoritesExpanded" class="favorites">
      <p v-if="!favorites.length" class="empty-hint">
        {{ t('text.bd96cada9d4a') }}
      </p>
      <div v-for="item in favorites" :key="item.path" class="favorite-row">
        <button :title="display(item.path)" @click="locate(item)">
          <FileEntryIcon :kind="item.kind" /><span class="truncate">{{ display(item.name) }}</span></button
        ><button :aria-label="display(t('text.8e8af5df6014', [item.name]))" @click="favorite(item)">
          ×
        </button>
      </div>
    </div>
    <div class="system-tree-heading">
      <strong>{{ t('text.a94ee187b654') }}</strong
      ><button
        :aria-label="t('text.6e47a48c0a2d')"
        :title="t('text.38e44b678ede')"
        :disabled="!sharedID()"
        @click="navigate('')"
      >
        ⌂</button
      ><button
        :aria-label="t('text.d093db003b48')"
        :title="t('text.a4e0f339f3ad')"
        :disabled="!sharedID()"
        @click="navigate('/')"
      >
        /
      </button>
      <button :aria-label="t('files.refreshDirectory')" :title="t('files.refreshDirectory')" :disabled="!sharedID() || loading.has('$root')" @click="refreshCurrentDirectory">↻</button>
    </div>
    <p v-if="directoryError && !connectionErrors" class="tree-error" role="alert">
      {{ display(directoryError) }}<button @click="navigate(root || '/')">{{ t('text.b8784c8dd563') }}</button>
    </p>
    <div
      ref="treeElement"
      class="tree-scroll"
      @contextmenu.prevent="context($event, null)"
    >
      <p v-if="loading.has('$root')" class="tree-loading">{{ t('text.51958e139c9c') }}</p>
      <div v-if="!sharedID()" class="tree-disconnected-state">
        <p class="empty-hint">{{ t('text.01f6e4f38c77') }}</p>
        <button
          v-if="target.enabled"
          type="button"
          class="tree-connect-btn"
          @click="emit('openTerminal')"
        >＋ {{ t('text.14ee5380fc86') }}</button>
      </div>
      <ul v-else role="tree" :aria-label="t('text.a9823260266d')">
        <FileTreeNode
          :entry="systemRoot"
          :children-by-path="childrenByPath"
          :expanded="expanded"
          :selected="selected"
          :loading="loading"
          @select="selectEntry"
          @open="open"
          @toggle="toggle"
          @menu="context"
        />
      </ul>
    </div>
    <div v-if="transfer" class="transfer-progress">
      <span>{{ display(transfer.label) }} · {{ display(transfer.progress) }}%</span
      ><progress :value="display(transfer.progress)" max="100" /><button
        @click="transferCancel?.()"
      >
        {{ t('text.ce29be0644d0') }}
      </button>
    </div>
    <p v-if="pathError" class="tree-path-error" role="alert">
      <span>{{ display(pathError) }}</span
      ><button type="button" :aria-label="t('files.dismissPathError')" @click="pathError = ''">×</button>
    </p>
    <form class="tree-path-bar" @submit.prevent="jumpToPath">
      <input
        ref="pathInputElement"
        v-model="pathInput"
        type="text"
        spellcheck="false"
        autocomplete="off"
        :disabled="!sharedID()"
        :aria-label="t('files.jumpPathLabel')"
        :placeholder="t('files.jumpPathPlaceholder')"
        :title="t('files.jumpPathHint')"
        @input="pathError = ''"
        @keydown.escape.prevent="resetPathInput"
      /><button
        type="submit"
        :aria-label="t('files.jumpPathGo')"
        :title="t('files.jumpPathHint')"
        :disabled="!sharedID() || jumpingPath || !pathInput.trim()"
      >
        →
      </button>
    </form>
  </aside>
  <section
    class="file-editor machine-card"
    :class="{ 'is-dashboard-active': isWorkspaceActive && !previewPath && !!active?.local && activeTextPreviewOn }"
    :aria-label="t('text.069c3fee7005')"
  >
    <div class="editor-tabbar">
      <div class="editor-tabbar-left">
        <div class="file-tabs" role="tablist" :aria-label="t('text.6280ea55b0a0')">
          <div
            v-for="doc in documents"
            :key="doc.path"
            class="file-tab"
            :class="{ active: isWorkspaceActive && !previewPath && activePath === doc.path, 'is-dashboard': !!doc.local }"
            @contextmenu.prevent="openTabMenu($event, { kind: 'doc', path: doc.path, isNote: !!doc.local })"
          >
            <button
              role="tab"
              :aria-selected="isWorkspaceActive && !previewPath && activePath === doc.path"
              :title="display(doc.location || doc.path)"
              @click="activate(doc); emit('openEditor')"
              @auxclick.middle.prevent="!doc.local && closeDoc(doc)"
            >
              <svg
                v-if="doc.local"
                class="tab-icon"
                viewBox="0 0 24 24"
                fill="none"
                stroke="currentColor"
                stroke-width="1.8"
                stroke-linecap="round"
                stroke-linejoin="round"
                aria-hidden="true"
              >
                <rect x="3" y="3" width="7" height="9" rx="1.5" />
                <rect x="14" y="3" width="7" height="5" rx="1.5" />
                <rect x="14" y="12" width="7" height="9" rx="1.5" />
                <rect x="3" y="16" width="7" height="5" rx="1.5" />
              </svg>
              <svg
                v-else
                class="tab-icon"
                viewBox="0 0 24 24"
                fill="none"
                stroke="currentColor"
                stroke-width="1.8"
                stroke-linecap="round"
                stroke-linejoin="round"
                aria-hidden="true"
              >
                <path d="M15 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V7Z" />
                <path d="M14 2v4a2 2 0 0 0 2 2h4" />
                <path d="M10 9H8" />
                <path d="M16 13H8" />
                <path d="M16 17H8" />
              </svg>
              <span class="tab-label">{{ display(documentName(doc)) }}</span>
              <span
                v-if="doc.saving"
                class="tab-dirty-dot is-saving"
                :title="display(t('text.ff509c9ba052'))"
                :aria-label="t('text.ff509c9ba052')"
              />
              <span
                v-else-if="dirty(doc)"
                class="tab-dirty-dot is-dirty"
                :title="display(t('files.tabUnsaved'))"
                :aria-label="t('files.tabUnsaved')"
              />
            </button>
          </div>
          <div
            v-for="doc in previews"
            :key="doc.path"
            class="file-tab"
            :class="{ active: isWorkspaceActive && previewPath === doc.path }"
            @contextmenu.prevent="openTabMenu($event, { kind: 'preview', path: doc.path, isNote: false })"
          >
            <button
              role="tab"
              :aria-selected="isWorkspaceActive && previewPath === doc.path"
              :title="doc.path"
              @click="activatePreview(doc); emit('openEditor')"
              @auxclick.middle.prevent="closePreview(doc)"
            >
              <svg
                class="tab-icon"
                viewBox="0 0 24 24"
                fill="none"
                stroke="currentColor"
                stroke-width="1.8"
                stroke-linecap="round"
                stroke-linejoin="round"
                aria-hidden="true"
              >
                <path d="M15 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V7Z" />
                <path d="M14 2v4a2 2 0 0 0 2 2h4" />
              </svg>
              <span class="tab-label">{{ baseName(doc.path) }}</span>
            </button>
          </div>
        </div>
        <div v-if="isWorkspaceActive && !previewPath && active && (dirty(active) || active.saving)" class="editor-actions">
          <button
            class="primary"
            :disabled="active.saving || active.refreshing"
            @click="save()"
          >
            {{ display(active.saving ? t('text.ff509c9ba052') : t('text.938f2dd3e5ce')) }}
          </button>
        </div>
      </div>
      <div class="editor-tabbar-right">
        <div class="terminal-tabs" role="tablist" :aria-label="t('text.528c3bb2e2d7')">
          <slot name="extra-tabs" />
        </div>
      </div>
    </div>
    <div v-show="isWorkspaceActive" class="workspace-doc-body">
      <div v-if="error" class="file-message error" role="alert">
        {{ display(error)
        }}<button :aria-label="t('text.76d59174e47d')" @click="error = ''">×</button>
      </div>
      <div v-else-if="note" class="file-message" role="status">
        {{ display(note) }}<button :aria-label="t('text.453274a6f188')" @click="note = ''">×</button>
      </div>
      <template v-for="doc in previews" :key="doc.path">
        <FilePreview v-show="previewPath === doc.path" :path="doc.path" :preview="doc.content" :failed="!!doc.error" @download="download(doc.path)" />
      </template>
      <div
        v-if="!previewPath && active && activeTextPreviewOn && active.local"
        class="machine-dashboard-stage"
        :aria-label="t('text.b778e307964f')"
      >
        <div v-if="!active.loaded" class="machine-dashboard-empty">
          <p>{{ display(active.refreshing ? t('text.3534428ca16c') : t('text.a05f1ff0d7f4')) }}</p>
        </div>
        <div v-else-if="activeLocalDashboardCode" class="machine-dashboard-preview">
          <GenUIBlock
            :code="activeLocalDashboardCode"
            :complete="true"
            variant="dashboard"
            :state-key="`machine-dashboard:${target.id}`"
            @send="emit('dashboardSend', $event)"
            @fill-terminal="emit('dashboardFillTerminal', $event)"
          />
        </div>
        <div v-else class="machine-dashboard-empty">
          <p>{{ display(t('machineDashboard.emptyHint')) }}</p>
          <div class="machine-dashboard-empty-actions">
            <button
              type="button"
              class="primary"
              @click="emit('dashboardSend', t('machineDashboard.generatePrompt'))"
            >{{ display(t('machineDashboard.generateBtn')) }}</button>
            <button
              type="button"
              @click="toggleTextPreview"
            >{{ display(t('files.editSource')) }}</button>
          </div>
        </div>
      </div>
      <TextFilePreview
        v-else-if="!previewPath && active && activeTextPreviewOn"
        :path="active.path"
        :content="activeTextContent"
      />
      <div v-show="!previewPath && !activeTextPreviewOn" class="editor-container">
        <div ref="editorElement" class="monaco-host" />
        <div v-if="active?.local && !active.loaded" class="editor-empty">
          {{
            display(active.refreshing
              ? t('text.3534428ca16c')
              : t('text.a05f1ff0d7f4'))
          }}
        </div>
      </div>
    </div>
    <slot name="extra-body" />
  </section>
  <div
    v-if="tabMenu"
    ref="tabMenuElement"
    class="file-context-menu"
    role="menu"
    :aria-label="t('files.tabMenu')"
    :style="{ left: `${tabMenu.x}px`, top: `${tabMenu.y}px` }"
    @click.stop
  >
    <template v-if="tabMenuDoc">
      <button
        type="button"
        role="menuitem"
        :disabled="tabMenuDoc.saving || tabMenuDoc.refreshing"
        @click="refreshTabFromMenu"
      >
        {{ display(t('machine.refresh')) }}
      </button>
      <button
        v-if="tabMenuCanTogglePreview"
        type="button"
        role="menuitem"
        @click="toggleTextPreviewFromTabMenu"
      >
        {{ display(tabMenuPreviewOn ? t('files.editSource') : t('files.preview')) }}
      </button>
      <hr />
    </template>
    <template v-if="!tabMenu.isNote">
      <button
        type="button"
        role="menuitem"
        class="tab-menu-path"
        :title="display(tabMenu.path)"
        @click="copyPathFromTabMenu"
      >
        <span>{{ t('files.copyPath') }}</span>
        <span class="tab-menu-path-text truncate">{{ display(tabMenu.path) }}</span>
      </button>
      <button type="button" role="menuitem" @click="revealInTreeFromTabMenu">{{ t('files.revealInTree') }}</button>
      <hr />
    </template>
    <button v-if="!tabMenu.isNote" type="button" role="menuitem" @click="closeCurrentFromTabMenu">{{ t('files.closeTab') }}</button>
    <button type="button" role="menuitem" :disabled="!tabMenuHasOthers" @click="closeOtherTabsFromMenu">{{ t('files.closeOtherTabs') }}</button>
    <button type="button" role="menuitem" :disabled="!tabMenuHasAnyClosable" @click="closeAllFileTabsFromMenu">{{ t('files.closeAllFileTabs') }}</button>
  </div>
  <div
    v-if="menu"
    ref="menuElement"
    class="file-context-menu"
    role="menu"
    :style="{ left: `${menu.x}px`, top: `${menu.y}px` }"
    @click.stop
  >
    <small class="truncate" :title="display(menu.entry?.path || root)">{{
      display(menu.entry?.name || t('text.257f4442af73'))
    }}</small>
    <div role="group" :aria-label="t('files.menuNavigation')">
      <button role="menuitem" @click="menuAction('refresh')">{{ t('text.ae93d47bc513') }}</button>
      <button role="menuitem" :disabled="!target.enabled" @click="menuAction('new-terminal')">{{ t('text.fd5257a55b62') }}</button>
      <button role="menuitem" :disabled="!terminalConnected" @click="menuAction('enter-directory')">{{ t('text.a573c613a8c5') }}</button>
    </div>
    <template v-if="menu.entry">
      <hr role="separator" />
      <div role="group" :aria-label="t('files.menuActions')">
        <button v-if="menu.entry.kind !== 'directory'" role="menuitem" @click="menuAction('open')">{{ t('text.4c8a4e3da39e') }}</button>
        <button role="menuitem" @click="menuAction('copy-name')">{{ t('files.copyName') }}</button>
        <button role="menuitem" @click="menuAction('copy-path')">{{ t('files.copyPath') }}</button>
        <button role="menuitem" :disabled="menu.entry.path === '/' || deleting || renaming || !sharedID()" @click="menuAction('rename')">{{ t('files.rename') }}</button>
        <button role="menuitem" @click="menuAction('favorite')">{{ display(favorites.some(f => f.path === menu!.entry!.path) ? t('text.dca60869e7d2') : t('text.991ab30a8e4d')) }}</button>
      </div>
    </template>
    <hr role="separator" />
    <div role="group" :aria-label="t('files.menuTransfer')">
      <button role="menuitem" :disabled="!!transfer" @click="menuAction('upload')">{{ t('text.e53737c32e6c') }}</button>
      <button v-if="menu.entry && menu.entry.kind !== 'directory'" role="menuitem" @click="menuAction('download')">{{ t('text.3926d1bb98be') }}</button>
    </div>
    <hr role="separator" />
    <div role="group" :aria-label="t('files.menuCreate')">
      <button role="menuitem" @click="menuAction('file')">{{ t('text.6ddd1eaccab1') }}</button>
      <button role="menuitem" @click="menuAction('directory')">{{ t('text.84244abc71de') }}</button>
    </div>
    <template v-if="menu.entry">
      <hr role="separator" />
      <div role="group" :aria-label="t('files.menuDelete')">
        <button role="menuitem" class="danger-text" :disabled="menu.entry.path === '/' || deleting || renaming || !sharedID()" @click="menuAction('delete')">{{ t('text.2f9daa828907') }}</button>
      </div>
    </template>
  </div>
  <DecisionDialog :value="display(decision)" @finish="finish" />
  <FileUploadDialog
    :open="uploadDialogOpen"
    :directory="uploadDirectory"
    :existing-names="uploadExistingNames"
    @close="uploadDialogOpen = false"
    @confirm="uploadFiles"
  />
</template>
