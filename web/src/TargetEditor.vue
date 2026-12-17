<script setup lang="ts">
import { msg, t, display } from './i18n'
import ChevronIcon from './ChevronIcon.vue'
import { computed, nextTick, reactive, ref, watch } from 'vue'
import { api, type Target, type TargetOption, type TargetLogin, type TargetRelay, type PutResult } from './api'
import type { TunnelOption } from './tunnels'
import { randomID } from './random-id'

const props = defineProps<{ tags: string[]; sourceIP: string; targets?: TargetOption[]; tunnels?: TunnelOption[] }>()
const emit = defineEmits<{ saved: [result: PutResult]; delete: [target: Target] }>()
type Login = TargetLogin & { auth_mode: 'password' | 'private_key' | 'shared'; credential_target_id: string; credential_login_id: string; passwordVisible: boolean; revealedPassword: string; keyVisible: boolean; revealedKey: string; passphraseVisible: boolean; revealedPassphrase: string; target_password: string; target_private_key: string; target_key_passphrase: string; saved_type: string; importVersion: number }
type Relay = TargetRelay & { password: string; automatic: boolean; saved: boolean; expires: string; expiryPreset: number | null }
const dialog = ref<HTMLDialogElement>()
const windowsGuideDialog = ref<HTMLDialogElement>()
function openWindowsGuide() {
  windowsGuideDialog.value?.showModal()
}
function closeWindowsGuide() {
  windowsGuideDialog.value?.close()
}
function applyWindowsPreset() {
  form.os_type = 'windows'
  form.host = 'agent.internal'
  form.port = 22
  form.host_fingerprint = ''
  form.vnc_enabled = true
  if (!form.vnc_port) form.vnc_port = 5900
  vncSection.value = true
  const def = form.logins.find(item => item.id === form.default_login_id) || form.logins[0]
  if (def && !def.user.trim()) def.user = 'windows'
  closeWindowsGuide()
}
function selectOSType(next: 'linux' | 'windows') {
  form.os_type = next
  if (next === 'linux') {
    form.vnc_enabled = false
    vncSection.value = false
    return
  }
  form.vnc_enabled = true
  if (!form.vnc_port) form.vnc_port = 5900
  vncSection.value = false
  if (!editing.value && !form.host.trim()) {
    form.host = 'agent.internal'
    form.port = 22
    const def = form.logins.find(item => item.id === form.default_login_id) || form.logins[0]
    if (def && !def.user.trim()) def.user = 'windows'
  }
}
const revealingPassword = ref(false)
let revealVersion = 0
type SecretKind = 'password' | 'key' | 'passphrase'
const secretFields = {
 password: { visible: 'passwordVisible', revealed: 'revealedPassword', draft: 'target_password', response: 'password' },
 key: { visible: 'keyVisible', revealed: 'revealedKey', draft: 'target_private_key', response: 'private_key' },
 passphrase: { visible: 'passphraseVisible', revealed: 'revealedPassphrase', draft: 'target_key_passphrase', response: 'passphrase' },
} as const
async function toggleSecret(login: Login, kind: SecretKind) {
 const field = secretFields[kind]
 if (login[field.visible]) {
  login[field.visible] = false; login[field.revealed] = ''
  return
 }
 const version = ++revealVersion
 revealingPassword.value = true; error.value = ''
 try {
  let value = login[field.draft]
  const savedType = kind === 'password' ? 'password' : 'private_key'
  if (!value && editing.value && login.saved_type === savedType) {
   const result = await api<{ credential: Record<string, string> }>(`/targets/${encodeURIComponent(form.id)}/logins/${encodeURIComponent(login.id)}/credentials`, 'POST', {})
   value = result.credential[field.response] || ''
  }
  if (version !== revealVersion || !dialog.value?.open) return
  if (!login[field.draft]) login[field.revealed] = value
  login[field.visible] = true
 } catch {
  if (version === revealVersion) error.value = msg('editor.showSecretFailed')
 } finally {
  if (version === revealVersion) revealingPassword.value = false
 }
}
function hideSecrets(login: Login) {
 login.passwordVisible = login.keyVisible = login.passphraseVisible = false
 login.revealedPassword = login.revealedKey = login.revealedPassphrase = ''
}

const formElement = ref<HTMLFormElement>()
const originalTarget = ref<Target>()
const editing = ref(false), busy = ref(false), probing = ref(false), testing = ref(false), error = ref(''), testNotice = ref('')
const tagInput = ref(''), pickingTags = ref(false), activeLogin = ref('')
const relaySection = ref(false), sourceSection = ref(true), fingerprintSection = ref(false), vncSection = ref(false)
const form = reactive({ id: '', revision: 0, name: '', slug: '', remark: '', jump_target_id: '', tunnel_id: '', host: '', port: 22, enabled: true, os_type: 'linux' as 'linux' | 'windows', vnc_enabled: false, vnc_host: '', vnc_port: 5900, vnc_password: '', has_vnc_password: false, clear_vnc_password: false, tags: [] as string[], logins: [] as Login[], relays: [] as Relay[], default_login_id: '', host_fingerprint: '', legacy_ssh: false, sources: '', root_password_mode: 'same_as_login' as 'same_as_login' | 'custom', root_password: '', has_root_password: false })
const rootPasswordVisible = ref(false)
watch(activeLogin, () => {
 revealVersion++; revealingPassword.value = false
 form.logins.forEach(hideSecrets)
})
const privateSources = '10.0.0.0/8\n172.16.0.0/12\n192.168.0.0/16\n127.0.0.0/8'
const selectedDefault = computed(() => form.logins.find(login => login.id === form.default_login_id))
const tagOptions = computed(() => [...new Set([...props.tags, ...form.tags])].filter(tag => !tagInput.value || tag.includes(tagInput.value)))
const validRelays = computed(() => form.relays.filter(relay => relay.enabled).length)
const jumpOptions = computed(() => {
  const list = props.targets || []
  const byID = new Map(list.map(item => [item.id, item]))
  const wouldCycle = (candidateID: string) => {
    if (!form.id) return false
    const seen = new Set<string>([form.id])
    let cur: string | undefined = candidateID
    for (let depth = 0; cur && depth < 16; depth++) {
      if (seen.has(cur)) return true
      seen.add(cur)
      cur = byID.get(cur)?.jump_target_id
    }
    return false
  }
  return list.filter(item => item.id !== form.id && !wouldCycle(item.id))
})
const hasMissingJumpOption = computed(() => !!form.jump_target_id && !jumpOptions.value.some(item => item.id === form.jump_target_id))
const tunnelOptions = computed(() =>
  (props.tunnels || []).filter(item => (item.os_type === 'windows' ? 'windows' : 'linux') === form.os_type),
)
const hasMissingTunnelOption = computed(() => !!form.tunnel_id && !tunnelOptions.value.some(item => item.id === form.tunnel_id))
const selectedTunnelOption = computed(() => tunnelOptions.value.find(item => item.id === form.tunnel_id))
const usesTunnelTokenAuth = computed(() => form.os_type === 'windows' && !!form.tunnel_id && form.host.trim().toLowerCase() === 'agent.internal')
const credentialTargetOptions = computed(() => (props.targets || []).filter(item => item.id !== form.id && (item.logins || []).some(login => !login.credential_target_id)))
function credentialLoginOptions(targetID: string) {
  const target = credentialTargetOptions.value.find(item => item.id === targetID)
  return (target?.logins || []).filter(login => !login.credential_target_id)
}
function hasMissingCredentialTarget(login: Login) {
  return !!login.credential_target_id && !credentialTargetOptions.value.some(item => item.id === login.credential_target_id)
}
function onAuthModeChange(login: Login) {
  clearLogin(login)
  if (login.auth_mode === 'shared') {
    if (login.credential_target_id) onCredentialTargetChange(login)
    return
  }
  login.auth_type = login.auth_mode
  login.credential_target_id = ''
  login.credential_login_id = ''
}
function onCredentialTargetChange(login: Login) {
  const options = credentialLoginOptions(login.credential_target_id)
  if (!options.length) {
    login.credential_login_id = ''
    return
  }
  const sourceTarget = credentialTargetOptions.value.find(item => item.id === login.credential_target_id)
  const picked = options.find(item => item.id === login.credential_login_id) || options.find(item => item.id === sourceTarget?.default_login_id) || options[0]!
  login.credential_login_id = picked.id
  login.auth_type = picked.auth_type
  if (!login.user.trim() && picked.user) login.user = picked.user
}
function onCredentialLoginChange(login: Login) {
  const picked = credentialLoginOptions(login.credential_target_id).find(item => item.id === login.credential_login_id)
  if (!picked) return
  login.auth_type = picked.auth_type
  if (!login.user.trim() && picked.user) login.user = picked.user
}
function onJumpChange() {
  if (form.jump_target_id) form.tunnel_id = ''
}
function onTunnelChange() {
  if (form.tunnel_id) form.jump_target_id = ''
}
function tunnelOptionLabel(item: TunnelOption) {
  const status = item.online ? msg('tunnel.statusOnline') : !item.enabled ? msg('tunnel.statusDisabled') : item.status === 'pending' ? msg('tunnel.statusPending') : msg('tunnel.statusOffline')
  const lan = item.local_ips?.length ? ` · ${item.local_ips[0]}` : ''
  return `${item.name}${lan} · ${status}`
}
function makeLogin(login?: TargetLogin): Login {
  const shared = !!login?.credential_target_id
  return {
    auth_mode: shared ? 'shared' : (login?.auth_type || 'password'),
    credential_target_id: login?.credential_target_id || '',
    credential_login_id: login?.credential_login_id || '',
    passwordVisible: false, revealedPassword: '', keyVisible: false, revealedKey: '', passphraseVisible: false, revealedPassphrase: '',
    id: login?.id || randomID(), user: login?.user || '', auth_type: login?.auth_type || 'password',
    target_password: '', target_private_key: '', target_key_passphrase: '', saved_type: shared ? '' : (login?.auth_type || ''), importVersion: 0,
  }
}
function setExpiry(relay: Relay, hours: number) { relay.expiryPreset = hours; relay.expires = hours ? new Date(Date.now()+hours*3600000).toISOString() : '' }
function makeRelay(loginID: string, relay?: TargetRelay): Relay {
  return { id: relay?.id || randomID(), username: relay?.username || '', login_id: relay?.login_id || loginID, enabled: relay?.enabled ?? true, password: '', automatic: !relay, saved: !!relay, expires: relay?.expires_at || '', expiryPreset: relay?.expires_at ? null : 0 }
}
async function show(target?: Target, showRelays = false) {
  clearSecrets()
  originalTarget.value = target
  editing.value = !!target
  const logins = (target?.logins?.length ? target.logins : target ? [{ id: 'default', user: target.user, auth_type: target.auth_type }] : []).map(makeLogin)
  if (!logins.length) logins.push(makeLogin())
  const defaultID = target?.default_login_id || logins[0]!.id
  const relays = target?.relays?.length ? target.relays.map(relay => makeRelay(defaultID, relay)) : [makeRelay(defaultID, target ? { id: 'default', username: target.relay_user, login_id: defaultID, enabled: true, expires_at: target.relay_expires_at } : undefined)]
  const resolvedOS: 'linux' | 'windows' = target?.os_type === 'windows' || target?.vnc_enabled ? 'windows' : 'linux'
  Object.assign(form, { id: target?.id || '', revision: target?.revision || 0, name: target?.name || '', slug: target?.slug || '', remark: target?.remark || '', jump_target_id: target?.jump_target_id || '', tunnel_id: target?.tunnel_id || '', host: target?.host || '', port: target?.port || 22, enabled: target?.enabled ?? true, os_type: resolvedOS, vnc_enabled: resolvedOS === 'windows' ? (target ? !!target.vnc_enabled : true) : false, vnc_host: target?.vnc_host || '', vnc_port: target?.vnc_port || 5900, vnc_password: '', has_vnc_password: !!target?.has_vnc_password, clear_vnc_password: false, tags: [...target?.tags || []], logins, relays, default_login_id: defaultID, host_fingerprint: target?.host_fingerprint || '', legacy_ssh: !!target?.legacy_ssh, sources: target ? target.allowed_sources.join('\n') : privateSources, root_password_mode: target?.root_password_mode === 'custom' ? 'custom' : 'same_as_login', root_password: '', has_root_password: !!target?.has_root_password })
  vncSection.value = false
  activeLogin.value = logins[0]!.id
  tagInput.value = ''; pickingTags.value = false; error.value = ''; testNotice.value = ''
  sourceSection.value = true
  fingerprintSection.value = false
  relaySection.value = showRelays
  await nextTick(); dialog.value?.showModal()
}
async function duplicate(target: Target) {
  clearSecrets()
  originalTarget.value = undefined
  editing.value = false
  const sourceLogins = target.logins?.length ? target.logins : [{ id: 'default', user: target.user, auth_type: target.auth_type }]
  const loginIDMap = new Map<string, string>()
  const logins = sourceLogins.map(item => {
    const freshID = randomID()
    loginIDMap.set(item.id, freshID)
    const login = makeLogin({ id: freshID, user: item.user, auth_type: item.auth_type, credential_target_id: item.credential_target_id, credential_login_id: item.credential_login_id })
    login.saved_type = ''
    return login
  })
  if (!logins.length) logins.push(makeLogin())
  const defaultID = (target.default_login_id && loginIDMap.get(target.default_login_id)) || logins[0]!.id
  const relays = [makeRelay(defaultID)]
  Object.assign(form, {
    id: '',
    revision: 0,
    name: t('target.duplicateName', [target.name]),
    slug: '',
    remark: target.remark || '',
    jump_target_id: target.jump_target_id || '',
    tunnel_id: target.tunnel_id || '',
    host: target.host || '',
    port: target.port || 22,
    enabled: target.enabled ?? true,
    tags: [...(target.tags || [])],
    logins,
    relays,
    default_login_id: defaultID,
    host_fingerprint: '',
    legacy_ssh: !!target.legacy_ssh,
    sources: target.allowed_sources.length ? target.allowed_sources.join('\n') : privateSources,
    root_password_mode: target.root_password_mode === 'custom' ? 'custom' : 'same_as_login',
    root_password: '',
    has_root_password: false,
  })
  activeLogin.value = logins[0]!.id
  tagInput.value = ''; pickingTags.value = false; error.value = ''; testNotice.value = ''
  sourceSection.value = true
  fingerprintSection.value = false
  relaySection.value = false
  await nextTick(); dialog.value?.showModal()
}
function clearLogin(login: Login) { revealVersion++; revealingPassword.value = false; hideSecrets(login); login.importVersion++; login.target_password = ''; login.target_private_key = ''; login.target_key_passphrase = '' }
function clearSecrets() { form.logins.forEach(clearLogin); form.relays.forEach(relay => { relay.password = '' }); form.root_password = ''; rootPasswordVisible.value = false }
function close() { if (!busy.value) { dialog.value?.close(); clearSecrets() } }
function addLogin() {
  const login = makeLogin(); form.logins.push(login); activeLogin.value = login.id
}
function removeLogin(login: Login) {
  if (form.relays.some(relay => relay.login_id === login.id)) {
    relaySection.value = true; error.value = msg('text.8781cd68e08b'); return
  }
  clearLogin(login); form.logins = form.logins.filter(item => item.id !== login.id)
  if (form.default_login_id === login.id) form.default_login_id = form.logins[0]!.id
  activeLogin.value = form.logins[0]!.id; error.value = ''
}
const hasCurrentSource = computed(() => form.sources.split(/[\s,，]+/).includes(props.sourceIP))
function addCurrentSource() {
  if (!props.sourceIP || hasCurrentSource.value) return
  form.sources = [props.sourceIP, ...form.sources.split(/[\s,，]+/).filter(Boolean)].join('\n')
}
const hasAllSource = computed(() => form.sources.split(/[\s,，]+/).includes('0.0.0.0/0'))
function addAllSource() {
  if (hasAllSource.value) return
  form.sources = ['0.0.0.0/0', ...form.sources.split(/[\s,，]+/).filter(Boolean)].join('\n')
}
function toggleTag(tag: string) { form.tags = form.tags.includes(tag) ? form.tags.filter(item => item !== tag) : [...form.tags, tag] }
function addTag() {
  const tag = tagInput.value.trim()
  if (!tag) return
  if (!form.tags.includes(tag)) form.tags.push(tag)
  tagInput.value = ''
}
async function importKey(event: Event, login: Login) {
  const input = event.target as HTMLInputElement, file = input.files?.[0]
  input.value = ''
  if (!file) return
  const version = ++login.importVersion
  try {
    if (file.size > 32 * 1024) throw new Error(msg('text.1c70eb03cfff'))
    const key = await file.text()
    if (version !== login.importVersion || !dialog.value?.open) return
    login.target_private_key = key; login.target_key_passphrase = ''
  } catch (e) { if (version === login.importVersion) error.value = message(e) }
}
function message(e: unknown) { return e instanceof Error ? e.message : msg('text.e113c7d13e87') }
async function probe() {
  probing.value = true; error.value = ''; testNotice.value = ''; fingerprintSection.value = true
  const host = form.host, port = Number(form.port), jump = form.jump_target_id, tunnel = form.tunnel_id, legacySSH = form.legacy_ssh
  try {
    const result = await api<{ fingerprint: string }>('/probe', 'POST', { host, port, jump_target_id: jump, tunnel_id: tunnel, legacy_ssh: legacySSH })
    if (host === form.host && port === Number(form.port) && jump === form.jump_target_id && tunnel === form.tunnel_id && dialog.value?.open) form.host_fingerprint = result.fingerprint
  } catch (e) { error.value = message(e) }
  finally { probing.value = false }
}
async function testConnection() {
  if (busy.value || probing.value || testing.value) return
  error.value = ''; testNotice.value = ''
  const host = form.host.trim(), port = Number(form.port), jump = form.jump_target_id, tunnel = form.tunnel_id
  if (!host || !Number.isInteger(port) || port < 1 || port > 65535) {
    error.value = msg('editor.testMissingHost')
    return
  }
  const login = form.logins.find(item => item.id === activeLogin.value) || selectedDefault.value || form.logins[0]
  if (!login || !login.user.trim()) {
    if (login) activeLogin.value = login.id
    error.value = msg('editor.testMissingAccount')
    return
  }
  if (login.auth_mode === 'shared' && !login.credential_target_id) {
    activeLogin.value = login.id
    error.value = msg('editor.testMissingCredentialTarget')
    return
  }
  testing.value = true
  try {
    const result = await api<{ ok: boolean; fingerprint?: string }>('/targets/test-draft', 'POST', {
      target_id: editing.value ? form.id : '',
      login_id: login.id,
      host,
      port,
      jump_target_id: jump,
      tunnel_id: tunnel,
      host_fingerprint: form.host_fingerprint.trim(),
      legacy_ssh: form.legacy_ssh,
      user: login.user.trim(),
      auth_type: login.auth_mode === 'shared' ? login.auth_type : login.auth_mode,
      credential_target_id: login.auth_mode === 'shared' ? login.credential_target_id : '',
      credential_login_id: login.auth_mode === 'shared' ? login.credential_login_id : '',
      target_password: login.auth_mode === 'shared' ? '' : login.target_password,
      target_private_key: login.auth_mode === 'shared' ? '' : login.target_private_key,
      target_key_passphrase: login.auth_mode === 'shared' ? '' : login.target_key_passphrase,
    })
    if (host === form.host.trim() && port === Number(form.port) && jump === form.jump_target_id && tunnel === form.tunnel_id && dialog.value?.open) {
      if (!form.host_fingerprint.trim() && result.fingerprint) {
        form.host_fingerprint = result.fingerprint
        testNotice.value = msg('editor.testSuccessWithFingerprint', [login.user.trim()])
      } else {
        testNotice.value = msg('editor.testSuccess', [login.user.trim()])
      }
    }
  } catch (e) { error.value = message(e) }
  finally { testing.value = false }
}
function revealInvalid(input: HTMLElement) {
  const login = input.closest<HTMLElement>('[data-login-id]')?.dataset.loginId
  if (login) activeLogin.value = login
  if (input.closest('[data-relays]')) relaySection.value = true
  if (input.closest('[data-sources]')) sourceSection.value = true
}
async function save() {
  if (busy.value || probing.value || testing.value) return
  error.value = ''; testNotice.value = ''; addTag()
  if (form.os_type === 'windows' && !form.tunnel_id) {
    error.value = msg('editor.windowsTunnelRequired')
    return
  }
  const invalidField = formElement.value?.querySelector<HTMLElement>('input:invalid, textarea:invalid, select:invalid')
  if (invalidField) { revealInvalid(invalidField); await nextTick(); formElement.value?.reportValidity(); invalidField.focus(); return }
  busy.value = true
  try {
    const result = await api<PutResult>(editing.value ? `/targets/${encodeURIComponent(form.id)}` : '/targets', editing.value ? 'PUT' : 'POST', {
      id: form.id, revision: form.revision, name: form.name, slug: form.slug, remark: form.remark, jump_target_id: form.jump_target_id, tunnel_id: form.tunnel_id, host: form.host, port: Number(form.port), enabled: form.enabled, os_type: form.os_type, vnc_enabled: form.os_type === 'windows' && form.vnc_enabled, vnc_host: form.os_type === 'windows' && form.vnc_enabled ? form.vnc_host.trim() : '', vnc_port: form.os_type === 'windows' && form.vnc_enabled ? Number(form.vnc_port || 5900) : 0, vnc_password: form.os_type === 'windows' && form.vnc_enabled ? form.vnc_password : '', clear_vnc_password: form.os_type === 'windows' && form.vnc_enabled && form.clear_vnc_password && !form.vnc_password, tags: form.tags,
      default_login_id: form.default_login_id, host_fingerprint: form.host_fingerprint, legacy_ssh: form.legacy_ssh, source_mode: 'custom', allowed_sources: form.sources.split(/[\s,，]+/).filter(Boolean),
      root_password_mode: form.root_password_mode,
      root_password: form.root_password_mode === 'custom' ? form.root_password : '',
      logins: form.logins.map(({ id, user, auth_mode, auth_type, credential_target_id, credential_login_id, target_password, target_private_key, target_key_passphrase }) => (
        auth_mode === 'shared'
          ? { id, user, auth_type, credential_target_id, credential_login_id, target_password: '', target_private_key: '', target_key_passphrase: '' }
          : { id, user, auth_type: auth_mode, credential_target_id: '', credential_login_id: '', target_password, target_private_key, target_key_passphrase }
      )),
      relays: form.relays.map(relay => ({ id: relay.id, username: relay.automatic ? '' : relay.username, login_id: relay.login_id, enabled: relay.enabled, expires_at: relay.expires ? new Date(relay.expires).toISOString() : null, password: relay.automatic ? '' : relay.password })),
    })
    dialog.value?.close(); clearSecrets(); emit('saved', result)
  } catch (e) { error.value = message(e) }
  finally { busy.value = false }
}
defineExpose({ show, duplicate, close })
</script>

<template>
  <dialog ref="dialog" class="editor-dialog target-editor" aria-labelledby="target-editor-title" @close="clearSecrets" @cancel="busy && $event.preventDefault()">
    <form ref="formElement" novalidate @submit.prevent="save">
      <header class="target-editor-header">
        <div><h2 id="target-editor-title">{{ display(editing ? t('text.c49d0350ec2b') : t('text.160dd26a0238')) }}</h2><p>{{ t('text.d09e1069e2b8') }}</p></div>
        <label class="editor-switch"><input v-model="form.enabled" type="checkbox" role="switch" :aria-label="t('text.25195ebe3359')" />{{ display(form.enabled ? t('text.878ff320ae17') : t('text.2e35cad050f5')) }}</label>
        <button v-if="originalTarget" type="button" class="danger-text editor-delete" :disabled="busy || probing" @click="emit('delete', originalTarget)">{{ t('text.2f9daa828907') }}</button>
        <button type="button" class="close-button" :aria-label="t('text.64280f0409a6')" :disabled="busy" @click="close">×</button>
      </header>
      <div class="target-editor-body">
        <div class="editor-column">
          <section class="editor-block" :aria-label="t('text.309dcbeed129')">
            <div class="editor-section-heading"><h3>{{ t('text.309dcbeed129') }}</h3></div>
            <div class="editor-fields name-os-row">
              <label>{{ t('text.d44e9b3d3b31') }}<input v-model="form.name" required maxlength="100" :placeholder="t('text.56b804603622')" /></label>
              <div class="os-type-field">
                <div class="os-type-head">
                  <label class="os-type-label" for="target-os-type">{{ t('editor.osTypeLabel') }}</label>
                  <button v-if="form.os_type === 'windows'" type="button" class="editor-link os-guide-link" data-open-windows-guide @click="openWindowsGuide">{{ t('editor.windowsGuideButton') }}</button>
                </div>
                <select id="target-os-type" :value="form.os_type" data-os-type-select @change="selectOSType(($event.target as HTMLSelectElement).value as 'linux' | 'windows')">
                  <option value="linux">Linux</option>
                  <option value="windows">Windows</option>
                </select>
              </div>
            </div>
            <div class="editor-fields"><label>{{ t('text.9a2aca2f99cd') }}<input v-model="form.host" required :placeholder="t('text.99c485452eec')" @input="form.host_fingerprint = ''" /></label><label class="port-field">{{ t('text.1c22cc57aee8') }}<input v-model.number="form.port" type="number" min="1" max="65535" required @change="form.host_fingerprint = ''" /></label></div>
            <div class="editor-fields equal-fields route-fields" :class="{ 'single-route': form.os_type === 'windows' }">
              <div class="editor-field-cell">
                <label>{{ display(form.os_type === 'windows' ? t('target.tunnelWinRequired') : t('target.tunnel')) }}
                  <select v-model="form.tunnel_id" :required="form.os_type === 'windows'" aria-describedby="target-tunnel-hint" @change="onTunnelChange">
                    <option value="">{{ display(form.os_type === 'windows' ? t('target.tunnelWinPlaceholder') : t('target.tunnelNone')) }}</option>
                    <option v-if="hasMissingTunnelOption" :value="display(form.tunnel_id)">{{ display(t('target.tunnelMissing', [form.tunnel_id])) }}</option>
                    <option v-for="item in tunnelOptions" :key="item.id" :value="display(item.id)">{{ display(tunnelOptionLabel(item)) }}</option>
                  </select>
                </label>
                <p id="target-tunnel-hint" class="hint">
                  {{ display(selectedTunnelOption && !selectedTunnelOption.online ? t('target.tunnelOfflineHint') : selectedTunnelOption?.local_ips?.length ? t('target.tunnelLanHint', [selectedTunnelOption.local_ips.join(', ')]) : form.os_type === 'windows' ? t('target.tunnelWinHint') : t('target.tunnelHint')) }}
                </p>
              </div>
              <div v-if="form.os_type !== 'windows'" class="editor-field-cell">
                <label>{{ t('target.jumpHost') }}
                  <select v-model="form.jump_target_id" aria-describedby="target-jump-hint" @change="onJumpChange">
                    <option value="">{{ t('target.jumpDirect') }}</option>
                    <option v-if="hasMissingJumpOption" :value="display(form.jump_target_id)">{{ display(t('target.jumpMissing', [form.jump_target_id])) }}</option>
                    <option v-for="item in jumpOptions" :key="item.id" :value="display(item.id)">{{ display(item.name) }} ({{ display(item.host) }}){{ item.enabled === false ? ` · ${t('target.jumpDisabledTag')}` : '' }}</option>
                  </select>
                </label>
                <p id="target-jump-hint" class="hint">{{ t('target.jumpHint') }}</p>
              </div>
            </div>
            <label>{{ t('target.remark') }}<textarea v-model="form.remark" rows="1" maxlength="500" :placeholder="t('target.remarkPlaceholder')" /></label>
            <div class="tag-picker">
              <div class="editor-section-heading"><span class="tag-picker-label">{{ t('text.dd81be2f32d7') }} <small>{{ t('text.537352400c49') }}</small></span><button type="button" class="editor-link" :aria-expanded="pickingTags" @click="pickingTags = !pickingTags">{{ t('text.e530f798e6f4') }}</button></div>
              <div class="tag-input-box"><button v-for="tag in form.tags" :key="tag" type="button" class="tag-chip" :aria-label="display(t('text.efbf2ea99be9', [tag]))" @click="toggleTag(tag)">{{ display(tag) }} <span>×</span></button><input v-model="tagInput" :aria-label="t('text.dd81be2f32d7')" :placeholder="t('text.86bd596d65b9')" maxlength="100" @keydown.enter.prevent="addTag" /><button v-if="tagInput.trim()" type="button" class="tag-add-button" @click="addTag">{{ t('text.7a8a11ead507') }}</button></div>
              <div v-if="pickingTags" class="tag-options" role="group" :aria-label="t('text.2c7484d2c7ca')"><button v-for="tag in tagOptions" :key="tag" type="button" class="tag-choice" :aria-pressed="form.tags.includes(tag)" @click="toggleTag(tag)">{{ display(form.tags.includes(tag) ? '✓ ' : '') }}{{ display(tag) }}</button><small v-if="!tagOptions.length">{{ t('text.17d387a2a365') }}</small></div>
            </div>
          </section>
          <section class="editor-fold" data-fingerprint>
            <div class="fingerprint-summary"><button class="fold-toggle" type="button" :aria-expanded="fingerprintSection" @click="fingerprintSection = !fingerprintSection"><span>{{ t('text.e78509a5f05a') }}</span><small :class="{ 'needs-input': !form.host_fingerprint }">{{ display(form.host_fingerprint ? t('text.fbf7fc3ed9ec') : t('text.24ae77da351a')) }}</small><ChevronIcon :direction="fingerprintSection ? 'up' : 'down'" /></button><button type="button" class="editor-link" :disabled="probing || busy || !form.host" @click="probe">{{ display(probing ? t('text.346ff60e6c7c') : t('text.b578cbb09126')) }}</button></div>
            <div v-show="fingerprintSection" class="fold-body"><label>{{ t('text.392f6d0403c2') }}<input v-model="form.host_fingerprint" placeholder="SHA256:…" /></label><p class="hint">{{ t('editor.fingerprintOptionalHint') }}</p></div>
          </section>
          <section v-if="form.os_type !== 'windows'" class="editor-fold" data-legacy-ssh>
            <div class="fold-body legacy-ssh-body">
              <label class="checkbox-label"><input v-model="form.legacy_ssh" type="checkbox" data-legacy-ssh-toggle /> {{ t('editor.legacySSHLabel') }}</label>
              <p class="hint">{{ t('editor.legacySSHHint') }}</p>
            </div>
          </section>
          <section v-if="form.os_type === 'windows'" class="editor-fold" data-vnc>
            <div class="fingerprint-summary">
              <button class="fold-toggle" type="button" :aria-expanded="vncSection" @click="vncSection = !vncSection">
                <span>{{ t('vnc.sectionTitle') }}</span>
                <small>{{ display(form.vnc_enabled ? t('vnc.enabledBadge') : t('vnc.disabledBadge')) }}</small>
                <ChevronIcon :direction="vncSection ? 'up' : 'down'" />
              </button>
            </div>
            <div v-show="vncSection" class="fold-body">
              <label class="checkbox-label"><input v-model="form.vnc_enabled" type="checkbox" /> {{ t('vnc.enableCheckbox') }}</label>
              <div v-if="form.vnc_enabled" class="editor-fields">
                <label>{{ t('vnc.hostLabel') }}<input v-model="form.vnc_host" :placeholder="t('vnc.hostPlaceholder')" /></label>
                <label class="port-field">{{ t('vnc.portLabel') }}<input v-model.number="form.vnc_port" type="number" min="1" max="65535" /></label>
              </div>
              <div v-if="form.vnc_enabled" class="editor-fields">
                <label>{{ t('vnc.passwordLabel') }}<input v-model="form.vnc_password" type="password" autocomplete="new-password" :placeholder="form.has_vnc_password && !form.clear_vnc_password ? t('vnc.passwordSavedPlaceholder') : t('vnc.passwordOptionalPlaceholder')" @input="form.clear_vnc_password = form.vnc_password ? false : form.clear_vnc_password" /></label>
                <label v-if="form.has_vnc_password" class="checkbox-label"><input v-model="form.clear_vnc_password" type="checkbox" :disabled="!!form.vnc_password" /> {{ t('vnc.clearPassword') }}</label>
              </div>
              <p class="hint">{{ t('vnc.sectionHint') }}</p>
            </div>
          </section>
        </div>
        <div class="editor-column">
          <section class="editor-block" :aria-label="t('text.396582e8fbfd')">
            <div class="editor-section-heading"><h3>{{ t('text.4c74e040c922') }} <span class="editor-count">{{ display(form.logins.length) }}</span></h3><button type="button" class="editor-link" :disabled="form.logins.length >= 16 || busy" @click="addLogin">{{ t('text.79de59fa7f15') }}</button></div>
            <section v-for="(login, index) in form.logins" :key="login.id" class="login-card-editor" :class="{ 'is-active': activeLogin === login.id }" :data-login-id="login.id" :aria-label="display(t('text.53c35465ebea', [index + 1]))">
              <div class="login-summary"><button type="button" class="login-toggle" :aria-expanded="activeLogin === login.id" @click="activeLogin = activeLogin === login.id ? '' : login.id"><span class="login-avatar">{{ display(index + 1) }}</span><strong>{{ display(login.user || t('text.3bf93765ff0d')) }}</strong><small v-if="form.default_login_id === login.id">{{ t('text.844b8cc8dff7') }}</small><ChevronIcon :direction="activeLogin === login.id ? 'up' : 'down'" /></button><button v-if="form.logins.length > 1" type="button" class="editor-link danger-text" :aria-label="display(t('text.391ca5d9165a', [index + 1]))" @click="removeLogin(login)">×</button></div>
              <div v-show="activeLogin === login.id" class="login-body">
                <div class="editor-fields equal-fields"><label>{{ t('text.79322d7ec7f4') }}<input v-model="login.user" required maxlength="128" autocomplete="off" :placeholder="t('text.3f9fd09a549d')" /></label><label>{{ t('text.d1ff8f98bc3f') }}<select v-model="login.auth_mode" @change="onAuthModeChange(login)"><option value="password">{{ t('text.5c4ddb326e0d') }}</option><option value="private_key">{{ t('text.45ff0431f689') }}</option><option value="shared">{{ t('editor.authShared') }}</option></select></label></div>
                <template v-if="login.auth_mode === 'shared'">
                  <div class="editor-fields equal-fields">
                    <label>{{ t('editor.credentialSourceTarget') }}
                      <select v-model="login.credential_target_id" required @change="onCredentialTargetChange(login)">
                        <option value="">{{ display(credentialTargetOptions.length ? t('editor.credentialSourceTargetPlaceholder') : t('editor.credentialSourceTargetEmpty')) }}</option>
                        <option v-if="hasMissingCredentialTarget(login)" :value="display(login.credential_target_id)">{{ display(t('editor.credentialSourceTargetMissing', [login.credential_target_id])) }}</option>
                        <option v-for="item in credentialTargetOptions" :key="item.id" :value="display(item.id)">{{ display(item.name) }} ({{ display(item.host) }})</option>
                      </select>
                    </label>
                    <label v-if="credentialLoginOptions(login.credential_target_id).length > 1">{{ t('editor.credentialSourceLogin') }}
                      <select v-model="login.credential_login_id" required @change="onCredentialLoginChange(login)">
                        <option v-for="srcLogin in credentialLoginOptions(login.credential_target_id)" :key="srcLogin.id" :value="display(srcLogin.id)">{{ display(srcLogin.user) }} ({{ display(srcLogin.auth_type === 'private_key' ? t('text.45ff0431f689') : t('text.5c4ddb326e0d')) }})</option>
                      </select>
                    </label>
                    <div v-else class="root-password-field">
                      <div class="root-password-header">
                        <span class="root-password-label">{{ t('editor.rootPasswordShortTitle') }}</span>
                        <label class="inline-checkbox root-password-same"><input type="checkbox" :checked="form.root_password_mode !== 'custom'" @change="form.root_password_mode = ($event.target as HTMLInputElement).checked ? 'same_as_login' : 'custom'; form.root_password = ''; rootPasswordVisible = false" />{{ t('editor.rootPasswordSameAsLeft') }}</label>
                      </div>
                      <div class="editor-root-password-row">
                        <input
                          v-model="form.root_password"
                          :aria-label="t('editor.rootPasswordInputLabel')"
                          :type="rootPasswordVisible ? 'text' : 'password'"
                          autocomplete="new-password"
                          :disabled="form.root_password_mode !== 'custom'"
                          :required="activeLogin === login.id && form.root_password_mode === 'custom' && (!editing || !form.has_root_password)"
                          :placeholder="display(form.root_password_mode !== 'custom' ? t('editor.rootPasswordSameAsLogin') : editing && form.has_root_password ? t('text.fd0b779b22c4') : t('editor.rootPasswordPlaceholder'))"
                        />
                        <button
                          v-if="form.root_password_mode === 'custom'"
                          type="button"
                          class="secret-toggle"
                          :disabled="busy || !form.root_password"
                          :aria-pressed="rootPasswordVisible"
                          :aria-label="t(rootPasswordVisible ? 'editor.hidePassword' : 'editor.showPassword')"
                          :title="t(rootPasswordVisible ? 'editor.hidePassword' : 'editor.showPassword')"
                          @click="rootPasswordVisible = !rootPasswordVisible"
                        ><svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M2 12s3.5-7 10-7 10 7 10 7-3.5 7-10 7S2 12 2 12Z"/><circle cx="12" cy="12" r="3"/><path v-if="rootPasswordVisible" d="m3 3 18 18"/></svg></button>
                      </div>
                    </div>
                  </div>
                  <div v-if="credentialLoginOptions(login.credential_target_id).length > 1" class="root-password-field">
                    <div class="root-password-header">
                      <span class="root-password-label">{{ t('editor.rootPasswordShortTitle') }}</span>
                      <label class="inline-checkbox root-password-same"><input type="checkbox" :checked="form.root_password_mode !== 'custom'" @change="form.root_password_mode = ($event.target as HTMLInputElement).checked ? 'same_as_login' : 'custom'; form.root_password = ''; rootPasswordVisible = false" />{{ t('editor.rootPasswordSameAsLeft') }}</label>
                    </div>
                    <div class="editor-root-password-row">
                      <input
                        v-model="form.root_password"
                        :aria-label="t('editor.rootPasswordInputLabel')"
                        :type="rootPasswordVisible ? 'text' : 'password'"
                        autocomplete="new-password"
                        :disabled="form.root_password_mode !== 'custom'"
                        :required="activeLogin === login.id && form.root_password_mode === 'custom' && (!editing || !form.has_root_password)"
                        :placeholder="display(form.root_password_mode !== 'custom' ? t('editor.rootPasswordSameAsLogin') : editing && form.has_root_password ? t('text.fd0b779b22c4') : t('editor.rootPasswordPlaceholder'))"
                      />
                      <button
                        v-if="form.root_password_mode === 'custom'"
                        type="button"
                        class="secret-toggle"
                        :disabled="busy || !form.root_password"
                        :aria-pressed="rootPasswordVisible"
                        :aria-label="t(rootPasswordVisible ? 'editor.hidePassword' : 'editor.showPassword')"
                        :title="t(rootPasswordVisible ? 'editor.hidePassword' : 'editor.showPassword')"
                        @click="rootPasswordVisible = !rootPasswordVisible"
                      ><svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M2 12s3.5-7 10-7 10 7 10 7-3.5 7-10 7S2 12 2 12Z"/><circle cx="12" cy="12" r="3"/><path v-if="rootPasswordVisible" d="m3 3 18 18"/></svg></button>
                    </div>
                  </div>
                  <p class="hint">{{ t('editor.credentialSourceHint') }}</p>
                </template>
                <div v-else-if="login.auth_mode === 'password'" class="editor-fields equal-fields">
                  <div class="editor-password-row"><label>{{ t('text.42ceea448f22') }}<input :value="login.target_password || login.revealedPassword" :type="login.passwordVisible ? 'text' : 'password'" @input="login.target_password = ($event.target as HTMLInputElement).value; login.revealedPassword = ''" autocomplete="new-password" :required="login.saved_type !== 'password' && !usesTunnelTokenAuth" :placeholder="display(usesTunnelTokenAuth ? t('editor.windowsPasswordAutoPlaceholder') : login.saved_type === 'password' ? t('text.fd0b779b22c4') : t('text.c9c58b95c113'))" /></label><button type="button" :disabled="busy || revealingPassword || (!login.target_password && (!editing || login.saved_type !== 'password'))"  :aria-pressed="login.passwordVisible" class="secret-toggle" :aria-label="t(login.passwordVisible ? 'editor.hidePassword' : 'editor.showPassword')" :title="t(login.passwordVisible ? 'editor.hidePassword' : 'editor.showPassword')" @click="toggleSecret(login, 'password')"><svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M2 12s3.5-7 10-7 10 7 10 7-3.5 7-10 7S2 12 2 12Z"/><circle cx="12" cy="12" r="3"/><path v-if="login.passwordVisible" d="m3 3 18 18"/></svg></button></div>
                  <div class="root-password-field">
                    <div class="root-password-header">
                      <span class="root-password-label">{{ t('editor.rootPasswordShortTitle') }}</span>
                      <label class="inline-checkbox root-password-same"><input type="checkbox" :checked="form.root_password_mode !== 'custom'" @change="form.root_password_mode = ($event.target as HTMLInputElement).checked ? 'same_as_login' : 'custom'; form.root_password = ''; rootPasswordVisible = false" />{{ t('editor.rootPasswordSameAsLeft') }}</label>
                    </div>
                    <div class="editor-root-password-row">
                      <input
                        v-model="form.root_password"
                        :aria-label="t('editor.rootPasswordInputLabel')"
                        :type="rootPasswordVisible ? 'text' : 'password'"
                        autocomplete="new-password"
                        :disabled="form.root_password_mode !== 'custom'"
                        :required="activeLogin === login.id && form.root_password_mode === 'custom' && (!editing || !form.has_root_password)"
                        :placeholder="display(form.root_password_mode !== 'custom' ? t('editor.rootPasswordSameAsLogin') : editing && form.has_root_password ? t('text.fd0b779b22c4') : t('editor.rootPasswordPlaceholder'))"
                      />
                      <button
                        v-if="form.root_password_mode === 'custom'"
                        type="button"
                        class="secret-toggle"
                        :disabled="busy || !form.root_password"
                        :aria-pressed="rootPasswordVisible"
                        :aria-label="t(rootPasswordVisible ? 'editor.hidePassword' : 'editor.showPassword')"
                        :title="t(rootPasswordVisible ? 'editor.hidePassword' : 'editor.showPassword')"
                        @click="rootPasswordVisible = !rootPasswordVisible"
                      ><svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M2 12s3.5-7 10-7 10 7 10 7-3.5 7-10 7S2 12 2 12Z"/><circle cx="12" cy="12" r="3"/><path v-if="rootPasswordVisible" d="m3 3 18 18"/></svg></button>
                    </div>
                  </div>
                </div>
                <template v-else>
                  <div class="editor-password-row private-key-row"><label>{{ t('text.9c73b9717a07') }}
                    <textarea v-if="login.keyVisible" :value="login.target_private_key || login.revealedKey" rows="3" autocomplete="off" :spellcheck="false" :required="login.saved_type !== 'private_key'" @input="login.target_private_key = ($event.target as HTMLTextAreaElement).value; login.revealedKey = ''; login.importVersion++" />
                    <input v-else type="password" readonly :value="login.target_private_key ? '********' : ''" :placeholder="display(login.saved_type === 'private_key' ? t('text.208f089de5b9') : t('editor.showKeyToEdit'))" autocomplete="off" />
                  </label><button type="button" class="secret-toggle" :disabled="busy || revealingPassword" :aria-pressed="login.keyVisible" :aria-label="t(login.keyVisible ? 'editor.hideKey' : 'editor.showKey')" :title="t(login.keyVisible ? 'editor.hideKey' : 'editor.showKey')" @click="toggleSecret(login, 'key')"><svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M2 12s3.5-7 10-7 10 7 10 7-3.5 7-10 7S2 12 2 12Z"/><circle cx="12" cy="12" r="3"/><path v-if="login.keyVisible" d="m3 3 18 18"/></svg></button></div>
                  <div class="key-file-row"><label class="key-file-button">{{ t('text.69e7bc724c7a') }}<input type="file" @change="importKey($event, login)" /></label><small>{{ t('text.17a60fb23ba7') }}</small></div>
                  <div class="editor-fields equal-fields">
                    <div class="editor-password-row"><label>{{ t('text.0212b3f97253') }}<input :value="login.target_key_passphrase || login.revealedPassphrase" :type="login.passphraseVisible ? 'text' : 'password'" @input="login.target_key_passphrase = ($event.target as HTMLInputElement).value; login.revealedPassphrase = ''" autocomplete="new-password" :placeholder="t('text.844e73e913b3')" /></label><button type="button" class="secret-toggle" :disabled="busy || revealingPassword" :aria-pressed="login.passphraseVisible" :aria-label="t(login.passphraseVisible ? 'editor.hidePassphrase' : 'editor.showPassphrase')" :title="t(login.passphraseVisible ? 'editor.hidePassphrase' : 'editor.showPassphrase')" @click="toggleSecret(login, 'passphrase')"><svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M2 12s3.5-7 10-7 10 7 10 7-3.5 7-10 7S2 12 2 12Z"/><circle cx="12" cy="12" r="3"/><path v-if="login.passphraseVisible" d="m3 3 18 18"/></svg></button></div>
                    <div class="root-password-field">
                      <div class="root-password-header">
                        <span class="root-password-label">{{ t('editor.rootPasswordShortTitle') }}</span>
                        <label class="inline-checkbox root-password-same"><input type="checkbox" :checked="form.root_password_mode !== 'custom'" @change="form.root_password_mode = ($event.target as HTMLInputElement).checked ? 'same_as_login' : 'custom'; form.root_password = ''; rootPasswordVisible = false" />{{ t('editor.rootPasswordSameAsLeft') }}</label>
                      </div>
                      <div class="editor-root-password-row">
                        <input
                          v-model="form.root_password"
                          :aria-label="t('editor.rootPasswordInputLabel')"
                          :type="rootPasswordVisible ? 'text' : 'password'"
                          autocomplete="new-password"
                          :disabled="form.root_password_mode !== 'custom'"
                          :required="activeLogin === login.id && form.root_password_mode === 'custom' && (!editing || !form.has_root_password)"
                          :placeholder="display(form.root_password_mode !== 'custom' ? t('editor.rootPasswordSameAsLogin') : editing && form.has_root_password ? t('text.fd0b779b22c4') : t('editor.rootPasswordPlaceholder'))"
                        />
                        <button
                          v-if="form.root_password_mode === 'custom'"
                          type="button"
                          class="secret-toggle"
                          :disabled="busy || !form.root_password"
                          :aria-pressed="rootPasswordVisible"
                          :aria-label="t(rootPasswordVisible ? 'editor.hidePassword' : 'editor.showPassword')"
                          :title="t(rootPasswordVisible ? 'editor.hidePassword' : 'editor.showPassword')"
                          @click="rootPasswordVisible = !rootPasswordVisible"
                        ><svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M2 12s3.5-7 10-7 10 7 10 7-3.5 7-10 7S2 12 2 12Z"/><circle cx="12" cy="12" r="3"/><path v-if="rootPasswordVisible" d="m3 3 18 18"/></svg></button>
                      </div>
                    </div>
                  </div>
                </template>
                <label v-if="form.logins.length > 1" class="inline-checkbox"><input v-model="form.default_login_id" type="radio" :value="display(login.id)" :aria-label="display(t('text.a65f262b43ed', [login.user || t('text.9b7df81c876f', [index + 1])]))" />{{ t('text.e6ef500bf381') }}</label>
              </div>
            </section>
            <p class="hint default-login-hint">{{ t('text.c38d5fb50ecd') }}{{ display(selectedDefault?.user ? `：${selectedDefault.user}` : '') }}。</p>
          </section>
          <section class="editor-fold" data-relays>
            <button type="button" class="fold-toggle" :aria-expanded="relaySection" @click="relaySection = !relaySection"><span>{{ t('text.bdbd8139d9f5') }} <span class="editor-count">{{ display(form.relays.length) }}</span></span><small>{{ display(form.relays.every(relay => relay.automatic) ? t('text.c9c72e385af4') : t('text.638edd197fef', [validRelays])) }}</small><ChevronIcon :direction="relaySection ? 'up' : 'down'" /></button>
            <div v-show="relaySection" class="fold-body">
              <section v-for="(relay, index) in form.relays" :key="relay.id" class="relay-card-editor" :aria-label="display(t('text.3ceca3c48b4f', [index + 1]))">
                <div class="editor-section-heading"><strong>{{ display(form.logins.find(login => login.id === relay.login_id)?.user || t('text.09edd0b653ce', [index + 1])) }} {{ t('text.6b562fed8c03') }}</strong><label class="inline-checkbox"><input v-model="relay.enabled" type="checkbox" :aria-label="display(t('text.65f24e768f15', [index + 1]))" />{{ t('text.11afd2a53439') }}</label><button v-if="form.relays.length > 1" type="button" class="editor-link danger-text" :aria-label="display(t('text.14069bf124f6', [index + 1]))" @click="form.relays = form.relays.filter(item => item.id !== relay.id)">{{ t('text.2f9daa828907') }}</button></div>
                <label>{{ t('text.6ba45719551f') }}<select v-model="relay.login_id" required><option v-for="(login, loginIndex) in form.logins" :key="login.id" :value="display(login.id)">{{ display(login.user || t('text.21ce81dfefce', [loginIndex + 1])) }}</option></select></label>
                <div class="relay-expiry-row" :title="relay.expires || t('feature.permanent')">
                  <span>{{ t('feature.expiryLabel') }}</span>
                  <div class="relay-expiry-options" role="group" :aria-label="t('feature.expiryLabel')">
                    <button v-for="hours in [0,1,24]" :key="hours" type="button" :aria-pressed="relay.expiryPreset === hours" @click="setExpiry(relay,hours)">{{ t(hours === 0 ? 'feature.expiryForever' : hours === 1 ? 'feature.expiryHour' : 'feature.expiryDay') }}</button>
                  </div>
                </div>
                <p class="hint">{{ t('feature.expiryHint') }}</p>
                <label v-if="!relay.saved" class="inline-checkbox"><input v-model="relay.automatic" type="checkbox" />{{ t('text.3029e1729171') }}</label>
                <p v-if="relay.automatic" class="hint">{{ t('text.07042dfff6ba') }}</p>
                <div v-else class="editor-fields equal-fields"><label>{{ t('text.768a29eca4b8') }}<input v-model="relay.username" required pattern="[a-zA-Z0-9][a-zA-Z0-9_.\-]{0,63}" :placeholder="t('text.4da31b43ca6e')" /></label><label>{{ t('text.5c8a25fb92b0') }}<input v-model="relay.password" type="password" autocomplete="new-password" minlength="12" maxlength="72" :placeholder="display(relay.saved ? t('text.3fa725f3b3b6') : t('text.47d95068555b'))" /></label></div>
              </section>
              <button type="button" class="add-relay" :disabled="form.relays.length >= 32 || busy" @click="form.relays.push(makeRelay(form.default_login_id))">{{ t('text.6d922006d2bd') }}</button>
            </div>
          </section>
          <section class="editor-fold" data-sources>
            <button class="fold-toggle" type="button" :aria-expanded="sourceSection" @click="sourceSection = !sourceSection"><span>{{ t('text.b3e8912ac6e1') }}</span><small>{{ display(form.sources.split(/[\s,，]+/).filter(Boolean).length) }} {{ t('text.49ccde43a154') }}</small><ChevronIcon :direction="sourceSection ? 'up' : 'down'" /></button>
            <div v-show="sourceSection" class="fold-body"><label><span>{{ t('text.a2c22e596f1e') }} <small class="muted">{{ t('text.a44b76d1e3cd') }}</small></span><textarea v-model="form.sources" class="sources-textarea" rows="4" required :placeholder="t('text.3987872d13c5')" /></label><div class="current-source-action"><span>{{ t('text.91e6675ea982') }} <code>{{ display(sourceIP || t('text.b336a174cd1f')) }}</code></span><div class="current-source-buttons"><button type="button" :disabled="busy || !sourceIP || hasCurrentSource" @click="addCurrentSource">{{ display(hasCurrentSource ? t('text.889839915c3f') : t('text.a8b4aa1e8c97')) }}</button><button type="button" :disabled="busy || hasAllSource" @click="addAllSource">{{ display(hasAllSource ? t('editor.allowAllSourceAdded') : t('editor.addAllowAllSource')) }}</button></div></div><p class="hint">{{ t('text.5992981160e4') }}</p></div>
          </section>
        </div>
      </div>
      <footer class="target-editor-footer"><p v-if="error" class="error" role="alert">{{ display(error) }}</p><p v-else-if="testNotice" class="test-success" role="status">{{ display(testNotice) }}</p><div class="editor-footer-row"><span>{{ t('text.aa8c7ac8293c') }}</span><button type="button" :disabled="busy || probing || testing || !form.host.trim()" @click="testConnection">{{ display(testing ? t('editor.testingConnection') : t('editor.testConnection')) }}</button><button type="button" :disabled="busy || testing" @click="close">{{ t('text.2cd0f3be8738') }}</button><button class="primary" :disabled="busy || probing || testing">{{ display(busy ? t('text.ff509c9ba052') : t('text.f5dede740ee0')) }}</button></div></footer>
    </form>
  </dialog>
  <dialog ref="windowsGuideDialog" class="windows-guide-dialog" data-windows-guide-dialog aria-labelledby="windows-guide-title">
    <div class="windows-guide-header">
      <h3 id="windows-guide-title">{{ t('editor.windowsGuideTitle') }}</h3>
      <button type="button" class="close-button" :aria-label="t('text.64280f0409a6')" @click="closeWindowsGuide">×</button>
    </div>
    <div class="windows-guide-body">
      <p class="hint">{{ t('editor.windowsGuideIntro') }}</p>
      <ol class="windows-guide-steps">
        <li>
          <strong>{{ t('editor.windowsStep1Title') }}</strong>
          <p>{{ t('editor.windowsStep1Desc') }}</p>
        </li>
        <li>
          <strong>{{ t('editor.windowsStep2Title') }}</strong>
          <p>{{ t('editor.windowsStep2Desc') }}</p>
        </li>
        <li>
          <strong>{{ t('editor.windowsStep3Title') }}</strong>
          <p>{{ t('editor.windowsStep3Desc') }}</p>
        </li>
      </ol>
    </div>
    <div class="windows-guide-footer">
      <button type="button" class="primary" data-apply-windows-preset @click="applyWindowsPreset">{{ t('editor.windowsApplyPreset') }}</button>
      <button type="button" @click="closeWindowsGuide">{{ t('feature.close') }}</button>
    </div>
  </dialog>
</template>

<style scoped>
.target-editor {
  --editor-surface: var(--bg-subtle, #f8f9fc);
  --editor-panel: var(--bg-surface, #ffffff);
  --editor-line: var(--border-subtle, #e6e9f2);
  --editor-line-strong: var(--border-default, #d5dbe8);
  --editor-accent: var(--accent, #3b5bfd);
  --editor-accent-soft: var(--accent-soft, #eef2ff);
  --editor-accent-line: var(--accent-border, #c0cdfd);
  --editor-strong: var(--accent-text, #2e4be0);
  width: min(980px, calc(100vw - 32px));
  max-height: min(840px, calc(100dvh - 40px));
  overflow: hidden;
}

.target-editor form {
  display: flex;
  flex-direction: column;
  max-height: inherit;
}

.target-editor-header {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 14px;
  padding: 16px 22px;
  border-bottom: 1px solid var(--editor-line);
  background: var(--editor-panel);
  box-shadow: inset 0 3px 0 var(--editor-accent);
}

.target-editor-header h2 {
  font-size: 18px;
  font-weight: 650;
  letter-spacing: -0.015em;
}

.target-editor-header p {
  font-size: 12px;
  color: var(--text-muted);
  margin: 4px 0 0;
}

.editor-switch {
  margin-left: auto;
  flex-direction: row;
  align-items: center;
  white-space: nowrap;
  font-size: 12px;
  font-weight: 550;
  gap: 7px;
  padding: 4px 10px;
  border-radius: var(--radius-full);
  background: var(--editor-surface);
  border: 1px solid var(--editor-line-strong);
  cursor: pointer;
}

.editor-delete {
  white-space: nowrap;
  font-size: 12px;
  border-color: var(--danger-border);
  background: var(--danger-bg);
}

.target-editor-body {
  display: grid;
  grid-template-columns: 1fr 1.05fr;
  gap: 14px;
  padding: 14px 18px;
  overflow-y: auto;
  min-height: 0;
  background: var(--editor-surface);
}

.editor-column {
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 9px;
}

.editor-block {
  min-width: 0;
  padding: 12px 14px;
  border: 1px solid var(--editor-line-strong);
  border-radius: var(--radius-md);
  background: var(--editor-panel);
  box-shadow: var(--shadow-xs);
}

.editor-section-heading {
  display: flex;
  gap: 10px;
  align-items: center;
  justify-content: space-between;
  margin-bottom: 6px;
  font-size: 12px;
}

.editor-block > .editor-section-heading {
  margin-bottom: 10px;
}

.editor-section-heading h3 {
  display: flex;
  align-items: center;
  gap: 8px;
  margin: 0;
  color: var(--editor-strong);
  font-size: 13.5px;
  font-weight: 650;
}

.editor-block > .editor-section-heading h3::before {
  content: '';
  width: 3px;
  height: 14px;
  border-radius: 2px;
  background: var(--editor-accent);
}

.editor-section-heading small,
.editor-section-heading span small {
  font-weight: 400;
  color: var(--text-muted);
  font-size: 11px;
}

.editor-count {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  min-width: 20px;
  height: 20px;
  padding: 0 6px;
  border-radius: var(--radius-full);
  background: var(--editor-accent-soft);
  color: var(--editor-strong);
  font-size: 11px;
  font-weight: 650;
}

.editor-fields {
  display: grid;
  grid-template-columns: minmax(0, 1fr) 96px;
  gap: 10px;
  margin-bottom: 8px;
}

.equal-fields {
  grid-template-columns: 1fr 1fr;
}

.editor-field-cell {
  min-width: 0;
}

.editor-field-cell .hint {
  margin: 3px 0 0;
}

.editor-block > label {
  margin-bottom: 8px;
}

.editor-block > label:has(+ .hint) {
  margin-bottom: 0;
}

.target-editor label {
  gap: 3px;
  font-size: 12px;
  font-weight: 500;
  color: var(--text-secondary);
}

.target-editor input,
.target-editor textarea,
.target-editor select {
  padding: 5px 9px;
  font-family: inherit;
  font-size: 12.5px;
  font-weight: 400;
  line-height: 1.4;
  color: var(--text-primary);
  background: var(--bg-input-subtle);
  border: 1px solid var(--border-default);
  border-radius: var(--radius-sm);
  min-width: 0;
}

.target-editor input::placeholder,
.target-editor textarea::placeholder {
  color: var(--text-placeholder);
  font-weight: 400;
}

.target-editor input:focus,
.target-editor textarea:focus,
.target-editor select:focus-visible {
  background: var(--bg-input);
  outline: none;
  border-color: var(--accent);
  box-shadow: 0 0 0 3px var(--accent-ring);
}

.target-editor select {
  width: 100%;
  cursor: pointer;
}

.editor-link {
  padding: 2px 4px;
  border: 0;
  background: transparent;
  color: var(--editor-strong);
  font-size: 11.5px;
  font-weight: 550;
  white-space: nowrap;
}

.editor-link:hover:not(:disabled) {
  background: var(--editor-accent-soft);
}

.editor-link.danger-text {
  color: var(--danger-text);
}

.editor-link.danger-text:hover:not(:disabled) {
  background: var(--danger-bg);
}

.tag-picker {
  margin-top: 8px;
}

.tag-picker .editor-section-heading {
  margin-bottom: 4px;
  min-height: 20px;
}

.tag-picker-label {
  font-size: 12px;
  font-weight: 500;
  color: var(--text-secondary);
}

.tag-input-box {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 5px;
  border: 1px solid var(--border-default);
  background: var(--bg-input-subtle);
  border-radius: var(--radius-sm);
  padding: 4px 6px 4px 9px;
  min-height: 34px;
  transition: border-color var(--duration-fast) var(--ease), box-shadow var(--duration-fast) var(--ease), background-color var(--duration-fast) var(--ease);
}

.tag-input-box:focus-within {
  background: var(--bg-input);
  border-color: var(--accent);
  box-shadow: 0 0 0 3px var(--accent-ring);
}

.tag-input-box input {
  width: 100px;
  flex: 1;
  min-height: 24px;
  border: 0;
  background: transparent;
  box-shadow: none;
  padding: 2px 0;
  font-weight: 400;
}

.tag-input-box input:focus {
  background: transparent;
  border: 0;
  box-shadow: none;
}

.tag-add-button {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  padding: 2px 9px;
  min-height: 24px;
  border: 1px solid var(--editor-accent-line);
  border-radius: var(--radius-sm);
  background: var(--editor-accent-soft);
  color: var(--editor-strong);
  font-size: 11.5px;
  font-weight: 550;
  line-height: 1.2;
  white-space: nowrap;
}

.tag-add-button:hover:not(:disabled) {
  background: var(--editor-accent);
  border-color: var(--editor-accent);
  color: #fff;
}

.tag-chip,
.tag-choice {
  display: inline-flex;
  align-items: center;
  gap: 3px;
  font-size: 11.5px;
  line-height: 1.2;
  padding: 3px 8px;
  min-height: 22px;
  border: 1px solid var(--editor-accent-line);
  background: var(--editor-accent-soft);
  color: var(--editor-strong);
  border-radius: var(--radius-full);
  max-width: 100%;
  overflow-wrap: anywhere;
}

.tag-chip span {
  opacity: 0.75;
}

.tag-options {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  padding: 8px 10px;
  margin-top: 6px;
  border: 1px solid var(--editor-line-strong);
  border-radius: var(--radius-md);
  background: var(--editor-surface);
}

.tag-choice {
  padding: 4px 10px;
  min-height: 26px;
  border-radius: var(--radius-full);
  background: var(--editor-panel);
  color: var(--text-secondary);
  border-color: var(--editor-line-strong);
}

.tag-choice[aria-pressed='true'] {
  background: var(--editor-accent-soft);
  color: var(--editor-strong);
  border-color: var(--editor-accent-line);
}

.tag-options small {
  color: var(--text-muted);
}

.editor-fold {
  border: 1px solid var(--editor-line-strong);
  border-radius: var(--radius-md);
  background: var(--editor-panel);
  overflow: hidden;
  box-shadow: var(--shadow-xs);
}

.fold-toggle {
  display: flex;
  align-items: center;
  gap: 8px;
  width: 100%;
  border: 0;
  border-radius: 0;
  background: var(--editor-surface);
  padding: 8px 12px;
  text-align: left;
  font-size: 12px;
  font-weight: 600;
}

.fold-toggle small {
  margin-left: auto;
  color: var(--text-muted);
  font-size: 11px;
  font-weight: 450;
}

.fold-toggle .needs-input {
  color: var(--warning-text);
  padding: 1px 7px;
  border-radius: var(--radius-full);
  background: var(--warning-bg);
  border: 1px solid var(--warning-border);
}

.fold-body {
  padding: 12px;
  border-top: 1px solid var(--editor-line);
}

.legacy-ssh-body {
  border-top: 0;
}

.fold-body .hint {
  margin-bottom: 0;
}

.fingerprint-summary {
  display: flex;
  align-items: center;
  background: var(--editor-surface);
  padding-right: 12px;
  gap: 10px;
}

.fingerprint-summary .fold-toggle {
  flex: 1;
  min-width: 0;
}

.login-card-editor {
  border: 1px solid var(--editor-line-strong);
  border-radius: var(--radius-sm);
  overflow: hidden;
  margin-bottom: 8px;
  transition: border-color var(--duration-fast) var(--ease), box-shadow var(--duration-fast) var(--ease);
}

.login-summary {
  display: flex;
  align-items: center;
  padding-right: 10px;
  background: var(--editor-surface);
}

.login-toggle {
  display: flex;
  align-items: center;
  gap: 8px;
  flex: 1;
  min-width: 0;
  border: 0;
  border-radius: 0;
  text-align: left;
  background: transparent;
  padding: 9px 12px;
  font-size: 12px;
}

.login-toggle strong {
  font-weight: 600;
  overflow: hidden;
  text-overflow: ellipsis;
}

.login-toggle small {
  color: var(--editor-strong);
  background: var(--editor-accent-soft);
  border: 1px solid var(--editor-accent-line);
  font-size: 10px;
  font-weight: 600;
  padding: 1px 6px;
  border-radius: var(--radius-full);
}

.login-avatar {
  font-size: 10px;
  font-weight: 700;
  display: grid;
  place-items: center;
  width: 22px;
  height: 22px;
  background: var(--bg-muted);
  color: var(--text-secondary);
  border-radius: var(--radius-xs);
  flex-shrink: 0;
}

.login-body {
  padding: 12px;
  border-top: 1px solid var(--editor-line);
}

.target-editor .login-card-editor.is-active {
  border-color: var(--editor-accent-line);
  box-shadow: var(--shadow-xs);
}

.target-editor .login-card-editor.is-active .login-summary {
  background: var(--editor-accent-soft);
}

.target-editor .login-card-editor.is-active .login-toggle {
  background: transparent;
}

.target-editor .login-card-editor.is-active .login-toggle strong {
  color: var(--editor-strong);
  font-weight: 650;
}

.target-editor .login-card-editor.is-active .login-avatar {
  background: var(--editor-panel);
  color: var(--editor-strong);
}

.target-editor .editor-fold[data-relays] {
  border-color: var(--editor-accent-line);
}

.target-editor .editor-fold[data-relays] > .fold-toggle {
  background: var(--editor-accent-soft);
}

.editor-fold[data-relays] > .fold-toggle > span:first-child {
  color: var(--editor-strong);
  font-weight: 650;
}

.inline-checkbox {
  display: flex;
  flex-direction: row;
  align-items: center;
  gap: 6px !important;
  font-weight: 450;
  margin-top: 10px;
  cursor: pointer;
}

.editor-section-heading .inline-checkbox {
  margin: 0 0 0 auto;
}

.default-login-hint {
  margin: 6px 0 0;
  font-size: 11px;
}

.key-file-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  margin: 6px 0 10px;
  color: var(--text-muted);
}

.key-file-row small {
  font-size: 10.5px;
}

.key-file-button {
  position: relative;
  color: var(--editor-strong);
  font-size: 11.5px !important;
  font-weight: 600;
  cursor: pointer;
  overflow: hidden;
}

.key-file-button input {
  position: absolute;
  inset: 0;
  opacity: 0;
  cursor: pointer;
}

.relay-card-editor {
  border-bottom: 1px solid var(--editor-line);
  padding-bottom: 12px;
  margin-bottom: 12px;
}

.relay-card-editor .editor-fields {
  margin: 10px 0 0;
}

.add-relay {
  width: 100%;
  border-style: dashed;
  border-color: var(--editor-accent-line);
  background: var(--editor-surface);
  padding: 7px;
  font-size: 12px;
  font-weight: 600;
  color: var(--editor-strong);
}

.add-relay:hover:not(:disabled) {
  background: var(--editor-accent-soft);
}

.target-editor-footer {
  padding: 12px 22px;
  background: var(--editor-panel);
  border-top: 1px solid var(--editor-line);
  box-shadow: 0 -4px 16px rgba(15, 23, 42, 0.04);
}

.target-editor-footer .error {
  margin: 0 0 10px;
  font-size: 12px;
}

.target-editor-footer .test-success {
  margin: 0 0 10px;
  font-size: 12px;
  color: var(--success-text, #15803d);
}

.editor-footer-row {
  display: flex;
  align-items: center;
  gap: 10px;
}

.editor-footer-row > span {
  margin-right: auto;
  color: var(--text-muted);
  font-size: 11px;
}

.target-editor .radio-group {
  gap: 15px;
  margin-bottom: 10px;
}

.target-editor .hint {
  font-size: 11px;
  line-height: 1.4;
  margin: 3px 0 8px;
}

.target-editor-footer button {
  font-size: 12px;
  padding: 7px 16px;
}

.target-editor-footer button.primary {
  min-width: 104px;
}

.relay-expiry-row {
  display: flex;
  align-items: center;
  gap: 10px;
  margin-top: 12px;
  font-size: 12px;
}

.relay-expiry-row > span {
  white-space: nowrap;
  flex-shrink: 0;
}

.relay-expiry-options {
  display: flex;
  flex: 1;
  min-width: 0;
  gap: 5px;
}

.relay-expiry-options button {
  flex: 1;
  min-width: 0;
  padding: 5px 4px;
  white-space: nowrap;
  font-size: 12px;
  line-height: 1.45;
  border-color: var(--editor-line-strong);
  background: var(--editor-panel);
  color: inherit;
}

.relay-expiry-options button[aria-pressed='true'] {
  background: var(--editor-accent-soft);
  border-color: var(--editor-accent-line);
  color: var(--editor-strong);
  font-weight: 600;
}

.relay-expiry-options button:focus-visible {
  outline: 2px solid var(--editor-accent);
  outline-offset: 2px;
}

.editor-password-row,
.editor-root-password-row {
  display: flex;
  align-items: flex-end;
  gap: 6px;
}

.editor-password-row > label,
.editor-root-password-row > input {
  flex: 1;
  min-width: 0;
}

.editor-password-row > button,
.editor-root-password-row > button {
  flex-shrink: 0;
}

.root-password-field {
  display: flex;
  flex-direction: column;
  gap: 5px;
  min-width: 0;
}

.root-password-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  min-height: 18px;
}

.root-password-label {
  font-size: 12px;
  font-weight: 500;
  color: var(--text-secondary);
  white-space: nowrap;
}

.root-password-same {
  font-size: 12px;
  margin: 0;
  gap: 4px;
  white-space: nowrap;
}

.target-editor .secret-toggle {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 32px;
  height: 32px;
  min-width: 32px;
  padding: 0;
  line-height: 0;
}

.target-editor .secret-toggle svg {
  display: block;
  flex-shrink: 0;
}

@media (max-width: 700px) {
  .target-editor {
    max-height: calc(100dvh - 24px);
    width: calc(100vw - 24px);
  }
  .target-editor-header {
    padding: 14px 16px;
    gap: 9px;
  }
  .target-editor-header p {
    display: none;
  }
  .target-editor-header h2 {
    font-size: 16.5px;
  }
  .target-editor-body {
    grid-template-columns: 1fr;
    padding: 14px 16px;
    gap: 14px;
  }
  .editor-block {
    padding: 12px;
  }
  .route-fields {
    grid-template-columns: 1fr;
  }
  .editor-block > .editor-section-heading {
    margin-bottom: 12px;
  }
  .target-editor-footer {
    padding: 11px 16px;
  }
  .editor-footer-row > span {
    font-size: 10px;
    max-width: 120px;
  }
  .editor-switch {
    font-size: 11px;
  }
}

.name-os-row {
  grid-template-columns: minmax(0, 1fr) 140px;
  align-items: end;
}

.route-fields.single-route {
  grid-template-columns: 1fr;
}

.os-type-field {
  display: flex;
  flex-direction: column;
  gap: 5px;
}

.os-type-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}

.os-type-label {
  font-size: 12px;
  font-weight: 500;
  color: var(--muted);
  margin: 0;
}

.os-guide-link {
  font-size: 12px;
  white-space: nowrap;
}

.windows-guide-dialog {
  width: min(560px, calc(100vw - 24px));
  max-height: calc(100vh - 32px);
  padding: 0;
  border: 1px solid var(--border);
  border-radius: 12px;
  background: var(--panel, #fff);
  color: var(--text);
  box-shadow: 0 18px 48px rgba(0, 0, 0, 0.28);
}

.windows-guide-dialog::backdrop {
  background: rgba(15, 23, 42, 0.55);
}

.windows-guide-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 14px 18px;
  border-bottom: 1px solid var(--border);
}

.windows-guide-header h3 {
  margin: 0;
  font-size: 15px;
}

.windows-guide-body {
  padding: 14px 18px;
  overflow-y: auto;
  max-height: 65vh;
}

.windows-guide-steps {
  margin: 10px 0 0;
  padding-left: 18px;
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.windows-guide-steps li strong {
  display: block;
  font-size: 13px;
  margin-bottom: 3px;
}

.windows-guide-steps li p {
  margin: 0;
  font-size: 12.5px;
  line-height: 1.55;
  color: var(--muted);
}

.windows-guide-footer {
  display: flex;
  justify-content: flex-end;
  gap: 8px;
  flex-wrap: wrap;
  padding: 12px 18px;
  border-top: 1px solid var(--border);
}

@media (max-width: 600px) {
  .target-editor-header {
    gap: 10px;
  }
  .target-editor-header > div {
    flex: 1 1 100%;
  }
  .editor-switch {
    margin-left: 0;
  }
  .editor-delete {
    margin-left: auto;
  }
}
</style>
