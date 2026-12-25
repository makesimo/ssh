import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'

function parseAllowedHosts(raw: string | undefined): true | string[] | undefined {
  const value = raw?.trim()
  if (!value) return undefined
  if (value === 'true') return true
  const hosts = value.split(',').map((item) => item.trim()).filter(Boolean)
  return hosts.length > 0 ? hosts : undefined
}

const nodeEnv = (globalThis as { process?: { env?: Record<string, string | undefined> } }).process?.env ?? {}

function parseHmrConfig() {
  const host = nodeEnv.VITE_HMR_HOST?.trim()
  const protocol = nodeEnv.VITE_HMR_PROTOCOL?.trim()
  const clientPortRaw = nodeEnv.VITE_HMR_CLIENT_PORT?.trim()
  const clientPort = clientPortRaw ? Number(clientPortRaw) : undefined
  if (!host && !protocol && !clientPort) return undefined
  return {
    ...(host ? { host } : {}),
    ...(protocol ? { protocol } : {}),
    ...(clientPort && Number.isInteger(clientPort) && clientPort > 0 ? { clientPort } : {}),
  }
}

export default defineConfig(({ mode }) => {
  const apiTarget = nodeEnv.VITE_API_TARGET?.trim() || 'http://127.0.0.1:8080'
  const allowedHosts = parseAllowedHosts(nodeEnv.VITE_ALLOWED_HOSTS)
  const hmr = parseHmrConfig()
  return {
    build: { outDir: mode === 'desktop' ? '../desktop/frontend/dist' : 'dist', emptyOutDir: true },
    plugins: [vue()],
    server: {
      ...(allowedHosts ? { allowedHosts } : {}),
      ...(hmr ? { hmr } : {}),
      proxy: {
        '/api': { target: apiTarget, ws: true, changeOrigin: false },
        '/proxy/mappings': { target: apiTarget, ws: true, changeOrigin: false },
        '/downloads': { target: apiTarget, changeOrigin: false },
      },
    },
  }
})
