import { test, expect } from '@playwright/test'
import { readFileSync } from 'node:fs'

test('远程桌面（VNC）：目标编辑器开关持久化、机器页切换与工具栏交互', async ({ page, request }) => {
  const fixture = JSON.parse(readFileSync('.test-fixture/connection.json', 'utf8'))
  const errors: string[] = []
  page.on('pageerror', (e) => errors.push(e.stack || e.message))

  let createdWinTunnelID = ''
  const restoreVNC = async () => {
    await request.post('/api/login', { data: { username: 'ssh-admin', password: fixture.admin_password } })
    const detail = await (await request.get(`/api/targets/${fixture.target.id}`)).json()
    if (detail.vnc_enabled || detail.os_type === 'windows' || detail.tunnel_id) {
      await request.put(`/api/targets/${fixture.target.id}`, {
        data: { ...detail, os_type: 'linux', tunnel_id: '', vnc_enabled: false, vnc_host: '', vnc_port: 0 },
      })
    }
    if (createdWinTunnelID) {
      await request.delete(`/api/tunnels/${createdWinTunnelID}`)
      createdWinTunnelID = ''
    }
  }

  await restoreVNC()
  try {
    // 预先创建一个 Windows 类型通道，验证 Windows 终端必须绑定 Win 通道。
    const winTunRes = await request.post('/api/tunnels', { data: { name: 'VNC-Win-Tunnel', os_type: 'windows' } })
    expect(winTunRes.ok()).toBe(true)
    createdWinTunnelID = (await winTunRes.json()).item.id

    await page.goto('/')
    await page.getByLabel('管理员密码').fill(fixture.admin_password)
    await page.getByRole('button', { name: '进入中转台' }).click()
    await expect(page.getByRole('heading', { name: 'SSH 连接', exact: true })).toBeVisible()

    // 1. 未启用 VNC 时，机器页不显示「远程桌面」标签。
    await page.goto('/?window=1&machine=' + encodeURIComponent(fixture.target.id))
    const machine = page.getByRole('main', { name: '终端机器页面' })
    await expect(machine).toBeVisible()
    await expect(machine.locator('[data-vnc-tab]')).toHaveCount(0)

    // 2. 通过目标编辑器切换为 Windows 类型，才显示 Windows 接入教程与 VNC 配置。
    await page.goto('/')
    await expect(page.getByRole('heading', { name: 'SSH 连接', exact: true })).toBeVisible()
    const row = page.locator('article, tr, .target-card, .target-row').filter({ hasText: fixture.target.name }).first()
    await row.getByRole('button', { name: /编辑|设置/ }).first().click()

    // 默认 Linux 类型不显示 VNC 配置和 Windows 教程入口。
    await expect(page.locator('[data-vnc]')).toHaveCount(0)
    await expect(page.locator('[data-open-windows-guide]')).toHaveCount(0)

    // 切换到 Windows 类型后，默认已启用 VNC（折叠收起，参数均为可选），并显示 Windows 接入教程入口。
    await page.locator('[data-os-type-select]').selectOption('windows')
    await page.locator('[data-open-windows-guide]').click()
    const winGuide = page.locator('[data-windows-guide-dialog]')
    await expect(winGuide).toBeVisible()
    await expect(winGuide).toContainText('agent.internal')
    await winGuide.getByRole('button', { name: '关闭' }).first().click()
    await expect(winGuide).toBeHidden()

    await page.getByLabel('Win 通道（必填）').selectOption(createdWinTunnelID)

    const vncSection = page.locator('[data-vnc]')
    await expect(vncSection).toBeVisible()
    await expect(vncSection).toContainText('已启用')
    await vncSection.locator('button.fold-toggle').click()
    await expect(vncSection.getByLabel('启用浏览器远程桌面（noVNC）')).toBeChecked()
    await vncSection.getByLabel('VNC 端口').fill('5901')
    await vncSection.getByLabel('VNC 密码（可选，加密托管）').fill('vnc-secret-8')
    await page.getByRole('button', { name: /保存/ }).first().click()

    await expect.poll(async () => {
      const res = await page.request.get(`/api/targets/${fixture.target.id}`)
      const data = await res.json()
      return { os: data.os_type, tunnel: data.tunnel_id, enabled: data.vnc_enabled, port: data.vnc_port, hasPassword: data.has_vnc_password }
    }).toEqual({ os: 'windows', tunnel: createdWinTunnelID, enabled: true, port: 5901, hasPassword: true })

    // 3. 切回 Linux 后恢复直连，验证机器页切换（为便于 fixture 连接，保留 VNC 开关开启但取消未上线 tunnel）。
    const curDetail = await (await page.request.get(`/api/targets/${fixture.target.id}`)).json()
    await page.request.put(`/api/targets/${fixture.target.id}`, {
      data: { ...curDetail, tunnel_id: '', vnc_enabled: true },
    })

    // 3. 回到机器页，验证「远程桌面」标签出现、点击后发起 VNC WebSocket 并可切换工具栏与返回终端。
    const wsURLs: string[] = []
    page.on('websocket', (ws) => wsURLs.push(ws.url()))

    await page.goto('/?window=1&machine=' + encodeURIComponent(fixture.target.id))
    await machine.locator('.new-terminal-tab-btn').click()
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

    // 4. 在 SSH 连接列表中：通道未安装 VNC 时不显示「VNC 窗口」；已安装/启用 VNC 时「VNC 窗口」按钮显示在「连接终端」之前，点击弹出独立 VNC 新窗口。
    await page.route('**/api/tunnels/options', async (route) => {
      if (route.request().method() !== 'GET') return route.continue()
      const res = await route.fetch()
      const body = await res.json()
      if (Array.isArray(body.items)) {
        body.items = body.items.map((item: Record<string, unknown>) =>
          item.id === createdWinTunnelID ? { ...item, online: true, status: 'online', vnc_installed: false } : item,
        )
      }
      await route.fulfill({ response: res, json: body })
    })
    const boundDetail = await (await page.request.get(`/api/targets/${fixture.target.id}`)).json()
    const putNoVncRes = await page.request.put(`/api/targets/${fixture.target.id}`, {
      data: { ...boundDetail, os_type: 'windows', tunnel_id: createdWinTunnelID, vnc_enabled: true },
    })
    expect(putNoVncRes.ok()).toBe(true)
    await page.goto('/')
    await expect(page.getByRole('heading', { name: 'SSH 连接', exact: true })).toBeVisible()
    const noVncTargetRow = page.locator('article, tr, .target-card, .target-row').filter({ hasText: fixture.target.name }).first()
    await expect(noVncTargetRow.locator('.terminal-button')).toBeVisible()
    await expect(noVncTargetRow.locator('[data-open-target-vnc]')).toHaveCount(0)
    await page.unroute('**/api/tunnels/options')

    const latestDetail = await (await page.request.get(`/api/targets/${fixture.target.id}`)).json()
    const putDirectVncRes = await page.request.put(`/api/targets/${fixture.target.id}`, {
      data: { ...latestDetail, os_type: 'windows', tunnel_id: '', vnc_enabled: true },
    })
    expect(putDirectVncRes.ok()).toBe(true)
    await page.goto('/')
    await expect(page.getByRole('heading', { name: 'SSH 连接', exact: true })).toBeVisible()
    const vncTargetRow = page.locator('article, tr, .target-card, .target-row').filter({ hasText: fixture.target.name }).first()
    const openTargetVncBtn = vncTargetRow.locator('[data-open-target-vnc]')
    await expect(openTargetVncBtn).toBeVisible()
    // 验证「VNC 窗口」按钮位于「连接终端」按钮之前（第一个按钮为 VNC 窗口，第二个按钮为连接终端）。
    const rowActionButtons = vncTargetRow.locator('.row-actions > button')
    await expect(rowActionButtons.nth(0)).toHaveAttribute('data-open-target-vnc', '')
    await expect(rowActionButtons.nth(1)).toHaveClass(/terminal-button/)

    const [targetVncPopup] = await Promise.all([
      page.waitForEvent('popup'),
      openTargetVncBtn.click(),
    ])
    const popupWsURLs: string[] = []
    targetVncPopup.on('websocket', (ws) => popupWsURLs.push(ws.url()))
    await targetVncPopup.waitForLoadState('domcontentloaded')
    await expect(targetVncPopup).toHaveURL(new RegExp(`[?&]vnc=target`))
    await expect(targetVncPopup).toHaveURL(new RegExp(`[?&]machine=${fixture.target.id}`))
    await expect(targetVncPopup.locator('[data-vnc-window]')).toBeVisible()
    await expect(targetVncPopup.locator('[data-vnc-panel]')).toBeVisible()
    await expect(targetVncPopup.locator('[data-open-machine-from-vnc]')).toBeVisible()
    await expect.poll(() => popupWsURLs.some((u) => u.includes(`/api/targets/${fixture.target.id}/vnc`))).toBe(true)
    await targetVncPopup.close()

    // 5. 在穿透/Win通道列表中，在线 Windows 通道显示「VNC 窗口」按钮，点击直接弹出独立通道 VNC 新窗口。
    await page.route('**/api/tunnels', async (route) => {
      if (route.request().method() !== 'GET') return route.continue()
      const res = await route.fetch()
      const body = await res.json()
      if (Array.isArray(body.items)) {
        body.items = body.items.map((item: Record<string, unknown>) =>
          item.id === createdWinTunnelID ? { ...item, online: true, status: 'online' } : item,
        )
      }
      await route.fulfill({ response: res, json: body })
    })
    await page.getByRole('button', { name: '穿透/Win通道' }).click()
    const winTunRow = page.locator('tr').filter({ hasText: 'VNC-Win-Tunnel' }).first()
    const openTunnelVncBtn = winTunRow.locator('[data-open-tunnel-vnc]')
    await expect(openTunnelVncBtn).toBeVisible()

    const [tunnelVncPopup] = await Promise.all([
      page.waitForEvent('popup'),
      openTunnelVncBtn.click(),
    ])
    await tunnelVncPopup.waitForLoadState('domcontentloaded')
    await expect(tunnelVncPopup).toHaveURL(new RegExp(`[?&]vnc=tunnel`))
    await expect(tunnelVncPopup).toHaveURL(new RegExp(`[?&]tunnel=${createdWinTunnelID}`))
    await expect(tunnelVncPopup.locator('[data-vnc-window]')).toBeVisible()
    await expect(tunnelVncPopup.locator('[data-vnc-window]')).toContainText('VNC-Win-Tunnel')
    await expect(tunnelVncPopup.locator('[data-vnc-panel]')).toBeVisible()
    await tunnelVncPopup.close()
    await page.unroute('**/api/tunnels')

    // 6. 绑定通道后进入 WebSSH 页面，验证顶部「通道管理」弹窗可操作通道与 VNC 功能。
    await page.route(`**/api/targets/${fixture.target.id}`, async (route) => {
      if (route.request().method() !== 'GET') return route.continue()
      const res = await route.fetch()
      const body = await res.json()
      await route.fulfill({ response: res, json: { ...body, os_type: 'windows', tunnel_id: createdWinTunnelID, vnc_enabled: true } })
    })
    await page.goto('/?window=1&machine=' + encodeURIComponent(fixture.target.id))
    const tunnelManageBtn = page.locator('[data-open-tunnel-manage]')
    await expect(tunnelManageBtn).toBeVisible()
    await expect(tunnelManageBtn).toHaveText('Win通道管理')
    await tunnelManageBtn.click()
    const tqmDialog = page.locator('[data-tunnel-manage-dialog]')
    await expect(tqmDialog).toBeVisible()
    await expect(tqmDialog).toContainText('VNC-Win-Tunnel')
    await expect(tqmDialog.locator('[data-tqm-vnc-section]')).toBeVisible()
    await expect(tqmDialog.locator('[data-tqm-open-vnc]')).toBeVisible()
    await expect(tqmDialog.locator('[data-tqm-install-vnc]')).toBeVisible()
    await expect(tqmDialog.locator('[data-tqm-uninstall-vnc]')).toBeVisible()
    await tqmDialog.locator('[data-tqm-toggle-commands]').click()
    await expect(tqmDialog.locator('[data-tqm-cmd-tab="install"]')).toHaveAttribute('aria-selected', 'true')
    await expect(tqmDialog.locator('[data-tqm-cmd-code]')).toContainText('-EnableVNC')
    const originSelect = tqmDialog.locator('select[data-tqm-origin-select]')
    await expect(originSelect).toBeVisible()
    const options = await originSelect.locator('option').evaluateAll((els) => els.map((el) => (el as HTMLOptionElement).value))
    if (options.length > 1) {
      await originSelect.selectOption(options[1])
      await expect(tqmDialog.locator('[data-tqm-cmd-code]')).toContainText(options[1])
    }
    await tqmDialog.locator('[data-tqm-cmd-tab="uninstall"]').click()
    await expect(tqmDialog.locator('[data-tqm-cmd-tab="uninstall"]')).toHaveAttribute('aria-selected', 'true')
    await expect(tqmDialog.locator('[data-tqm-cmd-code]')).toContainText('-Uninstall')
    await tqmDialog.getByRole('button', { name: '关闭' }).first().click()
    await expect(tqmDialog).toBeHidden()
    if (options.length > 1) {
      await tunnelManageBtn.click()
      await expect(tqmDialog).toBeVisible()
      await tqmDialog.locator('[data-tqm-toggle-commands]').click()
      await expect(tqmDialog.locator('select[data-tqm-origin-select]')).toHaveValue(options[1])
      await tqmDialog.locator('select[data-tqm-origin-select]').selectOption(options[0])
      await tqmDialog.getByRole('button', { name: '关闭' }).first().click()
      await expect(tqmDialog).toBeHidden()
    }
    await page.unroute(`**/api/targets/${fixture.target.id}`)

    expect(errors).toEqual([])
  } finally {
    await restoreVNC()
  }
})
