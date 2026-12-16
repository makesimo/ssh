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

    // Session list is collapsed by default; expand it and create a System Assistant session
    await expect(workspace.locator('.ai-workspace-sidebar')).toHaveCount(0)
    await workspace.locator('.ai-toggle-list-btn').click()
    await expect(workspace.locator('.ai-workspace-sidebar')).toBeVisible()
    await workspace.locator('.ai-new-system-btn').click()
    await expect(workspace.locator('.ai-session-card')).toHaveCount(1)
    await expect(workspace.locator('.ai-workspace-head .ai-scope-badge')).toHaveText('系统操作')

    // Verify system quick prompts appear and template chip fills input without auto-sending
    await expect(workspace.getByRole('button', { name: '✦ 主机总览' })).toBeVisible()
    await workspace.getByRole('button', { name: '✦ 新增 SSH' }).click()
    await expect(workspace.locator('textarea')).toHaveValue(/帮我新增一台 SSH 主机/)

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
    await expect(page.locator('.workspace-footer')).toHaveCount(0)
    // Open session list to verify only system assistant sessions are listed
    await workspace.locator('.ai-toggle-list-btn').click()
    await expect(workspace.locator('.ai-session-card')).toHaveCount(1)
    await expect(workspace.locator('.ai-session-card').first()).not.toContainText('SSH 巡检会话')
  } finally {
    await mockLLM.close()
  }
})
