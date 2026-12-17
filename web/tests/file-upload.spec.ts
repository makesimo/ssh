import { test, expect } from '@playwright/test'
import { readFileSync } from 'node:fs'
import { randomUUID } from 'node:crypto'

test('文件上传弹窗支持多选、拖拽追加、移除与同名处理后确认上传', async ({ page }) => {
  const fixture = JSON.parse(readFileSync('.test-fixture/connection.json', 'utf8'))
  await page.request.post('/api/login', { data: { username: 'ssh-admin', password: fixture.admin_password } })

  const endpoint = `/api/targets/${fixture.target.id}/files`
  const home = (await (await page.request.post(endpoint, { data: { op: 'list' } })).json()).path
  const directory = `${home}/upload-dialog-${randomUUID()}`
  const existingPath = `${directory}/existing.txt`

  const remote = async (op: string, path: string, extra = {}) => {
    const response = await page.request.post(endpoint, { data: { op, path, ...extra } })
    expect(response.ok()).toBe(true)
    return response.json()
  }

  await remote('create', directory, { directory: true })
  await remote('create', existingPath)
  const existingFile = await remote('read', existingPath)
  await remote('write', existingPath, { content: 'old-content', version: existingFile.version })

  try {
    await page.addInitScript(({ id, dir }) => {
      localStorage.setItem('ssh-gateway:last-directory:' + id, dir)
    }, { id: fixture.target.id, dir: directory })

    await page.goto(`/?window=1&machine=${encodeURIComponent(fixture.target.id)}&lang=zh-CN`)
    const machine = page.locator('.machine-page')
    await expect(machine.locator('.terminal-tab.active i.online')).toBeVisible()

    const toggleTree = machine.getByRole('button', { name: '显示或收起文件树' })
    if ((await toggleTree.getAttribute('aria-pressed')) !== 'true') await toggleTree.click()

    const dirRow = machine.locator('.tree-row').and(machine.getByTitle(directory, { exact: true }))
    await expect(dirRow).toBeVisible()

    // 1. 右键打开上传弹窗
    await dirRow.click({ button: 'right' })
    await machine.getByRole('menuitem', { name: '上传文件到此目录', exact: true }).click()

    const dialog = machine.locator('dialog.file-upload-dialog[open]')
    await expect(dialog).toBeVisible()
    await expect(dialog.locator('.file-upload-path')).toHaveText(directory)
    await expect(dialog.getByRole('button', { name: '确认上传', exact: true })).toBeDisabled()

    // 监控上传请求，确保确认前不会触发上传
    const uploadedPaths: string[] = []
    page.on('request', req => {
      if (req.method() === 'PUT' && req.url().includes('/transfer?')) {
        uploadedPaths.push(new URL(req.url()).searchParams.get('path') || '')
      }
    })

    // 2. 通过多选文件选择器添加 2 个文件（含 1 个同名文件）
    const chooser = page.waitForEvent('filechooser')
    await dialog.getByRole('button', { name: '选择文件（可多选）' }).click()
    await (await chooser).setFiles([
      { name: 'existing.txt', mimeType: 'text/plain', buffer: Buffer.from('new-content') },
      { name: 'remove-me.txt', mimeType: 'text/plain', buffer: Buffer.from('to-be-removed') },
    ])

    await expect(dialog.locator('.upload-queue-item')).toHaveCount(2)
    await expect(dialog.locator('.upload-conflict-bar')).toContainText('1 个文件与目录中现有文件同名')
    await expect(dialog.getByRole('button', { name: '确认上传 (2)' })).toBeEnabled()
    expect(uploadedPaths).toHaveLength(0)

    // 3. 通过拖拽再追加 1 个文件
    await dialog.locator('.upload-dropzone').evaluate((el) => {
      const dt = new DataTransfer()
      dt.items.add(new File(['dragged-payload'], 'dragged.txt', { type: 'text/plain' }))
      el.dispatchEvent(new DragEvent('dragenter', { bubbles: true, cancelable: true, dataTransfer: dt }))
      el.dispatchEvent(new DragEvent('dragover', { bubbles: true, cancelable: true, dataTransfer: dt }))
      el.dispatchEvent(new DragEvent('drop', { bubbles: true, cancelable: true, dataTransfer: dt }))
    })
    await expect(dialog.locator('.upload-queue-item')).toHaveCount(3)
    await expect(dialog.getByRole('button', { name: '确认上传 (3)' })).toBeEnabled()

    // 4. 移除 remove-me.txt
    await dialog.getByRole('button', { name: '移除 remove-me.txt' }).click()
    await expect(dialog.locator('.upload-queue-item')).toHaveCount(2)
    await expect(dialog.getByRole('button', { name: '确认上传 (2)' })).toBeEnabled()

    // 5. 切换同名策略为「跳过同名」，确认按钮数量变为 1
    await dialog.getByRole('radio', { name: '跳过同名' }).click()
    await expect(dialog.getByRole('button', { name: '确认上传 (1)' })).toBeEnabled()
    expect(uploadedPaths).toHaveLength(0)

    // 6. 确认上传（应仅上传 dragged.txt，跳过 existing.txt）
    await dialog.getByRole('button', { name: '确认上传 (1)' }).click()
    await expect(dialog).toBeHidden()
    await expect(machine.locator('.file-message[role=status]')).toContainText('成功 1 个，跳过 1 个')

    expect(uploadedPaths).toEqual([`${directory}/dragged.txt`])
    expect((await remote('read', `${directory}/dragged.txt`)).content).toBe('dragged-payload')
    expect((await remote('read', existingPath)).content).toBe('old-content')

    // 7. 再次打开弹窗并覆盖同名文件
    await dirRow.click({ button: 'right' })
    await machine.getByRole('menuitem', { name: '上传文件到此目录', exact: true }).click()
    await expect(dialog).toBeVisible()
    const chooser2 = page.waitForEvent('filechooser')
    await dialog.getByRole('button', { name: '选择文件（可多选）' }).click()
    await (await chooser2).setFiles([
      { name: 'existing.txt', mimeType: 'text/plain', buffer: Buffer.from('overwritten-content') },
    ])
    await expect(dialog.locator('.upload-conflict-bar')).toBeVisible()
    await dialog.getByRole('button', { name: '确认上传 (1)' }).click()
    await expect(dialog).toBeHidden()
    await expect(machine.locator('.file-message[role=status]')).toContainText('上传完成')
    expect((await remote('read', existingPath)).content).toBe('overwritten-content')
  } finally {
    await page.request.post(endpoint, { data: { op: 'delete', path: directory, recursive: true } }).catch(() => {})
  }
})
