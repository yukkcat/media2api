import { expect, test, type Page, type Route } from '@playwright/test'

const token = 'browser-test-only-operator-token-000000000000'
const updatedAt = '2026-12-03T00:00:00Z'
const idleTask = {
  supported: true, phase: 'IDLE', current_version: 'v1.0.0', target_version: '', error_code: '', updated_at: updatedAt,
}
const settings = {
  config_version: 1, storage_mode: 'LOCAL', default_storage_profile_id: null, storage_profiles: [],
  response_delivery_policy: 'REQUEST', default_output_format: 'NONE', upload_timeout_seconds: 60,
  artifact_url_ttl_seconds: 900, output_save_mode: 'ON_DEMAND', output_retention_hours: 0,
  local_public_endpoint: 'http://localhost:8080', outbound_proxy_configured: false,
  retry_enabled: true, retry_status_codes: '429', retry_max_retries: 2, retry_route_preference: 'OTHER_CHANNELS_FIRST',
  cooldown_enabled: true, cooldown_status_codes: '429', cooldown_seconds: 0, updated_at: updatedAt,
}
const json = (route: Route, body: unknown, status = 200) => route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(body) })

async function mockConsole(page: Page, handler: (route: Route) => Promise<void>, updateStatus = {
  current_version: 'v1.0.0', latest_version: 'v1.1.0', update_available: true,
  release_url: 'https://github.com/yukkcat/media2api/releases/tag/v1.1.0', release_notes: '', published_at: updatedAt,
  current_published_at: '2026-12-01T00:00:00Z', status: 'UPDATE_AVAILABLE',
}) {
  await page.route('**/operator/v1/**', async route => {
    const path = new URL(route.request().url()).pathname
    if (path === '/operator/v1/system/update') return handler(route)
    if (path === '/operator/v1/system/update-status') return json(route, updateStatus)
    if (path === '/operator/v1/tenants') return json(route, { object: 'list', data: [{ id: 'ten_01ARZ3NDEKTSV4RRFFQ69G5FAV', name: '更新测试', status: 'ACTIVE', created_at: updatedAt, updated_at: updatedAt }] })
    if (path === '/operator/v1/system-settings') return json(route, settings)
    return json(route, { object: 'list', data: [] })
  })
  await page.goto('/settings')
  await page.getByLabel('管理令牌', { exact: true }).fill(token)
  await page.getByRole('button', { name: '登录', exact: true }).click()
  await page.getByRole('button', { name: '查看版本与更新' }).click()
}

test('当前 rc.3 高于最新已发布 rc.2 时明确说明无需回退', async ({ page }) => {
  const task = { ...idleTask, current_version: 'v0.1.0-rc.3' }
  const releaseNotes = '# 更新日志\n\n## 未发布\n\n## v0.1.0-rc.3\n\n- [修复] 修复更新检查漏掉当前已发布版本的问题。\n\n## v0.1.0-rc.2\n\n- [优化] 改进图片任务处理。\n\n## v0.1.0-rc.1\n\n- [新增] 增加图片生成 API。'
  await mockConsole(page, route => json(route, task), {
    current_version: 'v0.1.0-rc.3', latest_version: 'v0.1.0-rc.2', update_available: false,
    release_url: 'https://github.com/yukkcat/media2api/releases/tag/v0.1.0-rc.2', release_notes: releaseNotes,
    published_at: '2026-12-02T00:00:00Z', current_published_at: '2026-12-01T00:00:00Z', status: 'CURRENT',
  })
  const dialog = page.getByRole('dialog', { name: '版本与更新' })
  const versionComparison = dialog.locator('.m2-update-version-primary')
  await expect(dialog.getByText('当前版本高于最新发布', { exact: true })).toBeVisible()
  await expect(versionComparison.getByText('当前版本', { exact: true })).toBeVisible()
  await expect(versionComparison.getByText('v0.1.0-rc.3', { exact: true })).toBeVisible()
  await expect(versionComparison.getByText(/发布于 .* · 2026\/12\/01/)).toBeVisible()
  await expect(versionComparison.getByText('最新版本', { exact: true })).toBeVisible()
  await expect(versionComparison.getByText('v0.1.0-rc.2', { exact: true })).toBeVisible()
  await expect(dialog.locator('.m2-update-version-card').locator('.m2-update-summary')).toBeVisible()
  await expect(dialog.locator('.m2-update-release')).toHaveCount(3)
  await expect(dialog.getByText('当前版本高于已发布版本，无需回退。')).toBeVisible()
  await expect(dialog.getByText('改进图片任务处理。')).toBeVisible()
  await expect(dialog.getByText('增加图片生成 API。')).toBeVisible()
  await expect(dialog.getByRole('button', { name: '一键更新', exact: true })).toHaveCount(0)
  await expect(dialog.getByRole('link', { name: '查看 GitHub Releases' })).toHaveCount(0)
})

test('左右显示版本对比，底部显示已是最新状态和检查按钮', async ({ page }) => {
  const task = { ...idleTask, current_version: 'v0.1.0-rc.3' }
  await mockConsole(page, route => json(route, task), {
    current_version: 'v0.1.0-rc.3', latest_version: 'v0.1.0-rc.3', update_available: false,
    release_url: 'https://github.com/yukkcat/media2api/releases/tag/v0.1.0-rc.3',
    release_notes: '## v0.1.0-rc.3\n\n- [修复] 修复更新检查。',
    published_at: '2026-12-02T00:00:00Z', current_published_at: '2026-12-02T00:00:00Z', status: 'CURRENT',
  })
  const dialog = page.getByRole('dialog', { name: '版本与更新' })
  const versionCard = dialog.locator('.m2-update-version-card')
  await expect(versionCard.locator('.m2-update-version-primary').getByText('当前版本', { exact: true })).toBeVisible()
  await expect(versionCard.locator('.m2-update-version-primary').getByText('最新版本', { exact: true })).toBeVisible()
  await expect(versionCard.locator('.m2-update-summary')).toContainText('已是最新版本')
  await expect(versionCard.locator('.m2-update-summary').getByRole('button', { name: '检查更新', exact: true })).toBeVisible()
  await expect(dialog.locator('.m2-update-release')).toHaveCount(1)
})

test('一键更新确认后执行，刷新恢复进度并等待服务重连', async ({ page }) => {
  let task = { ...idleTask }
  const writes: unknown[] = []
  let disconnected = false
  await mockConsole(page, async route => {
    if (route.request().method() === 'POST') {
      writes.push(route.request().postDataJSON())
      task = { ...task, phase: 'DOWNLOADING', target_version: 'v1.1.0' }
      return json(route, task, 202)
    }
    if (disconnected) return route.abort('connectionrefused')
    return json(route, task)
  })
  let dialog = page.getByRole('dialog', { name: '版本与更新' })
  const versionCard = dialog.locator('.m2-update-version-card')
  await expect(versionCard.getByRole('button', { name: '一键更新', exact: true })).toBeVisible()
  await expect(versionCard.getByRole('button', { name: '检查更新', exact: true })).toBeVisible()
  await dialog.getByRole('button', { name: '一键更新', exact: true }).click()
  let confirmation = page.getByRole('alertdialog', { name: '更新到 v1.1.0？' })
  await expect(confirmation.getByText(/请先备份重要数据/)).toBeVisible()
  await confirmation.getByRole('button', { name: '取消', exact: true }).click()
  expect(writes).toHaveLength(0)
  await dialog.getByRole('button', { name: '一键更新', exact: true }).click()
  confirmation = page.getByRole('alertdialog', { name: '更新到 v1.1.0？' })
  await confirmation.getByRole('button', { name: '已备份，开始更新', exact: true }).click()
  await expect(dialog.getByText('正在下载更新…', { exact: false })).toBeVisible()
  await expect(dialog.getByRole('button', { name: '更新中…', exact: true })).toBeDisabled()
  expect(writes).toEqual([{ target_version: 'v1.1.0' }])

  await page.reload()
  await page.getByRole('button', { name: '查看版本与更新' }).click()
  dialog = page.getByRole('dialog', { name: '版本与更新' })
  await expect(dialog.getByText('正在下载更新…', { exact: false })).toBeVisible()
  task = { ...task, phase: 'RESTARTING' }
  await expect(dialog.getByText('正在重启服务…', { exact: false })).toBeVisible()
  disconnected = true
  await expect(dialog.getByText('服务连接暂时中断，正在自动重连…')).toBeVisible()
  await expect(dialog.getByRole('button', { name: '更新中…', exact: true })).toBeDisabled()
  disconnected = false
  const automaticReload = page.waitForEvent('load')
  task = { ...task, phase: 'SUCCEEDED', current_version: 'v1.1.0' }
  await automaticReload
  await expect(page.getByRole('button', { name: '查看版本与更新' })).toBeVisible()
  await page.getByRole('button', { name: '查看版本与更新' }).click()
  dialog = page.getByRole('dialog', { name: '版本与更新' })
  await expect(dialog.getByRole('button', { name: '刷新控制台', exact: true })).toHaveCount(0)
  await expect(dialog.getByText('服务已恢复，当前运行 v1.1.0。', { exact: false })).toHaveCount(0)
  expect(writes).toHaveLength(1)
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1)).toBe(true)
})

test('版本信息保持固定，更新日志在内部独立滚动', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 568 })
  const task = { ...idleTask, current_version: 'v0.1.0-rc.3' }
  const releaseNotes = Array.from({ length: 18 }, (_, index) => `## v0.0.${18 - index}\n\n- [修复] 这是用来测试内部滚动的较长更新说明内容，第 ${index + 1} 条。`).join('\n\n')
  await mockConsole(page, route => json(route, task), {
    current_version: 'v0.1.0-rc.3', latest_version: 'v0.1.0-rc.3', update_available: false,
    release_url: 'https://github.com/yukkcat/media2api/releases/tag/v0.1.0-rc.3', release_notes: releaseNotes,
    published_at: '2026-12-02T00:00:00Z', current_published_at: '2026-12-02T00:00:00Z', status: 'CURRENT',
  })
  const dialog = page.getByRole('dialog', { name: '版本与更新' })
  const versionCard = dialog.locator('.m2-update-version-card')
  const notes = dialog.locator('.m2-update-notes')
  await expect(dialog.locator('.m2-update-release')).toHaveCount(18)
  await dialog.evaluate(element => Promise.all(element.getAnimations().map(animation => animation.finished)))
  const before = await versionCard.boundingBox()
  expect(before).not.toBeNull()
  const scrollable = await notes.evaluate(element => element.scrollHeight > element.clientHeight)
  expect(scrollable).toBe(true)
  await notes.hover()
  await page.mouse.wheel(0, 700)
  await expect.poll(() => notes.evaluate(element => element.scrollTop)).toBeGreaterThan(0)
  const after = await versionCard.boundingBox()
  expect(after?.y).toBe(before?.y)
})

test('数据库兼容性检查失败保留原因并允许重试', async ({ page }) => {
  let task = { ...idleTask }
  await mockConsole(page, async route => {
    if (route.request().method() === 'POST') {
      task = { ...task, phase: 'PREFLIGHT', target_version: 'v1.1.0' }
      return json(route, task, 202)
    }
    return json(route, task)
  })
  const dialog = page.getByRole('dialog', { name: '版本与更新' })
  await dialog.getByRole('button', { name: '一键更新', exact: true }).click()
  await page.getByRole('alertdialog').getByRole('button', { name: '已备份，开始更新', exact: true }).click()
  await expect(dialog.getByText('正在检查数据库兼容性…', { exact: false })).toBeVisible()
  task = { ...task, phase: 'FAILED', error_code: 'SCHEMA_INCOMPATIBLE' }
  await expect(dialog.getByText('更新失败', { exact: false })).toBeVisible()
  await expect(dialog.getByText(/新版本与现有数据库结构不兼容/)).toBeVisible()
  await expect(dialog.getByRole('button', { name: '一键更新', exact: true })).toBeEnabled()
})

test('未启用在线更新的部署显示原因且不能提交', async ({ page }) => {
  let writes = 0
  await mockConsole(page, async route => {
    if (route.request().method() === 'POST') writes++
    return json(route, { ...idleTask, supported: false, error_code: 'SUPERVISION_REQUIRED' })
  })
  const dialog = page.getByRole('dialog', { name: '版本与更新' })
  await expect(dialog.getByText(/当前部署尚未启用在线更新/)).toBeVisible()
  await expect(dialog.getByRole('button', { name: '一键更新', exact: true })).toBeDisabled()
  expect(writes).toBe(0)
})

test('更新请求响应丢失后读取任务状态，不重复提交', async ({ page }) => {
  let task = { ...idleTask }
  let writes = 0
  await mockConsole(page, async route => {
    if (route.request().method() === 'POST') {
      writes++
      task = { ...task, phase: 'DOWNLOADING', target_version: 'v1.1.0' }
      return route.abort('connectionclosed')
    }
    return json(route, task)
  })
  const dialog = page.getByRole('dialog', { name: '版本与更新' })
  await dialog.getByRole('button', { name: '一键更新', exact: true }).click()
  await page.getByRole('alertdialog').getByRole('button', { name: '已备份，开始更新', exact: true }).click()
  await expect(dialog.getByText('正在下载更新…', { exact: false })).toBeVisible()
  await expect(dialog.getByRole('button', { name: '更新中…', exact: true })).toBeDisabled()
  expect(writes).toBe(1)
})


test('发布信息暂不可用时仍可恢复后台更新进度', async ({ page }) => {
  await page.route('**/operator/v1/system/update-status', route => route.abort('connectionrefused'))
  await mockConsole(page, route => json(route, { ...idleTask, phase: 'RESTARTING', target_version: 'v1.1.0' }))
  await page.route('**/operator/v1/system/update-status', route => route.abort('connectionrefused'))
  await page.reload()
  await page.getByRole('button', { name: '查看版本与更新' }).click()
  const dialog = page.getByRole('dialog', { name: '版本与更新' })
  await expect(dialog.getByText('正在重启服务…', { exact: false })).toBeVisible()
  await expect(dialog.getByRole('button', { name: '一键更新', exact: true })).toHaveCount(0)
})
