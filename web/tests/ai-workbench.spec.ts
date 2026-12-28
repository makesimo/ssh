import { test, expect } from '@playwright/test'
import { readFileSync } from 'node:fs'
import http from 'node:http'

function startMockOpenAIServer() {
  let receivedBody: Record<string, unknown> | null = null
  let releaseSlowChunkFn: (() => void) | null = null
  let slowChunkPendingRelease = false
  const server = http.createServer((req, res) => {
    const chunks: Buffer[] = []
    req.on('data', c => chunks.push(c))
    req.on('end', () => {
      const parsed = JSON.parse(Buffer.concat(chunks).toString('utf8') || '{}')
      receivedBody = parsed
      const messages = Array.isArray(parsed.messages) ? parsed.messages : []
      const last = messages[messages.length - 1] || {}
      if (last.role === 'tool') {
        res.writeHead(200, { 'Content-Type': 'application/json' })
        res.end(
          JSON.stringify({
            choices: [{ message: { role: 'assistant', content: `Verified output: ${last.content}` } }],
          }),
        )
        return
      }
      const rawContent = last.content
      const text = Array.isArray(rawContent)
        ? rawContent.map((p: { type?: string; text?: string }) => (p.type === 'text' ? p.text || '' : '[image]')).join(' ')
        : String(rawContent || '')
      if (text.includes('FIX_ACTION')) {
        res.writeHead(200, { 'Content-Type': 'application/json' })
        res.end(
          JSON.stringify({
            choices: [
              {
                message: {
                  role: 'assistant',
                  content: 'Proposed safe fix command.',
                  tool_calls: [
                    {
                      id: 'tc_fix',
                      type: 'function',
                      function: {
                        name: 'remote_exec',
                        arguments: JSON.stringify({
                          command: 'echo playwright-fix-ok',
                          title: 'Apply test fix',
                          impact: 'Read-only echo test',
                        }),
                      },
                    },
                  ],
                },
              },
            ],
          }),
        )
        return
      }
      if (text.includes('MULTI_TOOL')) {
        res.writeHead(200, { 'Content-Type': 'application/json' })
        res.end(
          JSON.stringify({
            choices: [
              {
                message: {
                  role: 'assistant',
                  content: '开始并行检查两项指标。',
                  tool_calls: [
                    {
                      id: 'tc_m1',
                      type: 'function',
                      function: { name: 'remote_inspect', arguments: JSON.stringify({ command: 'echo check-one' }) },
                    },
                    {
                      id: 'tc_m2',
                      type: 'function',
                      function: { name: 'remote_inspect', arguments: JSON.stringify({ command: 'echo check-two' }) },
                    },
                  ],
                },
              },
            ],
          }),
        )
        return
      }
      if (text.includes('SLOW_STOP')) {
        res.writeHead(200, { 'Content-Type': 'text/event-stream' })
        let timer: ReturnType<typeof setTimeout> | null = null
        releaseSlowChunkFn = () => {
          if (res.writableEnded) return
          res.write(`data: ${JSON.stringify({ id: 'cs', choices: [{ index: 0, delta: { role: 'assistant', content: '正在执行长任务检查…' } }] })}\n\n`)
          timer = setTimeout(() => {
            if (!res.writableEnded) {
              res.write(`data: ${JSON.stringify({ id: 'cs', choices: [{ index: 0, delta: {}, finish_reason: 'stop' }] })}\n\n`)
              res.write('data: [DONE]\n\n')
              res.end()
            }
          }, 15000)
        }
        res.on('close', () => {
          releaseSlowChunkFn = null
          if (timer) clearTimeout(timer)
        })
        if (slowChunkPendingRelease) {
          slowChunkPendingRelease = false
          releaseSlowChunkFn()
          releaseSlowChunkFn = null
        }
        return
      }
      if (text.includes('LONG_STREAM_SCROLL')) {
        res.writeHead(200, { 'Content-Type': 'text/event-stream' })
        const chunk = Array.from({ length: 24 }, (_, i) => `第 ${i + 1} 行长输出日志内容用于触发滚动条高度。`).join('\n') + '\n'
        res.write(`data: ${JSON.stringify({ id: 'ls1', choices: [{ index: 0, delta: { role: 'assistant', content: chunk } }] })}\n\n`)
        let count = 0
        const iv = setInterval(() => {
          if (res.writableEnded) {
            clearInterval(iv)
            return
          }
          count++
          res.write(`data: ${JSON.stringify({ id: 'ls1', choices: [{ index: 0, delta: { content: `追加片段 ${count}\n${chunk}` } }] })}\n\n`)
          if (count >= 4) {
            clearInterval(iv)
            res.write(`data: ${JSON.stringify({ id: 'ls1', choices: [{ index: 0, delta: {}, finish_reason: 'stop' }] })}\n\n`)
            res.write('data: [DONE]\n\n')
            res.end()
          }
        }, 180)
        res.on('close', () => clearInterval(iv))
        return
      }
      if (text.includes('GENUI_DEMO')) {
        const uiReply = [
          '服务器健康概览如下：',
          '',
          '```ui',
          '$workers = 4',
          'Card("Nginx 巡检", [',
          '  Row([Metric("CPU", "23%", tone: "good"), Metric("预计内存", fmt($workers * 64) + " MB", tone: "info")]),',
          '  Slider($workers, 1, 16, label: "Worker 数量"),',
          '  Table(["服务", "状态"], [["nginx", Badge("running", tone: "good")], ["sshd", Badge("running", tone: "good")]]),',
          '  Chart("bar", ["CPU", "MEM"], [23, 61], unit: "%"),',
          '  Row([Button("填入重启命令", FillTerminal("nginx -t && systemctl reload nginx"), variant: "primary"), Button("发送复核", Send("GENUI_FOLLOWUP_OK"))])',
          '])',
          '```',
        ].join('\n')
        if (parsed.stream) {
          res.writeHead(200, { 'Content-Type': 'text/event-stream' })
          const mid = Math.floor(uiReply.length / 2)
          for (const part of [uiReply.slice(0, mid), uiReply.slice(mid)]) {
            res.write(`data: ${JSON.stringify({ id: 'g1', choices: [{ index: 0, delta: { role: 'assistant', content: part } }] })}\n\n`)
          }
          res.write(`data: ${JSON.stringify({ id: 'g1', choices: [{ index: 0, delta: {}, finish_reason: 'stop' }] })}\n\n`)
          res.write('data: [DONE]\n\n')
          res.end()
          return
        }
        res.writeHead(200, { 'Content-Type': 'application/json' })
        res.end(JSON.stringify({ choices: [{ message: { role: 'assistant', content: uiReply } }] }))
        return
      }
      if (text.includes('GENUI_BROKEN')) {
        const broken = '解析失败示例：\n\n```ui\nCard("Broken", [\n  UnknownWidget(123\n```\n'
        res.writeHead(200, { 'Content-Type': 'application/json' })
        res.end(JSON.stringify({ choices: [{ message: { role: 'assistant', content: broken } }] }))
        return
      }
      if (text.includes('MD_TABLE')) {
        if (parsed.stream) {
          res.writeHead(200, { 'Content-Type': 'text/event-stream' })
          const parts = [
            '### 磁盘状态\n\n',
            '| 挂载点 | 使用率 |\n|---|---|\n',
            '| `/` | **41%** |\n',
          ]
          for (const part of parts) {
            res.write(`data: ${JSON.stringify({ id: 'c1', choices: [{ index: 0, delta: { role: 'assistant', content: part } }] })}\n\n`)
          }
          res.write(`data: ${JSON.stringify({ id: 'c1', choices: [{ index: 0, delta: {}, finish_reason: 'stop' }] })}\n\n`)
          res.write('data: [DONE]\n\n')
          res.end()
          return
        }
        res.writeHead(200, { 'Content-Type': 'application/json' })
        res.end(
          JSON.stringify({
            choices: [{ message: { role: 'assistant', content: '### 磁盘状态\n\n| 挂载点 | 使用率 |\n|---|---|\n| `/` | **41%** |' } }],
          }),
        )
        return
      }
      res.writeHead(200, { 'Content-Type': 'application/json' })
      res.end(
        JSON.stringify({
          choices: [{ message: { role: 'assistant', content: `AI analyzed (${parsed.model}): ${text.slice(0, 60)}` } }],
        }),
      )
    })
  })
  return new Promise<{ url: string; close: () => Promise<void>; lastBody: () => Record<string, unknown> | null; releaseSlowChunk: () => void }>(resolve => {
    server.listen(0, '127.0.0.1', () => {
      const addr = server.address() as { port: number }
      resolve({
        url: `http://127.0.0.1:${addr.port}/v1`,
        close: () => new Promise<void>(done => server.close(() => done())),
        lastBody: () => receivedBody,
        releaseSlowChunk: () => {
          if (releaseSlowChunkFn) {
            releaseSlowChunkFn()
            releaseSlowChunkFn = null
          } else {
            slowChunkPendingRelease = true
          }
        },
      })
    })
  })
}

test('Global AI settings, categorized AI shortcuts, per-machine chat model/thinking picker and approval flow', async ({ page }) => {
  const fixture = JSON.parse(readFileSync('.test-fixture/connection.json', 'utf8'))
  const mockLLM = await startMockOpenAIServer()
  try {
    await page.goto('/?lang=zh-CN')
    await page.getByLabel('管理员密码', { exact: true }).fill(fixture.admin_password)
    await page.getByRole('button', { name: '进入中转台 →', exact: true }).click()
    await expect(page.getByRole('heading', { name: 'SSH 连接', exact: true })).toBeVisible()

    // 1. Configure global AI models from System settings -> AI settings.
    await page.getByRole('button', { name: '系统设置' }).click()
    await page.locator('#system-settings-menu').getByRole('button', { name: 'AI 设置', exact: true }).click()
    const aiDialog = page.getByRole('dialog', { name: 'AI 设置', exact: true })
    await expect(aiDialog).toBeVisible()

    await aiDialog.getByLabel('pi 可执行路径（可选，留空自动探测）').fill('/nonexistent/pi')
    await aiDialog.getByLabel('显示名称').fill('Mock GPT')
    await aiDialog.getByLabel('模型 ID').fill('mock-gpt-5')
    await aiDialog.getByLabel('API URL（可选，支持中转或自建兼容网关，留空使用默认地址）').fill(mockLLM.url)
    await aiDialog.getByLabel('API Key（后端加密保存）').fill('sk-playwright-fictional-key-12345')
    await aiDialog.getByRole('button', { name: '添加到列表', exact: true }).click()

    await aiDialog.getByRole('button', { name: '添加模型' }).click()
    await aiDialog.getByLabel('显示名称').fill('Local Fast')
    await aiDialog.getByLabel('模型 ID').fill('local-fast')
    await aiDialog.getByLabel('思考强度支持').selectOption('false')
    await aiDialog.getByLabel('API URL（可选，支持中转或自建兼容网关，留空使用默认地址）').fill(mockLLM.url)
    await aiDialog.getByRole('button', { name: '添加到列表', exact: true }).click()

    await aiDialog.getByRole('button', { name: '保存', exact: true }).click()
    await expect(aiDialog.getByText('AI 全局设置已保存')).toBeVisible()
    await aiDialog.locator('.dialog-footer').getByRole('button', { name: '关闭', exact: true }).click()

    // 2. Create a categorized AI shortcut in the unified shortcut manager.
    await page.getByRole('button', { name: '快捷指令', exact: true }).click()
    const shortcutMgr = page.getByRole('dialog', { name: '管理快捷命令', exact: true })
    await shortcutMgr.getByRole('button', { name: '＋ 新增命令', exact: true }).click()
    const shortcutEditor = page.getByRole('dialog', { name: '新增快捷命令', exact: true })
    await shortcutEditor.getByLabel('类型', { exact: true }).selectOption('ai_prompt')
    await shortcutEditor.getByLabel('分类（可选）', { exact: true }).fill('安全')
    await shortcutEditor.getByLabel('命令名称', { exact: true }).fill('漏洞核查')
    await shortcutEditor.getByLabel('AI 提示词内容', { exact: true }).fill('FIX_ACTION check sshd')
    await shortcutEditor.getByRole('button', { name: '添加命令', exact: true }).click()
    await expect(shortcutMgr.getByText('漏洞核查')).toBeVisible()
    await shortcutMgr.getByRole('button', { name: '关闭快捷命令管理', exact: true }).click()

    // 3. Open target machine workspace (also verifies global AI settings persist across navigation).
    await page.goto('/?window=1&machine=' + encodeURIComponent(fixture.target.id))
    const machine = page.getByRole('main', { name: '终端机器页面' })
    await expect(machine).toBeVisible()
    await expect(machine.locator('.terminal-tab.active i.online')).toBeVisible()

    // Terminal quick bar stays command-only (no AI prompts mixed in) and file footer hint is removed.
    await expect(machine.locator('.terminal-quick-list').getByRole('button', { name: /漏洞核查/ })).toHaveCount(0)
    await expect(machine.locator('.file-footer')).toHaveCount(0)

    // 4. Ensure AI panel is open, drag resize handle wider, and verify bottom model + thinking pickers + 4-prompt overflow menu.
    const aiToggleBtn = machine.locator('.ai-toggle-button')
    if ((await aiToggleBtn.getAttribute('aria-pressed')) !== 'true') {
      await aiToggleBtn.click()
    }
    const aiPanel = machine.locator('.machine-ai-panel')
    await expect(aiPanel).toBeVisible()

    const drawer = machine.locator('.machine-right-drawer')
    const handle = machine.getByRole('separator', { name: '调整 AI 面板宽度', exact: true })
    const beforeBox = await drawer.boundingBox()
    const handleBox = await handle.boundingBox()
    expect(beforeBox).not.toBeNull()
    expect(handleBox).not.toBeNull()
    await page.mouse.move(handleBox!.x + handleBox!.width / 2, handleBox!.y + 120)
    await page.mouse.down()
    await page.mouse.move(handleBox!.x - 100, handleBox!.y + 120)
    await page.mouse.up()
    const afterBox = await drawer.boundingBox()
    expect(afterBox!.width).toBeGreaterThan(beforeBox!.width + 60)

    const modelSelect = aiPanel.getByLabel('选择模型')
    const thinkingSelect = aiPanel.getByLabel('思考强度')
    await expect(modelSelect).toContainText('Mock GPT')
    await expect(modelSelect).toContainText('Local Fast')
    await expect(thinkingSelect).toBeEnabled()

    await modelSelect.selectOption({ label: 'Local Fast' })
    await expect(thinkingSelect).toBeDisabled()
    await modelSelect.selectOption({ label: 'Mock GPT' })
    await expect(thinkingSelect).toBeEnabled()
    await thinkingSelect.selectOption('high')

    // Composer top shows at most 4 quick prompts inline and puts the rest into the More dropdown; no + Terminal button.
    await expect(aiPanel.locator('.ai-quick-prompts > .ai-quick-chip.is-prompt')).toHaveCount(3)
    const moreBtn = aiPanel.locator('.ai-more-trigger')
    await expect(moreBtn).toBeVisible()
    await moreBtn.click()
    await expect(aiPanel.locator('.ai-more-menu')).toBeVisible()
    const overflowPromptBtn = aiPanel.locator('.ai-more-menu .ai-more-item').filter({ hasText: '漏洞核查' })
    await expect(overflowPromptBtn).toBeVisible()
    await expect(aiPanel.getByRole('button', { name: '+ 终端', exact: true })).toHaveCount(0)
    const inputBox = await aiPanel.locator('.ai-composer-input').boundingBox()
    const sendBox = await aiPanel.locator('.ai-send-btn').boundingBox()
    expect(sendBox!.x).toBeGreaterThan(inputBox!.x + inputBox!.width - 4)

    // 5. Trigger AI shortcut from More dropdown in readonly mode -> approval card -> approve execution.
    await overflowPromptBtn.click()
    const approvalCard = aiPanel.locator('.ai-approval-card').first()
    await expect(approvalCard).toBeVisible()
    await expect(approvalCard).toContainText('echo playwright-fix-ok')
    await approvalCard.getByRole('button', { name: '批准执行', exact: true }).click()
    await expect(approvalCard).toContainText('已批准执行')
    await expect(aiPanel.locator('.ai-msg-assistant').last()).toContainText('The user approved and executed')

    // 6. Switch to Full access mode and verify direct write execution without approval card, plus interleaved text -> tool -> text order.
    await aiPanel.getByLabel('执行权限模式').selectOption('full')
    await expect(aiPanel.getByText('全放开模式（允许直接读写）')).toBeVisible()
    await aiPanel.getByLabel('向 AI 提问').fill('FIX_ACTION direct full run')
    await aiPanel.getByRole('button', { name: '发送', exact: true }).click()
    const fullMsg = aiPanel.locator('.ai-msg-assistant').last()
    await expect(fullMsg).toContainText('Verified output')
    const blockKinds = await fullMsg.locator('.ai-blocks > *').evaluateAll(els =>
      els.map(el => (el.classList.contains('ai-tool-card') ? 'tool' : 'text')),
    )
    expect(blockKinds).toEqual(['tool', 'text', 'text'])
    expect(mockLLM.lastBody()?.reasoning_effort).toBe('high')

    // 7. Upload a PNG image, verify thumbnail preview, send and confirm multimodal payload + rendered image.
    const pngBytes = Buffer.from(
      'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+X2dIAAAAASUVORK5CYII=',
      'base64',
    )
    await aiPanel.locator('input[type="file"]').setInputFiles({
      name: 'error-screen.png',
      mimeType: 'image/png',
      buffer: pngBytes,
    })
    await expect(aiPanel.locator('.ai-pending-thumb')).toHaveCount(1)
    await aiPanel.getByLabel('向 AI 提问').fill('请看这张报错截图')
    await aiPanel.getByRole('button', { name: '发送', exact: true }).click()
    await expect(aiPanel.locator('.ai-msg-user .ai-msg-img-link img').last()).toBeVisible()
    await expect(aiPanel.locator('.ai-msg-assistant').last()).toContainText('请看这张报错截图')
    const sentMessages = (mockLLM.lastBody()?.messages as Array<{ role: string; content: unknown }>) || []
    const lastUser = sentMessages[sentMessages.length - 1]
    expect(Array.isArray(lastUser?.content)).toBe(true)

    // 7b. Stream Markdown table response via SSE and verify rendered HTML table/code/strong.
    await aiPanel.getByLabel('向 AI 提问').fill('请返回 MD_TABLE')
    await aiPanel.getByRole('button', { name: '发送', exact: true }).click()
    const mdBubble = aiPanel.locator('.ai-msg-assistant .ai-md').last()
    await expect(mdBubble.locator('h3')).toHaveText('磁盘状态')
    await expect(mdBubble.locator('table th').first()).toHaveText('挂载点')
    await expect(mdBubble.locator('table td code')).toHaveText('/')
    await expect(mdBubble.locator('table td strong')).toHaveText('41%')

    // 7c. Verify clickable Stop button during streaming (never "发送中...") cancels cleanly and preserves partial output.
    await aiPanel.getByLabel('向 AI 提问').fill('SLOW_STOP')
    await aiPanel.getByRole('button', { name: '发送', exact: true }).click()
    const stopBtn = aiPanel.getByRole('button', { name: /停止/ })
    await expect(stopBtn).toBeVisible()
    await expect(stopBtn).toBeEnabled()
    await expect(aiPanel.getByRole('button', { name: /发送中/ })).toHaveCount(0)
    // Before first chunk arrives, only one analyzing indicator is shown (inside the bubble, not duplicated in meta).
    await expect(aiPanel.locator('.ai-msg-streaming .ai-thinking-inline')).toHaveText('AI 正在分析中…')
    await expect(aiPanel.getByText('AI 正在分析中…')).toHaveCount(1)
    mockLLM.releaseSlowChunk()
    await expect(aiPanel.locator('.ai-msg-streaming')).toContainText('正在执行长任务检查')
    // Once content streams in, inline placeholder disappears and only the meta indicator remains.
    await expect(aiPanel.locator('.ai-msg-streaming .ai-thinking-inline')).toHaveCount(0)
    await expect(aiPanel.locator('.ai-msg-streaming .ai-msg-meta')).toContainText('AI 正在分析中…')
    await expect(aiPanel.getByText('AI 正在分析中…')).toHaveCount(1)
    await stopBtn.click()
    await expect(aiPanel.getByRole('button', { name: '发送', exact: true })).toBeVisible()
    await expect(aiPanel.locator('.ai-error')).toHaveCount(0)
    await expect(aiPanel.locator('.ai-msg-assistant').last()).toContainText('正在执行长任务检查')
    await expect(aiPanel.locator('.ai-msg-assistant').last()).toContainText('已停止生成')

    // 7d. Verify consecutive tool calls group into a collapsible block that expands and collapses cleanly.
    await aiPanel.getByLabel('向 AI 提问').fill('MULTI_TOOL')
    await aiPanel.getByRole('button', { name: '发送', exact: true }).click()
    const groupedMsg = aiPanel.locator('.ai-msg-assistant').last()
    await expect(groupedMsg).toContainText('Verified output')
    const toolGroup = groupedMsg.locator('.ai-tool-group')
    await expect(toolGroup).toBeVisible()
    await expect(toolGroup.locator('.ai-tool-group-head')).toContainText('工具调用 · 共 2 项')
    await expect(toolGroup.locator('.ai-tool-card')).toHaveCount(0)
    await toolGroup.locator('.ai-tool-group-head').click()
    await expect(toolGroup.locator('.ai-tool-card')).toHaveCount(2)
    await toolGroup.locator('.ai-tool-group-head').click()
    await expect(toolGroup.locator('.ai-tool-card')).toHaveCount(0)

    // 7e. Per-session GenUI toggle: defaults on, persists per session, renders live reactive ```ui card, FillTerminal, Send, source toggle, and broken syntax fallback.
    const genuiToggle = aiPanel.locator('.ai-genui-toggle')
    await expect(genuiToggle).toBeVisible()
    await expect(genuiToggle).toHaveAttribute('aria-pressed', 'true')

    await aiPanel.getByLabel('向 AI 提问').fill('GENUI_DEMO')
    await aiPanel.getByRole('button', { name: '发送', exact: true }).click()

    const genuiBlock = aiPanel.locator('.genui-block').last()
    await expect(genuiBlock).toBeVisible()
    await expect(genuiBlock.locator('.genui-card-head')).toHaveText('Nginx 巡检')
    await expect(genuiBlock.locator('.genui-metric-val').nth(1)).toHaveText('256 MB')
    await expect(genuiBlock.locator('.genui-table tbody tr')).toHaveCount(2)
    await expect(genuiBlock.locator('.genui-chart-svg rect')).toHaveCount(2)

    // System prompt sent to LLM includes Inline Interactive UI instructions when enabled.
    const sysMsgOn = ((mockLLM.lastBody()?.messages as Array<{ role: string; content: string }>) || []).find(m => m.role === 'system')
    expect(sysMsgOn?.content || '').toContain('Inline Interactive UI')

    // Local reactive $workers slider recomputes Metric in-place without calling LLM again.
    const slider = genuiBlock.locator('input[type="range"]')
    await slider.fill('8')
    await slider.dispatchEvent('input')
    await expect(genuiBlock.locator('.genui-metric-val').nth(1)).toHaveText('512 MB')

    // Source/View toggle works cleanly.
    await genuiBlock.getByRole('button', { name: '源码', exact: true }).click()
    await expect(genuiBlock.locator('.genui-source-pre')).toContainText('$workers = 4')
    await genuiBlock.getByRole('button', { name: '视图', exact: true }).click()
    await expect(genuiBlock.locator('.genui-card-head')).toHaveText('Nginx 巡检')

    // FillTerminal button triggers feedback without crashing and Send button posts follow-up message.
    await genuiBlock.getByRole('button', { name: '填入重启命令', exact: true }).click()
    await expect(genuiBlock.locator('.genui-block-toast')).toContainText('已填入终端')
    await genuiBlock.getByRole('button', { name: '发送复核', exact: true }).click()
    await expect(aiPanel.locator('.ai-msg-assistant').last()).toContainText('GENUI_FOLLOWUP_OK')

    // Broken ```ui syntax degrades gracefully to fallback notice + raw source.
    await aiPanel.getByLabel('向 AI 提问').fill('GENUI_BROKEN')
    await aiPanel.getByRole('button', { name: '发送', exact: true }).click()
    const brokenBlock = aiPanel.locator('.genui-block').last()
    await expect(brokenBlock.locator('.genui-fallback')).toContainText('交互视图语法解析失败')
    await expect(brokenBlock.locator('.genui-source-pre')).toContainText('UnknownWidget')

    // Creating a new session defaults its GenUI toggle to ON; toggling it OFF in session 2 keeps session 1 ON.
    const sessionSelect = aiPanel.locator('.ai-session-select')
    const firstSessionId = await sessionSelect.inputValue()
    await aiPanel.getByRole('button', { name: '＋', exact: true }).click()
    await expect(genuiToggle).toHaveAttribute('aria-pressed', 'true')
    await genuiToggle.click()
    await expect(genuiToggle).toHaveAttribute('aria-pressed', 'false')
    await aiPanel.getByLabel('向 AI 提问').fill('plain check in session 2')
    await aiPanel.getByRole('button', { name: '发送', exact: true }).click()
    await expect(aiPanel.locator('.ai-msg-assistant').last()).toContainText('plain check in session 2')
    const sysMsgOff = ((mockLLM.lastBody()?.messages as Array<{ role: string; content: string }>) || []).find(m => m.role === 'system')
    expect(sysMsgOff?.content || '').not.toContain('Inline Interactive UI')

    // Switching back to the first session restores its ON state.
    await sessionSelect.selectOption(firstSessionId)
    await expect(genuiToggle).toHaveAttribute('aria-pressed', 'true')

    // 7f. Chat-only mode ("自问答"): omits SSH tools from LLM request and persists across reload.
    await aiPanel.getByLabel('执行权限模式').selectOption('chat')
    await aiPanel.getByLabel('向 AI 提问').fill('什么是 Linux load average')
    await aiPanel.getByRole('button', { name: '发送', exact: true }).click()
    await expect(aiPanel.locator('.ai-msg-assistant').last()).toContainText('什么是 Linux load average')
    expect(mockLLM.lastBody()?.tools).toBeUndefined()

    // 7g. Smart sticky scroll: when scrolled away from bottom during streaming, do NOT auto-scroll; show floating down button that jumps to bottom on click.
    await aiPanel.getByLabel('向 AI 提问').fill('LONG_STREAM_SCROLL')
    await aiPanel.getByRole('button', { name: '发送', exact: true }).click()
    const stream = aiPanel.locator('.ai-chat-stream')
    await expect(aiPanel.locator('.ai-msg-streaming')).toContainText('第 1 行长输出日志内容')

    // Scroll up to top while streaming is still in progress.
    await stream.evaluate(el => {
      el.scrollTop = 0
      el.dispatchEvent(new Event('scroll'))
    })
    const scrollBtn = aiPanel.getByRole('button', { name: '滚动到底部', exact: true })
    await expect(scrollBtn).toBeVisible()

    // Wait for remaining streamed chunks to finish and confirm scrollbar was NOT yanked back to bottom.
    await expect(aiPanel.locator('.ai-msg-assistant').last()).toContainText('追加片段 4')
    const scrollTopAfterStream = await stream.evaluate(el => el.scrollTop)
    expect(scrollTopAfterStream).toBeLessThan(40)
    await expect(scrollBtn).toBeVisible()

    // Clicking the floating downward button jumps to bottom and hides the button.
    await scrollBtn.click()
    await expect(scrollBtn).toHaveCount(0)
    const distFromBottom = await stream.evaluate(el => el.scrollHeight - el.scrollTop - el.clientHeight)
    expect(distFromBottom).toBeLessThanOrEqual(4)

    // 8. Reloading remembers the selected AI tab and open/closed drawer state.
    await page.reload()
    const reloadedMachine = page.getByRole('main', { name: '终端机器页面' })
    await expect(reloadedMachine.locator('.machine-ai-panel')).toBeVisible()
    await reloadedMachine.locator('.ai-toggle-button').click()
    await expect(reloadedMachine.locator('.machine-right-drawer')).not.toBeVisible()
    await page.reload()
    await expect(page.getByRole('main', { name: '终端机器页面' }).locator('.machine-right-drawer')).not.toBeVisible()
  } finally {
    await mockLLM.close()
  }
})

test('AI Assistant workspace stays cached across tab switches without reloading', async ({ page }) => {
  const fixture = JSON.parse(readFileSync('.test-fixture/connection.json', 'utf8'))
  await page.goto('/?lang=zh-CN')
  await page.getByLabel('管理员密码', { exact: true }).fill(fixture.admin_password)
  await page.getByRole('button', { name: '进入中转台 →', exact: true }).click()
  await expect(page.getByRole('heading', { name: 'SSH 连接', exact: true })).toBeVisible()

  let sessionListRequests = 0
  let messageListRequests = 0
  page.on('request', req => {
    if (req.method() !== 'GET') return
    const url = req.url()
    if (/\/api\/ai\/sessions(\?|$)/.test(url)) sessionListRequests++
    if (/\/api\/ai\/sessions\/[^/]+\/messages(\?|$)/.test(url)) messageListRequests++
  })

  // First visit to AI Assistant mounts and loads sessions once.
  await page.getByRole('button', { name: 'AI助手' }).click()
  const aiShell = page.locator('.ai-workspace-shell')
  await expect(aiShell).toBeVisible()

  // Create a system session if none exists yet so the chat composer is rendered.
  const createBtn = aiShell.getByRole('button', { name: '新建系统助手', exact: true })
  const composer = aiShell.getByLabel('向 AI 提问')
  await expect(createBtn.or(composer)).toBeVisible()
  if (await createBtn.isVisible()) {
    await createBtn.click()
  }
  await expect(composer).toBeVisible()
  await composer.fill('保留的草稿内容 draft-cache-check')

  const sessionsBeforeSwitch = sessionListRequests
  const messagesBeforeSwitch = messageListRequests
  expect(sessionsBeforeSwitch).toBeGreaterThanOrEqual(1)

  // Switch away to SSH Connections and back to AI Assistant.
  await page.getByRole('button', { name: 'SSH 连接' }).click()
  await expect(page.getByRole('heading', { name: 'SSH 连接', exact: true })).toBeVisible()
  await expect(aiShell).toBeHidden()

  await page.getByRole('button', { name: 'AI助手' }).click()
  await expect(aiShell).toBeVisible()

  // Draft input is preserved and no duplicate session/message reload occurred.
  await expect(composer).toHaveValue('保留的草稿内容 draft-cache-check')
  expect(sessionListRequests).toBe(sessionsBeforeSwitch)
  expect(messageListRequests).toBe(messagesBeforeSwitch)

  // Explicit topbar refresh still refreshes the AI session list.
  await page.getByRole('button', { name: '刷新当前页面数据' }).click()
  await expect.poll(() => sessionListRequests).toBeGreaterThan(sessionsBeforeSwitch)
})
