import { test, expect } from '@playwright/test'
import { readFileSync } from 'node:fs'

test('访问令牌：随时生成、按月续期、复制 AI 提示词、调用 API 与撤销', async ({ page, context, browser }) => {
  const fixture = JSON.parse(readFileSync('.test-fixture/connection.json', 'utf8'))
  await context.grantPermissions(['clipboard-read', 'clipboard-write'])
  await page.goto('/')
  await page.getByLabel('管理员密码').fill(fixture.admin_password)
  await page.getByRole('button', { name: '进入中转台' }).click()
  await expect(page.getByRole('heading', { name: 'SSH 连接', exact: true })).toBeVisible()

  await page.locator('#workspace-sidebar').getByRole('button', { name: '访问令牌', exact: true }).click()
  await expect(page.getByRole('heading', { name: '访问令牌', exact: true })).toBeVisible()

  await page.getByLabel('令牌名称', { exact: true }).fill('AI 漏洞修复')
  const validity = page.getByLabel('有效时长（按月）', { exact: true })
  await expect(validity).toHaveValue('1')
  await page.getByRole('button', { name: '＋ 生成令牌', exact: true }).click()

  const dialog = page.getByRole('dialog', { name: '访问令牌与 AI 提示词', exact: true })
  await expect(dialog).toBeVisible()
  const secretInput = dialog.getByLabel('访问令牌（Bearer Token）', { exact: true })
  await expect(secretInput).toHaveAttribute('type', 'password')
  await dialog.getByRole('button', { name: '显示', exact: true }).click()
  await expect(secretInput).toHaveAttribute('type', 'text')
  const token = await secretInput.inputValue()
  expect(/^sgw_[A-Za-z0-9_-]{32,}$/.test(token), 'Token format').toBe(true)

  const promptArea = dialog.getByLabel('AI 使用提示词（含令牌、API 用法、返回数据与 SSH 中转连接方式）', { exact: true })
  const initialPrompt = await promptArea.inputValue()
  expect(initialPrompt.includes(token), "Expected content in initialPrompt").toBe(true)
  expect(initialPrompt.includes('/api/v1/targets'), "Expected content in initialPrompt").toBe(true)
  expect(initialPrompt.includes('/api/v1/note'), "Expected content in initialPrompt").toBe(true)
  expect(initialPrompt.includes('Authorization: Bearer'), "Expected content in initialPrompt").toBe(true)
  expect(initialPrompt.includes('sshpass'), "Expected content in initialPrompt").toBe(true)

  const apiBaseInput = dialog.getByLabel('API 基础地址', { exact: true })
  const originalBase = await apiBaseInput.inputValue()
  await apiBaseInput.fill('https://gateway.example.test:8443/')
  await expect.poll(async () => (await promptArea.inputValue()).includes('https://gateway.example.test:8443/api/v1/targets')).toBe(true)
  await apiBaseInput.fill(originalBase)

  await dialog.getByRole('button', { name: '复制提示词', exact: true }).click()
  await expect(page.locator('.copy-toast')).toContainText('AI 使用提示词已复制')
  const copiedDialogPrompt = await page.evaluate(() => navigator.clipboard.readText())
  expect(copiedDialogPrompt.includes(token), "Expected content in copiedDialogPrompt").toBe(true)
  expect(copiedDialogPrompt.includes(`${originalBase}/api/v1/targets`), "Expected content in copiedDialogPrompt").toBe(true)
  await dialog.getByRole('button', { name: '关闭', exact: true }).click()
  await expect(dialog).not.toBeVisible()

  const row = page.locator('.token-workspace tbody tr').filter({ hasText: 'AI 漏洞修复' })
  await expect(row).toBeVisible()
  await expect(row).toContainText('有效')
  const expiresBefore = await row.locator('td').nth(2).textContent()

  // Row quick copy copies the prompt directly.
  await row.getByRole('button', { name: '复制提示词', exact: true }).click()
  await expect(page.locator('.copy-toast')).toContainText('AI 使用提示词已复制')
  const copiedRowPrompt = await page.evaluate(() => navigator.clipboard.readText())
  expect(copiedRowPrompt.includes(token), "Expected content in copiedRowPrompt").toBe(true)

  // Verify the actual Bearer token API in an isolated unauthenticated request context.
  const apiContext = await browser.newContext()
  try {
    const headers = { Authorization: `Bearer ${token}` }
    const listResp = await apiContext.request.get('/api/v1/targets', { headers })
    expect(listResp.status()).toBe(200)
    const listText = await listResp.text()
    expect(listText.includes(fixture.target.target_password), "Target list excludes target_password").toBe(false)
    expect(listText.includes('"host_fingerprint"'), "Target list excludes host_fingerprint").toBe(false)
    expect(listText.includes('"ssh_command"'), "Target list excludes ssh_command").toBe(false)
    const listData = JSON.parse(listText)
    expect(listData.total).toBeGreaterThanOrEqual(1)
    const targetItem = listData.items.find((item: { id: string }) => item.id === fixture.target.id)
    expect(targetItem).toBeTruthy()
    expect(targetItem.enabled).toBe(true)
    expect(targetItem.relays[0].username).toBe(fixture.target.relay_user)
    expect(targetItem.relays[0].password === fixture.target.relay_password, "Relay password matches fixture").toBe(true)
    expect(targetItem.relays[0].host).toBeTruthy()
    expect(targetItem.relays[0].port).toBeTruthy()

    // AI reads and writes per-key AI note via /api/v1/note.
    const emptyNote = await apiContext.request.get('/api/v1/note', { headers })
    expect(emptyNote.status()).toBe(200)
    expect((await emptyNote.json()).content).toBe('')

    const aiStatusText = 'CVE-2026-0001: test patched OK'
    const putNote = await apiContext.request.put('/api/v1/note', {
      headers: { ...headers, 'Content-Type': 'application/json' },
      data: { content: aiStatusText },
    })
    expect(putNote.status()).toBe(200)
    expect((await putNote.json()).content).toBe(aiStatusText)
  } finally {
    await apiContext.close()
  }

  // Human inspects and updates the AI note from the Access tokens table.
  await row.getByRole('button', { name: 'AI 笔记', exact: true }).click()
  const noteDialog = page.locator('dialog.token-note-dialog[open]')
  await expect(noteDialog).toBeVisible()
  const noteArea = noteDialog.getByLabel('AI 笔记内容', { exact: true })
  await expect(noteArea).toHaveValue('CVE-2026-0001: test patched OK')
  await noteArea.fill('CVE-2026-0001: test patched OK\n下一步：检查重启状态')
  await noteDialog.getByRole('button', { name: '保存笔记', exact: true }).click()
  await expect(noteDialog.locator('.notice')).toContainText('AI 笔记已保存')
  await noteDialog.getByRole('button', { name: '关闭', exact: true }).click()
  await expect(noteDialog).not.toBeVisible()
  await expect(row).toContainText('有笔记')

  const verifyNoteContext = await browser.newContext()
  try {
    const updatedNoteResp = await verifyNoteContext.request.get('/api/v1/note', {
      headers: { Authorization: `Bearer ${token}` },
    })
    expect(updatedNoteResp.status()).toBe(200)
    expect((await updatedNoteResp.json()).content).toBe('CVE-2026-0001: test patched OK\n下一步：检查重启状态')
  } finally {
    await verifyNoteContext.close()
  }

  // Renew by 1 month and verify expiry advances.
  await row.getByRole('button', { name: '续期 1 个月', exact: true }).click()
  await expect(page.locator('.token-workspace .notice')).toContainText('已续期 1 个月')
  const expiresAfter = await row.locator('td').nth(2).textContent()
  expect(expiresAfter).not.toBe(expiresBefore)

  // English UI & English prompt have no Chinese characters.
  await page.locator('.language-trigger').click()
  await page.locator('.language-menu:popover-open').getByRole('button', { name: 'English', exact: true }).click()
  await expect(page.getByRole('heading', { name: 'Access tokens', exact: true })).toBeVisible()
  await row.getByRole('button', { name: 'View / prompt', exact: true }).click()
  const enDialog = page.getByRole('dialog', { name: 'Access token & AI prompt', exact: true })
  await expect(enDialog).toBeVisible()
  const enPrompt = await enDialog.locator('textarea.token-prompt-text').inputValue()
  expect(enPrompt.includes(token), "Expected content in enPrompt").toBe(true)
  expect(enPrompt.includes('How to call the API'), "Expected content in enPrompt").toBe(true)
  expect(enPrompt.includes('How to connect and record status'), "Expected content in enPrompt").toBe(true)
  expect(enPrompt.includes('/api/v1/note'), "Expected content in enPrompt").toBe(true)
  await enDialog.getByRole('button', { name: 'Close', exact: true }).click()
  await expect(row.getByRole('button', { name: 'AI note', exact: true })).toBeVisible()

  // Dark theme & narrow viewport check.
  await page.locator('.theme-toggle').click()
  await page.setViewportSize({ width: 390, height: 900 })
  for (const control of await page.locator('.token-create-form input, .token-create-form select, .token-create-form button').all()) {
    const box = (await control.boundingBox())!
    expect(box.x).toBeGreaterThanOrEqual(0)
    expect(box.x + box.width).toBeLessThanOrEqual(390)
  }
  await page.setViewportSize({ width: 1440, height: 1000 })

  // Switch back to zh-CN and revoke the token.
  await page.locator('.language-trigger').click()
  await page.locator('.language-menu:popover-open').getByRole('button', { name: '简体中文', exact: true }).click()
  page.once('dialog', d => d.accept())
  await row.getByRole('button', { name: '撤销', exact: true }).click()
  await expect(row).toHaveCount(0)

  const revokedContext = await browser.newContext()
  try {
    const denied = await revokedContext.request.get('/api/v1/targets', { headers: { Authorization: `Bearer ${token}` } })
    expect(denied.status()).toBe(401)
  } finally {
    await revokedContext.close()
  }

  // Non-admin user can generate their own token, scoped strictly to their authorized machines.
  const username = `token-ui-user-${Date.now()}`
  const createdUser = await page.request.post('/api/users', {
    data: { username, password: 'token-ui-user-password', enabled: true, target_ids: [], tags: [] },
  })
  expect(createdUser.ok()).toBe(true)
  const account = await createdUser.json()
  const userContext = await browser.newContext({ permissions: ['clipboard-read', 'clipboard-write'] })
  try {
    const userPage = await userContext.newPage()
    await userPage.goto('/')
    await userPage.getByLabel('用户名', { exact: true }).fill(username)
    await userPage.getByLabel('登录密码').fill('token-ui-user-password')
    await userPage.getByRole('button', { name: '进入中转台' }).click()
    await userPage.locator('#workspace-sidebar').getByRole('button', { name: '访问令牌', exact: true }).click()
    await userPage.getByLabel('令牌名称', { exact: true }).fill('用户令牌')
    await userPage.getByRole('button', { name: '＋ 生成令牌', exact: true }).click()
    const userDialog = userPage.getByRole('dialog', { name: '访问令牌与 AI 提示词', exact: true })
    await userDialog.getByRole('button', { name: '显示', exact: true }).click()
    const userToken = await userDialog.getByLabel('访问令牌（Bearer Token）', { exact: true }).inputValue()
    const userList = await userContext.request.get('/api/v1/targets', { headers: { Authorization: `Bearer ${userToken}` } })
    expect(userList.status()).toBe(200)
    expect((await userList.json()).total).toBe(0)
  } finally {
    await userContext.close()
    await page.request.delete(`/api/users/${account.id}`, { data: {} })
  }
})

test.beforeEach(async ({ page }) => {
  await page.addInitScript(() => {
    if (localStorage.getItem('ssh-gateway:sidebar-collapsed') === null)
      localStorage.setItem('ssh-gateway:sidebar-collapsed', 'false')
  })
})
