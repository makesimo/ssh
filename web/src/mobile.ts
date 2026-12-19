import { native } from './desktop'

const MOBILE_UA_RE = /Android.*Mobile|iPhone|iPod|Windows Phone|IEMobile|Opera Mini|BlackBerry|webOS|HarmonyOS.*Mobile|Mobile/i
const MOBILE_VIEWPORT = 'width=device-width, initial-scale=1.0, maximum-scale=1.0, viewport-fit=cover'
const DESKTOP_VIEWPORT = 'width=1280'

export function isMobilePhone(): boolean {
  if (native || typeof window === 'undefined' || typeof navigator === 'undefined') return false
  const uaData = (navigator as Navigator & { userAgentData?: { mobile?: boolean } }).userAgentData
  if (uaData && typeof uaData.mobile === 'boolean') return uaData.mobile
  if (MOBILE_UA_RE.test(navigator.userAgent || '')) return true
  try {
    const coarse = window.matchMedia?.('(pointer: coarse)').matches ?? false
    const narrowScreen = Math.min(window.screen?.width || 9999, window.screen?.height || 9999) <= 768
    return coarse && narrowScreen
  } catch {
    return false
  }
}

export function applyMobileViewportMode(mobileDevice: boolean, mobileAIMode: boolean): void {
  if (typeof document === 'undefined') return
  const root = document.documentElement
  root.classList.toggle('mobile-device', mobileDevice)
  root.classList.toggle('mobile-ai-mode', mobileDevice && mobileAIMode)
  root.classList.toggle('mobile-desktop-mode', mobileDevice && !mobileAIMode)

  if (!mobileDevice) return
  let meta = document.querySelector<HTMLMetaElement>('meta[name="viewport"]')
  if (!meta) {
    meta = document.createElement('meta')
    meta.name = 'viewport'
    document.head.appendChild(meta)
  }
  const desired = mobileAIMode ? MOBILE_VIEWPORT : DESKTOP_VIEWPORT
  if (meta.getAttribute('content') !== desired) {
    meta.setAttribute('content', desired)
  }
}
