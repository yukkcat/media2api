import fixture from './fixtures/plugin-documentation.json' with { type: 'json' }
import { expect, test, type Page, type Route } from '@playwright/test'
import { chooseOption } from './select-helpers'

const operatorToken = 'image-preview-test-only-operator-token-000000000000'
const intermediate = { schema_version: 'image.request/0.1.0-draft.1', kind: 'image', operation: 'generate', model: 'image-demo', messages: [{ role: 'user', parts: [{ type: 'text', text: '水彩插画' }] }] }
const success = { compatible: true, codec_revision: 'test-image-codec', simulated_assets: true, image_request: intermediate, provider_request: { contents: [{ role: 'user', parts: [{ text: '水彩插画' }] }] } }
const intermediateResult = { schema_version: 'image.result/0.1.0-draft.1', kind: 'image', outcome: 'complete', assets: [{ id: 'preview-image-1', source: { kind: 'artifact', artifact_id: 'preview-image-1' }, media_type: 'image/png' }], groups: [{ id: 'output-1', kind: 'independent', parts: [{ type: 'image', asset_id: 'preview-image-1', role: 'final' }] }] }
const responseSuccess = { compatible: true, codec_revision: 'test-image-codec', simulated_assets: true, image_result: intermediateResult, client_response: { data: [{ b64_json: 'test-image-base64', revised_prompt: '转换后的响应' }] } }
const requestTitles = ['下游请求', '请求中间态', '上游请求']
const responseTitles = ['上游响应', '响应中间态', '下游响应']
async function json(route: Route, body: unknown, status = 200) { await route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(body) }) }
function node(page: Page, title: string) { return page.getByRole('region', { name: '协议转换完整流程', exact: true, includeHidden: true }).getByRole('button', { name: title, exact: true, includeHidden: true }) }
async function showNavigation(page: Page) {
  const back = page.getByRole('button', { name: '返回导航', exact: true })
  if (await back.isVisible()) await back.click()
}
async function selectNode(page: Page, title: string) {
  await showNavigation(page)
  await node(page, title).click()
}
async function configure(page: Page, open = true) {
  const trigger = page.getByRole('button', { name: '协议与模型配置', exact: true })
  if ((await trigger.getAttribute('aria-expanded') === 'true') !== open) await trigger.click()
  await page.locator('.m2-image-preview-controls').evaluate(async element => { await Promise.allSettled(element.getAnimations({ subtree: true }).map(animation => animation.finished)) })
}
function output(page: Page, title: string) { return page.locator(`pre[aria-label="${title}"]`) }
function status(page: Page, text: string) { return page.getByRole('status').filter({ hasText: text }) }
function deferred() {
  let release: () => void = () => undefined
  const promise = new Promise<void>(resolve => { release = resolve })
  return { promise, release: () => release() }
}
async function expectState(page: Page, title: string, state: string) { await expect(node(page, title).locator('[data-state]')).toHaveAttribute('data-state', state) }
async function expectSuccess(page: Page) {
  await expect(status(page, '请求转换通过')).toBeVisible()
  await expect(status(page, '返回转换通过')).toBeVisible()
}
async function run(page: Page) {
  await page.getByRole('button', { name: '预览请求与返回', exact: true }).click()
  await expectSuccess(page)
}

async function openPreview(page: Page, respond: (route: Route) => Promise<void> = route => json(route, route.request().postDataJSON().direction === 'response' ? responseSuccess : success)) {
  await page.route('**/operator/v1/**', async route => {
    expect(route.request().headers().authorization).toBe(`Bearer ${operatorToken}`)
    const path = new URL(route.request().url()).pathname
    if (path === '/operator/v1/system/update-status') return json(route, { current_version: '1.0.0', latest_version: '1.0.0', update_available: false, release_url: '', release_notes: '', published_at: null, status: 'CURRENT' })
    if (path === '/operator/v1/tenants') return json(route, { object: 'list', data: [{ id: 'ten_01ARZ3NDEKTSV4RRFFQ69G5FAV', name: 'Mock preview', status: 'ACTIVE' }] })
    if (path === '/operator/v1/plugins') return json(route, { scope: 'operator_process', snapshot_id: 'preview-mock', data: Object.values(fixture).filter(item => item.manifest.key.kind === (new URL(route.request().url()).searchParams.get('kind') ?? item.manifest.key.kind)) })
    if (path === '/operator/v1/image-conversions/preview') return respond(route)
    throw new Error(`Unexpected request in isolated preview: ${path}`)
  })
  await page.goto('/plugins')
  await page.getByLabel('管理令牌', { exact: true }).fill(operatorToken)
  await page.getByRole('button', { name: '登录', exact: true }).click()
  await expect(page.getByRole('button', { name: '工具菜单', exact: true })).toBeVisible()
  await page.getByRole('button', { name: '工具菜单', exact: true }).click()
  await page.getByRole('menuitem', { name: '转换预览', exact: true }).click()
  await expect(page.getByRole('dialog', { name: '图片协议转换预览', exact: true })).toBeVisible()
  await configure(page)
  await chooseOption(page, page.getByRole('combobox', { name: '参数参考模型', exact: true }), 'gpt-image-2')
  await configure(page, false)
}

async function expectRoundTripLayout(page: Page) {
  await showNavigation(page)
  const flow = page.getByRole('region', { name: '协议转换完整流程', exact: true })
  await expect(flow.getByRole('button')).toHaveCount(6)
  for (const [label, titles] of [['请求去程', requestTitles], ['响应回程', responseTitles]] as const) {
    const row = flow.getByRole('list', { name: label, exact: true })
    await expect(row.getByRole('button')).toHaveCount(titles.length)
    for (const [index, title] of titles.entries()) {
      await expect(row.getByRole('button').nth(index)).toHaveAccessibleName(title)
      await expect(row.getByRole('button').nth(index)).toHaveAttribute('type', 'button')
    }
  }
  const positions = await flow.getByRole('button').evaluateAll(items => items.map(item => {
    const rect = item.getBoundingClientRect()
    return { x: rect.x, y: rect.y, height: rect.height }
  }))
  for (let index = 1; index < positions.length; index++) {
    expect(Math.abs(positions[index].x - positions[index - 1].x)).toBeLessThanOrEqual(1)
    expect(positions[index].y).toBeGreaterThanOrEqual(positions[index - 1].y + positions[index - 1].height)
  }
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(page.viewportSize()!.width + 1)
}

test('共享配置展示完整往返流程，一次预览两方向并按节点查看唯一 JSON', async ({ page }, testInfo) => {
  const calls: Record<string, unknown>[] = []
  await openPreview(page, async route => {
    const body = route.request().postDataJSON()
    calls.push(body)
    expect(body).toMatchObject({ client_protocol: 'OPENAI', provider_protocol: 'GEMINI' })
    if (body.direction === 'request') {
      expect(body.request).toMatchObject({ prompt: '画一只橘猫', n: 1 })
      expect(body).not.toHaveProperty('provider_response')
      await json(route, { ...success, omitted_fields: [{ path: 'generation.seed', reason: '目标接口没有该字段' }] })
    } else {
      expect(body.provider_response).toHaveProperty('candidates')
      expect(body).not.toHaveProperty('request')
      expect(body).not.toHaveProperty('client_operation')
      await json(route, responseSuccess)
    }
  })
  await expect(page.getByRole('button', { name: '协议与模型配置', exact: true })).toHaveAttribute('aria-expanded', 'false')
  await expect(page.locator('[aria-label="当前转换配置"]')).toContainText('OpenAI Images')
  await expect(page.locator('[aria-label="当前转换配置"]')).toContainText('Gemini Images')
  await configure(page)
  await expect(page.getByRole('combobox', { name: '下游协议', exact: true })).toContainText('OpenAI Images')
  await expect(page.getByRole('combobox', { name: '上游协议', exact: true })).toContainText('Gemini Images')
  await expect(page.getByRole('button', { name: '文本生图', exact: true })).toHaveAttribute('aria-pressed', 'true')
  await expect(node(page, '下游请求')).toHaveAttribute('aria-pressed', 'true')
  await configure(page, false)
  await expectRoundTripLayout(page)
  const dialog = page.getByRole('dialog', { name: '图片协议转换预览', exact: true })
  await dialog.screenshot({ path: testInfo.outputPath('roundtrip-preview-top.png') })
  await page.getByRole('region', { name: '协议转换完整流程', exact: true }).screenshot({ path: testInfo.outputPath('roundtrip-flow.png') })
  await run(page)
  expect(calls.map(call => call.direction).sort()).toEqual(['request', 'response'])
  expect(calls[0]).toMatchObject({ public_model: calls[1].public_model, upstream_model: calls[1].upstream_model })
  for (const [title, text] of [['请求中间态', 'image.request'], ['上游请求', 'contents'], ['响应中间态', 'preview-image-1'], ['下游响应', '转换后的响应']]) {
    await selectNode(page, title)
    await expect(node(page, title)).toHaveAttribute('aria-pressed', 'true')
    await expectState(page, title, 'ready')
    await expect(output(page, title)).toContainText(text)
    await expect(dialog.locator('pre')).toHaveCount(1)
    await expect(dialog.getByRole('textbox', { name: /^(下游请求|上游响应) JSON$/ })).toHaveCount(0)
  }
  expect(calls).toHaveLength(2)
  await expectSuccess(page)
  await expectRoundTripLayout(page)
  await selectNode(page, '下游响应')
  await output(page, '下游响应').scrollIntoViewIfNeeded()
  await dialog.screenshot({ path: testInfo.outputPath('roundtrip-preview-response.png') })
})

test('流程节点支持键盘选择，输入草稿切换不重发请求', async ({ page }) => {
  let calls = 0
  await openPreview(page, async route => { calls++; await json(route, route.request().postDataJSON().direction === 'response' ? responseSuccess : success) })
  const viewerId = await page.getByRole('region', { name: '下游请求内容', exact: true, includeHidden: true }).getAttribute('id')
  expect(viewerId).toBeTruthy()
  for (const title of [...requestTitles, ...responseTitles]) await expect(node(page, title)).toHaveAttribute('aria-controls', viewerId!)
  await selectNode(page, '下游请求')
  const requestDraft = '{"model":"image-demo","prompt":"我的请求草稿","n":1}'
  await page.getByRole('textbox', { name: '下游请求 JSON', exact: true }).fill(requestDraft)
  await showNavigation(page)
  await node(page, '上游响应').focus()
  await page.keyboard.press('Enter')
  await expect(node(page, '上游响应')).toHaveAttribute('aria-pressed', 'true')
  if (page.viewportSize()!.width > 760) await expect(node(page, '上游响应')).toBeFocused()
  else await expect(page.getByRole('region', { name: '上游响应内容', exact: true })).toBeVisible()
  const responseDraft = '{"candidates":[],"marker":"我的响应草稿"}'
  await page.getByRole('textbox', { name: '上游响应 JSON', exact: true }).fill(responseDraft)
  await showNavigation(page)
  await node(page, '下游请求').focus()
  await page.keyboard.press('Space')
  await expect(page.getByRole('textbox', { name: '下游请求 JSON', exact: true })).toHaveValue(requestDraft)
  expect(calls).toBe(0)
  await run(page)
  await showNavigation(page)
  await node(page, '响应中间态').focus()
  await page.keyboard.press('Enter')
  await expect(output(page, '响应中间态')).toContainText('image.result')
  if (page.viewportSize()!.width > 760) await expect(node(page, '响应中间态')).toBeFocused()
  else await expect(page.getByRole('region', { name: '响应中间态内容', exact: true })).toBeVisible()
  await selectNode(page, '上游响应')
  await expect(page.getByRole('textbox', { name: '上游响应 JSON', exact: true })).toHaveValue(responseDraft)
  expect(calls).toBe(2)
})

test('编辑与重载输入只清除对应方向，另一段结果和草稿保留', async ({ page }) => {
  await openPreview(page)
  await run(page)
  await selectNode(page, '下游请求')
  const request = page.getByRole('textbox', { name: '下游请求 JSON', exact: true })
  await request.fill('{"model":"image-demo","prompt":"修改请求","n":1}')
  await expect(status(page, '请求转换通过')).toHaveCount(0)
  await expect(status(page, '返回转换通过')).toBeVisible()
  await expectState(page, '请求中间态', 'idle')
  await expectState(page, '响应中间态', 'ready')
  await selectNode(page, '下游响应')
  await expect(output(page, '下游响应')).toContainText('转换后的响应')
  await run(page)
  await selectNode(page, '上游响应')
  const response = page.getByRole('textbox', { name: '上游响应 JSON', exact: true })
  await response.fill('{"candidates":[],"marker":"修改响应"}')
  await expect(status(page, '返回转换通过')).toHaveCount(0)
  await expect(status(page, '请求转换通过')).toBeVisible()
  await expectState(page, '响应中间态', 'idle')
  await expectState(page, '请求中间态', 'ready')
  await page.getByRole('button', { name: '载入响应示例', exact: true }).click()
  expect(JSON.parse(await response.inputValue())).toHaveProperty('candidates')
  await expect(response).not.toHaveValue(/修改响应/)
  await expect(status(page, '请求转换通过')).toBeVisible()
  await run(page)
  await selectNode(page, '下游请求')
  await page.getByRole('button', { name: '载入请求示例', exact: true }).click()
  await expect(request).not.toHaveValue(/修改请求/)
  await expect(status(page, '返回转换通过')).toBeVisible()
  await expect(status(page, '请求转换通过')).toHaveCount(0)
})

test('协议、模型和场景共享配置变化均清除两段结果', async ({ page }) => {
  await openPreview(page)
  const changes = [
    () => page.getByRole('textbox', { name: '公共模型', exact: true }).fill('another-public-model'),
    () => page.getByRole('textbox', { name: '上游模型', exact: true }).fill('another-upstream-model'),
    async () => {
      await chooseOption(page, page.getByRole('combobox', { name: '下游协议', exact: true }), 'M2A OpenAI Images')
      await chooseOption(page, page.getByRole('combobox', { name: '参数参考模型', exact: true }), 'gpt-image-2')
    },
    () => chooseOption(page, page.getByRole('combobox', { name: '上游协议', exact: true }), 'OpenAI Images'),
    () => page.getByRole('button', { name: '参考图编辑', exact: true }).click(),
  ]
  for (const change of changes) {
    await run(page)
    await configure(page)
    await change()
    await configure(page, false)
    await expect(status(page, '请求转换通过')).toHaveCount(0)
    await expect(status(page, '返回转换通过')).toHaveCount(0)
    for (const title of ['请求中间态', '上游请求', '响应中间态', '下游响应']) await expectState(page, title, 'idle')
  }
})

test('自定义映射共用折叠配置并发送两方向模板，编辑模板清除两段结果', async ({ page }) => {
  const calls: Record<string, unknown>[] = []
  await openPreview(page, async route => {
    const body = route.request().postDataJSON()
    calls.push(body)
    expect(body).toMatchObject({ client_protocol: 'CUSTOM', provider_protocol: 'CUSTOM', client_template: { revision: 'image-text-v1' }, provider_template: { revision: 'image-text-v1' } })
    await json(route, body.direction === 'response' ? responseSuccess : success)
  })
  await configure(page)
  await chooseOption(page, page.getByRole('combobox', { name: '下游协议', exact: true }), '自定义协议')
  await chooseOption(page, page.getByRole('combobox', { name: '上游协议', exact: true }), '自定义协议')
  await configure(page, false)
  await selectNode(page, '下游请求')
  const disclosure = page.getByRole('button', { name: '自定义映射模板', exact: true })
  await expect(disclosure).toHaveAttribute('aria-expanded', 'false')
  await expect(page.getByRole('textbox', { name: '下游映射模板', exact: true })).toHaveCount(0)
  await disclosure.click()
  const template = page.getByRole('textbox', { name: '下游映射模板', exact: true })
  await expect(template).toHaveValue(/image-text-v1/)
  await expect(page.getByRole('textbox', { name: '上游映射模板', exact: true })).toHaveValue(/image-text-v1/)
  await run(page)
  expect(calls).toHaveLength(2)
  await selectNode(page, '下游请求')
  if (await disclosure.getAttribute('aria-expanded') === 'false') await disclosure.click()
  await template.fill(JSON.stringify({ ...JSON.parse(await template.inputValue()), note: '修改映射' }))
  await expect(status(page, '请求转换通过')).toHaveCount(0)
  await expect(status(page, '返回转换通过')).toHaveCount(0)
})

test('请求编码失败仍保留请求中间态，返回转换独立成功', async ({ page }) => {
  await openPreview(page, async route => {
    await json(route, route.request().postDataJSON().direction === 'response' ? responseSuccess : { ...success, compatible: false, provider_request: undefined, issue: { stage: 'encode', message: '上游协议不支持该参数' } })
  })
  await page.getByRole('button', { name: '预览请求与返回', exact: true }).click()
  await expect(status(page, '返回转换通过')).toBeVisible()
  await expect(page.locator('.m2-image-preview-outcomes').getByRole('alert')).toContainText('上游协议不支持该参数')
  await expect(page.getByRole('status').filter({ hasText: '上游请求编码' })).toBeVisible()
  await expectState(page, '请求中间态', 'ready')
  await expectState(page, '上游请求', 'error')
  await selectNode(page, '请求中间态')
  await expect(output(page, '请求中间态')).toContainText('image.request')
  await selectNode(page, '上游请求')
  await expect(output(page, '上游请求')).toHaveCount(0)
  await selectNode(page, '下游响应')
  await expect(output(page, '下游响应')).toContainText('转换后的响应')
})

test('返回解析与编码失败定位准确，保留已解析响应中间态并清除旧结果', async ({ page }) => {
  let responseCalls = 0
  await openPreview(page, async route => {
    if (route.request().postDataJSON().direction === 'request') return json(route, success)
    responseCalls++
    await json(route, responseCalls === 1
      ? { ...responseSuccess, compatible: false, client_response: undefined, issue: { stage: 'response_encode', message: '下游格式不支持该图片结果' } }
      : { compatible: false, codec_revision: 'test-image-codec', issue: { stage: 'response_decode', message: '上游响应缺少图片' } })
  })
  await page.getByRole('button', { name: '预览请求与返回', exact: true }).click()
  await expect(status(page, '请求转换通过')).toBeVisible()
  await expect(page.locator('.m2-image-preview-outcomes').getByRole('alert')).toContainText('下游格式不支持该图片结果')
  await expect(page.getByRole('status').filter({ hasText: '下游响应编码' })).toBeVisible()
  await expectState(page, '响应中间态', 'ready')
  await expectState(page, '下游响应', 'error')
  await selectNode(page, '响应中间态')
  await expect(output(page, '响应中间态')).toContainText('preview-image-1')
  await selectNode(page, '上游响应')
  await page.getByRole('textbox', { name: '上游响应 JSON', exact: true }).fill('{"candidates":[]}')
  await page.getByRole('button', { name: '预览请求与返回', exact: true }).click()
  await expect(page.locator('.m2-image-preview-outcomes').getByRole('alert')).toContainText('上游响应缺少图片')
  await expect(page.getByRole('status').filter({ hasText: '上游响应解析' })).toBeVisible()
  await expectState(page, '响应中间态', 'error')
  await selectNode(page, '响应中间态')
  await expect(output(page, '响应中间态')).toHaveCount(0)
  await expect(status(page, '请求转换通过')).toBeVisible()
})

test('无效 JSON 仅拦截对应方向，另一方向仍完成预览', async ({ page }) => {
  const calls: string[] = []
  await openPreview(page, async route => {
    const direction = route.request().postDataJSON().direction
    calls.push(direction)
    await json(route, direction === 'response' ? responseSuccess : success)
  })
  await selectNode(page, '下游请求')
  await page.getByRole('textbox', { name: '下游请求 JSON', exact: true }).fill('{ invalid')
  await page.getByRole('button', { name: '预览请求与返回', exact: true }).click()
  await expect(page.locator('.m2-image-preview-outcomes').getByRole('alert')).toContainText('下游请求 JSON不是有效的 JSON')
  await expect(status(page, '返回转换通过')).toBeVisible()
  expect(calls).toEqual(['response'])
  await selectNode(page, '下游请求')
  await page.getByRole('button', { name: '载入请求示例', exact: true }).click()
  await selectNode(page, '上游响应')
  await page.getByRole('textbox', { name: '上游响应 JSON', exact: true }).fill('{ invalid')
  await page.getByRole('button', { name: '预览请求与返回', exact: true }).click()
  await expect(page.locator('.m2-image-preview-outcomes').getByRole('alert')).toContainText('上游响应 JSON不是有效的 JSON')
  await expect(status(page, '请求转换通过')).toBeVisible()
  expect(calls).toEqual(['response', 'request'])
})

test('两方向并行运行时锁定重复提交，取消同时中止且不接受迟到结果', async ({ page }) => {
  const gate = deferred()
  let calls = 0
  await openPreview(page, async route => {
    calls++
    await gate.promise
    await json(route, route.request().postDataJSON().direction === 'response' ? responseSuccess : success).catch(() => undefined)
  })
  try {
    await page.getByRole('button', { name: '预览请求与返回', exact: true }).click()
    await expect.poll(() => calls).toBe(2)
    await expect(page.getByRole('button', { name: '正在预览…', exact: true })).toBeDisabled()
    for (const title of ['请求中间态', '上游请求', '响应中间态', '下游响应']) await expectState(page, title, 'pending')
    await selectNode(page, '下游响应')
    expect(calls).toBe(2)
    await page.getByRole('button', { name: '取消预览', exact: true }).click()
    await expect(page.getByRole('button', { name: '预览请求与返回', exact: true })).toBeEnabled()
    gate.release()
    await expect(status(page, '请求转换通过')).toHaveCount(0)
    await expect(status(page, '返回转换通过')).toHaveCount(0)
    for (const title of ['请求中间态', '上游请求', '响应中间态', '下游响应']) await expectState(page, title, 'idle')
  } finally { gate.release() }
})

test('旧请求迟到时不会覆盖新草稿结果，另一方向可以独立先完成', async ({ page }) => {
  const oldRequest = deferred()
  let requestCalls = 0
  let responseCalls = 0
  const oldRouteFinished = deferred()
  await openPreview(page, async route => {
    if (route.request().postDataJSON().direction === 'response') {
      responseCalls++
      return json(route, responseSuccess)
    }
    requestCalls++
    if (requestCalls === 1) {
      await oldRequest.promise
      await json(route, { ...success, provider_request: { marker: '过期结果' } }).catch(() => undefined)
      oldRouteFinished.release()
    } else await json(route, { ...success, provider_request: { marker: '最新结果' } })
  })
  try {
    await selectNode(page, '下游请求')
    await page.getByRole('button', { name: '预览请求与返回', exact: true }).click()
    await expect.poll(() => requestCalls).toBe(1)
    await expect(status(page, '返回转换通过')).toBeVisible()
    await expectState(page, '响应中间态', 'ready')
    await expectState(page, '请求中间态', 'pending')
    await page.getByRole('textbox', { name: '下游请求 JSON', exact: true }).fill('{"model":"image-demo","prompt":"新草稿","n":1}')
    await expect(status(page, '返回转换通过')).toBeVisible()
    await expect(page.getByRole('button', { name: '预览请求与返回', exact: true })).toBeEnabled()
    await run(page)
    await selectNode(page, '上游请求')
    await expect(output(page, '上游请求')).toContainText('最新结果')
    oldRequest.release()
    await oldRouteFinished.promise
    await expect(output(page, '上游请求')).toContainText('最新结果')
    await expect(output(page, '上游请求')).not.toContainText('过期结果')
    expect(requestCalls).toBe(2)
    expect(responseCalls).toBe(2)
  } finally { oldRequest.release() }
})

test('编辑已完成的请求后，延迟返回完成不会把输入切换到失效结果', async ({ page }) => {
  const pendingResponse = deferred()
  let calls = 0
  await openPreview(page, async route => {
    calls++
    if (route.request().postDataJSON().direction === 'request') return json(route, success)
    await pendingResponse.promise
    await json(route, responseSuccess).catch(() => undefined)
  })
  try {
    await selectNode(page, '下游请求')
    await page.getByRole('button', { name: '预览请求与返回', exact: true }).click()
    await expect.poll(() => calls).toBe(2)
    await expect(status(page, '请求转换通过')).toBeVisible()
    await expectState(page, '响应中间态', 'pending')
    await expect(node(page, '下游请求')).toHaveAttribute('aria-pressed', 'true')
    const draft = '{"model":"image-demo","prompt":"等待返回时的新草稿","n":1}'
    await page.getByRole('textbox', { name: '下游请求 JSON', exact: true }).fill(draft)
    await expectState(page, '请求中间态', 'idle')
    pendingResponse.release()
    await expect(status(page, '返回转换通过')).toBeVisible()
    await expect(status(page, '请求转换通过')).toHaveCount(0)
    await expect(node(page, '下游请求')).toHaveAttribute('aria-pressed', 'true')
    await expect(page.getByRole('textbox', { name: '下游请求 JSON', exact: true })).toHaveValue(draft)
    await expect(output(page, '上游请求')).toHaveCount(0)
  } finally { pendingResponse.release() }
})

test('Stability 两端共用操作路径，两方向仅请求发送 client_operation', async ({ page }) => {
  const directions: string[] = []
  await openPreview(page, async route => {
    const body = route.request().postDataJSON()
    directions.push(body.direction)
    expect(body).toMatchObject({ client_protocol: 'STABILITY_IMAGES', provider_protocol: 'STABILITY_IMAGES', upstream_model: 'edit/outpaint' })
    if (body.direction === 'request') {
      expect(body.client_operation).toBe('edit/outpaint')
      expect(body.request).toMatchObject({ output_format: 'png', left: 256 })
    } else expect(body).not.toHaveProperty('client_operation')
    await json(route, body.direction === 'response' ? responseSuccess : success)
  })
  await configure(page)
  await chooseOption(page, page.getByRole('combobox', { name: '下游协议', exact: true }), 'Stability AI')
  await chooseOption(page, page.getByRole('combobox', { name: '上游协议', exact: true }), 'Stability AI')
  await chooseOption(page, page.getByRole('combobox', { name: 'Stability 请求操作', exact: true }), 'edit/outpaint')
  await expect(page.getByRole('textbox', { name: '上游模型', exact: true })).toHaveValue('edit/outpaint')
  await expect(page.getByRole('button', { name: '参考图编辑', exact: true })).toHaveAttribute('aria-pressed', 'true')
  await run(page)
  expect(directions.sort()).toEqual(['request', 'response'])
})

test('固定工作台保持窗口与顶部操作稳定，详情滚动按节点保留，手机可前进返回', async ({ page }, testInfo) => {
  await page.setViewportSize({ width: page.viewportSize()!.width, height: 680 })
  const viewport = page.viewportSize()!
  await openPreview(page, route => json(route, route.request().postDataJSON().direction === 'request' ? success : { ...responseSuccess, client_response: { data: Array.from({ length: 80 }, (_, index) => ({ b64_json: `preview-image-${index}`, revised_prompt: '用于检查内容区独立滚动' })) } }))
  const dialog = page.getByRole('dialog', { name: '图片协议转换预览', exact: true })
  await expect(dialog).toHaveClass(/m2-detail-workspace-dialog/)
  await dialog.evaluate(async element => { await Promise.all(element.getAnimations().map(animation => animation.finished)) })
  const initialRect = (await dialog.boundingBox())!
  const initialAction = (await page.getByRole('button', { name: '预览请求与返回', exact: true }).boundingBox())!
  const navigation = page.locator('.m2-detail-workspace-navigation')
  const initialViewer = page.getByRole('region', { name: '下游请求内容', exact: true, includeHidden: true })
  await expect(initialViewer).toHaveCount(1)
  if (page.viewportSize()!.width > 760) {
    await expect(initialViewer).toBeVisible()
    const left = (await navigation.boundingBox())!
    const right = (await page.locator('.m2-detail-workspace-document').boundingBox())!
    expect(right.x).toBeGreaterThanOrEqual(left.x + left.width - 1)
    expect(Math.abs(right.y - left.y)).toBeLessThanOrEqual(1)
    const editor = page.getByRole('textbox', { name: '下游请求 JSON', exact: true })
    await editor.focus()
    await page.setViewportSize({ width: 390, height: viewport.height })
    await expect(initialViewer).toBeVisible()
    await expect(navigation).not.toBeVisible()
    await expect(editor).toBeFocused()
    await page.setViewportSize(viewport)
    await expect(navigation).toBeVisible()
    await expect(editor).toBeFocused()
    await node(page, '下游请求').focus()
    await page.setViewportSize({ width: 390, height: viewport.height })
    await expect(navigation).toBeVisible()
    await expect(initialViewer).not.toBeVisible()
    await expect(node(page, '下游请求')).toBeFocused()
    await page.setViewportSize(viewport)
    await expect(initialViewer).toBeVisible()
    await expect(node(page, '下游请求')).toBeFocused()
  } else {
    await expect(initialViewer).not.toBeVisible()
    await expect(navigation).toBeVisible()
    await selectNode(page, '下游请求')
    await expect(initialViewer).toBeVisible()
    await expect(navigation).not.toBeVisible()
    await expect(page.getByRole('button', { name: '返回导航', exact: true })).toBeInViewport()
    await page.getByRole('button', { name: '返回导航', exact: true }).click()
    await expect(node(page, '下游请求')).toBeFocused()
    await expect(navigation).toBeVisible()
  }
  await run(page)
  await selectNode(page, '下游响应')
  const viewer = page.getByRole('region', { name: '下游响应内容', exact: true })
  await expect(output(page, '下游响应')).toContainText('preview-image-79')
  await viewer.evaluate(element => { element.scrollTop = 120 })
  await expect.poll(() => viewer.evaluate(element => element.scrollTop)).toBeGreaterThan(0)
  const scroll = await viewer.evaluate(element => element.scrollTop)
  await selectNode(page, '请求中间态')
  await expect(output(page, '请求中间态')).toContainText('image.request')
  if (page.viewportSize()!.width > 760) await expect(node(page, '请求中间态')).toBeFocused()
  await selectNode(page, '下游响应')
  await expect.poll(() => page.getByRole('region', { name: '下游响应内容', exact: true }).evaluate(element => element.scrollTop)).toBe(scroll)
  if (viewport.width > 760) {
    await viewer.focus()
    await page.setViewportSize({ width: 390, height: viewport.height })
    await expect(viewer).toBeVisible()
    await expect(viewer).toBeFocused()
    await expect.poll(() => viewer.evaluate(element => element.scrollTop)).toBe(scroll)
    await page.getByRole('button', { name: '返回导航', exact: true }).focus()
    await expect(page.getByRole('button', { name: '返回导航', exact: true })).toBeFocused()
    await page.setViewportSize(viewport)
    await expect(navigation).toBeVisible()
    await expect(viewer).toBeFocused()
    await expect.poll(() => viewer.evaluate(element => element.scrollTop)).toBe(scroll)
  }
  await expectSuccess(page)
  await expect(page.getByRole('button', { name: '预览请求与返回', exact: true })).toBeInViewport()
  const finalRect = (await dialog.boundingBox())!
  for (const key of ['x', 'y', 'width', 'height'] as const) expect(Math.abs(finalRect[key] - initialRect[key])).toBeLessThanOrEqual(1)
  const finalAction = (await page.getByRole('button', { name: '预览请求与返回', exact: true }).boundingBox())!
  expect(Math.abs(finalAction.y - initialAction.y)).toBeLessThanOrEqual(1)
  expect(await dialog.locator('.m2-modal-body').evaluate(element => element.scrollTop)).toBe(0)
  await dialog.screenshot({ path: testInfo.outputPath('detail-workspace-scroll.png'), animations: 'disabled' })
})

test('方向键与首尾键在左侧导航移动，手机返回恢复原节点焦点', async ({ page }) => {
  await openPreview(page)
  await node(page, '下游请求').focus()
  await page.keyboard.press('End')
  await expect(node(page, '下游响应')).toBeFocused()
  if (page.viewportSize()!.width <= 760) {
    await expect(node(page, '下游请求')).toHaveAttribute('aria-pressed', 'true')
    await page.keyboard.press('Enter')
    await expect(page.getByRole('region', { name: '下游响应内容', exact: true })).toBeVisible()
    await showNavigation(page)
    await expect(node(page, '下游响应')).toBeFocused()
  } else await expect(node(page, '下游响应')).toHaveAttribute('aria-pressed', 'true')
  await page.keyboard.press('Home')
  await expect(node(page, '下游请求')).toBeFocused()
  await page.keyboard.press('ArrowDown')
  await expect(node(page, '请求中间态')).toBeFocused()
  await page.keyboard.press('ArrowUp')
  await expect(node(page, '下游请求')).toBeFocused()
  await page.keyboard.press('Enter')
  await expect(page.getByRole('textbox', { name: '下游请求 JSON', exact: true })).toBeVisible()
})

test('减少动态效果时内容切换与双向取消仍可用且无加载旋转', async ({ page }) => {
  await page.emulateMedia({ reducedMotion: 'reduce' })
  const gate = deferred()
  let calls = 0
  await openPreview(page, async route => {
    calls++
    await gate.promise
    await json(route, route.request().postDataJSON().direction === 'request' ? success : responseSuccess).catch(() => undefined)
  })
  try {
    await selectNode(page, '下游请求')
    await expect(page.locator('.m2-detail-workspace-content-body')).toHaveCSS('animation-name', 'none')
    await page.getByRole('button', { name: '预览请求与返回', exact: true }).click()
    await expect.poll(() => calls).toBe(2)
    await expectState(page, '请求中间态', 'pending')
    await expect(node(page, '请求中间态').locator('[data-state] svg')).toHaveCSS('animation-name', 'none')
    await selectNode(page, '上游响应')
    await expect(page.getByRole('textbox', { name: '上游响应 JSON', exact: true })).toBeVisible()
    await expect(page.locator('.m2-detail-workspace-content-body')).toHaveCSS('animation-name', 'none')
    await expect(page.getByRole('button', { name: '取消预览', exact: true })).toBeInViewport()
    await page.getByRole('button', { name: '取消预览', exact: true }).click()
    await expect(page.getByRole('button', { name: '预览请求与返回', exact: true })).toBeEnabled()
  } finally { gate.release() }
})


test('协议图标在目录为空时保持一致，切换厂商同步更新流程与配置', async ({ page }, testInfo) => {
  await openPreview(page)
  await configure(page)
  const client = page.getByRole('combobox', { name: '下游协议', exact: true })
  const provider = page.getByRole('combobox', { name: '上游协议', exact: true })
  await expect(client.locator('[data-provider="openai"]')).toBeVisible()
  await expect(provider.locator('[data-provider="gemini"]')).toBeVisible()
  for (const [label, brand] of [['Stability AI', 'stability'], ['千问 · DashScope 原生', 'qwen'], ['自定义协议', '']] as const) {
    await chooseOption(page, provider, label)
    if (brand) await expect(provider.locator('[data-provider="' + brand + '"]')).toBeVisible()
    else {
      await expect(provider.locator('[data-provider]')).toHaveCount(0)
      await expect(provider.locator('svg').first()).toBeVisible()
    }
    await configure(page, false)
    await showNavigation(page)
    for (const title of ['上游请求', '上游响应']) {
      const mark = node(page, title).locator('.m2-protocol-conversion-node-icon')
      await expect(mark.locator('svg')).toBeVisible()
      if (brand) await expect(mark.locator('[data-provider="' + brand + '"]')).toBeVisible()
      else await expect(mark.locator('[data-provider]')).toHaveCount(0)
    }
    const route = page.locator('[aria-label="当前转换配置"]')
    if (brand) await expect(route.locator('[data-provider="' + brand + '"]')).toBeVisible()
    await configure(page)
  }
  await chooseOption(page, provider, 'Gemini Images')
  await configure(page, false)
  await expectRoundTripLayout(page)
  await page.getByRole('dialog', { name: '图片协议转换预览', exact: true }).screenshot({ path: testInfo.outputPath('protocol-icons.png') })
})
