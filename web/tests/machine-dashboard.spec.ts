import { test, expect } from '@playwright/test'
import { readFileSync } from 'node:fs'
import http from 'node:http'

function startMockMachineDashboardLLM() {
  let step = 0
  let capturedSystemPrompt = ''
  const server = http.createServer((req, res) => {
    const chunks: Buffer[] = []
    req.on('data', c => chunks.push(c))
    req.on('end', () => {
      const parsed = JSON.parse(Buffer.concat(chunks).toString('utf8') || '{}')
      const messages = Array.isArray(parsed.messages) ? parsed.messages : []
      const sysMsg = messages.find((m: { role?: string }) => m.role === 'system')
      if (sysMsg?.content) capturedSystemPrompt = String(sysMsg.content)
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
                id: 'tc_dash_write',
                type: 'function',
                function: {
                  name: 'machine_note_write',
                  arguments: JSON.stringify({
                    mode: 'replace',
                    content: [
                      'Card("prod-ssh-01", [',
                      '  Row([',
                      '    Metric("系统状态", "Ubuntu 24.04", note: "4C8G", tone: "good"),',
                      '    Metric("CPU / 负载", "15%", note: "Load 0.25", tone: "good")',
                      '  ]),',
                      '  Tabs(',
                      '    ["系统概览", "服务与端口 (2)", "路径与安全"],',
                      '    [',
                      '      Stack([KeyValue({"内核架构": "6.8.0-generic (x86_64)", "SSH 策略": "仅密钥登录"})]),',
                      '      Stack([Table(["服务", "监听", "状态"], [["nginx", "0.0.0.0:443", Badge("active", tone: "good")], ["redis", "127.0.0.1:6379", Badge("active", tone: "good")]])]),',
                      '      Stack([KeyValue({"应用目录": "/opt/app", "Nginx 配置": "/etc/nginx/conf.d"})])',
                      '    ]',
                      '  ),',
                      '  Row([',
                      '    Button("复查异常项", Send("RECHECK_DASHBOARD_ALERTS"), variant: "secondary")',
                      '  ])',
                      '])',
                    ].join('\n'),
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
          choices: [{
            message: {
              role: 'assistant',
              content: '已完成系统状态采集并更新上方服务器状态看板。',
            },
          }],
        }))
        return
      }

      const text = String(last.content || '')
      if (text.includes('RECHECK_DASHBOARD_ALERTS')) {
        res.end(JSON.stringify({
          choices: [{
            message: {
              role: 'assistant',
              content: '已收到看板复查请求，当前无新增异常项。',
            },
          }],
        }))
        return
      }

      step = 1
      res.end(JSON.stringify({
        choices: [{
          message: {
            role: 'assistant',
            content: '',
            tool_calls: [{
              id: 'tc_dash_read',
              type: 'function',
              function: {
                name: 'machine_note_read',
                arguments: '{}',
              },
            }],
          },
        }],
      }))
    })
  })

  return new Promise<{ url: string; getSystemPrompt: () => string; close: () => Promise<void> }>(resolve => {
    server.listen(0, '127.0.0.1', () => {
      const addr = server.address() as { port: number }
      resolve({
        url: `http://127.0.0.1:${addr.port}`,
        getSystemPrompt: () => capturedSystemPrompt,
        close: () => new Promise<void>(done => server.close(() => done())),
      })
    })
  })
}

test('SSH 终端状态看板支持空状态一键生成、AI 写入自动热刷新、Tabs 分栏切换与看板按钮反向联动 AI', async ({ page }) => {
  const fixture = JSON.parse(readFileSync('.test-fixture/connection.json', 'utf8'))
  const mockLLM = await startMockMachineDashboardLLM()

  try {
    await page.request.post('/api/login', {
      data: { username: 'ssh-admin', password: fixture.admin_password },
    })

    // Ensure clean empty dashboard on target before test.
    const current = await (await page.request.post(`/api/targets/${fixture.target.id}/notes`, { data: { op: 'read' } })).json()
    await page.request.post(`/api/targets/${fixture.target.id}/notes`, {
      data: { op: 'write', content: '', version: current.version, overwrite: true },
    })

    const settingsRes = await page.request.put('/api/ai/settings', {
      data: {
        pi_path: '/nonexistent/pi-for-machine-dashboard-test',
        models: [{
          name: 'MachineDashMock',
          protocol: 'openai-compat',
          model: 'mock-dash-v1',
          api_url: `${mockLLM.url}/v1`,
          api_key: 'sk-mock-machine-dashboard-key',
        }],
      },
    })
    expect(settingsRes.ok()).toBe(true)

    await page.goto(`/?lang=zh-CN&window=1&machine=${encodeURIComponent(fixture.target.id)}`)
    const machine = page.getByRole('main', { name: '终端机器页面' })
    await expect(machine).toBeVisible()

    // Unified center column defaults to full-height "看板" tab with NO vertical divider and NO terminal auto-opened.
    await expect(machine.locator('.machine-divider')).toHaveCount(0)
    await expect(machine.locator('.terminal-tab')).toHaveCount(0)
    const dashTab = machine.getByRole('tablist', { name: '文件标签' }).getByRole('tab', { name: /看板/ })
    await expect(dashTab).toHaveAttribute('aria-selected', 'true')

    // Empty dashboard stage is visible immediately at full column height and shows one-click AI generation button.
    const stage = machine.locator('.machine-dashboard-stage')
    await expect(stage).toBeVisible()
    const gridBox = (await machine.locator('.machine-grid').boundingBox())!
    const editorBox = (await machine.locator('.file-editor').boundingBox())!
    expect(Math.abs(editorBox.height - gridBox.height)).toBeLessThanOrEqual(4)
    const generateBtn = stage.getByRole('button', { name: /巡检并生成状态看板/ })
    await expect(generateBtn).toBeVisible()

    // Clicking generate triggers the right AI assistant, writes GenUI DSL, and auto-refreshes the dashboard!
    await generateBtn.click()
    await expect(stage.locator('.genui-card')).toContainText('prod-ssh-01')
    await expect(machine.locator('.file-message')).toContainText('AI 已同步更新状态看板')

    // Verify standalone dashboard specification and explicit-request-only guard were injected in system prompt.
    expect(mockLLM.getSystemPrompt()).toContain('[Machine State Dashboard Specification')
    expect(mockLLM.getSystemPrompt()).toContain('STRICT TRIGGER RULE: ONLY call machine_note_write when the user explicitly asks')

    // Verify WebSSH dashboard has a distinct tinted background from AI chat and inner GenUI styles blend seamlessly in both light & dark themes.
    const aiStream = machine.locator('.machine-ai-panel .ai-chat-stream')
    await expect(aiStream).toBeVisible()
    const lightDashBg = await stage.evaluate(el => getComputedStyle(el).backgroundColor)
    const lightAiBg = await aiStream.evaluate(el => getComputedStyle(el).backgroundColor)
    expect(lightDashBg).not.toBe(lightAiBg)
    expect(await stage.locator('.genui-block').evaluate(el => getComputedStyle(el).backgroundColor)).toBe('rgba(0, 0, 0, 0)')
    expect(await stage.locator('.genui-metric').first().evaluate(el => getComputedStyle(el).backgroundColor)).toBe('rgba(0, 0, 0, 0)')

    await machine.evaluate(el => { el.setAttribute('data-theme', 'dark') })
    const darkDashBg = await stage.evaluate(el => getComputedStyle(el).backgroundColor)
    const darkAiBg = await aiStream.evaluate(el => getComputedStyle(el).backgroundColor)
    expect(darkDashBg).not.toBe(darkAiBg)
    expect(darkDashBg).not.toBe(lightDashBg)
    expect(await stage.locator('.genui-block').evaluate(el => getComputedStyle(el).backgroundColor)).toBe('rgba(0, 0, 0, 0)')
    await machine.evaluate(el => { el.setAttribute('data-theme', 'light') })

    // Switch Tabs in the rendered machine state dashboard.
    await expect(stage.locator('.genui-block')).toContainText('6.8.0-generic')
    await stage.getByRole('tab', { name: '服务与端口 (2)', exact: true }).click()
    await expect(stage.locator('.genui-block')).toContainText('0.0.0.0:443')
    await expect(stage.locator('.genui-block')).toContainText('127.0.0.1:6379')
    await stage.getByRole('tab', { name: '路径与安全', exact: true }).click()
    await expect(stage.locator('.genui-block')).toContainText('/opt/app')

    // Clicking an action button inside the dashboard sends the prompt back to the right AI assistant.
    await stage.getByRole('button', { name: '复查异常项', exact: true }).click()
    await expect(machine.locator('.machine-ai-panel')).toContainText('已收到看板复查请求，当前无新增异常项。')
  } finally {
    await mockLLM.close()
  }
})
