import { expect, test, type Page, type Route } from '@playwright/test'
import { chooseOption } from './select-helpers'

const token = 'browser-test-only-operator-token-000000000000'
const tenantID = 'ten_01ARZ3NDEKTSV4RRFFQ69G5FAV'
const channelID = 'chn_01ARZ3NDEKTSV4RRFFQ69G5FB0'
const keyID = 'ck_01ARZ3NDEKTSV4RRFFQ69G5FAY'
const timestamp = '2026-09-01T00:00:00Z'
const common = { tenant_id: tenantID, request_id: 'req_01ARZ3NDEKTSV4RRFFQ69G5FAX', client_key_id: keyID, client_key_prefix: 'm2a_test', client_protocol: 'OPENAI', provider_protocol: 'GEMINI', public_model_id: 'image-edit', media_kind: 'image', operation: 'edit', created_at: timestamp, updated_at: '2026-09-01T00:00:02Z', terminal_at: '2026-09-01T00:00:02Z', expected_outputs: 1, artifact_count: 0, channel_id: channelID, channel_name: '香蕉渠道', upstream_model_id: 'gemini-image', client_status_code: 200, upstream_status_code: 200, input_tokens: '1234', output_tokens: '56', response_format: 'URL' }
const latest = { ...common, id: 'job_01ARZ3NDEKTSV4RRFFQ69G5FB9', status: 'SUCCEEDED' }
const older = { ...common, id: 'job_01ARZ3NDEKTSV4RRFFQ69G5FAW', status: 'FAILED' }
const detail = { job: older, prompt: '一只在窗边晒太阳的猫', prompt_truncated: false, attempts_truncated: false, artifacts_truncated: false, attempts: [1, 2].map(sequence => ({ id: `att_01ARZ3NDEKTSV4RRFFQ69G5FB${sequence}`, sequence, channel_id: channelID, channel_name: '香蕉渠道', protocol: 'GEMINI', upstream_model_id: 'gemini-image', status: 'FAILED', created_at: timestamp, error_code: 'provider_error', error_message: '测试上游暂时不可用' })), artifacts: [] }
const listArtifacts = Array.from({ length: 4 }, (_, index) => ({ id: `art_01ARZ3NDEKTSV4RRFFQ69G5FC${index}`, content_status: 'AVAILABLE', retention_status: 'RETAINED', media_type: 'image/png', storage_location: 'OBJECT', created_at: timestamp, width: 64, height: 64 }))

async function json(route: Route, body: unknown, status = 200) { await route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(body) }) }
async function prepare(page: Page, initialRowCount = 1, includeListArtifacts = false) {
  const lists: URL[] = [], details: string[] = [], hidden = new Set<string>()
  const initialRows = initialRowCount === 1 ? [latest] : [latest, ...Array.from({ length: initialRowCount - 1 }, (_, index) => ({ ...latest, id: `job_01ARZ3NDEKTSV4RRFFQ69G5F${String(index + 1).padStart(2, '0')}` }))]
  await page.route('**/operator/v1/**', async route => {
    const url = new URL(route.request().url())
    expect(route.request().headers().authorization).toBe(`Bearer ${token}`)
    if (url.pathname === '/operator/v1/tenants') return json(route, { object: 'list', data: [{ id: tenantID, name: '本地验收', status: 'ACTIVE', created_at: timestamp, updated_at: timestamp }] })
    if (url.pathname.endsWith('/channels')) return json(route, { object: 'list', data: [{ id: channelID, tenant_id: tenantID, name: '香蕉渠道' }] })
    if (url.pathname.endsWith('/public-models')) return json(route, { object: 'list', data: [{ id: 'pm_01ARZ3NDEKTSV4RRFFQ69G5FB1', tenant_id: tenantID, public_id: 'image-edit' }] })
    if (url.pathname.endsWith('/client-keys')) return json(route, { object: 'list', data: [{ id: keyID, tenant_id: tenantID, key_prefix: 'm2a_test' }] })
    if (url.pathname.endsWith('/jobs/hide')) {
      const payload = route.request().postDataJSON() as { job_ids?: string[] }
      for (const id of payload.job_ids ?? []) hidden.add(id)
      return json(route, { hidden: payload.job_ids?.length ?? 0 })
    }
    if (url.pathname.endsWith('/jobs')) {
      lists.push(url)
      const filtered = url.searchParams.has('search') || url.searchParams.get('status') === 'FAILED' || url.searchParams.has('channel_id')
      const rows = filtered || url.searchParams.has('after') ? [older] : initialRows
      const visible = rows.filter(item => !hidden.has(item.id)).map(item => includeListArtifacts && url.searchParams.get('include_artifacts') === 'true' && item.id === latest.id ? { ...item, artifact_count: listArtifacts.length, artifacts: listArtifacts } : item)
      return json(route, filtered || url.searchParams.has('after') ? { object: 'list', data: visible } : { object: 'list', data: visible, ...(visible.length ? { next_after: initialRows.at(-1)?.id } : {}) })
    }
    if (url.pathname.includes('/jobs/')) { details.push(url.pathname); return json(route, detail) }
    return json(route, { error: { code: 'unexpected', message: 'Unexpected request' } }, 500)
  })
  await page.goto('/usage')
  await page.getByLabel('管理令牌', { exact: true }).fill(token)
  await page.getByRole('button', { name: '登录', exact: true }).click()
  if ((page.viewportSize()?.width ?? 1440) <= 800) await page.getByRole('button', { name: '打开导航', exact: true }).click()
  await expect(page.getByRole('button', { name: '退出登录', exact: true })).toBeVisible()
  await page.getByRole('navigation', { name: '主导航' }).getByRole('link', { name: '使用日志', exact: true }).click()
  await expect(page.getByRole('heading', { name: '使用日志', exact: true })).toBeVisible()
  await expect(page.getByRole('button', { name: `查看请求 ${latest.id}`, exact: true })).toBeVisible()
  return { lists, details, hidden }
}

function detailDialog(page: Page) { return page.getByRole('dialog', { name: '请求详情', exact: true }) }
function detailNavigation(page: Page) { return page.getByRole('navigation', { name: '请求详情导航', exact: true, includeHidden: true }) }
function detailContent(page: Page, title: string) { return page.getByRole('region', { name: title + '内容', exact: true }) }
async function selectDetail(page: Page, label: string) {
  const target = detailNavigation(page).getByRole('button', { name: label, exact: true, includeHidden: true })
  await expect(target).toBeAttached()
  if (!await target.isVisible()) await detailDialog(page).getByRole('button', { name: '返回导航', exact: true }).click()
  await target.click()
  await expect(target).toHaveAttribute('aria-pressed', 'true')
}
async function openAttempt(page: Page, sequence: number) {
  const overview = detailContent(page, '概览')
  const item = overview.locator('details.m2-usage-attempt').filter({ hasText: `第 ${sequence} 次调用` })
  await expect(item).toBeAttached()
  if (!(await item.getAttribute('open'))) await item.locator('summary').click()
  return item
}
async function openDetail(page: Page, jobID = latest.id) {
  await page.getByRole('button', { name: '查看请求 ' + jobID, exact: true }).click()
  await expect(detailDialog(page)).toBeVisible()
  await detailDialog(page).evaluate(async element => { await Promise.all(element.getAnimations().map(animation => animation.finished.catch(() => {}))) })
  await expect(detailNavigation(page).getByRole('button', { name: '概览', exact: true })).toBeVisible()
}
async function expectSameFrame(page: Page, before: { x: number; y: number; width: number; height: number }) {
  const after = (await detailDialog(page).boundingBox())!
  for (const field of ['x', 'y', 'width', 'height'] as const) expect(Math.abs(before[field] - after[field])).toBeLessThanOrEqual(1)
}

test('使用日志对齐 HTTP 状态与 Token 数值，并明确展示交付方式徽章', async ({ page }) => {
  await prepare(page, 1, true)
  const row = page.locator('.m2-usage-row').first()
  await expect(row.locator('.m2-usage-result-cell')).toContainText('成功')
  await expect(row.locator('.m2-usage-http-codes span').nth(0)).toContainText('下游')
  await expect(row.locator('.m2-usage-http-codes span').nth(0).locator('b')).toHaveText('200')
  await expect(row.locator('.m2-usage-http-codes span').nth(2)).toContainText('上游')
  await expect(row.locator('.m2-usage-http-codes span').nth(2).locator('b')).toHaveText('200')
  await expect(row.locator('.m2-usage-token-grid dd')).toHaveText(['1,234', '56'])
  await expect(row.locator('.m2-usage-metrics-cell')).toHaveAttribute('title', /下游格式偏好：URL；对象存储保存/)
  await expect(row.locator('.m2-usage-delivery-badge')).toHaveText('对象存储 URL')
})

test('使用日志列表和请求详情统一显示协议名称', async ({ page }) => {
  await prepare(page)
  const protocols = [
    { protocol: 'FIREFLY_IMAGES', label: 'Adobe Firefly' },
    { protocol: 'IDEOGRAM_V4_IMAGES', label: 'Ideogram 4.0' },
    { protocol: 'MEDIA2API', label: 'M2A OpenAI Images' },
    { protocol: 'GROK_IMAGES', label: 'Grok Images' },
    { protocol: 'OPENAI', label: 'OpenAI Images' },
    { protocol: 'GEMINI', label: 'Gemini Images' },
    { protocol: 'CUSTOM', label: '自定义协议' },
  ]
  const rows = protocols.map((item, index) => ({
    ...latest,
    id: index === 0 ? latest.id : `job_01ARZ3NDEKTSV4RRFFQ69G5FC${index}`,
    client_protocol: item.protocol,
    provider_protocol: item.protocol === 'CUSTOM' ? 'CUSTOM' : 'GROK_IMAGES',
  }))
  await page.route(new RegExp(`/operator/v1/tenants/${tenantID}/jobs(?:/[^/?]+)?(?:\\?.*)?$`), route => {
    const pathname = new URL(route.request().url()).pathname
    if (pathname.endsWith('/jobs')) return json(route, { object: 'list', data: rows })
    const row = rows.find(item => pathname.endsWith('/' + item.id))
    if (!row) return json(route, { error: { code: 'not_found', message: 'Unknown test job' } }, 404)
    return json(route, {
      ...detail, job: row,
      attempts: [{ ...detail.attempts[0], protocol: row.provider_protocol }],
    })
  })
  await page.getByRole('button', { name: '刷新', exact: true }).click()
  for (const [index, item] of protocols.entries()) {
    const row = page.locator('.m2-usage-row').filter({ has: page.getByRole('button', { name: `查看请求 ${rows[index].id}`, exact: true }) })
    await expect(row.locator('.m2-usage-model-meta')).toContainText(item.label)
    await expect(row.locator('.m2-usage-model-meta')).not.toContainText(item.protocol)
  }

  await openDetail(page)
  await selectDetail(page, '概览')
  let overview = detailContent(page, '概览')
  await expect(overview.locator('.m2-usage-protocol-identity').nth(0)).toContainText(/Adobe\s*Firefly/)
  await expect(overview.locator('.m2-usage-protocol-identity').nth(1)).toContainText(/Grok\s*Images/)
  const attempt = await openAttempt(page, 1)
  await expect(attempt.locator('summary')).toContainText('Grok Images')
  await expect(attempt.locator('.m2-usage-call-identity')).toContainText('Grok Images')
  await expect(overview).not.toContainText(/FIREFLY_IMAGES|GROK_IMAGES/)
  await selectDetail(page, '上游请求')
  await expect(detailContent(page, '上游请求')).toContainText('Grok Images')
  await expect(detailContent(page, '上游请求')).not.toContainText('GROK_IMAGES')

  await detailDialog(page).getByRole('button', { name: '关闭', exact: true }).click()
  await openDetail(page, rows.at(-1)!.id)
  await selectDetail(page, '概览')
  overview = detailContent(page, '概览')
  await expect(overview.locator('.m2-usage-protocol-identity').nth(0)).toContainText('自定义协议')
  await expect(overview.locator('.m2-usage-protocol-identity').nth(1)).toContainText('自定义协议')
  await expect(overview).not.toContainText('CUSTOM')
})

test('使用日志搜索和筛选查询所有记录，详情按需读取', async ({ page }, testInfo) => {
  const requests = await prepare(page)
  expect(requests.details).toHaveLength(0)
  await page.getByLabel('搜索使用日志').fill(older.id)
  await expect(page.getByRole('button', { name: `查看请求 ${older.id}`, exact: true })).toBeVisible()
  expect(requests.lists.at(-1)?.searchParams.get('search')).toBe(older.id)
  await page.getByRole('button', { name: /^筛选(?: \(\d+\))?$/, exact: true }).click()
  await chooseOption(page, page.getByRole('combobox', { name: '模型筛选' }), 'image-edit')
  await chooseOption(page, page.getByRole('combobox', { name: '渠道筛选' }), '香蕉渠道')
  await chooseOption(page, page.getByRole('combobox', { name: '接入 Key筛选' }), 'm2a_test•••• · 9G5FAY')
  await page.getByLabel('开始时间', { exact: true }).fill('2026-09-01T00:00')
  await page.getByLabel('结束时间', { exact: true }).fill('2026-10-01T00:00')
  await page.getByRole('button', { name: '应用筛选', exact: true }).click()
  await expect.poll(() => requests.lists.at(-1)?.searchParams.get('channel_id')).toBe(channelID)
  expect(requests.lists.at(-1)?.searchParams.get('client_key_id')).toBe(keyID)
  expect(requests.lists.at(-1)?.searchParams.get('model')).toBe('image-edit')
  expect(requests.lists.at(-1)?.searchParams.get('from')).toContain('T')
  await page.getByRole('button', { name: '失败', exact: true }).click()
  await expect.poll(() => requests.lists.at(-1)?.searchParams.get('status')).toBe('FAILED')
  await page.screenshot({ path: `../output/playwright/usage-filters-${testInfo.project.name}.png`, fullPage: true })
  await page.getByRole('button', { name: `查看请求 ${older.id}`, exact: true }).click()
  await selectDetail(page, '下游请求')
  await expect(page.getByText('一只在窗边晒太阳的猫', { exact: true })).toBeVisible()
  expect(requests.details).toHaveLength(1)
  await selectDetail(page, '概览')
  await expect(detailNavigation(page).locator('[aria-label="协议转换完整流程"] li[data-node]')).toHaveCount(6)
  await expect(detailNavigation(page).locator('.m2-detail-navigation-item')).toHaveCount(1)
  const attempt = await openAttempt(page, 2)
  await expect(attempt).toContainText('测试上游暂时不可用')
  await expect(attempt.locator('.m2-usage-call-identity [data-provider="gemini"]')).toBeVisible()
  const attemptSummary = attempt.locator('summary')
  const attemptStatus = attemptSummary.locator('.m2-status')
  const [attemptSummaryBox, attemptStatusBox] = await Promise.all([attemptSummary.boundingBox(), attemptStatus.boundingBox()])
  expect(attemptSummaryBox).not.toBeNull()
  expect(attemptStatusBox).not.toBeNull()
  expect(Math.abs(attemptStatusBox!.y + attemptStatusBox!.height / 2 - attemptSummaryBox!.y - attemptSummaryBox!.height / 2)).toBeLessThan(1)
  await selectDetail(page, '上游请求')
  await expect(detailContent(page, '上游请求')).toContainText('最后一次渠道调用')
  await expect(detailContent(page, '上游请求')).not.toContainText('后续调用未包含')
  await expect(detailNavigation(page).getByRole('button', { name: '上游请求', exact: true, includeHidden: true }).locator('[data-provider="gemini"]')).toBeAttached()
  await selectDetail(page, '上游响应')
  await expect(detailContent(page, '上游响应')).toContainText('最后一次渠道调用')
  await selectDetail(page, '下游响应')
  await expect(page.getByRole('heading', { name: '下游响应', exact: true })).toBeVisible()
  await expect(page.getByText('暂无输出文件。', { exact: true })).toBeVisible()
  await selectDetail(page, '概览')
  await page.screenshot({ path: `../output/playwright/usage-detail-${testInfo.project.name}.png`, fullPage: true, animations: 'disabled' })
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1)).toBe(true)
})

test('使用日志显示实际保存的图片中间态并保留未记录的上游请求说明', async ({ page }) => {
  await prepare(page)
  const requestBody = JSON.stringify({ model: 'image-edit', prompt: '已保存的请求提示词', size: { width: 1024, height: 1024 }, count: 1 }, null, 2)
  const resultBody = JSON.stringify({ status: 'succeeded', artifacts: [{ artifact_id: 'art_01ARZ3NDEKTSV4RRFFQ69G5FB1', media_type: 'image/png' }] }, null, 2)
  await page.route(`**/operator/v1/tenants/${tenantID}/jobs/${latest.id}`, route => json(route, {
    ...detail, job: latest,
    image_request: { body: requestBody, truncated: false },
    image_result: { body: resultBody, truncated: true },
  }))
  await openDetail(page)
  await selectDetail(page, '请求中间态')
  await expect(detailContent(page, '请求中间态').getByLabel('ImageRequest', { exact: true })).toHaveText(requestBody)
  await expect(detailContent(page, '请求中间态')).toContainText('来自此任务实际保存的记录')
  await expect(detailContent(page, '请求中间态')).not.toContainText('已截断')
  await selectDetail(page, '响应中间态')
  await expect(detailContent(page, '响应中间态').getByLabel('ImageResult', { exact: true })).toHaveText(resultBody)
  await expect(detailContent(page, '响应中间态')).toContainText('内容较长，展示已截断。')
  await selectDetail(page, '上游请求')
  await expect(detailContent(page, '上游请求')).toContainText('上游请求体未记录')
  await expect(detailContent(page, '上游请求').locator('pre')).toHaveCount(0)
})

test('使用日志六步视图直接展示最新下游响应，刷新自动更新并保留输出文件', async ({ page }) => {
  await prepare(page)
  const responseBody = JSON.stringify({ created: 1798761600, data: [{ b64_json: '[IMAGE_DATA]' }] })
  const formattedResponseBody = '{\n  "created": 1798761600,\n  "data": [\n    {\n      "b64_json": "[IMAGE_DATA]"\n    }\n  ]\n}'
  const requestBody = '{\n  "model": "image-edit",\n  "prompt": "draw a blue bird",\n  "size": "1024x1024"\n}'
  const refreshedBody = JSON.stringify({ data: [{ url: 'https://cdn.example.test/latest-image.png' }] })
  const exchanges = [
    { request_id: 'req_01ARZ3NDEKTSV4RRFFQ69G5FA1', method: 'POST', path: '/v1/images/generations', request_content_type: 'application/json', request_headers: { 'content-type': 'application/json', authorization: '[redacted]' }, request_body: requestBody, request_body_state: 'complete', status: 202, content_type: 'application/json', headers: { 'content-type': 'application/json' }, body: '{"status":"pending"}', body_state: 'complete', created_at: timestamp },
    { request_id: 'req_01ARZ3NDEKTSV4RRFFQ69G5FA2', method: 'GET', path: `/v1/jobs/${latest.id}`, status: 200, content_type: 'application/json', headers: { 'content-type': 'application/json' }, body: responseBody, body_state: 'complete', created_at: latest.updated_at },
  ]
  let detailReads = 0
  await page.route(`**/operator/v1/tenants/${tenantID}/jobs/${latest.id}`, route => {
    detailReads++
    return json(route, {
      ...detail,
      job: { ...latest, artifact_count: 1 },
      exchanges,
      image_result: { body: JSON.stringify({ status: 'succeeded', artifacts: [{ artifact_id: 'art_01ARZ3NDEKTSV4RRFFQ69G5FB1' }] }), truncated: false },
      artifacts: [{ id: 'art_01ARZ3NDEKTSV4RRFFQ69G5FB1', content_status: 'AVAILABLE', retention_status: 'RETAINED', media_type: 'image/png', created_at: timestamp }],
    })
  })
  await openDetail(page)
  const navigation = detailNavigation(page)
  await expect(navigation.getByRole('region', { name: '协议转换完整流程', exact: true }).locator('li[data-node]')).toHaveCount(6)
  await expect(navigation.getByText(/下游 HTTP 往返/)).toHaveCount(0)
  await expect(navigation.getByRole('button', { name: /^HTTP /, includeHidden: true })).toHaveCount(0)
  await selectDetail(page, '下游请求')
  const requestContent = detailContent(page, '下游请求')
  await expect(requestContent.getByLabel('下游请求 JSON', { exact: true })).toHaveText(requestBody)
  await expect(requestContent.getByText('/v1/images/generations', { exact: true })).toBeVisible()
  await requestContent.getByText('请求头', { exact: true }).click()
  await expect(requestContent.getByLabel('请求 Headers', { exact: true })).toContainText('authorization: [redacted]')
  await selectDetail(page, '下游响应')
  const content = detailContent(page, '下游响应')
  await expect(content.getByLabel('下游响应 JSON', { exact: true })).toHaveText(formattedResponseBody)
  await expect(content).toContainText(`GET /v1/jobs/${latest.id}`)
  await expect(content).not.toContainText('pending')
  await expect(content.getByRole('heading', { name: '响应中间态', exact: true })).toBeVisible()
  await expect(content.getByLabel('ImageResult', { exact: true })).toContainText('succeeded')
  await expect(content).toContainText('输出文件')
  await expect(content).toContainText('HTTP 200')
  expect(detailReads).toBe(1)

  exchanges.push({ ...exchanges[1], request_id: 'req_01ARZ3NDEKTSV4RRFFQ69G5FA3', body: refreshedBody, created_at: '2026-09-01T00:00:03Z' })
  await detailDialog(page).getByRole('button', { name: '刷新记录', exact: true }).click()
  await expect(content.getByLabel('下游响应 JSON', { exact: true })).toHaveText(JSON.stringify(JSON.parse(refreshedBody), null, 2))
  await expect(content).not.toContainText('[IMAGE_DATA]')
  await expect(content).toContainText('输出文件')
  await expect(navigation.getByRole('button', { name: '下游响应', exact: true, includeHidden: true })).toHaveAttribute('aria-pressed', 'true')
  await expect(navigation.getByText(/下游 HTTP 往返/)).toHaveCount(0)
  await expect(navigation.getByRole('button', { name: /^HTTP /, includeHidden: true })).toHaveCount(0)
  expect(detailReads).toBe(2)
})

test('使用日志终态空记录可刷新补齐上游 JSON，重新打开会立即重取', async ({ page }) => {
  await prepare(page)
  let available = false
  let detailReads = 0
  const exchange = {
    request_id: 'req_01ARZ3NDEKTSV4RRFFQ69G5FA1',
    attempt_id: detail.attempts[0].id,
    operation: 'submit',
    method: 'POST',
    path: '/v1/images/generations',
    request_content_type: 'application/json',
    request_headers: { 'content-type': 'application/json' },
    request_body: '{"model":"gemini-image","prompt":"a red boat"}',
    request_body_state: 'complete',
    response_status: 200,
    response_content_type: 'application/json',
    response_headers: { 'content-type': 'application/json' },
    response_body: '{"data":[{"url":"https://cdn.example.test/image.png"}]}',
    response_body_state: 'complete',
    created_at: latest.updated_at,
  }
  await page.route('**/operator/v1/tenants/' + tenantID + '/jobs/' + latest.id, route => {
    detailReads++
    return json(route, { ...detail, job: latest, provider_exchanges: available ? [exchange] : [] })
  })
  await openDetail(page)
  await selectDetail(page, '上游请求')
  const requestContent = detailContent(page, '上游请求')
  await expect(requestContent).toContainText('上游请求体未记录')
  await expect(detailDialog(page).getByRole('button', { name: '刷新记录', exact: true })).toBeEnabled()
  expect(detailReads).toBe(1)
  available = true
  await detailDialog(page).getByRole('button', { name: '刷新记录', exact: true }).click()
  await expect(requestContent.getByLabel('上游请求 JSON', { exact: true })).toContainText('gemini-image')
  await expect(requestContent).toContainText('第 1 次调用')
  await selectDetail(page, '上游响应')
  const responseContent = detailContent(page, '上游响应')
  await expect(responseContent.getByLabel('上游响应 JSON', { exact: true })).toContainText('cdn.example.test')
  await expect(responseContent.getByRole('img')).toHaveCount(0)
  await expect(responseContent).toContainText('HTTP 200')
  expect(detailReads).toBe(2)
  await detailDialog(page).getByRole('button', { name: '关闭', exact: true }).click()
  await openDetail(page)
  await expect.poll(() => detailReads).toBe(3)
})

test('旧使用日志缺少中间态时明确显示未记录', async ({ page }) => {
  await prepare(page)
  await page.route(`**/operator/v1/tenants/${tenantID}/jobs/${latest.id}`, route => json(route, { ...detail, job: latest }))
  await openDetail(page)
  await selectDetail(page, '请求中间态')
  await expect(detailContent(page, '请求中间态').getByRole('heading', { name: '请求中间态未记录', exact: true })).toBeVisible()
  await expect(detailContent(page, '请求中间态').locator('pre')).toHaveCount(0)
  await selectDetail(page, '响应中间态')
  await expect(detailContent(page, '响应中间态').getByRole('heading', { name: '响应中间态未记录', exact: true })).toBeVisible()
  await expect(detailContent(page, '响应中间态').locator('pre')).toHaveCount(0)
})

test('失败调用仅按点击预览上游图片，保留未交付状态', async ({ page }) => {
  await prepare(page)
  const host = 'images.example.com', base = `https://${host}`, requests: string[] = []
  const exchange = {
    request_id: 'req_01ARZ3NDEKTSV4RRFFQ69G5FA1', attempt_id: detail.attempts[0].id, operation: 'submit',
    method: 'POST', path: '/v1/images/generations', request_content_type: 'application/json', request_headers: {},
    request_body: '{}', request_body_state: 'complete', response_status: 200, response_content_type: 'application/json',
    response_headers: {}, response_body_state: 'complete', created_at: timestamp,
  }
  const body = { data: [{ url: base + '/first.png' }, { url: 'https://127.0.0.1/private' }, { url: base + '/signed.png?[redacted]' }],
    callback: { url: base + '/callback' }, candidates: [{ content: { parts: [
      { fileData: { mimeType: 'image/png', fileUri: base + '/second.png' } },
      { fileData: { mimeType: 'application/pdf', fileUri: base + '/doc' } },
    ] } }] }
  await page.route(base + '/**', async route => {
    const headers = await route.request().allHeaders()
    expect(headers.authorization).toBeUndefined()
    expect(headers.referer).toBeUndefined()
    requests.push(new URL(route.request().url()).pathname)
    return route.request().url().endsWith('/first.png')
      ? route.fulfill({ status: 200, contentType: 'image/png', body: Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAIAAAABCAIAAAB7QOjdAAAADUlEQVR4nGP4zwAE/wEHAAH/4iOeWQAAAABJRU5ErkJggg==','base64') })
      : route.fulfill({ status: 404, body: '' })
  })
  await page.route('**/operator/v1/tenants/' + tenantID + '/jobs/' + latest.id, route => json(route, {
    ...detail, job: { ...latest, status: 'FAILED' }, provider_exchanges: [
      { ...exchange, response_body: JSON.stringify(body) },
      { ...exchange, request_id: 'req_01ARZ3NDEKTSV4RRFFQ69G5FA2', response_body: '{"data":[{"url":"[redacted]"}]}' },
    ],
  }))
  await openDetail(page)
  await selectDetail(page, '上游响应')
  const panel = detailContent(page, '上游响应')
  const section = panel.getByRole('region', { name: '上游返回，未交付' })
  await expect(section.getByRole('button')).toHaveCount(2)
  await expect(panel.getByText('这次上游响应没有可预览的公开图片链接。')).toBeVisible()
  expect(requests).toEqual([])
  await section.getByRole('button', { name: '预览上游图片 1' }).click()
  await expect(section.frameLocator('iframe').locator('img')).toHaveJSProperty('naturalWidth', 2)
  expect(await section.frameLocator('iframe').locator('html').evaluate(() => (window as Window & { credentialless?: boolean }).credentialless)).toBe(true)
  expect(requests).toEqual(['/first.png'])
  await section.getByRole('button', { name: '预览上游图片 2' }).click()
  await expect(section.getByText('图片不可访问，链接可能已过期。')).toBeVisible()
  await section.getByRole('button', { name: '重试上游图片 2' }).click()
  await expect.poll(() => requests).toEqual(['/first.png', '/second.png', '/second.png'])
  await expect(panel.getByRole('region', { name: '任务最终输出' })).toHaveCount(0)
})

test('使用日志在表格卡片内分页，刷新回到最新一页', async ({ page }) => {
  const requests = await prepare(page)
  const footer = page.locator('.m2-usage-directory .m2-resource-footer')
  await expect(page.getByText('第 1 页 · 1 条记录', { exact: true })).toBeVisible()
  const pageSize = footer.getByRole('combobox', { name: '每页显示条数', exact: true })
  await chooseOption(page, pageSize, '10')
  await expect.poll(() => requests.lists.at(-1)?.searchParams.get('limit')).toBe('10')
  const pageNumber = footer.getByRole('spinbutton', { name: '跳转到第几页', exact: true })
  await expect(pageNumber).not.toHaveAttribute('max')
  await page.getByRole('button', { name: '下一页', exact: true }).click()
  await expect(page.getByRole('button', { name: `查看请求 ${older.id}`, exact: true })).toBeVisible()
  expect(requests.lists.at(-1)?.searchParams.get('after')).toBe(latest.id)
  await expect(page.getByText('第 2 页 · 1 条记录', { exact: true })).toBeVisible()
  await expect(pageNumber).toHaveAttribute('max', '2')
  const afterFetch = requests.lists.length
  await page.getByRole('button', { name: '上一页', exact: true }).click()
  await expect(page.getByRole('button', { name: `查看请求 ${latest.id}`, exact: true })).toBeVisible()
  await expect(page.getByRole('button', { name: `查看请求 ${older.id}`, exact: true })).toHaveCount(0)
  await pageNumber.fill('2')
  await pageNumber.press('Enter')
  await expect(page.getByRole('button', { name: `查看请求 ${older.id}`, exact: true })).toBeVisible()
  expect(requests.lists).toHaveLength(afterFetch)
  await page.getByRole('button', { name: '上一页', exact: true }).click()
  const before = requests.lists.length
  await page.getByRole('button', { name: '刷新', exact: true }).click()
  await expect.poll(() => requests.lists.length).toBe(before + 1)
  expect(requests.lists.at(-1)?.searchParams.has('after')).toBe(false)
  await expect(page.getByText('第 1 页 · 1 条记录', { exact: true })).toBeVisible()
  await expect(page.getByRole('button', { name: `查看请求 ${older.id}`, exact: true })).toHaveCount(0)
})

test('使用日志跳页按游标读取并在真实末页停止', async ({ page }) => {
  const requests = await prepare(page)
  const pageNumber = page.getByRole('spinbutton', { name: '跳转到第几页', exact: true })
  await pageNumber.fill('99')
  await pageNumber.press('Enter')
  await expect(page.getByRole('button', { name: `查看请求 ${older.id}`, exact: true })).toBeVisible()
  await expect(pageNumber).toHaveValue('2')
  await expect(page.getByText('共 2 页，已到最后一页。', { exact: true })).toBeVisible()
  expect(requests.lists.filter(url => url.searchParams.has('after'))).toHaveLength(1)
  await expect(page.getByRole('button', { name: '下一页', exact: true })).toBeDisabled()
})

test('使用日志远距离跳页限制读取量且保留继续浏览入口', async ({ page }) => {
  await prepare(page)
  let reads = 0
  await page.route(`**/operator/v1/tenants/${tenantID}/jobs?**`, async route => {
    reads += 1
    const suffix = '0123456789ABCDEFGHJKMNPQRSTVWXYZ'[reads]
    const row = { ...older, id: `${older.id.slice(0, -1)}${suffix}` }
    return json(route, { object: 'list', data: [row], next_after: row.id })
  })
  const pageNumber = page.getByRole('spinbutton', { name: '跳转到第几页', exact: true })
  await pageNumber.fill('99999')
  await pageNumber.press('Enter')
  await expect(page.getByText('本次已读取 20 页，可继续跳转。', { exact: true })).toBeVisible()
  expect(reads).toBe(20)
  await expect(pageNumber).toHaveValue('21')
  await expect(pageNumber).not.toHaveAttribute('max')
  await expect(page.getByRole('button', { name: '下一页', exact: true })).toBeEnabled()
})

test('使用日志长列表在卡片内部滚动并固定表头', async ({ page }, testInfo) => {
  await prepare(page, 24)
  const tableScroll = page.locator('.m2-usage-table .m2-table-wrap')
  const before = await tableScroll.evaluate(element => ({
    clientHeight: element.clientHeight,
    scrollHeight: element.scrollHeight,
  }))
  expect(before.scrollHeight).toBeGreaterThan(before.clientHeight)
  if ((page.viewportSize()?.width ?? 1440) <= 800) {
    await expect(page.locator('.m2-usage-table thead')).toBeHidden()
    await expect(page.locator('.m2-usage-row')).toHaveCount(24)
    await page.screenshot({ path: `../output/playwright/usage-list-${testInfo.project.name}.png`, fullPage: true, animations: 'disabled' })
    return
  }
  const after = await tableScroll.evaluate(element => {
    element.scrollTop = element.scrollHeight
    const header = element.querySelector('thead th')!.getBoundingClientRect()
    return { headerTop: header.top, containerTop: element.getBoundingClientRect().top }
  })
  expect(Math.abs(after.headerTop - after.containerTop)).toBeLessThan(2)
  await page.screenshot({ path: `../output/playwright/usage-list-${testInfo.project.name}.png`, fullPage: true, animations: 'disabled' })
})

test('使用日志保留跨页选择并支持批量移除', async ({ page }) => {
  const requests = await prepare(page)
  await page.getByRole('checkbox', { name: `选择日志 ${latest.id}`, exact: true }).check()
  await page.getByRole('button', { name: '下一页', exact: true }).click()
  await expect(page.getByRole('checkbox', { name: `选择日志 ${older.id}`, exact: true })).toBeVisible()
  await page.getByRole('checkbox', { name: '选择本页记录', exact: true }).check()
  await expect(page.getByRole('region', { name: '批量操作' })).toContainText('已选择 2 项')
  await page.getByRole('region', { name: '批量操作' }).getByRole('button', { name: '移除日志', exact: true }).click()
  await expect(page.getByRole('alertdialog')).toContainText('不会删除任务、调用记录或媒体文件')
  await page.getByRole('alertdialog').getByRole('button', { name: '移除日志', exact: true }).click()
  await expect(page.getByRole('alertdialog')).toHaveCount(0)
  expect(requests.hidden?.size).toBe(2)
  expect(requests.lists.at(-1)?.searchParams.has('after')).toBe(false)
  await expect(page.getByText('没有匹配的请求')).toBeVisible()
})

test('输出图片可以鉴权预览、查看原图和下载', async ({ page }, testInfo) => {
  await prepare(page)
  const artifactID = 'art_01ARZ3NDEKTSV4RRFFQ69G5FB1'
  const contentPath = `/operator/v1/tenants/${tenantID}/jobs/${latest.id}/artifacts/${artifactID}/content`
  const image = Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVQIHWP4z8DwHwAFgAI/ScL/nwAAAABJRU5ErkJggg==', 'base64')
  let imageReads = 0
  await page.route(`**${contentPath}`, route => {
    expect(route.request().headers().authorization).toBe(`Bearer ${token}`)
    imageReads++
    return route.fulfill({ status: 200, contentType: 'image/png', body: image })
  })
  await page.route(`**/operator/v1/tenants/${tenantID}/jobs/${latest.id}`, route => json(route, {
    ...detail, job: { ...latest, artifact_count: 1 }, attempts: [], artifacts: [{ id: artifactID, content_status: 'AVAILABLE', retention_status: 'RETAINED', media_type: 'image/png', size_bytes: image.byteLength, width: 1, height: 1, created_at: timestamp }],
  }))
  await page.getByRole('button', { name: `查看请求 ${latest.id}`, exact: true }).click()
  await selectDetail(page, '下游响应')
  await detailDialog(page).locator('.m2-usage-artifact').scrollIntoViewIfNeeded()
  await expect(page.getByRole('img', { name: '输出图片 1' })).toBeVisible()
  expect(imageReads).toBe(1)
  await page.getByRole('button', { name: '查看输出图片 1 原图' }).click()
  await expect(page.getByRole('dialog', { name: '输出图片 1' })).toBeVisible()
  await page.getByRole('button', { name: '原始尺寸' }).click()
  await expect(page.locator('.m2-usage-image-canvas.is-zoomed')).toBeVisible()
  await page.screenshot({ path: `../output/playwright/usage-image-${testInfo.project.name}.png`, fullPage: true, animations: 'disabled' })
  const download = page.waitForEvent('download')
  await page.getByRole('dialog', { name: '输出图片 1' }).getByRole('button', { name: '下载原图' }).click()
  expect((await download).suggestedFilename()).toBe(`image-1-${artifactID}.png`)
  await page.getByRole('dialog', { name: '输出图片 1' }).getByRole('button', { name: '关闭' }).click()
  await expect(page.getByRole('dialog', { name: '输出图片 1' })).toHaveCount(0)
  await expect(page.getByRole('dialog', { name: '请求详情' })).toBeVisible()
  const drawerDownload = page.waitForEvent('download')
  await page.getByRole('dialog', { name: '请求详情' }).getByRole('button', { name: '下载', exact: true }).click()
  expect((await drawerDownload).suggestedFilename()).toBe(`image-1-${artifactID}.png`)
  expect(imageReads).toBe(1)
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1)).toBe(true)
})

test('直返上游链接在列表和详情可预览，链接失效可以重试', async ({ page }) => {
  await prepare(page)
  const output = { id: listArtifacts[0].id, content_status: 'EXTERNAL', retention_status: 'UNMANAGED', media_type: 'image/png', created_at: timestamp }
  const job = { ...latest, artifacts: [output], artifact_count: 1 }
  const image = Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAIAAAABCAIAAAB7QOjdAAAADUlEQVR4nGP4zwAE/wEHAAH/4iOeWQAAAABJRU5ErkJggg==', 'base64')
  const jobs = `/operator/v1/tenants/${tenantID}/jobs`
  let unavailable = false
  await page.route(`**${jobs}?*`, route => json(route, { object: 'list', data: [job] }))
  await page.route(`**${jobs}/${latest.id}`, route => json(route, { ...detail, job, artifacts: [output], attempts: [] }))
  await page.route(`**${jobs}/${latest.id}/artifacts/${output.id}/content`, route => {
    expect(route.request().headers().authorization).toBe(`Bearer ${token}`)
    return unavailable ? json(route, { error: { code: 'not_found', message: 'Unavailable' } }, 404)
      : route.fulfill({ status: 200, contentType: 'image/png', headers: { 'Content-Length': String(image.length) }, body: image })
  })
  await page.getByRole('button', { name: '刷新', exact: true }).click()
  const thumbnail = page.locator('.m2-usage-preview-thumb img')
  await page.locator('.m2-usage-preview-frame').scrollIntoViewIfNeeded()
  await expect(thumbnail).toHaveJSProperty('naturalWidth', 2)
  await openDetail(page)
  unavailable = true
  await selectDetail(page, '上游响应')
  const outputs = detailContent(page, '上游响应').getByRole('region', { name: '任务最终输出' })
  await outputs.scrollIntoViewIfNeeded()
  await expect(outputs).toContainText('上游图片暂时无法访问，链接可能已过期')
  await expect(outputs).toContainText('上游链接 · 平台未保存图片')
  unavailable = false
  await outputs.getByRole('button', { name: '重试', exact: true }).click()
  const preview = outputs.getByRole('img', { name: '输出图片 1', exact: true })
  await expect(preview).toHaveJSProperty('naturalWidth', 2)
  await expect(preview).toHaveAttribute('src', /^blob:/)
  await selectDetail(page, '下游响应')
  const delivered = detailContent(page, '下游响应').getByRole('img', { name: '输出图片 1', exact: true })
  await detailContent(page, '下游响应').getByText('上游链接 · 平台未保存图片').scrollIntoViewIfNeeded()
  await expect(delivered).toHaveJSProperty('naturalWidth', 2)
})

test('使用日志显示到期时间，已结束的任务不会继续轮询', async ({ page }, testInfo) => {
  await page.emulateMedia({ reducedMotion: 'reduce' })
  await page.clock.install({ time: new Date(timestamp) })
  await prepare(page)
  const artifactID = 'art_01ARZ3NDEKTSV4RRFFQ69G5FB1'
  let reads = 0
  await page.route('**/operator/v1/tenants/' + tenantID + '/jobs/' + latest.id, route => {
    reads++
    return json(route, {
      ...detail, job: { ...latest, artifact_count: 1 }, attempts: [], artifacts: [{
        id: artifactID, content_status: 'AVAILABLE', retention_status: 'RETAINED', media_type: 'image/png', created_at: timestamp,
        expires_at: '2099-11-15T00:00:00Z',
      }],
    })
  })
  await page.route('**/artifacts/' + artifactID + '/content', route => route.fulfill({
    status: 200, contentType: 'image/png',
    body: Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVQIHWP4z8DwHwAFgAI/ScL/nwAAAABJRU5ErkJggg==', 'base64'),
  }))
  await openDetail(page)
  await selectDetail(page, '下游响应')
  const pending = page.getByRole('button', { name: '结果保存详情：限时保存', exact: true })
  await expect(pending).toBeVisible()
  if (testInfo.project.name === 'mobile') await pending.tap()
  else await pending.hover()
  const tooltip = page.getByRole('tooltip')
  await expect(tooltip).toContainText('结果到期')
  const terminalReads = reads
  await page.clock.fastForward(30_000)
  expect(reads).toBe(terminalReads)
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1)).toBe(true)
})

test('过期、无法读取及不支持的输出显示明确状态', async ({ page }) => {
  await prepare(page)
  const artifactID = 'art_01ARZ3NDEKTSV4RRFFQ69G5FB1'
  let imageReads = 0
  await page.route(`**/operator/v1/tenants/${tenantID}/jobs/${latest.id}/artifacts/${artifactID}/content`, route => {
    imageReads++
    return json(route, { error: { code: 'not_found', message: 'Expired' } }, 404)
  })
  await page.route(`**/operator/v1/tenants/${tenantID}/jobs/${latest.id}`, route => json(route, {
    ...detail, job: { ...latest, artifact_count: 3 }, attempts: [], artifacts: [
      { id: artifactID, content_status: 'AVAILABLE', retention_status: 'RETAINED', media_type: 'image/png', created_at: timestamp },
      { id: 'art_01ARZ3NDEKTSV4RRFFQ69G5FB2', content_status: 'EXPIRED', retention_status: 'EXPIRED', media_type: 'image/png', created_at: timestamp },
      { id: 'art_01ARZ3NDEKTSV4RRFFQ69G5FB3', content_status: 'AVAILABLE', retention_status: 'RETAINED', media_type: 'application/pdf', created_at: timestamp },
    ],
  }))
  await page.getByRole('button', { name: `查看请求 ${latest.id}`, exact: true }).click()
  await selectDetail(page, '下游响应')
  await detailDialog(page).locator('.m2-usage-artifact').first().scrollIntoViewIfNeeded()
  await expect(page.getByText('文件已过期或不可用')).toHaveCount(2)
  await expect(page.getByText('暂不支持预览')).toBeVisible()
  await page.getByRole('button', { name: '重试' }).click()
  await expect.poll(() => imageReads).toBe(2)
  await expect(page.getByText('文件已过期或不可用')).toHaveCount(2)
})

test('详情工作台左右切换保持尺寸和每个内容滚动，手机可返回导航', async ({ page }, testInfo) => {
  await prepare(page)
  const longPrompt = '记录提示词与图片约束，便于持续核对当前请求。'.repeat(600)
  const attempts = Array.from({ length: 24 }, (_, index) => ({ ...detail.attempts[0], id: detail.attempts[0].id.slice(0, -2) + String(index + 1).padStart(2, '0'), sequence: index + 1 }))
  await page.route('**/operator/v1/tenants/' + tenantID + '/jobs/' + latest.id, route => json(route, { ...detail, job: latest, prompt: longPrompt, attempts }))
  await openDetail(page)
  const frame = (await detailDialog(page).boundingBox())!
  const navigation = detailNavigation(page)
  const firstControl = navigation.getByRole('button', { name: '下游请求', exact: true, includeHidden: true })
  const contentID = await firstControl.getAttribute('aria-controls')
  expect(contentID).toBeTruthy()
  await firstControl.focus()
  await page.keyboard.press('Enter')
  await expect(detailContent(page, '下游请求')).toBeVisible()
  await expect(detailContent(page, '下游请求')).toHaveAttribute('id', contentID!)
  const narrow = page.viewportSize()!.width < 800
  if (narrow) {
    await expect(detailContent(page, '下游请求')).toBeFocused()
    await expect(navigation).not.toBeVisible()
    await detailDialog(page).getByRole('button', { name: '返回导航', exact: true }).click()
    await expect(firstControl).toBeFocused()
    await expect(navigation).toBeVisible()
    await firstControl.click()
  } else {
    const navBox = (await navigation.boundingBox())!
    const contentBox = (await detailContent(page, '下游请求').boundingBox())!
    expect(navBox.x + navBox.width).toBeLessThanOrEqual(contentBox.x + 1)
    await expect(firstControl).toBeFocused()
  }
  const requestPanel = detailContent(page, '下游请求')
  expect(await requestPanel.evaluate(element => element.scrollHeight > element.clientHeight)).toBe(true)
  await requestPanel.evaluate(element => { element.scrollTop = 260 })
  await expect.poll(() => requestPanel.evaluate(element => element.scrollTop)).toBe(260)
  await selectDetail(page, '概览')
  await expect(detailNavigation(page).locator('[aria-label="协议转换完整流程"] li[data-node]')).toHaveCount(6)
  await expect(detailNavigation(page).getByRole('button', { name: '第 2 次调用', exact: true, includeHidden: true })).toHaveCount(0)
  const secondAttempt = await openAttempt(page, 2)
  await expect(secondAttempt).toContainText('测试上游暂时不可用')
  await expect(secondAttempt.locator('.m2-usage-call-identity [data-provider="gemini"]')).toBeVisible()
  await expectSameFrame(page, frame)
  await selectDetail(page, '下游请求')
  await expect.poll(() => requestPanel.evaluate(element => element.scrollTop)).toBe(260)
  await expectSameFrame(page, frame)
  await selectDetail(page, '概览')
  await expect(detailContent(page, '概览').locator('.m2-usage-attempt')).toHaveCount(24)
  const laterCall = await openAttempt(page, 18)
  await expect(laterCall).toContainText('第 18 次调用')
  await expect(laterCall).toContainText('测试上游暂时不可用')
  await detailDialog(page).screenshot({ path: testInfo.outputPath('usage-workspace-attempt.png'), animations: 'disabled' })
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1)).toBe(true)
})

test('执行中显示真实状态与耗时，后台暂停，轮询结束不打断当前选择', async ({ page }, testInfo) => {
  await page.emulateMedia({ reducedMotion: 'reduce' })
  await page.clock.install({ time: new Date('2026-09-01T00:00:12Z') })
  await prepare(page)
  let completed = false
  let reads = 0
  const activeJob = { ...latest, status: 'PROVIDER_PENDING', terminal_at: undefined, updated_at: '2026-09-01T00:00:10Z' }
  const attempt = { ...detail.attempts[0], status: 'PROVIDER_PENDING', error_code: undefined, error_message: undefined, submitted_at: '2026-09-01T00:00:04Z', terminal_at: undefined }
  await page.route('**/operator/v1/tenants/' + tenantID + '/jobs/' + latest.id, route => {
    reads++
    return json(route, { ...detail, job: completed ? { ...activeJob, status: 'SUCCEEDED', terminal_at: '2026-09-01T00:00:28Z', updated_at: '2026-09-01T00:00:28Z' } : activeJob, attempts: [{ ...attempt, ...(completed ? { status: 'SUCCEEDED', terminal_at: '2026-09-01T00:00:27Z' } : {}) }] })
  })
  await openDetail(page)
  await selectDetail(page, '概览')
  const timeline = page.getByRole('region', { name: '耗时分布', exact: true })
  await expect(detailContent(page, '概览').getByText('处理中', { exact: true })).toBeVisible()
  const taskDuration = timeline.locator('.m2-usage-timeline-row').first().locator('strong')
  await expect(taskDuration).toHaveText(/^\d+(?:\.\d+)? s$/)
  await expect(timeline.locator('[data-state="running"]')).not.toHaveCount(0)
  const frame = (await detailDialog(page).boundingBox())!
  const before = (await taskDuration.textContent())!
  await page.clock.fastForward(3_000)
  await expect(taskDuration).not.toHaveText(before)
  await detailDialog(page).screenshot({ path: testInfo.outputPath('usage-workspace-running.png'), animations: 'disabled' })
  await page.evaluate(() => {
    Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => 'hidden' })
    document.dispatchEvent(new Event('visibilitychange'))
  })
  const hiddenText = (await taskDuration.textContent())!
  const hiddenReads = reads
  await page.clock.fastForward(30_000)
  await expect(taskDuration).toHaveText(hiddenText)
  expect(reads).toBe(hiddenReads)
  await page.evaluate(() => {
    Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => 'visible' })
    document.dispatchEvent(new Event('visibilitychange'))
  })
  await expect(taskDuration).not.toHaveText(hiddenText)
  await selectDetail(page, '下游请求')
  completed = true
  await page.clock.fastForward(10_001)
  await expect.poll(() => reads).toBeGreaterThanOrEqual(2)
  await expect(detailContent(page, '下游请求')).toBeVisible()
  await expect(detailDialog(page).getByText('成功', { exact: true })).toBeVisible()
  await expectSameFrame(page, frame)
  await selectDetail(page, '概览')
  await expect(taskDuration).toHaveText('28.0 s')
  const terminalText = (await taskDuration.textContent())!
  const terminalReads = reads
  await page.clock.fastForward(30_000)
  await expect(taskDuration).toHaveText(terminalText)
  expect(reads).toBe(terminalReads)
  await expect(page.getByRole('region', { name: '耗时分布', exact: true }).locator('[data-state="running"]')).toHaveCount(0)
})

test('缺失和异常的调用时间不伪造耗时，失败原因和截断状态可见', async ({ page }, testInfo) => {
  await prepare(page)
  await page.route('**/operator/v1/tenants/' + tenantID + '/jobs/' + latest.id, route => json(route, {
    ...detail, job: { ...latest, status: 'FAILED', provider_protocol: 'OPENAI' }, error_code: 'provider_error', error_message: '渠道拒绝请求',
    attempts_truncated: true, artifacts_truncated: true,
    attempts: [detail.attempts[0], { ...detail.attempts[1], submitted_at: '2026-08-31T23:59:59Z', terminal_at: '2026-09-01T00:00:01Z' }],
  }))
  await openDetail(page)
  await selectDetail(page, '概览')
  const timeline = page.getByRole('region', { name: '耗时分布', exact: true })
  await expect(timeline).toContainText('未记录')
  await expect(timeline).toContainText('时间异常')
  await expect(timeline.locator('[data-state="missing"]')).toHaveCount(1)
  await expect(timeline.locator('[data-state="invalid"]')).toHaveCount(1)
  await expect(detailDialog(page)).toContainText('渠道拒绝请求')
  await expect(detailDialog(page)).not.toContainText('输入文件准备失败')
  const failedAttempt = await openAttempt(page, 2)
  await expect(failedAttempt).toContainText('测试上游暂时不可用')
  await expect(failedAttempt.locator('.m2-usage-call-identity [data-provider="gemini"]')).toBeVisible()
  await selectDetail(page, '上游请求')
  await expect(detailContent(page, '上游请求')).toContainText('已加载记录中最近一次渠道调用')
  await expect(detailContent(page, '上游请求')).toContainText('后续调用未包含')
  await expect(detailNavigation(page).getByRole('button', { name: '上游请求', exact: true, includeHidden: true }).locator('[data-provider="gemini"]')).toBeAttached()
  await selectDetail(page, '上游响应')
  await expect(detailContent(page, '上游响应')).toContainText('已加载记录中最近一次渠道调用')
  await selectDetail(page, '下游响应')
  await expect(detailContent(page, '下游响应')).toContainText('前 100')
  await detailDialog(page).screenshot({ path: testInfo.outputPath('usage-workspace-empty-output.png'), animations: 'disabled' })
})

test('详情后台刷新失败时保留已选内容，结束时间未记录时不补造时间条', async ({ page }) => {
  await page.emulateMedia({ reducedMotion: 'reduce' })
  await page.clock.install({ time: new Date('2026-09-01T00:00:12Z') })
  await prepare(page)
  let reads = 0
  let terminal = false
  await page.route('**/operator/v1/tenants/' + tenantID + '/jobs/' + latest.id, route => {
    reads++
    if (reads === 2) return json(route, { error: { code: 'temporarily_unavailable', message: '刷新暂时失败' } }, 503)
    return json(route, { ...detail, job: { ...latest, status: terminal ? 'FAILED' : 'RUNNING', terminal_at: undefined } })
  })
  await openDetail(page)
  await selectDetail(page, '下游请求')
  await page.clock.fastForward(10_001)
  await expect.poll(() => reads).toBe(2)
  await expect(detailContent(page, '下游请求')).toContainText('一只在窗边晒太阳的猫')
  await expect(detailDialog(page).getByRole('alert')).toContainText('更新详情失败，保留上次读取的内容。')
  const refreshAlert = detailDialog(page).getByRole('alert')
  const alertBox = (await refreshAlert.boundingBox())!
  const workspaceBox = (await detailDialog(page).getByRole('region', { name: '请求详情工作台', exact: true }).boundingBox())!
  expect(alertBox.y + alertBox.height).toBeLessThanOrEqual(workspaceBox.y + 1)
  expect(workspaceBox.width).toBeGreaterThan(alertBox.width - 2)
  terminal = true
  await page.clock.fastForward(10_001)
  await expect.poll(() => reads).toBe(3)
  await selectDetail(page, '概览')
  await expect(page.getByRole('region', { name: '耗时分布', exact: true })).toContainText('未记录')
  await expect(page.getByRole('region', { name: '耗时分布', exact: true }).locator('[data-state="running"]')).toHaveCount(0)
})

test('筛选弹窗保留列表位置，时间轴与调用详情使用唯一入口', async ({ page }) => {
  await prepare(page, 24)
  await page.route('**/operator/v1/tenants/' + tenantID + '/jobs/' + latest.id, route => json(route, { ...detail, job: latest }))
  const table = page.locator('.m2-usage-table .m2-table-wrap')
  const before = (await table.boundingBox())!
  await table.evaluate(element => { element.scrollTop = 320 })
  const scrollTop = await table.evaluate(element => element.scrollTop)
  await page.getByRole('button', { name: /^筛选(?: \(\d+\))?$/, exact: true }).click()
  const filters = page.getByRole('dialog', { name: '筛选使用日志', exact: true })
  await expect(filters).toBeVisible()
  await filters.getByRole('button', { name: '关闭', exact: true }).click()
  const after = (await table.boundingBox())!
  expect(Math.abs(before.y - after.y)).toBeLessThanOrEqual(1)
  expect(Math.abs(before.height - after.height)).toBeLessThanOrEqual(1)
  expect(await table.evaluate(element => element.scrollTop)).toBe(scrollTop)
  await table.evaluate(element => { element.scrollTop = 0 })
  await openDetail(page)
  await selectDetail(page, '概览')
  const timeline = page.getByRole('region', { name: '耗时分布', exact: true })
  await expect(timeline.getByRole('button')).toHaveCount(0)
  const attempt = await openAttempt(page, 2)
  await expect(attempt).toContainText('测试上游暂时不可用')
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1)).toBe(true)
})

test('使用日志列表按结果层级展示核心字段', async ({ page }) => {
  await prepare(page)
  const table = page.getByRole('table', { name: '使用日志列表', exact: true })
  await expect(table.locator('thead th')).toHaveCount(8)
  await expect(table.locator('thead')).toContainText('时间 / Job ID')
  await expect(table.locator('thead')).toContainText('模型 / 下游协议')
  await expect(table.locator('thead')).toContainText('渠道 / 上游模型')
  await expect(table.locator('thead')).toContainText('结果 / HTTP')
  await expect(table.locator('thead')).toContainText('耗时 / 结果')
  await expect(table.locator('thead')).not.toContainText('请求摘要')
  await expect(table.locator('tbody tr').first()).toContainText('OpenAI')
  await expect(table.locator('tbody tr').first()).toContainText('图片编辑')
  await expect(table.locator('tbody tr').first()).toContainText('香蕉渠道')
  await expect(table.locator('[data-label="时间 / Job ID"]').first()).toContainText('Job 9G5FB9')
  await expect(table.locator('tbody tr').first()).not.toContainText('m2a_test••••')
  const row = table.locator('tbody tr').first()
  const resultCell = row.locator('.m2-usage-result-cell')
  await expect(resultCell.locator('.m2-usage-result-status')).toContainText('成功')
  await expect(resultCell.locator('.m2-usage-http-codes span').nth(0)).toContainText('下游')
  await expect(resultCell.locator('.m2-usage-http-codes span').nth(0).locator('b')).toHaveText('200')
  await expect(resultCell.locator('.m2-usage-http-codes span').nth(2)).toContainText('上游')
  await expect(resultCell.locator('.m2-usage-http-codes span').nth(2).locator('b')).toHaveText('200')
  await expect(table.locator('tbody tr').first()).toContainText('输出 0 / 1')
  if ((page.viewportSize()?.width ?? 1440) <= 800) {
    await expect(row.locator('[data-label="结果 / HTTP"]')).toBeVisible()
    await expect(row.locator('[data-label="耗时 / 结果"]')).toBeVisible()
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= document.documentElement.clientWidth + 1)).toBe(true)
  }
})

test('使用日志中等宽度保持核心列清晰且不横向溢出', async ({ page }, testInfo) => {
  test.skip(testInfo.project.name !== 'desktop')
  await page.setViewportSize({ width: 1120, height: 900 })
  await prepare(page)
  const layout = await page.locator('.m2-usage-table .m2-table-wrap').evaluate(element => {
    const row = element.querySelector('.m2-usage-row')!
    const cells = [...row.querySelectorAll(':scope > td')].filter(cell => getComputedStyle(cell).display !== 'none').map(cell => {
      const rect = cell.getBoundingClientRect()
      return { left: rect.left, right: rect.right }
    })
    return { clientWidth: element.clientWidth, scrollWidth: element.scrollWidth, cells }
  })
  expect(layout.scrollWidth - layout.clientWidth).toBeLessThanOrEqual(1)
  for (let index = 1; index < layout.cells.length - 1; index++) {
    expect(layout.cells[index].right).toBeLessThanOrEqual(layout.cells[index + 1].left + 1)
  }
})

test('使用日志列表统一读取图片元数据并显示独立预览列', async ({ page }) => {
  const requests = await prepare(page, 1, true)
  await expect.poll(() => requests.lists.at(-1)?.searchParams.get('include_artifacts')).toBe('true')
  const table = page.getByRole('table', { name: '使用日志列表', exact: true })
  await expect(table.locator('thead')).toContainText('图片')
  await expect(table.locator('.m2-usage-preview-strip')).toHaveAttribute('aria-label', '4 个图片结果')
  await expect(table.locator('.m2-usage-preview-frame')).toHaveCount(1)
  await expect(table.locator('.m2-usage-preview-more')).toHaveText('+3')
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= document.documentElement.clientWidth + 1)).toBe(true)
})


test('日志长名称省略后可用鼠标或触屏查看完整内容', async ({ page }, testInfo) => {
  await prepare(page)
  const model = 'image-model-with-a-very-long-public-name-'.repeat(5)
  await page.route(url => url.pathname === `/operator/v1/tenants/${tenantID}/jobs`, route => json(route, { object: 'list', data: [{ ...latest, public_model_id: model }] }))
  await page.getByRole('button', { name: '刷新', exact: true }).click()
  const name = page.locator('.m2-usage-model strong')
  await expect(name).toHaveText(model)
  await expect.poll(() => name.evaluate(element => element.scrollWidth > element.clientWidth)).toBe(true)
  await name.scrollIntoViewIfNeeded()
  if (testInfo.project.name === 'mobile') await name.tap()
  else await name.hover()
  await expect(page.getByRole('tooltip')).toHaveText(model)
})

test('大量日志行共用一个尺寸观察器', async ({ page }) => {
  await page.addInitScript(() => {
    const NativeResizeObserver = window.ResizeObserver
    let count = 0
    Object.defineProperty(window, '__usageResizeObserverCount', { get: () => count })
    window.ResizeObserver = class extends NativeResizeObserver {
      constructor(callback: ResizeObserverCallback) {
        count += 1
        super(callback)
      }
    }
  })
  await prepare(page, 50)
  await expect(page.locator('.m2-usage-row')).toHaveCount(50)
  expect(await page.evaluate(() => (window as unknown as { __usageResizeObserverCount: number }).__usageResizeObserverCount)).toBe(1)
})


test('日志与协议预览共用六步导航，未记录的报文和中间态不伪造', async ({ page }, testInfo) => {
  await prepare(page)
  await page.route('**/operator/v1/tenants/' + tenantID + '/jobs/' + latest.id, route => json(route, { ...detail, job: latest }))
  await openDetail(page)
  const flow = detailNavigation(page).getByRole('region', { name: '协议转换完整流程', exact: true, includeHidden: true })
  await expect(flow.locator('li[data-node]')).toHaveCount(6)
  await selectDetail(page, '下游请求')
  await expect(detailContent(page, '下游请求')).toContainText('一只在窗边晒太阳的猫')
  await expect(detailContent(page, '下游请求')).toContainText('原始 JSON 请求正文未完整采集')
  await expect(detailContent(page, '下游请求')).toContainText('旧记录无法补录')
  for (const label of ['请求中间态', '响应中间态']) {
    await selectDetail(page, label)
    await expect(detailContent(page, label).getByRole('heading', { name: label + '未记录', exact: true })).toBeVisible()
    await expect(detailContent(page, label).locator('pre')).toHaveCount(0)
  }
  await selectDetail(page, '上游请求')
  await expect(detailContent(page, '上游请求')).toContainText('gemini-image')
  await expect(detailContent(page, '上游请求')).toContainText('上游请求体未记录')
  await selectDetail(page, '上游响应')
  await expect(detailContent(page, '上游响应')).toContainText('测试上游暂时不可用')
  await expect(detailContent(page, '上游响应')).toContainText('上游响应体未记录')
  await selectDetail(page, '下游响应')
  await expect(detailContent(page, '下游响应')).toContainText('此历史记录没有保存下游 HTTP 响应正文')
  await detailDialog(page).screenshot({ path: testInfo.outputPath('usage-protocol-flow.png'), animations: 'disabled' })
})
