import { test, expect, type WebSocket } from '@playwright/test'
import { readFileSync } from 'node:fs'

for (const lang of ['en', 'zh-CN']) {
  test(`Terminal reconnection and page refresh preserve their boundaries (${lang})`, async ({ page }) => {
    const fixture = JSON.parse(readFileSync('.test-fixture/connection.json', 'utf8'))
    await page.request.post('/api/login', { data: { username: 'ssh-admin', password: fixture.admin_password } })
    const selection = lang === 'en' ? 'server:default' : 'default'
    const sockets: WebSocket[] = []
    page.on('websocket', socket => { if (new URL(socket.url()).pathname.endsWith('/terminal')) sockets.push(socket) })
    const errors: string[] = []
    page.on('pageerror', error => errors.push(error.message))
    await page.goto(`/?lang=${lang}&window=1&machine=${encodeURIComponent(fixture.target.id)}&connection=${selection}`)
    await expect(page.locator('.terminal-tab i.online')).toHaveCount(1)
    const terminalRefresh = page.getByRole('button', { name: lang === 'en' ? 'Reconnect current terminal' : '重连当前终端', exact: true })
    const pageRefresh = page.getByRole('button', { name: lang === 'en' ? 'Refresh page' : '刷新页面', exact: true })
    await page.getByRole('button', { name: lang === 'en' ? 'New terminal' : '新建终端', exact: true }).click()
    await expect(page.locator('.terminal-tab i.online')).toHaveCount(2)
    await page.locator('.monaco-editor textarea').first().focus()
    await page.keyboard.press('Control+End')
    await page.keyboard.type('\nrefresh draft marker')
    await expect(page.locator('.editor-status')).toContainText(lang === 'en' ? '1 unsaved files' : '1 个文件未保存')

    // Refresh only the selected session and keep the editor and other session alive.
    await terminalRefresh.focus()
    await page.keyboard.press('Enter')
    await expect.poll(() => sockets.length).toBe(3)
    await expect.poll(() => sockets[1]!.isClosed()).toBe(true)
    expect(sockets[0]!.isClosed()).toBe(false)
    expect(new URL(sockets[2]!.url()).searchParams.get('connection')).toBe(selection)
    await expect(page.locator('.terminal-tab i.online')).toHaveCount(2)
    await expect(page.locator('.view-lines')).toContainText('refresh draft marker')
    await expect(page.locator('.machine-terminal:visible .xterm-helper-textarea')).toBeFocused()

    // Keep both actions reachable with overflowing terminal tabs, long English labels and both themes.
    for (let index = 0; index < 4; index++) {
      await page.getByRole('button', { name: lang === 'en' ? 'New terminal' : '新建终端', exact: true }).click()
    }
    await expect(page.locator('.terminal-tab i.online')).toHaveCount(6)
    for (const theme of ['light', 'dark']) {
      await page.evaluate(value => window.dispatchEvent(new StorageEvent('storage', { key: 'ssh-gateway:theme', newValue: value })), theme)
      for (const width of [1440, 800, 390]) {
        await page.setViewportSize({ width, height: 800 })
        await expect(terminalRefresh).toBeInViewport()
        await expect(pageRefresh).toBeInViewport()
        await pageRefresh.click({ trial: true })
        await terminalRefresh.click({ trial: true })
        const header = (await page.locator('.machine-header').boundingBox())!
        const button = (await pageRefresh.boundingBox())!
        expect(button.y).toBeGreaterThanOrEqual(header.y)
        expect(button.y + button.height).toBeLessThanOrEqual(header.y + header.height)
        await page.screenshot({ path: `test-results/refresh-${lang}-${theme}-${width}.png` })
      }
    }

    // Canceling a full reload keeps unsaved notes and all existing sessions.
    const canceled = page.waitForEvent('dialog')
    const cancelClick = pageRefresh.click()
    const cancelDialog = await canceled
    expect(cancelDialog.type()).toBe('beforeunload')
    await cancelDialog.dismiss()
    await cancelClick
    await expect(page.locator('.view-lines')).toContainText('refresh draft marker')
    await expect(page.locator('.terminal-tab i.online')).toHaveCount(6)
    expect(sockets).toHaveLength(7)

    // Accepting reload retains the target, account and language, and releases old connections.
    const originalURL = page.url()
    page.once('dialog', dialog => dialog.accept())
    await pageRefresh.focus()
    await Promise.all([page.waitForEvent('load'), page.keyboard.press('Enter')])
    await expect(page).toHaveURL(originalURL)
    await expect(page.locator('.terminal-tab i.online')).toHaveCount(1)
    await expect.poll(async () => (await (await page.request.get('/api/targets/summary')).json()).active).toBe(1)
    await expect(terminalRefresh).toBeEnabled()

    await page.locator('.terminal-tab > button:last-child').click()
    await expect(terminalRefresh).toBeDisabled()
    await expect(pageRefresh).toBeEnabled()
    expect(errors).toEqual([])
  })
}

test('Terminal reconnection retries a failed connection', async ({ page }) => {
  const fixture = JSON.parse(readFileSync('.test-fixture/connection.json', 'utf8'))
  await page.request.post('/api/login', { data: { username: 'ssh-admin', password: fixture.admin_password } })
  let attempts = 0
  await page.routeWebSocket(/\/terminal(?:\?|$)/, socket => {
    if (++attempts === 1) {
      socket.send(JSON.stringify({ type: 'error', message: 'Fictional connection failure' }))
      socket.close()
    } else socket.connectToServer()
  })
  await page.goto(`/?lang=en&window=1&machine=${encodeURIComponent(fixture.target.id)}&connection=default`)
  const dialog = page.locator('dialog[open]').filter({ hasText: 'Fictional connection failure' })
  await expect(dialog).toBeVisible()
  await dialog.getByRole('button', { name: 'Got it', exact: true }).click()
  const refresh = page.getByRole('button', { name: 'Reconnect current terminal', exact: true })
  await expect(refresh).toBeEnabled()
  await refresh.click()
  await expect(page.locator('.terminal-tab.active i.online')).toBeVisible()
  expect(attempts).toBe(2)
  await expect(dialog).toHaveCount(0)
})

test('Authorized non-admin users can refresh their terminal and page', async ({ page, request }) => {
  const fixture = JSON.parse(readFileSync('.test-fixture/connection.json', 'utf8'))
  await request.post('/api/login', { data: { username: 'ssh-admin', password: fixture.admin_password } })
  const account = { username: 'refresh-test-reader', password: 'fictional-refresh-password', enabled: true, target_ids: [fixture.target.id], tags: [] }
  const created = await request.post('/api/users', { data: account })
  expect(created.ok()).toBe(true)
  const { id } = await created.json()
  try {
    await page.request.post('/api/login', { data: { username: account.username, password: account.password } })
    await page.goto(`/?lang=en&window=1&machine=${encodeURIComponent(fixture.target.id)}&connection=default`)
    await expect(page.locator('.terminal-tab.active i.online')).toBeVisible()
    await expect(page.getByRole('button', { name: 'Port forwarding', exact: true })).toHaveCount(0)
    const newConnection = page.waitForEvent('websocket')
    await page.getByRole('button', { name: 'Reconnect current terminal', exact: true }).click()
    await newConnection
    await expect(page.locator('.terminal-tab.active i.online')).toBeVisible()
    page.once('dialog', dialog => dialog.accept())
    await Promise.all([
      page.waitForEvent('load'),
      page.getByRole('button', { name: 'Refresh page', exact: true }).click(),
    ])
    await expect(page.locator('.terminal-tab.active i.online')).toBeVisible()
    expect((await page.request.get('/api/users')).status()).toBe(403)
  } finally {
    await request.delete(`/api/users/${id}`, { data: {} })
  }
})
