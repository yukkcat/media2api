import { expect, test, type Locator, type Page, type Route } from '@playwright/test'
import { chooseOption } from './select-helpers'
import pluginFixtures from './fixtures/plugin-documentation.json' with { type: 'json' }

const jobID = 'job_01ARZ3NDEKTSV4RRFFQ69G5FAV'
const clientKey = 'm2a_live_browser_only_key'
const operatorToken = 'browser-test-only-operator-token-000000000000'
const baseJob = { id: jobID, object: 'media.job', model: 'image-test', media_kind: 'image', operation: 'generate', created_at: '2026-09-22T10:00:00Z', updated_at: '2026-09-22T10:00:00Z', cancel_requested: false }
const tenantID = 'ten_01ARZ3NDEKTSV4RRFFQ69G5FAV'
const clientKeyID = 'ck_01ARZ3NDEKTSV4RRFFQ69G5FAZ'
const channelID = 'chn_01ARZ3NDEKTSV4RRFFQ69G5FD0'
const modelID = 'pm_01ARZ3NDEKTSV4RRFFQ69G5FB1'
const revisionID = 'mr_01ARZ3NDEKTSV4RRFFQ69G5FC0'
const now = baseJob.created_at
const channel = { id: channelID, tenant_id: tenantID, name: '图片主渠道', protocol: 'OPENAI', adapter_revision: 'openai-images/v1', status: 'ACTIVE', config_version: 1, max_remote_operations: 10, created_at: now, updated_at: now }
const key = { id: clientKeyID, tenant_id: tenantID, key_prefix: 'm2a_browser', status: 'ACTIVE', config_version: 1, protocol_mode: 'ALL', allowed_protocols: [], allowed_models: ['image-test'], created_at: now, updated_at: now }
const model = {
  model: { id: modelID, tenant_id: tenantID, public_id: 'image-test', status: 'ACTIVE', active_revision_id: revisionID, created_at: now, updated_at: now },
  revision: { id: revisionID, tenant_id: tenantID, public_model_id: modelID, revision: 1, status: 'PUBLISHED', scheduling_domain_id: 'm2a:{img:000}', created_at: now, capabilities: { media_kind: 'image', operations: ['generate'], max_outputs: 4, max_inputs: 4, max_width: 0, max_height: 0, supports_mask: false } },
  routes: [{ tenant_id: tenantID, model_revision_id: revisionID, channel_id: channelID, upstream_model_id: 'image-upstream', adapter_revision: channel.adapter_revision, priority: 0, weight: 1, status: 'ACTIVE', created_at: now }],
}

async function json(route: Route, body: unknown, status = 200) {
  await route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(body) })
}

async function protocolSection(dialog: Locator, name: '下游请求' | '请求中间态' | '上游请求' | '上游响应' | '响应中间态' | '下游响应') {
  const back = dialog.getByRole('button', { name: '返回导航', exact: true })
  if (await back.isVisible()) await back.click()
  await dialog.getByRole('button', { name, exact: true }).click()
  return dialog.getByRole('region', { name: `${name}内容`, exact: true })
}

async function requestSection(dialog: Locator, name: '请求体' | '请求头' | '调用信息') {
  const content = await protocolSection(dialog, '下游请求')
  if (name !== '请求体') {
    const disclosure = content.getByRole('button', { name, exact: true })
    if (await disclosure.getAttribute('aria-expanded') !== 'true') await disclosure.click()
  }
  return content
}

async function expectUnifiedRequestView(dialog: Locator) {
  await expect(dialog.getByRole('button', { name: /^(当前输入|运行记录|跟随最新|第 \d+ 条 ·)/ })).toHaveCount(0)
  await expect(dialog.getByText(/^HTTP 调用 ·/)).toHaveCount(0)
  await expect(dialog.getByRole('region', { name: '协议转换完整流程', exact: true, includeHidden: true }).locator('li[data-node]')).toHaveCount(6)
}

async function revisitPlayground(page: Page) {
  const mobile = (page.viewportSize()?.width ?? 1440) <= 800
  const menu = page.getByRole('button', { name: '打开导航', exact: true })
  if (mobile) await menu.click()
  await page.getByRole('link', { name: 'API 密钥', exact: true }).click()
  // A changed URL can precede the page commit and its mobile navigation reset.
  await expect(page.getByRole('heading', { name: 'API 密钥', exact: true })).toBeVisible()
  if (mobile) await menu.click()
  await page.getByRole('link', { name: '测试运行', exact: true }).click()
  await expect(page).toHaveURL(url => url.pathname === '/playground')
}

async function fillConnection(page: Page, includeOpenAIDocumentation = false, extraPlugins: (keyof typeof pluginFixtures)[] = [], extraRouting: { channels?: unknown[]; models?: unknown[]; allowedModels?: string[] } = {}) {
  await page.route('**/operator/v1/**', async route => {
    expect(route.request().headers().authorization).toBe(`Bearer ${operatorToken}`)
    const path = new URL(route.request().url()).pathname
    if (path === '/operator/v1/tenants') return json(route, { object: 'list', data: [{ id: 'ten_01ARZ3NDEKTSV4RRFFQ69G5FAV', name: '试运行验收', status: 'ACTIVE', created_at: baseJob.created_at, updated_at: baseJob.updated_at }] })
    if (path.endsWith('/public-models')) return json(route, { object: 'list', data: [] })
    if (path.endsWith('/client-keys')) return json(route, { object: 'list', data: [{ ...key, allowed_models: [...key.allowed_models, ...(extraRouting.allowedModels ?? [])] }] })
    if (path.endsWith(`/client-keys/${clientKeyID}/secret`)) return json(route, { client_key: clientKey })
    if (path.endsWith('/channels')) return json(route, { object: 'list', data: [channel, ...(extraRouting.channels ?? [])] })
    if (path.endsWith('/model-routing')) return json(route, { object: 'list', data: [model, ...(extraRouting.models ?? [])] })
    if (path === '/operator/v1/plugins') return json(route, { scope: 'operator_process', snapshot_id: 'test-run-v1', data: [...[
      ['UNIFIED_ASYNC', 'unified-async', 'M2A Async Jobs'], ['OPENAI', 'openai-images', 'OpenAI Images'], ['GEMINI', 'gemini-images', 'Gemini Images'], ['MEDIA2API', 'platform-images', 'M2A OpenAI Images'],
    ].map(([permission, id, name]) => ({ manifest: { key: { kind: 'client', id, version: '1.0.0' }, name, api_version: 'v1', schema_version: 'v1', capabilities: ['image.generate'], lifecycle: 'published', ...(permission === 'MEDIA2API' ? { documentation: media2apiDocumentation } : permission === 'OPENAI' && includeOpenAIDocumentation ? { documentation: openAiDocumentation } : {}) }, origin: 'builtin', routes: [], client_permission: permission })), ...extraPlugins.map(id => pluginFixtures[id])] })
    return json(route, { error: { code: 'unexpected_browser_request', message: 'Unexpected Operator request in playground test' } }, 500)
  })
  await page.goto('/playground')
  await page.getByLabel('管理令牌', { exact: true }).fill(operatorToken)
  await page.getByRole('button', { name: '登录', exact: true }).click()
  await expect(page).toHaveURL(/\/playground$/)
  await expect(page.getByRole('combobox', { name: '接入 Key', exact: true })).toBeEnabled()
  await chooseOption(page, page.getByRole('combobox', { name: '接入 Key', exact: true }), key.key_prefix)
  await expect(page.getByLabel('API Key', { exact: true })).toHaveValue(clientKey)
  await expect(page.getByRole('combobox', { name: '客户端协议', exact: true })).toBeEnabled()
  await chooseOption(page, page.getByRole('combobox', { name: '客户端协议', exact: true }), 'M2A Async Jobs')
  await chooseOption(page, page.getByRole('combobox', { name: '模型', exact: true }), 'image-test')
  await expect(page.getByRole('combobox', { name: '上游渠道', exact: true })).toBeEnabled()
  await chooseOption(page, page.getByRole('combobox', { name: '上游渠道', exact: true }), '图片主渠道 · OpenAI Images')
}

test('测试运行显示所有启用渠道并说明当前模型缺少的路由', async ({ page }) => {
  const geminiChannelID = 'chn_01ARZ3NDEKTSV4RRFFQ69G5FD1'
  const geminiRevisionID = 'mr_01ARZ3NDEKTSV4RRFFQ69G5FC1'
  const geminiModelID = 'pm_01ARZ3NDEKTSV4RRFFQ69G5FB2'
  const geminiChannel = { ...channel, id: geminiChannelID, name: 'Gemini 上游渠道', protocol: 'GEMINI', adapter_revision: 'gemini-images/v1' }
  const geminiModel = {
    ...model,
    model: { ...model.model, id: geminiModelID, public_id: 'gemini-image-test', active_revision_id: geminiRevisionID },
    revision: { ...model.revision, id: geminiRevisionID, public_model_id: geminiModelID },
    routes: model.routes.map(route => ({ ...route, model_revision_id: geminiRevisionID, channel_id: geminiChannelID, adapter_revision: geminiChannel.adapter_revision, upstream_model_id: 'gemini-image-upstream' })),
  }
  await fillConnection(page, false, [], { channels: [geminiChannel], models: [geminiModel], allowedModels: ['gemini-image-test'] })
  await expect(page.getByText('客户端协议', { exact: true })).toBeVisible()
  await chooseOption(page, page.getByRole('combobox', { name: '客户端协议', exact: true }), 'Gemini Images')

  const channelSelect = page.getByRole('combobox', { name: '上游渠道', exact: true })
  await channelSelect.click()
  const unavailable = page.getByRole('option', { name: 'Gemini 上游渠道 · Gemini Images（当前模型无路由）', exact: true })
  await expect(unavailable).toBeVisible()
  await expect(unavailable).toBeDisabled()
  await page.keyboard.press('Escape')

  await chooseOption(page, page.getByRole('combobox', { name: '模型', exact: true }), 'gemini-image-test')
  await chooseOption(page, channelSelect, 'Gemini 上游渠道 · Gemini Images')
  await expect(channelSelect).toContainText('Gemini 上游渠道 · Gemini Images')
  await page.getByRole('button', { name: '协议转换说明', exact: true }).click()
  await expect(page.getByRole('tooltip')).toContainText('客户端协议和上游渠道协议可以不同')
  await page.keyboard.press('Escape')
  await page.getByLabel('提示词', { exact: true }).fill('A protocol preview')
  await page.getByRole('button', { name: '查看请求', exact: true }).click()
  const preview = page.getByRole('dialog', { name: '请求详情', exact: true })
  await expect(preview).toContainText('客户端 · Gemini Images')
  await expect(preview).toContainText('Gemini Images · Gemini 上游渠道')
})

test('测试运行工作区保持操作栏稳定，窄屏参数与结果完整可访问', async ({ page }, testInfo) => {
  await fillConnection(page, true)
  await chooseOption(page, page.getByRole('combobox', { name: '客户端协议', exact: true }), 'OpenAI Images')
  await page.getByLabel('提示词', { exact: true }).fill('A panorama for layout verification')
  await chooseOption(page, page.getByRole('combobox', { name: '输出尺寸', exact: true }), '自定义宽高…')
  await page.getByRole('textbox', { name: '宽度（px）', exact: true }).fill('2048')
  await page.getByRole('textbox', { name: '高度（px）', exact: true }).fill('1536')

  const request = page.getByRole('region', { name: '请求设置', exact: true })
  const result = page.getByRole('region', { name: '运行结果', exact: true })
  const action = page.getByRole('button', { name: '开始运行', exact: true })
  const requestBox = await request.boundingBox()
  const resultBox = await result.boundingBox()
  expect(requestBox).not.toBeNull()
  expect(resultBox).not.toBeNull()
  if (testInfo.project.name === 'desktop') {
    expect(Math.abs(requestBox!.y - resultBox!.y)).toBeLessThan(1)
    expect(resultBox!.x).toBeGreaterThanOrEqual(requestBox!.x + requestBox!.width - 1)
    const formBody = request.locator('.m2-playground-form-body')
    expect(await formBody.evaluate(node => node.scrollHeight > node.clientHeight)).toBe(true)
    await formBody.evaluate(node => { node.scrollTop = 0 })
    const before = await action.boundingBox()
    await formBody.evaluate(node => { node.scrollTop = node.scrollHeight })
    const after = await action.boundingBox()
    expect(await formBody.evaluate(node => node.scrollTop)).toBeGreaterThan(0)
    expect(before).not.toBeNull()
    expect(after).not.toBeNull()
    expect(Math.abs(before!.y - after!.y)).toBeLessThan(1)
    await expect(action).toBeInViewport()
  } else {
    expect(resultBox!.y).toBeGreaterThanOrEqual(requestBox!.y + requestBox!.height - 1)
    await action.scrollIntoViewIfNeeded()
    await expect(action).toBeInViewport()
    await result.getByRole('heading', { name: '图片会显示在这里', exact: true }).scrollIntoViewIfNeeded()
    await expect(result.getByRole('heading', { name: '图片会显示在这里', exact: true })).toBeInViewport()
  }
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1)).toBe(true)
  expect(await request.locator('[aria-label="协议参数"]').evaluate(node => node.scrollWidth <= node.clientWidth + 1)).toBe(true)
  await page.screenshot({ path: testInfo.outputPath('playground-workspace-layout.png'), fullPage: testInfo.project.name === 'mobile', animations: 'disabled' })
  if (testInfo.project.name === 'desktop') {
    for (const width of [1200, 900, 500]) {
      await page.setViewportSize({ width, height: 1000 })
      const input = page.getByRole('textbox', { name: '高度（px）', exact: true })
      await input.scrollIntoViewIfNeeded()
      await input.focus()
      await expect(input).toBeInViewport()
      expect(await request.locator('[aria-label="协议参数"]').evaluate(node => node.scrollWidth <= node.clientWidth + 1)).toBe(true)
      expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1)).toBe(true)
    }
    await page.screenshot({ path: testInfo.outputPath('playground-workspace-narrow.png'), fullPage: true, animations: 'disabled' })
  }
})

test('M2A OpenAI Images 在测试运行中使用统一的自定义宽高控件', async ({ page }) => {
  await fillConnection(page)
  await chooseOption(page, page.getByRole('combobox', { name: '客户端协议', exact: true }), 'M2A OpenAI Images')
  await page.getByLabel('提示词', { exact: true }).fill('A custom-sized image')
  const size = page.getByRole('combobox', { name: '像素尺寸', exact: true })
  await expect(size).toBeVisible()
  await chooseOption(page, size, '自定义宽高…')
  await page.getByRole('textbox', { name: '宽度（px）', exact: true }).fill('2048')
  await page.getByRole('textbox', { name: '高度（px）', exact: true }).fill('1536')

  await page.getByRole('button', { name: '查看请求', exact: true }).click()
  const dialog = page.getByRole('dialog', { name: '请求详情', exact: true })
  const content = await requestSection(dialog, '请求体')
  await expect(content.locator('pre')).toContainText('"size": "2048x1536"')
})

test('测试运行刷新后保留当前调用格式、模型和渠道', async ({ page }) => {
  await fillConnection(page, true)
  await chooseOption(page, page.getByRole('combobox', { name: '客户端协议', exact: true }), 'OpenAI Images')
  const url = new URL(page.url())
  expect(url.searchParams.get('protocol')).toBe('OPENAI')
  expect(url.searchParams.get('model')).toBe('image-test')
  expect(url.searchParams.get('channel_id')).toBe(channelID)

  await page.reload()
  await expect(page.getByRole('combobox', { name: '客户端协议', exact: true })).toContainText('OpenAI Images')
  await expect(page.getByRole('combobox', { name: '模型', exact: true })).toContainText('image-test')
  await expect(page.getByRole('combobox', { name: '上游渠道', exact: true })).toContainText('图片主渠道')
})

test('测试运行草稿跨刷新和裸路径回访保留，清空输入后恢复默认', async ({ page }) => {
  let pluginReads = 0
  await fillConnection(page, true)
  await page.route('**/operator/v1/plugins?**', async route => {
    pluginReads++
    // Exercise hydration while protocol documentation arrives after the draft.
    await new Promise(resolve => setTimeout(resolve, pluginReads === 1 ? 120 : 40))
    return route.fallback()
  })
  await page.getByRole('button', { name: '查询已有任务', exact: true }).click()
  await page.getByLabel('查询任务 ID', { exact: true }).fill(jobID)
  await page.getByLabel('负面提示词', { exact: true }).fill('persistent negative prompt')
  await chooseOption(page, page.getByRole('combobox', { name: '客户端协议', exact: true }), 'OpenAI Images')
  await page.getByLabel('提示词', { exact: true }).fill('persistent playground prompt')
  await chooseOption(page, page.getByRole('combobox', { name: '输出尺寸', exact: true }), '自定义宽高…')
  await page.getByRole('textbox', { name: '宽度（px）', exact: true }).fill('2048')
  await page.getByRole('textbox', { name: '高度（px）', exact: true }).fill('1536')
  await page.getByLabel('图片数量', { exact: true }).fill('3')
  await chooseOption(page, page.getByRole('combobox', { name: '返回格式', exact: true }), 'b64_json（Base64 图片数据）')

  const assertDraft = async () => {
    await expect(page.getByRole('combobox', { name: '接入 Key', exact: true })).toContainText(key.key_prefix)
    await expect(page.getByRole('combobox', { name: '客户端协议', exact: true })).toContainText('OpenAI Images')
    await expect(page.getByRole('combobox', { name: '模型', exact: true })).toContainText('image-test')
    await expect(page.getByRole('combobox', { name: '上游渠道', exact: true })).toContainText('图片主渠道')
    await expect(page.getByLabel('提示词', { exact: true })).toHaveValue('persistent playground prompt')
    await expect(page.getByRole('combobox', { name: '输出尺寸', exact: true })).toContainText('自定义宽高…')
    await expect(page.getByRole('textbox', { name: '宽度（px）', exact: true })).toHaveValue('2048')
    await expect(page.getByRole('textbox', { name: '高度（px）', exact: true })).toHaveValue('1536')
    await expect(page.getByLabel('图片数量', { exact: true })).toHaveValue('3')
    await expect(page.getByRole('combobox', { name: '返回格式', exact: true })).toContainText('b64_json')
  }
  await assertDraft()

  await page.reload()
  await assertDraft()
  expect(pluginReads).toBeGreaterThan(0)
  await chooseOption(page, page.getByRole('combobox', { name: '客户端协议', exact: true }), 'M2A Async Jobs')
  await expect(page.getByLabel('负面提示词', { exact: true })).toHaveValue('persistent negative prompt')
  await page.getByRole('button', { name: '查询已有任务', exact: true }).click()
  await expect(page.getByLabel('查询任务 ID', { exact: true })).toHaveValue(jobID)
  await chooseOption(page, page.getByRole('combobox', { name: '客户端协议', exact: true }), 'OpenAI Images')
  await assertDraft()

  await revisitPlayground(page)
  await assertDraft()

  const stored = await page.evaluate(() => ({ local: { ...localStorage }, session: { ...sessionStorage }, url: location.href }))
  expect(JSON.stringify(stored)).not.toContain(clientKey)
  const { ['media2api.operator-token']: localToken, ...otherLocal } = stored.local
  expect(localToken).toBe(operatorToken)
  expect(JSON.stringify([otherLocal, stored.session, stored.url])).not.toContain(operatorToken)

  await page.getByRole('button', { name: '清空输入', exact: true }).click()
  await expect(page.getByRole('combobox', { name: '接入 Key', exact: true })).toContainText(key.key_prefix)
  await expect(page.getByLabel('提示词', { exact: true })).toHaveValue('')
  await expect(page.getByLabel('图片数量', { exact: true })).toHaveValue('1')
  await page.reload()
  await expect(page.getByRole('combobox', { name: '接入 Key', exact: true })).toContainText(key.key_prefix)
  await expect(page.getByLabel('提示词', { exact: true })).toHaveValue('')
  await expect(page.getByLabel('图片数量', { exact: true })).toHaveValue('1')
  await chooseOption(page, page.getByRole('combobox', { name: '客户端协议', exact: true }), 'M2A Async Jobs')
  await expect(page.getByLabel('负面提示词', { exact: true })).toHaveValue('')
  await page.getByRole('button', { name: '查询已有任务', exact: true }).click()
  await expect(page.getByLabel('查询任务 ID', { exact: true })).toHaveValue('')
  expect(await page.evaluate(() => JSON.stringify({ local: { ...localStorage }, session: { ...sessionStorage }, url: location.href }))).not.toContain(clientKey)
})

test('图片测试运行使用真实任务路径，取消不被在途查询覆盖', async ({ page }) => {
  let releasePoll: () => void = () => undefined
  const pollGate = new Promise<void>(resolve => { releasePoll = resolve })
  let pollStarted = false
  let cancellationRequested = false
  await page.route('**/v1/jobs**', async route => {
    expect(route.request().headers().authorization).toBe(`Bearer ${clientKey}`)
    expect(route.request().headers()['x-media2api-channel']).toBe(channelID)
    expect(route.request().headers()['x-media2api-client-key-id']).toBe(clientKeyID)
    const path = new URL(route.request().url()).pathname
    if (path === '/v1/jobs' && route.request().method() === 'POST') {
      expect(route.request().postDataJSON()).toMatchObject({ model: 'image-test', operation: 'generate', output: { delivery: 'artifact' } })
      return json(route, { ...baseJob, status: 'RUNNING' }, 202)
    }
    if (path.endsWith('/cancel')) {
      cancellationRequested = true
      return json(route, { ...baseJob, status: 'CANCELED', cancel_requested: true })
    }
    pollStarted = true
    await pollGate
    // The cancellation flow aborts this old poll. Its response must never win.
    await json(route, { ...baseJob, status: 'RUNNING' }).catch(() => undefined)
  })
  await fillConnection(page)
  await page.getByLabel('提示词', { exact: true }).fill('A cat')
  const projection = page.getByRole('combobox', { name: '返回格式', exact: true })
  await chooseOption(page, projection, '任务记录')
  await expect(page.getByRole('combobox', { name: '操作', exact: true })).toHaveCount(0)
  await page.getByRole('button', { name: '开始运行', exact: true }).click()
  await expect(page.getByRole('button', { name: '新建测试', exact: true })).toBeDisabled()
  await expect(projection).toBeDisabled()
  await expect.poll(() => pollStarted).toBe(true)
  await page.getByRole('button', { name: '取消任务', exact: true }).click()
  await expect(page.getByRole('status').filter({ hasText: '失败' })).toBeVisible()
  releasePoll()
  expect(cancellationRequested).toBe(true)
  await page.getByRole('button', { name: '查看请求', exact: true }).click()
  const canceled = page.getByRole('dialog', { name: '请求详情', exact: true })
  const canceledResponse = await protocolSection(canceled, '下游响应')
  await expect(canceledResponse).toContainText(`/v1/jobs/${jobID}/cancel`)
  await expect(canceledResponse.locator('pre[aria-label="下游响应 JSON"]')).toContainText('CANCELED')
  await expect(canceledResponse.locator('pre[aria-label="下游响应 JSON"]')).not.toContainText('RUNNING')
  await canceled.getByRole('button', { name: '关闭请求详情', exact: true }).click()
  await expect(page.getByRole('button', { name: '新建测试', exact: true })).toBeEnabled()
  await expect(projection).toBeEnabled()
  await page.getByRole('button', { name: '新建测试', exact: true }).click()
  await page.getByRole('button', { name: '查询已有任务', exact: true }).click()
  await expect(page.getByLabel('查询任务 ID', { exact: true })).toHaveValue('')
  await expect(page.getByText('图片会显示在这里', { exact: true })).toBeVisible()
})

test('已有任务可以重新查询并读取图片结果', async ({ page }) => {
  const paths: string[] = []
  await page.route('**/v1/jobs/**', async route => {
    const url = new URL(route.request().url())
    paths.push(url.pathname + url.search)
    if (url.pathname.endsWith('/artifacts')) return json(route, { object: 'list', data: [{ id: 'art_test', kind: 'output', media_type: 'image/png', width: 128, height: 128 }] })
    return json(route, { ...baseJob, status: 'SUCCEEDED' })
  })
  await fillConnection(page)
  await page.getByText('查询已有任务', { exact: true }).click()
  await page.getByLabel('查询任务 ID', { exact: true }).fill(jobID)
  await page.getByRole('button', { name: '查询', exact: true }).click()
  await expect(page.getByRole('status').filter({ hasText: '成功' })).toBeVisible()
  await expect(page.getByText('art_test', { exact: true })).toBeVisible()
  expect(paths).toEqual([`/v1/jobs/${jobID}`, `/v1/jobs/${jobID}/artifacts?projection=url`])
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1)).toBe(true)
})

test('Gemini 调用使用原生端点，Key 不进入浏览器存储', async ({ page }) => {
  let submitted = 0
  await page.route('**/v1beta/models/**', async route => {
    submitted++
    expect(new URL(route.request().url()).origin).toBe(new URL(page.url()).origin)
    expect(route.request().headers()['x-goog-api-key']).toBe(clientKey)
    expect(route.request().headers().authorization).toBeUndefined()
    expect(route.request().headers()['x-media2api-channel']).toBe(channelID)
    expect(route.request().postDataJSON()).toMatchObject({ contents: [{ role: 'user', parts: [{ text: 'A cat' }] }] })
    return json(route, { candidates: [{ content: { parts: [{ text: 'No image in fixture' }] } }] })
  })
  await fillConnection(page)
  await expect(page.getByText('高级设置', { exact: true })).toHaveCount(0)
  await page.getByLabel('负面提示词', { exact: true }).fill('blurred image')
  await chooseOption(page, page.getByRole('combobox', { name: '客户端协议', exact: true }), 'Gemini Images')
  await expect(page.getByLabel('负面提示词', { exact: true })).toHaveCount(0)
  await expect(page.getByText('协议参数', { exact: true })).toHaveCount(0)
  await page.getByLabel('提示词', { exact: true }).fill('A cat')
  await page.getByRole('button', { name: '查看请求', exact: true }).click()
  const preview = page.getByRole('dialog', { name: '请求详情', exact: true })
  const body = await requestSection(preview, '请求体')
  await expect(body.locator('pre[aria-label="请求 JSON"]')).not.toContainText('blurred image')
  const headers = await requestSection(preview, '请求头')
  await expect(headers).toContainText(/x-goog-api-key/i)
  await expect(preview).not.toContainText(clientKey)
  expect(submitted).toBe(0)
  await preview.getByRole('button', { name: '关闭请求详情', exact: true }).click()
  await page.getByRole('button', { name: '开始运行', exact: true }).click()
  await expect(page.getByRole('status').filter({ hasText: '成功' })).toBeVisible()
  expect(submitted).toBe(1)
  expect(await page.evaluate(() => JSON.stringify({ local: { ...localStorage }, session: { ...sessionStorage }, url: location.href }))).not.toContain(clientKey)
  const result = page.getByRole('region', { name: '运行结果', exact: true })
  const clearRecord = result.locator('.m2-playground-panel-heading').getByRole('button', { name: '清空记录', exact: true })
  await expect(clearRecord).toBeVisible()
  await clearRecord.click()
  await expect(clearRecord).toHaveCount(0)
})

test('统一六步弹窗保留已发送快照，自动显示最新响应，新建测试恢复实时预览', async ({ page }, testInfo) => {
  const requests: { path: string; body: Record<string, unknown> | undefined }[] = []
  await page.route('**/v1/images/**', async route => {
    const request = route.request()
    const path = new URL(request.url()).pathname
    const body = request.method() === 'POST' ? request.postDataJSON() as Record<string, unknown> : undefined
    requests.push({ path, body })
    if (body) return route.fulfill({ status: 202, contentType: 'application/json', headers: { 'X-Media2API-Job-ID': jobID, 'Retry-After': '1' }, body: JSON.stringify({ id: jobID, status: 'pending' }) })
    return json(route, { data: [] })
  })
  await fillConnection(page)
  await page.route(`**/operator/v1/tenants/${tenantID}/jobs/${jobID}`, route => json(route, {
    job: {
      id: jobID, tenant_id: tenantID, request_id: 'req_01ARZ3NDEKTSV4RRFFQ69G5FAV', client_key_id: clientKeyID,
      client_key_prefix: 'm2a_test', client_protocol: 'MEDIA2API', provider_protocol: 'OPENAI', public_model_id: 'image-test',
      media_kind: 'image', operation: 'generate', status: 'SUCCEEDED', created_at: now, updated_at: now, terminal_at: now,
      expected_outputs: 1, artifact_count: 0,
    },
    prompt: 'A cat before submitting', prompt_truncated: false, attempts_truncated: false, artifacts_truncated: false,
    attempts: [], artifacts: [],
  }))
  await chooseOption(page, page.getByRole('combobox', { name: '客户端协议', exact: true }), 'M2A OpenAI Images')
  await page.getByLabel('提示词', { exact: true }).fill('A cat before submitting')
  const trigger = page.getByRole('button', { name: '查看请求', exact: true })
  await trigger.click()
  const preview = page.getByRole('dialog', { name: '请求详情', exact: true })
  await expect(preview).toBeVisible()
  await expectUnifiedRequestView(preview)
  const body = await requestSection(preview, '请求体')
  const previewBody = JSON.parse(await body.locator('pre[aria-label="请求 JSON"]').innerText()) as Record<string, unknown>
  expect(previewBody.prompt).toBe('A cat before submitting')
  await page.screenshot({ path: testInfo.outputPath('playground-request-body.png'), animations: 'disabled' })
  const headers = await requestSection(preview, '请求头')
  await expect(headers.locator('pre[aria-label="请求 Headers"]')).toContainText(/authorization/i)
  await expect(preview).not.toContainText(clientKey)
  expect(requests).toHaveLength(0)
  const intermediate = await protocolSection(preview, '请求中间态')
  await expect(intermediate.getByRole('heading', { name: '尚未发送请求', exact: true })).toBeVisible()
  await expect(intermediate.locator('pre')).toHaveCount(0)
  expect(await preview.evaluate(node => node.scrollWidth <= node.clientWidth + 1)).toBe(true)
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1)).toBe(true)
  await page.screenshot({ path: testInfo.outputPath('playground-request-preview.png'), animations: 'disabled' })
  await preview.getByRole('button', { name: '关闭请求详情', exact: true }).click()
  await expect(trigger).toBeFocused()
  await page.getByLabel('提示词', { exact: true }).fill('A cat before submitting, revised')
  await trigger.click()
  const revisedBody = await requestSection(preview, '请求体')
  await expect(revisedBody.getByLabel('请求 JSON', { exact: true })).toContainText('A cat before submitting, revised')
  expect(requests).toHaveLength(0)
  await preview.getByRole('button', { name: '关闭请求详情', exact: true }).click()
  await page.getByLabel('提示词', { exact: true }).fill('A cat before submitting')

  await page.getByRole('button', { name: '开始运行', exact: true }).click()
  await expect(page.getByRole('status').filter({ hasText: '成功' })).toBeVisible()
  expect(requests).toEqual([
    { path: '/v1/images/generations', body: previewBody },
    { path: `/v1/images/jobs/${jobID}`, body: undefined },
  ])
  await page.getByLabel('提示词', { exact: true }).fill('An edited draft after completion')
  const sentTrigger = page.getByRole('button', { name: '查看请求', exact: true })
  await sentTrigger.click()
  const sent = page.getByRole('dialog', { name: '请求详情', exact: true })
  await expectUnifiedRequestView(sent)
  const sentBody = await requestSection(sent, '请求体')
  expect(JSON.parse(await sentBody.locator('pre[aria-label="请求 JSON"]').innerText())).toEqual(previewBody)
  const information = await requestSection(sent, '调用信息')
  await expect(information).toContainText('/v1/images/generations')
  await expect(information).not.toContainText(`/v1/images/jobs/${jobID}`)
  const response = await protocolSection(sent, '下游响应')
  await expect(response).toContainText(`GET /v1/images/jobs/${jobID}`)
  await expect(response).toContainText('HTTP 200')
  await expect(response.locator('pre[aria-label="下游响应 JSON"]')).toContainText('"data": []')
  const submittedRequest = await requestSection(sent, '请求体')
  expect(JSON.parse(await submittedRequest.locator('pre[aria-label="请求 JSON"]').innerText())).toEqual(previewBody)
  await expect(await requestSection(sent, '调用信息')).toContainText('/v1/images/generations')
  const unrecorded = await protocolSection(sent, '上游请求')
  await expect(unrecorded.getByRole('heading', { name: '暂无上游渠道调用', exact: true })).toBeVisible()
  await expect(unrecorded).toContainText('本次运行尚未产生上游渠道调用。')
  await expect(unrecorded.locator('pre')).toHaveCount(0)
  await expect(sent).not.toContainText('An edited draft after completion')
  await expect(sent).not.toContainText(clientKey)
  await sent.getByRole('button', { name: '关闭请求详情', exact: true }).click()
  await expect(sentTrigger).toBeFocused()
  expect(requests.filter(item => item.body)).toHaveLength(1)
  await page.getByRole('button', { name: '新建测试', exact: true }).click()
  await trigger.click()
  await expectUnifiedRequestView(preview)
  const edited = await requestSection(preview, '请求体')
  await expect(edited.locator('pre[aria-label="请求 JSON"]')).toContainText('An edited draft after completion')
  expect(requests.filter(item => item.body)).toHaveLength(1)
})

test('测试运行终态空记录可刷新补齐上游报文，重新打开重取且不重复生成', async ({ page }) => {
  const attemptID = 'att_01ARZ3NDEKTSV4RRFFQ69G5FA1'
  let available = false
  let detailReads = 0
  let submissions = 0
  const exchange = {
    request_id: 'req_01ARZ3NDEKTSV4RRFFQ69G5FA2',
    attempt_id: attemptID,
    operation: 'submit',
    method: 'POST',
    path: '/v1/images/generations',
    request_content_type: 'application/json',
    request_headers: { authorization: '<REDACTED>', 'content-type': 'application/json' },
    request_body: '{"model":"image-upstream","prompt":"server-side upstream"}',
    request_body_state: 'complete',
    response_status: 201,
    response_content_type: 'application/json',
    response_headers: { 'content-type': 'application/json', 'x-request-id': 'provider-request-1' },
    response_body: '{"data":[{"url":"https://cdn.example.test/image.png"}]}',
    response_body_state: 'complete',
    created_at: now,
  }
  await fillConnection(page)
  await page.route(`**/operator/v1/tenants/${tenantID}/jobs/${jobID}`, route => {
    detailReads++
    return json(route, {
    job: {
      id: jobID, tenant_id: tenantID, request_id: 'req_01ARZ3NDEKTSV4RRFFQ69G5FAV', client_key_id: clientKeyID,
      client_key_prefix: 'm2a_test', client_protocol: 'MEDIA2API', provider_protocol: 'OPENAI', public_model_id: 'image-test',
      media_kind: 'image', operation: 'generate', status: 'SUCCEEDED', created_at: now, updated_at: now, terminal_at: now,
      expected_outputs: 1, artifact_count: 0, channel_id: channelID, channel_name: '图片主渠道',
    },
    prompt: 'Browser prompt', prompt_truncated: false, attempts_truncated: false, artifacts_truncated: false, artifacts: [],
    attempts: [{ id: attemptID, sequence: 1, channel_id: channelID, channel_name: '图片主渠道', protocol: 'OPENAI', upstream_model_id: 'image-upstream', status: 'SUCCEEDED', created_at: now }],
    provider_exchanges: available ? [exchange] : [],
    })
  })
  await page.route('**/v1/images/generations', route => {
    submissions++
    return route.fulfill({
      status: 200,
      contentType: 'application/json',
      headers: { 'X-Media2API-Job-ID': jobID },
      body: '{"data":[]}',
    })
  })
  await chooseOption(page, page.getByRole('combobox', { name: '客户端协议', exact: true }), 'M2A OpenAI Images')
  await page.getByLabel('提示词', { exact: true }).fill('Browser prompt')
  await page.getByRole('button', { name: '开始运行', exact: true }).click()
  await expect(page.getByRole('status').filter({ hasText: '成功' })).toBeVisible()
  await page.getByRole('button', { name: '查看请求', exact: true }).click()
  const dialog = page.getByRole('dialog', { name: '请求详情', exact: true })
  await expectUnifiedRequestView(dialog)

  const requestStage = await protocolSection(dialog, '上游请求')
  await expect(requestStage.getByRole('heading', { name: '上游报文暂未采集', exact: true })).toBeVisible()
  await expect(dialog.getByRole('button', { name: '刷新记录', exact: true })).toBeEnabled()
  expect(detailReads).toBe(1)
  available = true
  await dialog.getByRole('button', { name: '刷新记录', exact: true }).click()
  await expect(requestStage.getByLabel('上游请求 JSON', { exact: true })).toContainText('image-upstream')
  await expect(requestStage).toContainText('第 1 次调用 · 图片主渠道')
  await requestStage.getByRole('button', { name: '请求头', exact: true }).click()
  await expect(requestStage.locator('pre[aria-label="请求 Headers"]')).toContainText('authorization: <REDACTED>')
  await expect(dialog).not.toContainText(clientKey)

  const responseStage = await protocolSection(dialog, '上游响应')
  await expect(responseStage.getByLabel('上游响应 JSON', { exact: true })).toContainText('cdn.example.test')
  await expect(responseStage).toContainText('HTTP 201')
  expect(detailReads).toBe(2)
  expect(submissions).toBe(1)
  await dialog.getByRole('button', { name: '关闭请求详情', exact: true }).click()
  await page.getByRole('button', { name: '查看请求', exact: true }).click()
  await expect.poll(() => detailReads).toBe(3)
  await expect(dialog.getByRole('button', { name: '刷新记录', exact: true })).toBeEnabled()
  expect(submissions).toBe(1)
})

test('测试详情保留真实错误响应，省略图片字节并脱敏认证字段', async ({ page }) => {
  let calls = 0
  await page.route('**/v1/images/generations', async route => {
    calls++
    return route.fulfill({ status: 502, contentType: 'application/json', headers: { 'X-Request-ID': 'req_fixture', 'X-Debug-Secret': 'header_secret' }, body: JSON.stringify({ error: { code: 'transport_failed', message: `Connection failed for ${clientKey}` }, api_key: 'other_secret', data: [{ b64_json: 'fixture_image_bytes' }] }) })
  })
  await fillConnection(page)
  await chooseOption(page, page.getByRole('combobox', { name: '客户端协议', exact: true }), 'OpenAI Images')
  await page.getByLabel('提示词', { exact: true }).fill('An error fixture')
  await page.getByRole('button', { name: '开始运行', exact: true }).click()
  await page.getByRole('button', { name: '查看请求', exact: true }).click()
  const dialog = page.getByRole('dialog', { name: '请求详情', exact: true })
  const response = await protocolSection(dialog, '下游响应')
  await expect(response).toContainText('502')
  await expect(response.locator('pre[aria-label="下游响应 JSON"]')).toContainText('transport_failed')
  await expect(response).toContainText('<IMAGE_DATA>')
  await response.getByRole('button', { name: '响应头', exact: true }).click()
  await expect(response).toContainText('req_fixture')
  await expect(response).not.toContainText('header_secret')
  await expect(response).not.toContainText('other_secret')
  await expect(response).not.toContainText(clientKey)
  await expect(response).not.toContainText('fixture_image_bytes')
  expect(calls).toBe(1)
})

test('M2A 图片协议在 202 后查询自己的任务端点', async ({ page }) => {
  const requests: string[] = []
  await page.route('**/v1/images/**', async route => {
    const request = route.request()
    const path = new URL(request.url()).pathname
    requests.push(request.method() + ' ' + path)
    expect(request.headers()['x-media2api-protocol']).toBe('MEDIA2API')
    if (path === '/v1/images/generations') {
      return route.fulfill({ status: 202, contentType: 'application/json', headers: { 'X-Media2API-Job-ID': jobID, 'Retry-After': '1' }, body: JSON.stringify({ id: jobID, status: 'pending' }) })
    }
    return json(route, { data: [] })
  })
  await fillConnection(page)
  await chooseOption(page, page.getByRole('combobox', { name: '客户端协议', exact: true }), 'M2A OpenAI Images')
  await page.getByLabel('提示词', { exact: true }).fill('A cat')
  await page.getByRole('button', { name: '开始运行', exact: true }).click()
  await expect(page.getByRole('status').filter({ hasText: '成功' })).toBeVisible()
  expect(requests).toEqual(['POST /v1/images/generations', 'GET /v1/images/jobs/' + jobID])
})

test('M2A 失败任务不显示为成功，并读取上游渠道诊断', async ({ page }) => {
  let diagnosticReads = 0
  await page.route('**/v1/images/**', async route => {
    const path = new URL(route.request().url()).pathname
    if (path === '/v1/images/generations') return route.fulfill({ status: 202, contentType: 'application/json', headers: { 'X-Media2API-Job-ID': jobID, 'Retry-After': '1' }, body: JSON.stringify({ id: jobID, status: 'pending' }) })
    return json(route, { id: jobID, status: 'failed', error: { message: '上游拒绝了本次请求' } })
  })
  await fillConnection(page)
  await page.route(`**/operator/v1/tenants/${tenantID}/jobs/${jobID}`, async route => {
    diagnosticReads++
    return json(route, {
      job: { id: jobID, tenant_id: tenantID, request_id: 'req_01ARZ3NDEKTSV4RRFFQ69G5FAV', client_key_id: clientKeyID, client_key_prefix: 'm2a_test', client_protocol: 'MEDIA2API', public_model_id: 'image-test', media_kind: 'image', operation: 'generate', status: 'FAILED', created_at: now, updated_at: now, terminal_at: now, expected_outputs: 1, artifact_count: 0 },
      prompt: 'A cat', prompt_truncated: false, attempts_truncated: false, artifacts_truncated: false, artifacts: [],
      attempts: [{ id: 'att_01ARZ3NDEKTSV4RRFFQ69G5FAV', sequence: 1, channel_id: channelID, channel_name: '图片主渠道', protocol: 'FLUX_IMAGES', upstream_model_id: 'flux-pro-1.1', status: 'FAILED', error_code: 'authentication_failed', error_message: '上游拒绝了本次请求', upstream_status: 401, failure_class: 'authentication', retry_scope: 'none', provider_liability: 'none', created_at: now }],
    })
  })
  await chooseOption(page, page.getByRole('combobox', { name: '客户端协议', exact: true }), 'M2A OpenAI Images')
  await page.getByLabel('提示词', { exact: true }).fill('A cat')
  await page.getByRole('button', { name: '开始运行', exact: true }).click()
  await expect(page.getByRole('status').filter({ hasText: '失败' })).toBeVisible()
  await expect(page.getByRole('alert')).toContainText('上游拒绝了本次请求')
  const diagnostic = page.getByRole('region', { name: '上游调用诊断', exact: true })
  await expect(diagnostic).toContainText('图片主渠道')
  await expect(diagnostic).toContainText('FLUX_IMAGES')
  await expect(diagnostic).toContainText('HTTP 401')
  await expect(diagnostic).toContainText('认证失败')
  await expect(diagnostic).toContainText('不重试')
  await expect.poll(() => diagnosticReads).toBe(1)
})

test('OpenAI 等待超时后显示任务 ID，不重新提交生图', async ({ page }) => {
  let requests = 0
  await page.route('**/v1/**', async route => {
    const request = route.request()
    const path = new URL(request.url()).pathname
    expect(path).toBe('/v1/images/generations')
    expect(request.headers()['x-media2api-protocol']).toBe('OPENAI')
    expect(request.headers()['idempotency-key']).toBeUndefined()
    requests++
    return route.fulfill({ status: 504, contentType: 'application/json', headers: { 'X-Media2API-Job-ID': jobID, 'Retry-After': '1' }, body: JSON.stringify({ error: { message: 'Still running' } }) })
  })
  await fillConnection(page)
  await chooseOption(page, page.getByRole('combobox', { name: '客户端协议', exact: true }), 'OpenAI Images')
  await page.getByLabel('提示词', { exact: true }).fill('A cat')
  await expect(page.getByText('幂等键', { exact: true })).toHaveCount(0)
  await page.getByRole('button', { name: '开始运行', exact: true }).click()
  const result = page.getByRole('region', { name: '运行结果', exact: true })
  await expect(result.getByRole('status')).toHaveText('等待继续')
  await expect(result.getByText(jobID, { exact: true })).toBeVisible()
  await expect(result.getByRole('alert')).toContainText('再次提交会创建新任务')
  expect(requests).toBe(1)
})

test('协议文档参数按所选值发送，不混淆图片数量与返回格式', async ({ page }) => {
  let submitted: Record<string, unknown> | undefined
  await page.route('**/v1/images/generations', async route => {
    expect(route.request().headers()['x-media2api-protocol']).toBe('MEDIA2API')
    submitted = route.request().postDataJSON() as Record<string, unknown>
    return json(route, { data: [] })
  })
  await fillConnection(page)
  await chooseOption(page, page.getByRole('combobox', { name: '客户端协议', exact: true }), 'M2A OpenAI Images')
  await page.getByLabel('提示词', { exact: true }).fill('A cat')
  await expect(page.getByLabel('负面提示词', { exact: true })).toBeVisible()
  await page.getByLabel('负面提示词', { exact: true }).fill('low quality')
  await chooseOption(page, page.getByRole('combobox', { name: '宽高比', exact: true }), '16:9')
  await chooseOption(page, page.getByRole('combobox', { name: '分辨率档位', exact: true }), '2K')
  await chooseOption(page, page.getByRole('combobox', { name: '图片编码', exact: true }), 'PNG')
  await page.getByLabel('图片数量', { exact: true }).fill('2')
  await chooseOption(page, page.getByRole('combobox', { name: '返回格式', exact: true }), 'b64_json（Base64 图片数据）')
  await page.getByRole('button', { name: '开始运行', exact: true }).click()
  await expect(page.getByRole('status').filter({ hasText: '成功' })).toBeVisible()
  expect(submitted).toMatchObject({ model: 'image-test', prompt: 'A cat', negative_prompt: 'low quality', n: 2, response_format: 'b64_json', aspect_ratio: '16:9', image_size: '2K', output_format: 'png' })
})

test('文档驱动的 OpenAI 请求保留平台协议头', async ({ page }) => {
  let submittedHeaders: Record<string, string> | undefined
  await page.route('**/v1/images/generations', async route => {
    submittedHeaders = route.request().headers()
    return json(route, { data: [] })
  })
  await fillConnection(page, true)
  await chooseOption(page, page.getByRole('combobox', { name: '客户端协议', exact: true }), 'OpenAI Images')
  await page.getByLabel('提示词', { exact: true }).fill('A cat')
  await page.getByRole('button', { name: '开始运行', exact: true }).click()
  await expect(page.getByRole('status').filter({ hasText: '成功' })).toBeVisible()
  expect(submittedHeaders?.['x-media2api-protocol']).toBe('OPENAI')
})

test('协议参数复用自定义尺寸控件，预览与提交发送同一尺寸', async ({ page }) => {
  let submitted: Record<string, unknown> | undefined
  await page.route('**/v1/images/generations', async route => {
    submitted = route.request().postDataJSON() as Record<string, unknown>
    return json(route, { data: [] })
  })
  await fillConnection(page, true)
  await chooseOption(page, page.getByRole('combobox', { name: '客户端协议', exact: true }), 'OpenAI Images')
  await page.getByLabel('提示词', { exact: true }).fill('A landscape')
  await chooseOption(page, page.getByRole('combobox', { name: '输出尺寸', exact: true }), '自定义宽高…')
  await page.getByRole('textbox', { name: '宽度（px）', exact: true }).fill('2048')
  await page.getByRole('textbox', { name: '高度（px）', exact: true }).fill('1536')
  await expect(page.getByText('高级设置', { exact: true })).toHaveCount(0)
  await page.getByRole('button', { name: '查看请求', exact: true }).click()
  const preview = page.getByRole('dialog', { name: '请求详情', exact: true })
  const body = await requestSection(preview, '请求体')
  const previewBody = JSON.parse(await body.locator('pre[aria-label="请求 JSON"]').innerText()) as Record<string, unknown>
  expect(previewBody).toMatchObject({ prompt: 'A landscape', size: '2048x1536' })
  expect(submitted).toBeUndefined()
  await preview.getByRole('button', { name: '关闭请求详情', exact: true }).click()
  await page.getByRole('button', { name: '开始运行', exact: true }).click()
  await expect(page.getByRole('status').filter({ hasText: '成功' })).toBeVisible()
  expect(submitted).toEqual(previewBody)
})

for (const id of ['flux-images', 'hunyuan-images', 'jimeng-images'] as const) {
  test(`${id} 使用平台原生入口、查询原任务并显示返回图片`, async ({ page }) => {
    let submissions = 0
    let polls = 0
    const entry = pluginFixtures[`client/${id}`]
    const pixels = 'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+aYbgAAAAASUVORK5CYII='
    await page.route('**/test-artifacts/result.png', route => route.fulfill({ contentType: 'image/png', body: Buffer.from(pixels, 'base64') }))
    await page.route('**/protocols/**', async route => {
      const request = route.request()
      const url = new URL(request.url())
      expect(url.origin).toBe(new URL(page.url()).origin)
      expect(request.headers()['x-media2api-channel']).toBe(channelID)
      expect(request.headers()[id === 'flux-images' ? 'x-key' : 'authorization']).toBe(id === 'flux-images' ? clientKey : `Bearer ${clientKey}`)
      const imageURL = `${url.origin}/test-artifacts/result.png`
      if (id === 'flux-images') {
        if (request.method() === 'POST') {
          submissions++
          expect(url.pathname).toBe('/protocols/flux/v1/image-test')
          expect(request.postDataJSON()).toMatchObject({ prompt: 'A paper boat', width: 1024, height: 1024 })
          return json(route, { id: jobID, status: 'Pending', polling_url: `${url.origin}/protocols/flux/v1/get_result?id=${jobID}` })
        }
        polls++
        expect(url.pathname).toBe('/protocols/flux/v1/get_result')
        expect(url.searchParams.get('id')).toBe(jobID)
        return json(route, { id: jobID, status: 'Ready', result: { sample: imageURL } })
      }
      expect(request.method()).toBe('POST')
      if (id === 'hunyuan-images') {
        expect(url.pathname).toBe('/protocols/hunyuan/v1/models/image-test')
        expect(request.headers()['x-tc-version']).toBe('2023-09-01')
        if (request.headers()['x-tc-action'] === 'SubmitHunyuanImageJob') {
          submissions++
          expect(request.postDataJSON()).toMatchObject({ Prompt: 'A paper boat' })
          return json(route, { Response: { JobId: jobID, JobStatusCode: '2' } })
        }
        polls++
        expect(request.headers()['x-tc-action']).toBe('QueryHunyuanImageJob')
        expect(request.postDataJSON()).toEqual({ JobId: jobID })
        return json(route, { Response: { JobStatusCode: '5', ResultImage: [imageURL] } })
      }
      expect(url.pathname).toBe('/protocols/jimeng/v1/')
      if (url.searchParams.get('Action') === 'CVSync2AsyncSubmitTask') {
        submissions++
        expect(request.postDataJSON()).toMatchObject({ req_key: 'image-test', prompt: 'A paper boat' })
        return json(route, { code: 10000, data: { task_id: jobID } })
      }
      polls++
      expect(url.searchParams.get('Action')).toBe('CVSync2AsyncGetResult')
      expect(request.postDataJSON()).toMatchObject({ req_key: 'image-test', task_id: jobID })
      return json(route, { code: 10000, data: { status: 'done', image_urls: [imageURL] } })
    })
    await fillConnection(page, false, [`client/${id}`])
    await chooseOption(page, page.getByRole('combobox', { name: '客户端协议', exact: true }), entry.manifest.name)
    await page.getByLabel('提示词', { exact: true }).fill('A paper boat')
    await page.getByRole('button', { name: '开始运行', exact: true }).click()
    await expect(page.getByRole('status').filter({ hasText: '成功' })).toBeVisible()
    const image = page.getByRole('img', { name: '生成结果 1', exact: true })
    await expect(image).toBeVisible()
    await expect.poll(() => image.evaluate((node: HTMLImageElement) => node.naturalWidth)).toBeGreaterThan(0)
    expect(submissions).toBe(1)
    expect(polls).toBe(1)
  })
}

test('公共模型不可用错误提示检查模型和 Key 授权，不建议重复提交', async ({ page }) => {
  let submissions = 0
  await page.route('**/v1/jobs', async route => {
    submissions++
    return json(route, { error: { code: 'public_model_unavailable', message: 'Public Model is unavailable to this Client Key' } }, 422)
  })
  await fillConnection(page)
  await page.getByLabel('提示词', { exact: true }).fill('A cat')
  await page.getByRole('button', { name: '开始运行', exact: true }).click()
  await expect(page.getByRole('alert')).toContainText('模型不可用（可能不存在或未启用），或该接入 Key 未授权使用此模型')
  await expect(page.getByRole('alert')).not.toContainText('直接重试')
  expect(submissions).toBe(1)
})

test('非 JSON API 响应显示 HTTP 状态且不附加重试指引', async ({ page }) => {
  await page.route('**/v1/jobs', async route => route.fulfill({ status: 502, contentType: 'text/html', body: '<html>gateway error</html>' }))
  await fillConnection(page)
  await page.getByLabel('提示词', { exact: true }).fill('A cat')
  await page.getByRole('button', { name: '开始运行', exact: true }).click()
  await expect(page.getByRole('alert')).toContainText('API 地址返回了非 JSON 内容（HTTP 502）')
  await expect(page.getByRole('alert')).not.toContainText('重试')
})

const media2apiDocumentation = {
  schema_version: 'v1', summary: 'Media2API image request', audience: 'Test caller', overview: [], operations: [],
  models: [{ id: 'image-test', label: 'image-test', controls: [
    { id: 'size', label: '像素尺寸', default: 'auto', dimensions: true, options: [{ value: 'auto', label: '自动' }, { value: '1024x1024', label: '1024 × 1024' }, { value: '1536x1024', label: '1536 × 1024' }, { value: 'custom', label: '自定义宽高…' }] },
    { id: 'ratio', label: '宽高比', default: '1:1', options: [{ value: '1:1', label: '1:1' }, { value: '16:9', label: '16:9' }] },
    { id: 'image_size', label: '分辨率档位', default: '1K', options: [{ value: '1K', label: '1K' }, { value: '2K', label: '2K' }] },
    { id: 'output_format', label: '图片编码', default: 'auto', options: [{ value: 'auto', label: '自动' }, { value: 'png', label: 'PNG' }] },
  ] }],
  examples: [{ id: 'generate', label: '生成', request: { method: 'POST', endpoint: 'https://example.test/v1/images/generations', headers: { Authorization: 'Bearer example' }, body: { kind: 'json', payload: { model: 'image-test', prompt: 'example', n: 1, response_format: 'url', size: 'auto', aspect_ratio: '1:1', image_size: '1K', output_format: 'auto' } } }, response: {}, response_note: '', bindings: [
    { source: 'size', target: 'body', path: ['size'], omit_values: ['auto'] },
    { source: 'ratio', target: 'body', path: ['aspect_ratio'] },
    { source: 'image_size', target: 'body', path: ['image_size'] },
    { source: 'output_format', target: 'body', path: ['output_format'] },
  ] }],
}

const openAiDocumentation = {
  ...media2apiDocumentation,
  models: media2apiDocumentation.models.map(model => ({ ...model, controls: model.controls.map(control => control.id === 'size' ? {
    ...control, label: '输出尺寸',
    size_rules: { multiple: 16, max_edge: 3840, min_pixels: 655360, max_pixels: 8294400, max_aspect_ratio: 3 },
  } : control) })),
  examples: media2apiDocumentation.examples.map(example => ({
    ...example,
    request: { ...example.request, headers: { Authorization: 'Bearer example' }, body: { ...example.request.body, payload: { ...example.request.body.payload, size: 'auto' } } },
    bindings: example.bindings,
  })),
}


const persistedImagePixels = 'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+aYbgAAAAASUVORK5CYII='

async function reloadPlaygroundSession(page: Page) {
  await page.reload()
  await expect(page.getByLabel('API Key', { exact: true })).toHaveValue(clientKey)
}

async function savedRunRecords(page: Page) {
  return page.evaluate(() => new Promise<string>((resolve, reject) => {
    const opening = indexedDB.open('media2api-playground', 1)
    opening.onerror = () => reject(opening.error)
    opening.onsuccess = () => {
      const db = opening.result
      const tx = db.transaction('run-history', 'readonly')
      const reading = tx.objectStore('run-history').getAll()
      reading.onerror = () => { db.close(); reject(reading.error) }
      reading.onsuccess = () => { const result = JSON.stringify(reading.result); db.close(); resolve(result) }
    }
  }))
}

for (const mode of ['base64', 'url'] as const) {
  test('图片缓存 ' + mode + ' 刷新切页恢复且清空后不复活', async ({ page }, testInfo) => {
    let submissions = 0
    let imageAvailable = true
    await page.route('**/test-artifacts/persisted.png', async route => {
      if (!imageAvailable) return route.fulfill({ status: 410, body: 'expired' })
      return route.fulfill({ contentType: 'image/png', body: Buffer.from(persistedImagePixels, 'base64') })
    })
    await page.route('**/v1/images/generations', async route => {
      submissions++
      const artifact = mode === 'base64'
        ? { b64_json: persistedImagePixels, media_type: 'image/png' }
        : { url: new URL('/test-artifacts/persisted.png', route.request().url()).href }
      return json(route, { created: 1, data: [artifact] })
    })
    await fillConnection(page)
    await chooseOption(page, page.getByRole('combobox', { name: '客户端协议', exact: true }), 'OpenAI Images')
    await page.getByLabel('提示词', { exact: true }).fill('Keep this image and prompt')
    await page.getByRole('button', { name: '开始运行', exact: true }).click()
    const result = page.getByRole('region', { name: '运行结果', exact: true })
    const image = page.getByRole('img', { name: '生成结果 1', exact: true })
    await expect(result.getByRole('status')).toHaveText('成功')
    await expect(image).toHaveAttribute('src', 'data:image/png;base64,' + persistedImagePixels)
    await expect.poll(() => savedRunRecords(page)).toContain(persistedImagePixels)
    const persisted = await savedRunRecords(page)
    expect(persisted).not.toContain(clientKey)
    expect(persisted).not.toContain(operatorToken)
    imageAvailable = false

    await revisitPlayground(page)
    await expect(image).toHaveAttribute('src', 'data:image/png;base64,' + persistedImagePixels)
    await expect.poll(() => image.evaluate((node: HTMLImageElement) => node.naturalWidth)).toBeGreaterThan(0)
    await reloadPlaygroundSession(page)
    await expect(image).toHaveAttribute('src', 'data:image/png;base64,' + persistedImagePixels)
    await expect.poll(() => image.evaluate((node: HTMLImageElement) => node.naturalWidth)).toBeGreaterThan(0)
    await expect(page.getByLabel('提示词', { exact: true })).toHaveValue('Keep this image and prompt')
    await result.screenshot({ path: testInfo.outputPath('playground-result.png') })
    await page.getByRole('button', { name: '查看请求', exact: true }).click()
    const dialog = page.getByRole('dialog', { name: '请求详情', exact: true })
    await expectUnifiedRequestView(dialog)
    const response = await protocolSection(dialog, '下游响应')
    await expect(response.locator('pre[aria-label="下游响应 JSON"]')).toContainText('data')
    await dialog.screenshot({ path: testInfo.outputPath('playground-request.png') })
    await dialog.getByRole('button', { name: '关闭请求详情', exact: true }).click()
    await result.getByRole('button', { name: '清空记录', exact: true }).click()
    await expect.poll(() => savedRunRecords(page)).toBe('[]')
    await expect(image).toHaveCount(0)
    await expect(page.getByLabel('提示词', { exact: true })).toHaveValue('Keep this image and prompt')
    await reloadPlaygroundSession(page)
    await expect(image).toHaveCount(0)
    await expect(result.getByRole('status')).toHaveText('等待运行')
    expect(submissions).toBe(1)
  })
}



test('恢复待完成任务后统一弹窗自动更新最新响应，不重复提交', async ({ page }) => {
  let submissions = 0
  let queries = 0
  let releaseQuery!: () => void
  const gate = new Promise<void>(resolve => { releaseQuery = resolve })
  await page.route('**/v1/jobs**', async route => {
    const path = new URL(route.request().url()).pathname
    if (path === '/v1/jobs') {
      submissions++
      return route.fulfill({ status: 202, contentType: 'application/json', headers: { 'Retry-After': '30' }, body: JSON.stringify({ ...baseJob, status: 'RUNNING' }) })
    }
    if (path.endsWith('/artifacts')) return json(route, { object: 'list', data: [{ id: 'art_fixture', media_type: 'image/png', b64_json: persistedImagePixels }] })
    queries++
    await gate
    return json(route, { ...baseJob, status: 'SUCCEEDED' })
  })
  await fillConnection(page)
  await page.getByLabel('提示词', { exact: true }).fill('pending record fixture')
  await page.getByRole('button', { name: '开始运行', exact: true }).click()
  await expect.poll(() => savedRunRecords(page)).toContain('等待继续')
  await expect.poll(() => savedRunRecords(page)).toContain('RUNNING')
  await reloadPlaygroundSession(page)
  const result = page.getByRole('region', { name: '运行结果', exact: true })
  await expect(result.getByRole('status')).toHaveText('等待继续')
  expect(submissions).toBe(1)
  expect(queries).toBe(0)
  await result.getByRole('button', { name: '刷新', exact: true }).click()
  await expect.poll(() => queries).toBe(1)
  await page.getByRole('button', { name: '查看请求', exact: true }).click()
  const dialog = page.getByRole('dialog', { name: '请求详情', exact: true })
  await expectUnifiedRequestView(dialog)
  const response = await protocolSection(dialog, '下游响应')
  await expect(response.getByRole('heading', { name: '正在等待下游响应', exact: true })).toBeVisible()
  await expect(response.locator('pre')).toHaveCount(0)
  releaseQuery()
  await expect.poll(() => savedRunRecords(page)).toContain('art_fixture')
  await expect(response.locator('pre[aria-label="下游响应 JSON"]')).toContainText('art_fixture')
  await expect(response).toContainText('/artifacts?projection=url')
  await expect(response).not.toContainText(persistedImagePixels)
  await dialog.getByRole('button', { name: '关闭请求详情', exact: true }).click()
  await expect(result.getByRole('status')).toHaveText('成功')
  await expect(page.getByRole('img', { name: '生成结果 1', exact: true })).toBeVisible()
  expect(submissions).toBe(1)
})

test('图片运行记录按接入 Key 隔离', async ({ page }) => {
  const second = { ...key, id: 'ck_01ARZ3NDEKTSV4RRFFQ69G5FB0', key_prefix: 'm2a_second' }
  await page.route('**/v1/images/generations', route => json(route, { data: [{ b64_json: persistedImagePixels, media_type: 'image/png' }] }))
  await fillConnection(page)
  await page.route('**/operator/v1/tenants/**/client-keys**', route => {
    const path = new URL(route.request().url()).pathname
    if (path.endsWith('/client-keys')) return json(route, { object: 'list', data: [key, second] })
    if (path.endsWith('/' + second.id + '/secret')) return json(route, { client_key: 'second_test_secret' })
    return route.fallback()
  })
  await reloadPlaygroundSession(page)
  await chooseOption(page, page.getByRole('combobox', { name: '客户端协议', exact: true }), 'OpenAI Images')
  await page.getByLabel('提示词', { exact: true }).fill('First Key prompt')
  await page.getByRole('button', { name: '开始运行', exact: true }).click()
  const image = page.getByRole('img', { name: '生成结果 1', exact: true })
  await expect(image).toBeVisible()
  await expect.poll(() => savedRunRecords(page)).toContain(persistedImagePixels)
  await chooseOption(page, page.getByRole('combobox', { name: '接入 Key', exact: true }), second.key_prefix)
  await expect(image).toHaveCount(0)
  await expect(page.getByLabel('提示词', { exact: true })).toHaveValue('')
  await page.getByRole('button', { name: '查看请求', exact: true }).click()
  const dialog = page.getByRole('dialog', { name: '请求详情', exact: true })
  await expect(dialog.getByRole('button', { name: '运行记录', exact: true })).toHaveCount(0)
  await expect(dialog.getByRole('heading', { name: '请求信息尚不完整', exact: true })).toBeVisible()
  await dialog.getByRole('button', { name: '关闭请求详情', exact: true }).click()
  await chooseOption(page, page.getByRole('combobox', { name: '接入 Key', exact: true }), key.key_prefix)
  await expect(image).toBeVisible()
  await expect(page.getByLabel('提示词', { exact: true })).toHaveValue('First Key prompt')
})

test('运行详情与使用日志读取同一份真实中间态，服务端读取失败可显式重试', async ({ page }, testInfo) => {
  await fillConnection(page)
  await chooseOption(page, page.getByRole('combobox', { name: '客户端协议', exact: true }), 'OpenAI Images')
  let available = false
  let detailReads = 0
  const requestBody = JSON.stringify({ schema_version: 'image-request/v1', kind: 'image', prompt: '实际持久化的图片请求', output: { width: 1024, height: 1024 } }, null, 2)
  const resultBody = JSON.stringify({ schema_version: 'image-result/v1', kind: 'image', outputs: [{ media_type: 'image/png' }] }, null, 2)
  await page.route(`**/operator/v1/tenants/${tenantID}/jobs/${jobID}`, route => {
    detailReads++
    if (!available) return json(route, { error: { code: 'unavailable', message: 'fixture unavailable' } }, 503)
    return json(route, {
      job: { id: jobID, tenant_id: tenantID, request_id: 'req_01ARZ3NDEKTSV4RRFFQ69G5FAV', client_key_id: clientKeyID, client_key_prefix: 'm2a_browser', client_protocol: 'OPENAI', provider_protocol: 'GEMINI', public_model_id: 'image-test', media_kind: 'image', operation: 'generate', status: 'SUCCEEDED', expected_outputs: 1, artifact_count: 0, created_at: now, updated_at: now, terminal_at: now },
      prompt: '实际持久化的图片请求', prompt_truncated: false, image_request: { body: requestBody, truncated: false }, image_result: { body: resultBody, truncated: false }, attempts: [], artifacts: [], attempts_truncated: false, artifacts_truncated: false,
    })
  })
  await page.route('**/v1/images/generations', route => route.fulfill({ status: 200, contentType: 'application/json', headers: { 'X-Media2API-Job-ID': jobID }, body: '{"data":[]}' }))
  await page.getByLabel('提示词', { exact: true }).fill('Browser original prompt')
  await page.getByRole('button', { name: '开始运行', exact: true }).click()
  await expect(page.getByRole('region', { name: '运行结果', exact: true }).getByRole('status')).toHaveText('成功')
  expect(detailReads).toBe(0)
  await page.getByRole('button', { name: '查看请求', exact: true }).click()
  const dialog = page.getByRole('dialog', { name: '请求详情', exact: true })
  const stage = await protocolSection(dialog, '请求中间态')
  await expect(stage).toContainText('读取服务端记录失败')
  available = true
  await stage.getByRole('button', { name: '重新读取', exact: true }).click()
  await expect(stage.getByLabel('ImageRequest', { exact: true })).toHaveText(requestBody)
  const responseStage = await protocolSection(dialog, '响应中间态')
  await expect(responseStage.getByLabel('ImageResult', { exact: true })).toHaveText(resultBody)
  await dialog.screenshot({ path: testInfo.outputPath('playground-recorded-contract.png'), animations: 'disabled' })
  const providerStage = await protocolSection(dialog, '上游请求')
  await expect(providerStage.getByRole('heading', { name: '暂无上游渠道调用', exact: true })).toBeVisible()
  await expect(providerStage).toContainText('本次运行尚未产生上游渠道调用。')
  await expect(providerStage.locator('pre')).toHaveCount(0)
  const requestStage = await protocolSection(dialog, '下游请求')
  await expect(requestStage.getByLabel('请求 JSON', { exact: true })).toContainText('Browser original prompt')
  expect(await dialog.evaluate(element => element.scrollWidth <= element.clientWidth + 1)).toBe(true)
})

test('后续查询网络失败不会冒用前一次响应，原始提交在刷新后仍可查看', async ({ page }) => {
  await fillConnection(page)
  await page.route('**/v1/jobs', route => route.fulfill({ status: 202, contentType: 'application/json', headers: { 'Retry-After': '1' }, body: JSON.stringify({ ...baseJob, status: 'RUNNING' }) }))
  await page.route(`**/v1/jobs/${jobID}`, route => route.abort('failed'))
  await page.getByLabel('提示词', { exact: true }).fill('Network failure fixture')
  await page.getByRole('button', { name: '开始运行', exact: true }).click()
  await expect(page.getByRole('region', { name: '运行结果', exact: true })).toContainText('网络连接中断')
  await reloadPlaygroundSession(page)
  await page.getByRole('button', { name: '查看请求', exact: true }).click()
  const dialog = page.getByRole('dialog', { name: '请求详情', exact: true })
  const response = await protocolSection(dialog, '下游响应')
  await expect(response.getByRole('heading', { name: '本次调用未收到响应', exact: true })).toBeVisible()
  await expect(response.locator('pre')).toHaveCount(0)
  await expectUnifiedRequestView(dialog)
  const request = await protocolSection(dialog, '下游请求')
  await expect(request.getByLabel('请求 JSON', { exact: true })).toContainText('Network failure fixture')
  await expect(await requestSection(dialog, '调用信息')).toContainText('POST')
  await expect(await requestSection(dialog, '调用信息')).toContainText('/v1/jobs')
})

test('统一详情查看中间态时，新的查询和结果不会重置正文滚动', async ({ page }) => {
  await fillConnection(page)
  let releaseQuery!: () => void
  const gate = new Promise<void>(resolve => { releaseQuery = resolve })
  let queries = 0
  await page.route('**/v1/jobs**', async route => {
    const path = new URL(route.request().url()).pathname
    if (path === '/v1/jobs') return route.fulfill({ status: 202, contentType: 'application/json', headers: { 'Retry-After': '1' }, body: JSON.stringify({ ...baseJob, status: 'RUNNING' }) })
    if (path.endsWith('/artifacts')) return json(route, { object: 'list', data: [{ id: 'art_scroll_fixture', media_type: 'image/png', b64_json: persistedImagePixels }] })
    queries++
    await gate
    return json(route, { ...baseJob, status: 'SUCCEEDED' })
  })
  const requestBody = JSON.stringify({
    schema_version: 'image.request/0.1.0-draft.1', kind: 'image', operation: 'generate', model: 'image-test',
    messages: [{ role: 'user', parts: Array.from({ length: 40 }, (_, index) => ({ type: 'text', text: `Saved instruction ${index + 1}` })) }], output: { count: 1 },
  }, null, 2)
  await page.route(`**/operator/v1/tenants/${tenantID}/jobs/${jobID}`, route => json(route, {
    job: { id: jobID, tenant_id: tenantID, request_id: 'req_01ARZ3NDEKTSV4RRFFQ69G5FAV', client_key_id: clientKeyID, client_key_prefix: 'm2a_browser', client_protocol: 'UNIFIED_ASYNC', provider_protocol: 'OPENAI', public_model_id: 'image-test', media_kind: 'image', operation: 'generate', status: 'RUNNING', expected_outputs: 1, artifact_count: 0, created_at: now, updated_at: now },
    prompt: 'Scroll fixture', prompt_truncated: false, image_request: { body: requestBody, truncated: false }, attempts: [], artifacts: [], attempts_truncated: false, artifacts_truncated: false,
  }))
  await page.getByLabel('提示词', { exact: true }).fill('Scroll fixture')
  await page.getByRole('button', { name: '开始运行', exact: true }).click()
  await expect.poll(() => queries).toBe(1)
  await page.getByRole('button', { name: '查看请求', exact: true }).click()
  const dialog = page.getByRole('dialog', { name: '请求详情', exact: true })
  await protocolSection(dialog, '下游响应')
  const content = await protocolSection(dialog, '请求中间态')
  await expect(content.getByLabel('ImageRequest', { exact: true })).toHaveText(requestBody)
  await content.evaluate(element => { element.scrollTop = 240 })
  await expect.poll(() => content.evaluate(element => element.scrollTop)).toBe(240)
  releaseQuery()
  await expect.poll(() => savedRunRecords(page)).toContain('art_scroll_fixture')
  await expect(dialog.getByRole('heading', { name: '请求中间态', exact: true })).toBeVisible()
  await expect.poll(() => content.evaluate(element => element.scrollTop)).toBe(240)
})
