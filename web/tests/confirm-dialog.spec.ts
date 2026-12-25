import { test, expect } from '@playwright/test'
import { readFileSync } from 'node:fs'

test('Themed confirm dialog cancels, closes with Escape, follows the theme, and confirms deletion', async ({ page }) => {
  const fixture = JSON.parse(readFileSync('.test-fixture/connection.json', 'utf8'))
  const nativeDialogs: string[] = []
  page.on('dialog', async dialog => { nativeDialogs.push(dialog.type()); await dialog.dismiss() })
  await page.goto('/')
  await page.getByLabel('管理员密码').fill(fixture.admin_password)
  await page.getByRole('button', { name: '进入中转台' }).click()
  await expect(page.getByRole('heading', { name: 'SSH 连接', exact: true })).toBeVisible()

  const name = `Confirm Demo ${Date.now()}`
  const created = await page.request.post('/api/keys', { data: { name, tag: 'Demo', key: 'sk-fictional-confirm-dialog-000' } })
  expect(created.ok(), await created.text()).toBeTruthy()
  await page.getByRole('button', { name: 'API Keys', exact: true }).click()

  const trigger = page.locator('.apikey-selector-trigger')
  const openDeleteForKey = async () => {
    await trigger.click()
    const item = page.locator('.apikey-selector-panel .apikey-list-item').filter({ hasText: name })
    await expect(item).toHaveCount(1)
    await item.locator('.apikey-icon-btn.danger').click()
  }

  const confirm = page.getByRole('dialog', { name: '确认操作' })
  const cancel = confirm.getByRole('button', { name: '取消', exact: true })
  const accept = confirm.getByRole('button', { name: '确认', exact: true })

  // Cancel keeps the item; destructive confirmations focus Cancel and use the danger style.
  await openDeleteForKey()
  await expect(confirm).toBeVisible()
  await expect(confirm).toContainText(name)
  await expect(cancel).toBeFocused()
  await expect(accept).toHaveClass(/\bdanger\b/)
  const lightBackground = await confirm.evaluate(el => getComputedStyle(el).backgroundColor)
  await cancel.click()
  await expect(confirm).not.toBeVisible()

  // Escape dismisses without deleting.
  await openDeleteForKey()
  await expect(confirm).toBeVisible()
  await page.keyboard.press('Escape')
  await expect(confirm).not.toBeVisible()

  // The dialog uses the global dark tokens and fits a narrow screen.
  await page.evaluate(() => { document.documentElement.dataset.theme = 'dark' })
  await page.setViewportSize({ width: 390, height: 844 })
  await openDeleteForKey()
  await expect(confirm).toBeVisible()
  const darkBackground = await confirm.evaluate(el => getComputedStyle(el).backgroundColor)
  expect(darkBackground).not.toBe(lightBackground)
  expect(await confirm.evaluate(el => el.scrollWidth <= el.clientWidth)).toBeTruthy()
  await expect(accept).toBeInViewport()
  await page.screenshot({ path: test.info().outputPath('confirm-dialog-dark-mobile.png') })

  // Confirm deletes.
  await accept.click()
  await expect(confirm).not.toBeVisible()
  await trigger.click()
  await expect(page.locator('.apikey-selector-panel .apikey-list-item').filter({ hasText: name })).toHaveCount(0)
  expect(nativeDialogs).toEqual([])
})
