import { test, expect } from '@playwright/test'
import { readFileSync } from 'node:fs'

for (const lang of ['zh-CN', 'en']) {
  test(`SSH 分组编辑、展示在标签上方与筛选 (${lang})`, async ({ page }) => {
    const fixture = JSON.parse(readFileSync('.test-fixture/connection.json', 'utf8'))
    const labels = JSON.parse(readFileSync(`src/locales/${lang}.json`, 'utf8'))
    await page.setViewportSize({ width: 1440, height: 900 })
    await page.request.post('/api/login', { data: { username: 'ssh-admin', password: fixture.admin_password } })
    await page.goto('/?lang=' + lang)

    const table = page.locator('.ssh-connections-table')
    await expect(table.locator('thead th')).toHaveCount(5)
    await expect(table.getByRole('columnheader', { name: labels['layout.groupTags'], exact: true })).toBeVisible()

    const createdIDs: string[] = []
    try {
      // 1. 通过编辑器创建带分组和标签的 SSH 连接。
      await page.getByRole('button', { name: labels['text.2715b6599085'], exact: true }).first().click()
      const editor = page.locator('.target-editor')
      await editor.getByLabel(labels['text.d44e9b3d3b31'], { exact: true }).fill('分组展示验收机')
      await editor.getByLabel(labels['text.9a2aca2f99cd']).fill(fixture.target.host)
      await editor.getByLabel(labels['text.1c22cc57aee8']).fill(String(fixture.target.port))
      await editor.getByLabel(labels['target.group'], { exact: true }).fill('华东生产组')
      await editor.getByLabel(labels['text.dd81be2f32d7'], { exact: true }).fill('核心节点')
      await editor.getByLabel(labels['text.dd81be2f32d7'], { exact: true }).press('Enter')
      await editor.getByLabel(labels['text.79322d7ec7f4'], { exact: true }).fill('ubuntu')
      await editor.getByLabel(labels['text.42ceea448f22'], { exact: true }).fill('ubuntu-password')
      await editor.getByRole('button', { name: labels['text.b578cbb09126'] }).click()
      await expect(editor.getByLabel(labels['text.392f6d0403c2'])).toHaveValue(fixture.target.host_fingerprint)
      const saved = page.waitForResponse(r => r.request().method() === 'POST' && r.url().endsWith('/api/targets'))
      await editor.getByRole('button', { name: labels['text.f5dede740ee0'] }).click()
      const firstResult = await (await saved).json()
      createdIDs.push(firstResult.id)
      const connDialog = page.getByRole('dialog').filter({ has: page.getByRole('heading', { name: labels['text.95bf1d8cc6e3'] }) })
      await expect(connDialog).toBeVisible()
      await connDialog.getByRole('button', { name: labels['text.3fd47edce45b'], exact: true }).click()

      // 2. 验证列表中分组位于标签列的上一行。
      const row = table.locator('tbody tr').filter({ hasText: '分组展示验收机' })
      await expect(row).toBeVisible()
      const groupTagsCell = row.locator('td').nth(1)
      const groupEl = groupTagsCell.locator('.target-group')
      const tagsEl = groupTagsCell.locator('.target-tags')
      await expect(groupEl).toHaveText('华东生产组')
      await expect(tagsEl).toContainText('核心节点')
      const groupBox = (await groupEl.boundingBox())!
      const tagsBox = (await tagsEl.boundingBox())!
      expect(groupBox.y + groupBox.height).toBeLessThanOrEqual(tagsBox.y + 0.5)

      // 3. 验证选择已有分组以及通过分组下拉框筛选。
      await page.getByRole('button', { name: labels['text.2715b6599085'], exact: true }).first().click()
      await editor.getByLabel(labels['text.d44e9b3d3b31'], { exact: true }).fill('复用分组验收机')
      await editor.getByLabel(labels['text.9a2aca2f99cd']).fill(fixture.target.host)
      await editor.getByLabel(labels['text.1c22cc57aee8']).fill(String(fixture.target.port))
      await editor.getByRole('button', { name: labels['target.pickGroup'], exact: true }).click()
      await editor.getByRole('button', { name: '华东生产组', exact: true }).click()
      await expect(editor.getByLabel(labels['target.group'], { exact: true })).toHaveValue('华东生产组')
      await editor.getByLabel(labels['text.79322d7ec7f4'], { exact: true }).fill('ubuntu')
      await editor.getByLabel(labels['text.42ceea448f22'], { exact: true }).fill('ubuntu-password')
      await editor.getByRole('button', { name: labels['text.b578cbb09126'] }).click()
      await expect(editor.getByLabel(labels['text.392f6d0403c2'])).toHaveValue(fixture.target.host_fingerprint)
      const saved2 = page.waitForResponse(r => r.request().method() === 'POST' && r.url().endsWith('/api/targets'))
      await editor.getByRole('button', { name: labels['text.f5dede740ee0'] }).click()
      const secondResult = await (await saved2).json()
      createdIDs.push(secondResult.id)
      await expect(connDialog).toBeVisible()
      await connDialog.getByRole('button', { name: labels['text.3fd47edce45b'], exact: true }).click()

      // 仅有分组无标签时只显示分组不显示空占位符。
      const row2 = table.locator('tbody tr').filter({ hasText: '复用分组验收机' })
      await expect(row2.locator('td').nth(1).locator('.target-group')).toHaveText('华东生产组')
      await expect(row2.locator('td').nth(1).locator('.muted')).toHaveCount(0)

      // 分组筛选与标签筛选联动。
      const groupFilter = page.getByLabel(labels['target.filterGroup'], { exact: true })
      await groupFilter.selectOption('华东生产组')
      await expect(table.locator('tbody tr')).toHaveCount(2)
      await page.getByLabel(labels['text.99b09ae73155'], { exact: true }).selectOption('核心节点')
      await expect(table.locator('tbody tr')).toHaveCount(1)
      await expect(table.locator('tbody tr').first()).toContainText('分组展示验收机')

      // 编辑修改分组并清空验证。
      await row.getByRole('button', { name: labels['text.051836569928'], exact: true }).click()
      await expect(editor.getByLabel(labels['target.group'], { exact: true })).toHaveValue('华东生产组')
      await editor.getByLabel(labels['target.group'], { exact: true }).fill('华北测试组')
      await editor.getByRole('button', { name: labels['text.f5dede740ee0'] }).click()
      await expect(editor).not.toBeVisible()
      await expect(page.getByText(labels['text.7b0272977a09'])).toBeVisible()
      await page.getByRole('button', { name: labels['text.ee32f25f7050'], exact: true }).click()
      await expect(groupFilter).toHaveValue('')
      await expect(row.locator('td').nth(1).locator('.target-group')).toHaveText('华北测试组')

      // 窄屏与暗黑主题不溢出。
      for (const width of [800, 390]) {
        await page.setViewportSize({ width, height: 844 })
        expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
      }
      if (lang === 'zh-CN') {
        await page.setViewportSize({ width: 1280, height: 800 })
        await page.screenshot({ path: 'test-results/target-group-light.png' })
        await page.getByRole('button', { name: labels['text.54e46b7d4249'] }).click()
        await page.screenshot({ path: 'test-results/target-group-dark.png' })
      }
    } finally {
      for (const id of createdIDs) await page.request.delete(`/api/targets/${id}`, { data: {} })
    }
  })
}
