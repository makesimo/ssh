import { test, expect } from '@playwright/test'
import { readFileSync } from 'node:fs'
import { randomUUID } from 'node:crypto'

for (const lang of ['en', 'zh-CN']) {
  for (const theme of ['light', 'dark']) {
    test(`Context-menu deletion, grouping, confirmation and recursive cleanup (${lang}, ${theme})`, async ({ page }) => {
      const fixture = JSON.parse(readFileSync('.test-fixture/connection.json', 'utf8'))
      await page.request.post('/api/login', { data: { username: 'ssh-admin', password: fixture.admin_password } })
      const endpoint = `/api/targets/${fixture.target.id}/files`
      const favoritesEndpoint = `/api/targets/${fixture.target.id}/favorites`
      const home = (await (await page.request.post(endpoint, { data: { op: 'list' } })).json()).path
      const directory = `${home}/delete-${randomUUID()} 中文 ' $; dir`
      const nested = directory + '/nested'
      const document = nested + '/draft.txt'
      const image = nested + '/preview.svg'
      const file = directory + '/single.txt'
      const create = async (path: string, directory = false) => {
        expect((await page.request.post(endpoint, { data: { op: 'create', path, directory } })).ok()).toBe(true)
      }
      await create(directory, true)
      try {
        await create(nested, true)
        for (const path of [document, image, file]) await create(path)
        const read = await (await page.request.post(endpoint, { data: { op: 'read', path: image } })).json()
        expect((await page.request.post(endpoint, { data: {
          op: 'write', path: image, version: read.version,
          content: '<svg xmlns="http://www.w3.org/2000/svg" width="10" height="10"><rect width="10" height="10"/></svg>',
        } })).ok()).toBe(true)
        const favorites = [directory, nested, document].map(path => ({ path, kind: path === document ? 'file' : 'directory' }))
        expect((await page.request.post(favoritesEndpoint, { data: { op: 'add', entries: favorites } })).ok()).toBe(true)
        await page.addInitScript(({ id, directory, theme }) => {
          localStorage.setItem('ssh-gateway:theme', theme)
          localStorage.setItem('ssh-gateway:last-directory:' + id, directory)
          // Exercise wrapping at the minimum supported sidebar width.
          localStorage.setItem('ssh-gateway:tree-width', '180')
        }, { id: fixture.target.id, directory, theme })
        await page.setViewportSize({ width: 900, height: 700 })
        await page.goto(`/?window=1&machine=${fixture.target.id}&lang=${lang}`)
        const machine = page.locator('.machine-page')
        await expect(machine).toHaveAttribute('data-theme', theme)
        const row = (path: string) => machine.locator('.tree-row').and(machine.getByTitle(path, { exact: true }))
        const directoryRow = row(directory)
        const confirmName = lang === 'en' ? 'Confirm deletion' : '确认删除'
        const cancelName = lang === 'en' ? 'Cancel' : '取消'
        const deleteName = lang === 'en' ? 'Delete' : '删除'
        const menu = machine.getByRole('menu')
        const deleteGroup = menu.getByRole('group', { name: lang === 'en' ? 'Deletion' : '删除操作', exact: true })
        const deleteEntry = async (path: string, keyboard = false) => {
          await row(path).click({ button: 'right' })
          const action = deleteGroup.getByRole('menuitem', { name: deleteName, exact: true })
          if (keyboard) { await action.focus(); await page.keyboard.press('Enter') }
          else await action.click()
        }
        const heading = machine.locator('.system-tree-heading')
        await expect(heading.getByRole('button')).toHaveCount(3)
        await expect(machine.getByRole('button', { name: lang === 'en' ? 'Delete selected item' : '删除选中项', exact: true })).toHaveCount(0)
        expect(await heading.evaluate(node => node.scrollWidth <= node.clientWidth)).toBe(true)

        await row(file).click({ button: 'right' })
        const groups = menu.getByRole('group')
        await expect(groups).toHaveCount(5)
        expect(await groups.evaluateAll(elements => elements.map(element => element.getAttribute('aria-label')))).toEqual(lang === 'en'
          ? ['Directory and terminal', 'File actions', 'File transfer', 'Create', 'Deletion']
          : ['目录与终端', '文件操作', '文件传输', '新建', '删除操作'])
        await expect(menu.getByRole('separator')).toHaveCount(4)
        await expect(deleteGroup.getByRole('menuitem')).toHaveCount(1)
        await expect(menu.getByRole('group', { name: lang === 'en' ? 'File transfer' : '文件传输', exact: true }).getByRole('menuitem')).toHaveCount(2)
        const bounds = (await menu.boundingBox())!
        expect(bounds.y + bounds.height).toBeLessThanOrEqual(700)
        await page.screenshot({ path: `test-results/file-menu-${lang}-${theme}.png` })
        await page.keyboard.press('Escape')

        // A file is removed only after explicit confirmation; keyboard cancellation keeps it.
        await deleteEntry(file, true)
        const dialog = machine.locator('dialog[open]').filter({ has: page.getByRole('button', { name: confirmName, exact: true }) })
        await expect(dialog).toContainText(file)
        await page.keyboard.press('Escape')
        await expect(dialog).toHaveCount(0)
        expect((await page.request.post(endpoint, { data: { op: 'read', path: file } })).ok()).toBe(true)
        await deleteEntry(file)
        await dialog.getByRole('button', { name: confirmName, exact: true }).click()
        await expect(row(file)).toHaveCount(0)
        expect((await page.request.post(endpoint, { data: { op: 'read', path: file } })).status()).toBe(404)

        // Open descendants in both the editor and preview before deleting their directory.
        await row(nested).click()
        await row(document).dblclick()
        await expect(machine.getByRole('tab', { name: /draft.txt/ })).toBeVisible()
        await machine.locator('.monaco-editor textarea').first().focus()
        await page.keyboard.type('unsaved deletion test')
        await row(image).dblclick()
        await expect(machine.getByRole('tab', { name: 'preview.svg', exact: true })).toHaveAttribute('aria-selected', 'true')
        await deleteEntry(directory)
        await expect(dialog).toContainText(lang === 'en' ? 'deleted recursively' : '递归删除')
        await expect(dialog).toContainText(lang === 'en' ? 'Unsaved' : '未保存')
        await dialog.getByRole('button', { name: cancelName, exact: true }).click()
        await expect(directoryRow).toBeVisible()
        await deleteEntry(directory)
        await dialog.getByRole('button', { name: confirmName, exact: true }).click()
        await expect(directoryRow).toHaveCount(0)
        await expect(machine.getByRole('tab', { name: /draft.txt|preview.svg/ })).toHaveCount(0)
        await expect(machine.locator('.tree-row.selected')).toHaveAttribute('title', home)
        await expect.poll(() => page.evaluate(id => localStorage.getItem('ssh-gateway:last-directory:' + id), fixture.target.id)).toBe(home)
        await expect.poll(async () => {
          const saved = await (await page.request.post(favoritesEndpoint, { data: { op: 'read' } })).json()
          return saved.some((entry: { path: string }) => entry.path === directory || entry.path.startsWith(directory + '/'))
        }).toBe(false)
        expect((await page.request.post(endpoint, { data: { op: 'list', path: nested } })).status()).toBe(404)
        await machine.getByRole('button', { name: lang === 'en' ? 'Refresh current directory' : '刷新当前目录', exact: true }).click()
        await expect(machine.locator('.tree-row.selected')).toHaveAttribute('title', home)

        // Root deletion remains disabled in the context menu.
        const rootRow = machine.locator('.tree-row[title="/"]')
        await rootRow.click({ button: 'right' })
        await expect(machine.getByRole('menuitem', { name: deleteName, exact: true })).toBeDisabled()
        await page.keyboard.press('Escape')
        await page.screenshot({ path: `test-results/file-delete-${lang}-${theme}.png` })
      } finally {
        await page.request.post(endpoint, { data: { op: 'delete', path: directory } })
        await page.request.post(favoritesEndpoint, { data: { op: 'remove', entries: [directory, nested, document].map(path => ({ path, kind: path === document ? 'file' : 'directory' })) } })
      }
    })
  }
}

test('Failed deletion preserves the selected file and can be retried without duplicate requests', async ({ page }) => {
  const fixture = JSON.parse(readFileSync('.test-fixture/connection.json', 'utf8'))
  await page.request.post('/api/login', { data: { username: 'ssh-admin', password: fixture.admin_password } })
  let deleted = false, attempts = 0
  let release!: () => void
  const pending = new Promise<void>(resolve => { release = resolve })
  await page.route(/\/api\/targets\/[^/]+\/files(?:\?|$)/, async route => {
    const body = route.request().postDataJSON()
    if (body.op === 'list') return route.fulfill({ json: { path: '/', entries: deleted ? [] : [{ name: 'keep.txt', path: '/keep.txt', kind: 'file', size: 0, modified: '' }] } })
    if (body.op !== 'delete') return route.continue()
    attempts++
    if (attempts === 1) {
      await pending
      return route.fulfill({ status: 403, json: { error: 'Permission denied' } })
    }
    deleted = true
    await route.fulfill({ json: { ok: true } })
  })
  await page.goto(`/?window=1&machine=${fixture.target.id}&lang=en`)
  const row = page.locator('.tree-row[title="/keep.txt"]')
  await row.click({ button: 'right' })
  const button = page.getByRole('menuitem', { name: 'Delete', exact: true })
  await button.click()
  await page.getByRole('button', { name: 'Confirm deletion', exact: true }).click()
  await row.click({ button: 'right' })
  await expect(page.getByRole('menuitem', { name: 'Delete', exact: true })).toBeDisabled()
  await page.keyboard.press('Escape')
  expect(attempts).toBe(1)
  release()
  await expect(page.locator('.file-message.error[role="alert"]')).toContainText('Permission denied')
  await expect(row).toHaveClass(/selected/)
  await row.click({ button: 'right' })
  await expect(button).toBeEnabled()
  await button.click()
  await page.getByRole('button', { name: 'Confirm deletion', exact: true }).click()
  await expect(row).toHaveCount(0)
  expect(attempts).toBe(2)
})
