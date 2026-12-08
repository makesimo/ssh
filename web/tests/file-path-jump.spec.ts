import { test, expect } from '@playwright/test'
import { readFileSync } from 'node:fs'
import { randomUUID } from 'node:crypto'

for (const lang of ['en', 'zh-CN']) {
  for (const theme of ['light', 'dark']) {
    test(`Quick path jump navigates to directories, home paths, and files (${lang}, ${theme})`, async ({ page }) => {
      const fixture = JSON.parse(readFileSync('.test-fixture/connection.json', 'utf8'))
      await page.request.post('/api/login', { data: { username: 'ssh-admin', password: fixture.admin_password } })
      const endpoint = `/api/targets/${fixture.target.id}/files`
      const remote = async (op: string, path: string, extra = {}) => {
        const response = await page.request.post(endpoint, { data: { op, path, ...extra } })
        expect(response.ok()).toBe(true)
        return response.json()
      }
      const home = (await remote('list', '')).path as string
      const baseName = `path-jump-${randomUUID()}`
      const baseDir = `${home}/${baseName}`
      const deepDir = `${baseDir}/nested/sub dir`
      const filePath = `${deepDir}/hello.txt`
      await remote('create', baseDir, { directory: true })
      const errors: string[] = []
      page.on('pageerror', error => errors.push(error.message))
      try {
        await remote('create', `${baseDir}/nested`, { directory: true })
        await remote('create', deepDir, { directory: true })
        await remote('create', filePath)
        const created = await remote('read', filePath)
        await remote('write', filePath, { content: 'quick jump content\n', version: created.version })

        await page.addInitScript(({ theme }) => {
          localStorage.setItem('ssh-gateway:theme', theme)
          localStorage.setItem('ssh-gateway:tree-width', '180')
        }, { theme })
        await page.goto(`/?window=1&machine=${fixture.target.id}&lang=${lang}`)
        const machine = page.locator('.machine-page')
        await expect(machine.locator('.terminal-tab.active i.online')).toBeVisible()

        const pathBar = machine.locator('.tree-path-bar')
        const input = pathBar.getByRole('textbox', { name: lang === 'en' ? 'Go to path' : '直达路径', exact: true })
        const submit = pathBar.getByRole('button', { name: lang === 'en' ? 'Navigate to path' : '前往路径', exact: true })
        const selectedRow = machine.locator('[role="treeitem"][aria-selected="true"] > .tree-row')

        // Narrow tree width keeps the path bar at the bottom within bounds without horizontal overflow.
        await expect(input).toBeVisible()
        expect(await pathBar.evaluate(node => node.scrollWidth <= node.clientWidth)).toBe(true)
        const treeBox = (await machine.locator('.tree-scroll').boundingBox())!
        const footerBox = (await machine.locator('.file-footer').boundingBox())!
        const barBox = (await pathBar.boundingBox())!
        expect(barBox.y).toBeGreaterThanOrEqual(footerBox.y + footerBox.height - 1)
        expect(barBox.y).toBeGreaterThan(treeBox.y)

        // Direct jump to a deep directory with spaces and trailing slash via Enter.
        await input.fill(`${deepDir}/`)
        await input.press('Enter')
        await expect(selectedRow).toHaveAttribute('title', deepDir)
        await expect(input).toHaveValue(deepDir)

        // Home (~) and home-relative (~/...) jumps via submit button.
        await input.fill('~')
        await submit.click()
        await expect(selectedRow).toHaveAttribute('title', home)
        await expect(input).toHaveValue(home)

        await input.fill(`~/${baseName}/nested`)
        await submit.click()
        await expect(selectedRow).toHaveAttribute('title', `${baseDir}/nested`)
        await expect(input).toHaveValue(`${baseDir}/nested`)

        // Direct jump to a file locates it in the tree and opens it in the editor.
        await input.fill(`~/${baseName}/nested/sub dir/hello.txt`)
        await input.press('Enter')
        await expect(selectedRow).toHaveAttribute('title', filePath)
        await expect(input).toHaveValue(deepDir)
        await expect(machine.getByRole('tab', { name: /hello\.txt/ })).toHaveAttribute('aria-selected', 'true')
        await expect(machine.locator('.view-lines')).toContainText('quick jump content')

        // Invalid relative path shows inline error without triggering connection failure modal.
        await input.fill('relative/path')
        await input.press('Enter')
        const pathError = machine.locator('.tree-path-error')
        await expect(pathError).toContainText(lang === 'en' ? 'starting with / or ~' : '以 / 或 ~ 开头')
        await expect(machine.locator('dialog[open]')).toHaveCount(0)
        await expect(selectedRow).toHaveAttribute('title', filePath)

        // Non-existent path shows localized 404 inline error and Escape restores the current directory.
        await input.fill(`${deepDir}/missing-entry`)
        await input.press('Enter')
        await expect(pathError).toContainText(lang === 'en' ? 'Path does not exist' : '路径不存在')
        await expect(machine.locator('dialog[open]')).toHaveCount(0)
        await input.press('Escape')
        await expect(pathError).toHaveCount(0)
        await expect(input).toHaveValue(deepDir)

        // Disconnecting terminals disables the path bar controls.
        await machine.getByRole('button', { name: lang === 'en' ? 'Close Terminal 1' : '关闭终端 1', exact: true }).click()
        await expect(input).toBeDisabled()
        await expect(submit).toBeDisabled()
        expect(errors).toEqual([])
      } finally {
        await page.request.post(endpoint, { data: { op: 'delete', path: baseDir } })
      }
    })
  }
}
