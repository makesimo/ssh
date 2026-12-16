import { test, expect } from '@playwright/test'
import { readFileSync } from 'node:fs'

test('远程桌面（VNC）：目标编辑器开关持久化、机器页切换与工具栏交互', async ({ page, request }) => {
  const fixture = JSON.parse(readFileSync('.test-fixture/connection.json', 'utf8'))
  const errors: string[] = []
  page.on('pageerror', (e) => errors.push(e.stack || e.message))

  const restoreVNC = async () => {
    await request.post('/api/login', { data: { username: 'ssh-admin', password: fixture.admin_password } })
    const detail = await (await request.get(`/api/targets/${fixture.target.id}`)).json()
    if (detail.vnc_enabled) {
      await request.put(`/api/targets/${fixture.target.id}`, {
        data: { ...detail, vnc_enabled: false, vnc_host: '', vnc_port: 0 },
      })
    }
  }

  await restoreVNC()
  try {
    await page.goto('/')
    await page.getByLabel('管理员密码').fill(fixture.admin_password)
    await page.getByRole('button', { name: '进入中转台' }).click()
    await expect(page.getByRole('heading', { name: 'SSH 连接', exact: true })).toBeVisible()

    // 1. 未启用 VNC 时，机器页不显示「远程桌面」标签。
    await page.goto('/?window=1&machine=' + encodeURIComponent(fixture.target.id))
    const machine = page.getByRole('main', { name: '终端机器页面' })
    await expect(machine).toBeVisible()
    await expect(machine.locator('[data-vnc-tab]')).toHaveCount(0)

    // 2. 通过目标编辑器开启 VNC 并配置端口，验证持久化到服务端。
    await page.goto('/')
    await expect(page.getByRole('heading', { name: 'SSH 连接', exact: true })).toBeVisible()
    const row = page.locator('article, tr, .target-card, .target-row').filter({ hasText: fixture.target.name }).first()
    await row.getByRole('button', { name: /编辑|设置/ }).first().click()

    // 验证 Windows 接入教程弹窗可正常打开并关闭。
    await page.locator('[data-open-windows-guide]').click()
    const winGuide = page.locator('[data-windows-guide-dialog]')
    await expect(winGuide).toBeVisible()
    await expect(winGuide).toContainText('agent.internal')
    await winGuide.getByRole('button', { name: '关闭' }).first().click()
    await expect(winGuide).toBeHidden()

    const vncSection = page.locator('[data-vnc]')
    await expect(vncSection).toBeVisible()
    await vncSection.locator('button.fold-toggle').click()
    await vncSection.getByLabel('启用浏览器远程桌面（noVNC）').check()
    await vncSection.getByLabel('VNC 端口').fill('5901')
    await vncSection.getByLabel('VNC 密码（可选，加密托管）').fill('vnc-secret-8')
    await page.getByRole('button', { name: /保存/ }).first().click()

    await expect.poll(async () => {
      const res = await page.request.get(`/api/targets/${fixture.target.id}`)
      const data = await res.json()
      return { enabled: data.vnc_enabled, port: data.vnc_port, hasPassword: data.has_vnc_password }
    }).toEqual({ enabled: true, port: 5901, hasPassword: true })

    // 3. 回到机器页，验证「远程桌面」标签出现、点击后发起 VNC WebSocket 并可切换工具栏与返回终端。
    const wsURLs: string[] = []
    page.on('websocket', (ws) => wsURLs.push(ws.url()))

    await page.goto('/?window=1&machine=' + encodeURIComponent(fixture.target.id))
    await expect(machine.locator('.terminal-tab.active i.online')).toBeVisible()
    const vncTab = machine.locator('[data-vnc-tab]')
    await expect(vncTab).toBeVisible()
    await vncTab.click()

    const vncPanel = machine.locator('[data-vnc-panel]')
    await expect(vncPanel).toBeVisible()
    await expect.poll(() => wsURLs.some((u) => u.includes(`/api/targets/${fixture.target.id}/vnc`))).toBe(true)

    const viewOnlyBtn = vncPanel.getByRole('button', { name: '只读模式' })
    await expect(viewOnlyBtn).toHaveAttribute('aria-pressed', 'false')
    await viewOnlyBtn.click()
    await expect(viewOnlyBtn).toHaveAttribute('aria-pressed', 'true')

    const scaleBtn = vncPanel.getByRole('button', { name: '自适应缩放' })
    await expect(scaleBtn).toHaveAttribute('aria-pressed', 'true')
    await scaleBtn.click()
    await expect(scaleBtn).toHaveAttribute('aria-pressed', 'false')

    const recordBtn = vncPanel.locator('[data-vnc-record-btn]')
    await expect(recordBtn).toBeVisible()
    await expect(recordBtn).toHaveText('录屏')

    // 切回终端，确认 SSH 会话仍在线。
    await machine.locator('.terminal-tab:not(.vnc-mode-tab) button[role="tab"]').first().click()
    await expect(vncPanel).toBeHidden()
    await expect(machine.locator('.terminal-tab.active i.online')).toBeVisible()

    expect(errors).toEqual([])
  } finally {
    await restoreVNC()
  }
})
