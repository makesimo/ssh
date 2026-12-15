import { test, expect } from '@playwright/test'
import { readFileSync } from 'node:fs'
import { createServer } from 'node:http'
import type { AddressInfo } from 'node:net'

async function startHostPage(iframeSrc: string) {
  const html = `<!doctype html><html><body style="margin:0"><iframe id="gw" src="${iframeSrc}" style="width:100vw;height:100vh;border:0"></iframe></body></html>`
  const server = createServer((_req, res) => {
    res.writeHead(200, { 'Content-Type': 'text/html; charset=utf-8' })
    res.end(html)
  })
  await new Promise<void>(resolve => server.listen(0, '127.0.0.1', resolve))
  const port = (server.address() as AddressInfo).port
  return {
    port,
    close: () => new Promise<void>(resolve => server.close(() => resolve())),
  }
}

test('支持同源及同域不同端口 iframe 嵌入，并保持弹窗打开终端与跨主机拒绝', async ({ page, baseURL }) => {
  const fixture = JSON.parse(readFileSync('.test-fixture/connection.json', 'utf8'))
  const gatewayURL = new URL('/', baseURL!).toString()

  // 1. 同源 iframe：模拟反向代理下的同源门户页面嵌入整个 SSH Gateway
  await page.route('/__iframe-host', route => route.fulfill({
    status: 200,
    contentType: 'text/html; charset=utf-8',
    body: `<!doctype html><html><body style="margin:0"><iframe id="same-origin" src="${gatewayURL}" style="width:100vw;height:100vh;border:0"></iframe></body></html>`,
  }))
  await page.goto('/__iframe-host')
  const sameOriginFrame = page.frameLocator('#same-origin')
  await sameOriginFrame.getByLabel('管理员密码').fill(fixture.admin_password)
  await sameOriginFrame.getByRole('button', { name: '进入中转台' }).click()
  await expect(sameOriginFrame.getByRole('heading', { name: 'SSH 连接', exact: true })).toBeVisible()
  // 在 iframe 中切换到其他菜单页后刷新宿主页面，应保持在原菜单页而不是回到第 1 页。
  await sameOriginFrame.getByRole('button', { name: '端口映射', exact: true }).click()
  await expect(sameOriginFrame.getByRole('heading', { name: '端口映射', exact: true })).toBeVisible()
  await page.reload()
  await expect(sameOriginFrame.getByRole('heading', { name: '端口映射', exact: true })).toBeVisible()
  await sameOriginFrame.getByRole('button', { name: 'SSH 连接', exact: true }).click()
  await expect(sameOriginFrame.getByRole('heading', { name: 'SSH 连接', exact: true })).toBeVisible()
  await page.unroute('/__iframe-host')

  // 2. 同域不同端口 iframe（127.0.0.1:<不同端口> 嵌入 127.0.0.1:<网关端口>）
  const host = await startHostPage(gatewayURL)
  try {
    await page.goto(`http://127.0.0.1:${host.port}/`)
    const frame = page.frameLocator('#gw')
    await expect(frame.getByRole('heading', { name: 'SSH 连接', exact: true })).toBeVisible()
    const row = frame.getByRole('row').filter({ hasText: fixture.target.name })
    const popupPromise = page.waitForEvent('popup')
    await row.getByRole('button', { name: '连接终端', exact: true }).click()
    const popup = await popupPromise
    try {
      await expect(popup).toHaveURL(new RegExp(`machine=${fixture.target.id}.*window=1`))
      await expect(popup).toHaveTitle('H-' + fixture.target.name + ' — WebSSH')
      await expect(popup.locator('.terminal-tab.active i.online')).toBeVisible()
    } finally {
      await popup.close()
    }

    // 3. 同站多级子域名 iframe（debug.test3.localhost 嵌入 ssh-gateway-dev.test3.localhost）
    const gatewayPort = new URL(gatewayURL).port
    const subdomainHost = await startHostPage(`http://ssh-gateway-dev.test3.localhost:${gatewayPort}/`)
    try {
      await page.goto(`http://debug.test3.localhost:${subdomainHost.port}/`)
      const subFrame = page.frameLocator('#gw')
      await subFrame.getByLabel('管理员密码').fill(fixture.admin_password)
      await subFrame.getByRole('button', { name: '进入中转台' }).click()
      await expect(subFrame.getByRole('heading', { name: 'SSH 连接', exact: true })).toBeVisible()
      const subPopupPromise = page.waitForEvent('popup')
      await subFrame.getByRole('row').filter({ hasText: fixture.target.name }).getByRole('button', { name: '连接终端', exact: true }).click()
      const subPopup = await subPopupPromise
      try {
        await expect(subPopup).toHaveTitle('H-' + fixture.target.name + ' — WebSSH')
        await expect(subPopup.locator('.terminal-tab.active i.online')).toBeVisible()
      } finally {
        await subPopup.close()
      }
    } finally {
      await subdomainHost.close()
    }

    // 4. 跨主机 iframe（localhost:<端口> 嵌入 127.0.0.1:<网关端口>）必须被 frame-ancestors 拒绝
    const consoleErrors: string[] = []
    page.on('console', msg => { if (msg.type() === 'error') consoleErrors.push(msg.text()) })
    await page.goto(`http://localhost:${host.port}/`)
    await expect.poll(() => consoleErrors.some(text => /frame-ancestors|refused to frame/i.test(text))).toBe(true)
    await expect(page.frameLocator('#gw').getByRole('heading', { name: 'SSH 连接', exact: true })).toHaveCount(0)
  } finally {
    await host.close()
  }
})
