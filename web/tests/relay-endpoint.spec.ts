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
    const listenHint = dialog.getByText(`当前服务监听 SSH 端口为 ${sshPort}。`, { exact: true })
    await expect(listenHint).toBeVisible()
    await expect(dialog).toContainText('用于通过中转服务连接目标服务器')
    await expect(dialog).not.toContainText('复制给 AI')
    await dialog.getByLabel('中转访问域名/IP').fill('ssh.example.com')
    await dialog.getByLabel('中转访问端口').fill('443')
    await dialog.getByRole('button', { name: '保存', exact: true }).click()
    await expect(dialog.getByRole('status')).toContainText('已保存')
    await expect(listenHint).toBeVisible()
    await page.reload()
    const sidebarEntry = page.getByRole('button', { name: '中转访问设置', exact: true })
    await sidebarEntry.click()
    await expect(dialog.getByLabel('中转访问域名/IP')).toHaveValue('ssh.example.com')
    await expect(dialog.getByLabel('中转访问端口')).toHaveValue('443')
    await expect(listenHint).toBeVisible()
    await page.screenshot({ path: testInfo.outputPath('relay-settings-light.png') })
    await dialog.getByRole('button', { name: '关闭', exact: true }).click()
    await page.getByRole('button', { name: '切换黑色主题', exact: true }).click()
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
    await expect(listenHint).toBeVisible()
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
    await expect(row.locator('.relay-channel-cell')).toContainText(`10.20.30.40:${sshPort}`)
    await expect(row.locator('.relay-channel-cell')).toContainText('ssh.example.com:443')
    await page.reload()
    await expect(row.locator('.relay-channel-cell')).toContainText(`10.20.30.40:${sshPort}`)
    await expect(row.locator('.relay-channel-cell')).toContainText('ssh.example.com:443')
    await page.getByRole('button', { name: '中转访问设置', exact: true }).click()
    await expect(settings.getByLabel('本机 / 内网地址', { exact: true })).toHaveValue('10.20.30.40')
    await settings.getByRole('button', { name: '关闭', exact: true }).click()
    await page.evaluate(() => navigator.clipboard.writeText('entry-selection-pending'))
    for (const entry of ['local', 'external']) {
      await row.getByRole('button', { name: '复制连接信息', exact: true }).click()
      await expect(details.getByLabel('访问入口')).toHaveValue('local')
      await details.getByLabel('访问入口').selectOption(entry)
      const destination = entry === 'local' ? '10.20.30.40' : 'ssh.example.com'
      const port = entry === 'local' ? sshPort : '443'
      await expect(details.getByLabel('SSH 命令')).toHaveValue(`ssh -p ${port} ${fixture.target.relay_user}@${destination}`)
      if (entry === 'local') expect(await page.evaluate(() => navigator.clipboard.readText())).toBe('entry-selection-pending')
      await details.getByRole('button', { name: '复制连接信息', exact: true }).click()
      await expect(details).not.toBeVisible()
      expect((await page.evaluate(() => navigator.clipboard.readText())).split('\n')[1]).toBe(`连接：ssh -p ${port} ${fixture.target.relay_user}@${destination}`)
    }
    // Both languages, both themes, and narrow screens keep the entry and copy action usable.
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
        const entryLabel = language === 'en' ? 'Access entry' : '访问入口'
        await row.getByRole('button', { name: copyLabel, exact: true }).focus()
        await page.keyboard.press('Enter')
        const dialog = page.locator('.relay-access-dialog')
        await expect(dialog.getByLabel(entryLabel)).toBeEnabled()
        await dialog.getByLabel(entryLabel).focus()
        await page.keyboard.press('ArrowDown')
        await page.keyboard.press('Enter')
        await expect(dialog.getByLabel(entryLabel)).toHaveValue('external')
        for (const width of [390, 320]) {
          await page.setViewportSize({ width, height: 844 })
          await expect(dialog.getByLabel(entryLabel)).toBeInViewport()
          await expect(dialog.getByRole('button', { name: copyLabel, exact: true })).toBeInViewport()
          const box = (await dialog.boundingBox())!
          expect(box.x).toBeGreaterThanOrEqual(0)
          expect(box.x + box.width).toBeLessThanOrEqual(width)
          if (language === 'en') {
            await expect(dialog.getByLabel(entryLabel)).toHaveText('Local / LANExternal')
            await expect(dialog.locator('.hint').first()).not.toContainText(/[\u4e00-\u9fff]/)
          }
          await page.screenshot({ path: testInfo.outputPath(`relay-entry-${language}-${theme}-${width}.png`) })
        }
        await page.keyboard.press('Escape')
      }
    }
    await page.goto('/?lang=zh-CN')
    await page.setViewportSize({ width: 1440, height: 1000 })
    await row.getByRole('button', { name: '复制连接信息', exact: true }).click()
    await details.getByLabel('访问入口').selectOption('external')
    await page.evaluate(() => navigator.clipboard.writeText('entry-removed-pending'))
    const cleared = await page.request.put('/api/relay-endpoint', { data: { host: '', port: 0 } })
    expect(cleared.ok()).toBe(true)
    await details.getByRole('button', { name: '复制连接信息', exact: true }).click()
    await expect(details.getByRole('alert')).toContainText('所选入口未配置或已被移除')
    await expect(details.getByRole('button', { name: '复制连接信息', exact: true })).toBeDisabled()
    expect(await page.evaluate(() => navigator.clipboard.readText())).toBe('entry-removed-pending')
    await details.getByLabel('访问入口').selectOption('local')
    await expect(details.getByRole('button', { name: '复制连接信息', exact: true })).toBeEnabled()
    await page.goto('/?lang=zh-CN')
    await page.setViewportSize({ width: 1440, height: 1000 })
    await row.getByRole('button', { name: '复制连接信息', exact: true }).click()
    await expect(details.getByLabel('访问入口').locator('option')).toHaveCount(2)
    await expect(details.getByLabel('访问入口').locator('option[value=external]')).toBeDisabled()
    await expect(details.getByLabel('SSH 命令')).toHaveValue(`ssh -p ${sshPort} ${fixture.target.relay_user}@127.0.0.1`)
  } finally {
    await page.request.put('/api/relay-endpoint', { data: original })
  }
})
