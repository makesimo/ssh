<script setup lang="ts">
import { msg, t, display } from './i18n'
import { computed, onBeforeUnmount, onMounted, reactive, ref, useId, watch } from 'vue'
import { api, type TargetOption } from './api'
import MappingOpenLink from './MappingOpenLink.vue'
import MappingHelp from './MappingHelp.vue'
import Pagination from './Pagination.vue'
import { useServerPage, watchPageQuery, watchPageScroll } from './pagination'
import { mappingPath, type Mapping, type MappingView, type MappingList, type MappingSummary } from './mappings-api'
const props = withDefaults(defineProps<{ targets: TargetOption[]; overview?: boolean; summaryActive?: boolean; theme?: string }>(), { overview: false, theme: 'light' })
const emit = defineEmits<{ change: [summary: MappingSummary] }>()
const editorID = useId()
const localDesktop = ref(false)
const summary = ref<MappingSummary>({ total: 0, running: 0, stopped: 0, error: 0, by_target: {} })
function accept(result: MappingList) { localDesktop.value = result.local_desktop; summary.value = result.summary; emit('change', result.summary) }
const list = useServerPage<MappingView, MappingList>('/mappings', () => ({ target_id: targetFilter.value, direction: directionFilter.value, scope: scopeFilter.value, status: statusFilter.value }), accept)
const ownList = useServerPage<MappingView, MappingList>('/mappings', () => ({ target_id: currentTarget.value }), accept)
const items = computed(() => list.items)
const loaded = computed(() => list.loaded || ownList.loaded)
const tableScroll = ref<HTMLElement>(), drawerScroll = ref<HTMLElement>()
watchPageScroll(list, tableScroll)
watchPageScroll(ownList, drawerScroll)
watch(() => [ownList.total, ownList.pageSize, ownList.loading], () => {
  // 隐藏分页前确保少于 20 条的规则都在同一页，包括曾选每页 10 条的情况。
  if (ownList.loaded && !ownList.loading && !ownList.error && ownList.total < 20 && ownList.pageSize < 20) {
    void ownList.change({ page: 1, pageSize: 20 }, drawerScroll.value)
  }
})
const loadError = computed(() => list.error || ownList.error)
const notice = ref(''), formError = ref(''), busy = ref('')
const quickTarget = ref(''), quickPort = ref(''), quickScope = ref<'loopback' | 'shared'>('loopback'), quickError = ref('')
const quickPortNumber = computed(() => {
  const raw = String(quickPort.value ?? '').trim()
  if (!/^\d+$/.test(raw)) return 0
  const n = Number(raw)
  return Number.isInteger(n) && n >= 1 && n <= 65535 ? n : 0
})
const targetFilter = ref(''), directionFilter = ref(''), scopeFilter = ref(''), statusFilter = ref('')
const drawer = ref<HTMLDialogElement>(), editing = ref(false), currentTarget = ref(''), globalCreate = ref(false)
const form = reactive<Mapping>({ id: '', target_id: '', name: '', direction: 'local', service_host: '127.0.0.1', service_port: 3000, listen_port: 3000, scope: 'loopback', auto_start: false, revision: 0 })
const localSide = computed(() => localDesktop.value ? msg('text.37a2af4ddf5d') : msg('text.b6ad41550214'))
const targetName = (id: string) => props.targets.find(t => t.id === id)?.name || id
const directionName = (r: Mapping) => r.direction === 'local' ? msg('text.e8064639f37e') : msg('text.57e1e4c2dde5')
const directionHelp = (direction: string) => direction === 'local' ? msg('text.9427b896337a', [localSide.value]) : msg('text.4a42e44d8019', [localSide.value])
const listenSide = (r: Mapping) => r.direction === 'local' ? localSide.value : msg('text.9beed95cb3cf')
const serviceSide = (r: Mapping) => r.direction === 'local' ? msg('text.9beed95cb3cf') : localSide.value
const scopeName = (r: Mapping) => r.scope === 'shared' ? msg('text.a94246aafadf') : msg('text.13f8c0fad5d9', [listenSide(r)])
const endpoint = (host: string, port: number) => `${host.includes(':') ? '[' + host + ']' : host}:${port}`
const labels = { stopped: msg('text.f006455e3baf'), connecting: msg('text.a898478be181'), running: msg('text.1f0eb99b7ed0'), error: msg('text.0cf642cf998c') }
const filtered = computed(() => list.items)
const own = computed(() => ownList.items)
const stats = computed(() => [[msg('text.de8184da1ef8'), summary.value.total], [msg('text.1f0eb99b7ed0'), summary.value.running], [msg('text.f006455e3baf'), summary.value.stopped], [msg('text.428fb8bfeecf'), summary.value.error]])
const counts = (target: string) => { const c = summary.value.by_target[target]; return `${c?.running || 0} / ${c?.total || 0}` }
function resetFilters() { targetFilter.value = directionFilter.value = scopeFilter.value = statusFilter.value = '' }
function message(e: unknown) { return e instanceof Error ? e.message : msg('text.e113c7d13e87') }
let timer: ReturnType<typeof setInterval> | undefined
const listenEdited = ref(false)
async function refresh(background = false) {
  await Promise.all([
    props.overview ? (background ? list.refresh() : list.load()) : Promise.resolve(),
    !props.overview && props.summaryActive && !drawer.value?.open ? refreshSummary() : Promise.resolve(),
    drawer.value?.open && currentTarget.value ? (background ? ownList.refresh() : ownList.load()) : Promise.resolve(),
  ])
}
let summaryGeneration = 0, summaryFetching = false
async function refreshSummary() {
  if (summaryFetching) return
  summaryFetching = true
  const token = ++summaryGeneration
  try { const result = await api<MappingSummary>('/mappings/summary'); if (token === summaryGeneration) { summary.value = result; emit('change', result) } }
  catch { /* 下次可见时继续刷新汇总；列表请求独立显示错误。 */ }
  finally { summaryFetching = false }
}
async function refreshAfterWrite(firstPage = false) {
  await Promise.all([
    props.overview ? list.load(firstPage ? 1 : list.page) : Promise.resolve(),
    drawer.value?.open && currentTarget.value ? ownList.load(firstPage ? 1 : ownList.page) : Promise.resolve(),
    !props.overview && !drawer.value?.open ? refreshSummary() : Promise.resolve(),
  ])
}
function show(target: Pick<TargetOption, 'id'>) { if (currentTarget.value !== target.id) ownList.reset(); currentTarget.value = target.id; editing.value = false; globalCreate.value = false; notice.value = ''; formError.value = ''; quickPort.value = ''; quickError.value = ''; drawer.value?.showModal(); void ownList.load() }

function configure(r?: MappingView, global = false) {
  if (r) currentTarget.value = r.target_id
  globalCreate.value = global
  Object.assign(form, { id: r?.id || '', target_id: r?.target_id || currentTarget.value || targetFilter.value || props.targets[0]?.id || '', name: r?.name || '', direction: r?.direction || (directionFilter.value === 'reverse' ? 'reverse' : 'local'), service_host: r?.service_host || '127.0.0.1', service_port: r?.service_port || 3000, listen_port: r?.listen_port || 3000, scope: r?.scope || 'loopback', auto_start: r?.auto_start || false, revision: r?.revision || 0 })
  listenEdited.value = !!r; editing.value = true; formError.value = ''; quickError.value = ''; notice.value = ''; drawer.value?.showModal(); if (currentTarget.value) void ownList.load()
}
function addGlobal() { currentTarget.value = ''; configure(undefined, true) }
function close() { if (busy.value) return; editing.value = false; drawer.value?.close() }
function cancelEdit() { editing.value = false; formError.value = ''; quickError.value = ''; if(globalCreate.value) drawer.value?.close() }
function changeDirection() { form.scope = 'loopback'; formError.value = '' }
function servicePortInput() { if(!listenEdited.value) form.listen_port = form.service_port }
async function quickCreate(targetID: string) {
  if (busy.value) return
  quickError.value = ''; notice.value = ''
  const id = targetID || quickTarget.value || props.targets[0]?.id || ''
  if (!id) { quickError.value = msg('mapping.quickTargetRequired'); return }
  const port = quickPortNumber.value
  if (!port) { quickError.value = msg('mapping.quickPortInvalid'); return }
  busy.value = 'quick'
  try {
    const saved = await api<Mapping>('/mappings', 'POST', {
      id: '',
      target_id: id,
      name: t('mapping.quickName', [port]),
      direction: 'local',
      service_host: '127.0.0.1',
      service_port: port,
      listen_port: port,
      scope: quickScope.value,
      auto_start: false,
      revision: 0,
    })
    try { await api(mappingPath(saved.id) + '/start', 'POST', {}) }
    catch (e) { await refreshAfterWrite(true); quickError.value = msg('text.17c65f1e5cd4', [message(e)]); return }
    quickPort.value = ''
    await refreshAfterWrite(true)
    notice.value = msg('text.1ab746e88d1f')
  } catch (e) { quickError.value = message(e) }
  finally { busy.value = '' }
}
async function save(start: boolean) {
  if (busy.value) return
  const creating = !form.id
  const old = [...items.value, ...ownList.items].find(r => r.id === form.id)
  if (old && ['running','connecting'].includes(old.status) && !window.confirm(display(msg('text.9b8f4cb64976')))) return
  busy.value = 'save'; formError.value = ''
  try {
    const saved = await api<Mapping>(form.id ? mappingPath(form.id) : '/mappings', form.id ? 'PUT' : 'POST', { ...form, name: form.name.trim(), service_host: form.service_host.trim(), service_port: Number(form.service_port), listen_port: Number(form.listen_port) })
    Object.assign(form, saved)

    if(start) { try { await api(mappingPath(saved.id) + '/start', 'POST', {}) } catch(e) { await refreshAfterWrite(creating); formError.value = msg('text.17c65f1e5cd4', [message(e)]); return } }
    editing.value = false; if(globalCreate.value) drawer.value?.close()
    await refreshAfterWrite(creating); notice.value = start ? msg('text.1ab746e88d1f') : msg('text.5e4641834340')
  } catch(e) { formError.value = message(e) }
  finally { busy.value = '' }
}
async function action(r: MappingView, op: 'start' | 'stop' | 'delete') {
  if(busy.value) return
  if(op === 'delete' && !window.confirm(display(msg('text.132cb70421e8', [r.name])))) return
  busy.value = r.id; notice.value = ''; formError.value = ''
  try { await api(mappingPath(r.id) + (op === 'delete' ? '' : '/' + op), op === 'delete' ? 'DELETE' : 'POST', {}); await refreshAfterWrite(); notice.value = op === 'start' ? msg('text.4d37c21d40d5') : op === 'stop' ? msg('text.9713081c05ca') : msg('text.2d57dd6a67cc') }
  catch(e) { notice.value = message(e) }
  finally { busy.value = '' }
}
async function copy(address: string, r: Mapping) { try { await navigator.clipboard.writeText(address); notice.value = msg('text.39007f022326', [listenSide(r), address]) } catch { notice.value = msg('text.933a359bc278', [address]) } }
watch(() => [props.targets, targetFilter.value] as const, ([targets, filter]) => {
  if (filter && targets.some(item => item.id === filter)) { quickTarget.value = filter; return }
  if (!targets.some(item => item.id === quickTarget.value)) quickTarget.value = targets[0]?.id || ''
}, { immediate: true })
watchPageQuery(() => [targetFilter.value, directionFilter.value, scopeFilter.value, statusFilter.value], () => { if (props.overview) void list.load(1) }, list.invalidate)
watch(() => props.overview, value => { if (value) void list.load() })
onMounted(() => { void refresh(); timer = setInterval(() => { if (document.visibilityState !== 'hidden' && !list.loading && !ownList.loading && !list.error && !ownList.error) void refresh(true) }, 1500) })
onBeforeUnmount(() => { summaryGeneration++; clearInterval(timer); drawer.value?.close() })
defineExpose({ show, refresh, counts })
</script>
<template>
  <section v-if="overview" class="mapping-ui" :data-theme="theme" :aria-label="t('text.ec60cd7c6ce1')">
    <header class="page-heading mapping-page-heading"><div><h1>{{ t('text.c263674112e4') }}</h1><div class="mapping-description muted"><span>{{ t('text.54d679dc7d91') }}</span><MappingHelp inline :local-side="localSide" :local-desktop="localDesktop" /></div></div><div class="page-heading-actions"><button class="primary" :disabled="!loaded || !targets.length" @click="addGlobal">{{ t('text.9ea48f1f6488') }}</button></div></header>
    <div class="mapping-stats"><div v-for="[title, count] in stats" :key="title"><small>{{ display(title) }}</small><strong>{{ display(count) }}<small>{{ t('text.f4b3a5c9d858') }}</small></strong></div></div>
    <p v-if="list.error" class="mapping-error" role="alert">{{ display(list.error) }} <button @click="list.retry">{{ t('text.b8784c8dd563') }}</button></p><p v-if="notice" class="mapping-notice" role="status">{{ display(notice) }}</p>
    <form v-if="targets.length" class="mapping-quick" novalidate @submit.prevent="quickCreate(quickTarget)">
      <div class="mapping-quick-head"><strong>{{ t('mapping.quickTitle') }}</strong><small>{{ display(quickPortNumber ? t('mapping.quickPreview', [quickPortNumber, localSide]) : t('mapping.quickHint', [localSide])) }}</small></div>
      <div class="mapping-quick-row">
        <select v-model="quickTarget" class="mapping-quick-target" :aria-label="t('mapping.quickTarget')" :disabled="!!busy || !loaded"><option v-for="item in targets" :key="item.id" :value="display(item.id)">{{ display(item.name) }}</option></select>
        <input v-model="quickPort" class="mapping-quick-port" type="number" min="1" max="65535" step="1" inputmode="numeric" :disabled="!!busy || !loaded" :aria-label="t('mapping.quickPort')" :placeholder="t('mapping.quickPortPlaceholder')" @input="quickError = ''">
        <select v-model="quickScope" class="mapping-quick-scope" :aria-label="t('mapping.quickScope')" :disabled="!!busy || !loaded"><option value="loopback">{{ t('text.e2d4c5024c7e') }}</option><option value="shared">{{ t('text.aecac45b6906') }}</option></select>
        <button type="submit" class="primary" :disabled="!!busy || !loaded">{{ display(busy === 'quick' ? t('mapping.quickBusy') : t('mapping.quickSubmit')) }}</button>
      </div>
      <p v-if="quickError" class="mapping-error mapping-quick-error" role="alert">{{ display(quickError) }}</p>
    </form>
    <div class="mapping-panel"><div class="mapping-filters"><select v-model="targetFilter" :aria-label="t('text.393372f9ebef')"><option value="">{{ t('text.29d9802b8fac') }}</option><option v-for="t in targets" :key="t.id" :value="display(t.id)">{{ display(t.name) }}</option></select><select v-model="directionFilter" :aria-label="t('text.f90bdae76f84')"><option value="">{{ t('text.8203eb23c5f9') }}</option><option value="local">{{ t('text.e8064639f37e') }}</option><option value="reverse">{{ t('text.57e1e4c2dde5') }}</option></select><select v-model="scopeFilter" :aria-label="t('text.0183de71bee7')"><option value="">{{ t('text.6eca2f053bd8') }}</option><option value="loopback">{{ t('text.e2d4c5024c7e') }}</option><option value="shared">{{ t('text.aecac45b6906') }}</option></select><select v-model="statusFilter" :aria-label="t('text.7d271766076e')"><option value="">{{ t('text.0a379c1e7398') }}</option><option value="running">{{ t('text.1f0eb99b7ed0') }}</option><option value="stopped">{{ t('text.f006455e3baf') }}</option><option value="connecting">{{ t('text.a898478be181') }}</option><option value="error">{{ t('text.428fb8bfeecf') }}</option></select><button v-if="targetFilter || directionFilter || scopeFilter || statusFilter" @click="resetFilters">{{ t('text.657d9cbf45ec') }}</button></div>
      <div ref="tableScroll" class="mapping-table-scroll"><table class="mapping-table"><thead><tr><th>{{ t('text.c9e633b49d9e') }}</th><th>{{ t('text.d6ccc764e2a7') }}</th><th>{{ t('text.1121471a0ff4') }}</th><th>{{ t('text.ca757045f8c1') }}</th><th>{{ t('text.dd4f47c87627') }}</th><th>{{ t('text.6320b4a8722a') }}</th><th>{{ t('text.ed31fbb483ee') }}</th></tr></thead><tbody><tr v-for="r in filtered" :key="r.id"><td><strong>{{ display(r.name) }}</strong><small>{{ display(r.auto_start ? t('text.bcd8ce25f848') : t('text.465cf4bc77fc')) }}</small></td><td><button class="mapping-link" @click="show({ id: r.target_id })">{{ display(targetName(r.target_id)) }}</button></td><td :title="display(directionHelp(r.direction))">{{ display(directionName(r)) }}</td><td><code>{{ display(endpoint(r.service_host, r.service_port)) }}</code><small>{{ display(serviceSide(r)) }}</small></td><td><strong class="mapping-address">→ {{ display(r.access_addresses[0] || t('text.d257d5fabc09')) }}</strong><small>{{ display(listenSide(r)) }}{{ t('text.ca5c2325bd56') }} {{ display(r.bind_address) }}</small><span class="mapping-scope" :class="{ shared: r.scope === 'shared' }">{{ display(scopeName(r)) }}</span></td><td><span class="mapping-status" :class="r.status">● {{ display(labels[r.status]) }}</span><small v-if="r.connections">{{ display(r.connections) }} {{ t('text.f049a804462a') }}</small><small v-if="r.error" class="mapping-error-text">{{ display(r.error) }}</small><small v-if="r.warning" class="mapping-warning">{{ display(r.warning) }}</small><small v-if="r.last_error" class="mapping-error-text">{{ display(r.last_error) }}</small></td><td><div class="mapping-actions"><MappingOpenLink :mapping="r" :local-desktop="localDesktop" @error="notice = $event" /><button :disabled="!r.access_addresses.length" @click="copy(r.access_addresses[0]!, r)">{{ t('text.4c6de01bbe86') }}</button><button :disabled="!!busy" @click="configure(r)">{{ t('text.051836569928') }}</button><button :disabled="!!busy" @click="action(r, ['running','connecting'].includes(r.status) ? 'stop' : 'start')">{{ display(['running','connecting'].includes(r.status) ? t('text.ca4d973c0b00') : r.status === 'error' ? t('text.b8784c8dd563') : t('text.56410fc65314')) }}</button></div></td></tr></tbody></table></div>
      <div v-if="loaded && !filtered.length" class="mapping-empty">{{ display(summary.total ? t('text.8edce10e7400') : t('text.fc144b45fb53')) }}</div><div v-if="!loaded" class="mapping-empty">{{ display(loadError ? t('text.1c1966d71842') : t('text.ff9620fafb3d')) }}</div><Pagination :label="t('text.d64c99930a61')" v-bind="list" @change="list.change($event, tableScroll)" />
    </div>
  </section>
  <Teleport to="body"><dialog ref="drawer" class="mapping-ui mapping-dialog" :data-theme="theme" :aria-label="t('text.9980a68dde86')" @cancel.prevent="close">
    <header class="mapping-dialog-heading"><div><h2>{{ display(editing ? (form.id ? t('text.4afbbdfed7e0') : t('text.e250746cb10e')) : t('text.c263674112e4')) }}</h2><small>{{ display(globalCreate ? t('text.d74277f98f8b') : targetName(currentTarget)) }}</small></div><button :disabled="!!busy" :aria-label="t('text.d1794b83ea2d')" @click="close">×</button></header>
    <div ref="drawerScroll" class="mapping-dialog-body"><MappingHelp :local-side="localSide" :local-desktop="localDesktop" /><p v-if="ownList.error" class="mapping-error" role="alert">{{ display(ownList.error) }} <button @click="ownList.retry">{{ t('text.b8784c8dd563') }}</button></p><p v-if="notice" class="mapping-notice" role="status">{{ display(notice) }}</p>
      <template v-if="!editing">
        <form class="mapping-quick" novalidate @submit.prevent="quickCreate(currentTarget)">
          <div class="mapping-quick-head"><strong>{{ t('mapping.quickTitle') }}</strong><small>{{ display(quickPortNumber ? t('mapping.quickPreview', [quickPortNumber, localSide]) : t('mapping.quickHint', [localSide])) }}</small></div>
          <div class="mapping-quick-row">
            <input v-model="quickPort" class="mapping-quick-port" type="number" min="1" max="65535" step="1" inputmode="numeric" :disabled="!!busy || !loaded" :aria-label="t('mapping.quickPort')" :placeholder="t('mapping.quickPortPlaceholder')" @input="quickError = ''">
            <select v-model="quickScope" class="mapping-quick-scope" :aria-label="t('mapping.quickScope')" :disabled="!!busy || !loaded"><option value="loopback">{{ t('text.e2d4c5024c7e') }}</option><option value="shared">{{ t('text.aecac45b6906') }}</option></select>
            <button type="submit" class="primary" :disabled="!!busy || !loaded">{{ display(busy === 'quick' ? t('mapping.quickBusy') : t('mapping.quickSubmit')) }}</button>
          </div>
          <p v-if="quickError" class="mapping-error mapping-quick-error" role="alert">{{ display(quickError) }}</p>
        </form>
        <div class="mapping-heading"><h3>{{ t('text.88bd49dad258') }} {{ display(ownList.total) }}</h3><button :disabled="!!busy || !loaded" @click="configure()">{{ t('text.9ea48f1f6488') }}</button></div><p v-if="!own.length" class="mapping-empty">{{ t('text.c82318eb700e') }}</p>
        <article v-for="r in own" :key="r.id" class="mapping-rule"><header><div><strong>{{ display(r.name) }}</strong><small>{{ display(directionName(r)) }} · {{ display(scopeName(r)) }}</small></div><span class="mapping-status" :class="r.status">● {{ display(labels[r.status]) }}</span></header><div class="mapping-route"><div><small>{{ t('text.6631d98044d0') }} {{ display(serviceSide(r)) }}</small><code>{{ display(endpoint(r.service_host, r.service_port)) }}</code></div><span>→</span><div><small>{{ t('text.12655bbe7042') }} {{ display(listenSide(r)) }}</small><code>{{ display(r.access_addresses[0] || r.bind_address) }}</code><small>{{ t('text.faf9aa976106') }} {{ display(r.bind_address) }}</small></div></div><p v-if="r.error" class="mapping-error">{{ display(r.error) }}</p><p v-if="r.warning" class="mapping-warning">{{ display(r.warning) }}</p><p v-if="r.last_error" class="mapping-error">{{ display(r.last_error) }}</p><div class="mapping-rule-footer"><small>{{ display(r.auto_start ? t('text.bcd8ce25f848') : t('text.465cf4bc77fc')) }} · {{ display(r.connections) }} {{ t('text.f049a804462a') }}</small><div class="mapping-actions"><MappingOpenLink :mapping="r" :local-desktop="localDesktop" @error="notice = $event" /><button :disabled="!r.access_addresses.length" @click="copy(r.access_addresses[0]!, r)">{{ t('text.4c6de01bbe86') }}</button><button :disabled="!!busy" @click="configure(r)">{{ t('text.051836569928') }}</button><button :disabled="!!busy" @click="action(r, ['running','connecting'].includes(r.status) ? 'stop' : 'start')">{{ display(['running','connecting'].includes(r.status) ? t('text.ca4d973c0b00') : t('text.56410fc65314')) }}</button><button class="mapping-delete" :disabled="!!busy" @click="action(r, 'delete')">{{ t('text.2f9daa828907') }}</button></div></div></article>
        <Pagination v-if="ownList.total >= 20" :label="t('text.26dd57acef37')" v-bind="ownList" @change="ownList.change($event, drawerScroll)" />
      </template>
      <form v-else :id="editorID" class="mapping-editor" @submit.prevent="save(($event as SubmitEvent).submitter?.getAttribute('value') === 'start')"><fieldset :disabled="!!busy"><div class="mapping-section-title">{{ t('text.e8df05872569') }}<small>{{ t('text.526a208d2801') }}</small></div><label v-if="globalCreate">{{ t('text.d6ccc764e2a7') }}<select v-model="form.target_id" required><option value="" disabled>{{ t('text.cbf02cab259f') }}</option><option v-for="t in targets" :key="t.id" :value="display(t.id)">{{ display(t.name) }} · {{ display(t.host) }}</option></select></label><label>{{ t('text.d44e9b3d3b31') }}<input v-model="form.name" required maxlength="60" :placeholder="t('text.e0f36dee5346')"></label><div class="mapping-directions"><label><input v-model="form.direction" type="radio" value="local" @change="changeDirection">{{ t('text.e8064639f37e') }}<small>{{ t('text.04e8168400b0') }} {{ display(localSide) }}</small></label><label><input v-model="form.direction" type="radio" value="reverse" @change="changeDirection">{{ t('text.57e1e4c2dde5') }}<small>{{ display(localSide) }}{{ t('text.5b5cee8f399e') }}</small></label></div>
        <div class="mapping-endpoints"><section class="mapping-endpoint"><h4>{{ t('text.ca757045f8c1') }} <span>{{ display(serviceSide(form)) }}</span></h4><div class="mapping-grid"><label>{{ display(form.direction === 'local' ? t('text.b9f974bff9f0') : t('text.de948cb2b193')) }}<input v-model="form.service_host" required maxlength="253"></label><label>{{ display(form.direction === 'local' ? t('text.bf16658de34f') : t('text.0da6457e7638')) }}<input v-model.number="form.service_port" type="number" required min="1" max="65535" step="1" @input="servicePortInput"></label></div><p class="mapping-hint">{{ t('text.2ad87071ba1c') }}{{ display(serviceSide(form)) }}{{ t('text.5e80b19c7ab0') }}</p>
        </section><section class="mapping-endpoint mapping-entry"><h4>{{ t('text.09b1f6d310c0') }} <span>{{ display(listenSide(form)) }}</span></h4><div class="mapping-grid"><label>{{ display(form.direction === 'local' ? t('text.b932aaccfb51') : t('text.178f4da1fab0')) }}<input v-model.number="form.listen_port" type="number" required min="1" max="65535" step="1" @input="listenEdited = true"></label><label>{{ t('text.b3e8912ac6e1') }}<select v-model="form.scope" :aria-label="t('text.b3e8912ac6e1')"><option value="loopback">{{ t('text.8c8e27463551') }}{{ display(listenSide(form)) }}{{ t('text.274675465b32') }}</option><option value="shared">{{ t('text.a94246aafadf') }}</option></select></label></div><p class="mapping-hint">{{ display(form.scope === 'loopback' ? t('text.70db2f84d080') : t('text.e22e5768cc8a')) }}</p><p v-if="form.direction === 'reverse'" class="mapping-warning">{{ t('text.362a180719e0') }}</p></section></div><label class="mapping-check"><input v-model="form.auto_start" type="checkbox">{{ display(localDesktop ? t('text.63c73c4730f4') : t('text.d09ccaa70b42')) }}{{ t('text.fff9daf699f3') }}</label><p class="mapping-preview"><strong>{{ t('text.c5ec907524b0') }}</strong>{{ display(serviceSide(form)) }} {{ display(endpoint(form.service_host, form.service_port)) }} → {{ display(listenSide(form)) }}{{ t('text.e71ac32b544b') }} {{ display(form.listen_port) }}<small>{{ display(scopeName(form)) }}</small></p><p v-if="formError" class="mapping-error" role="alert">{{ display(formError) }}</p></fieldset></form>
    </div><footer v-if="editing" class="mapping-form-footer mapping-dialog-actions"><button :disabled="!!busy" type="button" @click="cancelEdit">{{ t('text.2cd0f3be8738') }}</button><button :disabled="!!busy" type="submit" :form="editorID" value="save">{{ t('text.0adada7d466c') }}</button><button :disabled="!!busy" type="submit" :form="editorID" value="start" class="primary">{{ display(busy === 'save' ? t('text.ff509c9ba052') : t('text.fc990e978179')) }}</button></footer><footer class="mapping-dialog-footer">{{ t('text.8f6f5d8e09d6') }}{{ display(localDesktop ? t('text.b0d269c8707c') : t('text.a619969b3ce3')) }}{{ t('text.fb1ae6229f9a') }}</footer>
  </dialog></Teleport>
</template>
<style>
.mapping-ui {
  --mp-bg: var(--bg-subtle, #f8f9fc);
  --mp-card: var(--bg-surface, #ffffff);
  --mp-text: var(--text-primary, #0f172a);
  --mp-muted: var(--text-muted, #64748b);
  --mp-border: var(--border-subtle, #e6e9f2);
  --mp-border-strong: var(--border-default, #d5dbe8);
  --mp-tint: var(--accent-soft, #eef2ff);
  color: var(--mp-text);
  font-size: 13px;
  line-height: 1.55;
}

.mapping-ui[data-theme='dark'] {
  --mp-bg: #151a27;
  --mp-card: #111520;
  --mp-text: #f1f5f9;
  --mp-muted: #76859f;
  --mp-border: #1e2536;
  --mp-border-strong: #293247;
  --mp-tint: #1a2448;
}

.mapping-ui button,
.mapping-ui input,
.mapping-ui select {
  font: inherit;
  color: var(--mp-text);
  background: var(--mp-card);
  border: 1px solid var(--mp-border-strong);
  border-radius: var(--radius-sm, 8px);
  padding: 7px 11px;
  transition:
    background-color 140ms cubic-bezier(0.2, 0, 0, 1),
    border-color 140ms cubic-bezier(0.2, 0, 0, 1),
    box-shadow 140ms cubic-bezier(0.2, 0, 0, 1);
}

.mapping-ui button:hover:not(:disabled) {
  background: var(--bg-hover, #eef1fa);
  border-color: var(--border-strong, #b6c0d4);
}

.mapping-ui button.primary {
  color: #ffffff;
  background: var(--accent, #3b5bfd);
  border-color: var(--accent, #3b5bfd);
  font-weight: 600;
}

.mapping-ui button.primary:hover:not(:disabled) {
  background: var(--accent-hover, #2d4be8);
  border-color: var(--accent-hover, #2d4be8);
}

.mapping-ui button:disabled {
  opacity: 0.48;
  cursor: not-allowed;
}

.mapping-ui input,
.mapping-ui select {
  width: 100%;
  min-width: 0;
}

.mapping-ui select {
  cursor: pointer;
}

.mapping-ui input:focus,
.mapping-ui select:focus {
  outline: none;
  border-color: var(--accent, #0c796d);
  box-shadow: 0 0 0 3px var(--accent-ring, rgba(12, 121, 109, 0.16));
}

.mapping-ui label {
  display: flex;
  flex-direction: column;
  gap: 6px;
  font-size: 12px;
  font-weight: 550;
}

.mapping-ui small {
  color: var(--mp-muted);
  font-size: 11px;
}

.mapping-ui h2 {
  color: var(--mp-text);
}

.mapping-heading {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  margin-bottom: 18px;
}

.mapping-page-heading {
  font-size: 14px;
  line-height: 1.55;
}

.mapping-page-heading .primary {
  font-weight: 600;
}

.mapping-heading p {
  margin: 0;
  color: var(--mp-muted);
}

.mapping-heading button {
  white-space: nowrap;
}

.mapping-stats {
  display: grid;
  grid-template-columns: repeat(4, 1fr);
  gap: 12px;
  margin-bottom: 16px;
}

.mapping-stats > div {
  padding: 14px 16px;
  border: 1px solid var(--mp-border);
  background: var(--mp-card);
  border-radius: var(--radius-md, 10px);
  box-shadow: var(--shadow-xs);
}

.mapping-stats strong {
  display: block;
  font-size: 24px;
  font-weight: 700;
  font-variant-numeric: tabular-nums;
  letter-spacing: -0.02em;
}

.mapping-stats strong small {
  margin-left: 8px;
  font-weight: 400;
}

.mapping-panel {
  border: 1px solid var(--mp-border);
  border-radius: var(--radius-md, 10px);
  background: var(--mp-card);
  box-shadow: var(--shadow-xs);
  overflow: hidden;
}

.mapping-quick {
  border: 1px solid var(--mp-border-strong);
  border-radius: var(--radius-md, 10px);
  background: var(--mp-card);
  box-shadow: var(--shadow-xs);
  padding: 12px 14px;
  margin-bottom: 14px;
}

.mapping-quick-head {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 4px 10px;
  margin-bottom: 10px;
}

.mapping-quick-head strong {
  font-size: 13px;
  font-weight: 650;
}

.mapping-quick-row {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
}

.mapping-quick-row .mapping-quick-target {
  flex: 1 1 160px;
  min-width: 140px;
  max-width: 240px;
}

.mapping-quick-row .mapping-quick-port {
  flex: 1 1 160px;
  min-width: 130px;
}

.mapping-quick-row .mapping-quick-scope {
  flex: 0 1 180px;
  width: auto;
  min-width: 140px;
}

.mapping-quick-row button {
  flex: 0 0 auto;
  white-space: nowrap;
}

.mapping-quick-error {
  margin: 10px 0 0;
}

.mapping-filters {
  display: flex;
  flex-wrap: wrap;
  justify-content: flex-end;
  gap: 8px;
  padding: 12px 14px;
  border-bottom: 1px solid var(--mp-border);
  background: var(--mp-card);
}

.mapping-filters select,
.mapping-filters button {
  height: 30px;
  font-size: 12px;
  line-height: 1.4;
  padding-top: 4px;
  padding-bottom: 4px;
}

.mapping-filters select {
  width: 136px;
  background: var(--bg-input-subtle, #f8fbfa);
}

.mapping-table-scroll {
  overflow: auto;
}

.mapping-table {
  min-width: 1100px;
  width: 100%;
  border-collapse: collapse;
  white-space: normal;
}

.mapping-table th,
.mapping-table td {
  padding: 12px 12px;
  border-bottom: 1px solid var(--mp-border);
  background: var(--mp-card);
  font-size: 12px;
}

.mapping-table th {
  background: var(--mp-bg);
  color: var(--mp-muted);
  font-weight: 600;
}

.mapping-table tbody tr:hover td {
  background: var(--mp-bg);
}

.mapping-table tbody tr:last-child td {
  border-bottom: 0;
}

.mapping-table strong,
.mapping-table small {
  display: block;
  overflow-wrap: anywhere;
}

.mapping-table td:nth-child(1) { max-width: 160px; }
.mapping-table td:nth-child(6) { max-width: 190px; }

.mapping-ui code {
  font-family: var(--font-mono);
  font-size: 11.5px;
  color: var(--mp-text);
  overflow-wrap: anywhere;
}

.mapping-address {
  color: var(--accent-text, #0a685e);
  font-family: var(--font-mono);
  font-size: 11.5px;
  font-weight: 600;
  white-space: nowrap;
}

.mapping-ui .mapping-link {
  padding: 0;
  border: 0;
  background: transparent;
  color: var(--accent-text, #0a685e);
  font-weight: 550;
  text-align: left;
}

.mapping-ui .mapping-link:hover {
  background: transparent;
  text-decoration: underline;
  text-underline-offset: 3px;
}

.mapping-scope {
  display: inline-block;
  border-radius: var(--radius-xs, 5px);
  padding: 2px 7px;
  background: var(--mp-tint);
  border: 1px solid var(--accent-border, #9bd0c2);
  color: var(--accent-text, #0a685e);
  font-size: 10px;
  font-weight: 550;
  margin-top: 4px;
}

.mapping-scope.shared {
  background: var(--warning-bg, #fef4e4);
  border-color: var(--warning-border, #f0d6a4);
  color: var(--warning-text, #945d14);
}

.mapping-status {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  white-space: nowrap;
  background: var(--neutral-pill-bg, #eef2f1);
  border: 1px solid var(--neutral-pill-border, #dce4e1);
  color: var(--neutral-pill-text, #5f716c);
  font-size: 10.5px;
  font-weight: 600;
  border-radius: var(--radius-full, 9999px);
  padding: 2px 8px;
}

.mapping-status.running {
  background: var(--success-bg, #e7f7ef);
  border-color: var(--success-border, #bce6d0);
  color: var(--success-text, #147852);
}

.mapping-status.error {
  background: var(--danger-bg, #fef0ee);
  border-color: var(--danger-border, #f4c6c1);
  color: var(--danger-text, #bd3535);
}

.mapping-status.connecting {
  background: var(--warning-bg, #fef4e4);
  border-color: var(--warning-border, #f0d6a4);
  color: var(--warning-text, #945d14);
}

.mapping-actions {
  display: flex;
  gap: 5px;
  flex-wrap: wrap;
}

.mapping-actions .mapping-open {
  border: 1px solid var(--accent-border, #9bd0c2);
  border-radius: var(--radius-sm, 7px);
  background: var(--mp-tint);
  color: var(--accent-text, #0a685e);
  font-weight: 600;
  text-decoration: none;
}

.mapping-actions .mapping-open:hover {
  background: var(--accent-soft-hover, #d8efe8);
}

.mapping-open-disabled {
  display: inline-flex;
  cursor: help;
}

.mapping-open-disabled button {
  pointer-events: none;
}

.mapping-actions button,
.mapping-actions .mapping-open {
  padding: 4px 8px;
  white-space: nowrap;
  font-size: 11px;
}

.mapping-ui .mapping-error-text {
  color: var(--danger-text, #bd3535);
}

.mapping-error {
  padding: 10px 12px;
  background: var(--danger-bg, #fef0ee);
  border: 1px solid var(--danger-border, #f4c6c1);
  border-radius: var(--radius-sm, 7px);
  color: var(--danger-text, #bd3535);
}

.mapping-warning {
  font-size: 12px;
  color: var(--warning-text, #945d14);
}

.mapping-notice {
  padding: 10px 12px;
  background: var(--success-bg, #e7f7ef);
  border: 1px solid var(--success-border, #bce6d0);
  color: var(--success-text, #147852);
  border-radius: var(--radius-sm, 7px);
  overflow-wrap: anywhere;
}

.mapping-empty {
  text-align: center;
  padding: 36px 16px;
  color: var(--mp-muted);
}

.mapping-count {
  padding: 12px 16px;
  color: var(--mp-muted);
  font-size: 11px;
}

.mapping-hint {
  font-size: 12px;
  color: var(--mp-muted);
  margin: 8px 0 14px;
}

/* Mapping Dialog & Editor */
.mapping-dialog {
  border: 1px solid var(--mp-border-strong);
  border-radius: var(--radius-lg, 14px);
  margin: auto;
  padding: 0;
  width: 860px;
  max-width: calc(100vw - 32px);
  height: auto;
  max-height: 90vh;
  max-height: 90dvh;
  overflow: hidden;
  background: var(--mp-bg);
  box-shadow: var(--shadow-lg);
}

.mapping-dialog[open] {
  display: flex;
  flex-direction: column;
}

.mapping-dialog::backdrop {
  background: var(--bg-backdrop, rgba(11, 28, 27, 0.48));
  backdrop-filter: blur(4px);
}

.mapping-dialog-heading {
  flex-shrink: 0;
  padding: 18px 22px;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 15px;
  border-bottom: 1px solid var(--mp-border);
  background: var(--mp-card);
}

.mapping-dialog-heading h2 {
  font-size: 18px;
  font-weight: 650;
}

.mapping-dialog-heading small {
  display: block;
  margin-top: 3px;
}

.mapping-dialog-heading button {
  font-size: 20px;
  border: 0;
  background: transparent;
  width: 30px;
  height: 30px;
  padding: 0;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  color: var(--mp-muted);
}

.mapping-dialog-body {
  min-height: 0;
  overflow: auto;
  padding: 18px 22px;
  flex: 1;
}

.mapping-dialog-footer {
  flex-shrink: 0;
  padding: 12px 22px;
  background: var(--mp-card);
  border-top: 1px solid var(--mp-border);
  font-size: 11px;
  color: var(--mp-muted);
}

.mapping-rule,
.mapping-editor {
  background: var(--mp-card);
  border: 1px solid var(--mp-border-strong);
  border-radius: var(--radius-md, 10px);
  padding: 16px;
  margin-bottom: 12px;
  box-shadow: var(--shadow-xs);
}

.mapping-editor {
  padding: 18px;
  margin-bottom: 0;
}

.mapping-rule header {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 10px;
}

.mapping-rule header small {
  display: block;
  margin-top: 3px;
}

.mapping-route {
  display: grid;
  grid-template-columns: 1fr auto 1fr;
  gap: 12px;
  margin: 14px 0;
  padding: 10px 12px;
  border-radius: var(--radius-sm, 7px);
  background: var(--mp-bg);
  border: 1px solid var(--mp-border);
  align-items: center;
}

.mapping-route small {
  display: block;
}

.mapping-rule-footer {
  border-top: 1px solid var(--mp-border);
  padding-top: 10px;
  display: flex;
  justify-content: space-between;
  gap: 10px;
  align-items: center;
}

.mapping-ui .mapping-delete {
  color: var(--danger-text, #bd3535);
}

.mapping-editor fieldset {
  border: 0;
  padding: 0;
  margin: 0;
  min-width: 0;
}

.mapping-editor label {
  margin: 10px 0;
}

.mapping-editor h3 {
  margin: 0 0 12px;
}

.mapping-editor h4 {
  margin: 16px 0 10px;
  border-top: 1px solid var(--mp-border);
  padding-top: 13px;
  font-size: 13px;
}

.mapping-section-title {
  font-size: 14px;
  font-weight: 650;
  margin-bottom: 14px;
}

.mapping-section-title small {
  display: block;
  font-weight: 400;
  margin-top: 3px;
}

.mapping-directions {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: 12px;
  margin: 16px 0 18px;
}

.mapping-directions label {
  display: block;
  border: 1px solid var(--mp-border-strong);
  border-radius: var(--radius-sm, 7px);
  padding: 12px;
  cursor: pointer;
  font-weight: 600;
  margin: 0;
  transition: border-color 140ms ease, background-color 140ms ease;
}

.mapping-directions label:hover {
  border-color: var(--accent-border, #9bd0c2);
}

.mapping-directions label:has(input:checked) {
  background: var(--mp-tint);
  border-color: var(--accent, #0c796d);
  box-shadow: inset 0 0 0 1px var(--accent, #0c796d);
}

.mapping-directions small {
  display: block;
  margin-top: 4px;
  font-weight: 400;
}

.mapping-ui input[type='radio'],
.mapping-ui input[type='checkbox'] {
  width: auto;
  accent-color: var(--accent, #0c796d);
}

.mapping-grid {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: 12px;
}

.mapping-grid label {
  margin: 0;
}

.mapping-endpoints {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: 14px;
  margin-bottom: 16px;
}

.mapping-endpoint {
  min-width: 0;
  border: 1px solid var(--mp-border-strong);
  border-radius: var(--radius-md, 10px);
  padding: 14px;
  background: var(--mp-bg);
}

.mapping-entry {
  border-top: 3px solid var(--accent, #0c796d);
  padding-top: 12px;
}

.mapping-editor .mapping-endpoint h4 {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  border: 0;
  padding: 0;
  margin: 0 0 14px;
  font-size: 13.5px;
}

.mapping-endpoint h4 span {
  font-size: 11px;
  font-weight: 500;
  color: var(--mp-muted);
}

.mapping-endpoint .mapping-grid {
  grid-template-columns: 1fr;
}

.mapping-endpoint .mapping-hint {
  margin-bottom: 0;
}

.mapping-entry input {
  font-weight: 600;
}

.mapping-endpoint .mapping-warning {
  margin: 10px 0 0;
}

.mapping-editor .mapping-check {
  flex-direction: row;
  align-items: center;
  font-weight: 450;
}

.mapping-preview {
  border-left: 3px solid var(--accent, #0c796d);
  padding: 11px 14px;
  background: var(--mp-tint);
  border-radius: 0 var(--radius-sm, 7px) var(--radius-sm, 7px) 0;
  line-height: 1.75;
  overflow-wrap: anywhere;
}

.mapping-preview > strong {
  display: block;
  font-size: 12px;
  margin-bottom: 2px;
}

.mapping-preview small {
  display: block;
}

.mapping-form-footer {
  display: flex;
  justify-content: flex-end;
  gap: 8px;
  border-top: 1px solid var(--mp-border);
  padding-top: 14px;
  margin-top: 16px;
}

.mapping-dialog-actions {
  flex-shrink: 0;
  margin: 0;
  padding: 12px 22px;
  background: var(--mp-card);
}

@media (max-width: 800px) {
  .mapping-stats {
    grid-template-columns: 1fr 1fr;
    gap: 8px;
  }
  .mapping-stats > div {
    padding: 10px 12px;
  }
  .mapping-dialog-heading,
  .mapping-dialog-body {
    padding: 16px;
  }
  .mapping-dialog-footer {
    flex-shrink: 0;
    padding: 11px 16px;
  }
  .mapping-rule-footer {
    align-items: flex-start;
    flex-direction: column;
  }
  .mapping-filters select {
    flex: 1;
    min-width: 130px;
  }
  .mapping-directions {
    gap: 8px;
  }
  .mapping-directions label {
    padding: 10px;
  }
  .mapping-route {
    gap: 8px;
  }
}

@media (max-width: 600px) {
  .mapping-dialog-actions {
    padding: 11px 16px;
  }
  .mapping-dialog {
    max-width: calc(100vw - 20px);
    max-height: 94vh;
    max-height: 94dvh;
    border-radius: 12px;
  }
  .mapping-dialog-heading,
  .mapping-dialog-body {
    padding: 14px;
  }
  .mapping-editor {
    padding: 14px;
  }
  .mapping-endpoints {
    grid-template-columns: 1fr;
  }
  .mapping-form-footer {
    flex-wrap: wrap;
  }
  .mapping-quick {
    padding: 12px;
  }
  .mapping-quick-row .mapping-quick-target,
  .mapping-quick-row .mapping-quick-port,
  .mapping-quick-row .mapping-quick-scope,
  .mapping-quick-row button {
    flex: 1 1 100%;
    max-width: none;
    min-width: 0;
  }
}
</style>

<style scoped>
.mapping-description{display:flex;align-items:baseline;flex-wrap:wrap;gap:4px 8px}
</style>
