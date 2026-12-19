import { test, expect } from '@playwright/test'
import { readFileSync } from 'node:fs'

test('Editor defaults to collapsed (0), allows resizing down to 0, and persists adjusted heights', async ({ page, context }) => {
  const fixture = JSON.parse(readFileSync('.test-fixture/connection.json', 'utf8'))
  await page.request.post('/api/login', { data: { username: 'ssh-admin', password: fixture.admin_password } })
  const url = `/?lang=en&window=1&machine=${fixture.target.id}`
  await page.goto(url)
  const divider = page.getByRole('separator', { name: 'Adjust editor and terminal height' })
  await expect(divider).toHaveAttribute('aria-valuenow', '0')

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
  for (let step = 0; step < 16; step++) await page.keyboard.press('ArrowDown')
  await expect(divider).toHaveAttribute('aria-valuenow', '80')
  for (let step = 0; step < 20; step++) await page.keyboard.press('ArrowUp')
  await expect(divider).toHaveAttribute('aria-valuenow', '0')
  await page.reload()
  await expect(divider).toHaveAttribute('aria-valuenow', '0')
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
  await expect(page.locator('.terminal-tab.active i.online')).toBeVisible()
  const divider = page.locator('.machine-divider')
  await expect(divider).toHaveAttribute('aria-valuenow', '0')
  await divider.focus()
  await page.keyboard.press('ArrowDown')
  await expect(divider).toHaveAttribute('aria-valuenow', '5')
  page.on('dialog', dialog => dialog.accept())
  await page.reload()
  await expect(divider).toHaveAttribute('aria-valuenow', '5')
})

test('Right drawer width, tab, and open state are cached per machine with half-width default', async ({ page }) => {
  const fixture = JSON.parse(readFileSync('.test-fixture/connection.json', 'utf8'))
  await page.request.post('/api/login', { data: { username: 'ssh-admin', password: fixture.admin_password } })

  // Create a second target to verify per-machine isolation.
  const peer = { ...fixture.target, id: 'layout-peer-target', name: 'layout-peer-target', slug: 'layout-peer-target', relay_user: 'layout-peer-relay' }
  const createRes = await page.request.post('/api/targets', { data: peer })
  expect(createRes.ok(), await createRes.text()).toBe(true)

  try {
    await page.setViewportSize({ width: 1440, height: 900 })
    await page.goto(`/?lang=en&window=1&machine=${encodeURIComponent(fixture.target.id)}`)
    const handleA = page.getByRole('separator', { name: 'Resize AI panel width', exact: true })
    await expect(handleA).toHaveAttribute('aria-valuenow', '720')
    await expect(handleA).toHaveAttribute('aria-valuemax', '960')
    await expect(page.locator('.machine-ai-panel')).toBeVisible()
    const themeBtn = page.getByRole('button', { name: 'Switch theme', exact: true })
    await expect(themeBtn).toContainText('Dark')
    await themeBtn.click()
    await expect(themeBtn).toContainText('Light')
    await themeBtn.click()
    await expect(themeBtn).toContainText('Dark')

    // Resize Machine A right drawer wider and switch to Info tab.
    await page.locator('.machine-right-drawer [role="tab"]').nth(1).click()
    await expect(page.locator('.machine-ai-panel')).not.toBeVisible()
    await handleA.focus()
    await page.keyboard.press('ArrowLeft')
    await page.keyboard.press('ArrowLeft')
    await expect(handleA).toHaveAttribute('aria-valuenow', '760')

    // Reload Machine A -> restores 760px and Info tab.
    page.on('dialog', dialog => dialog.accept())
    await page.reload()
    await expect(handleA).toHaveAttribute('aria-valuenow', '760')
    await expect(page.locator('.machine-ai-panel')).not.toBeVisible()

    // Open Machine B -> keeps its own default 720px and AI tab (does not inherit Machine A's 760px / Info tab).
    await page.goto(`/?lang=en&window=1&machine=${encodeURIComponent(peer.id)}`)
    const handleB = page.getByRole('separator', { name: 'Resize AI panel width', exact: true })
    await expect(handleB).toHaveAttribute('aria-valuenow', '720')
    await expect(page.locator('.machine-ai-panel')).toBeVisible()

    // Adjust Machine B to 680px and verify Machine A still retains 760px & Info tab.
    await handleB.focus()
    await page.keyboard.press('ArrowRight')
    await page.keyboard.press('ArrowRight')
    await expect(handleB).toHaveAttribute('aria-valuenow', '680')

    await page.goto(`/?lang=en&window=1&machine=${encodeURIComponent(fixture.target.id)}`)
    await expect(page.getByRole('separator', { name: 'Resize AI panel width', exact: true })).toHaveAttribute('aria-valuenow', '760')
    await expect(page.locator('.machine-ai-panel')).not.toBeVisible()
  } finally {
    await page.request.delete(`/api/targets/${encodeURIComponent(peer.id)}`, { data: {} })
  }
})
