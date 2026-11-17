import { test, expect } from '@playwright/test'
import { readFileSync } from 'node:fs'

test('Editor and terminal heights persist locally after dragging, keyboard resizing and reopening', async ({ page, context }) => {
  const fixture = JSON.parse(readFileSync('.test-fixture/connection.json', 'utf8'))
  await page.request.post('/api/login', { data: { username: 'ssh-admin', password: fixture.admin_password } })
  const url = `/?lang=en&window=1&machine=${fixture.target.id}`
  await page.goto(url)
  const divider = page.getByRole('separator', { name: 'Adjust editor and terminal height' })
  const grid = page.locator('.machine-grid')
  const rect = (await grid.boundingBox())!
  const handle = (await divider.boundingBox())!
  await page.mouse.move(handle.x + handle.width / 2, handle.y + handle.height / 2)
  await page.mouse.down()
  await page.mouse.move(handle.x + handle.width / 2, rect.y + rect.height * 0.35)
  await page.mouse.up()
  const saved = Number(await divider.getAttribute('aria-valuenow'))
  expect(saved).toBeCloseTo(35, 0)
  expect(Number(await page.evaluate(() => localStorage.getItem('ssh-gateway:editor-split')))).toBe(saved)
  await divider.focus()
  await page.keyboard.press('ArrowDown')
  await expect(divider).toHaveAttribute('aria-valuenow', String(saved + 5))
  page.on('dialog', dialog => dialog.accept())
  await page.reload()
  await expect(divider).toHaveAttribute('aria-valuenow', String(saved + 5))
  const reopened = await context.newPage()
  try {
    await reopened.goto(url)
    await expect(reopened.locator('.machine-divider')).toHaveAttribute('aria-valuenow', String(saved + 5))
    await reopened.setViewportSize({ width: 800, height: 500 })
    await expect(reopened.locator('.machine-divider')).toHaveAttribute('aria-valuenow', String(saved + 5))
    await reopened.setViewportSize({ width: 1440, height: 1000 })
    const editor = (await reopened.locator('.file-editor').boundingBox())!
    const restoredGrid = (await reopened.locator('.machine-grid').boundingBox())!
    expect(editor.height / restoredGrid.height * 100).toBeCloseTo(saved + 5, 0)
  } finally { await reopened.close() }

  // A desktop restart can change the loopback port and lose origin-specific localStorage.
  await page.evaluate(() => localStorage.removeItem('ssh-gateway:editor-split'))
  await page.reload()
  await expect(divider).toHaveAttribute('aria-valuenow', String(saved + 5))
  await divider.focus()
  for (let step = 0; step < 15; step++) await page.keyboard.press('ArrowDown')
  await expect(divider).toHaveAttribute('aria-valuenow', '75')
  for (let step = 0; step < 15; step++) await page.keyboard.press('ArrowUp')
  await expect(divider).toHaveAttribute('aria-valuenow', '25')
  await page.reload()
  await expect(divider).toHaveAttribute('aria-valuenow', '25')
})

test('Invalid saved layout and unavailable storage do not prevent resizing', async ({ page, context }) => {
  const fixture = JSON.parse(readFileSync('.test-fixture/connection.json', 'utf8'))
  await page.request.post('/api/login', { data: { username: 'ssh-admin', password: fixture.admin_password } })
  await context.addCookies([{ name: 'ssh-gateway-editor-split', value: 'invalid', url: test.info().project.use.baseURL! }])
  await page.addInitScript(() => {
    const original = Storage.prototype.setItem
    Storage.prototype.setItem = function (key, value) {
      if (key === 'ssh-gateway:editor-split') throw new DOMException('Fictional storage failure', 'QuotaExceededError')
      return original.call(this, key, value)
    }
  })
  await page.goto(`/?lang=en&window=1&machine=${fixture.target.id}`)
  const divider = page.locator('.machine-divider')
  await expect(divider).toHaveAttribute('aria-valuenow', '49')
  await divider.focus()
  await page.keyboard.press('ArrowUp')
  await expect(divider).toHaveAttribute('aria-valuenow', '44')
  page.on('dialog', dialog => dialog.accept())
  await page.reload()
  await expect(divider).toHaveAttribute('aria-valuenow', '44')
})
