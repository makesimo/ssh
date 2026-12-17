import { test, expect } from '@playwright/test'
import { desktopEvent, desktopFixture } from './desktop-fixture'
import { readFileSync } from 'node:fs'

const base = {
  Info: () => ({
    ready: true,
    needs_setup: false,
    active: 0,
    settings: {},
    data_dir: '/测试数据',
    version: '0.2.0',
    mode: 'remote',
    server_url: 'https://gw.example.com:8080',
    error: '',
  }),
  Call: (_method: string, path: string) =>
    path === '/security'
      ? { status: 200, data: { enabled: false, locked: false } }
      : { status: 401, data: { error: '请先登录' } },
}

const defaultPackageUrl = 'https://gw.example.com:28081/downloads/ssh-gateway-windows-amd64.zip'

test('桌面端手动更新：不自动检查，显示线上更新包地址、版本号、支持自定义地址与进度反馈', async ({ page }) => {
  let probeCalls = 0
  let savedCustomUrl = ''
  const appliedUrls: string[] = []
  let resolveApply!: () => void

  await desktopFixture(page, {
    ...base,
    GetUpdateConfig: () => ({
      current_version: '0.2.0',
      current_sha256: 'aaaa1111bbbb2222cccc3333dddd4444',
      default_url: defaultPackageUrl,
      custom_url: savedCustomUrl,
      effective_url: savedCustomUrl || defaultPackageUrl,
      can_self_update: true,
      platform: 'windows',
    }),
    SaveUpdateURL: (url: string) => {
      savedCustomUrl = url
      return {
        current_version: '0.2.0',
        current_sha256: 'aaaa1111bbbb2222cccc3333dddd4444',
        default_url: defaultPackageUrl,
        custom_url: savedCustomUrl,
        effective_url: savedCustomUrl || defaultPackageUrl,
        can_self_update: true,
        platform: 'windows',
      }
    },
    ProbeUpdate: (url: string) => {
      probeCalls++
      return {
        url,
        package_type: 'zip',
        available: true,
        up_to_date: false,
        size: 50 * 1024 * 1024,
        sha256: '1234567890abcdef1234567890abcdef',
        modified_at: '2026-12-17T12:00:00Z',
        server_version: '0.3.0',
      }
    },
    ApplyManualUpdate: (url: string) => {
      appliedUrls.push(url)
      return new Promise<void>(resolve => {
        resolveApply = resolve
      })
    },
  })

  await page.goto('/')
  await expect(page.getByRole('button', { name: '当前版本 0.2.0', exact: true })).toBeInViewport()
  expect(probeCalls).toBe(0)

  await page.getByRole('button', { name: '当前版本 0.2.0', exact: true }).click()
  const dialog = page.locator('dialog[open]')
  await expect(dialog).toBeVisible()
  const urlInput = dialog.getByLabel('线上更新包地址（ZIP / EXE）', { exact: true })
  await expect(urlInput).toHaveValue(defaultPackageUrl)
  await expect(dialog).toContainText('发现可下载更新包')
  await expect(dialog).toContainText('v0.3.0')
  await expect(dialog).toContainText('50.00 MB')
  expect(probeCalls).toBe(1)

  const customUrl = 'https://cdn.example.com/downloads/ssh-gateway-windows-amd64.zip'
  await urlInput.fill(customUrl)
  await dialog.getByRole('button', { name: '下载并更新', exact: true }).click()

  await expect.poll(() => appliedUrls).toEqual([customUrl])
  expect(savedCustomUrl).toBe(customUrl)

  await desktopEvent(page, 'desktop:update-progress', {
    phase: 'downloading',
    downloaded: 25 * 1024 * 1024,
    total: 50 * 1024 * 1024,
    percent: 50,
  })
  await expect(dialog).toContainText('正在下载更新包')
  await expect(dialog).toContainText('25.00 MB / 50.00 MB (50%)')

  await desktopEvent(page, 'desktop:update-progress', {
    phase: 'extracting',
    downloaded: 50 * 1024 * 1024,
    total: 50 * 1024 * 1024,
    percent: 100,
  })
  await expect(dialog).toContainText('正在解压更新包')

  resolveApply()
  await expect(dialog).toContainText('更新完成，程序即将自动重启')
  await page.unrouteAll({ behavior: 'wait' })
})

test('浏览器端从系统设置打开程序更新，展示线上 ZIP 更新包地址并已移除批量导入', async ({ page }) => {
  const pkgUrl = 'http://127.0.0.1:18080/downloads/ssh-gateway-windows-amd64.zip'
  await page.route('**/api/version', route => route.fulfill({ json: { version: '0.2.0' } }))
  await page.route('**/api/update/package', route =>
    route.fulfill({
      json: {
        available: true,
        filename: 'ssh-gateway-windows-amd64.zip',
        package_type: 'zip',
        download_path: '/downloads/ssh-gateway-windows-amd64.zip',
        download_url: pkgUrl,
        size: 50 * 1024 * 1024,
        sha256: 'fedcba9876543210fedcba9876543210',
        modified_at: '2026-12-17T12:00:00Z',
        server_version: '0.2.0',
      },
    }),
  )

  await page.goto('/')
  const fixture = JSON.parse(readFileSync('.test-fixture/connection.json', 'utf8'))
  await page.getByLabel('管理员密码').fill(fixture.admin_password)
  await page.getByRole('button', { name: '进入中转台' }).click()
  const expand = page.getByRole('button', { name: '展开菜单', exact: true })
  if (await expand.isVisible()) await expand.click()

  await page.getByRole('button', { name: '系统设置', exact: true }).click()
  const menu = page.locator('#system-settings-menu')
  await expect(menu.getByRole('button', { name: '批量导入机器', exact: true })).toHaveCount(0)
  await menu.getByRole('button', { name: '程序更新', exact: true }).click()

  const dialog = page.locator('dialog[open]')
  await expect(dialog.getByLabel('线上更新包地址（ZIP / EXE）', { exact: true })).toHaveValue(pkgUrl)
  const link = dialog.getByRole('link', { name: '下载更新包', exact: true })
  await expect(link).toHaveAttribute('href', pkgUrl)
  await expect(link).toHaveAttribute('download', 'ssh-gateway-windows-amd64.zip')
})

test('Long preview version stays within the expanded sidebar', async ({ page }) => {
  const version = '0.1.1-preview.20260923.14'
  await page.route('**/api/version', route => route.fulfill({ json: { version } }))
  const fixture = JSON.parse(readFileSync('.test-fixture/connection.json', 'utf8'))
  await page.request.post('/api/login', { data: { username: 'ssh-admin', password: fixture.admin_password } })
  for (const language of ['zh-CN', 'en']) {
    await page.goto('/?lang=' + language)
    await expect(page.locator('#workspace-sidebar')).toBeVisible()
    const expand = page.getByRole('button', { name: language === 'en' ? 'Expand menu' : '展开菜单', exact: true })
    if (await expand.isVisible()) await expand.click()
    for (const width of [1440, 800]) {
      await page.setViewportSize({ width, height: 800 })
      const label = page.locator('.sidebar-version .version-label')
      const number = page.locator('.sidebar-version .version-number')
      await expect(number).toHaveAttribute('title', 'v' + version)
      const labelBox = (await label.boundingBox())!
      const numberBox = (await number.boundingBox())!
      const sidebar = (await page.locator('#workspace-sidebar').boundingBox())!
      expect(labelBox.height).toBeLessThan(25)
      expect(numberBox.y).toBeGreaterThanOrEqual(labelBox.y + labelBox.height)
      expect(numberBox.x + numberBox.width).toBeLessThanOrEqual(sidebar.x + sidebar.width)
      await page.screenshot({ path: `test-results/sidebar-version-${language}-${width}.png` })
    }
  }
})
