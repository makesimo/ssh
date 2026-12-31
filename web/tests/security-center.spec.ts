import { test, expect } from '@playwright/test'
import { readFileSync } from 'node:fs'
import http from 'node:http'
import net from 'node:net'

function startMockSMTPServer() {
  const emails: string[] = []
  const server = net.createServer(socket => {
    let inData = false
    let dataBuf = ''
    let lineBuf = ''
    socket.write('220 127.0.0.1 ESMTP MockPlaywrightSMTP\r\n')
    socket.on('data', chunk => {
      lineBuf += chunk.toString('utf8')
      let idx: number
      while ((idx = lineBuf.indexOf('\n')) !== -1) {
        const rawLine = lineBuf.slice(0, idx)
        lineBuf = lineBuf.slice(idx + 1)
        const trimmed = rawLine.replace(/\r$/, '')
        if (inData) {
          if (trimmed === '.') {
            inData = false
            emails.push(dataBuf)
            dataBuf = ''
            socket.write('250 2.0.0 Queued\r\n')
          } else {
            dataBuf += trimmed + '\n'
          }
          continue
        }
        const upper = trimmed.toUpperCase()
        if (upper.startsWith('EHLO') || upper.startsWith('HELO')) {
          socket.write('250-127.0.0.1\r\n250 AUTH PLAIN LOGIN\r\n')
        } else if (upper.startsWith('AUTH ')) {
          socket.write('235 2.7.0 Authentication successful\r\n')
        } else if (upper.startsWith('MAIL FROM:') || upper.startsWith('RCPT TO:')) {
          socket.write('250 Ok\r\n')
        } else if (upper === 'DATA') {
          inData = true
          socket.write('354 End data with <CR><LF>.<CR><LF>\r\n')
        } else if (upper === 'QUIT') {
          socket.write('221 Bye\r\n')
          socket.end()
        } else {
          socket.write('250 Ok\r\n')
        }
      }
    })
  })
  return new Promise<{ port: number; emails: string[]; close: () => Promise<void> }>(resolve => {
    server.listen(0, '127.0.0.1', () => {
      const addr = server.address() as { port: number }
      resolve({
        port: addr.port,
        emails,
        close: () => new Promise<void>(done => server.close(() => done())),
      })
    })
  })
}

function startMockSecurityFeedsAndLLM() {
  const webhooks: Array<{ event: string; body: string }> = []
  const server = http.createServer((req, res) => {
    const chunks: Buffer[] = []
    req.on('data', c => chunks.push(c))
    req.on('end', () => {
      const rawBody = Buffer.concat(chunks).toString('utf8')
      res.writeHead(200, { 'Content-Type': 'application/json' })

      if (req.url === '/osv/v1/querybatch') {
        const parsed = JSON.parse(rawBody || '{}')
        const queries = Array.isArray(parsed.queries) ? parsed.queries : []
        const results = queries.map((q: { package?: { name?: string }; version?: string }) => {
          if (q.package?.name === 'openssh-server' && q.version && q.version.includes('8.9p1')) {
            return {
              vulns: [
                {
                  id: 'UBUNTU-CVE-2024-6387',
                  summary: 'OpenSSH regreSSHion remote code execution',
                  details: 'Signal race condition in OpenSSH server.',
                  aliases: ['CVE-2024-6387'],
                  severity: [{ type: 'CVSS_V3', score: '8.1' }],
                  affected: [
                    {
                      package: { name: 'openssh-server', ecosystem: 'Ubuntu' },
                      ranges: [{ type: 'ECOSYSTEM', events: [{ introduced: '0' }, { fixed: '1:9.8p1-1' }] }],
                    },
                  ],
                },
              ],
            }
          }
          return { vulns: [] }
        })
        res.end(JSON.stringify({ results }))
        return
      }

      if (req.url === '/cisa/kev.json') {
        const today = new Date().toISOString().slice(0, 10)
        const tenDaysAgo = new Date(Date.now() - 10 * 86400 * 1000).toISOString().slice(0, 10)
        res.end(
          JSON.stringify({
            vulnerabilities: [
              {
                cveID: 'CVE-2024-6387',
                vendorProject: 'OpenBSD',
                product: 'OpenSSH',
                vulnerabilityName: 'OpenSSH regreSSHion Vulnerability',
                shortDescription: 'OpenSSH signal handler race condition.',
                requiredAction: 'Upgrade OpenSSH server package.',
                dateAdded: today,
                dueDate: today,
              },
              {
                cveID: 'CVE-2025-1001',
                vendorProject: 'OpenSSL',
                product: 'OpenSSL',
                vulnerabilityName: 'OpenSSL TLS Memory Corruption',
                shortDescription: 'Memory corruption in TLS handshake.',
                requiredAction: 'Upgrade OpenSSL to latest patched release.',
                dateAdded: tenDaysAgo,
                dueDate: today,
              },
            ],
          }),
        )
        return
      }

      if (req.url?.startsWith('/llm/')) {
        const parsed = JSON.parse(rawBody || '{}')
        const lastMsg = parsed.messages?.[parsed.messages.length - 1]?.content || ''
        if (String(lastMsg).includes('"command"')) {
          res.end(
            JSON.stringify({
              choices: [
                {
                  message: {
                    role: 'assistant',
                    content: JSON.stringify({
                      command: 'DEBIAN_FRONTEND=noninteractive apt-get install --only-upgrade -y openssh-server',
                      explanation: 'Upgrade openssh-server to 1:9.8p1-1 safely.',
                    }),
                  },
                },
              ],
            }),
          )
          return
        }
        res.end(
          JSON.stringify({
            choices: [
              {
                message: {
                  role: 'assistant',
                  content: '【AI 风险研判】CVE-2024-6387（regreSSHion）属于 CISA KEV 在野利用高危漏洞，影响当前 Ubuntu 主机 openssh-server 1:8.9p1，建议立即确认执行定向升级至 1:9.8p1-1（升级过程平滑重载 sshd，不中断现有会话）。',
                },
              },
            ],
          }),
        )
        return
      }

      if (req.url?.startsWith('/webhook/alert')) {
        webhooks.push({
          event: String(req.headers['x-ssh-gateway-event'] || ''),
          body: rawBody,
        })
        res.end(JSON.stringify({ errcode: 0, errmsg: 'ok' }))
        return
      }

      res.end(JSON.stringify({ rules: [] }))
    })
  })

  return new Promise<{ url: string; webhooks: Array<{ event: string; body: string }>; close: () => Promise<void> }>(resolve => {
    server.listen(0, '127.0.0.1', () => {
      const addr = server.address() as { port: number }
      resolve({
        url: `http://127.0.0.1:${addr.port}`,
        webhooks,
        close: () => new Promise<void>(done => server.close(() => done())),
      })
    })
  })
}

test('Security Center: feeds sync, scheduled policy, notifications (Webhook/SMTP/dedup/nav badge), inspection, AI triage, confirmed auto-fix & i18n', async ({ page }) => {
  const fixture = JSON.parse(readFileSync('.test-fixture/connection.json', 'utf8'))
  const mock = await startMockSecurityFeedsAndLLM()
  const mockSMTP = await startMockSMTPServer()
  const pageErrors: string[] = []
  page.on('pageerror', err => pageErrors.push(err.message))

  try {
    await page.setViewportSize({ width: 1440, height: 900 })
    await page.request.post('/api/login', {
      data: { username: 'ssh-admin', password: fixture.admin_password },
    })

    // Configure mock LLM for AI triage in Security Center
    const aiRes = await page.request.put('/api/ai/settings', {
      data: {
        engine_mode: 'builtin',
        pi_path: '',
        deny_list: ['~/.ssh/id_*', '/etc/shadow'],
        models: [
          {
            id: 'sec-e2e-llm',
            name: 'Sec E2E Model',
            protocol: 'openai-compat',
            model: 'gpt-4o-mini',
            api_url: `${mock.url}/llm/v1`,
            api_key: 'sk-fictional-sec-e2e',
            supports_thinking: false,
          },
        ],
      },
    })
    expect(aiRes.ok()).toBeTruthy()

    // Point built-in OSV & CISA KEV sources to local mock server so test is 100% hermetic
    await page.request.put('/api/security-center/sources/osv', {
      data: {
        name: 'OSV.dev 系统包漏洞库',
        kind: 'osv',
        url: `${mock.url}/osv/v1/querybatch`,
        enabled: true,
      },
    })
    await page.request.put('/api/security-center/sources/cisa-kev', {
      data: {
        name: 'CISA KEV 高危在野利用目录',
        kind: 'cisa_kev',
        url: `${mock.url}/cisa/kev.json`,
        enabled: true,
      },
    })

    await page.addInitScript(() => {
      if (localStorage.getItem('ssh-gateway:sidebar-collapsed') === null) {
        localStorage.setItem('ssh-gateway:sidebar-collapsed', 'false')
      }
    })
    await page.goto('/?lang=zh-CN')
    await page.locator('#workspace-sidebar .nav-item[aria-label="安全中心"]').click()
    await expect(page.getByRole('heading', { name: '安全中心', exact: true })).toBeVisible()
    await expect(page).toHaveTitle('安全中心 · SSH Gateway')

    // 0. Before target scope is configured, unconfigured prompt banner MUST be shown and clicking Inspect Now opens streamlined Scope dialog (presets visible, advanced collapsed by default)
    await expect(page.locator('[data-scope-unconfigured-banner]')).toBeVisible()
    await page.locator('[data-run-security-inspect]').click()
    const scopeDialog = page.locator('[data-scope-dialog]')
    await expect(scopeDialog).toBeVisible()
    await expect(scopeDialog.locator('[data-scope-preset="standard"]')).toHaveClass(/active/)
    await expect(scopeDialog.locator('[data-scope-advanced-panel]')).toHaveCount(0)
    await page.screenshot({ path: 'test-results/security-center-scope.png' })
    // Explicitly select the fixture SSH target + Gateway baseline, expand advanced options to set concurrency=8
    await scopeDialog.locator(`[data-scope-target-id="${fixture.target.id}"]`).check()
    await scopeDialog.locator('[data-toggle-scope-advanced]').click()
    await expect(scopeDialog.locator('[data-scope-advanced-panel]')).toBeVisible()
    await scopeDialog.locator('[data-scope-concurrency]').fill('8')
    await scopeDialog.locator('[data-save-scope]').click()
    await expect(scopeDialog).not.toBeVisible()
    await expect(page.locator('[data-scope-unconfigured-banner]')).toHaveCount(0)
    await expect(page.locator('[data-scope-summary-bar]')).toBeVisible()
    await expect(page.locator('[data-scope-summary-bar]')).toContainText('并发 8 路')
    await expect(page.locator('[data-scope-summary-bar]')).toContainText('标准巡检')

    // 1. Switch to Vulnerability Feeds tab, sync CISA KEV & OSV, check daily/monthly added stats & browsable catalog, and add custom JSON rule
    await page.locator('[data-sec-tab="sources"]').click()
    const osvRow = page.locator('tr[data-source-id="osv"]')
    await osvRow.locator('[data-sync-source]').click()
    const kevRow = page.locator('tr[data-source-id="cisa-kev"]')
    await expect(kevRow).toBeVisible()
    await kevRow.locator('[data-sync-source]').click()
    await expect(kevRow).toContainText('已同步 2 条目')
    await expect(kevRow).toContainText('日增 +1 · 月增 +2')
    await expect(page.locator('[data-intel-daily-count]')).toContainText('+1')
    await expect(page.locator('[data-intel-monthly-count]')).toContainText('+2')

    // Browse CISA KEV intel catalog, verify Chinese default summary + Intel Detail Dialog & AI translation
    await kevRow.locator('[data-browse-source]').click()
    await expect(page.locator('[data-intel-catalog]')).toContainText('CVE-2024-6387')
    await expect(page.locator('[data-intel-catalog]')).toContainText('CVE-2025-1001')
    await expect(page.locator('[data-intel-catalog] nav.pagination')).toBeVisible()
    const intelColMetrics = await page.locator('[data-intel-catalog] .sec-intel-table').evaluate((table) => {
      const sev = table.querySelector<HTMLElement>('thead .sec-intel-sev-col')
      const title = table.querySelector<HTMLElement>('thead .sec-intel-title-col')
      const dateCells = Array.from(table.querySelectorAll<HTMLElement>('tbody .sec-intel-date-col'))
      const dateOverflow = dateCells.some((cell) => cell.scrollWidth > cell.clientWidth + 1)
      return {
        sev: sev ? Math.round(sev.getBoundingClientRect().width) : 0,
        title: title ? Math.round(title.getBoundingClientRect().width) : 0,
        dateOverflow,
      }
    })
    expect(intelColMetrics.sev).toBeGreaterThan(0)
    expect(intelColMetrics.sev).toBeLessThanOrEqual(110)
    expect(intelColMetrics.title).toBeGreaterThanOrEqual(300)
    expect(intelColMetrics.title).toBeGreaterThan(intelColMetrics.sev * 3)
    expect(intelColMetrics.dateOverflow).toBe(false)
    await page.locator('[data-intel-item="CVE-2024-6387"] [data-open-intel-detail]').click()
    const intelDetailDlg = page.locator('[data-intel-detail-dialog]')
    await expect(intelDetailDlg).toBeVisible()
    await intelDetailDlg.locator('[data-intel-ai-translate]').click()
    await expect(intelDetailDlg.locator('[data-intel-ai-text]')).toContainText('CVE-2024-6387')
    await page.mouse.click(8, 8)
    await expect(intelDetailDlg).toBeHidden()

    await page.locator('[data-add-security-source]').click()
    const srcDialog = page.getByRole('dialog', { name: '添加自定义安全源' })
    await expect(srcDialog).toBeVisible()
    await srcDialog.getByLabel('安全源名称').fill('企业内网端口与基线规则源')
    const customRules = JSON.stringify([
      {
        id: 'E2E-CUSTOM-PORT22',
        title: 'SSH 22 端口开放审计规则',
        severity: 'low',
        os: 'linux',
        target_field: 'ports',
        match_regex: ':22\\b',
        fix_explanation: '确认仅允许跳板机网段访问 22 端口',
      },
    ])
    await srcDialog.locator('#sec-custom-rules-json').fill(customRules)
    await srcDialog.locator('[data-save-security-source]').click()
    await expect(srcDialog).not.toBeVisible()
    await expect(page.locator('.security-workspace table').first()).toContainText('企业内网端口与基线规则源')
    await page.screenshot({ path: 'test-results/security-center-sources.png', fullPage: true })

    // 2. Switch to Policies tab and create an enabled scheduled policy
    await page.locator('[data-sec-tab="policies"]').click()
    await page.locator('[data-add-security-policy]').click()
    const polDialog = page.getByRole('dialog', { name: '新建自动巡检策略' })
    await expect(polDialog).toBeVisible()
    await polDialog.getByLabel('策略名称').fill('核心主机每 6 小时自动巡检')
    await polDialog.locator('[data-save-security-policy]').click()
    await expect(polDialog).not.toBeVisible()
    await expect(page.locator('.security-workspace table').first()).toContainText('核心主机每 6 小时自动巡检')

    // 2.5 Switch to Notifications tab: disabled channel forms are collapsed by default; enabling reveals fields
    await page.locator('[data-sec-tab="notifications"]').click()
    await expect(page.locator('[data-webhook-url]')).toHaveCount(0)
    await expect(page.locator('[data-smtp-host]')).toHaveCount(0)
    await page.locator('[data-webhook-enabled]').check()
    await page.locator('[data-webhook-provider]').selectOption('wecom')
    await page.locator('[data-webhook-url]').fill(`${mock.url}/webhook/alert?key=fictional-wecom-bot`)
    await page.locator('[data-test-webhook]').click()
    await expect(page.locator('.security-workspace > .notice')).toContainText('Webhook 测试通知发送成功')
    expect(mock.webhooks.length).toBe(1)
    expect(mock.webhooks[0].event).toBe('test')

    await page.locator('[data-smtp-enabled]').check()
    await page.locator('[data-smtp-host]').fill('127.0.0.1')
    await page.locator('[data-smtp-tls]').selectOption('none')
    await page.locator('[data-smtp-port]').fill(String(mockSMTP.port))
    await page.locator('[data-smtp-username]').fill('sec-alert@example.test')
    await page.locator('[data-smtp-password]').fill('fictional-smtp-app-token')
    await page.locator('[data-smtp-from]').fill('SSH Gateway <sec-alert@example.test>')
    await page.locator('[data-smtp-to]').fill('secops@example.test, admin@example.test')
    await page.locator('[data-test-smtp]').click()
    await expect(page.locator('.security-workspace > .notice')).toContainText('SMTP 测试邮件发送成功')
    expect(mockSMTP.emails.length).toBe(1)

    await page.locator('[data-save-notifications]').click()
    await expect(page.locator('.security-workspace > .notice')).toContainText('安全中心通知配置已保存')
    await expect(page.locator('[data-notify-enabled-summary]')).toContainText('2')

    // 3. Trigger Immediate Inspection and verify progress card + detected vulnerabilities + real-time sidebar risk badge + Webhook & SMTP alerts!
    await page.locator('[data-run-security-inspect]').click()
    await expect(page.locator('[data-sec-tab="findings"]')).toHaveAttribute('aria-selected', 'true')
    await expect(page.locator('[data-inspect-progress-card]')).toBeVisible()
    await expect(page.locator('[data-inspect-progress-card]')).toContainText('2 / 2')
    await expect(page.locator('[data-open-latest-report]')).toBeVisible()
    await page.locator('[data-open-latest-report]').click()
    const reportDialog = page.locator('[data-run-report-dialog]')
    await expect(reportDialog).toBeVisible()
    await expect(reportDialog.locator('[data-report-asset="gateway"]')).toBeVisible()
    await expect(reportDialog.locator(`[data-report-asset="${fixture.target.id}"]`)).toBeVisible()
    await expect(reportDialog.locator(`[data-audit-check="${fixture.target.id}:osv_packages"]`)).toContainText('Ubuntu:22.04:LTS')
    await expect(reportDialog.locator(`[data-audit-check="${fixture.target.id}:account_baseline"]`)).toHaveAttribute('data-audit-status', 'warning')
    await page.screenshot({ path: 'test-results/security-center-audit-report.png' })
    await reportDialog.locator('.close-button').click()
    await expect(reportDialog).not.toBeVisible()
    await page.locator('[data-toggle-progress-logs]').click()
    await expect(page.locator('[data-progress-logs]')).toContainText('已完成')
    await page.locator('[data-toggle-progress-logs]').click()
    await expect(page.locator('[data-progress-logs]')).toHaveCount(0)

    const navBadge = page.locator('#workspace-sidebar [data-security-nav-badge]')
    await expect(navBadge).toBeVisible()
    await expect(navBadge).toHaveClass(/nav-count-danger/)
    const initialBadgeCount = Number(await navBadge.textContent())
    expect(initialBadgeCount).toBeGreaterThanOrEqual(3)

    // Both Webhook and SMTP should have received the new Critical/High/KEV risk alert (total 2 deliveries each: 1 test + 1 risk_alert)
    expect(mock.webhooks.length).toBe(2)
    expect(mock.webhooks[1].event).toBe('risk_alert')
    expect(mock.webhooks[1].body).toContain('UBUNTU-CVE-2024-6387')
    expect(mockSMTP.emails.length).toBe(2)
    expect(mockSMTP.emails[1]).toContain('UBUNTU-CVE-2024-6387')

    // Run inspection a second time immediately -> state_change dedup MUST suppress duplicate notifications!
    await page.locator('.security-workspace > .notice button').click()
    await expect(page.locator('.security-workspace > .notice')).toHaveCount(0)
    await page.locator('[data-run-security-inspect]').click()
    await expect(page.locator('.security-workspace > .notice')).toContainText('巡检已完成')
    expect(mock.webhooks.length).toBe(2)
    expect(mockSMTP.emails.length).toBe(2)

    // Check Notification Delivery History table & capture screenshot
    await page.locator('[data-sec-tab="notifications"]').click()
    await expect(page.locator('.sec-notify-history-table')).toContainText('风险发现告警')
    await expect(page.locator('.sec-notify-history-table')).toContainText('已送达')
    await page.screenshot({ path: 'test-results/security-center-notifications.png', fullPage: true })
    await page.locator('[data-sec-tab="findings"]').click()
    // Dismiss transient inspect notice for clean steady-state view
    if ((await page.locator('.security-workspace > .notice button').count()) > 0) {
      await page.locator('.security-workspace > .notice button').click()
    }

    // 3.5 Verify default "By Package" (按软件聚合) grouped view, inline CVE expansion, & Global Consolidated Plan Dialog
    await expect(page.locator('[data-view-mode="grouped"]')).toHaveClass(/active/)
    const sshPkgRow = page.locator('tr[data-pkg-name="openssh-server"]')
    const sslPkgRow = page.locator('tr[data-pkg-name="openssl"]')
    await expect(sshPkgRow).toBeVisible()
    await expect(sshPkgRow).toContainText('KEV')
    await expect(sshPkgRow).toContainText('含 1 个漏洞')
    await expect(sslPkgRow).toBeVisible()
    await expect(page.locator('tr[data-vuln-id="SSH-BASE-EMPTY-PASS"]')).toBeVisible()

    // Expand inline CVE sub-list for openssh-server
    await sshPkgRow.locator('[data-toggle-group-cves]').click()
    await expect(page.locator('[data-sub-vuln-id="UBUNTU-CVE-2024-6387"]')).toBeVisible()
    await page.screenshot({ path: 'test-results/security-center-findings.png' })
    await sshPkgRow.locator('[data-toggle-group-cves]').click()

    // Open Global Consolidated Remediation Plan dialog & verify merged single-pass upgrade command
    await page.locator('[data-open-global-plan]').click()
    const planDialog = page.locator('[data-consolidated-dialog]')
    await expect(planDialog).toBeVisible()
    await expect(planDialog.locator('[data-consolidated-cmd]').first()).toHaveValue(/openssh-server openssl/)
    await expect(planDialog.locator('[data-execute-consolidated-fix]')).toBeDisabled()
    await page.screenshot({ path: 'test-results/security-center-global-plan.png' })
    await planDialog.locator('.close-button').click()
    await expect(planDialog).not.toBeVisible()

    // Switch to CVE Detail view and verify detail-level filters & pagination
    await page.locator('[data-view-mode="detail"]').click()
    await expect(page.locator('[data-view-mode="detail"]')).toHaveClass(/active/)

    const kevVulnRow = page.locator('tr[data-vuln-id="UBUNTU-CVE-2024-6387"]')
    await expect(kevVulnRow).toBeVisible()
    await expect(kevVulnRow).toContainText('KEV')
    await expect(kevVulnRow).toContainText('openssh-server')
    // Verify Chinese summary & explanation are displayed WITHOUT English "原文：" prefix, and default Pagination is visible
    await expect(kevVulnRow).toContainText('远程代码执行（RCE）漏洞')
    await expect(kevVulnRow).toContainText('官方已发布修复版本')
    await expect(kevVulnRow).not.toContainText('原文：')
    await expect(page.locator('.security-workspace nav.pagination')).toBeVisible()
    // Verify Severity column is compact (no excessive whitespace on left)
    const sevColBox = await page.locator('.sec-findings-table th.sec-sev-col').boundingBox()
    expect(sevColBox!.width).toBeLessThanOrEqual(140)

    // Verify top stat card click-to-filter (KEV card -> filters to KEV only & shows active chip, click again -> resets)
    await page.locator('[data-stat-kev]').click()
    await expect(kevVulnRow).toBeVisible()
    await expect(page.locator('tr[data-vuln-id="SSH-BASE-EMPTY-PASS"]')).toHaveCount(0)
    await expect(page.locator('[data-active-filters-bar] [data-filter-chip="kev"]')).toBeVisible()
    await page.locator('[data-stat-kev]').click()
    await expect(page.locator('tr[data-vuln-id="SSH-BASE-EMPTY-PASS"]')).toBeVisible()

    // Verify unified asset selector + collapsible secondary filters & URL query sync
    await expect(page.locator('[data-more-filters-panel]')).toHaveCount(0)
    await page.locator('[data-filter-asset]').selectOption(`asset:target:${fixture.target.id}`)
    await expect(page.locator('[data-filter-chip="asset"]')).toBeVisible()
    await expect(kevVulnRow).toBeVisible()
    await expect(page.url()).toContain(`sec_asset=${fixture.target.id}`)

    // Expand secondary filters to filter by category (baseline vs all), then reset all filters cleanly
    await page.locator('[data-toggle-more-filters]').click()
    await expect(page.locator('[data-more-filters-panel]')).toBeVisible()
    await page.locator('[data-filter-category]').selectOption('baseline')
    await expect(kevVulnRow).toHaveCount(0)
    await expect(page.locator('tr[data-vuln-id="SSH-BASE-EMPTY-PASS"]')).toBeVisible()
    await page.locator('[data-reset-filters-bar]').click()
    await expect(page.locator('[data-active-filters-bar]')).toHaveCount(0)
    await expect(kevVulnRow).toBeVisible()
    await page.locator('[data-toggle-more-filters]').click()
    await expect(page.locator('[data-more-filters-panel]')).toHaveCount(0)

    const sshBaseRow = page.locator('tr[data-vuln-id="SSH-BASE-EMPTY-PASS"]')
    await expect(sshBaseRow).toBeVisible()

    // Capture Policies & Runs history after inspection has recorded a run, and verify historical report opens cleanly
    await page.locator('[data-sec-tab="policies"]').click()
    await expect(page.locator('.security-workspace table').nth(1)).toContainText('手动触发')
    await expect(page.locator('[data-open-run-report]').first()).toBeVisible()
    await page.screenshot({ path: 'test-results/security-center-policies.png' })
    await page.locator('[data-sec-tab="findings"]').click()

    // 4. Click directly on vulnerability title in list to open Remediation Dialog, verify official online advisory link inside dialog, confirm & auto-fix!
    await expect(kevVulnRow.locator('[data-finding-discovered]')).toContainText('发现：')
    await kevVulnRow.locator('[data-open-finding-title]').click()
    const detailDialog = page.getByRole('dialog', { name: '风险详情与确认自动修复' })
    await expect(detailDialog).toBeVisible()
    await expect(detailDialog.locator('[data-detail-external-link]')).toHaveAttribute('href', 'https://nvd.nist.gov/vuln/detail/CVE-2024-6387')

    // Execute button MUST be disabled before human confirmation checkbox is checked
    const execBtn = detailDialog.locator('[data-execute-confirmed-fix]')
    await expect(execBtn).toBeDisabled()

    // Run AI Triage
    await detailDialog.locator('[data-ai-analyze]').click()
    await expect(detailDialog.locator('[data-ai-assessment-text]')).toContainText('CVE-2024-6387')

    // Check confirmation box -> button becomes enabled -> capture pre-execution confirmation dialog, then execute auto-fix & post-fix verification!
    await detailDialog.locator('[data-confirm-remediate-check]').check()
    await expect(execBtn).toBeEnabled()
    await page.screenshot({ path: 'test-results/security-center-remediate-confirm.png' })
    await execBtn.click()

    await expect(detailDialog.locator('[data-remediate-output]')).toContainText('自动复检通过')
    await expect(detailDialog).toContainText('已修复')
    await page.screenshot({ path: 'test-results/security-center-remediate-verified.png' })
    await detailDialog.locator('.close-button').click()
    await expect(kevVulnRow).toContainText('已修复')
    await expect(kevVulnRow.locator('[data-finding-fixed]')).toContainText('修复：')

    // Sidebar pending risk badge count MUST decrement immediately after confirmed remediation!
    await expect
      .poll(async () => Number(await navBadge.textContent()))
      .toBeLessThan(initialBadgeCount)

    // 5. Switch to English and check narrow viewport (390px) & zero horizontal overflow (including Notifications tab)
    await page.goto('/?lang=en#tab=security')
    await expect(page.getByRole('heading', { name: 'Security Center', exact: true })).toBeVisible()
    await expect(page).toHaveTitle('Security Center · SSH Gateway')
    await expect(page.locator('.sec-subtabs')).not.toContainText(/[\u4e00-\u9fff]/)
    await page.locator('[data-sec-tab="notifications"]').click()
    await expect(page.locator('.sec-notify-layout')).not.toContainText(/[\u4e00-\u9fff]/)

    await page.setViewportSize({ width: 390, height: 844 })
    const noOverflow = await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1)
    expect(noOverflow).toBe(true)

    // 5.5 Verify Clear Findings button clears the findings list after confirmation
    await page.setViewportSize({ width: 1440, height: 900 })
    await page.locator('[data-sec-tab="findings"]').click()
    await page.locator('[data-clear-findings]').click()
    await page.getByRole('dialog').getByRole('button', { name: /Confirm|确认|确定/ }).click()
    await expect(page.locator('.security-workspace > .notice')).toContainText(/Cleared|已清空/)
    await expect(page.locator('[data-clear-findings]')).toHaveCount(0)

    // 6. Verify non-admin user cannot see Security Center nav or call its APIs
    const createUserRes = await page.request.post('/api/users', {
      data: {
        username: 'sec_viewer',
        password: 'sec_viewer_fictional_pw_123',
        enabled: true,
        target_ids: [fixture.target.id],
        tags: [],
      },
    })
    expect(createUserRes.ok()).toBeTruthy()
    await page.request.post('/api/logout')
    await page.request.post('/api/login', {
      data: { username: 'sec_viewer', password: 'sec_viewer_fictional_pw_123' },
    })
    const forbiddenOverview = await page.request.get('/api/security-center/overview')
    expect(forbiddenOverview.status()).toBe(403)
    await page.setViewportSize({ width: 1440, height: 900 })
    await page.goto('/?lang=zh-CN#tab=security')
    await expect(page.locator('#workspace-sidebar .nav-item[aria-label="安全中心"]')).toHaveCount(0)
    await expect(page.locator('.security-workspace')).toHaveCount(0)

    expect(pageErrors).toEqual([])
  } finally {
    await mock.close()
    await mockSMTP.close()
  }
})
