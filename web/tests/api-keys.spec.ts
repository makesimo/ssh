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
                    mode: 'replace',
                    content: 'Card("AI 状态看板", [\n  Row([\n    Metric("当前余额", "$99.50", tone: "good"),\n    Metric("连通性", "正常", tone: "good")\n  ]),\n  Tabs(\n    ["概览", "资源 (2)"],\n    [\n      Stack([KeyValue({"出口状态": "本机 IP 已放行"})]),\n      Stack([Table(["名称", "状态"], [["node-a", Badge("运行中", tone: "good")], ["node-b", Badge("运行中", tone: "good")]])])\n    ]\n  )\n])\n',
                    purpose: '更新状态看板余额、连通性与资源分栏',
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
          choices: [{ message: { role: 'assistant', content: '已完成检测并更新中间的状态看板（余额 $99.50）。' } }],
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

test('API Keys two-column workspace: key selector, tinted dashboard, encrypted CRUD, and reused AI auto-sync', async ({ page }) => {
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
    await expect(page.locator('.ai-floating-fab')).toBeVisible()
    await page.getByRole('button', { name: 'API Keys', exact: true }).click()
    const ws = page.locator('.apikey-workspace')
    await expect(ws).toBeVisible()
    // Floating AI button and floating window must not appear on the API Keys page
    await expect(page.locator('.ai-floating-fab')).toHaveCount(0)
    await expect(page.locator('.ai-workspace-shell.is-floating')).toHaveCount(0)

    // Two-column layout: left list column removed; dashboard and AI have distinct backgrounds in light & dark themes
    await expect(ws.locator('.apikey-list-col')).toHaveCount(0)
    const noteCol = ws.locator('.apikey-note-col')
    const aiCol = ws.locator('.apikey-ai-col')
    await expect(noteCol).toBeVisible()
    await expect(aiCol).toBeVisible()
    const lightDashBg = await noteCol.evaluate(el => getComputedStyle(el).backgroundColor)
    const lightAiBg = await aiCol.evaluate(el => getComputedStyle(el).backgroundColor)
    expect(lightDashBg).not.toBe(lightAiBg)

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

    // Selector trigger & dropdown show selected key and masked fingerprint, never plaintext
    const selectorTrigger = ws.locator('.apikey-selector-trigger')
    await expect(selectorTrigger).toContainText('Demo OpenAI Key')
    await expect(ws.locator('.apikey-meta-bar')).toContainText('sk-f****8877')
    await selectorTrigger.click()
    const selectorPanel = ws.locator('.apikey-selector-panel')
    await expect(selectorPanel).toBeVisible()
    await expect(selectorPanel.locator('.apikey-list-item')).toHaveCount(1)
    await expect(selectorPanel.locator('.apikey-list-item')).toContainText('Demo OpenAI Key')
    await expect(selectorPanel.locator('.apikey-list-item')).toContainText('sk-f****8877')
    await page.keyboard.press('Escape')
    await expect(selectorPanel).toHaveCount(0)

    // Verify dark theme also distinguishes dashboard background from AI column
    await page.evaluate(() => { document.documentElement.dataset.theme = 'dark' })
    const darkDashBg = await noteCol.evaluate(el => getComputedStyle(el).backgroundColor)
    const darkAiBg = await aiCol.evaluate(el => getComputedStyle(el).backgroundColor)
    expect(darkDashBg).not.toBe(darkAiBg)
    expect(darkDashBg).not.toBe(lightDashBg)
    await page.evaluate(() => { document.documentElement.dataset.theme = 'light' })

    // Switch AI mode to full and verify top bar (banner + quick prompts) stays on a single row
    await aiCol.locator('select[aria-label="执行权限模式"]').selectOption('full')
    const fullBanner = aiCol.locator('.ai-composer-top > .ai-pill.danger')
    await expect(fullBanner).toBeVisible()
    const bannerBox = await fullBanner.boundingBox()
    const chips = aiCol.locator('.ai-quick-prompts .ai-quick-chip')
    await expect(chips).toHaveCount(3)
    for (let i = 0; i < 3; i++) {
      const chipBox = await chips.nth(i).boundingBox()
      expect(bannerBox).toBeTruthy()
      expect(chipBox).toBeTruthy()
      expect(Math.abs((chipBox!.y + chipBox!.height / 2) - (bannerBox!.y + bannerBox!.height / 2))).toBeLessThanOrEqual(4)
    }

    // Drag divider right to test minimum width clamp and verify bottom composer toolbar never wraps
    const handle = ws.locator('.apikey-ai-resize-handle')
    await expect(handle).toBeVisible()
    const handleBox0 = await handle.boundingBox()
    expect(handleBox0).toBeTruthy()
    await page.mouse.move(handleBox0!.x + handleBox0!.width / 2, handleBox0!.y + handleBox0!.height / 2)
    await page.mouse.down()
    await page.mouse.move(handleBox0!.x + handleBox0!.width / 2 + 260, handleBox0!.y + handleBox0!.height / 2, { steps: 5 })
    await page.mouse.up()
    const minBox = await aiCol.boundingBox()
    expect(minBox!.width).toBeGreaterThanOrEqual(478)
    const composerBox = await aiCol.locator('.ai-composer-box').boundingBox()
    const footItems = aiCol.locator('.ai-composer-foot select, .ai-composer-foot button')
    const footCount = await footItems.count()
    expect(footCount).toBeGreaterThanOrEqual(5)
    const firstFootBox = await footItems.first().boundingBox()
    for (let i = 0; i < footCount; i++) {
      const box = await footItems.nth(i).boundingBox()
      expect(box).toBeTruthy()
      expect(Math.abs((box!.y + box!.height / 2) - (firstFootBox!.y + firstFootBox!.height / 2))).toBeLessThanOrEqual(4)
      expect(box!.x + box!.width).toBeLessThanOrEqual(composerBox!.x + composerBox!.width + 1)
    }

    // Drag divider left to widen AI column, verify width changes and persists after reload
    const beforeBox = await aiCol.boundingBox()
    const handleBox = await handle.boundingBox()
    expect(beforeBox).toBeTruthy()
    expect(handleBox).toBeTruthy()
    await page.mouse.move(handleBox!.x + handleBox!.width / 2, handleBox!.y + handleBox!.height / 2)
    await page.mouse.down()
    await page.mouse.move(handleBox!.x + handleBox!.width / 2 - 60, handleBox!.y + handleBox!.height / 2, { steps: 5 })
    await page.mouse.up()
    const afterBox = await aiCol.boundingBox()
    expect(afterBox!.width).toBeGreaterThan(beforeBox!.width + 30)
    const savedWidth = await page.evaluate(() => Number(localStorage.getItem('ssh-gateway:apikey-ai-width')))
    expect(savedWidth).toBeGreaterThan(480)

    await page.reload()
    await page.getByRole('button', { name: 'API Keys', exact: true }).click()
    await expect(ws).toBeVisible()
    const reloadedBox = await aiCol.boundingBox()
    expect(Math.abs(reloadedBox!.width - afterBox!.width)).toBeLessThanOrEqual(4)

    // Verify default dashboard renders state-dashboard Tabs and supports switching, with transparent block blending into dashboard background
    await expect(ws.locator('.apikey-note-badge')).toHaveText('看板')
    const notePreview = ws.locator('.apikey-genui-preview')
    await expect(notePreview).toContainText('Demo OpenAI Key')
    const genuiBlockBg = await notePreview.locator('.genui-block').evaluate(el => getComputedStyle(el).backgroundColor)
    expect(genuiBlockBg).toBe('rgba(0, 0, 0, 0)')
    const metricBg = await notePreview.locator('.genui-metric').first().evaluate(el => getComputedStyle(el).backgroundColor)
    expect(metricBg).toBe('rgba(0, 0, 0, 0)')
    const overviewTab = notePreview.getByRole('tab', { name: '概览', exact: true })
    await expect(overviewTab).toHaveAttribute('aria-selected', 'true')
    const tabMetrics = await overviewTab.evaluate(el => {
      const s = getComputedStyle(el)
      return { display: s.display, alignItems: s.alignItems, paddingTop: s.paddingTop, paddingBottom: s.paddingBottom, height: s.height }
    })
    expect(tabMetrics).toEqual({ display: 'flex', alignItems: 'center', paddingTop: '0px', paddingBottom: '0px', height: '24px' })
    const sourceBtnMetrics = await notePreview.locator('.genui-mini-btn').evaluate(el => {
      const s = getComputedStyle(el)
      return { display: s.display, alignItems: s.alignItems, paddingTop: s.paddingTop, paddingBottom: s.paddingBottom, height: s.height }
    })
    expect(sourceBtnMetrics).toEqual({ display: 'flex', alignItems: 'center', paddingTop: '0px', paddingBottom: '0px', height: '20px' })
    await notePreview.getByRole('tab', { name: '接口与配置', exact: true }).click()
    await expect(notePreview).toContainText('SSH Gateway 本机 IP')

    // Edit dashboard manually in middle column and save
    await ws.getByRole('tab', { name: '编辑', exact: true }).click()
    await ws.locator('.apikey-note-editor').fill('Card("Demo OpenAI Key", [\n  Callout("初始看板内容", tone: "info"),\n  Button("一键触发巡检", Send("CHECK_AND_WRITE_NOTE"), variant: "primary")\n])')
    await ws.getByRole('button', { name: '保存看板', exact: true }).click()
    await expect(ws.locator('.apikey-note-status')).toContainText('看板已保存')
    await ws.getByRole('tab', { name: '预览', exact: true }).click()
    await expect(notePreview).toContainText('初始看板内容')

    // Click interactive button inside the middle view to trigger right-hand AI assistant directly
    await notePreview.getByRole('button', { name: '一键触发巡检', exact: true }).click()

    await expect(aiCol).toContainText('已完成检测并更新中间的状态看板', { timeout: 15000 })
    // Verify upstream received real injected key from gateway host
    expect(upstream.getAuth()).toBe(`Bearer ${rawSecret}`)
    // Verify middle dashboard auto-synced with AI's Tabs state dashboard
    await expect(notePreview).toContainText('$99.50')
    await expect(notePreview).toContainText('AI 状态看板')
    await expect(notePreview).toContainText('本机 IP 已放行')
    await notePreview.getByRole('tab', { name: '资源 (2)', exact: true }).click()
    await expect(notePreview).toContainText('node-a')
    await expect(notePreview).toContainText('node-b')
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
    await expect(ws.locator('.apikey-selector-trigger')).toContainText('Demo OpenAI Key')
    await expect(ws.locator('.apikey-add-btn')).toHaveCount(0)
    await expect(ws.locator('.apikey-head-icon-btn')).toHaveCount(0)
    await ws.locator('.apikey-selector-trigger').click()
    await expect(ws.locator('.apikey-selector-panel .apikey-list-item')).toHaveCount(1)
    await expect(ws.locator('.apikey-selector-panel .apikey-list-item')).toContainText('Demo OpenAI Key')
    await expect(ws.locator('.apikey-selector-panel .apikey-list-item')).not.toContainText('Admin Secret Key')
    await expect(ws.locator('.apikey-selector-panel .apikey-icon-btn')).toHaveCount(0)
    await expect(ws.locator('.apikey-selector-add-btn')).toHaveCount(0)
  } finally {
    await mockLLM.close()
    await upstream.close()
  }
})

test('API Keys AI run survives switching keys and full page reload via shared server-side state', async ({ page }) => {
  const fixture = JSON.parse(readFileSync('.test-fixture/connection.json', 'utf8'))
  let releaseFinal: (() => void) | null = null
  const finalGate = new Promise<void>(resolve => { releaseFinal = resolve })
  let firstSent: (() => void) | null = null
  const firstReady = new Promise<void>(resolve => { firstSent = resolve })

  const mockStreamLLM = http.createServer((req, res) => {
    const chunks: Buffer[] = []
    req.on('data', c => chunks.push(c))
    req.on('end', () => {
      const parsed = JSON.parse(Buffer.concat(chunks).toString('utf8') || '{}')
      const messages = Array.isArray(parsed.messages) ? parsed.messages : []
      const last = messages[messages.length - 1] || {}
      const text = String(last.content || '')
      if (text.includes('SLOW_KEY_RUN')) {
        res.writeHead(200, { 'Content-Type': 'text/event-stream' })
        res.write(`data: ${JSON.stringify({ choices: [{ delta: { content: 'Key 巡检第一段，' } }] })}\n\n`)
        firstSent?.()
        void finalGate.then(() => {
          res.write(`data: ${JSON.stringify({ choices: [{ delta: { content: '切换 Key 重载后仍完成！' } }] })}\n\n`)
          res.write('data: [DONE]\n\n')
          res.end()
        })
        return
      }
      res.writeHead(200, { 'Content-Type': 'application/json' })
      res.end(JSON.stringify({ choices: [{ message: { role: 'assistant', content: `ok:${text}` } }] }))
    })
  })
  const llmURL = await new Promise<string>(resolve => {
    mockStreamLLM.listen(0, '127.0.0.1', () => {
      const addr = mockStreamLLM.address() as { port: number }
      resolve(`http://127.0.0.1:${addr.port}/v1`)
    })
  })

  try {
    await page.request.post('/api/login', {
      data: { username: 'ssh-admin', password: fixture.admin_password },
    })
    await page.request.put('/api/ai/settings', {
      data: {
        engine_mode: 'builtin',
        pi_path: '',
        deny_list: [],
        models: [{
          name: 'Mock Key Stream',
          protocol: 'openai-compat',
          model: 'mock-key-stream',
          api_url: llmURL,
          supports_thinking: false,
          api_key: 'sk-fictional-key-stream',
        }],
      },
    })
    await page.request.post('/api/keys', { data: { name: 'Key Alpha', tag: 'A', key: 'sk-fictional-alpha-1111' } })
    await page.request.post('/api/keys', { data: { name: 'Key Beta', tag: 'B', key: 'sk-fictional-beta-2222' } })

    await page.goto('/?lang=zh-CN#tab=apikeys')
    const ws = page.locator('.apikey-workspace')
    await expect(ws).toBeVisible()

    const selectKeyFromDropdown = async (name: string) => {
      await ws.locator('.apikey-selector-trigger').click()
      const panel = ws.locator('.apikey-selector-panel')
      await expect(panel).toBeVisible()
      await panel.locator('.apikey-list-item', { hasText: name }).click()
      await expect(panel).toHaveCount(0)
      await expect(ws.locator('.apikey-selector-trigger')).toContainText(name)
    }

    await selectKeyFromDropdown('Key Alpha')

    const aiCol = ws.locator('.apikey-ai-col')
    await aiCol.locator('.ai-composer-input').fill('SLOW_KEY_RUN 检查余额')
    await aiCol.getByRole('button', { name: '发送', exact: true }).click()

    await firstReady
    await expect(aiCol).toContainText('Key 巡检第一段，', { timeout: 10000 })

    // Switch to Key Beta while Key Alpha is still running -> selector trigger shows background running badge & dropdown shows Key Alpha 运行中
    await selectKeyFromDropdown('Key Beta')
    await expect(ws.locator('.apikey-selector-trigger .apikey-bg-status-pill.running')).toContainText('1 个运行中')
    await ws.locator('.apikey-selector-trigger').click()
    await expect(ws.locator('.apikey-selector-panel .apikey-list-item', { hasText: 'Key Alpha' }).locator('.apikey-run-pill.running')).toHaveText('运行中')
    await page.keyboard.press('Escape')

    // Reload entire page -> Key Alpha STILL shows 运行中 in selector and resumes streaming when selected
    await page.reload()
    await expect(ws).toBeVisible()
    await ws.locator('.apikey-selector-trigger').click()
    const reloadedAlpha = ws.locator('.apikey-selector-panel .apikey-list-item', { hasText: 'Key Alpha' })
    await expect(reloadedAlpha.locator('.apikey-run-pill.running')).toHaveText('运行中', { timeout: 10000 })
    await reloadedAlpha.click()
    await expect(aiCol).toContainText('Key 巡检第一段，', { timeout: 10000 })
    await expect(aiCol.locator('.ai-stop-btn')).toBeVisible()

    releaseFinal?.()
    await expect(aiCol).toContainText('切换 Key 重载后仍完成！', { timeout: 10000 })
    await expect(ws.locator('.apikey-selector-trigger .apikey-run-pill.running')).toHaveCount(0)
    await ws.locator('.apikey-selector-trigger').click()
    await expect(ws.locator('.apikey-selector-panel .apikey-list-item', { hasText: 'Key Alpha' }).locator('.apikey-run-pill.running')).toHaveCount(0)
  } finally {
    releaseFinal?.()
    await new Promise<void>(done => mockStreamLLM.close(() => done()))
  }
})
