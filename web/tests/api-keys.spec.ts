import { test, expect } from '@playwright/test'
import { readFileSync } from 'node:fs'
import http from 'node:http'

function startMockUpstream() {
  let receivedAuth = ''
  const server = http.createServer((req, res) => {
    receivedAuth = String(req.headers.authorization || '')
    res.writeHead(200, { 'Content-Type': 'application/json' })
    res.end(JSON.stringify({ ok: true, balance: '$99.50', echo_auth: receivedAuth }))
  })
  return new Promise<{ url: string; getAuth: () => string; close: () => Promise<void> }>(resolve => {
    server.listen(0, '127.0.0.1', () => {
      const addr = server.address() as { port: number }
      resolve({
        url: `http://127.0.0.1:${addr.port}`,
        getAuth: () => receivedAuth,
        close: () => new Promise<void>(done => server.close(() => done())),
      })
    })
  })
}

function startMockKeyLLM() {
  let step = 0
  const server = http.createServer((req, res) => {
    const chunks: Buffer[] = []
    req.on('data', c => chunks.push(c))
    req.on('end', () => {
      const parsed = JSON.parse(Buffer.concat(chunks).toString('utf8') || '{}')
      const messages = Array.isArray(parsed.messages) ? parsed.messages : []
      const last = messages[messages.length - 1] || {}
      res.writeHead(200, { 'Content-Type': 'application/json' })

      if (last.role === 'tool' && step === 1) {
        step = 2
        res.end(JSON.stringify({
          choices: [{
            message: {
              role: 'assistant',
              content: '',
              tool_calls: [{
                id: 'tc_note_1',
                type: 'function',
                function: {
                  name: 'key_write_note',
                  arguments: JSON.stringify({
                    mode: 'append',
                    content: '\n## AI 巡检状态\n- 余额: $99.50\n- 连通性: 正常\n',
                    purpose: '写入最新余额与连通性',
                  }),
                },
              }],
            },
          }],
        }))
        return
      }
      if (last.role === 'tool' && step === 2) {
        step = 3
        res.end(JSON.stringify({
          choices: [{ message: { role: 'assistant', content: '已完成检测并更新中间的 Markdown 笔记（余额 $99.50）。' } }],
        }))
        return
      }

      const text = String(last.content || '')
      if (text.includes('CHECK_AND_WRITE_NOTE')) {
        step = 1
        res.end(JSON.stringify({
          choices: [{
            message: {
              role: 'assistant',
              content: '',
              tool_calls: [{
                id: 'tc_http_1',
                type: 'function',
                function: {
                  name: 'key_http_request',
                  arguments: JSON.stringify({
                    method: 'GET',
                    url: '/v1/balance',
                    headers: { Authorization: 'Bearer {{key}}' },
                    purpose: '查询余额',
                  }),
                },
              }],
            },
          }],
        }))
        return
      }

      res.end(JSON.stringify({
        choices: [{ message: { role: 'assistant', content: `Key 助手收到：${text}` } }],
      }))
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

test('API Keys three-column workspace: encrypted key CRUD, Markdown note, and reused AI auto-sync', async ({ page }) => {
  const fixture = JSON.parse(readFileSync('.test-fixture/connection.json', 'utf8'))
  const upstream = await startMockUpstream()
  const mockLLM = await startMockKeyLLM()
  const rawSecret = 'sk-fictional-e2e-998877'

  try {
    await page.goto('/?lang=zh-CN')
    await page.getByLabel('管理员密码', { exact: true }).fill(fixture.admin_password)
    await page.getByRole('button', { name: '进入中转台 →', exact: true }).click()
    await expect(page.getByRole('heading', { name: 'SSH 连接', exact: true })).toBeVisible()

    // Configure mock AI model
    const saveRes = await page.request.put('/api/ai/settings', {
      data: {
        engine_mode: 'builtin',
        pi_path: '',
        deny_list: [],
        models: [{
          name: 'Mock Key GPT',
          protocol: 'openai-compat',
          model: 'mock-key',
          api_url: mockLLM.url,
          supports_thinking: false,
          api_key: 'sk-fictional-llm-key',
        }],
      },
    })
    expect(saveRes.ok()).toBeTruthy()

    // Open API Keys from sidebar
    await page.getByRole('button', { name: 'API Keys', exact: true }).click()
    const ws = page.locator('.apikey-workspace')
    await expect(ws).toBeVisible()

    // Create a new encrypted API Key
    await ws.locator('.apikey-add-btn').click()
    const modal = ws.locator('.apikey-modal')
    await expect(modal).toBeVisible()
    await modal.locator('input').nth(0).fill('Demo OpenAI Key')
    await modal.locator('input').nth(1).fill('AI')
    await modal.locator('input').nth(2).fill(upstream.url)
    await modal.locator('input').nth(3).fill(rawSecret)
    await modal.getByRole('button', { name: '保存', exact: true }).click()
    await expect(modal).toHaveCount(0)

    // Left list shows masked key, never plaintext
    await expect(ws.locator('.apikey-list-item')).toHaveCount(1)
    await expect(ws.locator('.apikey-list-item')).toContainText('Demo OpenAI Key')
    await expect(ws.locator('.apikey-list-item')).toContainText('sk-f****8877')

    // Edit note manually in middle column and save
    await ws.getByRole('tab', { name: '编辑', exact: true }).click()
    await ws.locator('.apikey-note-editor').fill('# Demo OpenAI Key\n\n初始备注内容')
    await ws.getByRole('button', { name: '保存笔记', exact: true }).click()
    await expect(ws.locator('.apikey-note-status')).toContainText('笔记已保存')
    await ws.getByRole('tab', { name: '预览', exact: true }).click()
    await expect(ws.locator('.apikey-markdown-preview')).toContainText('初始备注内容')

    // Use right-hand reused AI assistant to query upstream & update Markdown note
    const aiCol = ws.locator('.apikey-ai-col')
    await expect(aiCol).toBeVisible()
    await aiCol.locator('textarea').fill('CHECK_AND_WRITE_NOTE')
    await aiCol.getByRole('button', { name: '发送', exact: true }).click()

    await expect(aiCol).toContainText('已完成检测并更新中间的 Markdown 笔记', { timeout: 15000 })
    // Verify upstream received real injected key from gateway host
    expect(upstream.getAuth()).toBe(`Bearer ${rawSecret}`)
    // Verify middle Markdown note auto-synced with AI's update
    await expect(ws.locator('.apikey-markdown-preview')).toContainText('余额: $99.50')
    // Verify raw secret never leaked to DOM
    const bodyText = await page.locator('body').innerText()
    expect(bodyText).not.toContain(rawSecret)

    // Create a second admin-only key, then assign ONLY the first key to a regular account via 帐号管理
    await page.request.post('/api/keys', {
      data: { name: 'Admin Secret Key', tag: 'Private', key: 'sk-fictional-admin-only-556677' },
    })
    await page.getByRole('button', { name: '帐号管理', exact: true }).click()
    await page.getByRole('button', { name: '添加帐号' }).click()
    const userDialog = page.locator('dialog[open]')
    await userDialog.getByLabel('用户名', { exact: true }).fill('keyuser')
    await userDialog.getByLabel('初始密码').fill('fictional-keyuser-pass-123')
    await userDialog.getByLabel('Demo OpenAI Key').check()
    await userDialog.getByRole('button', { name: '保存帐号', exact: true }).click()
    await expect(userDialog).toHaveCount(0)
    await expect(page.getByRole('row').filter({ hasText: 'keyuser' })).toContainText('Demo OpenAI Key')

    // Log out and log in as keyuser -> sees ONLY Demo OpenAI Key, cannot add/delete keys
    await page.getByRole('button', { name: '退出', exact: true }).click()
    await page.getByLabel('用户名', { exact: true }).fill('keyuser')
    await page.getByLabel('登录密码').fill('fictional-keyuser-pass-123')
    await page.getByRole('button', { name: '进入中转台 →', exact: true }).click()
    await expect(page.getByRole('button', { name: 'API Keys', exact: true })).toBeVisible()
    await page.getByRole('button', { name: 'API Keys', exact: true }).click()
    await expect(ws).toBeVisible()
    await expect(ws.locator('.apikey-list-item')).toHaveCount(1)
    await expect(ws.locator('.apikey-list-item')).toContainText('Demo OpenAI Key')
    await expect(ws.locator('.apikey-list-item')).not.toContainText('Admin Secret Key')
    await expect(ws.locator('.apikey-add-btn')).toHaveCount(0)
  } finally {
    await mockLLM.close()
    await upstream.close()
  }
})
