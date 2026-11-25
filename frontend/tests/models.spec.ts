import { test, expect, type Page, type Route } from '@playwright/test'
import { chooseOption } from './select-helpers'

const tenant = 'ten_01ARZ3NDEKTSV4RRFFQ69G5FAV'
const modelID = 'pm_01ARZ3NDEKTSV4RRFFQ69G5FB0'
const revisionID = 'mr_01ARZ3NDEKTSV4RRFFQ69G5FC0'
const now = '2026-10-09T01:00:00Z'
const token = 'model-management-browser-test-token'
const channels = [
  { id: 'chn_01ARZ3NDEKTSV4RRFFQ69G5FD0', name: '图片主渠道', protocol: 'OPENAI', adapter_revision: 'openai-images-v1' },
  { id: 'chn_01ARZ3NDEKTSV4RRFFQ69G5FD1', name: '图片备用渠道', protocol: 'GEMINI', adapter_revision: 'gemini-native/v1' },
].map(channel => ({ ...channel, tenant_id: tenant, status: 'ACTIVE', config_version: 7, max_remote_operations: 1000, created_at: now, updated_at: now }))

function entry(id = modelID, name = 'studio-image', status = 'ACTIVE') {
  return {
    current_concurrency: 7, runtime_captured_at: now,
    model: { id, tenant_id: tenant, public_id: name, status, active_revision_id: revisionID, created_at: now, updated_at: now },
    revision: {
      id: revisionID, tenant_id: tenant, public_model_id: id, revision: 12, status: 'PUBLISHED', scheduling_domain_id: 'm2a:{img:000}', created_at: now,
      capabilities: { media_kind: 'image', operations: ['generate', 'edit'], max_outputs: 2147483647, max_inputs: 2147483647, max_width: 0, max_height: 0, supports_mask: true },
    },
    routes: channels.map((channel, index) => ({ tenant_id: tenant, model_revision_id: revisionID, channel_id: channel.id,
      upstream_model_id: index ? 'gemini-image' : 'gpt-image', adapter_revision: channel.adapter_revision,
      priority: index, weight: 1, status: 'ACTIVE', current_concurrency: index ? 4 : 3, created_at: now })),
  }
}

async function json(route: Route, body: unknown, status = 200) {
  await route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(body) })
}

type Write = { path: string; body: Record<string, unknown> }
async function setup(page: Page, options: { conflict?: boolean; unknown?: boolean; empty?: boolean; failRefresh?: boolean; failRuntimeAfterFirst?: boolean; data?: ReturnType<typeof entry>[]; availableChannels?: typeof channels } = {}) {
  let entries = options.data ?? (options.empty ? [] : [entry(), entry('pm_01ARZ3NDEKTSV4RRFFQ69G5FB1', 'draft-image', 'DISABLED')])
  const fixtureChannels = options.availableChannels ?? channels
  const writes: Write[] = [], unexpected: string[] = [], runtimeRequests: string[] = [], modelRoutingRequests: string[] = []
  let runtimeCalls = 0
  await page.route('**/operator/v1/**', async route => {
    const request = route.request(), url = new URL(request.url()), path = url.pathname
    expect(request.headers().authorization).toBe(`Bearer ${token}`)
    if (path === '/operator/v1/tenants') return json(route, { object: 'list', data: [{ id: tenant, name: '图片网关', status: 'ACTIVE', created_at: now, updated_at: now }] })
    if (path === '/operator/v1/system/update-status') return json(route, { current_version: '1.0.0', latest_version: '1.0.0', update_available: false, release_url: '', release_notes: '', published_at: null, status: 'CURRENT' })
    if (path === '/operator/v1/plugins') return json(route, { data: channels.map(channel => ({ manifest: { key: { kind: 'provider', id: channel.protocol.toLowerCase(), version: 'v1' }, api_version: 'v1', schema_version: 'v1', name: channel.protocol, capabilities: ['image.generate'], lifecycle: 'published' }, origin: 'builtin', routes: [], provider_binding: { protocol: channel.protocol, adapter_revision: channel.adapter_revision } })), scope: 'operator_process', snapshot_id: 'test' })
    if (request.method() === 'GET' && path.endsWith('/channels')) return json(route, { object: 'list', data: fixtureChannels })
    if (request.method() === 'GET' && path.endsWith('/channels/runtime')) return json(route, { data: fixtureChannels.map(channel => ({ channel_id: channel.id, in_flight: 9, limit: channel.max_remote_operations, available: channel.max_remote_operations - 9, captured_at: now })) })
    if (request.method() === 'GET' && path.endsWith('/model-routing')) {
      modelRoutingRequests.push(request.url())
      if (options.failRefresh && writes.length) return json(route, { error: { code: 'unavailable', message: '列表暂不可用' } }, 503)
      // Exercise the aggregate's pagination, including status totals across pages.
      return json(route, { object: 'list', data: url.searchParams.has('after') ? entries.slice(1) : entries.slice(0, 1), ...(!url.searchParams.has('after') && entries.length > 1 ? { next_after: modelID } : {}) })
    }
    if (request.method() === 'GET' && path.endsWith('/models/runtime')) {
      runtimeRequests.push(request.url())
      runtimeCalls++
      if (options.failRuntimeAfterFirst && runtimeCalls > 1) return json(route, { error: { code: 'unavailable', message: '运行时暂不可用' } }, 503)
      const modelIDs = (url.searchParams.get('model_ids') ?? '').split(',').filter(Boolean)
      return json(route, { data: modelIDs.map(model_id => ({ model_id, current_concurrency: 7, captured_at: now })) })
    }
    if (request.method() === 'POST') {
      const body = request.postDataJSON()
      writes.push({ path, body })
      if (options.conflict) return json(route, { error: { code: 'channel_version_conflict', message: '关联渠道配置已变化，请刷新模型配置后重试。' } }, 409)
      if (options.unknown) return json(route, {})
      if (path.endsWith('/model-configurations')) {
        const row = entry(body.model_id ?? 'pm_01ARZ3NDEKTSV4RRFFQ69G5FB9', body.public_id, body.status)
        row.model.updated_at = '2026-10-09T01:01:00Z'
        row.routes = body.routes.map((r: { channel_id: string }) => ({ ...entry().routes.find(route => route.channel_id === r.channel_id), ...r }))
        const existing = entries.some(item => item.model.id === row.model.id)
        entries = existing ? entries.map(item => item.model.id === row.model.id ? row : item) : [...entries, row]
        return json(route, row.model)
      }
      const row = entries.find(item => path.includes(item.model.id))
      if (row && path.endsWith('/status')) {
        row.model.status = body.status
        row.model.updated_at = '2026-10-09T01:02:00Z'
        return json(route, row.model)
      }
      if (row && path.endsWith('/delete')) {
        entries = entries.filter(item => item !== row)
        return json(route, { deleted: true })
      }
    }
    unexpected.push(`${request.method()} ${path}`)
    return json(route, { error: { code: 'unexpected', message: 'Unexpected request' } }, 500)
  })
  await page.goto('/models')
  await page.getByLabel('管理令牌', { exact: true }).fill(token)
  await page.getByRole('button', { name: '登录', exact: true }).click()
  await expect(page.getByRole('heading', { name: '模型管理', exact: true })).toBeVisible()
  await expect(page.getByRole('button', { name: '添加模型', exact: true }).first()).toBeEnabled()
  return { writes, unexpected, runtimeRequests, modelRoutingRequests }
}

async function revealModel(page: Page, name: string) {
  for (let attempt = 0; attempt < 20; attempt += 1) {
    const model = page.getByRole('button', { name, exact: true })
    if (await model.count()) return model
    const next = page.getByRole('button', { name: '下一页', exact: true })
    if (await next.isDisabled()) {
      await page.waitForTimeout(75)
      if (await next.isDisabled()) break
      continue
    }
    try { await next.click({ timeout: 1000 }) }
    catch { await page.waitForTimeout(75) }
  }
  throw new Error(`模型 ${name} 未在已加载分页中找到。`)
}

test('model list hides implementation metadata, filters and switches without a dialog', async ({ page }, testInfo) => {
  const { writes, unexpected } = await setup(page)
  const directory = page.getByLabel('模型列表管理', { exact: true })
  await expect(directory).toBeVisible()
  await expect(directory.getByRole('textbox', { name: '搜索模型', exact: true })).toBeVisible()
  await expect(directory.getByRole('combobox', { name: '状态筛选', exact: true })).toBeVisible()
  await expect(directory.getByRole('heading', { name: '模型管理', exact: true })).toHaveCount(0)
  await expect(directory.getByRole('button', { name: '添加模型', exact: true })).toHaveCount(0)
  await expect(directory.getByRole('button', { name: '刷新', exact: true })).toHaveCount(0)
  const table = directory.getByRole('table', { name: '模型管理列表' })
  await expect(table.getByRole('columnheader')).toHaveText(['', '模型名称', '关联渠道', '执行中', '操作'])
  await expect.poll(() => table.locator('thead th').first().evaluate(element => getComputedStyle(element).height)).toBe('44px')
  await expect.poll(() => table.locator('tbody td').first().evaluate(element => getComputedStyle(element).height)).toBe('68px')
  await expect(table).not.toContainText('pm_')
  await expect(table).not.toContainText('版本')
  await expect(table.getByRole('button', { name: 'studio-image', exact: true })).toBeVisible()
  await page.getByRole('button', { name: '下一页', exact: true }).click()
  await expect(table.getByRole('button', { name: 'draft-image', exact: true })).toBeVisible()
  await directory.getByRole('textbox', { name: '搜索模型', exact: true }).fill('draft')
  await expect(table.getByRole('button', { name: 'studio-image', exact: true })).toHaveCount(0)
  await expect(directory).toContainText('共 1 条')
  await directory.getByRole('textbox', { name: '搜索模型', exact: true }).fill('')
  await expect(directory).toContainText('共 2 条')
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth + 1)).toBe(true)
  await page.screenshot({ path: testInfo.outputPath('model-directory.png'), fullPage: true, animations: 'disabled' })
  await chooseOption(page, directory.getByRole('combobox', { name: '状态筛选', exact: true }), '已启用')
  await expect(table.getByRole('button', { name: 'draft-image', exact: true })).toHaveCount(0)
  await table.getByRole('switch', { name: '模型 studio-image 停用', exact: true }).click()
  await expect(page.getByRole('dialog')).toHaveCount(0)
  await chooseOption(page, directory.getByRole('combobox', { name: '状态筛选', exact: true }), '已停用')
  await expect(table.getByRole('button', { name: 'studio-image', exact: true })).toBeVisible()
  expect(writes).toEqual([{ path: `/operator/v1/tenants/${tenant}/public-models/${modelID}/status`, body: { expected_updated_at: now, status: 'DISABLED' } }])
  expect(unexpected).toEqual([])
})

test('模型手动刷新保留数据和选择，成功静默且失败仍可重试', async ({ page }) => {
  const state = await setup(page)
  await expect.poll(() => state.runtimeRequests.length).toBe(1)
  await page.getByRole('checkbox', { name: '选择模型 studio-image', exact: true }).check()
  await page.getByRole('textbox', { name: '搜索模型' }).fill('studio')
  let releaseRefresh: () => void = () => undefined
  const pendingRefresh = new Promise<void>(resolve => { releaseRefresh = resolve })
  let failRefresh = false
  const reads: string[] = []
  await page.route('**/model-routing?*', async route => {
    reads.push(route.request().url())
    if (failRefresh) return json(route, { error: { code: 'operator_unavailable', message: 'Temporarily unavailable' } }, 503)
    await pendingRefresh
    return route.fallback()
  })
  const refresh = page.getByRole('button', { name: '刷新', exact: true })
  await expect(refresh).toHaveClass(/m2-button-secondary/ )
  await refresh.click()
  await expect.poll(() => reads.length).toBe(1)
  await expect(refresh).toHaveAttribute('aria-busy', 'true')
  await expect(refresh).toBeDisabled()
  await expect(page.getByRole('button', { name: 'studio-image', exact: true })).toBeVisible()
  await expect(page.getByRole('checkbox', { name: '选择模型 studio-image', exact: true })).toBeChecked()
  await expect(page.getByLabel('操作提示', { exact: true })).toHaveCount(0)
  releaseRefresh()
  await expect(refresh).toHaveAttribute('aria-busy', 'false')
  await expect(refresh).toBeEnabled()
  await expect(page.getByLabel('操作提示', { exact: true })).toHaveCount(0)
  await expect(page.getByRole('textbox', { name: '搜索模型' })).toHaveValue('studio')
  failRefresh = true
  await refresh.click()
  await expect(page.getByRole('region', { name: '操作提示', exact: true }).getByRole('alert')).toContainText('刷新失败，仍显示最近一次读取的数据')
  await expect(refresh).toBeEnabled()
  await expect(page.getByRole('button', { name: 'studio-image', exact: true })).toBeVisible()
  await expect(page.getByRole('checkbox', { name: '选择模型 studio-image', exact: true })).toBeChecked()
  expect(state.writes).toEqual([])
  expect(state.unexpected).toEqual([])
})

test('模型统一列表保留筛选与跨筛选选择', async ({ page }) => {
  const state = await setup(page)
  const directory = page.getByLabel('模型列表管理', { exact: true })
  const routingReads = state.modelRoutingRequests.length
  await page.getByRole('checkbox', { name: '选择模型 studio-image', exact: true }).check()
  await page.getByRole('button', { name: '下一页', exact: true }).click()
  await expect(page.getByRole('button', { name: 'draft-image', exact: true })).toBeVisible()
  await directory.getByRole('textbox', { name: '搜索模型' }).fill('draft')
  const table = directory.getByRole('table', { name: '模型管理列表' })
  await expect(table.getByRole('button', { name: 'draft-image', exact: true })).toBeVisible()
  await expect(table.getByRole('button', { name: 'studio-image', exact: true })).toHaveCount(0)
  await expect(page.getByRole('region', { name: '批量操作' })).toContainText('含 1 项筛选外')
  await page.getByRole('checkbox', { name: '选择当前筛选结果', exact: true }).check()
  await expect(page.getByRole('region', { name: '批量操作' })).toContainText('已选择 2 项')
  await page.getByRole('checkbox', { name: '选择当前筛选结果', exact: true }).uncheck()
  await expect(page.getByRole('region', { name: '批量操作' })).toContainText('已选择 1 项')
  await directory.getByRole('textbox', { name: '搜索模型' }).fill('')
  await expect(table.getByRole('checkbox', { name: '选择模型 studio-image', exact: true })).toBeChecked()
  await page.getByRole('button', { name: '下一页', exact: true }).click()
  await expect(table.getByRole('checkbox', { name: '选择模型 draft-image', exact: true })).not.toBeChecked()
  await expect(page.getByRole('region', { name: '批量操作' })).toContainText('已选择 1 项')
  expect(state.modelRoutingRequests).toHaveLength(routingReads + 1)
  expect(state.writes).toEqual([])
  expect(state.unexpected).toEqual([])
})

test('模型统一列表复用启停、编辑和删除操作', async ({ page }) => {
  const { writes, unexpected } = await setup(page)
  const studio = page.getByRole('row').filter({ has: page.getByRole('button', { name: 'studio-image', exact: true }) })
  await expect(studio).toBeVisible()
  await studio.getByRole('switch', { name: '模型 studio-image 停用', exact: true }).click()
  await expect(studio.getByRole('switch', { name: '模型 studio-image 启用', exact: true })).toBeEnabled()
  await studio.getByRole('button', { name: '编辑模型 studio-image', exact: true }).click()
  const editor = page.getByRole('dialog', { name: '编辑模型', exact: true })
  await expect(editor.getByLabel('模型名称', { exact: true })).toHaveValue('studio-image')
  await editor.getByRole('button', { name: '取消', exact: true }).click()
  await studio.getByRole('button', { name: /更多操作/ }).click()
  await page.getByRole('menuitem', { name: '删除模型', exact: true }).click()
  const dialog = page.getByRole('dialog', { name: '删除模型', exact: true })
  await expect(dialog).toBeVisible()
  await dialog.getByRole('button', { name: '删除模型', exact: true }).click()
  await expect(studio).toHaveCount(0)
  expect(writes.map(write => write.path.split('/').at(-1))).toEqual(['status', 'delete'])
  expect(writes[0].body).toEqual({ expected_updated_at: now, status: 'DISABLED' })
  expect(writes[1].body).toEqual({ expected_updated_at: '2026-10-09T01:02:00Z' })
  expect(unexpected).toEqual([])
})

test('模型统一列表长名称不撑开页面', async ({ page }) => {
  const longName = 'studio-image-ultra-long-production-alias-2026-stable'
  const longChannels = channels.map(channel => ({ ...channel, name: `${channel.name}-production-regional-endpoint-with-long-name` }))
  await setup(page, { data: [entry(modelID, longName)], availableChannels: longChannels })
  const originalViewport = page.viewportSize()!
  await page.setViewportSize({ width: 390, height: 844 })
  const table = page.getByRole('table', { name: '模型管理列表' })
  await expect(table).toBeVisible()
  const row = table.getByRole('row').filter({ has: page.getByRole('button', { name: longName, exact: true }) })
  await expect(row.getByRole('button', { name: longName, exact: true })).toHaveAttribute('title', longName)
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth + 1)).toBe(true)
  await page.setViewportSize(originalViewport)
})

test('模型批量启停保留筛选外选择，部分失败只保留失败模型', async ({ page }, testInfo) => {
  const second = entry('pm_01ARZ3NDEKTSV4RRFFQ69G5FB1', 'backup-image')
  const { writes } = await setup(page, { data: [entry(), second] })
  let failedWrites = 0
  await page.route(`**/public-models/${second.model.id}/status`, async route => {
    failedWrites++
    expect(route.request().postDataJSON()).toEqual({ expected_updated_at: now, status: 'DISABLED' })
    return json(route, { error: { code: 'configuration_conflict', message: '配置已变化。' } }, 409)
  })
  await page.getByRole('checkbox', { name: '选择当前筛选结果', exact: true }).check()
  await page.getByRole('button', { name: '下一页', exact: true }).click()
  await expect(page.getByRole('button', { name: 'backup-image', exact: true })).toBeVisible()
  await page.getByRole('checkbox', { name: '选择当前筛选结果', exact: true }).check()
  await page.getByRole('textbox', { name: '搜索模型' }).fill('studio')
  const bulk = page.getByRole('region', { name: '批量操作' })
  await expect(page.getByLabel('模型列表管理', { exact: true }).getByRole('region', { name: '批量操作' })).toHaveCount(0)
  await expect(bulk).toHaveClass(/m2-bulk-action-bar.*is-floating/)
  await expect(bulk).toHaveCSS('position', 'fixed')
  await expect(bulk).toHaveCSS('border-radius', '12px')
  await expect(bulk).toContainText('已选择 2 项')
  await expect(bulk).toContainText('含 1 项筛选外')
  await bulk.evaluate(element => Promise.all(element.getAnimations().map(animation => animation.finished)))
  const bulkBounds = await bulk.boundingBox()
  expect(bulkBounds!.x).toBeGreaterThanOrEqual(0)
  expect(bulkBounds!.x + bulkBounds!.width).toBeLessThanOrEqual(page.viewportSize()!.width + 1)
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth + 1)).toBe(true)
  await page.screenshot({ path: testInfo.outputPath('model-bulk-actions.png') })
  await bulk.getByRole('button', { name: '批量停用', exact: true }).click()
  await expect(bulk).toContainText('已选择 1 项')
  await expect(page.getByRole('alert')).toContainText('1 个模型已更新，1 个失败')
  await expect(page.getByRole('switch', { name: '模型 studio-image 启用', exact: true })).toBeVisible()
  await page.getByRole('textbox', { name: '搜索模型' }).fill('')
  await expect(page.getByRole('checkbox', { name: '选择模型 studio-image', exact: true })).not.toBeChecked()
  await revealModel(page, 'backup-image')
  await expect(page.getByRole('checkbox', { name: '选择模型 backup-image', exact: true })).toBeChecked()
  expect(writes).toHaveLength(1)
  expect(failedWrites).toBe(1)
  await bulk.getByRole('button', { name: '清除选择', exact: true }).click()
  await expect(bulk).toHaveCount(0)
  await expect(page.getByRole('checkbox', { name: '选择模型 backup-image', exact: true })).not.toBeChecked()
})

test('模型抽屉可以创建暂未关联渠道的模型', async ({ page }, testInfo) => {
  const { writes, unexpected } = await setup(page)
  await page.getByRole('button', { name: '添加模型', exact: true }).first().click()
  const drawer = page.getByRole('dialog', { name: '添加模型', exact: true })
  await drawer.getByLabel('模型名称', { exact: true }).fill('new-image-alias')
  await expect.poll(async () => {
    const bounds = await drawer.boundingBox()
    return Math.round(bounds!.x + bounds!.width)
  }).toBe(page.viewportSize()!.width)
  const bounds = await drawer.boundingBox()
  expect(bounds!.x + bounds!.width).toBeLessThanOrEqual(page.viewportSize()!.width + 1)
  await page.screenshot({ path: testInfo.outputPath('model-editor.png'), fullPage: true })
  await drawer.getByRole('button', { name: '保存模型', exact: true }).click()
  await expect(drawer).toHaveCount(0)
  await revealModel(page, 'new-image-alias')
  expect(writes).toHaveLength(1)
  expect(writes[0].body).toEqual({ public_id: 'new-image-alias', status: 'ACTIVE', routes: [] })
  await page.screenshot({ path: testInfo.outputPath('model-list.png'), fullPage: true })
  expect(unexpected).toEqual([])
})

test('模型抽屉可编辑渠道、优先级和权重', async ({ page }) => {
  const { writes, unexpected } = await setup(page)
  await (await revealModel(page, 'studio-image')).click()
  const drawer = page.getByRole('dialog', { name: '编辑模型', exact: true })
  await expect(drawer.getByRole('heading', { name: /关联渠道/ })).toBeVisible()
  await expect(drawer.getByRole('combobox', { name: '渠道 1', exact: true })).toBeVisible()
  await expect(drawer.getByRole('combobox', { name: '实际调用模型 1', exact: true })).toHaveText('gpt-image')
  const priority = drawer.getByLabel('优先级 1', { exact: true })
  const weight = drawer.getByLabel('权重 1', { exact: true })
  await page.setViewportSize({ width: 390, height: 844 })
  await expect(drawer.getByRole('table', { name: '关联渠道', exact: true })).toBeVisible()
  for (const input of [priority, weight]) {
    const box = await input.boundingBox()
    expect(box?.width ?? 0).toBeGreaterThan(108)
  }
  await page.setViewportSize({ width: 320, height: 844 })
  for (const input of [priority, weight]) {
    const box = await input.boundingBox()
    expect(box?.width ?? 0).toBeGreaterThan(108)
  }
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth + 1)).toBe(true)
  await page.setViewportSize({ width: 1440, height: 1000 })
  await priority.fill('4')
  await weight.fill('5')
  await drawer.getByLabel('启用渠道关联 2', { exact: true }).click()
  await drawer.getByLabel('优先级 2', { exact: true }).fill('4')
  await drawer.getByRole('button', { name: '保存模型', exact: true }).click()
  await expect(drawer).toHaveCount(0)
  expect(writes[0].body.routes).toEqual([
    { channel_id: channels[0].id, expected_channel_version: 7, upstream_model_id: 'gpt-image', priority: 4, weight: 5, status: 'ACTIVE' },
    { channel_id: channels[1].id, expected_channel_version: 7, upstream_model_id: 'gemini-image', priority: 4, weight: 1, status: 'DISABLED' },
  ])
  expect(unexpected).toEqual([])
})

test('模型渠道冲突展示服务端的具体原因', async ({ page }) => {
  await setup(page, { conflict: true })
  await (await revealModel(page, 'studio-image')).click()
  const drawer = page.getByRole('dialog', { name: '编辑模型', exact: true })
  await drawer.getByLabel('模型名称', { exact: true }).fill('studio-image-renamed')
  await drawer.getByRole('button', { name: '保存模型', exact: true }).click()
  await expect(drawer.getByRole('alert')).toContainText('关联渠道配置已变化，请刷新模型配置后重试。')
})

test('同优先级渠道可以连续保存权重', async ({ page }) => {
  const { writes } = await setup(page)
  const edit = page.getByRole('button', { name: '编辑模型 studio-image', exact: true })
  let resumeRouting!: () => void
  const pendingRouting = new Promise<void>(resolve => { resumeRouting = resolve })
  await page.route('**/model-routing?*', async route => {
    await pendingRouting
    await route.fallback()
  })
  await (await revealModel(page, 'studio-image')).click()
  let drawer = page.getByRole('dialog', { name: '编辑模型', exact: true })
  await drawer.getByLabel('优先级 1', { exact: true }).fill('0')
  await drawer.getByLabel('优先级 2', { exact: true }).fill('0')
  await drawer.getByLabel('权重 1', { exact: true }).fill('3')
  await drawer.getByRole('button', { name: '保存模型', exact: true }).click()
  await expect(drawer).toHaveCount(0)

  try { await expect(edit).toBeDisabled() } finally { resumeRouting() }
  await edit.click()
  drawer = page.getByRole('dialog', { name: '编辑模型', exact: true })
  await expect(drawer.getByLabel('权重 1', { exact: true })).toHaveValue('3')
  await drawer.getByLabel('权重 2', { exact: true }).fill('7')
  await drawer.getByRole('button', { name: '保存模型', exact: true }).click()
  await expect(drawer).toHaveCount(0)

  expect(writes).toHaveLength(2)
  expect(writes.map(write => write.body.expected_updated_at)).toEqual([now, '2026-10-09T01:01:00Z'])
  for (const write of writes) {
    expect(write.body.routes).toEqual(expect.arrayContaining([
      expect.objectContaining({ channel_id: channels[0].id, expected_channel_version: 7, priority: 0 }),
      expect.objectContaining({ channel_id: channels[1].id, expected_channel_version: 7, priority: 0 }),
    ]))
  }
  expect((writes[1].body.routes as Array<{ weight: number }>).map(route => route.weight)).toEqual([3, 7])
})

test('编辑模型只改名称时保留全部渠道关联', async ({ page }) => {
  const { writes, unexpected } = await setup(page)
  await page.getByRole('button', { name: 'studio-image', exact: true }).click()
  const drawer = page.getByRole('dialog', { name: '编辑模型', exact: true })
  await drawer.getByLabel('模型名称', { exact: true }).fill('studio-renamed')
  await drawer.getByRole('button', { name: '保存模型', exact: true }).click()
  await expect(drawer).toHaveCount(0)
  await revealModel(page, 'studio-renamed')
  expect(writes).toHaveLength(1)
  expect(writes[0].body).toMatchObject({ model_id: modelID, expected_updated_at: now, public_id: 'studio-renamed' })
  expect(writes[0].body.routes).toHaveLength(2)
  expect(unexpected).toEqual([])
})

test('模型抽屉只展示渠道路由编辑字段', async ({ page }) => {
  const { writes } = await setup(page)
  await page.getByRole('button', { name: 'studio-image', exact: true }).click()
  const drawer = page.getByRole('dialog', { name: '编辑模型', exact: true })
  await expect(drawer.getByLabel(/并发上限/)).toHaveCount(0)
  await expect(drawer.getByText('渠道并发 / 上限', { exact: true })).toHaveCount(0)
  await expect(drawer.getByRole('combobox')).toHaveCount(4)
  await drawer.getByLabel('优先级 1', { exact: true }).fill('3')
  await drawer.getByRole('button', { name: '保存模型', exact: true }).click()
  await expect(drawer).toHaveCount(0)
  expect(writes).toHaveLength(1)
  expect(JSON.stringify(writes[0].body)).not.toContain('max_remote_operations')
  expect(writes[0].body.routes).toHaveLength(2)
})

for (const failure of ['conflict', 'unknown'] as const) {
  test(`save ${failure} preserves the draft and prevents a repeated write`, async ({ page }) => {
    const { writes } = await setup(page, { [failure]: true })
    await page.getByRole('button', { name: 'studio-image', exact: true }).click()
    const drawer = page.getByRole('dialog', { name: '编辑模型', exact: true })
    await drawer.getByLabel('模型名称', { exact: true }).fill('my-unsaved-model')
    await drawer.getByRole('button', { name: '保存模型', exact: true }).click()
    await expect(drawer.getByRole('button', { name: '保存模型', exact: true })).toBeDisabled()
    await expect(drawer.getByLabel('模型名称', { exact: true })).toHaveValue('my-unsaved-model')
    await expect(drawer).toContainText(failure === 'conflict' ? '关联渠道配置已变化' : '保存结果未知')
    expect(writes).toHaveLength(1)
  })
}

test('deletion confirms history retention and removes the model from the list', async ({ page }) => {
  const { writes, unexpected } = await setup(page)
  const row = page.getByRole('row').filter({ has: page.getByRole('button', { name: 'studio-image', exact: true }) })
  const more = row.getByRole('button', { name: /更多操作/ })
  const actionSize = await page.evaluate(() => getComputedStyle(document.documentElement).getPropertyValue('--m2-control-small').trim())
  await expect(more).toHaveCSS('width', actionSize)
  await more.click()
  await page.getByRole('menuitem', { name: '删除模型', exact: true }).click()
  const dialog = page.getByRole('dialog', { name: '删除模型', exact: true })
  await expect(dialog).toContainText('已受理的任务和历史日志会保留')
  await dialog.getByRole('button', { name: '取消', exact: true }).click()
  expect(writes).toHaveLength(0)
  await row.getByRole('button', { name: /更多操作/ }).click()
  await page.getByRole('menuitem', { name: '删除模型', exact: true }).click()
  await dialog.getByRole('button', { name: '删除模型', exact: true }).click()
  await expect(dialog).toHaveCount(0)
  await expect(page.getByRole('button', { name: 'studio-image', exact: true })).toHaveCount(0)
  await expect(page.getByRole('button', { name: 'draft-image', exact: true })).toBeVisible()
  expect(writes).toEqual([{ path: `/operator/v1/tenants/${tenant}/public-models/${modelID}/delete`, body: { expected_updated_at: now } }])
  expect(unexpected).toEqual([])
})

test('a failed refresh after saving does not encourage resubmitting the configuration', async ({ page }) => {
  const { writes } = await setup(page, { failRefresh: true })
  await page.getByRole('button', { name: 'studio-image', exact: true }).click()
  const drawer = page.getByRole('dialog', { name: '编辑模型', exact: true })
  await drawer.getByLabel('模型名称', { exact: true }).fill('saved-model')
  await drawer.getByRole('button', { name: '保存模型', exact: true }).click()
  await expect(drawer).toHaveCount(0)
  await expect(page.getByText('模型已保存。 列表刷新失败，请点击刷新核对。', { exact: true })).toBeVisible()
  expect(writes).toHaveLength(1)
})

test('运行时轮询不重复读取模型配置，失败时保留最近占用', async ({ page }) => {
  const state = await setup(page, { failRuntimeAfterFirst: true })
  await expect.poll(() => state.runtimeRequests.length).toBe(1)
  const modelRoutingReads = state.modelRoutingRequests.length
  await expect.poll(() => state.runtimeRequests.length, { timeout: 8_000 }).toBe(2)
  await expect.poll(() => state.modelRoutingRequests.length).toBe(modelRoutingReads)
  await expect(page.locator('td[title="运行时刷新失败，显示最近一次占用"]').first()).toHaveText('7*')
})


test('模型抽屉仅展示当前模型关联的渠道', async ({ page }) => {
  const studio = entry()
  studio.routes = [studio.routes[0]]
  const unrelated = entry('pm_01ARZ3NDEKTSV4RRFFQ69G5FB1', 'unrelated')
  unrelated.routes = [unrelated.routes[1]]
  const empty = { ...channels[0], id: 'chn_01ARZ3NDEKTSV4RRFFQ69G5FD2', name: '空渠道' }
  const { writes, unexpected } = await setup(page, { data: [studio, unrelated], availableChannels: [...channels, empty] })
  await page.getByRole('button', { name: 'studio-image', exact: true }).click()
  const drawer = page.getByRole('dialog', { name: '编辑模型', exact: true })
  await expect(drawer.getByRole('heading', { name: /关联渠道/ })).toBeVisible()
  await expect(drawer.getByRole('combobox')).toHaveCount(2)
  await expect(drawer.getByRole('button', { name: '添加渠道', exact: true })).toBeDisabled()
  expect(writes).toHaveLength(0)
  expect(unexpected).toEqual([])
})

test('新模型可以在编辑抽屉中添加渠道关联', async ({ page }) => {
  await setup(page)
  await page.getByRole('button', { name: '添加模型', exact: true }).first().click()
  const drawer = page.getByRole('dialog', { name: '添加模型', exact: true })
  await drawer.getByLabel('模型名称', { exact: true }).fill('new-image-alias')
  await drawer.getByRole('button', { name: '添加渠道', exact: true }).click()
  const picker = page.getByRole('dialog', { name: '添加关联渠道', exact: true })
  await picker.getByRole('checkbox', { name: '图片主渠道' }).check()
  await picker.getByRole('combobox', { name: '图片主渠道 上游模型', exact: true }).click()
  await page.getByRole('option', { name: 'gpt-image', exact: true }).click()
  await picker.getByRole('button', { name: '添加 1 个渠道', exact: true }).click()
  await expect(drawer.getByRole('combobox', { name: '实际调用模型 1', exact: true })).toHaveText('gpt-image')
  await drawer.getByRole('button', { name: '取消', exact: true }).click()
  await expect(drawer).toHaveCount(0)
})

test('模型列表可切换卡片和列表视图', async ({ page }) => {
  await setup(page)
  const directory = page.getByLabel('模型列表管理', { exact: true })
  const toggle = directory.getByRole('group', { name: '模型视图', exact: true })
  await expect(toggle).toBeVisible()
  await toggle.getByRole('button', { name: '卡片视图', exact: true }).click()
  await expect(directory.getByRole('list', { name: '模型卡片列表', exact: true })).toBeVisible()
  await expect(directory.getByRole('listitem', { name: 'studio-image', exact: true })).toBeVisible()
  await expect(directory.getByRole('table', { name: '模型管理列表', exact: true })).toHaveCount(0)
  await toggle.getByRole('button', { name: '列表视图', exact: true }).click()
  await expect(directory.getByRole('table', { name: '模型管理列表', exact: true })).toBeVisible()
  await expect(directory.getByRole('list', { name: '模型卡片列表', exact: true })).toHaveCount(0)
})
