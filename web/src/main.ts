import { t } from './i18n'
import { createApp, h } from 'vue'
import LanguageSwitcher from './LanguageSwitcher.vue'
import { initialiseDesktop, native } from './desktop'
import { initAppWindowTitle } from './page-title'
import './tokens.css'
import './style.css'
import './theme.css'
import './app-window-title.css'
import './mobile.css'

async function start() {
  initAppWindowTitle()
  await initialiseDesktop()
  if (!native && !new URLSearchParams(window.location.search).has('window')) {
    try {
      const standalone = window.matchMedia?.('(display-mode: standalone)').matches
      if (standalone && window.outerWidth > 0 && window.outerWidth < 1520 && window.screen?.availWidth >= 1200 && !sessionStorage.getItem('gw:pwa-resized')) {
        sessionStorage.setItem('gw:pwa-resized', '1')
        window.resizeTo(Math.min(1520, window.screen.availWidth), Math.min(920, window.screen.availHeight))
      }
    } catch { /* 浏览器限制或无权限调整窗口大小时忽略 */ }
  }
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
