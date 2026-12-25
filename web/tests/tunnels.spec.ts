import { test, expect } from '@playwright/test'
import { readFileSync } from 'node:fs'
import { randomUUID } from 'node:crypto'
import { spawn, type ChildProcess } from 'node:child_process'
import { createServer, connect as netConnect } from 'node:net'
import { resolve } from 'node:path'

const agentBin = resolve('../bin/agents/ssh-ai-agent-linux-amd64')

async function reserveFreePort(): Promise<number> {
  return await new Promise((resolvePort, reject) => {
    const srv = createServer()
    srv.once('error', reject)
    srv.listen(0, '127.0.0.1', () => {
      const addr = srv.address()
      const port = typeof addr === 'object' && addr ? addr.port : 0
      srv.close(() => resolvePort(port))
    })
  })
}

async function sendEcho(port: number, text: string): Promise<string> {
  return await new Promise((resolveText, reject) => {
    const sock = netConnect({ host: '127.0.0.1', port })
    const timer = setTimeout(() => {
      sock.destroy()
      reject(new Error('timeout'))
    }, 4000)
    sock.once('error', err => {
      clearTimeout(timer)
      reject(err)
    })
    sock.once('connect', () => sock.write(text))
    sock.once('data', chunk => {
      clearTimeout(timer)
      sock.end()
      resolveText(chunk.toString('utf8'))
    })
  })
}

for (const lang of ['zh-CN', 'en'] as const) {
  test(`reverse tunnel install, live heartbeat status, target binding, and WebSSH (${lang})`, async ({ page, baseURL }) => {
    const fixture = JSON.parse(readFileSync('.test-fixture/connection.json', 'utf8'))
    const target = fixture.multi_target
    const unique = randomUUID().slice(0, 8)
    const tunnelName = `LAN Tunnel ${unique}`
    const machineName = `Tunneled Node ${unique}`
    const errors: string[] = []
    page.on('pageerror', error => errors.push(error.message))

    await page.setViewportSize({ width: 1440, height: 900 })
    await page.request.post('/api/login', { data: { username: 'ssh-admin', password: fixture.admin_password } })
    await page.goto(`/?lang=${lang}`)
    await expect(page.getByRole('heading', { name: lang === 'en' ? 'SSH connections' : 'SSH 连接', exact: true })).toBeVisible()

    let tunnelID = ''
    let createdTargetID = ''
    let agentProc: ChildProcess | null = null

    const stopAgent = async () => {
      if (!agentProc) return
      const proc = agentProc
      agentProc = null
      if (proc.exitCode === null) {
        proc.kill('SIGTERM')
        await new Promise<void>(resolveExit => {
          proc.once('exit', () => resolveExit())
          setTimeout(() => {
            try { proc.kill('SIGKILL') } catch {}
            resolveExit()
          }, 3000)
        })
      }
    }

    try {
      // 1. Open Tunnel / Win workspace and create a tunnel.
      await page.getByRole('button', { name: lang === 'en' ? 'Tunnel / Win' : '穿透/Win通道' }).click()
      const tunnelHeading = page.getByRole('heading', { name: lang === 'en' ? 'Tunnel / Win' : '穿透/Win通道', exact: true })
      await expect(tunnelHeading).toBeVisible()

      await page.locator('[data-open-create-tunnel]').click()
      const createDialog = page.locator('.tunnel-create-dialog')
      await expect(createDialog).toBeVisible()
      await createDialog.getByLabel(lang === 'en' ? 'Tunnel name' : '通道名称', { exact: true }).fill(tunnelName)
      const createResPromise = page.waitForResponse(res => res.request().method() === 'POST' && res.url().endsWith('/api/tunnels'))
      await createDialog.getByRole('button', { name: lang === 'en' ? 'Create tunnel' : '创建通道并获取命令', exact: true }).click()
      const createBody = await (await createResPromise).json()
      await expect(createDialog).not.toBeVisible()
      tunnelID = createBody.item.id
      const token: string = createBody.token
      expect(token).toMatch(/^sgt_/)

      // Install dialog opens showing waiting status, one-click install command, and start/stop/status guide.
      const installDialog = page.locator('.tunnel-install-dialog')
      await expect(installDialog).toBeVisible()
      await expect(installDialog.locator('.tunnel-live-banner')).toContainText(lang === 'en' ? 'Waiting' : '等待接入')
      await expect(installDialog.locator('.tunnel-command-code').first()).toContainText('/api/public/tunnels/install.sh')
      await expect(installDialog.locator('.tunnel-command-code').first()).toContainText(token)
      const serviceGuide = installDialog.locator('.tunnel-service-guide')
      await expect(serviceGuide).toBeVisible()
      await expect(serviceGuide).toContainText(`sudo systemctl status ssh-gateway-tunnel-${tunnelID}`)
      await expect(serviceGuide).toContainText(`sudo systemctl stop ssh-gateway-tunnel-${tunnelID}`)

      // Switch to Windows (PowerShell) tab and verify PowerShell one-click install + service commands.
      await installDialog.locator('[data-install-platform="windows"]').click()
      await expect(installDialog.locator('.tunnel-command-code').first()).toContainText('/api/public/tunnels/install.ps1')
      await expect(installDialog.locator('.tunnel-command-code').first()).toContainText('-EnableSSH')
      await expect(installDialog.locator('.tunnel-command-code').first()).toContainText('-EnableVNC')
      await expect(serviceGuide).toContainText('Get-Service ssh-ai-agent')
      await installDialog.locator('[data-install-platform="linux"]').click()
      await expect(installDialog.locator('.tunnel-command-code').first()).toContainText('/api/public/tunnels/install.sh')
      await expect(serviceGuide).toContainText(`sudo systemctl start ssh-gateway-tunnel-${tunnelID}`)

      // 2. Start the real standalone tunnel agent process and verify the UI flips to Online automatically.
      agentProc = spawn(agentBin, ['-server', baseURL || 'http://127.0.0.1:18080'], {
        env: { ...process.env, SSH_GATEWAY_TUNNEL_TOKEN: token },
        stdio: 'ignore',
      })

      await expect(installDialog.locator('.tunnel-status-pill')).toHaveText(lang === 'en' ? 'Online' : '在线', { timeout: 12000 })
      await installDialog.locator('.dialog-footer').getByRole('button', { name: lang === 'en' ? 'Close' : '关闭', exact: true }).click()
      await expect(installDialog).not.toBeVisible()

      const tunnelRow = page.locator('.tunnel-workspace tbody tr').filter({ hasText: tunnelName })
      await expect(tunnelRow).toContainText(lang === 'en' ? 'Online' : '在线')
      await expect(tunnelRow.locator('.tunnel-index-cell')).toHaveText(/^\d+$/)
      const rowHeight = await tunnelRow.evaluate(el => el.getBoundingClientRect().height)
      expect(rowHeight).toBeLessThanOrEqual(110)

      // Search filter matches by tunnel name / client info and hides non-matching rows.
      const searchInput = page.locator('[data-tunnel-search]')
      await searchInput.fill('__no_such_tunnel_match__')
      await expect(tunnelRow).toHaveCount(0)
      await searchInput.fill(tunnelName)
      await expect(tunnelRow).toHaveCount(1)
      await searchInput.fill('')

      // 2b. Dynamically push a gateway server port down to the agent host and verify real TCP traffic.
      const agentPort = await reserveFreePort()
      const ruleName = `Echo ${unique}`
      await tunnelRow.getByRole('button', { name: lang === 'en' ? 'Port forwards' : '端口下发', exact: true }).click()
      const forwardsDialog = page.locator('.tunnel-forwards-dialog')
      await expect(forwardsDialog).toBeVisible()
      await forwardsDialog.getByLabel(lang === 'en' ? 'Rule name' : '规则名称', { exact: true }).fill(ruleName)
      await forwardsDialog.getByLabel(lang === 'en' ? 'Server target host' : '服务器目标主机', { exact: true }).fill('127.0.0.1')
      await forwardsDialog.getByLabel(lang === 'en' ? 'Server target port' : '服务器目标端口', { exact: true }).fill(String(fixture.mapping_service_port))
      await forwardsDialog.getByLabel(lang === 'en' ? 'Agent listen port' : '内网监听端口', { exact: true }).fill(String(agentPort))
      await forwardsDialog.getByRole('button', { name: lang === 'en' ? 'Add & push' : '添加并下发', exact: true }).click()

      const ruleRow = forwardsDialog.locator('tbody tr').filter({ hasText: ruleName })
      await expect(ruleRow).toContainText(lang === 'en' ? 'Running' : '运行中', { timeout: 8000 })
      expect(await sendEcho(agentPort, 'tunnel-down-ok\n')).toContain('tunnel-down-ok')

      // Disable rule and verify status stops immediately.
      await ruleRow.getByRole('button', { name: lang === 'en' ? 'Disable' : '禁用', exact: true }).click()
      await expect(ruleRow).toContainText(lang === 'en' ? 'Stopped' : '已停用')
      await expect(sendEcho(agentPort, 'should-fail\n')).rejects.toThrow()

      // Delete rule cleanly.
      await ruleRow.getByRole('button', { name: lang === 'en' ? 'Delete' : '删除', exact: true }).click()
      const confirmDelete = page.getByRole('dialog', { name: lang === 'en' ? 'Confirm action' : '确认操作' })
      await expect(confirmDelete.getByRole('button', { name: lang === 'en' ? 'Cancel' : '取消', exact: true })).toBeFocused()
      await confirmDelete.getByRole('button', { name: lang === 'en' ? 'Confirm' : '确认', exact: true }).click()
      await expect(confirmDelete).not.toBeVisible()
      await expect(ruleRow).toHaveCount(0)
      await forwardsDialog.locator('.dialog-footer').getByRole('button', { name: lang === 'en' ? 'Close' : '关闭', exact: true }).click()
      await expect(forwardsDialog).not.toBeVisible()

      // 3. Switch to SSH connections, add a machine selecting this tunnel, probe fingerprint, and save.
      await page.getByRole('button', { name: lang === 'en' ? 'SSH connections' : 'SSH 连接' }).first().click()
      await page.getByRole('button', { name: lang === 'en' ? '＋ Add terminal' : '＋ 添加终端', exact: true }).first().click()
      const editor = page.locator('.target-editor')
      await editor.getByLabel(lang === 'en' ? 'Name' : '名称', { exact: true }).fill(machineName)
      await editor.getByLabel(lang === 'en' ? 'Host IP / Domain' : '主机 IP / 域名').fill(target.host)
      await editor.getByLabel(lang === 'en' ? 'SSH port' : 'SSH 端口').fill(String(target.port))

      const tunnelSelect = editor.getByRole('combobox', { name: lang === 'en' ? 'Tunnel / Win (optional)' : '穿透/Win通道（可选）', exact: true })
      await tunnelSelect.selectOption(tunnelID)

      await editor.getByLabel(lang === 'en' ? 'Target username' : '目标用户名', { exact: true }).fill(target.logins[0].user)
      await editor.getByLabel(lang === 'en' ? 'Target password' : '目标密码', { exact: true }).fill(target.logins[0].target_password)

      const probeReq = page.waitForRequest(req => req.method() === 'POST' && req.url().endsWith('/api/probe'))
      await editor.getByRole('button', { name: lang === 'en' ? 'Read fingerprint' : '读取指纹', exact: true }).click()
      expect((await probeReq).postDataJSON().tunnel_id).toBe(tunnelID)
      await expect(editor.getByLabel(lang === 'en' ? 'Target host fingerprint' : '目标主机指纹')).toHaveValue(target.host_fingerprint)

      const saveRes = page.waitForResponse(res => res.request().method() === 'POST' && res.url().endsWith('/api/targets'))
      await editor.getByRole('button', { name: lang === 'en' ? 'Save connection' : '保存连接', exact: true }).click()
      const saved = await (await saveRes).json()
      createdTargetID = saved.id
      expect(saved.target.tunnel_id).toBe(tunnelID)

      const credDialog = page.getByRole('dialog').filter({
        has: page.getByRole('heading', { name: lang === 'en' ? 'Relay connection details' : '中转连接参数' }),
      })
      await expect(credDialog).toBeVisible()
      await credDialog.getByRole('button', { name: lang === 'en' ? 'Close' : '关闭', exact: true }).click()

      // Verify machine row shows online tunnel badge.
      const machineRow = page.getByRole('row').filter({ hasText: machineName })
      await expect(machineRow.locator('.target-tunnel.online')).toContainText(tunnelName)
      await expect(machineRow.locator('.target-tunnel.online')).toContainText(lang === 'en' ? 'Online' : '在线')

      // 4. Open WebSSH through the reverse tunnel and check ConnectionInfo.
      await page.goto(`/?window=1&machine=${encodeURIComponent(createdTargetID)}&lang=${lang}`)
      const machine = page.locator('.machine-page')
      await expect(machine.locator('.terminal-tab.active i.online')).toBeVisible({ timeout: 15000 })
      await machine.getByRole('button', { name: lang === 'en' ? 'View SSH connection info' : '查看 SSH 连接信息', exact: true }).click()
      const infoDialog = machine.getByRole('dialog', { name: lang === 'en' ? 'SSH connection info' : 'SSH 连接信息' })
      await expect(infoDialog).toContainText(tunnelName)
      await infoDialog.getByRole('button', { name: lang === 'en' ? 'Close connection info' : '关闭连接信息', exact: true }).click()

      // 5. Stop the tunnel agent and verify status flips to Offline automatically.
      await page.goto(`/?lang=${lang}`)
      await stopAgent()
      const offlineRow = page.getByRole('row').filter({ hasText: machineName })
      await expect(offlineRow.locator('.target-tunnel')).toContainText(lang === 'en' ? 'Offline' : '离线', { timeout: 12000 })
      await expect(offlineRow.locator('.target-tunnel.online')).toHaveCount(0)

      expect(errors).toEqual([])
    } finally {
      await stopAgent()
      if (createdTargetID) {
        await page.request.delete(`/api/targets/${encodeURIComponent(createdTargetID)}`, { data: {} })
      }
      if (tunnelID) {
        await page.request.delete(`/api/tunnels/${encodeURIComponent(tunnelID)}`, { data: {} })
      }
    }
  })

  test(`removing running ssh-ai-agent process is required before deleting an online Windows tunnel record (${lang})`, async ({ page, baseURL }) => {
    const fixture = JSON.parse(readFileSync('.test-fixture/connection.json', 'utf8'))
    const unique = randomUUID().slice(0, 8)
    const winTunnelName = `Win Tunnel ${unique}`
    const errors: string[] = []
    page.on('pageerror', error => errors.push(error.message))

    await page.setViewportSize({ width: 1440, height: 900 })
    await page.request.post('/api/login', { data: { username: 'ssh-admin', password: fixture.admin_password } })
    await page.goto(`/?lang=${lang}`)

    let tunnelID = ''
    let agentProc: ChildProcess | null = null

    try {
      await page.getByRole('button', { name: lang === 'en' ? 'Tunnel / Win' : '穿透/Win通道' }).click()
      await page.locator('[data-open-create-tunnel]').click()
      const createDialog = page.locator('.tunnel-create-dialog')
      await expect(createDialog).toBeVisible()
      await createDialog.locator('[data-create-tunnel-os]').selectOption('windows')
      await createDialog.getByLabel(lang === 'en' ? 'Tunnel name' : '通道名称', { exact: true }).fill(winTunnelName)

      const createResPromise = page.waitForResponse(res => res.request().method() === 'POST' && res.url().endsWith('/api/tunnels'))
      await createDialog.getByRole('button', { name: lang === 'en' ? 'Create tunnel' : '创建通道并获取命令', exact: true }).click()
      const createBody = await (await createResPromise).json()
      tunnelID = createBody.item.id
      const token: string = createBody.token

      const installDialog = page.locator('.tunnel-install-dialog')
      await expect(installDialog).toBeVisible()
      await expect(installDialog.locator('.tunnel-command-code').first()).toContainText('-EnableVNC')
      await installDialog.locator('[data-win-install-vnc] input[type="checkbox"]').uncheck()
      await expect(installDialog.locator('.tunnel-command-code').first()).not.toContainText('-EnableVNC')
      await installDialog.locator('[data-win-install-vnc] input[type="checkbox"]').check()
      await expect(installDialog.locator('.tunnel-command-code').first()).toContainText('-EnableVNC')

      await installDialog.locator('details.tunnel-advanced-commands > summary').click()
      await expect(installDialog.locator('[data-uninstall-command-code]')).toContainText('taskkill.exe /F /IM ssh-ai-agent.exe')
      await expect(installDialog.locator('[data-uninstall-command-code]')).toContainText('-Uninstall -UninstallVNC')
      await installDialog.locator('[data-win-uninstall-vnc] input[type="checkbox"]').uncheck()
      await expect(installDialog.locator('[data-uninstall-command-code]')).toContainText('-Uninstall -KeepVNC')
      await expect(installDialog.locator('[data-uninstall-command-code]')).not.toContainText('tvnserver')

      // Switch Windows command shell to CMD and verify install, service guide, and uninstall commands switch to pure CMD syntax and respect VNC toggles.
      await installDialog.locator('[data-win-install-shell="cmd"]').click()
      await expect(installDialog.locator('.tunnel-command-code').first()).toContainText('curl.exe -fsSL')
      await expect(installDialog.locator('.tunnel-command-code').first()).toContainText('-EnableVNC')
      await expect(installDialog.locator('.tunnel-service-guide')).toContainText('sc.exe query ssh-ai-agent')
      await expect(installDialog.locator('[data-uninstall-command-code]')).toContainText('rmdir /s /q "%ProgramData%\\SSHGatewayTunnel"')
      await expect(installDialog.locator('[data-uninstall-command-code]')).not.toContainText('tvnserver')
      await expect(installDialog.locator('[data-uninstall-command-code]')).not.toContainText('$env:ProgramData')
      await installDialog.locator('[data-win-uninstall-vnc] input[type="checkbox"]').check()
      await expect(installDialog.locator('[data-uninstall-command-code]')).toContainText('tvnserver')
      await installDialog.locator('[data-win-uninstall-shell="powershell"]').click()
      await expect(installDialog.locator('.tunnel-command-code').first()).toContainText('irm -Headers')
      await expect(installDialog.locator('[data-uninstall-command-code]')).toContainText('-Uninstall -UninstallVNC')

      agentProc = spawn(agentBin, ['-server', baseURL || 'http://127.0.0.1:18080'], {
        env: { ...process.env, SSH_GATEWAY_TUNNEL_TOKEN: token },
        stdio: 'ignore',
      })
      const exitPromise = new Promise<number | null>((resolveExit, rejectExit) => {
        agentProc!.once('exit', code => resolveExit(code))
        setTimeout(() => rejectExit(new Error('ssh-ai-agent did not exit after uninstall-agent command')), 12000)
      })

      await expect(installDialog.locator('.tunnel-status-pill')).toHaveText(lang === 'en' ? 'Online' : '在线', { timeout: 12000 })
      await installDialog.locator('.dialog-footer').getByRole('button', { name: lang === 'en' ? 'Close' : '关闭', exact: true }).click()
      await expect(installDialog).not.toBeVisible()

      // Backend rejects direct record deletion while client is still online.
      const blockedDeleteRes = await page.request.delete(`/api/tunnels/${encodeURIComponent(tunnelID)}`, { data: {} })
      expect(blockedDeleteRes.status()).toBe(409)

      const tunnelRow = page.locator('.tunnel-workspace tbody tr').filter({ hasText: winTunnelName })
      await expect(tunnelRow).toContainText(lang === 'en' ? 'Online' : '在线')
      // Agent started without VNC installed: VNC button must not appear in the tunnel list row.
      await expect(tunnelRow.locator('[data-open-tunnel-vnc]')).toHaveCount(0)
      await tunnelRow.locator('[data-open-tunnel-manage]').click()

      const manageDialog = page.locator('[data-tunnel-manage-dialog]')
      await expect(manageDialog).toBeVisible()

      // Verify PowerShell / CMD toggle and VNC install/uninstall toggles inside Quick Manage Dialog.
      await manageDialog.locator('[data-tqm-toggle-commands]').click()
      await expect(manageDialog.locator('[data-tqm-cmd-code]')).toContainText('irm -Headers')
      await expect(manageDialog.locator('[data-tqm-cmd-code]')).toContainText('-EnableVNC')
      await manageDialog.locator('[data-tqm-cmd-install-vnc] input[type="checkbox"]').uncheck()
      await expect(manageDialog.locator('[data-tqm-cmd-code]')).not.toContainText('-EnableVNC')
      await manageDialog.locator('[data-tqm-shell="cmd"]').click()
      await expect(manageDialog.locator('[data-tqm-cmd-code]')).toContainText('curl.exe -fsSL')
      await expect(manageDialog.locator('[data-tqm-cmd-code]')).not.toContainText('-EnableVNC')
      await manageDialog.locator('[data-tqm-cmd-install-vnc] input[type="checkbox"]').check()
      await expect(manageDialog.locator('[data-tqm-cmd-code]')).toContainText('-EnableVNC')

      await manageDialog.locator('[data-tqm-cmd-tab="uninstall"]').click()
      await expect(manageDialog.locator('[data-tqm-cmd-code]')).toContainText('rmdir /s /q "%ProgramData%\\SSHGatewayTunnel"')
      await expect(manageDialog.locator('[data-tqm-cmd-code]')).toContainText('tvnserver')
      await manageDialog.locator('[data-tqm-cmd-uninstall-vnc] input[type="checkbox"]').uncheck()
      await expect(manageDialog.locator('[data-tqm-cmd-code]')).not.toContainText('tvnserver')
      await manageDialog.locator('[data-tqm-shell="powershell"]').click()
      await expect(manageDialog.locator('[data-tqm-cmd-code]')).toContainText('-Uninstall -KeepVNC')
      await manageDialog.locator('[data-tqm-cmd-uninstall-vnc] input[type="checkbox"]').check()
      await expect(manageDialog.locator('[data-tqm-cmd-code]')).toContainText('-Uninstall -UninstallVNC')

      // Record delete button is disabled while client is online; "Remove running process" button is enabled.
      await expect(manageDialog.locator('[data-tqm-delete]')).toBeDisabled()
      await expect(manageDialog.locator('[data-tqm-delete-online-hint]')).toBeVisible()
      await expect(manageDialog.locator('[data-tqm-uninstall-agent]')).toBeEnabled()

      // Step 1: Click "Remove running process", uncheck "Also uninstall TightVNC", and confirm.
      await manageDialog.locator('[data-tqm-uninstall-agent]').click()
      const confirmUninstall = page.getByRole('dialog', { name: lang === 'en' ? 'Confirm action' : '确认操作' })
      await expect(confirmUninstall).toContainText('ssh-ai-agent')
      const vncCheck = confirmUninstall.locator('[data-confirm-checkbox] input[type="checkbox"]')
      await expect(vncCheck).toBeChecked()
      await vncCheck.uncheck()
      const uninstallReqPromise = page.waitForRequest(req => req.method() === 'POST' && req.url().endsWith(`/api/tunnels/${encodeURIComponent(tunnelID)}/uninstall-agent`))
      await confirmUninstall.getByRole('button', { name: lang === 'en' ? 'Confirm' : '确认', exact: true }).click()
      const uninstallReq = await uninstallReqPromise
      expect(uninstallReq.postDataJSON()).toEqual({ uninstall_vnc: false })

      const exitCode = await exitPromise
      expect(exitCode).toBe(0)
      agentProc = null

      // Step 2: Once client disconnects and stays offline, record delete button unlocks automatically.
      await expect(manageDialog.locator('.tqm-status-pill')).toContainText(lang === 'en' ? 'Offline' : '离线', { timeout: 12000 })
      await expect(manageDialog.locator('[data-tqm-uninstall-agent]')).toHaveCount(0)
      await expect(manageDialog.locator('[data-tqm-delete-online-hint]')).toHaveCount(0)
      await expect(manageDialog.locator('[data-tqm-delete]')).toBeEnabled()

      // Step 3: Delete the entire tunnel record now that the client is offline.
      await manageDialog.locator('[data-tqm-delete]').click()
      const confirmDelete = page.getByRole('dialog', { name: lang === 'en' ? 'Confirm action' : '确认操作' })
      await confirmDelete.getByRole('button', { name: lang === 'en' ? 'Confirm' : '确认', exact: true }).click()

      tunnelID = ''
      await expect(manageDialog).not.toBeVisible()
      await expect(tunnelRow).toHaveCount(0)
      expect(errors).toEqual([])
    } finally {
      if (agentProc && agentProc.exitCode === null) {
        try { agentProc.kill('SIGKILL') } catch {}
      }
      if (tunnelID) {
        await page.request.delete(`/api/tunnels/${encodeURIComponent(tunnelID)}`, { data: {} }).catch(() => {})
      }
    }
  })
}
