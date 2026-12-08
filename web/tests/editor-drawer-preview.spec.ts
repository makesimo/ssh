import { test, expect } from '@playwright/test'
import { readFileSync } from 'node:fs'

test('Editor auto-opens on file click, remembers height, supports tab context menu (keeping Notes) and text previews', async ({ page }) => {
  const fixture = JSON.parse(readFileSync('.test-fixture/connection.json', 'utf8'))
  await page.request.post('/api/login', { data: { username: 'ssh-admin', password: fixture.admin_password } })

  // Mock remote files for deterministic testing of md / json / csv / html preview + tab close-others.
  const files: Record<string, string> = {
    '/srv/readme.md': '# Hello Security\n\n- Check **SSH**\n- Check `ports`\n',
    '/srv/config.json': '{"service":"gateway","port":8080,"tls":true}',
    '/srv/metrics.csv': 'host,status,cpu\nprod-01,ok,42%\nprod-02,warn,88%\n',
    '/srv/page.html': '<h1>Sandbox Page</h1><script>window.__xss=1</script>',
  }

  await page.route(`**/api/targets/${encodeURIComponent(fixture.target.id)}/files**`, async route => {
    const body = route.request().postDataJSON() as { op?: string; path?: string }
    if (body?.op === 'list') {
      await route.fulfill({
        json: {
          path: '/',
          entries: [
            { name: 'readme.md', path: '/srv/readme.md', kind: 'file', size: 42, modified: '2026-12-06T00:00:00Z' },
            { name: 'config.json', path: '/srv/config.json', kind: 'file', size: 41, modified: '2026-12-06T00:00:00Z' },
            { name: 'metrics.csv', path: '/srv/metrics.csv', kind: 'file', size: 48, modified: '2026-12-06T00:00:00Z' },
            { name: 'page.html', path: '/srv/page.html', kind: 'file', size: 52, modified: '2026-12-06T00:00:00Z' },
          ],
        },
      })
      return
    }
    if (body?.op === 'read' && body.path && files[body.path]) {
      await route.fulfill({
        json: { path: body.path, content: files[body.path], version: 'v1' },
      })
      return
    }
    await route.continue()
  })

  await page.goto(`/?lang=zh-CN&window=1&machine=${encodeURIComponent(fixture.target.id)}`)
  const machine = page.getByRole('main', { name: '终端机器页面' })
  await expect(machine).toBeVisible()

  // 1. Default editor height is 0 (collapsed); bottom footer bar is removed and save status sits in top tabbar.
  const divider = machine.getByRole('separator', { name: '调整编辑器与终端高度' })
  await expect(divider).toHaveAttribute('aria-valuenow', '0')
  await expect(machine.locator('.machine-grid')).toHaveClass(/editor-collapsed/)
  await expect(machine.locator('footer.editor-status')).toHaveCount(0)
  await expect(machine.locator('.editor-tabbar .editor-status')).toContainText('已保存')

  // 2. Clicking a file in the tree opens the editor automatically.
  const tree = machine.getByRole('tree', { name: '远程文件树' })
  await tree.locator('.tree-row[title="/srv/readme.md"]').click()
  await expect(machine.locator('.machine-grid')).not.toHaveClass(/editor-collapsed/)
  expect(Number(await divider.getAttribute('aria-valuenow'))).toBeGreaterThan(20)

  // Adjust height to ~38%, collapse to 0, then click another file and confirm it restores to ~38%.
  const gridRect = (await machine.locator('.machine-grid').boundingBox())!
  const handleBox = (await divider.boundingBox())!
  await page.mouse.move(handleBox.x + handleBox.width / 2, handleBox.y + handleBox.height / 2)
  await page.mouse.down()
  await page.mouse.move(handleBox.x + handleBox.width / 2, gridRect.y + gridRect.height * 0.38)
  await page.mouse.up()
  const remembered = Number(await divider.getAttribute('aria-valuenow'))
  expect(remembered).toBeCloseTo(38, 0)

  // Collapse back to 0 by dragging to top.
  const handleAfter = (await divider.boundingBox())!
  await page.mouse.move(handleAfter.x + handleAfter.width / 2, handleAfter.y + handleAfter.height / 2)
  await page.mouse.down()
  await page.mouse.move(handleAfter.x + handleAfter.width / 2, gridRect.y + 4)
  await page.mouse.up()
  await expect(divider).toHaveAttribute('aria-valuenow', '0')

  // Clicking config.json restores the remembered height (~38%).
  await tree.locator('.tree-row[title="/srv/config.json"]').click()
  expect(Number(await divider.getAttribute('aria-valuenow'))).toBeCloseTo(remembered, 0)

  // Shrink editor to a shallow non-zero height (~10%), then open another file from the left tree -> expands to at least minimum height (>= 25%).
  const shallowHandle = (await divider.boundingBox())!
  await page.mouse.move(shallowHandle.x + shallowHandle.width / 2, shallowHandle.y + shallowHandle.height / 2)
  await page.mouse.down()
  await page.mouse.move(shallowHandle.x + shallowHandle.width / 2, gridRect.y + gridRect.height * 0.1)
  await page.mouse.up()
  expect(Number(await divider.getAttribute('aria-valuenow'))).toBeLessThan(20)
  await tree.locator('.tree-row[title="/srv/config.json"]').click()
  expect(Number(await divider.getAttribute('aria-valuenow'))).toBeGreaterThanOrEqual(25)

  // 3. Built-in previews for JSON, Markdown, CSV, and sandboxed HTML.
  const previewBtn = machine.locator('.preview-mode-btn')
  await expect(previewBtn).toBeVisible()
  await previewBtn.click()
  await expect(machine.locator('.json-preview')).toContainText('"service": "gateway"')

  await tree.locator('.tree-row[title="/srv/metrics.csv"]').click()
  await previewBtn.click()
  await expect(machine.locator('.csv-preview table')).toContainText('prod-01')
  await expect(machine.locator('.csv-preview table')).toContainText('88%')

  await tree.locator('.tree-row[title="/srv/readme.md"]').click()
  await previewBtn.click()
  await expect(machine.locator('.md-preview h1')).toHaveText('Hello Security')

  await tree.locator('.tree-row[title="/srv/page.html"]').click()
  await previewBtn.click()
  await expect(machine.locator('iframe.html-sandbox-preview')).toHaveAttribute('sandbox', '')

  const html = machine.frameLocator('iframe.html-sandbox-preview')
  await expect(html.getByRole('heading', { name: 'Sandbox Page' })).toBeVisible()
  expect(await html.locator('body').evaluate(() => '__xss' in window)).toBe(false)

  // 4. Tab right-click menu: Copy path, Reveal in file tree (re-opens tree if hidden), and Close other tabs keeping active tab AND Notes.
  const tabs = machine.locator('.file-tabs')
  await expect(tabs.locator('.file-tab')).toHaveCount(5) // Notes + 4 files

  // Copy path from tab menu.
  await tabs.locator('.file-tab').filter({ hasText: 'config.json' }).click({ button: 'right' })
  const tabMenu = page.getByRole('menu', { name: '标签操作菜单', exact: true })
  await expect(tabMenu).toBeVisible()
  const copyItem = tabMenu.getByRole('menuitem', { name: /复制路径/ })
  await expect(copyItem).toContainText('/srv/config.json')
  await copyItem.click()
  await expect(machine.locator('.file-message')).toContainText('已复制路径：/srv/config.json')

  // Hide left tree sidebar, then use tab menu "在文件树中定位" to re-open the tree and highlight the file.
  const treeToggle = machine.locator('button.sidebar-toggle').first()
  await treeToggle.click()
  await expect(machine.locator('.machine-grid')).toHaveClass(/hide-tree/)
  await tabs.locator('.file-tab').filter({ hasText: 'config.json' }).click({ button: 'right' })
  await tabMenu.getByRole('menuitem', { name: '在文件树中定位', exact: true }).click()
  await expect(machine.locator('.machine-grid')).not.toHaveClass(/hide-tree/)
  await expect(tree.locator('.tree-row.selected')).toHaveAttribute('title', '/srv/config.json')

  // Close other tabs keeps active tab AND Notes.
  await tabs.locator('.file-tab').filter({ hasText: 'config.json' }).click({ button: 'right' })
  await expect(tabMenu).toBeVisible()
  await tabMenu.getByRole('menuitem', { name: '关闭其他标签（保留笔记）', exact: true }).click()

  await expect(tabs.locator('.file-tab')).toHaveCount(2)
  await expect(tabs.locator('.file-tab').filter({ hasText: '笔记' })).toHaveCount(1)
  await expect(tabs.locator('.file-tab').filter({ hasText: 'config.json' })).toHaveCount(1)

  // Right-click Notes -> Close all files (keeps Notes).
  await tabs.locator('.file-tab').filter({ hasText: '笔记' }).click({ button: 'right' })
  await tabMenu.getByRole('menuitem', { name: '关闭全部文件（保留笔记）', exact: true }).click()
  await expect(tabs.locator('.file-tab')).toHaveCount(1)
  await expect(tabs.locator('.file-tab').filter({ hasText: '笔记' })).toHaveCount(1)
})
