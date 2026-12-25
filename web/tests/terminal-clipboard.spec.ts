import { test, expect, type WebSocketRoute } from '@playwright/test'
import { readFileSync } from 'node:fs'

for (const [lang, platform] of [['en', 'Linux x86_64'], ['zh-CN', 'Linux x86_64'], ['en', 'Win32'], ['en', 'MacIntel']]) {
  test(`Terminal shortcuts copy selections, paste once and retain Ctrl+C interruption (${lang}, ${platform})`, async ({ page, context }) => {
    const fixture = JSON.parse(readFileSync('.test-fixture/connection.json', 'utf8'))
    await context.grantPermissions(['clipboard-read', 'clipboard-write'])
    await page.addInitScript(value => Object.defineProperty(navigator, 'platform', { value }), platform)
    await page.request.post('/api/login', { data: { username: 'ssh-admin', password: fixture.admin_password } })
    const inputs: string[] = []
    let terminalSocket!: WebSocketRoute
    await page.routeWebSocket(/\/terminal(?:\?|$)/, socket => {
      terminalSocket = socket
      const server = socket.connectToServer()
      socket.onMessage(message => {
        const data = JSON.parse(message.toString())
        if (data.type === 'input') inputs.push(data.data)
        server.send(message)
      })
    })
    await page.goto(`/?lang=${lang}&window=1&machine=${fixture.target.id}&connection=${lang === 'en' ? 'server:default' : 'default'}`)
    await expect(page.locator('.terminal-tab.active i.online')).toBeVisible()
    const terminal = page.locator('.machine-terminal:visible')
    const input = terminal.locator('.xterm-helper-textarea')
    terminalSocket.send(Buffer.from('\r\ncopyfixturetext\r\n'))
    const line = terminal.locator('.xterm-rows > div').filter({ hasText: 'copyfixturetext' })
    await expect(line).toBeVisible()
    const lineBox = (await line.boundingBox())!
    await page.mouse.dblclick(lineBox.x + 20, lineBox.y + lineBox.height / 2)
    const beforeCopy = inputs.length
    await page.keyboard.press('Control+c')
    await expect.poll(() => page.evaluate(() => navigator.clipboard.readText())).toBe('copyfixturetext')
    expect(inputs.slice(beforeCopy)).toEqual([])

    // Clear the selection with a terminal click; Ctrl+C must still reach the remote command.
    await terminal.locator('.xterm-screen').click()
    await page.keyboard.press('Control+c')
    await expect.poll(() => inputs.slice(beforeCopy).join('')).toBe('\x03')

    // Full-screen tools can enable mouse reporting. Plain dragging must still select text.
    for (const mode of [1000, 1002, 1003]) {
      const marker = `mousecopyfixture${mode}`
      terminalSocket.send(Buffer.from(`\x1b[?${mode}h\x1b[?1006h\r\n${marker}\r\n`))
      const mouseLine = terminal.locator('.xterm-rows > div').filter({ hasText: marker })
      await expect(mouseLine).toBeVisible()
      const text = mouseLine.locator('span').filter({ hasText: marker }).first()
      const textBox = (await text.boundingBox())!
      await page.mouse.move(textBox.x + 1, textBox.y + textBox.height / 2)
      const beforeDrag = inputs.length
      await page.mouse.down()
      await page.mouse.move(textBox.x + textBox.width + 1, textBox.y + textBox.height / 2, { steps: 10 })
      await page.mouse.up()
      await page.keyboard.press('Control+c')
      await expect.poll(() => page.evaluate(() => navigator.clipboard.readText())).toBe(marker)
      expect(inputs.slice(beforeDrag)).not.toContain('\x03')
      await page.screenshot({ path: `test-results/terminal-selection-${lang}-${platform.split(' ')[0]}-${mode}.png` })

      // Moving the pointer after releasing a drag must preserve the selection.
      await page.evaluate(() => navigator.clipboard.writeText('selection sentinel'))
      const beforeHover = inputs.length
      await page.mouse.move(textBox.x + textBox.width + 20, textBox.y + textBox.height / 2)
      await page.keyboard.press('Control+c')
      await expect.poll(() => page.evaluate(() => navigator.clipboard.readText())).toBe(marker)
      expect(inputs.slice(beforeHover)).toEqual([])

      // Explicit Ctrl+drag still sends mouse reports to terminal applications.
      const beforeApplicationDrag = inputs.length
      await page.keyboard.down('Control')
      await page.mouse.move(textBox.x + 1, textBox.y + textBox.height / 2)
      await page.mouse.down()
      await page.mouse.move(textBox.x + textBox.width, textBox.y + textBox.height / 2, { steps: 3 })
      await page.mouse.up()
      await page.keyboard.up('Control')
      await expect.poll(() => inputs.slice(beforeApplicationDrag).join('')).toContain('\x1b[<')
      terminalSocket.send(Buffer.from(`\x1b[?${mode}l\x1b[?1006l\r\nmodedisabled${mode}\r\n`))
      await expect.poll(() => terminal.locator('.xterm-screen').innerText()).toContain(`modedisabled${mode}`)
    }
    await terminal.locator('.xterm-screen').click()
    await page.evaluate(() => navigator.clipboard.writeText('pastefixturetext'))
    const beforePaste = inputs.length
    await input.focus()
    await page.keyboard.press('Control+v')
    await expect.poll(() => inputs.slice(beforePaste).join('')).toBe('pastefixturetext')
    await expect.poll(() => terminal.locator('.xterm-screen').innerText()).toContain('pastefixturetext')

    // Browser paste events also work on HTTP where the asynchronous Clipboard API is absent.
    await page.evaluate(async () => {
      await navigator.clipboard.writeText('fallbackfixture')
      Object.defineProperty(navigator, 'clipboard', { configurable: true, value: undefined })
    })
    const beforeFallback = inputs.length
    await page.keyboard.press('Control+v')
    await expect.poll(() => inputs.slice(beforeFallback).join('')).toBe('fallbackfixture')

    // xterm's paste handler preserves bracketed paste and normalizes multiline input.
    terminalSocket.send(Buffer.from('\x1b[?2004h\r\nbracketready\r\n'))
    await expect.poll(() => terminal.locator('.xterm-screen').innerText()).toContain('bracketready')
    const beforeBracketed = inputs.length
    await input.evaluate(element => {
      const clipboard = new DataTransfer()
      clipboard.setData('text/plain', 'line one\r\nline two\n')
      element.dispatchEvent(new ClipboardEvent('paste', { bubbles: true, clipboardData: clipboard }))
    })
    await expect.poll(() => inputs.slice(beforeBracketed).join('')).toBe('\x1b[200~line one\rline two\r\x1b[201~')

    // Clipboard handling is scoped to the terminal and does not intercept editor shortcuts.
    const beforeEditor = inputs.length
    const editor = page.locator('.monaco-editor textarea').first()
    await editor.focus()
    await page.keyboard.type('editorfixture')
    await page.keyboard.press('Control+a')
    await page.keyboard.press('Control+c')
    expect(inputs.slice(beforeEditor)).toEqual([])
  })
}

for (const [lang, labels] of [
  ['zh-CN', { button: '粘贴', dialog: '粘贴到终端', submit: '粘贴到终端', input: '待粘贴内容', httpHint: '非 HTTPS', fallbackHint: '未能直接读取剪贴板' }],
  ['en', { button: 'Paste', dialog: 'Paste to terminal', submit: 'Paste to terminal', input: 'Text to paste', httpHint: 'requires HTTPS', fallbackHint: 'Unable to read the clipboard directly' }],
] as const) {
  test(`Terminal paste button uses readText when available and falls back to paste dialog (${lang})`, async ({ page, context }) => {
    const fixture = JSON.parse(readFileSync('.test-fixture/connection.json', 'utf8'))
    await context.grantPermissions(['clipboard-read', 'clipboard-write'])
    await page.setViewportSize({ width: 390, height: 844 })
    await page.request.post('/api/login', { data: { username: 'ssh-admin', password: fixture.admin_password } })
    const inputs: string[] = []
    let terminalSocket!: WebSocketRoute
    await page.routeWebSocket(/\/terminal(?:\?|$)/, socket => {
      terminalSocket = socket
      const server = socket.connectToServer()
      socket.onMessage(message => {
        const data = JSON.parse(message.toString())
        if (data.type === 'input') inputs.push(data.data)
        server.send(message)
      })
    })
    await page.goto(`/?lang=${lang}&window=1&machine=${fixture.target.id}&connection=${lang === 'en' ? 'server:default' : 'default'}`)
    await expect(page.locator('.terminal-tab.active i.online')).toBeVisible()

    const pasteButton = page.locator('.terminal-tabs-actions').getByRole('button', { name: labels.button, exact: true })
    await expect(pasteButton).toBeVisible()
    await expect(pasteButton).toBeEnabled()

    // 1. Secure context with clipboard.readText(): pastes directly into terminal.
    await page.evaluate(() => navigator.clipboard.writeText('button-readtext-fixture'))
    const beforeDirect = inputs.length
    await pasteButton.click()
    await expect.poll(() => inputs.slice(beforeDirect).join('')).toBe('button-readtext-fixture')

    // 2. Secure context where clipboard.readText() rejects (e.g. iOS user dismissed Paste callout): opens fallback dialog.
    await page.evaluate(() => {
      Object.defineProperty(navigator, 'clipboard', {
        configurable: true,
        value: {
          readText: () => Promise.reject(new DOMException('NotAllowedError')),
        },
      })
    })
    await pasteButton.click()
    const dialog = page.getByRole('dialog', { name: labels.dialog })
    await expect(dialog).toBeVisible()
    await expect(dialog).toContainText(labels.fallbackHint)
    const textarea = dialog.getByLabel(labels.input, { exact: true })
    await expect(textarea).toBeFocused()
    await textarea.fill('fallback-denied-fixture')
    const beforeDenied = inputs.length
    await dialog.getByRole('button', { name: labels.submit, exact: true }).click()
    await expect(dialog).toBeHidden()
    await expect.poll(() => inputs.slice(beforeDenied).join('')).toBe('fallback-denied-fixture')

    // 3. Non-HTTPS / missing clipboard API: opens fallback dialog with HTTP hint and preserves bracketed paste.
    terminalSocket.send(Buffer.from('\x1b[?2004h\r\nmobilebracketready\r\n'))
    await expect.poll(() => page.locator('.machine-terminal:visible .xterm-screen').innerText()).toContain('mobilebracketready')
    await page.evaluate(() => {
      Object.defineProperty(navigator, 'clipboard', { configurable: true, value: undefined })
    })
    await pasteButton.click()
    await expect(dialog).toBeVisible()
    await expect(dialog).toContainText(labels.httpHint)
    await textarea.fill('mobile line 1\nmobile line 2')
    const beforeHttp = inputs.length
    await dialog.getByRole('button', { name: labels.submit, exact: true }).click()
    await expect(dialog).toBeHidden()
    await expect.poll(() => inputs.slice(beforeHttp).join('')).toBe('\x1b[200~mobile line 1\rmobile line 2\x1b[201~')
  })
}
