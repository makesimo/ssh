<script setup lang="ts">
import { ref, onUnmounted } from 'vue'
import { api, type Target } from './api'
import { t, type MessageKey, display } from './i18n'
import { relayOptions, relayLabel, relayActive, loginOptions } from './relay-access'
defineProps<{ canManage?: boolean }>()
type Step={name:string;status:string;code:string;duration_ms:number}
const dialog=ref<HTMLDialogElement>(),target=ref<Target>(),selection=ref(''),job=ref(''),busy=ref(false),steps=ref<Step[]>([]),error=ref(''),done=ref(false)
let generation=0,timer:ReturnType<typeof setTimeout>|undefined
const names=['configuration','dns','tcp','ssh','fingerprint','authentication','relay']
function label(prefix:string,value:string){return t(('feature.'+prefix+value) as MessageKey)}
function state(name:string){return steps.value.find(s=>s.name===name)}
function show(value:Target,connection:string){target.value=value;selection.value=connection;steps.value=[];error.value='';done.value=false;dialog.value?.showModal()}
async function cancel(){generation++;clearTimeout(timer);const id=job.value;job.value='';busy.value=false;done.value=true;if(id)await api('/diagnostics/'+id,'DELETE').catch(()=>{});error.value=t('feature.cancelled')}
async function close(){await cancel();dialog.value?.close()}
async function run(){
 if(!target.value||busy.value)return
 const current=++generation;busy.value=true;done.value=false;error.value='';steps.value=[]
 try {
  const started=await api<{id:string}>(`/targets/${encodeURIComponent(target.value.id)}/diagnostics`,'POST',{connection:selection.value})
  if(current!==generation){await api('/diagnostics/'+started.id,'DELETE');return};job.value=started.id
  const poll=async()=>{try{const report=await api<{done:boolean;steps:Step[]}>('/diagnostics/'+started.id);if(current!==generation)return;steps.value=report.steps;done.value=report.done;busy.value=!report.done;if(!report.done)timer=setTimeout(poll,300);else job.value=''}catch(e){if(current===generation){error.value=e instanceof Error?e.message:String(e);busy.value=false}}}
  await poll()
 }catch(e){if(current===generation){error.value=e instanceof Error?e.message:String(e);busy.value=false}}
}
onUnmounted(()=>{void cancel()})
defineExpose({show})
</script>
<template>
 <dialog ref="dialog" class="diagnostic-dialog" aria-labelledby="diagnostic-heading" @cancel.prevent="close">
  <div class="dialog-heading"><h2 id="diagnostic-heading">{{ t('feature.diagnostics') }}</h2><button type="button" class="close-button" :aria-label="t('feature.close')" @click="close">×</button></div>
  <div v-if="target" class="dialog-content">
   <p class="diagnostic-target">{{ target.name }}</p><p class="hint">{{ t('feature.diagnosticHint') }}</p>
   <label>{{ t('feature.connection') }}<span class="polished-select diagnostic-account-select"><select v-model="selection" :disabled="busy"><option v-for="relay in relayOptions(target)" :key="relay.id" :value="relay.id" :disabled="!relayActive(relay)">{{ display(relayLabel(target,relay)) }}</option><option v-for="login in (canManage ? loginOptions(target) : [])" :key="login.id" :value="'server:'+login.id">{{ login.user }} · {{ t('feature.direct') }}</option></select></span></label>
   <ol class="diagnostic-steps"><li v-for="name in names.filter(n=>n!=='relay'||!selection.startsWith('server:'))" :key="name" :class="state(name)?.status || 'pending'"><strong>{{ label('stage.',name) }}</strong><span class="diagnostic-badge">{{ state(name)?label('status.',state(name)!.status):t(done?'feature.skipped':'feature.waiting') }}</span><small v-if="state(name)">{{ state(name)!.duration_ms }} ms · {{ label('code.',state(name)!.code) }}</small></li></ol>
   <p v-if="error" class="error" role="alert">{{ display(error) }}</p>
   <div class="diagnostic-actions"><button v-if="busy" @click="cancel">{{ t('feature.cancel') }}</button><button v-else class="primary" @click="run">{{ t('feature.startDiagnostic') }}</button></div>
  </div>
 </dialog>
</template>
<style scoped>
/* Preserve exact light/dark surface and text RGB values expected by diagnostics regression tests. */
.diagnostic-dialog {
  background: #ffffff;
  color: #243247;
  border-color: var(--border, #d7e2de);
  width: min(650px, calc(100vw - 24px));
  max-height: 90dvh;
  overflow: auto;
}

.diagnostic-target {
  font-size: 14px;
  font-weight: 650;
  margin-bottom: 4px;
}

.diagnostic-account-select {
  width: 100%;
  margin-top: 2px;
}

.diagnostic-account-select select {
  font-size: 13px;
  min-height: 40px;
  border-radius: 9px;
}

.diagnostic-steps {
  margin: 16px 0;
  padding-left: 20px;
  display: grid;
  gap: 8px;
}

.diagnostic-steps li {
  padding: 9px 12px;
  border-radius: 8px;
  border: 1px solid var(--border, #e1e7ef);
  background: var(--subtle, #f6faf8);
}

.diagnostic-steps li.passed {
  border-color: rgba(20, 120, 82, 0.28);
  background: rgba(20, 120, 82, 0.06);
}

.diagnostic-steps li.failed {
  border-color: rgba(189, 53, 53, 0.35);
  background: rgba(189, 53, 53, 0.08);
}

.diagnostic-badge {
  display: inline-block;
  margin-left: 10px;
  padding: 1px 7px;
  border-radius: 9999px;
  font-size: 11px;
  font-weight: 600;
  background: rgba(108, 128, 123, 0.14);
}

.diagnostic-steps li.passed .diagnostic-badge {
  color: #147852;
  background: rgba(20, 120, 82, 0.14);
}

.diagnostic-steps li.failed .diagnostic-badge {
  color: #bd3535;
  background: rgba(189, 53, 53, 0.16);
}

.diagnostic-steps small {
  display: block;
  margin-top: 4px;
  overflow-wrap: anywhere;
}

.diagnostic-actions {
  margin-top: 14px;
  display: flex;
  justify-content: flex-end;
}

.diagnostic-dialog .hint,
.diagnostic-steps small {
  color: var(--muted, #607080);
}

:global(.machine-page[data-theme='dark'] .diagnostic-dialog) {
  background: #263548;
  color: #edf2f9;
  border-color: #52647c;
}

:global(.machine-page[data-theme='dark'] .diagnostic-dialog .dialog-heading) {
  background: #263548;
  border-color: #3d4f66;
}

:global(.machine-page[data-theme='dark'] .diagnostic-dialog .diagnostic-steps li) {
  background: rgba(15, 25, 38, 0.45);
  border-color: #3f526b;
}

:global(.machine-page[data-theme='dark'] .diagnostic-dialog .diagnostic-steps li.passed .diagnostic-badge) {
  color: #7de4ba;
  background: rgba(34, 184, 166, 0.22);
}

:global(.machine-page[data-theme='dark'] .diagnostic-dialog .diagnostic-steps li.failed .diagnostic-badge) {
  color: #ffa29a;
  background: rgba(212, 75, 90, 0.26);
}

:global(.machine-page[data-theme='dark'] .diagnostic-dialog :is(.hint, .diagnostic-steps small)) {
  color: #becbdd;
}
</style>
