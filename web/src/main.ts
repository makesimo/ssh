import { t } from './i18n'
import { createApp, h } from 'vue'
import LanguageSwitcher from './LanguageSwitcher.vue'
import { initialiseDesktop, native } from './desktop'
import { initAppWindowTitle } from './page-title'
import './tokens.css'
import './style.css'
import './theme.css'
import './compact.css'
import './app-window-title.css'

async function start() {
  initAppWindowTitle()
  await initialiseDesktop()
  if (!native && window.isSecureContext && 'serviceWorker' in navigator) {
    void navigator.serviceWorker.register('/sw.js', { scope: '/' }).catch(() => {})
  }
  const { default: App } = await import('./App.vue')
  createApp(App).mount('#app')
}
void start().catch(error => {
  console.error(error)
  createApp({ setup: () => () => h('main', { class: 'loading' }, [
    h('div', { class: 'entry-language' }, [h(LanguageSwitcher)]),
    h('p', { role: 'alert' }, t('text.865a6e217f9f')),
  ]) }).mount('#app')
})
