import { test, expect } from '@playwright/test'
import { readFileSync } from 'node:fs'

test('Batch Execution: task CRUD, cron preview, tag/machine execution, live detail, cancel, runs history, responsive & non-admin guard', async ({ page }) => {
  const fixture = JSON.parse(readFileSync('.test-fixture/connection.json', 'utf8'))
  const pageErrors: string[] = []
  page.on('pageerror', err => pageErrors.push(err.message))

  await page.setViewportSize({ width: 1440, height: 900 })
  await page.request.post('/api/login', {
    data: { username: 'ssh-admin', password: fixture.admin_password },
  })

  // Ensure a tagged Linux target and a Windows target exist for this test.
  const linuxTargetRes = await page.request.post('/api/targets', {
    data: {
      ...fixture.target,
      id: '',
      relay_user: '',
      name: 'batch-linux-01',
      tags: ['batch-prod'],
      os_type: 'linux',
      enabled: true,
    },
  })
  expect(linuxTargetRes.ok()).toBeTruthy()
  const linuxTarget = await linuxTargetRes.json()

  const winTargetRes = await page.request.post('/api/targets', {
    data: {
      ...fixture.target,
      id: '',
      relay_user: '',
      name: 'batch-win-01',
      tags: ['batch-win'],
      os_type: 'windows',
      enabled: true,
    },
  })
  expect(winTargetRes.ok()).toBeTruthy()
  const winTarget = await winTargetRes.json()

  try {
    await page.goto('/')
    await page.locator('[data-nav-batch]').click()
    await expect(page.getByRole('heading', { level: 1 })).toContainText(/批量执行|Batch Execution/)

    // 1. Create a tag-scoped Shell task with Cron repeat schedule and check live cron preview
    await page.locator('[data-batch-create-btn]').click()
    await page.locator('[data-batch-name-input]').fill('E2E Prod Check')
    await page.locator('[data-batch-script-type="sh"]').click()
    await page.locator('[data-batch-script-input]').fill('echo e2e-sh-ok')
    await page.locator('[data-batch-target-mode="tags"]').click()
    await page.locator('[data-batch-tag-option="batch-prod"]').check()
    await page.locator('[data-batch-repeat-toggle]').check()
    await page.locator('[data-batch-schedule-kind="cron"]').click()
    await page.locator('[data-batch-cron-input]').fill('*/15 * * * *')
    await expect(page.locator('.batch-cron-preview')).toBeVisible()
    await page.locator('[data-batch-timeout-input]').fill('30')
    await page.locator('[data-batch-concurrency-input]').fill('3')
    await page.locator('[data-batch-save-btn]').click()

    const jobRow = page.locator('[data-batch-job-row="E2E Prod Check"]')
    await expect(jobRow).toBeVisible()
    await expect(jobRow).toContainText('Shell')
    await expect(jobRow).toContainText('batch-prod')
    await expect(jobRow).toContainText('*/15 * * * *')

    // 2. Run now -> opens Run Detail dialog -> verifies stdout and completed status
    await jobRow.locator('[data-batch-run-now]').click()
    await expect(page.locator('.batch-run-dialog')).toBeVisible()
    await expect(page.locator('[data-batch-detail-status]')).toContainText(/全部成功|Completed/, { timeout: 15000 })
    await expect(page.locator('[data-batch-host-item="batch-linux-01"]')).toBeVisible()
    await expect(page.locator('[data-batch-item-output]')).toContainText('batch-exec-ok: echo e2e-sh-ok')
    await page.locator('.batch-run-dialog .close-button').click()

    // 3. Edit job to Python + Windows target + fixed interval schedule, then run it
    await jobRow.locator('[data-batch-edit-job]').click()
    await page.locator('[data-batch-script-type="python"]').click()
    await page.locator('[data-batch-script-input]').fill('print("hello-win-python")')
    await page.locator('[data-batch-target-mode="ids"]').click()
    await page.locator(`[data-batch-target-option="${winTarget.id}"]`).check()
    await page.locator('[data-batch-schedule-kind="interval"]').click()
    await page.locator('[data-batch-interval-value]').fill('2')
    await page.locator('[data-batch-interval-unit]').selectOption('hour')
    await page.locator('[data-batch-save-btn]').click()

    await expect(jobRow).toContainText('Python')
    await jobRow.locator('[data-batch-run-now]').click()
    await expect(page.locator('[data-batch-detail-status]')).toContainText(/全部成功|Completed/, { timeout: 15000 })
    await expect(page.locator('[data-batch-host-item="batch-win-01"]')).toBeVisible()
    await expect(page.locator('[data-batch-item-output]')).toContainText('hello-win-python')
    await page.locator('.batch-run-dialog .close-button').click()

    // 4. Switch to Execution History tab and verify both runs are listed, open detail, then delete one
    await page.locator('[data-batch-tab="runs"]').click()
    const runRows = page.locator('[data-batch-runs-table] tbody tr')
    await expect(runRows).toHaveCount(2)
    await runRows.first().click()
    await expect(page.locator('.batch-run-dialog')).toBeVisible()
    await page.locator('.batch-run-dialog .close-button').click()

    await runRows.first().locator('[data-batch-delete-run]').click()
    await page.locator('.confirm-dialog button.danger').click()
    await expect(runRows).toHaveCount(1)

    // 5. Verify live cancellation on a slow-running script
    await page.locator('[data-batch-tab="jobs"]').click()
    await jobRow.locator('[data-batch-edit-job]').click()
    await page.locator('[data-batch-script-type="sh"]').click()
    await page.locator('[data-batch-script-input]').fill('__BATCH_SLEEP__')
    await page.locator('[data-batch-target-mode="tags"]').click()
    await page.locator('[data-batch-tag-option="batch-prod"]').check()
    await page.locator('[data-batch-save-btn]').click()

    await jobRow.locator('[data-batch-run-now]').click()
    await expect(page.locator('[data-batch-detail-cancel]')).toBeVisible({ timeout: 5000 })
    await page.locator('[data-batch-detail-cancel]').click()
    await expect(page.locator('[data-batch-detail-status]')).toContainText(/已中止|Canceled/, { timeout: 10000 })
    await page.locator('.batch-run-dialog .close-button').click()

    // 6. Verify tablet (768x1024) & mobile (390x844) + dark theme have zero horizontal overflow
    await page.evaluate(() => document.documentElement.setAttribute('data-theme', 'dark'))
    for (const vp of [{ width: 768, height: 1024 }, { width: 390, height: 844 }]) {
      await page.setViewportSize(vp)
      await expect(jobRow).toBeVisible()
      const overflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)
      expect(overflow).toBeLessThanOrEqual(2)
    }

    // 7. Cleanup job via UI
    await page.setViewportSize({ width: 1440, height: 900 })
    await jobRow.locator('[data-batch-delete-job]').click()
    await page.locator('.confirm-dialog button.danger').click()
    await expect(jobRow).toHaveCount(0)

    // 8. Verify non-admin user does not see batch nav and receives 403 on API
    const userRes = await page.request.post('/api/users', {
      data: { username: 'batch-non-admin', password: 'non-admin-password-123', enabled: true, target_ids: [], tags: [] },
    })
    expect(userRes.ok()).toBeTruthy()
    const createdUser = await userRes.json()
    try {
      await page.request.post('/api/logout', { data: {} })
      const loginNonAdmin = await page.request.post('/api/login', {
        data: { username: 'batch-non-admin', password: 'non-admin-password-123' },
      })
      expect(loginNonAdmin.ok()).toBeTruthy()
      const apiForbidden = await page.request.get('/api/batch-exec/jobs')
      expect(apiForbidden.status()).toBe(403)
      await page.goto('/?tab=batch')
      await expect(page.locator('.topbar-user-name')).toHaveText('batch-non-admin')
      await expect(page.locator('[data-nav-batch]')).toHaveCount(0)
    } finally {
      await page.request.post('/api/logout', { data: {} }).catch(() => {})
      await page.request.post('/api/login', {
        data: { username: 'ssh-admin', password: fixture.admin_password },
      })
      await page.request.delete(`/api/users/${encodeURIComponent(createdUser.id)}`).catch(() => {})
    }

    expect(pageErrors).toEqual([])
  } finally {
    await page.request.delete(`/api/targets/${encodeURIComponent(linuxTarget.id)}`).catch(() => {})
    await page.request.delete(`/api/targets/${encodeURIComponent(winTarget.id)}`).catch(() => {})
  }
})
