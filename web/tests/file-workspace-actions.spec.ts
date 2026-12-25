import { test, expect } from '@playwright/test'
import { readFileSync } from 'node:fs'
import { randomUUID } from 'node:crypto'

for (const lang of ['en', 'zh-CN']) {
  for (const theme of ['light', 'dark']) {
    test(`File copy, rename, restored tabs and hover scrollbars (${lang}, ${theme})`, async ({ page, context }) => {
      const fixture = JSON.parse(readFileSync('.test-fixture/connection.json', 'utf8'))
      await context.grantPermissions(['clipboard-read', 'clipboard-write'])
      await page.request.post('/api/login', { data: { username: 'ssh-admin', password: fixture.admin_password } })
      const endpoint = `/api/targets/${fixture.target.id}/files`
      const favoritesEndpoint = `/api/targets/${fixture.target.id}/favorites`
      const home = (await (await page.request.post(endpoint, { data: { op: 'list' } })).json()).path
      const directory = `${home}/workspace-${randomUUID()}`
      const renamedDirectory = directory + " 中文 ' $; renamed"
      const original = directory + '/original.txt'
      const renamed = directory + '/renamed.md'
      const child = directory + '/nested/child.txt'
      const preview = directory + '/nested/preview.svg'
      const remote = async (op: string, path: string, extra = {}) => {
        const response = await page.request.post(endpoint, { data: { op, path, ...extra } })
        expect(response.ok()).toBe(true)
        return response.json()
      }
      const write = async (path: string, content: string) => {
        const file = await remote('read', path)
        await remote('write', path, { content, version: file.version })
      }
      await remote('create', directory, { directory: true })
      const errors: string[] = []
      page.on('pageerror', error => errors.push(error.message))
      try {
        await remote('create', directory + '/nested', { directory: true })
        for (const path of [original, child, preview]) await remote('create', path)
        const longText = Array.from({ length: 100 }, (_, n) => `${n} ${'long fixture line '.repeat(25)}`).join('\n')
        await write(original, longText)
        await write(child, 'child saved text')
        await write(preview, '<svg xmlns="http://www.w3.org/2000/svg" width="10" height="10"><rect width="10" height="10"/></svg>')
        const favorites = [{ path: directory, kind: 'directory' }, { path: child, kind: 'file' }]
        expect((await page.request.post(favoritesEndpoint, { data: { op: 'add', entries: favorites } })).ok()).toBe(true)
        await page.addInitScript(({ id, directory, theme }) => {
          localStorage.setItem('ssh-gateway:theme', theme)
          if (!localStorage.getItem('ssh-gateway:last-directory:' + id)) localStorage.setItem('ssh-gateway:last-directory:' + id, directory)
        }, { id: fixture.target.id, directory, theme })
        await page.setViewportSize({ width: 1000, height: 760 })
        await page.goto(`/?window=1&machine=${fixture.target.id}&lang=${lang}`)
        const machine = page.locator('.machine-page')
        const row = (path: string) => machine.locator('.tree-row').and(machine.getByTitle(path, { exact: true }))
        const action = async (path: string, name: string) => {
          await row(path).click({ button: 'right' })
          const menu = machine.getByRole('menu')
          const bounds = (await menu.boundingBox())!
          expect(bounds.y + bounds.height).toBeLessThanOrEqual(760)
          await menu.getByRole('menuitem', { name, exact: true }).click()
        }
        const renameName = lang === 'en' ? 'Rename' : '重命名'
        const renameDialog = machine.locator('dialog[open]').filter({ has: page.getByRole('heading', { name: renameName, exact: true }) })
        const rename = async (path: string, name: string) => {
          await action(path, renameName)
          await expect(renameDialog.locator('input')).toHaveValue(path.split('/').pop()!)
          await renameDialog.locator('input').fill(name)
          await renameDialog.locator('input').press('Enter')
        }

        await action(original, lang === 'en' ? 'Copy name' : '复制名称')
        await expect.poll(() => page.evaluate(() => navigator.clipboard.readText())).toBe('original.txt')
        await action(original, lang === 'en' ? 'Copy full path' : '复制完整路径')
        await expect.poll(() => page.evaluate(() => navigator.clipboard.readText())).toBe(original)
        await action(original, renameName)
        await renameDialog.locator('input').fill('cancelled.txt')
        await page.keyboard.press('Escape')
        await expect(row(original)).toBeVisible()

        await row(original).dblclick()
        await expect(machine.getByRole('tab', { name: /original.txt/ })).toHaveAttribute('aria-selected', 'true')
        // Both scrollbars stay usable, but disappear when the pointer leaves their region.
        const tree = machine.locator('.tree-scroll')
        const editor = machine.locator('.monaco-editor').first()
        const horizontal = editor.locator('.scrollbar.horizontal').first()
        await machine.locator('.machine-header').hover()
        await expect(horizontal).toHaveCSS('opacity', '0')
        await expect(tree).toHaveCSS('scrollbar-color', 'rgba(0, 0, 0, 0) rgba(0, 0, 0, 0)')
        await editor.hover()
        await expect(horizontal).toHaveCSS('opacity', '1')
        expect(await horizontal.locator('.slider').evaluate(node => node.getBoundingClientRect().width)).toBeGreaterThan(0)
        await tree.hover()
        await expect(tree).not.toHaveCSS('scrollbar-color', 'rgba(0, 0, 0, 0) rgba(0, 0, 0, 0)')
        const before = await tree.evaluate(node => node.scrollTop)
        await page.mouse.wheel(0, 150)
        await expect.poll(() => tree.evaluate(node => node.scrollTop)).toBeGreaterThan(before)
        await expect(horizontal).toHaveCSS('opacity', '0')

        await editor.locator('textarea').focus()
        await page.keyboard.press('Control+Home')
        await page.keyboard.type('unsaved prefix\n')
        await rename(original, '../escape')
        await expect(machine.locator('.file-message.error')).toBeVisible()
        await expect(row(original)).toBeVisible()
        await rename(original, 'nested')
        await expect(machine.locator('.file-message.error')).toContainText(lang === 'en' ? 'already exists' : '同名')
        await expect(row(original)).toBeVisible()
        await rename(original, 'renamed.md')
        await expect(row(renamed)).toBeVisible()
        await expect(machine.getByRole('tab', { name: /renamed.md/ })).toHaveAttribute('aria-selected', 'true')
        await expect(machine.locator('.view-lines')).toContainText('unsaved prefix')
        await machine.getByRole('button', { name: lang === 'en' ? 'Save Ctrl+S' : '保存 Ctrl+S', exact: true }).click()
        await expect.poll(async () => (await remote('read', renamed)).content).toBe('unsaved prefix\n' + longText)
        // Reusing the old remote path must not collide with the renamed Monaco model.
        await remote('create', original)
        await machine.getByRole('button', { name: lang === 'en' ? 'Refresh current directory' : '刷新当前目录', exact: true }).click()
        await row(original).dblclick()
        await expect(machine.getByRole('tab', { name: /original.txt/ })).toHaveAttribute('aria-selected', 'true')
        await machine.getByRole('button', { name: lang === 'en' ? 'Close file original.txt' : '关闭文件 original.txt', exact: true }).click()
        await row(directory + '/nested').click()
        await row(child).dblclick()
        await expect(machine.getByRole('tab', { name: /child.txt/ })).toBeVisible()
        await row(preview).dblclick()
        await expect(machine.getByRole('tab', { name: 'preview.svg', exact: true })).toHaveAttribute('aria-selected', 'true')
        await rename(directory, renamedDirectory.split('/').pop()!)
        await expect(row(renamedDirectory)).toBeVisible()
        await expect(machine.locator('.editor-status')).toContainText(renamedDirectory + '/nested/preview.svg')
        await expect.poll(async () => {
          const entries = await (await page.request.post(favoritesEndpoint, { data: { op: 'read' } })).json()
          return entries.filter((item: { path: string }) => item.path.startsWith(directory)).map((item: { path: string }) => item.path).sort()
        }).toEqual([renamedDirectory, renamedDirectory + '/nested/child.txt'].sort())
        const newFile = renamedDirectory + '/renamed.md'
        await machine.getByRole('tab', { name: /renamed.md/ }).click()
        await editor.locator('textarea').focus()
        await page.keyboard.press('Control+Home')
        await page.keyboard.type('after directory rename\n')
        await machine.getByRole('button', { name: lang === 'en' ? 'Save Ctrl+S' : '保存 Ctrl+S', exact: true }).click()
        await expect.poll(async () => (await remote('read', newFile)).content).toContain('after directory rename\nunsaved prefix')
        await machine.getByRole('tab', { name: 'preview.svg', exact: true }).click()
        await page.reload()
        await expect(machine.getByRole('tab', { name: /renamed.md/ })).toBeVisible()
        await expect(machine.getByRole('tab', { name: /child.txt/ })).toBeVisible()
        await expect(machine.getByRole('tab', { name: 'preview.svg', exact: true })).toHaveAttribute('aria-selected', 'true')
        await expect(machine.getByRole('tab', { name: /original.txt/ })).toHaveCount(0)
        // Closed tabs stay closed, and files removed remotely are skipped during restoration.
        await machine.getByRole('button', { name: lang === 'en' ? 'Close file renamed.md' : '关闭文件 renamed.md', exact: true }).click()
        await remote('delete', renamedDirectory + '/nested/child.txt')
        await page.reload()
        await expect(machine.getByRole('tab', { name: 'preview.svg', exact: true })).toHaveAttribute('aria-selected', 'true')
        await expect(machine.getByRole('tab', { name: /renamed.md|child.txt/ })).toHaveCount(0)
        await expect(machine.locator('.file-message.error')).toHaveCount(0)
        const remembered = await page.evaluate(() => Object.entries(localStorage).filter(([key]) => key.startsWith('ssh-gateway:editor:')))
        expect(remembered).toHaveLength(1)
        expect(remembered[0][0]).toContain('ssh-admin')
        expect(remembered[0][1]).not.toContain('unsaved prefix')
        await row('/').click({ button: 'right' })
        await expect(machine.getByRole('menuitem', { name: renameName, exact: true })).toBeDisabled()
        await page.keyboard.press('Escape')
        expect(errors).toEqual([])
        await page.screenshot({ path: `test-results/file-workspace-${lang}-${theme}.png` })
      } finally {
        await page.request.post(endpoint, { data: { op: 'delete', path: directory } })
        await page.request.post(endpoint, { data: { op: 'delete', path: renamedDirectory } })
        const entries = await (await page.request.post(favoritesEndpoint, { data: { op: 'read' } })).json()
        await page.request.post(favoritesEndpoint, { data: { op: 'remove', entries: entries.filter((item: { path: string }) => item.path.startsWith(directory)) } })
      }
    })
  }
}

test('Restoration respects user selection and isolates remembered tabs by login', async ({ page }) => {
  const fixture = JSON.parse(readFileSync('.test-fixture/connection.json', 'utf8'))
  await page.request.post('/api/login', { data: { username: 'ssh-admin', password: fixture.admin_password } })
  const reads: string[] = []
  let release!: () => void
  const delayed = new Promise<void>(resolve => { release = resolve })
  await page.addInitScript(id => {
    const state = { files: [{ path: '/remembered.txt', preview: false }, { path: '/remembered.txt' }, { path: 'invalid-relative' }], active: '/remembered.txt' }
    localStorage.setItem('ssh-gateway:editor:' + JSON.stringify(['ssh-admin', id, '']), JSON.stringify(state))
    localStorage.setItem('ssh-gateway:editor:' + JSON.stringify(['another-user', id, '']), JSON.stringify({ files: [{ path: '/private-other-user.txt' }], active: '/private-other-user.txt' }))
  }, fixture.target.id)
  await page.route(/\/api\/targets\/[^/]+\/files(?:\?|$)/, async route => {
    const body = route.request().postDataJSON()
    if (body.op === 'list') return route.fulfill({ json: { path: '/', entries: [{ path: '/remembered.txt', name: 'remembered.txt', kind: 'file', size: 0, modified: '' }] } })
    if (body.op !== 'read') return route.continue()
    reads.push(body.path)
    if (reads.length === 1) await delayed
    await route.fulfill({ json: { path: body.path, content: 'restored fixture contents', version: 'fixture-version' } })
  })
  await page.goto(`/?window=1&machine=${fixture.target.id}&lang=en`)
  await expect.poll(() => reads).toEqual(['/remembered.txt'])
  const notes = page.getByRole('tab', { name: /Dashboard/ })
  await notes.click()
  release()
  const remembered = page.getByRole('tab', { name: /remembered.txt/ })
  await expect(remembered).toBeVisible()
  await expect(notes).toHaveAttribute('aria-selected', 'true')
  expect(reads).toEqual(['/remembered.txt'])
  await remembered.click()
  await page.reload()
  await expect(remembered).toHaveAttribute('aria-selected', 'true')
  expect(reads).not.toContain('/private-other-user.txt')
})
