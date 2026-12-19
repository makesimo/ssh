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

test('Mobile keeps PC viewport on non-AI pages, prompts to open AI Assistant, and adapts AI chat on mobile', async ({ browser }) => {
  const fixture = JSON.parse(readFileSync('.test-fixture/connection.json', 'utf8'))
  const mockLLM = await startMockMobileLLM()
  const context = await browser.newContext(MOBILE_IPHONE_CONTEXT)
  const page = await context.newPage()

  try {
    await page.goto('/?lang=zh-CN')
    await expect(page.locator('meta[name="viewport"]')).toHaveAttribute('content', 'width=1280')
    await expect(page.locator('html')).toHaveClass(/mobile-desktop-mode/)

    await page.getByLabel('管理员密码', { exact: true }).fill(fixture.admin_password)
    await page.getByRole('button', { name: '进入中转台 →', exact: true }).click()

    // Non-AI page keeps PC viewport and opens mobile AI redirect prompt
    const promptDialog = page.locator('.mobile-ai-prompt-dialog')
    await expect(promptDialog).toBeVisible()
    await expect(promptDialog).toContainText('手机端推荐使用 AI 助手')
    await expect(page.locator('meta[name="viewport"]')).toHaveAttribute('content', 'width=1280')
    await expect(page.locator('html')).toHaveClass(/mobile-desktop-mode/)

    // Configure mock LLM for chatting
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

    // Jump to mobile-adapted AI Assistant
    await promptDialog.getByRole('button', { name: '前往 AI 助手', exact: true }).click()
    await expect(promptDialog).toBeHidden()
    await expect(page.locator('meta[name="viewport"]')).toHaveAttribute('content', /width=device-width/)
    await expect(page.locator('html')).toHaveClass(/mobile-ai-mode/)

    // PC sidebar and topbar are hidden in mobile AI mode
    await expect(page.locator('#workspace-sidebar')).toBeHidden()
    await expect(page.locator('.topbar')).toBeHidden()

    const workspace = page.locator('.ai-workspace-shell.is-mobile')
    await expect(workspace).toBeVisible()

    // Session drawer starts closed on mobile
    await expect(workspace.locator('.ai-workspace-sidebar')).toHaveCount(0)

    // Create a session via header "+" button, wait for creation & models to load, then send a message
    await Promise.all([
      page.waitForResponse(res => res.url().includes('/api/ai/sessions') && res.request().method() === 'POST' && res.ok()),
      workspace.locator('.ai-mobile-new-btn').click(),
    ])
    const input = workspace.locator('.ai-composer-input')
    await expect(input).toBeVisible()
    await expect(workspace.locator('.ai-model-select')).toHaveValue(/.+/)
    await input.fill('查看当前主机状态')
    const sendBtn = workspace.locator('.ai-send-btn')
    await expect(sendBtn).toBeEnabled()
    await sendBtn.click()
    await expect(workspace).toContainText('移动端助手已收到：查看当前主机状态')

    // No horizontal overflow on mobile AI page, and composer footer stays on one compact row
    const noOverflow = await page.evaluate(() => document.documentElement.scrollWidth <= document.documentElement.clientWidth + 1)
    expect(noOverflow).toBe(true)
    const footBox = await workspace.locator('.ai-composer-foot').boundingBox()
    expect(footBox?.height).toBeLessThanOrEqual(42)
    const modeSelectBox = await workspace.getByLabel('执行权限模式', { exact: true }).boundingBox()
    expect(modeSelectBox?.width).toBeLessThanOrEqual(72)

    // Open and close session drawer overlay via exposed backdrop area
    await workspace.locator('.ai-toggle-list-btn').click()
    await expect(workspace.locator('.ai-workspace-sidebar.is-overlay')).toBeVisible()
    await workspace.locator('.ai-sidebar-backdrop').click({ position: { x: 360, y: 200 } })
    await expect(workspace.locator('.ai-workspace-sidebar')).toHaveCount(0)

    // Switch back to Desktop view: restores width=1280 and does not re-open prompt
    await workspace.locator('.ai-mobile-desktop-btn').click()
    await expect(page.locator('meta[name="viewport"]')).toHaveAttribute('content', 'width=1280')
    await expect(page.locator('html')).toHaveClass(/mobile-desktop-mode/)
    await expect(promptDialog).toBeHidden()

    // Floating AI button on mobile PC page jumps straight back to mobile AI page
    await page.locator('.ai-floating-fab').click()
    await expect(page.locator('html')).toHaveClass(/mobile-ai-mode/)
    await expect(workspace).toBeVisible()
  } finally {
    await context.close().catch(() => {})
    await mockLLM.close()
  }
})
