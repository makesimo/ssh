import { test, expect } from '@playwright/test'
import { readFileSync } from 'node:fs'

for (const lang of ['en', 'zh-CN']) {
  for (const theme of ['light', 'dark']) {
    test(`Offline import saves without probing and can be verified later (${lang}, ${theme})`, async ({ page }) => {
      const f = JSON.parse(readFileSync('.test-fixture/connection.json', 'utf8'))
      const labels = JSON.parse(readFileSync(`src/locales/${lang}.json`, 'utf8'))
      const ids: string[] = []
      let probes = 0
      await page.request.post('/api/login', { data: { username: 'ssh-admin', password: f.admin_password } })
      await page.addInitScript(value => localStorage.setItem('ssh-gateway:theme', value), theme)
      await page.route('**/api/probe', route => {
        probes++
        return route.fulfill({ status: 400, json: { error: 'Fictional connection refused' } })
      })
      await page.goto('/?lang=' + lang)
      await page.getByRole('button', { name: labels['settings.system'], exact: true }).click()
      await page.getByRole('button', { name: labels['feature.import'], exact: true }).click()
      const dialog = page.getByRole('dialog', { name: labels['feature.import'], exact: true })
      const name = `Offline import ${lang} ${theme}`
      try {
        await dialog.getByLabel(labels['feature.importContent'], { exact: true }).fill(
          `host=127.0.0.1 port=1 user=offline-${lang}-${theme} password=fictional-only title="${name}"\n` +
          `host=192.0.2.61 user=mixed-${lang}-${theme} password=fictional-only title="Verified companion"`
        )
        await dialog.getByRole('button', { name: labels['feature.preview'], exact: true }).click()
        const rows = dialog.locator('fieldset.import-row')
        await expect(rows).toHaveCount(2)
        await expect(rows.nth(0).getByText(labels['feature.fingerprintLater'], { exact: true })).toBeVisible()
        await expect(rows.nth(0).getByLabel(labels['feature.fingerprintTrust'], { exact: true })).toHaveCount(0)
        expect(probes).toBe(0)
        // A manually requested probe failure must not prevent the offline save.
        await rows.nth(0).getByRole('button', { name: labels['feature.probe'], exact: true }).click()
        await expect(dialog.getByRole('alert')).toBeVisible()
        expect(probes).toBe(1)
        await rows.nth(1).getByLabel(labels['feature.fingerprint'], { exact: true }).fill(f.target.host_fingerprint)
        await rows.nth(1).getByLabel(labels['feature.fingerprintTrust'], { exact: true }).check()
        for (const width of [390, 320, 1440]) {
          await page.setViewportSize({ width, height: 900 })
          expect(await dialog.evaluate(node => node.scrollWidth <= node.clientWidth)).toBe(true)
          expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
        }
        const committed = page.waitForResponse(response => response.url().endsWith('/api/import/commit'))
        await dialog.getByRole('button', { name: labels['feature.commitImport'], exact: true }).focus()
        await page.keyboard.press('Enter')
        const response = await committed
        expect(response.ok()).toBe(true)
        ids.push(...(await response.json()).ids)
        await expect(dialog.getByRole('status')).toHaveText(labels['feature.imported'].replace('{0}', '2'))
        expect(probes).toBe(1)
        const stored = await (await page.request.get('/api/targets/' + ids[0])).json()
        expect(stored.enabled).toBe(false)
        expect(stored.host_fingerprint).toBe('')
        expect((await (await page.request.get('/api/targets/' + ids[1])).json()).enabled).toBe(true)
        await dialog.getByRole('button', { name: labels['feature.close'], exact: true }).click()
        const row = page.getByRole('row').filter({ hasText: name })
        await expect(row).toContainText(labels['text.bc5a87a757a5'])
        await row.getByRole('button', { name: labels['text.051836569928'], exact: true }).click()
        const editor = page.locator('.target-editor')
        const enabled = editor.getByRole('switch', { name: labels['text.25195ebe3359'], exact: true })
        const save = editor.getByRole('button', { name: labels['text.f5dede740ee0'], exact: true })
        // Offline records remain editable without supplying a fingerprint.
        await editor.getByLabel(labels['text.d44e9b3d3b31'], { exact: true }).fill(name + ' edited')
        await save.click()
        await expect(editor).not.toBeVisible()
        await row.getByRole('button', { name: labels['text.051836569928'], exact: true }).click()
        await enabled.check()
        await save.click()
        await expect(editor.getByText(labels['text.a749b9ef7169'], { exact: true })).toBeVisible()
        expect((await (await page.request.get('/api/targets/' + ids[0])).json()).enabled).toBe(false)
        // Activation uses only the isolated local SSH fixture.
        await editor.getByLabel(labels['text.1c22cc57aee8'], { exact: true }).fill(String(f.target.port))
        await editor.getByLabel(labels['text.79322d7ec7f4'], { exact: true }).fill(f.target.user)
        await editor.getByLabel(labels['text.42ceea448f22'], { exact: true }).fill(f.target.target_password)
        await editor.getByLabel(labels['text.392f6d0403c2'], { exact: true }).fill(f.target.host_fingerprint)
        await save.click()
        await expect(editor).not.toBeVisible()
        await expect(row).toContainText(labels['text.8a4ef3e48e4e'])
        const checked = await page.request.post(`/api/targets/${ids[0]}/test`, { data: {} })
        expect(checked.ok()).toBe(true)
      } finally {
        for (const id of ids) await page.request.delete('/api/targets/' + id, { data: {} })
      }
    })
  }
}
