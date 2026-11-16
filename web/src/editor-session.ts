export interface EditorSession {
  files: { path: string; preview: boolean }[]
  active: string
}

// Remember paths and the active tab only; file contents and unsaved edits stay in memory.
export function editorSession(workspace: string) {
  const key = `ssh-gateway:editor:${workspace}`
  const cookie = `ssh-gateway-editor-${encodeURIComponent(workspace)}`
  function read(): EditorSession {
    try {
      const stored = document.cookie.split('; ').find(value => value.startsWith(cookie + '='))?.slice(cookie.length + 1)
      const value = JSON.parse(stored ? decodeURIComponent(stored) : localStorage.getItem(key) || 'null')
      const files: EditorSession['files'] = []
      if (Array.isArray(value?.files)) {
        for (const file of value.files.slice(0, 50)) {
          if (typeof file?.path !== 'string' || !file.path.startsWith('/') || file.path === '/' || file.path.length > 4096 || file.path.includes('\0') || files.some(item => item.path === file.path)) continue
          files.push({ path: file.path, preview: file.preview === true })
        }
      }
      return { files, active: typeof value?.active === 'string' ? value.active : '' }
    } catch { return { files: [], active: '' } }
  }
  function write(value: EditorSession) {
    const json = JSON.stringify(value)
    try { localStorage.setItem(key, json) } catch {}
    // Desktop loopback ports can change between launches; cookies survive that change.
    const encoded = encodeURIComponent(json)
    document.cookie = encoded.length + cookie.length < 3800
      ? `${cookie}=${encoded}; Path=/; Max-Age=31536000; SameSite=Strict`
      : `${cookie}=; Path=/; Max-Age=0; SameSite=Strict`
  }
  return { read, write }
}
