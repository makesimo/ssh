import { test, expect } from '@playwright/test'
import { desktopFixture } from './desktop-fixture'

test('desktop login supports switching to remote server without initializing local gateway', async ({ page }) => {
  let mode: 'local' | 'remote' = 'local'
  let serverURL = ''
  let serverLabel = ''
  let insecureTLS = false
  let recentServers: { url: string; label?: string; insecure_tls?: boolean }[] = []
  let loggedIn = false
  const calls: string[] = []

  await desktopFixture(page, {
    SetLocale: () => {},
    FrontendReady: () => {},
    RememberedLogin: () => ({ username: '', password: '' }),
    SaveRememberedLogin: () => {},
    ForgetRememberedLogin: () => {},
    CheckUpdate: () => ({ configured: false, current_version: 'dev', version: '', available: false, url: '', notes: '' }),
    Info: () => ({
      ready: true,
      needs_setup: mode === 'local',
      data_dir: '/tmp/uninitialized-local',
      listen: '',
      error: '',
      active: 0,
      settings: { external: true, port: 2222, connect_host: '127.0.0.1' },
      version: 'dev',
      mode,
      server_url: serverURL,
      server_label: serverLabel,
      insecure_tls: insecureTLS,
      local_initialized: false,
      recent_servers: recentServers,
    }),
    UseLocalServer: () => {
      calls.push('UseLocalServer')
      mode = 'local'
      serverURL = ''
      serverLabel = ''
      insecureTLS = false
      loggedIn = false
    },
    UseRemoteServer: (url: string, label: string, skipTLS: boolean) => {
      calls.push(`UseRemoteServer:${url}:${label}:${skipTLS}`)
      mode = 'remote'
      serverURL = url
      serverLabel = label
      insecureTLS = skipTLS
      recentServers = [{ url, label, insecure_tls: skipTLS }, ...recentServers.filter(item => item.url !== url)]
    },
    RemoveRecentServer: (url: string) => {
      recentServers = recentServers.filter(item => item.url !== url)
    },
    Call: (method: string, path: string) => {
      if (path === '/security') return { status: 200, data: { enabled: false, locked: false } }
      if (path === '/login' && method === 'POST') {
        loggedIn = true
        return { status: 200, data: { ok: true } }
      }
      if (path === '/logout' && method === 'POST') {
        loggedIn = false
        return { status: 200, data: { ok: true } }
      }
      if (!loggedIn) return { status: 401, data: { error: '请先登录' } }
      if (path === '/me') return { status: 200, data: { id: 'admin', username: 'ssh-admin', is_admin: true, source_ip: '10.0.0.2', ssh_port: '2222', host_fingerprint: 'SHA256:test' } }
      if (path.startsWith('/targets/options')) return { status: 200, data: [] }
      if (path.startsWith('/targets/summary')) return { status: 200, data: { total: 0, enabled: 0, active: 0 } }
      if (path.startsWith('/targets')) return { status: 200, data: { items: [], total: 0, page: 1, page_size: 20 } }
      if (path.startsWith('/mappings/summary')) return { status: 200, data: { total: 0, running: 0, stopped: 0, error: 0, by_target: {} } }
      if (path.startsWith('/tunnels/options')) return { status: 200, data: { items: [] } }
      if (path.startsWith('/global-ips')) return { status: 200, data: { items: [], total: 0, page: 1, page_size: 20 } }
      return { status: 200, data: {} }
    },
  })

  await page.goto('/')

  // Starts on local uninitialized setup screen
  await expect(page.getByRole('tab', { name: /本机服务端|Local server/ })).toHaveAttribute('aria-selected', 'true')
  await expect(page.getByText('/tmp/uninitialized-local')).toBeVisible()

  // Switch to remote server mode on login page
  await page.getByRole('tab', { name: /远程服务端|Remote server/ }).click()
  const urlInput = page.locator('.login-card input[type="url"]')
  await expect(urlInput).toBeVisible()

  // Plaintext HTTP shows warning
  await urlInput.fill('http://192.168.10.2:8080')
  await expect(page.locator('.server-http-warning')).toBeVisible()

  // HTTPS reveals optional self-signed TLS skip checkbox
  await urlInput.fill('https://gw.example.com:8443')
  const tlsCheckbox = page.locator('.login-card label.checkbox-label').filter({ hasText: /TLS/ }).locator('input[type="checkbox"]')
  await expect(tlsCheckbox).toBeVisible()
  await tlsCheckbox.check()
  await expect(page.locator('.server-tls-warning')).toBeVisible()

  // Optional label + credentials -> login to remote server
  await page.locator('.login-card input[maxlength="64"]').fill('生产网关')
  await page.locator('#admin-password').fill('remote-pass-123456')
  await page.locator('.login-button').click()

  // Expand sidebar (collapsed by default) and verify remote server label
  await page.locator('.sidebar-toggle-button').click()
  await expect(page.locator('.sidebar-server-name')).toHaveText('生产网关')
  expect(calls).toContain('UseRemoteServer:https://gw.example.com:8443:生产网关:true')

  // Open switch server dialog from sidebar and switch back to enable local server
  await page.locator('.sidebar-server-switch').click()
  const dialog = page.locator('.server-switch-dialog')
  await expect(dialog).toBeVisible()
  await expect(dialog.locator('.server-local-card')).toContainText(/未初始化|Not initialized/)
  await dialog.locator('.server-local-card button').click()

  // Returned to local setup screen
  await expect(page.getByRole('tab', { name: /本机服务端|Local server/ })).toHaveAttribute('aria-selected', 'true')
  expect(calls).toContain('UseLocalServer')
})

test('remote login surfaces real Wails runtime errors and keeps remembered password on transport failure', async ({ page }) => {
  let forgotten = 0
  await desktopFixture(page, {
    SetLocale: () => {},
    FrontendReady: () => {},
    RememberedLogin: () => ({ username: 'ssh-admin', password: 'saved-remote-password' }),
    SaveRememberedLogin: () => {},
    ForgetRememberedLogin: () => { forgotten++ },
    CheckUpdate: () => ({ configured: false, current_version: 'dev', version: '', available: false, url: '', notes: '' }),
    Info: () => ({
      ready: true,
      needs_setup: false,
      data_dir: '/tmp/uninitialized-local',
      listen: '',
      error: '',
      active: 0,
      settings: { external: true, port: 2222, connect_host: '127.0.0.1' },
      version: 'dev',
      mode: 'remote',
      server_url: 'https://gw.example.com:8443',
      server_label: '生产机',
      insecure_tls: false,
      local_initialized: false,
      recent_servers: [{ url: 'https://gw.example.com:8443', label: '生产机', insecure_tls: false }],
    }),
    UseRemoteServer: () => {},
    Call: (_method: string, path: string) => {
      if (path === '/security') {
        throw Object.assign(new Error('TLS 证书校验失败，如使用自签证书请勾选忽略 TLS 证书校验：x509: certificate signed by unknown authority'), { cause: {} })
      }
      return { status: 200, data: {} }
    },
  })

  await page.goto('/?lang=zh-CN')
  const alert = page.locator('.login-card [role="alert"]')
  await expect(alert).toContainText('TLS 证书校验失败')
  await expect(alert).not.toContainText('操作失败，请重试')
  await expect(page.locator('#admin-password')).toHaveValue('saved-remote-password')
  await expect(page.getByLabel('在本机记住密码', { exact: true })).toBeChecked()

  await page.locator('.login-button').click()
  await expect(alert).toContainText('TLS 证书校验失败')
  expect(forgotten).toBe(0)
  await expect(page.getByLabel('在本机记住密码', { exact: true })).toBeChecked()
})

test('web login page does not show server switcher', async ({ page }) => {
  await page.goto('/')
  await expect(page.locator('.login-card')).toBeVisible()
  await expect(page.locator('.server-mode-switch')).toHaveCount(0)
  await expect(page.locator('.server-switch-dialog')).toHaveCount(0)
  await expect(page.locator('.sidebar-server-box')).toHaveCount(0)
})
