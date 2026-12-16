import { test, expect } from '@playwright/test'
import { readFileSync } from 'node:fs'
import { randomUUID } from 'node:crypto'

for (const lang of ['zh-CN', 'en'] as const) {
  test(`SSH connection remark and jump host workflow (${lang})`, async ({ page }) => {
    const fixture = JSON.parse(readFileSync('.test-fixture/connection.json', 'utf8'))
    const target = fixture.multi_target
    const unique = randomUUID().slice(0, 8)
    const name = `Private Node ${unique}`
    const remark = `Rack-B03-${unique} core service`
    const updatedRemark = `Rack-C09-${unique} updated`
    const errors: string[] = []
    page.on('pageerror', error => errors.push(error.message))

    await page.setViewportSize({ width: 1440, height: 900 })
    await page.request.post('/api/login', { data: { username: 'ssh-admin', password: fixture.admin_password } })
    await page.goto(`/?lang=${lang}`)
    await expect(page.getByRole('heading', { name: lang === 'en' ? 'SSH connections' : 'SSH 连接', exact: true })).toBeVisible()

    let createdID = ''
    try {
      await page.getByRole('button', { name: lang === 'en' ? '＋ Add terminal' : '＋ 添加终端', exact: true }).first().click()
      const editor = page.locator('.target-editor')
      await editor.getByLabel(lang === 'en' ? 'Name' : '名称', { exact: true }).fill(name)
      await editor.getByLabel(lang === 'en' ? 'Host IP / Domain' : '主机 IP / 域名').fill(target.host)
      await editor.getByLabel(lang === 'en' ? 'SSH port' : 'SSH 端口').fill(String(target.port))

      const jumpSelect = editor.getByRole('combobox', { name: lang === 'en' ? 'Jump connection (optional)' : '中转连接（可选）', exact: true })
      await jumpSelect.selectOption(fixture.target.id)
      const remarkField = editor.getByLabel(lang === 'en' ? 'Remark (optional)' : '备注（可选）', { exact: true })
      await remarkField.fill(remark)

      await editor.getByLabel(lang === 'en' ? 'Target username' : '目标用户名', { exact: true }).fill(target.logins[0].user)
      await editor.getByLabel(lang === 'en' ? 'Target password' : '目标密码', { exact: true }).fill(target.logins[0].target_password)

      // Probe fingerprint goes through the selected jump connection.
      const probeReq = page.waitForRequest(req => req.method() === 'POST' && req.url().endsWith('/api/probe'))
      await editor.getByRole('button', { name: lang === 'en' ? 'Read fingerprint' : '读取指纹', exact: true }).click()
      expect((await probeReq).postDataJSON().jump_target_id).toBe(fixture.target.id)
      await expect(editor.getByLabel(lang === 'en' ? 'Target host fingerprint' : '目标主机指纹')).toHaveValue(target.host_fingerprint)

      const saveRes = page.waitForResponse(res => res.request().method() === 'POST' && res.url().endsWith('/api/targets'))
      await editor.getByRole('button', { name: lang === 'en' ? 'Save connection' : '保存连接', exact: true }).click()
      const result = await (await saveRes).json()
      createdID = result.id
      expect(result.target.remark).toBe(remark)
      expect(result.target.jump_target_id).toBe(fixture.target.id)

      // Close credentials dialog shown after creation.
      const credDialog = page.getByRole('dialog').filter({
        has: page.getByRole('heading', { name: lang === 'en' ? 'Relay connection details' : '中转连接参数' }),
      })
      await expect(credDialog).toBeVisible()
      await credDialog.getByRole('button', { name: lang === 'en' ? 'Close' : '关闭', exact: true }).click()

      // Search by remark finds the new target, and row shows both jump badge and remark.
      const search = page.getByRole('textbox', { name: lang === 'en' ? 'Search connections' : '搜索连接', exact: true })
      await search.fill(`Rack-B03-${unique}`)
      const row = page.getByRole('row').filter({ hasText: name })
      await expect(row).toBeVisible()
      await expect(row.locator('.target-remark')).toHaveText(remark)
      await expect(row.locator('.target-jump')).toContainText(fixture.target.name)
      await search.fill('')

      // Editing the jump host excludes itself and cyclic descendants, and blocks deletion while referenced.
      const jumpRow = page.getByRole('row').filter({ has: page.locator('.target-name', { hasText: fixture.target.name }) })
      await expect(jumpRow).toBeVisible()
      await jumpRow.getByRole('button', { name: lang === 'en' ? 'Edit' : '编辑', exact: true }).click()
      await expect(jumpSelect.locator(`option[value="${fixture.target.id}"]`)).toHaveCount(0)
      await expect(jumpSelect.locator(`option[value="${createdID}"]`)).toHaveCount(0)
      await editor.locator('.target-editor-header').getByRole('button', { name: lang === 'en' ? 'Delete' : '删除', exact: true }).click()
      const confirmDialog = page.getByRole('dialog').filter({
        has: page.getByRole('heading', { name: lang === 'en' ? 'Delete connection' : '删除连接', exact: true }),
      })
      await confirmDialog.getByRole('button', { name: lang === 'en' ? 'Confirm deletion' : '确认删除', exact: true }).click()
      await expect(confirmDialog.getByRole('alert')).toContainText(
        lang === 'en' ? 'used as a jump host' : '用作中转连接',
      )
      await confirmDialog.getByRole('button', { name: lang === 'en' ? 'Cancel' : '取消', exact: true }).click()
      await editor.getByRole('button', { name: lang === 'en' ? 'Cancel' : '取消', exact: true }).click()

      // Open WebSSH through the jump host and inspect ConnectionInfo.
      await page.goto(`/?window=1&machine=${encodeURIComponent(createdID)}&lang=${lang}`)
      const machine = page.locator('.machine-page')
      await expect(machine.locator('.terminal-tab.active i.online')).toBeVisible()
      await machine.getByRole('button', { name: lang === 'en' ? 'View SSH connection info' : '查看 SSH 连接信息', exact: true }).click()
      const infoDialog = machine.getByRole('dialog', { name: lang === 'en' ? 'SSH connection info' : 'SSH 连接信息' })
      await expect(infoDialog).toContainText(fixture.target.name)
      await expect(infoDialog).toContainText(remark)
      await infoDialog.getByRole('button', { name: lang === 'en' ? 'Close connection info' : '关闭连接信息', exact: true }).click()

      // Return to list, edit remark and clear jump host, check mobile viewport has no overflow.
      await page.goto(`/?lang=${lang}`)
      const targetRow = page.getByRole('row').filter({ hasText: name })
      await targetRow.getByRole('button', { name: lang === 'en' ? 'Edit' : '编辑', exact: true }).click()
      await page.setViewportSize({ width: 390, height: 844 })
      expect(await editor.evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true)
      await jumpSelect.selectOption('')
      await remarkField.fill(updatedRemark)
      await editor.getByRole('button', { name: lang === 'en' ? 'Save connection' : '保存连接', exact: true }).click()
      await expect(editor).not.toBeVisible()
      await expect(targetRow.locator('.target-remark')).toHaveText(updatedRemark)
      await expect(targetRow.locator('.target-jump')).toHaveCount(0)
      expect(errors).toEqual([])
    } finally {
      if (createdID) await page.request.delete(`/api/targets/${encodeURIComponent(createdID)}`, { data: {} })
    }
  })
}
