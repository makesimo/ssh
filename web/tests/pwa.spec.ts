import { test, expect } from '@playwright/test'

test('暴露有效 PWA manifest 并注册轻量 Service Worker', async ({ page }) => {
  await page.goto('/')
  await expect(page.locator('link[rel="manifest"][href="/manifest.webmanifest"][crossorigin="use-credentials"]')).toHaveCount(1)

  const manifestResponse = await page.request.get('/manifest.webmanifest')
  expect(manifestResponse.status()).toBe(200)
  expect(manifestResponse.headers()['content-type']).toContain('application/manifest+json')
  const manifest = await manifestResponse.json()
  expect(manifest.name).toBe('H')
  expect(manifest.short_name).toBe('H')
  expect(manifest.display).toBe('standalone')
  expect(manifest.display_override).toEqual(['window-controls-overlay'])
  expect(manifest.start_url).toBe('/')
  expect(manifest.scope).toBe('/')
  expect(manifest.icons.map((item: { sizes: string }) => item.sizes)).toEqual(expect.arrayContaining(['192x192', '512x512']))
  for (const icon of manifest.icons) {
    const iconResponse = await page.request.get(icon.src)
    expect(iconResponse.status()).toBe(200)
    expect((await iconResponse.body()).byteLength).toBeGreaterThan(0)
  }

  const swState = await page.evaluate(async () => {
    const registration = await navigator.serviceWorker.ready
    return {
      scope: new URL(registration.scope).pathname,
      script: registration.active ? new URL(registration.active.scriptURL).pathname : '',
    }
  })
  expect(swState.scope).toBe('/')
  expect(swState.script).toBe('/sw.js')
})
