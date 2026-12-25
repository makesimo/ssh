import { test, expect, type WebSocketRoute } from '@playwright/test'
import { readFileSync } from 'node:fs'

const IPHONE_UA =
  'Mozilla/5.0 (iPhone; CPU iPhone OS 17_5 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.5 Mobile/15E148 Safari/604.1'

test.use({
  viewport: { width: 390, height: 844 },
  userAgent: IPHONE_UA,
  hasTouch: true,
  isMobile: true,
})

test('Mobile WebSSH uses mobile viewport, switches panes with tabs, and supports inline paste & quick keys', async ({ page, context }) => {
  const fixture = JSON.parse(readFileSync('.test-fixture/connection.json', 'utf8'))
  await context.grantPermissions(['clipboard-read', 'clipboard-write'])
  await page.request.post('/api/login', { data: { username: 'ssh-admin', password: fixture.admin_password } })

  const inputs: string[] = []
  let terminalSocket!: WebSocketRoute
  await page.routeWebSocket(/\/terminal(?:\?|$)/, socket => {
    terminalSocket = socket
    const server = socket.connectToServer()
    socket.onMessage(message => {
      const data = JSON.parse(message.toString())
      if (data.type === 'input') inputs.push(data.data)
      server.send(message)
    })
  })

  await page.goto(`/?lang=zh-CN&window=1&machine=${fixture.target.id}&connection=default`)
  await expect(page.locator('.machine-page.is-mobile')).toBeVisible()
  // Default mobile view opens on Dashboard/File pane without auto-opening a terminal.
  await expect(page.locator('.terminal-tab')).toHaveCount(0)

  // Mobile viewport must stay device-width instead of falling back to desktop width=1280.
  const viewportContent = await page.locator('meta[name="viewport"]').getAttribute('content')
  expect(viewportContent).toContain('width=device-width')

  // Verify the 4 mobile workspace tabs switch between Dashboard/File, Terminal (auto-opens on tap), Files, and AI & Info.
  const tabs = page.locator('.machine-mobile-tabs')
  await expect(tabs.getByRole('tab', { name: '文件' })).toHaveAttribute('aria-selected', 'true')
  await expect(page.locator('.file-editor')).toBeVisible()
  await expect(page.locator('.machine-dashboard-stage')).toBeVisible()
  await expect(page.locator('.files-left')).toBeHidden()
  await expect(page.locator('.machine-right-drawer')).toBeHidden()

  await tabs.getByRole('tab', { name: '终端' }).click()
  await expect(page.locator('.terminal-tab.active i.online')).toBeVisible()
  await expect(page.locator('.terminal-area')).toBeVisible()
  await expect(page.locator('.files-left')).toBeHidden()
  await expect(page.locator('.machine-right-drawer')).toBeHidden()

  await tabs.getByRole('tab', { name: '目录' }).click()
  await expect(page.locator('.files-left')).toBeVisible()
  await expect(page.locator('.file-editor')).toBeHidden()
  await expect(page.locator('.machine-right-drawer')).toBeHidden()

  await tabs.getByRole('tab', { name: '文件' }).click()
  await expect(page.locator('.file-editor')).toBeVisible()
  await expect(page.locator('.terminal-area')).toBeHidden()
  await expect(page.locator('.files-left')).toBeHidden()

  await tabs.getByRole('tab', { name: 'AI · 信息' }).click()
  await expect(page.locator('.machine-right-drawer')).toBeVisible()
  await expect(page.locator('.file-editor')).toBeHidden()
  await expect(page.locator('.files-left')).toBeHidden()

  await tabs.getByRole('tab', { name: '终端' }).click()
  await expect(page.locator('.terminal-area')).toBeVisible()

  // Inline mobile paste bar: HTTPS direct clipboard read.
  const mobileBar = page.locator('.terminal-mobile-bar')
  await expect(mobileBar).toBeVisible()
  await page.evaluate(() => navigator.clipboard.writeText('ios-https-paste'))
  const beforeDirect = inputs.length
  await mobileBar.locator('.terminal-mobile-keys').getByRole('button', { name: '粘贴', exact: true }).click()
  await expect.poll(() => inputs.slice(beforeDirect).join('')).toBe('ios-https-paste')

  // When clipboard API is unavailable (HTTP or iOS denied), clicking Paste focuses the inline textarea and shows a hint.
  await page.evaluate(() => {
    Object.defineProperty(navigator, 'clipboard', { configurable: true, value: undefined })
  })
  await mobileBar.locator('.terminal-mobile-keys').getByRole('button', { name: '粘贴', exact: true }).click()
  const inlineInput = mobileBar.locator('.terminal-mobile-input')
  await expect(inlineInput).toBeFocused()
  await expect(mobileBar.locator('.terminal-mobile-hint')).toBeVisible()

  // Pasting/filling multi-line text into the inline box and tapping Send preserves bracketed paste.
  terminalSocket.send(Buffer.from('\x1b[?2004h\r\niosbracketready\r\n'))
  await expect.poll(() => page.locator('.machine-terminal:visible .xterm-screen').innerText()).toContain('iosbracketready')
  await inlineInput.fill('echo first\necho second')
  const beforeInline = inputs.length
  await mobileBar.locator('.terminal-mobile-send').click()
  await expect.poll(() => inputs.slice(beforeInline).join('')).toBe('\x1b[200~echo first\recho second\x1b[201~')
  await expect(inlineInput).toHaveValue('')

  // Quick keys send control sequences directly.
  const beforeKey = inputs.length
  await mobileBar.locator('.terminal-mobile-keys').getByRole('button', { name: 'Ctrl+C', exact: true }).click()
  await expect.poll(() => inputs.slice(beforeKey).join('')).toBe('\x03')
})
