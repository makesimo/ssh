import { test, expect } from '@playwright/test'
import { readFileSync } from 'node:fs'

for (const lang of ['en', 'zh-CN']) {
  for (const theme of ['light', 'dark']) {
    test(`Key=value import detects, previews and commits literal credentials (${lang}, ${theme})`, async ({ page }) => {
      const fixture = JSON.parse(readFileSync('.test-fixture/connection.json', 'utf8'))
      const labels = JSON.parse(readFileSync(`src/locales/${lang}.json`, 'utf8'))
      await page.request.post('/api/login', { data: { username: 'ssh-admin', password: fixture.admin_password } })
      await page.addInitScript(theme => localStorage.setItem('ssh-gateway:theme', theme), theme)
      await page.goto('/?lang=' + lang)
      await page.getByRole('button', { name: labels['settings.system'], exact: true }).click()
      await page.getByRole('button', { name: labels['feature.import'], exact: true }).click()
      const dialog = page.getByRole('dialog', { name: labels['feature.import'], exact: true })
      const format = dialog.getByRole('combobox', { name: labels['feature.format'], exact: true })
      const content = dialog.getByLabel(labels['feature.importContent'], { exact: true })
      const ids: string[] = []
      const password = String.raw`fictional!s.#$=;path\end`
      const spacedPassword = 'fictional password !#$=;'
      const user = `import-kv-${lang}-${theme}`.toLowerCase()
      const input = `host=192.0.2.51 port=2222 user=${user} authType=password password=${password} title=演示服务器 slug=singapore-119\r\n` +
        `title="Demo server with spaces" password="${spacedPassword}" user=${user} host=192.0.2.52`
      let commits = 0
      page.on('request', request => { if (request.url().endsWith('/api/import/commit')) commits++ })
      try {
        await expect(format).toHaveValue('auto')
        await content.fill(`host=192.0.2.51 user=${user} password=${password} port=invalid`)
        await dialog.getByRole('button', { name: labels['feature.preview'], exact: true }).click()
        await expect(dialog.getByRole('alert')).toHaveText(lang === 'en' ? 'Invalid key=value configuration on line 1' : '第 1 行键值配置无效')
        await expect(dialog.getByRole('alert')).not.toContainText(password)
        await content.fill(input)
        await dialog.getByRole('button', { name: labels['feature.preview'], exact: true }).focus()
        await page.keyboard.press('Enter')
        const rows = dialog.locator('fieldset.import-row')
        await expect(rows).toHaveCount(2)
        await expect(rows.nth(0).getByLabel(labels['target.slug'], { exact: true })).toHaveValue('singapore-119')
        await rows.nth(1).getByLabel(labels['target.slug'], { exact: true }).fill('demo-sg')
        for (const [index, expected] of [
          { host: '192.0.2.51', port: '2222', name: '演示服务器', password },
          { host: '192.0.2.52', port: '22', name: 'Demo server with spaces', password: spacedPassword },
        ].entries()) {
          const row = rows.nth(index)
          await expect(row.getByLabel(labels['feature.host'], { exact: true })).toHaveValue(expected.host)
          await expect(row.getByLabel(labels['feature.port'], { exact: true })).toHaveValue(expected.port)
          await expect(row.getByLabel(labels['feature.name'], { exact: true })).toHaveValue(expected.name)
          await expect(row.getByLabel(labels['feature.user'], { exact: true })).toHaveValue(user)
          const passwordInput = row.getByLabel(labels['feature.password'], { exact: true })
          await expect(passwordInput).toHaveAttribute('type', 'password')
          await expect(passwordInput).toHaveValue(expected.password)
          await row.getByLabel(labels['feature.fingerprint'], { exact: true }).fill(fixture.target.host_fingerprint)
        }
        await dialog.getByRole('button', { name: labels['feature.commitImport'], exact: true }).click()
        expect(commits).toBe(0)
        for (const width of [390, 320, 1440]) {
          await page.setViewportSize({ width, height: 900 })
          expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
          expect(await dialog.evaluate(node => node.scrollWidth <= node.clientWidth)).toBe(true)
        }
        for (const row of await rows.all()) await row.getByLabel(labels['feature.fingerprintTrust'], { exact: true }).check()
        const sent = page.waitForRequest(request => request.url().endsWith('/api/import/commit'))
        const received = page.waitForResponse(response => response.url().endsWith('/api/import/commit'))
        await dialog.getByRole('button', { name: labels['feature.commitImport'], exact: true }).click()
        const submitted = (await sent).postDataJSON().rows
        expect(submitted[0].target_password).toBe(password)
        expect(submitted[1].target_password).toBe(spacedPassword)
        const response = await received
        expect(response.ok()).toBe(true)
        ids.push(...(await response.json()).ids)
        await expect(dialog.getByRole('status')).toHaveText(labels['feature.imported'].replace('{0}', '2'))
        for (const [index, id] of ids.entries()) {
          const targetResponse = await page.request.get('/api/targets/' + id)
          const target = await targetResponse.json()
          expect(target.host).toBe(index === 0 ? '192.0.2.51' : '192.0.2.52')
          expect(target.user).toBe(user)
          expect(target.slug).toBe(index === 0 ? 'singapore-119' : 'demo-sg')
          expect(target.relay_user).toMatch(index === 0 ? /^relay-singapore-119-/ : /^relay-demo-sg-/)
          expect(JSON.stringify(target)).not.toContain(index === 0 ? password : spacedPassword)
        }
        // The same parser is available explicitly when loading a text file.
        await format.selectOption('key_value')
        await dialog.getByLabel(labels['feature.chooseFile'], { exact: true }).setInputFiles({ name: 'demo-connections.txt', mimeType: 'text/plain', buffer: Buffer.from(input) })
        await dialog.getByRole('button', { name: labels['feature.preview'], exact: true }).click()
        await expect(rows).toHaveCount(2)
        for (const row of await rows.all()) {
          await expect(row).toContainText(labels['feature.duplicate'])
          await expect(row.getByRole('checkbox')).toBeDisabled()
        }
        expect(commits).toBe(1)
      } finally {
        for (const id of ids) await page.request.delete('/api/targets/' + id, { data: {} })
      }
    })
  }
}
