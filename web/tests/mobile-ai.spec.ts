import { test, expect } from '@playwright/test'
import { readFileSync } from 'node:fs'
import http from 'node:http'

function startMockMobileLLM() {
  const server = http.createServer((req, res) => {
    const chunks: Buffer[] = []
    req.on('data', c => chunks.push(c))
    req.on('end', () => {
      const parsed = JSON.parse(Buffer.concat(chunks).toString('utf8') || '{}')
      const messages = Array.isArray(parsed.messages) ? parsed.messages : []
      const last = messages[messages.length - 1] || {}
      res.writeHead(200, { 'Content-Type': 'application/json' })
      res.end(
        JSON.stringify({
          choices: [{ message: { role: 'assistant', content: `移动端助手已收到：${String(last.content || '')}` } }],
        }),
      )
    })
  })
  return new Promise<{ url: string; close: () => Promise<void> }>(resolve => {
    server.listen(0, '127.0.0.1', () => {
      const addr = server.address() as { port: number }
      resolve({
        url: `http://127.0.0.1:${addr.port}/v1`,
        close: () => new Promise<void>(done => server.close(() => done())),
      })
    })
  })
}

const MOBILE_IPHONE_CONTEXT = {
  viewport: { width: 390, height: 844 },
  hasTouch: true,
  isMobile: true,
  userAgent:
    'Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.0 Mobile/15E148 Safari/604.1',
}

async function expectNoHorizontalOverflow(page: import('@playwright/test').Page, label: string) {
  const metrics = await page.evaluate(() => ({
    scrollWidth: document.documentElement.scrollWidth,
    clientWidth: document.documentElement.clientWidth,
  }))
  expect(metrics.scrollWidth, `${label}: horizontal overflow`).toBeLessThanOrEqual(metrics.clientWidth + 1)
}

async function navigateMobileDrawer(page: import('@playwright/test').Page, navName: string) {
  await page.locator('.topbar .sidebar-toggle-button').click()
  await expect(page.locator('.app-layout.mobile-nav-open')).toBeVisible()
  await page.locator('#workspace-sidebar').getByRole('button', { name: navName, exact: true }).click()
  await expect(page.locator('.app-layout.mobile-nav-open')).toHaveCount(0)
}

test('Unified mobile shell adapts login, all management pages, dialogs, AI chat, WebSSH desktop fallback, and desktop switch', async ({ browser }) => {
  const fixture = JSON.parse(readFileSync('.test-fixture/connection.json', 'utf8'))
  const mockLLM = await startMockMobileLLM()
  const context = await browser.newContext(MOBILE_IPHONE_CONTEXT)
  const page = await context.newPage()

  try {
    // 1. Login page uses unified mobile shell viewport (width=device-width) with zero overflow
    await page.goto('/?lang=zh-CN')
    await expect(page.locator('meta[name="viewport"]')).toHaveAttribute('content', /width=device-width/)
    await expect(page.locator('html')).toHaveClass(/mobile-shell/)
    await expectNoHorizontalOverflow(page, 'login')

    await page.getByLabel('管理员密码', { exact: true }).fill(fixture.admin_password)
    await page.getByRole('button', { name: '进入中转台 →', exact: true }).click()
    await expect(page.locator('.topbar')).toBeVisible()
    await expect(page.locator('html')).toHaveClass(/mobile-shell/)
    await expectNoHorizontalOverflow(page, 'targets')

    // Configure mock LLM for AI tests
    const saveRes = await page.request.put('/api/ai/settings', {
      data: {
        engine_mode: 'builtin',
        pi_path: '',
        deny_list: [],
        models: [{
          name: 'Mock Mobile GPT',
          protocol: 'openai-compat',
          model: 'mock-mobile',
          api_url: mockLLM.url,
          supports_thinking: false,
          api_key: 'sk-fictional-mobile-key',
        }],
      },
    })
    expect(saveRes.ok()).toBeTruthy()

    // 2. Verify TargetEditor dialog fits inside 390px viewport
    await page.getByRole('button', { name: '＋ 添加终端', exact: true }).click()
    const targetDialog = page.locator('dialog.target-editor[open]')
    await expect(targetDialog).toBeVisible()
    const dlgBox = await targetDialog.boundingBox()
    expect(dlgBox).toBeTruthy()
    expect(dlgBox!.width).toBeLessThanOrEqual(390)
    await targetDialog.locator('.close-button').click()
    await expect(targetDialog).toHaveCount(0)

    // 3. Open WebSSH terminal popup -> automatically uses desktop viewport (width=1280) while main tab stays mobile-shell
    const terminalBtn = page.locator('.ssh-connections-table .terminal-button').first()
    if (await terminalBtn.count()) {
      const [websshPage] = await Promise.all([
        context.waitForEvent('page'),
        terminalBtn.click(),
      ])
      await websshPage.waitForLoadState('domcontentloaded')
      await expect(websshPage.locator('meta[name="viewport"]')).toHaveAttribute('content', 'width=1280')
      await expect(websshPage.locator('html')).toHaveClass(/mobile-desktop-mode/)
      await websshPage.close()
      await expect(page.locator('html')).toHaveClass(/mobile-shell/)
    }

    // 4. Navigate across all flow management pages via unified global drawer and assert zero horizontal overflow
    for (const navName of ['端口映射', '穿透/Win通道', '安全中心', '帐号管理']) {
      await navigateMobileDrawer(page, navName)
      await expect(page.locator('.topbar-breadcrumb')).toContainText(navName)
      await expectNoHorizontalOverflow(page, navName)
    }

    // 5. Navigate to AI Assistant -> full-height app page inside unified shell
    await navigateMobileDrawer(page, 'AI助手')
    await expect(page.locator('.app-layout.mobile-page-app')).toBeVisible()
    const workspace = page.locator('.ai-workspace-shell.is-mobile')
    await expect(workspace).toBeVisible()
    await expect(workspace.locator('.ai-workspace-sidebar')).toHaveCount(0)

    await Promise.all([
      page.waitForResponse(res => res.url().includes('/api/ai/sessions') && res.request().method() === 'POST' && res.ok()),
      workspace.locator('.ai-mobile-new-btn').click(),
    ])
    const input = workspace.locator('.ai-composer-input')
    await expect(input).toBeVisible()
    await expect(workspace.locator('.ai-model-select')).toHaveValue(/.+/)
    await input.fill('查看当前主机状态')
    await workspace.locator('.ai-send-btn').click()
    await expect(workspace).toContainText('移动端助手已收到：查看当前主机状态')
    await expectNoHorizontalOverflow(page, 'ai')

    const footBox = await workspace.locator('.ai-composer-foot').boundingBox()
    expect(footBox?.height).toBeLessThanOrEqual(42)
    const modeSelectBox = await workspace.getByLabel('执行权限模式', { exact: true }).boundingBox()
    expect(modeSelectBox?.width).toBeLessThanOrEqual(72)

    // Open and close AI session sub-drawer overlay
    await workspace.locator('.ai-toggle-list-btn').click()
    await expect(workspace.locator('.ai-workspace-sidebar.mobile-subdrawer')).toBeVisible()
    await workspace.locator('.ai-sidebar-backdrop').click({ position: { x: 360, y: 200 } })
    await expect(workspace.locator('.ai-workspace-sidebar')).toHaveCount(0)

    // 6. Switch to Desktop view via global drawer -> restores width=1280 and shows return pill
    await page.locator('.topbar .sidebar-toggle-button').click()
    await page.locator('#workspace-sidebar .mobile-desktop-switch-btn').click()
    await expect(page.locator('meta[name="viewport"]')).toHaveAttribute('content', 'width=1280')
    await expect(page.locator('html')).toHaveClass(/mobile-desktop-mode/)

    // Tap floating "返回手机版" pill -> restores unified mobile shell
    await page.locator('.mobile-return-fab').click()
    await expect(page.locator('meta[name="viewport"]')).toHaveAttribute('content', /width=device-width/)
    await expect(page.locator('html')).toHaveClass(/mobile-shell/)
  } finally {
    await context.close().catch(() => {})
    await mockLLM.close()
  }
})

test('Mobile adapts API Keys page inside unified shell with key selector, dashboard/AI tabs, and zero overflow', async ({ browser }) => {
  const fixture = JSON.parse(readFileSync('.test-fixture/connection.json', 'utf8'))
  const mockLLM = await startMockMobileLLM()
  const context = await browser.newContext(MOBILE_IPHONE_CONTEXT)
  const page = await context.newPage()

  try {
    await page.request.post('/api/login', {
      data: { username: 'ssh-admin', password: fixture.admin_password },
    })
    await page.request.put('/api/ai/settings', {
      data: {
        engine_mode: 'builtin',
        pi_path: '',
        deny_list: [],
        models: [{
          name: 'Mock Mobile Key GPT',
          protocol: 'openai-compat',
          model: 'mock-mobile-key',
          api_url: mockLLM.url,
          supports_thinking: false,
          api_key: 'sk-fictional-mobile-key',
        }],
      },
    })
    await page.request.post('/api/keys', { data: { name: 'Mobile Key Alpha', tag: 'Cloud', base_url: 'https://api.example.com', key: 'sk-fictional-mobile-alpha' } })
    await page.request.post('/api/keys', { data: { name: 'Mobile Key Beta', tag: 'AI', base_url: 'https://api.openai.com', key: 'sk-fictional-mobile-beta' } })

    await page.goto('/?lang=zh-CN#tab=apikeys')
    await expect(page.locator('meta[name="viewport"]')).toHaveAttribute('content', /width=device-width/)
    await expect(page.locator('html')).toHaveClass(/mobile-shell/)
    await expect(page.locator('.topbar')).toBeVisible()
    await expect(page.locator('.topbar-breadcrumb')).toContainText('API Keys')

    const ws = page.locator('.apikey-workspace.is-mobile')
    await expect(ws).toBeVisible()
    await expect(ws.locator('.apikey-selector-panel')).toHaveCount(0)

    // Open Key selector dropdown, switch to Mobile Key Alpha -> closes automatically
    await ws.locator('.apikey-selector-trigger').click()
    await expect(ws.locator('.apikey-selector-panel.is-mobile')).toBeVisible()
    await expectNoHorizontalOverflow(page, 'apikeys-selector')
    await ws.locator('.apikey-selector-panel .apikey-list-item', { hasText: 'Mobile Key Alpha' }).click()
    await expect(ws.locator('.apikey-selector-panel')).toHaveCount(0)
    await expect(ws.locator('.apikey-mobile-title')).toHaveText('Mobile Key Alpha')

    // Dashboard tab is active by default, renders Tabs, and has no horizontal overflow
    const dashboardTab = ws.locator('.apikey-mobile-tabs').getByRole('tab', { name: '看板', exact: true })
    const aiTab = ws.locator('.apikey-mobile-tabs').getByRole('tab', { name: 'AI 助手', exact: true })
    await expect(dashboardTab).toHaveAttribute('aria-selected', 'true')
    await expect(ws.locator('.apikey-genui-preview')).toBeVisible()
    await ws.locator('.apikey-genui-preview').getByRole('tab', { name: '接口与配置', exact: true }).click()
    await expect(ws.locator('.apikey-genui-preview')).toContainText('SSH Gateway 本机 IP')
    await expectNoHorizontalOverflow(page, 'apikeys-dashboard')

    // Clicking an interactive Send button inside dashboard switches to AI tab and sends prompt
    await ws.locator('.apikey-genui-preview').getByRole('button', { name: '测接口连通性', exact: true }).click()
    await expect(aiTab).toHaveAttribute('aria-selected', 'true')
    await expect(ws.locator('.apikey-ai-col')).toBeVisible()
    await expect(ws.locator('.apikey-ai-col')).toContainText('移动端助手已收到', { timeout: 10000 })
    await expectNoHorizontalOverflow(page, 'apikeys-ai')

    const footBox = await ws.locator('.ai-composer-foot').boundingBox()
    expect(footBox?.height).toBeLessThanOrEqual(42)
  } finally {
    await context.close().catch(() => {})
    await mockLLM.close()
  }
})
