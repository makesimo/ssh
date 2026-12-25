import { test, expect } from '@playwright/test'
import { readFileSync } from 'node:fs'

test('列表选择账号与入口后复制，来源位于账号上方，右侧看板保存', async ({ page, context }) => {
 const fixture = JSON.parse(readFileSync('.test-fixture/connection.json', 'utf8'))
 await context.grantPermissions(['clipboard-read', 'clipboard-write'])
 await page.goto('/')
 await page.getByLabel('管理员密码').fill(fixture.admin_password)
 await page.getByRole('button', { name: '进入中转台' }).click()
 const row = page.getByRole('row').filter({ hasText: fixture.target.name })
 const choose = row.locator('.connection-account-select')
 const channel = row.locator('.connection-channel-select')
 await expect(choose.locator('optgroup')).toHaveCount(0)
 await expect(channel).toHaveValue('local')
 await expect(row.locator('.target-address')).not.toContainText('@')
 await expect(row.locator('.source-preview')).toHaveCount(0)
 expect((await row.locator('.relay-channel-select').boundingBox())!.width).toBeLessThanOrEqual(130)
 for (const [selection, label, password, other] of [
   ['server:default', '复制服务器凭证', fixture.target.target_password, fixture.target.relay_password],
   ['default', '复制连接信息', fixture.target.relay_password, fixture.target.target_password],
 ]) {
   await choose.selectOption(selection)
   await row.getByRole('button', { name: label, exact: true }).click()
   await expect.poll(async () => (await page.evaluate(() => navigator.clipboard.readText())).includes(password)).toBe(true)
   expect((await page.evaluate(() => navigator.clipboard.readText())).includes(other), 'Clipboard excludes the other password').toBe(false)
   await expect(page.locator('dialog[open]')).toHaveCount(0)
   await expect(page.locator('.copy-toast')).toBeVisible()
   await expect(page.locator('.notice').filter({ hasText: '已复制' })).toHaveCount(0)
   if (selection === 'default') {
     await expect(page.locator('.copy-toast')).toContainText('中转连接信息已复制，可交给 AI Agent 进行连接')
     const copied = await page.evaluate(() => navigator.clipboard.readText())
     const access = await (await page.request.post(`/api/targets/${fixture.target.id}/relays/default/credentials`, {data:{}})).json()
     expect(copied === `目标名称：${fixture.target.name}\n连接方式：SSH 中转连接（仅对设定的 IP 开放，默认局域网）\n连接参数：ssh -p ${access.ssh_port} ${access.credential.username}@${access.ssh_host || '127.0.0.1'}\n密码：${password}\n凭证有效期：永久有效`, 'Clipboard matches the connection information').toBe(true)
   }
 }
 // 配置列自动后台补采硬件信息：上一行系统版本，下一行硬件规格。
 const specBtn = row.locator('.target-spec-button')
 await expect(specBtn.locator('.target-spec-os')).toContainText('amd64')
 await expect(specBtn.locator('.target-spec-hw')).toContainText('2C 16G · 100G')

 // 点击配置列直接打开看板，保存后配置格显示绿色圆点提示。
 await specBtn.click()
 const note = page.getByRole('dialog', { name: `${fixture.target.name} · 看板` })
 await note.getByRole('tab', { name: '编辑源码', exact: true }).click()
 await note.getByLabel('看板源码').fill('Card("列表右侧看板验收", [Tabs(["概览", "服务 (1)"], [Stack([Text("运行正常")]), Stack([Text("sshd:22")])])])')
 await note.getByRole('button', { name: '保存看板' }).click()
 await expect(note.getByRole('status')).toHaveText('看板已保存')
 await note.getByRole('button', { name: '关闭', exact: true }).click()
 await expect(specBtn).toHaveClass(/\bhas-note\b/)
 await expect(specBtn.locator('.dashboard-dot')).toBeVisible()
 await specBtn.click()
 await expect(note.locator('.genui-card')).toContainText('列表右侧看板验收')
 await note.getByRole('tab', { name: '服务 (1)', exact: true }).click()
 await expect(note.locator('.genui-block')).toContainText('sshd:22')
 await note.getByRole('tab', { name: '编辑源码', exact: true }).click()
 await expect(note.getByLabel('看板源码')).toHaveValue(/列表右侧看板验收/)
})

test('全局白名单卡片统计有效 IP，点击管理并同步删除', async ({ page }) => {
 const fixture = JSON.parse(readFileSync('.test-fixture/connection.json', 'utf8'))
 await page.goto('/')
 await page.getByLabel('管理员密码').fill(fixture.admin_password)
 await page.getByRole('button', { name: '进入中转台' }).click()
 await expect(page.getByRole('heading', { name: 'SSH 连接', exact: true })).toBeVisible()
 // 提供跨两页数据，验证卡片统计全部有效项而非仅当前页。
 const ips = [
   { ip: '192.0.2.1', expires_at: new Date(Date.now()-60000).toISOString() },
   { ip: '192.0.2.2', expires_at: new Date(Date.now()+3600000).toISOString() },
   { ip: '192.0.2.3', expires_at: new Date(Date.now()+3600000).toISOString() },
 ]
 await page.route('**/api/global-ips?**', async route => {
   const p = new URL(route.request().url()).searchParams
   const items = p.get('page_size') === '100' ? (p.get('page') === '1' ? ips.slice(0,2) : ips.slice(2)) : ips
   await route.fulfill({ json: { items, total: ips.length, page: Number(p.get('page')), page_size: Number(p.get('page_size')) } })
 })
 await page.route('**/api/global-ips', async route => {
   if (route.request().method() === 'DELETE') { ips.splice(ips.findIndex(x=>x.ip===route.request().postDataJSON().ip),1); await route.fulfill({json:{}}) }
   else await route.continue()
 })
 await page.reload()
 const card = page.getByRole('button', { name: '全局 IP 白名单', exact: true })
 await expect(card).toHaveCount(1)
 await expect(card.locator('.badge')).toHaveText('2')
 await page.screenshot({ path: '/tmp/ssh-list-revised.png' })
 await card.click()
 const dialog = page.getByRole('dialog', { name: '全局 IP 白名单', exact: true })
 await expect(dialog).toContainText('192.0.2.2')
 await dialog.getByRole('row').filter({hasText:'192.0.2.2'}).getByRole('button',{name:'删除',exact:true}).click()
 await expect(card.locator('.badge')).toHaveText('1')
 await expect(dialog).toContainText('192.0.2.3')
 await dialog.getByRole('button',{name:'关闭',exact:true}).click()
 await page.setViewportSize({ width:390,height:844 })
 expect(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth)).toBe(true)
 await page.screenshot({ path: '/tmp/ssh-list-revised-mobile.png' })
})


test('复制按钮预填配置并创建新目标，不覆盖原目标', async ({ page }) => {
 const fixture = JSON.parse(readFileSync('.test-fixture/connection.json', 'utf8'))
 await page.goto('/')
 await page.getByLabel('管理员密码').fill(fixture.admin_password)
 await page.getByRole('button', {name:'进入中转台'}).click()
 await expect(page.getByRole('heading', {name:'SSH 连接', exact:true})).toBeVisible()

 const row = page.getByRole('row').filter({hasText: fixture.target.name})
 await row.getByRole('button', { name: '更多操作', exact: true }).click()
 await page.getByRole('menu', { name: '更多操作' }).getByRole('menuitem', { name: '复制', exact: true }).click()
 const editor = page.locator('dialog.target-editor[open]')
 await expect(editor).toBeVisible()
 await expect(editor.getByRole('heading', {name: '添加终端'})).toBeVisible()
 await expect(editor.getByLabel('名称')).toHaveValue(`${fixture.target.name} 副本`)
 await expect(editor.getByLabel('主机 IP / 域名')).toHaveValue(fixture.target.host)
 await expect(editor.getByLabel('SSH 端口')).toHaveValue(String(fixture.target.port))
 await expect(editor.getByRole('button', {name: '删除', exact: true})).toHaveCount(0)

 const copyName = '复制新建验收目标'
 await editor.getByLabel('名称').fill(copyName)
 await editor.getByLabel('目标密码').fill(fixture.target.target_password)
 await editor.getByRole('button', {name: '读取指纹', exact: true}).click()
 await expect(editor.getByText('已填写')).toBeVisible()
 await editor.getByRole('button', {name: '保存连接', exact: true}).click()

 const creds = page.getByRole('dialog').filter({ has: page.getByRole('heading', { name: '中转连接参数' }) })
 await expect(creds).toBeVisible()
 await creds.getByRole('button', {name: '关闭', exact: true}).click()

 await expect(page.getByRole('row').filter({hasText: fixture.target.name})).toHaveCount(1)
 const copiedRow = page.getByRole('row').filter({hasText: copyName})
 await expect(copiedRow).toHaveCount(1)
 // Cleanup created duplicate target
 await copiedRow.getByRole('button', {name: '编辑', exact: true}).click()
 await editor.getByRole('button', {name: '删除', exact: true}).click()
 await page.getByRole('dialog').filter({hasText: copyName}).getByRole('button', {name: '确认删除', exact: true}).click()
 await expect(page.getByRole('row').filter({hasText: copyName})).toHaveCount(0)
})
