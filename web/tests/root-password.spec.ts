import { test, expect } from '@playwright/test'
import { readFileSync } from 'node:fs'

test('Root password configuration and confirmed one-click terminal input', async ({ page }) => {
  const fixture = JSON.parse(readFileSync('.test-fixture/connection.json', 'utf8'))
  await page.request.post('/api/login', { data: { username: 'ssh-admin', password: fixture.admin_password } })

  const sentFrames: string[] = []
  page.on('websocket', socket => {
    if (!new URL(socket.url()).pathname.endsWith('/terminal')) return
    socket.on('framesent', frame => {
      if (typeof frame.payload === 'string') sentFrames.push(frame.payload)
    })
  })

  // 1. Default mode (same_as_login): confirm dialog required before sending.
  await page.goto(`/?lang=zh-CN&window=1&machine=${encodeURIComponent(fixture.target.id)}&connection=server:default`)
  await expect(page.locator('.terminal-tab i.online')).toHaveCount(1)

  const rootButton = page.getByRole('button', { name: 'root 密码', exact: true })
  await expect(rootButton).toBeEnabled()
  await rootButton.click()

  const confirmDialog = page.locator('dialog[open]').filter({ hasText: '确认输入 root 密码' })
  await expect(confirmDialog).toBeVisible()
  await expect(confirmDialog).toContainText('与登录密码一致')

  // Cancel should not send inject_root_password.
  await confirmDialog.getByRole('button', { name: '取消', exact: true }).click()
  await expect(confirmDialog).toBeHidden()
  expect(sentFrames.some(frame => frame.includes('inject_root_password'))).toBe(false)

  // Confirm should send inject_root_password and terminal receives the login password.
  await rootButton.click()
  await expect(confirmDialog).toBeVisible()
  await confirmDialog.getByRole('button', { name: '确认输入', exact: true }).click()
  await expect(confirmDialog).toBeHidden()
  await expect.poll(() => sentFrames.some(frame => frame.includes('inject_root_password'))).toBe(true)
  await expect(page.locator('.xterm-rows')).toContainText(fixture.target.target_password)

  // 2. Configure a custom root password in the target editor.
  const customRootPassword = 'fictional-root-pass-2026'
  await page.goto('/?lang=zh-CN')
  const openEditor = async () => {
    await page.getByRole('row').filter({ hasText: fixture.target.name }).getByRole('button', { name: '编辑', exact: true }).click()
  }
  await openEditor()
  const editor = page.locator('dialog.target-editor[open]')
  await expect(editor).toBeVisible()
  await editor.getByLabel('与左侧密码一致').uncheck()
  await editor.getByLabel('独立 root 密码').fill(customRootPassword)
  await editor.getByRole('button', { name: '保存连接', exact: true }).click()
  await expect(editor).toBeHidden()

  // Verify API response exposes metadata only, never plaintext.
  const listRes = await page.request.get('/api/targets')
  const listText = await listRes.text()
  expect(listText).not.toContain(customRootPassword)
  const payload = JSON.parse(listText)
  const items = Array.isArray(payload) ? payload : payload.items
  const updated = items.find((item: { id: string }) => item.id === fixture.target.id)
  expect(updated.root_password_mode).toBe('custom')
  expect(updated.has_root_password).toBe(true)

  // 3. Re-open terminal and confirm sending the custom root password.
  sentFrames.length = 0
  await page.goto(`/?lang=zh-CN&window=1&machine=${encodeURIComponent(fixture.target.id)}&connection=server:default`)
  await expect(page.locator('.terminal-tab i.online')).toHaveCount(1)
  await page.setViewportSize({ width: 390, height: 800 })
  await expect(rootButton).toBeInViewport()
  await expect(page.getByRole('button', { name: '重连当前终端', exact: true })).toBeInViewport()
  await page.setViewportSize({ width: 1280, height: 800 })
  await rootButton.click()
  await expect(confirmDialog).toBeVisible()
  await expect(confirmDialog).toContainText('已配置的独立 root 密码')
  await confirmDialog.getByRole('button', { name: '确认输入', exact: true }).click()
  await expect(page.locator('.xterm-rows')).toContainText(customRootPassword)

  // 4. Restore default mode to keep fixture clean.
  await page.goto('/?lang=zh-CN')
  await openEditor()
  await expect(editor).toBeVisible()
  await editor.getByLabel('与左侧密码一致').check()
  await editor.getByRole('button', { name: '保存连接', exact: true }).click()
  await expect(editor).toBeHidden()
})
