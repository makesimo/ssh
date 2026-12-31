import { test, expect } from '@playwright/test'
import { readFileSync } from 'node:fs'

test('Center column merges dashboard, files, and terminals into one full-height tab bar without auto-opening a terminal', async ({ page }) => {
  const fixture = JSON.parse(readFileSync('.test-fixture/connection.json', 'utf8'))
  await page.request.post('/api/login', { data: { username: 'ssh-admin', password: fixture.admin_password } })
  await page.setViewportSize({ width: 1440, height: 900 })
  await page.goto(`/?lang=en&window=1&machine=${fixture.target.id}`)

  const machine = page.locator('.machine-page')
  await expect(machine).toBeVisible()
  // No vertical split divider; no terminal opened by default; no Connection diagnostics button or status pill in header.
  await expect(machine.locator('.machine-divider')).toHaveCount(0)
  await expect(machine.locator('.terminal-tab')).toHaveCount(0)
  await expect(machine.getByRole('button', { name: 'Connection diagnostics', exact: true })).toHaveCount(0)
  await expect(machine.locator('.machine-connection')).toHaveCount(0)
  await expect(machine.locator('.machine-header .info-toggle-button')).toHaveText('')

  // Center pane uses the full height of the grid row and defaults to the Dashboard tab.
  const gridBox = (await machine.locator('.machine-grid').boundingBox())!
  const editorBox = (await machine.locator('.file-editor').boundingBox())!
  expect(Math.abs(editorBox.height - gridBox.height)).toBeLessThanOrEqual(4)
  await expect(machine.locator('.file-tab.is-dashboard')).toHaveClass(/\bactive\b/)
  await expect(machine.locator('.machine-dashboard-stage')).toBeVisible()
  await expect(machine.locator('.editor-actions')).toHaveCount(0)
  await expect(machine.locator('.terminal-tabs-actions')).toBeHidden()

  // Dashboard/file tabs stay on the left; terminal tabs stay on the right of the unified tab bar.
  const dashTabBox = (await machine.locator('.file-tab.is-dashboard').boundingBox())!
  const newTermBtn = machine.locator('.new-terminal-tab-btn')
  await expect(newTermBtn).toBeVisible()
  const newTermBox = (await newTermBtn.boundingBox())!
  expect(newTermBox.x).toBeGreaterThan(dashTabBox.x + dashTabBox.width + 80)
  await newTermBtn.click()
  await expect(machine.locator('.terminal-tab.active i.online')).toBeVisible()
  const activeTermTabBox = (await machine.locator('.terminal-tab.active').boundingBox())!
  expect(activeTermTabBox.x).toBeGreaterThan(dashTabBox.x + dashTabBox.width)
  await expect(machine.locator('.terminal-tabs-actions')).toBeVisible()
  await expect(machine.locator('.editor-actions')).toHaveCount(0)
  // Terminal action bar is a single bottom row by default; Quick Actions expands ABOVE it on click.
  const actionsBox = (await machine.locator('.terminal-tabs-actions').boundingBox())!
  const termBodyBox = (await machine.locator('.machine-terminal:visible').boundingBox())!
  expect(actionsBox.y).toBeGreaterThanOrEqual(termBodyBox.y + termBodyBox.height - 2)
  await expect(machine.locator('.terminal-quick-actions')).toBeHidden()
  const quickToggle = machine.locator('.terminal-quick-toggle-btn')
  await expect(quickToggle).toHaveAttribute('aria-expanded', 'false')
  await quickToggle.click()
  await expect(quickToggle).toHaveAttribute('aria-expanded', 'true')
  await expect(machine.locator('.terminal-quick-actions')).toBeVisible()
  const quickBox = (await machine.locator('.terminal-quick-actions').boundingBox())!
  const actionsBoxAfter = (await machine.locator('.terminal-tabs-actions').boundingBox())!
  expect(quickBox.y + quickBox.height).toBeLessThanOrEqual(actionsBoxAfter.y + 2)
  await quickToggle.click()
  await expect(machine.locator('.terminal-quick-actions')).toBeHidden()
  // AI session bar shows AI Assistant title label.
  await expect(machine.locator('.ai-session-title')).toHaveText('AI Assistant')
  const termAreaBox = (await machine.locator('.terminal-area').boundingBox())!
  expect(termAreaBox.height).toBeGreaterThan(gridBox.height - 60)

  // No inline close × buttons on tabs; active tab uses raised folder-tab color without inner button border.
  await expect(machine.locator('.file-tab button:has-text("×"), .terminal-tab button:has-text("×")')).toHaveCount(0)
  expect(await machine.locator('.terminal-tab.active > button').evaluate(el => getComputedStyle(el).backgroundColor)).toBe('rgba(0, 0, 0, 0)')
  expect(await machine.locator('.terminal-tab.active').evaluate(el => getComputedStyle(el).boxShadow)).not.toBe('none')
  // Right-aligned Mapping & Reconnect buttons sit on the right side of the terminal action row.
  const clearBox = (await machine.locator('.terminal-clear-button').boundingBox())!
  const reconnectBox = (await machine.locator('.terminal-tabs-actions-right button').last().boundingBox())!
  expect(reconnectBox.x).toBeGreaterThan(clearBox.x + clearBox.width)

  // Switch back to Dashboard -> terminal stays connected in the background.
  await machine.locator('.file-tab.is-dashboard button[role="tab"]').click()
  await expect(machine.locator('.machine-dashboard-stage')).toBeVisible()
  await expect(machine.locator('.terminal-tab i.online')).toBeVisible()
  await expect(machine.locator('.editor-actions')).toHaveCount(0)

  // Close the terminal tab via right-click context menu -> returns cleanly to Dashboard with no open terminals.
  await machine.locator('.terminal-tab').click({ button: 'right' })
  const termMenu = page.getByRole('menu', { name: 'Terminal tab menu', exact: true })
  await expect(termMenu).toBeVisible()
  await termMenu.getByRole('menuitem', { name: 'Close terminal', exact: true }).click()
  await expect(machine.locator('.terminal-tab')).toHaveCount(0)
  await expect(machine.locator('.machine-dashboard-stage')).toBeVisible()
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

    // Desktop right drawer has no redundant sub-tab bar; switch to Machine Info directly from top header button.
    await expect(page.locator('.right-drawer-tabs')).toHaveCount(0)
    await page.locator('.machine-header .info-toggle-button').click()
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

test('Page reload restores at least one terminal when a terminal was open before reload', async ({ page }) => {
  const fixture = JSON.parse(readFileSync('.test-fixture/connection.json', 'utf8'))
  await page.request.post('/api/login', { data: { username: 'ssh-admin', password: fixture.admin_password } })
  await page.setViewportSize({ width: 1440, height: 900 })
  await page.goto(`/?lang=en&window=1&machine=${encodeURIComponent(fixture.target.id)}`)

  const machine = page.locator('.machine-page')
  await expect(machine).toBeVisible()
  await expect(machine.locator('.terminal-tab')).toHaveCount(0)

  // Reload without any open terminal -> stays on Dashboard without opening a terminal.
  await page.reload()
  await expect(machine.locator('.terminal-tab')).toHaveCount(0)
  await expect(machine.locator('.machine-dashboard-stage')).toBeVisible()

  // Open two terminals while viewing terminal tab -> reload restores one active online terminal.
  const newTermBtn = machine.locator('.new-terminal-tab-btn')
  await newTermBtn.click()
  await expect(machine.locator('.terminal-tab i.online')).toHaveCount(1)
  await newTermBtn.click()
  await expect(machine.locator('.terminal-tab i.online')).toHaveCount(2)

  page.once('dialog', dialog => dialog.accept())
  await page.reload()
  await expect(machine.locator('.terminal-tab')).toHaveCount(1)
  await expect(machine.locator('.terminal-tab.active i.online')).toBeVisible()
  await expect(machine.locator('.machine-terminal:visible')).toBeVisible()

  // Switch back to Dashboard while terminal remains open -> reload still opens one terminal in background and keeps Dashboard active.
  await machine.locator('.file-tab.is-dashboard button[role="tab"]').click()
  await expect(machine.locator('.machine-dashboard-stage')).toBeVisible()
  page.once('dialog', dialog => dialog.accept())
  await page.reload()
  await expect(machine.locator('.terminal-tab')).toHaveCount(1)
  await expect(machine.locator('.terminal-tab i.online')).toHaveCount(1)
  await expect(machine.locator('.machine-dashboard-stage')).toBeVisible()

  // Close all terminals -> reload no longer auto-opens a terminal.
  await machine.locator('.terminal-tab').click({ button: 'right' })
  const termMenu = page.getByRole('menu', { name: 'Terminal tab menu', exact: true })
  await expect(termMenu).toBeVisible()
  await termMenu.getByRole('menuitem', { name: 'Close all terminals', exact: true }).click()
  await expect(machine.locator('.terminal-tab')).toHaveCount(0)

  await page.reload()
  await expect(machine.locator('.terminal-tab')).toHaveCount(0)
  await expect(machine.locator('.machine-dashboard-stage')).toBeVisible()
})
