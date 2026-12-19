import { test, expect } from '@playwright/test'
import { readFileSync } from 'node:fs'
import http from 'node:http'

function startMockSystemLLM() {
  const server = http.createServer((req, res) => {
    const chunks: Buffer[] = []
    req.on('data', c => chunks.push(c))
    req.on('end', () => {
      const parsed = JSON.parse(Buffer.concat(chunks).toString('utf8') || '{}')
      const messages = Array.isArray(parsed.messages) ? parsed.messages : []
      const last = messages[messages.length - 1] || {}
      res.writeHead(200, { 'Content-Type': 'application/json' })
      if (last.role === 'tool') {
        res.end(
          JSON.stringify({
            choices: [{ message: { role: 'assistant', content: '请确认上方系统配置审批。' } }],
          }),
        )
        return
      }
      const text = String(last.content || '')
      if (text.includes('ADD_SSH_HOST')) {
        res.end(
          JSON.stringify({
            choices: [{
              message: {
                role: 'assistant',
                content: '',
                tool_calls: [{
                  id: 'tc_sys_1',
                  type: 'function',
                  function: {
                    name: 'sys_save_target',
                    arguments: JSON.stringify({
                      name: 'ai-added-host',
                      host: '10.10.10.88',
                      port: 2222,
                      user: 'ops',
                      target_password: 'fictional-ai-pw-99999',
                      tags: ['ai-test'],
                      purpose: '新增测试主机 ai-added-host',
                    }),
                  },
                }],
              },
            }],
          }),
        )
        return
      }
      res.end(
        JSON.stringify({
          choices: [{ message: { role: 'assistant', content: `系统助手收到：${text}` } }],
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

test('Sidebar AI Chat menu lists system & SSH sessions and supports system ops approval', async ({ page }) => {
  const fixture = JSON.parse(readFileSync('.test-fixture/connection.json', 'utf8'))
  const mockLLM = await startMockSystemLLM()
  try {
    await page.goto('/?lang=zh-CN')
    await page.getByLabel('管理员密码', { exact: true }).fill(fixture.admin_password)
    await page.getByRole('button', { name: '进入中转台 →', exact: true }).click()
    await expect(page.getByRole('heading', { name: 'SSH 连接', exact: true })).toBeVisible()

    // Configure mock AI model via API so test focuses on the new AI menu workspace
    const saveRes = await page.request.put('/api/ai/settings', {
      data: {
        engine_mode: 'builtin',
        pi_path: '',
        deny_list: [],
        models: [{
          name: 'Mock System GPT',
          protocol: 'openai-compat',
          model: 'mock-sys',
          api_url: mockLLM.url,
          supports_thinking: false,
          api_key: 'sk-fictional-test-key',
        }],
      },
    })
    expect(saveRes.ok()).toBeTruthy()

    // Open AI Chat from main sidebar menu
    await page.getByRole('button', { name: 'AI助手', exact: true }).click()
    const workspace = page.locator('.ai-workspace-shell')
    await expect(workspace).toBeVisible()
    await expect(workspace).not.toHaveClass(/is-floating/)
    await expect(page.locator('.ai-floating-fab')).toHaveCount(0)

    // Session list is expanded by default on the AI page; create a System Assistant session
    await expect(workspace.locator('.ai-workspace-sidebar')).toBeVisible()
    await workspace.locator('.ai-new-system-btn').click()
    await expect(workspace.locator('.ai-session-card')).toHaveCount(1)
    await expect(workspace.locator('.ai-workspace-head .ai-scope-badge')).toHaveText('系统操作')

    // Verify only top 3 quick prompts are shown directly and the rest collapse into one overflow menu
    const visibleChips = workspace.locator('.ai-quick-prompts > .ai-quick-chip.is-prompt')
    await expect(visibleChips).toHaveCount(3)
    await expect(visibleChips.nth(0)).toHaveText('✦ 主机总览')
    await expect(visibleChips.nth(1)).toHaveText('✦ 端口映射')
    await expect(visibleChips.nth(2)).toHaveText('✦ API Key 总览')

    const moreBtn = workspace.locator('.ai-more-trigger')
    await expect(moreBtn).toBeVisible()
    await moreBtn.click()
    await expect(workspace.locator('.ai-more-menu')).toBeVisible()
    await expect(workspace.locator('.ai-more-menu .ai-more-item').filter({ hasText: '连接终端' })).toBeVisible()
    await workspace.locator('.ai-more-menu .ai-more-item').filter({ hasText: '连接终端' }).click()
    await expect(workspace.locator('textarea')).toHaveValue(/帮我连接主机 .*SSH 终端/)
    await expect(visibleChips.nth(0)).toHaveText('✦ 连接终端')

    await moreBtn.click()
    await workspace.locator('.ai-more-menu .ai-more-item').filter({ hasText: '新增 API Key' }).click()
    await expect(workspace.locator('textarea')).toHaveValue(/帮我新增一个 API Key/)
    // Clicking an overflow prompt increments its usage and promotes it to the front
    await expect(visibleChips.nth(0)).toHaveText('✦ 新增 API Key')

    // Click '新增 SSH' twice so higher usage ranks ahead of '新增 API Key'
    await moreBtn.click()
    await workspace.locator('.ai-more-menu .ai-more-item').filter({ hasText: '新增 SSH' }).click()
    await expect(workspace.locator('textarea')).toHaveValue(/帮我新增一台 SSH 主机/)
    await workspace.getByRole('button', { name: '✦ 新增 SSH' }).click()
    await expect(visibleChips.nth(0)).toHaveText('✦ 新增 SSH')
    await expect(visibleChips.nth(1)).toHaveText('✦ 新增 API Key')

    // Send prompt to add SSH host -> verify approval card appears and password is redacted
    const input = workspace.locator('textarea')
    await input.fill('ADD_SSH_HOST')
    await workspace.getByRole('button', { name: '发送', exact: true }).click()

    const approvalCard = workspace.locator('.ai-approval-card').first()
    await expect(approvalCard).toBeVisible({ timeout: 15000 })
    await expect(approvalCard).toContainText('新增测试主机 ai-added-host')
    await expect(approvalCard).not.toContainText('fictional-ai-pw-99999')

    // Approve -> verify host is actually added in SSH Connections tab
    await approvalCard.getByRole('button', { name: '批准执行' }).click()
    await expect(approvalCard).toContainText('已批准执行', { timeout: 15000 })

    // Create an SSH session for the newly added host and test scope filters
    await page.getByRole('button', { name: 'SSH 连接', exact: true }).click()
    await expect(page.locator('.target-name', { hasText: 'ai-added-host' })).toBeVisible({ timeout: 10000 })

    const optsRes = await page.request.get('/api/targets/options')
    const opts = (await optsRes.json()) as { id: string; name: string }[]
    const added = opts.find(o => o.name === 'ai-added-host')
    expect(added).toBeTruthy()
    const sshSessRes = await page.request.post(`/api/targets/${added!.id}/ai/sessions`, {
      data: { title: 'SSH 巡检会话' },
    })
    expect(sshSessRes.ok()).toBeTruthy()

    await page.getByRole('button', { name: 'AI助手', exact: true }).click()
    await expect(workspace).toBeVisible()
    await expect(workspace).not.toHaveClass(/is-floating/)
    await expect(page.locator('.workspace-footer')).toHaveCount(0)
    // Session list remains open on AI page and only lists system assistant sessions
    await expect(workspace.locator('.ai-workspace-sidebar')).toBeVisible()
    await expect(workspace.locator('.ai-session-card')).toHaveCount(1)
    await expect(workspace.locator('.ai-session-card').first()).not.toContainText('SSH 巡检会话')
  } finally {
    await mockLLM.close()
  }
})

test('Floating AI assistant stays global across tabs, remembers dragged size, and docks on AI page', async ({ page }) => {
  const fixture = JSON.parse(readFileSync('.test-fixture/connection.json', 'utf8'))
  await page.goto('/?lang=zh-CN')
  await page.getByLabel('管理员密码', { exact: true }).fill(fixture.admin_password)
  await page.getByRole('button', { name: '进入中转台 →', exact: true }).click()
  await expect(page.getByRole('heading', { name: 'SSH 连接', exact: true })).toBeVisible()

  // Minimized FAB is visible at bottom-right by default on non-AI pages
  const fab = page.locator('.ai-floating-fab')
  const workspace = page.locator('.ai-workspace-shell')
  await expect(fab).toBeVisible()
  await expect(workspace).toHaveCount(0)

  // Expand into default small floating window
  await fab.click()
  await expect(workspace).toBeVisible()
  await expect(workspace).toHaveClass(/is-floating/)
  await expect(fab).toHaveCount(0)
  // Session list is collapsed by default in floating compact mode
  await expect(workspace.locator('.ai-workspace-sidebar')).toHaveCount(0)

  const initialBox = await workspace.boundingBox()
  expect(initialBox).not.toBeNull()
  expect(initialBox!.width).toBeGreaterThanOrEqual(380)
  expect(initialBox!.width).toBeLessThanOrEqual(460)
  expect(initialBox!.height).toBeGreaterThanOrEqual(520)
  expect(initialBox!.height).toBeLessThanOrEqual(600)

  // Drag top-left resize handle to enlarge the floating window
  const nwHandle = workspace.locator('.ai-resize-handle-nw')
  const handleBox = await nwHandle.boundingBox()
  expect(handleBox).not.toBeNull()
  await page.mouse.move(handleBox!.x + handleBox!.width / 2, handleBox!.y + handleBox!.height / 2)
  await page.mouse.down()
  await page.mouse.move(handleBox!.x - 100, handleBox!.y - 60, { steps: 6 })
  await page.mouse.up()

  const resizedBox = await workspace.boundingBox()
  expect(resizedBox).not.toBeNull()
  expect(resizedBox!.width).toBeGreaterThan(initialBox!.width + 60)
  expect(resizedBox!.height).toBeGreaterThan(initialBox!.height + 30)

  // Create or use a session and type draft text to verify global persistence across menus
  const createBtn = workspace.getByRole('button', { name: '新建系统助手', exact: true })
  const composer = workspace.getByLabel('向 AI 提问')
  await expect(createBtn.or(composer)).toBeVisible()
  if (await createBtn.isVisible()) {
    await createBtn.click()
  }
  await expect(composer).toBeVisible()
  await composer.fill('全局浮窗草稿 floating-persist-check')

  // Switch across multiple sidebar tabs; floating assistant remains open and untouched
  await page.getByRole('button', { name: '端口映射', exact: true }).click()
  await expect(workspace).toBeVisible()
  await expect(workspace).toHaveClass(/is-floating/)
  await expect(composer).toHaveValue('全局浮窗草稿 floating-persist-check')

  await page.getByRole('button', { name: '帐号管理', exact: true }).click()
  await expect(workspace).toBeVisible()
  await expect(workspace).toHaveClass(/is-floating/)
  await expect(composer).toHaveValue('全局浮窗草稿 floating-persist-check')

  // Reloading remembers the dragged floating size
  await page.reload()
  await expect(workspace).toBeVisible()
  await expect(workspace).toHaveClass(/is-floating/)
  const reloadedBox = await workspace.boundingBox()
  expect(reloadedBox).not.toBeNull()
  expect(Math.abs(reloadedBox!.width - resizedBox!.width)).toBeLessThanOrEqual(4)
  expect(Math.abs(reloadedBox!.height - resizedBox!.height)).toBeLessThanOrEqual(4)

  // Navigating to the AI Assistant page disables floating and shows session list by default
  await page.getByRole('button', { name: 'AI助手', exact: true }).click()
  await expect(workspace).toBeVisible()
  await expect(workspace).not.toHaveClass(/is-floating/)
  await expect(workspace.locator('.ai-workspace-sidebar')).toBeVisible()
  await expect(fab).toHaveCount(0)

  // Switch back to SSH Connections and minimize the floating window
  await page.getByRole('button', { name: 'SSH 连接', exact: true }).click()
  await expect(workspace).toBeVisible()
  await expect(workspace).toHaveClass(/is-floating/)
  await workspace.locator('.ai-floating-minimize-btn').click()
  await expect(workspace).toBeHidden()
  await expect(fab).toBeVisible()
})
