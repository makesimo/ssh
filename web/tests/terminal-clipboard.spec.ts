import { test, expect, type WebSocketRoute } from '@playwright/test'
import { readFileSync } from 'node:fs'

for (const lang of ['en', 'zh-CN']) {
  test(`Terminal shortcuts copy selections, paste once and retain Ctrl+C interruption (${lang})`, async ({ page, context }) => {
    const fixture = JSON.parse(readFileSync('.test-fixture/connection.json', 'utf8'))
    await context.grantPermissions(['clipboard-read', 'clipboard-write'])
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
