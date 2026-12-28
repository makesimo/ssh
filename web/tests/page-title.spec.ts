import { test, expect, type Page } from '@playwright/test'
import { readFileSync } from 'node:fs'

const fixture = () => JSON.parse(readFileSync('.test-fixture/connection.json', 'utf8'))

async function login(page: Page, lang: 'zh-CN' | 'en' = 'zh-CN') {
  await page.goto(`/?lang=${lang}`)
  const passwordLabel = lang === 'zh-CN' ? '管理员密码' : 'Administrator password'
  const submitLabel = lang === 'zh-CN' ? '进入中转台 →' : 'Sign in →'
  const headingLabel = lang === 'zh-CN' ? 'SSH 连接' : 'SSH connections'
  await page.getByLabel(passwordLabel, { exact: true }).fill(fixture().admin_password)
  await page.getByRole('button', { name: submitLabel, exact: true }).click()
  await expect(page.getByRole('heading', { name: headingLabel, exact: true })).toBeVisible()
}

test('网页模式下标题随菜单与语言切换，且不以 SSH Gateway 开头', async ({ page }) => {
  const initialHtml = await (await page.request.get('/')).text()
  expect(initialHtml).not.toContain('app-window-titlebar')

  await page.goto('/?lang=zh-CN')
  await expect(page.locator('#app-window-titlebar')).toHaveCount(0)
  await expect(page).toHaveTitle('登录中转台 · SSH Gateway')
  await expect(page.locator('meta[name="application-title"]')).toHaveAttribute('content', '登录中转台 · SSH Gateway')

  await login(page, 'zh-CN')
  await expect(page).toHaveTitle('SSH 连接 · SSH Gateway')
  await expect(page.locator('meta[name="application-title"]')).toHaveAttribute('content', 'SSH 连接 · SSH Gateway')

  await page.locator('#workspace-sidebar .nav-item[aria-label="端口映射"]').click()
  await expect(page).toHaveTitle('端口映射 · SSH Gateway')
  await expect(page.locator('meta[name="application-title"]')).toHaveAttribute('content', '端口映射 · SSH Gateway')

  await page.locator('#workspace-sidebar .nav-item[aria-label="账号管理"]').click()
  await expect(page).toHaveTitle('账号管理 · SSH Gateway')
  await expect(page.locator('meta[name="application-title"]')).toHaveAttribute('content', '账号管理 · SSH Gateway')

  await page.locator('#workspace-sidebar .nav-item[aria-label="穿透/Win通道"]').click()
  await expect(page).toHaveTitle('穿透/Win通道 · SSH Gateway')
  await expect(page.locator('meta[name="application-title"]')).toHaveAttribute('content', '穿透/Win通道 · SSH Gateway')

  // 切换为英文后标题同步更新
  await page.locator('.language-trigger').click()
  await page.locator('.language-menu:popover-open').getByRole('button', { name: 'English', exact: true }).click()
  await expect(page).toHaveTitle('Tunnel / Win · SSH Gateway')
  await expect(page.locator('meta[name="application-title"]')).toHaveAttribute('content', 'Tunnel / Win · SSH Gateway')

  await page.locator('#workspace-sidebar .nav-item[aria-label="Port forwarding"]').click()
  await expect(page).toHaveTitle('Port forwarding · SSH Gateway')
  await expect(page.locator('meta[name="application-title"]')).toHaveAttribute('content', 'Port forwarding · SSH Gateway')
})

test('已安装 PWA 模式下同步任务栏标题与窗口标题栏', async ({ page }) => {
  await page.addInitScript(() => {
    const originalMatchMedia = window.matchMedia.bind(window)
    window.matchMedia = ((query: string) => {
      if (query.includes('display-mode: standalone') || query.includes('display-mode: window-controls-overlay')) {
        return {
          matches: true,
          media: query,
          onchange: null,
          addListener() {},
          removeListener() {},
          addEventListener() {},
          removeEventListener() {},
          dispatchEvent: () => false,
        } as unknown as MediaQueryList
      }
      return originalMatchMedia(query)
    }) as typeof window.matchMedia
    Object.defineProperty(navigator, 'windowControlsOverlay', {
      configurable: true,
      value: {
        visible: true,
        getTitlebarAreaRect: () => ({ x: 0, y: 0, width: 960, height: 32 }),
        addEventListener() {},
        removeEventListener() {},
      },
    })
  })

  await login(page, 'zh-CN')
  await expect(page.locator('#app-window-titlebar')).toBeVisible()
  await expect(page.locator('#app-window-title')).toHaveText('SSH 连接 · SSH Gateway')
  await expect(page.locator('meta[name="application-title"]')).toHaveAttribute('content', 'SSH 连接 · SSH Gateway')
  await expect(page).toHaveTitle('H - SSH 连接')

  await page.locator('#workspace-sidebar .nav-item[aria-label="端口映射"]').click()
  await expect(page.locator('#app-window-title')).toHaveText('端口映射 · SSH Gateway')
  await expect(page.locator('meta[name="application-title"]')).toHaveAttribute('content', '端口映射 · SSH Gateway')
  await expect(page).toHaveTitle('H - 端口映射')

  await page.locator('#workspace-sidebar .nav-item[aria-label="穿透/Win通道"]').click()
  await expect(page.locator('#app-window-title')).toHaveText('穿透/Win通道 · SSH Gateway')
  await expect(page.locator('meta[name="application-title"]')).toHaveAttribute('content', '穿透/Win通道 · SSH Gateway')
  await expect(page).toHaveTitle('H - 穿透/Win通道')
})
