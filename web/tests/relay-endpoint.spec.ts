import { test, expect } from '@playwright/test'
import { readFileSync } from 'node:fs'

test('全局中转地址入口、监听端口提示、保存及恢复自动识别', async ({ page }, testInfo) => {
  const fixture = JSON.parse(readFileSync('.test-fixture/connection.json', 'utf8'))
  await page.goto('/')
  await page.getByLabel('管理员密码').fill(fixture.admin_password)
  await page.getByRole('button', { name: '进入中转台' }).click()
  await expect(page.getByRole('heading', { name: 'SSH 连接', exact: true })).toBeVisible()
  const original = await (await page.request.get('/api/relay-endpoint')).json()
  try {
    await page.getByRole('button', { name: '中转访问设置', exact: true }).click()
    const dialog = page.getByRole('dialog', { name: '中转访问设置', exact: true })
    await expect(dialog.getByRole('button', { name: '保存', exact: true })).toBeEnabled()
    const { ssh_port: sshPort } = await (await page.request.get('/api/me')).json()
    const listenHint = dialog.getByLabel('监听端口', { exact: true })
    await expect(listenHint).toHaveValue(String(sshPort))
    await expect(dialog).toContainText(`ssh -p ${sshPort} <relay>@127.0.0.1`)
    await expect(dialog).toContainText('用于通过中转服务连接目标服务器')
    await expect(dialog).not.toContainText('复制给 AI')
    await dialog.getByLabel('中转访问域名/IP').fill('ssh.example.com')
    await dialog.getByLabel('中转访问端口').fill('443')
    await expect(dialog).toContainText('ssh -p 443 <relay>@ssh.example.com')
    await page.screenshot({ path: 'test-results/relay-endpoint-dialog.png' })
    await dialog.getByRole('button', { name: '保存', exact: true }).click()
    await expect(dialog.getByRole('status')).toContainText('已保存')
    await expect(dialog.getByLabel('监听端口', { exact: true })).toHaveValue(String(sshPort))
    await page.reload()
    const sidebarEntry = page.getByRole('button', { name: '中转访问设置', exact: true })
    await sidebarEntry.click()
    await expect(dialog.getByLabel('中转访问域名/IP')).toHaveValue('ssh.example.com')
    await expect(dialog.getByLabel('中转访问端口')).toHaveValue('443')
    await expect(dialog.getByLabel('监听端口', { exact: true })).toHaveValue(String(sshPort))
    await page.screenshot({ path: testInfo.outputPath('relay-settings-light.png') })
    await dialog.getByRole('button', { name: '关闭', exact: true }).click()
    await page.getByRole('button', { name: '切换深色主题', exact: true }).click()
    for (const key of ['Enter', 'Space']) {
      await sidebarEntry.focus()
      await expect(sidebarEntry).toBeFocused()
      await sidebarEntry.press(key)
      await expect(listenHint).toBeVisible()
      await expect(dialog.getByRole('button', { name: '保存', exact: true })).toBeEnabled()
      await dialog.getByRole('button', { name: '关闭', exact: true }).click()
    }
    await sidebarEntry.hover()
    await page.screenshot({ path: testInfo.outputPath('relay-entry-dark.png') })
    await sidebarEntry.click()
    await expect(listenHint).toBeVisible()
    await page.screenshot({ path: testInfo.outputPath('relay-settings-dark.png') })
    await dialog.getByRole('button', { name: '关闭', exact: true }).click()
    await sidebarEntry.click()
    await page.setViewportSize({ width: 390, height: 844 })
    await expect(sidebarEntry).toBeHidden()
    await expect(listenHint).toBeInViewport()
    await expect(dialog.getByRole('button', { name: '保存', exact: true })).toBeInViewport()
    await page.screenshot({ path: testInfo.outputPath('relay-settings-mobile.png') })
    await dialog.getByLabel('中转访问域名/IP').fill('')
    await dialog.getByLabel('中转访问端口').fill('')
    await dialog.getByRole('button', { name: '保存', exact: true }).click()
    await expect(dialog.getByRole('status')).toContainText('已保存')
    await expect(dialog.getByLabel('监听端口', { exact: true })).toHaveValue(String(sshPort))
  } finally {
    await page.request.put('/api/relay-endpoint', { data: original })
  }
})

test('普通用户的监听端口仅显示文本', async ({ page }) => {
  const fixture = JSON.parse(readFileSync('.test-fixture/connection.json', 'utf8'))
  await page.route('**/api/me', async route => {
    const response = await route.fetch()
    if (response.ok()) {
      const me = await response.json()
      await route.fulfill({ response, json: { ...me, id: 'readonly-user', username: '普通用户', is_admin: false } })
    } else {
      await route.fulfill({ response })
    }
  })
  await page.goto('/')
  await page.getByLabel('管理员密码').fill(fixture.admin_password)
  await page.getByRole('button', { name: '进入中转台' }).click()
  await expect(page.locator('.sidebar-bottom').getByText(/^SSH 监听端口 \d+$/)).toBeVisible()
  await expect(page.getByRole('button', { name: /^SSH 监听端口/ })).toHaveCount(0)
  await expect(page.getByRole('button', { name: '中转访问设置', exact: true })).toHaveCount(0)
  await expect(page.getByRole('dialog', { name: '中转访问设置', includeHidden: true })).toHaveCount(0)
})

// Keep navigation visible for these workflows; default collapse is covered by compact-ui.spec.ts.
test.beforeEach(async ({ page }) => {
  await page.addInitScript(() => {
    if (localStorage.getItem('ssh-gateway:sidebar-collapsed') === null)
      localStorage.setItem('ssh-gateway:sidebar-collapsed', 'false')
  })
})

test('本机与内网共用入口，复制前选择入口并使用各自地址和端口', async ({ page, context }, testInfo) => {
  const fixture = JSON.parse(readFileSync('.test-fixture/connection.json', 'utf8'))
  await context.grantPermissions(['clipboard-read', 'clipboard-write'])
  await page.goto('/')
  await page.getByLabel('管理员密码').fill(fixture.admin_password)
  await page.getByRole('button', { name: '进入中转台' }).click()
  await expect(page.getByRole('heading', { name: 'SSH 连接', exact: true })).toBeVisible()
  const original = await (await page.request.get('/api/relay-endpoint')).json()
  const { ssh_port: sshPort } = await (await page.request.get('/api/me')).json()
  const row = page.getByRole('row').filter({ hasText: fixture.target.name })
  const details = page.getByRole('dialog', { name: '中转连接参数', exact: true })
  try {
    await page.getByRole('button', { name: '中转访问设置', exact: true }).click()
    const settings = page.getByRole('dialog', { name: '中转访问设置', exact: true })
    await settings.getByLabel('本机 / 内网地址', { exact: true }).fill('10.20.30.40')
    await settings.getByLabel('中转访问域名/IP').fill('ssh.example.com')
    await settings.getByLabel('中转访问端口').fill('443')
    await settings.getByRole('button', { name: '保存', exact: true }).click()
    await expect(settings.getByRole('status')).toContainText('已保存')
    await settings.getByRole('button', { name: '关闭', exact: true }).click()
    const channel = row.locator('.connection-channel-select')
    await expect(channel.locator('option[value=local]')).toHaveAttribute('title', `10.20.30.40:${sshPort}`)
    await expect(channel.locator('option[value=external]')).toHaveAttribute('title', 'ssh.example.com:443')
    await page.reload()
    await expect(channel.locator('option[value=local]')).toHaveAttribute('title', `10.20.30.40:${sshPort}`)
    await expect(channel.locator('option[value=external]')).toHaveAttribute('title', 'ssh.example.com:443')
    await page.getByRole('button', { name: '中转访问设置', exact: true }).click()
    await expect(settings.getByLabel('本机 / 内网地址', { exact: true })).toHaveValue('10.20.30.40')
    await settings.getByRole('button', { name: '关闭', exact: true }).click()
    await page.evaluate(() => navigator.clipboard.writeText('entry-selection-pending'))
    const commandLine = () => page.evaluate(async () => (await navigator.clipboard.readText()).split('\n')[1] || '')
    for (const entry of ['local', 'external']) {
      await channel.selectOption(entry)
      await row.getByRole('button', { name: '复制连接信息', exact: true }).click()
      await expect(details).not.toBeVisible()
      const destination = entry === 'local' ? '10.20.30.40' : 'ssh.example.com'
      const port = entry === 'local' ? sshPort : '443'
      await expect.poll(commandLine).toBe(`连接参数：ssh -p ${port} ${fixture.target.relay_user}@${destination}`)
    }
    const credentials = '**/api/targets/*/relays/*/credentials'
    let releaseFirst = () => {}
    const holdFirst = new Promise<void>(resolve => { releaseFirst = resolve })
    await page.route(credentials, async route => {
      const response = await route.fetch()
      await holdFirst
      await route.fulfill({ response })
    }, { times: 1 })
    try {
      await page.evaluate(() => navigator.clipboard.writeText('copy-pending'))
      await channel.selectOption('local')
      const first = page.waitForRequest(credentials)
      await row.getByRole('button', { name: '复制连接信息', exact: true }).click()
      const request = await first
      await channel.selectOption('external')
      await row.getByRole('button', { name: '复制连接信息', exact: true }).click()
      await expect.poll(commandLine).toBe(`连接参数：ssh -p 443 ${fixture.target.relay_user}@ssh.example.com`)
      releaseFirst()
      await (await request.response())?.finished()
      await page.evaluate(() => new Promise<void>(resolve => requestAnimationFrame(() => requestAnimationFrame(() => resolve()))))
      await expect(details).not.toBeVisible()
      await expect.poll(commandLine).toBe(`连接参数：ssh -p 443 ${fixture.target.relay_user}@ssh.example.com`)
    } finally { releaseFirst() }
    // Both languages, both themes, and narrow screens keep the channel selector and direct copy usable.
    for (const language of ['zh-CN', 'en']) {
      for (const theme of ['light', 'dark']) {
        await page.setViewportSize({ width: 1440, height: 1000 })
        await page.evaluate(({ language, theme }) => {
          localStorage.setItem('ssh-gateway:locale', language)
          localStorage.setItem('ssh-gateway:theme', theme)
        }, { language, theme })
        await page.goto('/?lang=' + language)
        await expect(page.locator('html')).toHaveAttribute('data-theme', theme)
        const copyLabel = language === 'en' ? 'Copy connection info' : '复制连接信息'
        await expect(channel).toBeEnabled()
        await channel.selectOption('external')
        await expect(channel).toHaveValue('external')
        if (language === 'en') {
          await expect(channel.locator('option[value=local]')).toHaveText('LAN')
          await expect(channel.locator('option[value=local]')).toHaveAttribute('title', '10.20.30.40:' + sshPort)
          await expect(channel.locator('option[value=external]')).toHaveText('Ext')
          await expect(channel.locator('option[value=external]')).toHaveAttribute('title', 'ssh.example.com:443')
        }
        await row.getByRole('button', { name: copyLabel, exact: true }).click()
        await expect(page.locator('.copy-toast')).toBeVisible()
        await expect(details).not.toBeVisible()
        await page.screenshot({ path: testInfo.outputPath(`relay-entry-${language}-${theme}.png`) })
        for (const width of [390, 320]) {
          await page.setViewportSize({ width, height: 844 })
          await channel.scrollIntoViewIfNeeded()
          await channel.focus()
          await expect(channel).toBeFocused()
          await expect(channel).toBeInViewport()
          expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
        }
      }
    }
    await page.goto('/?lang=zh-CN')
    await page.setViewportSize({ width: 1440, height: 1000 })
    await channel.selectOption('external')
    await page.evaluate(() => navigator.clipboard.writeText('entry-removed-pending'))
    const cleared = await page.request.put('/api/relay-endpoint', { data: { host: '', port: 0 } })
    expect(cleared.ok()).toBe(true)
    await row.getByRole('button', { name: '复制连接信息', exact: true }).click()
    await expect(details.getByRole('alert')).toContainText('所选入口未配置或已被移除')
    await expect(details.getByRole('button', { name: '复制连接信息', exact: true })).toBeDisabled()
    expect(await page.evaluate(async () => (await navigator.clipboard.readText()) === 'entry-removed-pending')).toBe(true)
    await details.getByLabel('访问入口').selectOption('local')
    await expect(details.getByRole('button', { name: '复制连接信息', exact: true })).toBeEnabled()
    await page.goto('/?lang=zh-CN')
    await page.setViewportSize({ width: 1440, height: 1000 })
    await expect(channel).toHaveValue('local')
    await expect(row.getByRole('button', { name: '外网需配置中转访问', exact: true })).toHaveCount(0)
    await expect(row.locator('.relay-config-hint')).toHaveCount(0)
    await channel.selectOption('external')
    await expect(channel).toHaveValue('local')
    await expect(page.locator('.copy-toast.toast-warn')).toContainText('外网需配置中转访问')
    await row.getByRole('button', { name: '复制连接信息', exact: true }).click()
    await expect.poll(commandLine).toBe(`连接参数：ssh -p ${sshPort} ${fixture.target.relay_user}@127.0.0.1`)
    await expect(details).not.toBeVisible()
  } finally {
    await page.request.put('/api/relay-endpoint', { data: original })
  }
})
