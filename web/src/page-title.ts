import { setDesktopWindowTitle } from './desktop'

interface WindowControlsOverlayLike extends EventTarget {
  visible?: boolean
  getTitlebarAreaRect?: () => DOMRect
}

interface NavigatorWithPWA extends Navigator {
  standalone?: boolean
  windowControlsOverlay?: WindowControlsOverlayLike
}

const defaultAppName = 'H'
const defaultBrandName = 'SSH Gateway'
const brandNames = ['SSH Gateway', 'SSH网关']
let initialized = false
let lastPageTitle = ''

function appName(): string {
  return document.querySelector<HTMLMetaElement>('meta[name="application-name"]')?.content?.trim() || defaultAppName
}

export function isInstalledApp(): boolean {
  const nav = navigator as NavigatorWithPWA
  return matchMedia('(display-mode: standalone), (display-mode: window-controls-overlay)').matches
    || nav.standalone === true
    || Boolean(nav.windowControlsOverlay?.visible)
}

function ensureApplicationTitleMeta(): HTMLMetaElement {
  let meta = document.querySelector<HTMLMetaElement>('meta[name="application-title"]')
  if (!meta) {
    meta = document.createElement('meta')
    meta.name = 'application-title'
    document.head.append(meta)
  }
  return meta
}

function cleanText(value: string): string {
  return value.replace(/\s+/g, ' ').trim()
}

function installedDocumentTitle(pageTitle: string, name: string): string {
  if (!pageTitle || pageTitle === name) return name
  if (pageTitle === name || pageTitle.startsWith(`${name}-`) || pageTitle.startsWith(`${name} - `)) return pageTitle
  const suffix = brandNames.map(brand => ` · ${brand}`).find(item => pageTitle.endsWith(item))
  const shortTitle = suffix ? pageTitle.slice(0, -suffix.length).trim() : pageTitle
  return shortTitle ? `${name} - ${shortTitle}` : name
}

function ensureTitlebarElement(): HTMLElement {
  let header = document.getElementById('app-window-titlebar')
  if (!header) {
    header = document.createElement('header')
    header.id = 'app-window-titlebar'
    header.setAttribute('aria-label', defaultBrandName)
    const content = document.createElement('div')
    content.className = 'app-window-title-content'
    const icon = document.createElement('img')
    icon.src = '/icon.svg?v=2'
    icon.alt = ''
    icon.width = 16
    icon.height = 16
    const label = document.createElement('span')
    label.id = 'app-window-title'
    const initialTitle = lastPageTitle || defaultBrandName
    label.textContent = initialTitle
    label.title = initialTitle
    content.append(icon, label)
    header.append(content)
    document.body.prepend(header)
  }
  return header
}

function updateTitlebarLabel(pageTitle: string) {
  const label = document.getElementById('app-window-title')
  if (!label) return
  if (label.textContent !== pageTitle) label.textContent = pageTitle
  if (label.title !== pageTitle) label.title = pageTitle
}

function updateOverlayGeometry() {
  const nav = navigator as NavigatorWithPWA
  const overlay = nav.windowControlsOverlay
  const media = matchMedia('(display-mode: window-controls-overlay)')
  const visible = !document.fullscreenElement && Boolean(overlay?.visible || media.matches)
  if (visible) {
    const titlebar = ensureTitlebarElement()
    titlebar.hidden = false
    updateTitlebarLabel(lastPageTitle || defaultBrandName)
  } else {
    const titlebar = document.getElementById('app-window-titlebar')
    if (titlebar) titlebar.hidden = true
  }
  document.documentElement.classList.toggle('window-controls-overlay', visible)
  const rect = visible ? overlay?.getTitlebarAreaRect?.() : undefined
  for (const [key, value] of Object.entries({ x: rect?.x, y: rect?.y, width: rect?.width, height: rect?.height })) {
    const property = `--window-titlebar-${key}`
    if (rect && rect.height > 0 && rect.width > 0 && Number.isFinite(value)) {
      document.documentElement.style.setProperty(property, `${value}px`)
    } else {
      document.documentElement.style.removeProperty(property)
    }
  }
}

export function initAppWindowTitle() {
  if (initialized) return
  initialized = true
  const nav = navigator as NavigatorWithPWA
  const overlay = nav.windowControlsOverlay
  const overlayMedia = matchMedia('(display-mode: window-controls-overlay)')
  const standaloneMedia = matchMedia('(display-mode: standalone)')
  const onModeChange = () => {
    updateOverlayGeometry()
    if (lastPageTitle) setPageTitle(lastPageTitle)
  }
  overlay?.addEventListener('geometrychange', onModeChange)
  overlayMedia.addEventListener('change', onModeChange)
  standaloneMedia.addEventListener('change', onModeChange)
  document.addEventListener('fullscreenchange', updateOverlayGeometry)
  updateOverlayGeometry()
}

export function formatSectionTitle(section: string, brand = defaultBrandName): string {
  const cleanSection = cleanText(section)
  const cleanBrand = cleanText(brand) || defaultBrandName
  if (!cleanSection || cleanSection === cleanBrand) return cleanBrand
  return `${cleanSection} · ${cleanBrand}`
}

export function setPageTitle(title: string) {
  const name = appName()
  const cleanTitle = cleanText(title) || name
  lastPageTitle = cleanTitle

  // Chromium 的安装应用使用 application-title 生成原生窗口标题，供任务栏和窗口切换器使用。
  const meta = ensureApplicationTitleMeta()
  if (meta.content !== cleanTitle) meta.content = cleanTitle
  updateTitlebarLabel(cleanTitle)

  // 网页模式使用以当前页面/菜单开头的标题；已安装 PWA 兼容未启用 application-title 的 Chromium 版本。
  const nextDocumentTitle = isInstalledApp() ? installedDocumentTitle(cleanTitle, name) : cleanTitle
  if (document.title !== nextDocumentTitle) document.title = nextDocumentTitle

  setDesktopWindowTitle(cleanTitle)
}
