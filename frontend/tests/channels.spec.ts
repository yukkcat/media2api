import { statisticsBuckets } from './channel-statistics-fixture'
import { expect, test, type Locator, type Page, type Route } from '@playwright/test'
import { parseOperatorJSON } from '../src/shared/api/transport'

// Controlled Operator responses: these tests never contact a deployed service.
const operatorToken = 'browser-test-only-operator-token-000000000000'
const upstreamSecret = 'browser-test-only-upstream-secret-DO-NOT-PERSIST'
const tenantID = 'ten_01ARZ3NDEKTSV4RRFFQ69G5FAV'
const otherTenantID = 'ten_01ARZ3NDEKTSV4RRFFQ69G5FAW'
const channelID = 'chn_01ARZ3NDEKTSV4RRFFQ69G5FAX'
const secondChannelID = 'chn_01ARZ3NDEKTSV4RRFFQ69G5FAY'
const createdChannelID = 'chn_01ARZ3NDEKTSV4RRFFQ69G5FAZ'
const credentialID = 'cred_01ARZ3NDEKTSV4RRFFQ69G5FB0'
const exactVersion = '9007199254740993'
const now = '2026-09-11T00:00:00Z'
const tenant = { id: tenantID, name: '浏览器验收', status: 'ACTIVE', created_at: now, updated_at: now }

type Channel = ReturnType<typeof channel>
type Credential = ReturnType<typeof credential>
type RecordedRequest = { method: string; path: string; url: string; body: string }

function channel(id = channelID, name = '已配置 OpenAI 渠道', owner = tenantID) {
  return { id, tenant_id: owner, name, protocol: 'OPENAI', status: 'ACTIVE', config_version: exactVersion,
    base_url: 'https://upstream.example/v1', model_count: 0, priority: 0, weight: 1, max_remote_operations: 0, created_at: now, updated_at: now }
}
function credential() {
  return { id: credentialID, tenant_id: tenantID, channel_id: createdChannelID, name: '验收主账号',
    status: 'ACTIVE', config_version: exactVersion, secret_configured: true, key_version: 'v1', priority: 0,
    weight: 1, max_remote_operations: 0, created_at: now, updated_at: now }
}
function plugin(protocol: 'OPENAI' | 'GEMINI') {
  return { manifest: { key: { kind: 'provider', id: protocol.toLowerCase(), version: 'images/v1' },
    api_version: 'v1', schema_version: 'v1', name: `${protocol === 'OPENAI' ? 'OpenAI' : 'Gemini'} 图片上游`, capabilities: ['image.generate'], lifecycle: 'published' },
  origin: 'builtin', routes: [], provider_binding: { protocol, adapter_revision: `${protocol.toLowerCase()}/images/v1` } }
}
async function json(route: Route, body: unknown, status = 200) {
  // JSON int64 wire values remain numbers; fixture strings avoid Number rounding.
  const encoded = JSON.stringify(body).replace(/"config_version":"([0-9]+)"/g, '"config_version":$1')
  await route.fulfill({ status, contentType: 'application/json', body: encoded })
}
async function failure(route: Route, status: number, code: string, message: string) {
  await json(route, { error: { code, message, request_id: 'browser-test-request' } }, status)
}

type MockOptions = {
  channels?: Channel[]
  credentials?: Credential[]
  tenants?: typeof tenant[]
  runtime?: { in_flight?: number; status?: number; malformed?: boolean; delayMs?: number; failureAfter?: number }
  handle?: (route: Route, url: URL, request: RecordedRequest) => Promise<boolean | void>
}
async function operatorMock(page: Page, options: MockOptions = {}) {
  const requests: RecordedRequest[] = []
  const channels = options.channels ?? [channel()]
  const credentials: Credential[] = [...(options.credentials ?? [])]
  let runtimeCalls = 0
  let runtimeUnavailable = false
  await page.route('**/operator/v1/**', async route => {
    const url = new URL(route.request().url())
    const request = { method: route.request().method(), path: url.pathname, url: url.href, body: route.request().postData() ?? '' }
    requests.push(request)
    expect(route.request().headers().authorization).toBe(`Bearer ${operatorToken}`)
    if (options.handle && await options.handle(route, url, request)) return
    if (request.method === 'GET' && request.path === '/operator/v1/system/update-status') return json(route, { current_version: '1.0.0', latest_version: '1.0.0', update_available: false, release_url: '', release_notes: '', published_at: null, status: 'CURRENT' })
    if (request.path === '/operator/v1/tenants') return json(route, { object: 'list', data: options.tenants ?? [tenant] })
    if (request.path === '/operator/v1/plugins') {
      expect(url.searchParams.get('kind')).toBe('provider')
      expect(url.searchParams.get('limit')).toBe('100')
      return json(route, { data: [plugin('OPENAI'), plugin('GEMINI')], scope: 'operator_process', snapshot_id: 'providers-v1' })
    }
    if (request.path === `/operator/v1/tenants/${tenantID}/channels`) {
      if (request.method === 'GET') {
        expect(url.searchParams.get('limit')).toBe('20')
        return json(route, { object: 'list', data: channels, total_count: channels.length })
      }
      if (request.method === 'POST') {
        const { initial_credential: initial, ...config } = JSON.parse(request.body)
        const created = { ...channel(createdChannelID), ...config }
        if (initial) credentials.push({ ...credential(), name: initial.name })
        channels.push(created)
        return json(route, created, 201)
      }
    }
    if (request.method === 'GET' && request.path.endsWith(`/channels/${createdChannelID}/models`)) return json(route, { object: 'list', data: [] })
    if (request.method === 'GET' && request.path.endsWith('/channels/statistics')) {
      const from = url.searchParams.get('from')!, to = url.searchParams.get('to')!
      return json(route, { from, to, data: (url.searchParams.get('channel_ids') || '').split(',').map(id => ({ channel_id: id, succeeded: 0, failed: 0, buckets: statisticsBuckets(from, 0, 0, to) })) })
    }
    if (request.method === 'GET' && request.path.endsWith('/channels/runtime')) {
      runtimeCalls += 1
      const runtimeIDs = (url.searchParams.get('channel_ids') ?? '').split(',')
      expect(runtimeIDs.length).toBeGreaterThan(0)
      expect(runtimeIDs.length).toBeLessThanOrEqual(100)
      expect(new Set(runtimeIDs).size).toBe(runtimeIDs.length)
      const runtimeChannels = runtimeIDs.map(id => channels.find(value => value.id === id))
      if (runtimeChannels.some(value => !value)) return failure(route, 404, 'not_found', 'Resource not found')
      if (options.runtime?.delayMs) await new Promise(resolve => setTimeout(resolve, options.runtime!.delayMs))
      if (runtimeUnavailable || (options.runtime?.failureAfter !== undefined && runtimeCalls > options.runtime.failureAfter)) {
        return failure(route, options.runtime?.status ?? 503, 'operator_unavailable', '调度快照暂不可用')
      }
      if (options.runtime?.status && options.runtime.status >= 400) {
        return failure(route, options.runtime.status, 'operator_unavailable', '调度快照暂不可用')
      }
      const inFlight = options.runtime?.in_flight ?? 0
      return json(route, { data: runtimeChannels.map(channel => ({ channel_id: channel!.id, in_flight: inFlight, limit: channel!.max_remote_operations, available: Math.max(0, channel!.max_remote_operations - inFlight), captured_at: options.runtime?.malformed ? 'not-a-date' : now })) })
    }
    if (request.path === `/operator/v1/tenants/${otherTenantID}/channels` && request.method === 'GET') {
      return json(route, { object: 'list', data: [channel(secondChannelID, '第二范围渠道', otherTenantID)] })
    }
    if (/\/channels\/[^/]+\/credentials$/.test(request.path)) {
      if (request.method === 'GET') return credentials.length ? json(route, credentials[0]) : failure(route, 404, 'not_found', 'No Key')
    }
    if (request.method === 'PATCH' && request.path.endsWith('/status')) {
      const target = request.path.includes('/credentials/') ? credentials[0] : channels.find(value => request.path.includes(value.id))
      if (!target) return failure(route, 404, 'not_found', 'Resource not found')
      target.status = JSON.parse(request.body).status
      target.config_version = String(BigInt(target.config_version) + 1n)
      return json(route, target)
    }
    if (request.method === 'POST' && request.path.endsWith('/delete')) {
      const index = channels.findIndex(value => request.path.includes(value.id))
      if (index < 0) return failure(route, 404, 'not_found', 'Channel not found')
      const body = parseOperatorJSON(request.body) as { expected_version: string }
      expect(String(body.expected_version)).toBe(channels[index].config_version)
      channels.splice(index, 1)
      return json(route, { deleted: true })
    }
    return failure(route, 500, 'unexpected_browser_request', 'Unexpected Operator request in browser test')
  })
  return { requests, channels, credentials, failRuntime: () => { runtimeUnavailable = true } }
}
async function connect(page: Page, opensEditor = false) {
  await expect(page.getByRole('form', { name: '登录', exact: true })).toBeVisible()
  await page.getByLabel('管理令牌', { exact: true }).filter({ visible: true }).fill(operatorToken)
  await page.getByRole('button', { name: '登录', exact: true }).click()
  if (!opensEditor && (page.viewportSize()?.width ?? 1440) <= 800) {
    await page.getByRole('button', { name: '打开导航', exact: true }).click()
    await expect(page.getByRole('navigation', { name: '主导航', exact: true })).toBeVisible()
    await page.locator('#m2-sidebar').getByRole('button', { name: '关闭导航', exact: true }).click()
  } else if (!opensEditor) {
    await expect(page.getByRole('navigation', { name: '主导航', exact: true })).toBeVisible()
  }
  await expect(page.getByRole('form', { name: '登录', exact: true })).toHaveCount(0)
}
async function openChannels(page: Page) {
  await page.goto('/channels')
  await connect(page)
}

test('200 个渠道分页、跳转与每页数量可操作，底栏紧凑且仅查询和选择当前页', async ({ page }, testInfo) => {
  const channelSuffixes = '0123456789ABCDEFGHJKMNPQRSTVWXYZ'
  const records = Array.from({ length: 200 }, (_, index) => channel(
    `${channelID.slice(0, -2)}${channelSuffixes[Math.floor(index / channelSuffixes.length)]}${channelSuffixes[index % channelSuffixes.length]}`,
    `测试渠道 ${String(index + 1).padStart(3, '0')}`,
  ))
  const mock = await operatorMock(page, {
    channels: records,
    handle: async (route, url, request) => {
      if (request.method !== 'GET' || !request.path.endsWith(`/tenants/${tenantID}/channels`)) return
      const limit = Number(url.searchParams.get('limit'))
      const offset = Number(url.searchParams.get('after')?.replace('channel-offset-', '') ?? 0)
      expect([10, 20, 50, 100]).toContain(limit)
      expect(Number.isSafeInteger(offset)).toBe(true)
      await json(route, { object: 'list', data: records.slice(offset, offset + limit), total_count: records.length, ...(offset + limit < records.length ? { next_after: `channel-offset-${offset + limit}` } : {}) })
      return true
    },
  })
  await openChannels(page)

  const tableCard = page.locator('.m2-channel-resource-table')
  const scrollport = tableCard.locator('.m2-table-wrap')
  const directory = page.locator('.m2-channel-directory')
  const footer = page.locator('.m2-channel-directory .m2-channel-resource-footer')
  const pageNumber = footer.getByRole('spinbutton', { name: '跳转到第几页', exact: true })
  const pageSize = footer.getByRole('combobox', { name: '每页显示条数', exact: true })
  const telemetryRequests = (kind: 'runtime' | 'statistics') => mock.requests.filter(request => request.path.endsWith(`/channels/${kind}`))
  const expectPageTelemetry = async (start: number, size: number) => {
    const expected = records.slice(start, start + size).map(record => record.id).sort()
    for (const kind of ['runtime', 'statistics'] as const) {
      await expect.poll(() => {
        const request = telemetryRequests(kind).at(-1)
        return request ? new URL(request.url).searchParams.get('channel_ids')?.split(',').sort() : []
      }).toEqual(expected)
    }
  }
  const expectCompactFooter = async () => {
    const bounds = await footer.evaluate(element => {
      const footerBounds = element.getBoundingClientRect()
      const main = element.closest<HTMLElement>('.m2-main')!
      const mainBounds = main.getBoundingClientRect()
      const mainStyle = getComputedStyle(main)
      const controls = [...element.querySelectorAll('button, input')].map(control => control.getBoundingClientRect())
      const summary = element.querySelector<HTMLElement>('.m2-resource-directory-footer-summary')?.getBoundingClientRect()
      const pagination = element.querySelector<HTMLElement>('.m2-resource-pagination-controls')?.getBoundingClientRect()
      return {
        height: footerBounds.height,
        contained: controls.every(control => control.left >= footerBounds.left && control.right <= footerBounds.right + 1),
        summaryOnControlsRow: Boolean(summary && pagination && Math.abs((summary.top + summary.height / 2) - (pagination.top + pagination.height / 2)) <= 2),
        spansShell: Math.abs(footerBounds.left - (mainBounds.left + Number.parseFloat(mainStyle.borderLeftWidth))) <= 1
          && Math.abs(footerBounds.right - (mainBounds.right - Number.parseFloat(mainStyle.borderRightWidth))) <= 1,
        shellBottomGap: mainBounds.bottom - footerBounds.bottom,
      }
    })
    expect(bounds.height).toBeGreaterThanOrEqual(56)
    expect(bounds.height).toBeLessThanOrEqual(57)
    expect(bounds.contained).toBe(true)
    expect(bounds.summaryOnControlsRow).toBe(true)
    expect(bounds.spansShell).toBe(true)
    expect(Math.abs(bounds.shellBottomGap)).toBeLessThanOrEqual(1)
    await noOverflow(page)
  }
  await expect(tableCard.locator('tbody tr')).toHaveCount(20)
  await expect(page.locator('.m2-channels-page > .m2-channel-list-workspace')).toHaveCount(1)
  await expect(page.locator('.m2-channel-list-workspace > .m2-page-header')).toHaveCount(1)
  await expect(directory.locator(':scope > .m2-channel-filter-row')).toHaveCount(1)
  await expect(directory.locator(':scope > .m2-channel-results')).toHaveCount(1)
  await expect(directory.locator(':scope > .m2-resource-directory-footer')).toHaveCount(1)
  await expect(tableCard.locator('.m2-resource-table-footer')).toHaveCount(0)
  await expect(scrollport.locator('.m2-channel-resource-footer')).toHaveCount(0)
  await expect(tableCard).toHaveCSS('border-width', '1px')
  await expect.poll(() => tableCard.evaluate(element => getComputedStyle(element).borderTopLeftRadius)).not.toBe('0px')
  await expect.poll(() => tableCard.evaluate(element => getComputedStyle(element).backgroundColor)).not.toBe('rgba(0, 0, 0, 0)')
  await expect.poll(() => tableCard.evaluate(element => getComputedStyle(element).boxShadow)).not.toBe('none')
  await expect(pageNumber).toHaveValue('1')
  await expect(footer.getByText('/ 10', { exact: true })).toBeVisible()
  await expect(footer.getByRole('button', { name: '上一页' })).toBeDisabled()
  await expect(footer.getByRole('button', { name: '下一页' })).toBeEnabled()
  await expectPageTelemetry(0, 20)
  await expectCompactFooter()

  if (testInfo.project.name === 'desktop') {
    await expect(page.locator('.m2-main')).toHaveCSS('overflow', 'hidden')
    await expect(scrollport).toHaveCSS('overflow', 'auto')
    await expect(tableCard.locator('thead th').first()).toHaveCSS('position', 'sticky')
    const before = await scrollport.evaluate(element => ({ client: element.clientHeight, content: element.scrollHeight }))
    expect(before.content).toBeGreaterThan(before.client)
    expect(await scrollport.evaluate(element => element.scrollWidth <= element.clientWidth + 1)).toBe(true)

    await scrollport.evaluate(element => { element.scrollTop = 160 })
    const headerOffset = await tableCard.evaluate(element => {
      const wrap = element.querySelector('.m2-table-wrap')!.getBoundingClientRect()
      const head = element.querySelector('thead th')!.getBoundingClientRect()
      const footer = document.querySelector('.m2-channel-directory .m2-channel-resource-footer')!.getBoundingClientRect()
      const card = element.getBoundingClientRect()
      const toolbar = document.querySelector('.m2-channel-filter-row')!.getBoundingClientRect()
      return {
        headerTop: head.top - wrap.top,
        footerAfterResults: footer.top >= card.bottom - 1,
        topContentGap: card.top - toolbar.bottom,
        bottomContentGap: footer.top - card.bottom,
      }
    })
    expect(Math.abs(headerOffset.headerTop)).toBeLessThanOrEqual(1)
    expect(headerOffset.footerAfterResults).toBe(true)
    expect(Math.abs(headerOffset.topContentGap - 12)).toBeLessThanOrEqual(1)
    expect(Math.abs(headerOffset.bottomContentGap - 12)).toBeLessThanOrEqual(1)
    await expect(footer).toHaveCSS('border-top-width', '1px')
    expect(await page.evaluate(() => document.scrollingElement!.scrollHeight <= document.scrollingElement!.clientHeight + 1)).toBe(true)
  } else {
    await expect(page.locator('.m2-main')).toHaveCSS('overflow', 'hidden')
    await expect(page.locator('.m2-channel-results')).toHaveCSS('overflow', 'hidden')
    await expect(scrollport).toHaveCSS('overflow', 'auto')
    const mobileScroll = await scrollport.evaluate(element => ({ client: element.clientHeight, content: element.scrollHeight }))
    expect(mobileScroll.content).toBeGreaterThan(mobileScroll.client)
  }

  await footer.getByRole('button', { name: '下一页' }).click()
  await expect(pageNumber).toHaveValue('2')
  await expect(footer.getByText('/ 10', { exact: true })).toBeVisible()
  await expect(tableCard.locator('tbody tr')).toHaveCount(20)
  await expect(tableCard.locator('tbody')).toContainText('测试渠道 021')
  await expect(footer.getByRole('button', { name: '上一页' })).toBeEnabled()
  await expectPageTelemetry(20, 20)
  await tableCard.getByRole('checkbox', { name: '全选当前显示渠道', exact: true }).check()
  const batch = page.getByRole('region', { name: '批量操作' })
  await expect(batch).toContainText('已选择 20 项')
  await expect(tableCard.locator('tbody input[type="checkbox"]:checked')).toHaveCount(20)
  await footer.getByRole('button', { name: '上一页' }).click()
  await expect(pageNumber).toHaveValue('1')
  await expect(tableCard.locator('tbody')).toContainText('测试渠道 001')
  await expect(tableCard.locator('tbody input[type="checkbox"]:checked')).toHaveCount(0)
  await expect(batch).toContainText('已选择 20 项')
  await batch.getByRole('button', { name: '清除选择', exact: true }).click()
  await expect(batch).toHaveCount(0)

  await pageNumber.fill('10')
  await pageNumber.press('Enter')
  await expect(pageNumber).toHaveValue('10')
  await expect(footer.getByText('/ 10', { exact: true })).toBeVisible()
  await expect(tableCard.locator('tbody')).toContainText('测试渠道 181')
  await expect(tableCard.locator('tbody')).toContainText('测试渠道 200')
  await expect(tableCard.locator('tbody tr')).toHaveCount(20)
  await expect(footer.getByRole('button', { name: '下一页' })).toBeDisabled()
  await expectPageTelemetry(180, 20)
  for (const kind of ['runtime', 'statistics'] as const) {
    expect(telemetryRequests(kind).every(request => (new URL(request.url).searchParams.get('channel_ids')?.split(',').length ?? 0) <= 20)).toBe(true)
  }
  await expectCompactFooter()

  await pageSize.click()
  await page.getByRole('option', { name: '50', exact: true }).click()
  await expect(pageSize).toContainText('50')
  await expect(pageNumber).toHaveValue('1')
  await expect(tableCard.locator('tbody tr')).toHaveCount(50)
  await expect(tableCard.locator('tbody')).toContainText('测试渠道 001')
  await expect(tableCard.locator('tbody')).toContainText('测试渠道 050')
  await expect(footer.getByRole('button', { name: '上一页' })).toBeDisabled()
  await expect(footer.getByRole('button', { name: '下一页' })).toBeEnabled()
  await expectPageTelemetry(0, 50)
  await expectCompactFooter()
  await footer.screenshot({ path: testInfo.outputPath('channel-pagination-200.png') })
})

test('游标分页在总数未知时不伪造分母，读到末页后显示真实页数', async ({ page }) => {
  const records = Array.from({ length: 60 }, (_, index) => channel(
    `${channelID.slice(0, -2)}${String(index + 1).padStart(2, '0')}`,
    `游标渠道 ${String(index + 1).padStart(2, '0')}`,
  ))
  await operatorMock(page, {
    channels: records,
    handle: async (route, url, request) => {
      if (request.method !== 'GET' || !request.path.endsWith(`/tenants/${tenantID}/channels`)) return
      const limit = Number(url.searchParams.get('limit'))
      const offset = Number(url.searchParams.get('after')?.replace('cursor-offset-', '') ?? 0)
      await json(route, {
        object: 'list',
        data: records.slice(offset, offset + limit),
        ...(offset + limit < records.length ? { next_after: `cursor-offset-${offset + limit}` } : {}),
      })
      return true
    },
  })
  await openChannels(page)

  const footer = page.locator('.m2-channel-directory .m2-channel-resource-footer')
  const pageNumber = footer.getByRole('spinbutton', { name: '跳转到第几页', exact: true })
  await expect(pageNumber).toHaveValue('1')
  await expect(footer.getByText(/^\/ /)).toHaveCount(0)

  const next = footer.getByRole('button', { name: '下一页' })
  await next.click()
  await expect(pageNumber).toHaveValue('2')
  await expect(footer.getByText(/^\/ /)).toHaveCount(0)

  await next.click()
  await expect(pageNumber).toHaveValue('3')
  await expect(footer.getByText('/ 3', { exact: true })).toBeVisible()
})

async function noStoredSecrets(page: Page) {
  const stored = await page.evaluate(() => ({ local: { ...localStorage }, session: { ...sessionStorage }, cookie: document.cookie }))
  expect(JSON.stringify(stored)).not.toContain(upstreamSecret)
  const { ['media2api.operator-token']: localToken, ...otherLocal } = stored.local
  expect(localToken).toBe(operatorToken)
  expect(JSON.stringify({ ...stored, local: otherLocal })).not.toContain(operatorToken)
}
async function noOverflow(page: Page) {
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth + 1)).toBe(true)
}

test('渠道多选跨筛选保留，批量启停防重复且只保留失败项', async ({ page }, testInfo) => {
  let release!: () => void
  const gate = new Promise<void>(resolve => { release = resolve })
  const state = await operatorMock(page, { channels: [channel(), channel(secondChannelID, '备用渠道')], handle: async (route, _url, request) => {
    if (request.method === 'PATCH' && request.path.endsWith('/status') && request.path.includes(secondChannelID)) {
      await gate
      await failure(route, 409, 'version_conflict', '配置已变化')
      return true
    }
  } })
  await openChannels(page)
  await page.getByRole('checkbox', { name: '全选当前显示渠道' }).check()
  await page.getByRole('textbox', { name: '筛选已加载渠道' }).fill('备用')
  const batch = page.getByRole('region', { name: '批量操作' })
  await expect(batch).toHaveClass(/m2-bulk-action-bar.*is-floating/)
  await expect(batch).toHaveCSS('position', 'fixed')
  await expect(batch).toHaveCSS('border-radius', '12px')
  await expect(batch).toContainText('已选择 2 项')
  await expect(batch).toContainText('含 1 项筛选外')
  await batch.evaluate(element => Promise.all(element.getAnimations().map(animation => animation.finished)))
  const batchBounds = await batch.boundingBox()
  expect(batchBounds!.x).toBeGreaterThanOrEqual(0)
  expect(batchBounds!.x + batchBounds!.width).toBeLessThanOrEqual(page.viewportSize()!.width + 1)
  await noOverflow(page)
  await page.screenshot({ path: testInfo.outputPath('channel-bulk-actions.png') })
  await batch.getByRole('button', { name: '批量停用' }).click()
  await expect(batch.getByRole('button', { name: '批量停用' })).toBeDisabled()
  await expect(batch.getByRole('button', { name: '清除选择' })).toBeDisabled()
  await expect(page.getByRole('switch', { name: '备用渠道 停用' })).toBeDisabled()
  release()
  await expect(batch).toContainText('已选择 1 项')
  await expect(page.getByRole('checkbox', { name: '选择渠道 备用渠道' })).toBeChecked()
  expect(state.requests.filter(r => r.method === 'PATCH')).toHaveLength(2)
  await expect(page.getByText('1 个渠道已更新，1 个失败，已保留选择。')).toBeVisible()
  await batch.getByRole('button', { name: '清除选择', exact: true }).click()
  await expect(batch).toHaveCount(0)
  await expect(page.getByRole('checkbox', { name: '选择渠道 备用渠道', exact: true })).not.toBeChecked()
})

test('更多操作打开统计弹窗与删除确认，取消不写入，批量删除真实移除', async ({ page }, info) => {
  const state = await operatorMock(page, { channels: [channel(), channel(secondChannelID, '备用渠道')] })
  await openChannels(page)
  const more = page.getByRole('button', { name: '更多操作：已配置 OpenAI 渠道', exact: true })
  const actionSize = await page.evaluate(() => getComputedStyle(document.documentElement).getPropertyValue('--m2-control-small').trim())
  await expect(more).toHaveCSS('width', actionSize)
  await more.click()
  const menu = page.getByRole('menu')
  await expect(menu).toHaveCSS('border-radius', '12px')
  await expect(menu).toHaveCSS('padding', '4px')
  const menuItemHeight = await menu.evaluate(element => getComputedStyle(element).getPropertyValue('--m2-control-height').trim())
  await expect(menu.getByRole('menuitem').first()).toHaveCSS('min-height', menuItemHeight)
  const menuItem = menu.getByRole('menuitem').first()
  await expect(menuItem).toHaveCSS('border-radius', '12px')
  await expect(menuItem).toHaveCSS('font-size', '13px')
  await menuItem.hover()
  await expect(menuItem).toHaveAttribute('data-highlighted', '')
  await page.screenshot({ path: `../output/playwright/channel-actions-${info.project.name}.png`, fullPage: true })
  await page.getByRole('menuitem', { name: '查看调用状态' }).click()
  const stats = page.getByRole('dialog', { name: '已配置 OpenAI 渠道 · 调用状态' })
  await expect(stats).toBeVisible()
  await stats.getByRole('button', { name: '关闭调用状态' }).click()
  await expect(stats).toBeHidden()
  await expect(page.locator('.m2-dialog-overlay')).toHaveCount(0)
  await expect(page.locator('body')).not.toHaveCSS('pointer-events', 'none')
  await more.click()
  await page.getByRole('menuitem', { name: '删除渠道', exact: true }).click()
  const confirmation = page.getByRole('dialog', { name: '删除渠道', exact: true })
  await expect(confirmation).toContainText('历史使用日志保留')
  await confirmation.getByRole('button', { name: '取消' }).click()
  expect(state.requests.filter(r => r.method === 'POST')).toHaveLength(0)
  await page.getByRole('checkbox', { name: '全选当前显示渠道' }).check()
  await page.getByRole('button', { name: '批量删除', exact: true }).click()
  await page.getByRole('dialog', { name: '批量删除渠道' }).getByRole('button', { name: '确认删除' }).click()
  await expect(page.getByText('没有匹配的渠道', { exact: true })).toBeVisible()
  expect(state.requests.filter(r => r.method === 'POST')).toHaveLength(2)
})

test('删除渠道版本冲突保留记录并阻止重复提交', async ({ page }) => {
  const state = await operatorMock(page, { handle: async (route, _url, request) => {
    if (request.path.endsWith('/delete')) { await failure(route, 409, 'version_conflict', '配置已变化，请刷新核对。'); return true }
  } })
  await openChannels(page)
  await page.getByRole('button', { name: '更多操作：已配置 OpenAI 渠道' }).click()
  await page.getByRole('menuitem', { name: '删除渠道', exact: true }).click()
  const dialog = page.getByRole('dialog', { name: '删除渠道', exact: true })
  await dialog.getByRole('button', { name: '确认删除' }).click()
  await expect(dialog.getByRole('button', { name: '确认删除' })).toBeDisabled()
  await expect(dialog).toContainText('配置已变化')
  await dialog.getByRole('button', { name: '返回列表核对' }).click()
  await expect(page.getByRole('button', { name: '编辑渠道 已配置 OpenAI 渠道' })).toBeVisible()
  expect(state.requests.filter(r => r.method === 'POST')).toHaveLength(1)
})

test('渠道列表显示状态条和成功摘要，调用状态仅用查询筛选并跳转对应日志', async ({ page }, info) => {
  const configuredChannel = { ...channel(), adapter_revision: 'openai/images/v1' }
  const mock = await operatorMock(page, { channels: [configuredChannel, channel(secondChannelID, '空渠道')], runtime: { in_flight: 3 }, handle: async (route, url, request) => {
    if (request.path.endsWith('/channels/statistics')) {
      expect(url.searchParams.get('channel_ids')?.split(',').sort()).toEqual([channelID, secondChannelID].sort())
      const from = url.searchParams.get('from')!, to = url.searchParams.get('to')!
      await json(route, { from, to, data: [{ channel_id: channelID, succeeded: 18, failed: 2, buckets: statisticsBuckets(from, 18, 2, to) }, { channel_id: secondChannelID, succeeded: 0, failed: 0, buckets: statisticsBuckets(from, 0, 0, to) }] }); return true
    }
    if (request.path.endsWith('/jobs') || request.path.endsWith('/public-models') || request.path.endsWith('/client-keys')) { await json(route, { object: 'list', data: [] }); return true }
    if (request.path.endsWith('/channels') && url.searchParams.get('limit') === '100') { await json(route, { object: 'list', data: [configuredChannel, channel(secondChannelID, '空渠道')] }); return true }
  } })
  await openChannels(page)
  await expect.poll(() => mock.requests.filter(request => request.path.endsWith('/channels/statistics')).length).toBe(1)
  const statsURL = new URL(mock.requests.find(request => request.path.endsWith('/channels/statistics'))!.url)
  const from = statsURL.searchParams.get('from')!, to = statsURL.searchParams.get('to')!
  const timeline = page.getByRole('button', { name: '已配置 OpenAI 渠道 近 24 小时调用状态', exact: true })
  await expect(timeline.locator('.m2-channel-timeline-track')).toHaveCount(statisticsBuckets(from, 18, 2, to).length)
  await expect(page.locator('.m2-channel-name-content .m2-channel-plugin-mark').first()).toBeVisible()
  const channelSearch = page.getByLabel('筛选已加载渠道', { exact: true })
  await channelSearch.focus()
  const searchControl = page.locator('.m2-search').filter({ has: channelSearch })
  await expect(searchControl).toHaveCSS('outline-style', 'solid')
  await expect(searchControl).toHaveCSS('outline-width', '2px')
  await expect(channelSearch).toHaveCSS('border-left-width', '0px')
  await expect(channelSearch).toHaveCSS('box-shadow', 'none')
  const focusGeometry = await searchControl.evaluate(element => {
    const bounds = element.getBoundingClientRect()
    const icon = element.querySelector('svg')!.getBoundingClientRect()
    const input = element.querySelector('input')!.getBoundingClientRect()
    const shellStyle = getComputedStyle(element)
    const inputStyle = getComputedStyle(element.querySelector('input')!)
    let ancestor = element.parentElement
    let clipped = false
    while (ancestor) {
      const style = getComputedStyle(ancestor)
      if (/(hidden|clip|auto|scroll)/.test(`${style.overflow} ${style.overflowX} ${style.overflowY}`)) {
        const parent = ancestor.getBoundingClientRect()
        clipped ||= bounds.left < parent.left || bounds.right > parent.right || bounds.top < parent.top || bounds.bottom > parent.bottom
      }
      ancestor = ancestor.parentElement
    }
    return {
      width: bounds.width,
      clipped,
      focusRingVisible: shellStyle.outlineStyle !== 'none' || shellStyle.boxShadow !== 'none',
      inputHasFocusRing: inputStyle.outlineStyle !== 'none' || inputStyle.boxShadow !== 'none',
      iconInside: icon.left >= bounds.left && icon.right <= bounds.right,
      inputInside: input.left >= icon.right && input.right <= bounds.right,
    }
  })
  expect(focusGeometry.width).toBeGreaterThan(0)
  expect(focusGeometry.clipped).toBe(false)
  expect(focusGeometry.focusRingVisible).toBe(true)
  expect(focusGeometry.inputHasFocusRing).toBe(false)
  expect(focusGeometry.iconInside).toBe(true)
  expect(focusGeometry.inputInside).toBe(true)
  const statisticsCells = page.locator('td.m2-channel-statistics-cell')
  await expect(statisticsCells.first()).toContainText('90.0%')
  await expect(statisticsCells.first()).toContainText('18 成功 · 2 失败')
  await expect(statisticsCells.last()).toContainText('—')
  await expect(statisticsCells.last()).toContainText('暂无已完成调用')
  await expect(page.getByLabel('当前统计范围成功率 90.0%，成功 18 次，失败 2 次', { exact: true })).toBeVisible()
  await expect(page.getByRole('link', { name: /近 24 小时成功/ })).toHaveCount(0)
  expect(mock.requests.filter(request => request.path.endsWith('/channels/statistics'))).toHaveLength(1)
  await expect(timeline.locator('[data-state="failure"]')).toHaveCount(1)
  await expect(timeline.locator('[data-state="success"]')).toHaveCount(1)
  const emptyBuckets = statisticsBuckets(from, 18, 2, to).filter(bucket => bucket.succeeded === 0 && bucket.failed === 0).length
  await expect(timeline.locator('[data-state="empty"]')).toHaveCount(emptyBuckets)
  await timeline.locator('.m2-channel-timeline-track').last().click()
  const detail = page.getByRole('dialog', { name: '已配置 OpenAI 渠道 · 调用状态', exact: true })
  await expect(detail).toBeVisible()
  await expect(detail.getByRole('combobox')).toHaveCount(0)
  await expect(detail.getByText('总调用', { exact: true })).toHaveCount(0)
  await expect(detail).toHaveCSS('box-shadow', 'none')
  await expect(page.locator('.m2-dialog-overlay')).toHaveCSS('backdrop-filter', 'blur(4px)')
  const summary = detail.getByRole('region', { name: '所选时段统计', exact: true })
  await expect(detail.getByRole('region')).toHaveCount(1)
  await expect(summary.locator('.m2-channel-stat-metrics > div').first()).toContainText('当前并发')
  await expect(summary.locator('.m2-channel-stat-metrics > div').first()).toContainText('3 /')
  await expect(summary.getByText('90.0%', { exact: true })).toBeVisible()
  await expect(summary.getByRole('link', { name: '已配置 OpenAI 渠道 近 24 小时成功 18 次，查看使用日志', exact: true })).toBeVisible()
  await expect(summary.getByRole('link', { name: '已配置 OpenAI 渠道 近 24 小时失败 2 次，查看使用日志', exact: true })).toBeVisible()
  await detail.getByRole('button', { name: /查询时间/ }).click()
  const rangeDialog = page.getByRole('dialog', { name: '查询时间', exact: true })
  const timeSelect = rangeDialog.getByRole('combobox', { name: '时间范围', exact: true })
  await page.keyboard.press('Tab')
  await timeSelect.focus()
  await expect(timeSelect).toHaveCSS('outline-width', '2px')
  await expect(timeSelect).toHaveCSS('outline-offset', '-1px')
  await expect(timeSelect).toHaveCSS('box-shadow', 'none')
  const rangeDialogZIndex = await rangeDialog.evaluate(el => Number(getComputedStyle(el).zIndex))
  await timeSelect.click()
  const menu = page.getByRole('listbox')
  await expect(menu).toBeVisible()
  await expect(menu.getByRole('option')).toHaveCount(4)
  expect(await menu.evaluate(el => Number(getComputedStyle(el).zIndex))).toBeGreaterThan(rangeDialogZIndex)
  expect(await menu.evaluate(el => {
    const box = el.getBoundingClientRect()
    return el.contains(document.elementFromPoint(box.x + box.width / 2, box.y + box.height / 2))
  })).toBe(true)
  await menu.screenshot({ path: `../output/playwright/channel-statistics-query-menu-${info.project.name}.png`, animations: 'disabled' })
  await page.keyboard.press('Escape')
  await expect(menu).toBeHidden()
  await expect(rangeDialog).toBeVisible()
  await timeSelect.click()
  await menu.getByRole('option', { name: '近 24 小时', exact: true }).click()
  await rangeDialog.getByRole('button', { name: '应用查询', exact: true }).click()
  await expect(rangeDialog).toBeHidden()
  await expect(detail).toBeVisible()
  await expect(summary.getByText('90.0%', { exact: true })).toBeVisible()
  const bounds = (await detail.boundingBox())!
  expect(bounds.y).toBeGreaterThanOrEqual(0)
  expect(bounds.y + bounds.height).toBeLessThanOrEqual(page.viewportSize()!.height)
  await page.screenshot({ path: `../output/playwright/channel-statistics-popup-${info.project.name}.png`, fullPage: true, animations: 'disabled' })
  await detail.getByRole('button', { name: '关闭调用状态', exact: true }).click()
  await expect(detail).toBeHidden()
  await noOverflow(page)
  await page.screenshot({ path: `../output/playwright/channel-statistics-${info.project.name}.png`, fullPage: true, animations: 'disabled' })
  await page.getByRole('button', { name: '空渠道 近 24 小时调用状态', exact: true }).click()
  const emptyDetail = page.getByRole('dialog', { name: '空渠道 · 调用状态', exact: true })
  await expect(emptyDetail.getByRole('region', { name: '所选时段统计', exact: true }).getByText('—', { exact: true })).toBeVisible()
  await expect(emptyDetail.getByRole('region')).toHaveCount(1)
  await expect(emptyDetail.getByRole('link', { name: '空渠道 近 24 小时成功 0 次，查看使用日志', exact: true })).toBeVisible()
  await emptyDetail.getByRole('button', { name: '关闭调用状态', exact: true }).click()
  await timeline.click()
  await detail.getByRole('link', { name: '已配置 OpenAI 渠道 近 24 小时失败 2 次，查看使用日志', exact: true }).click()
  await expect(page.getByRole('heading', { name: '使用日志', exact: true })).toBeVisible()
  await expect.poll(() => mock.requests.filter(request => request.path.endsWith('/jobs')).length).toBeGreaterThan(0)
  const query = new URL(mock.requests.filter(request => request.path.endsWith('/jobs')).at(-1)!.url).searchParams
  expect(query.get('channel_id')).toBe(channelID)
  expect(query.get('channel_outcome')).toBe('failure')
  expect(query.get('status')).toBe('all')
  expect(query.get('from')).toBe(from)
  expect(query.get('to')).toBe(to)
})

test('渠道统计可切换到历史范围并按请求时间返回分桶', async ({ page }) => {
  const mock = await operatorMock(page)
  await openChannels(page)
  await page.getByRole('button', { name: '已配置 OpenAI 渠道 近 24 小时调用状态', exact: true }).click()
  const dialog = page.getByRole('dialog', { name: '已配置 OpenAI 渠道 · 调用状态' })
  await dialog.getByRole('button', { name: /查询时间/ }).click()
  const rangeDialog = page.getByRole('dialog', { name: '查询时间' })
  await expect(rangeDialog).toBeVisible()
  await rangeDialog.getByRole('combobox', { name: '时间范围', exact: true }).click()
  await page.getByRole('option', { name: '近 7 天', exact: true }).click()
  await rangeDialog.getByRole('button', { name: '应用查询', exact: true }).click()
  await expect(dialog.getByRole('button', { name: '查询时间，当前为近 7 天', exact: true })).toBeVisible()
  await expect.poll(() => mock.requests.filter(request => request.path.endsWith('/channels/statistics')).length).toBe(2)
  const request = new URL(mock.requests.filter(item => item.path.endsWith('/channels/statistics')).at(-1)!.url)
  expect(Date.parse(request.searchParams.get('to')!) - Date.parse(request.searchParams.get('from')!)).toBe(7 * 24 * 60 * 60 * 1000)
  // Historical ranges render the full ECharts trend instead of the compact
  // row timeline used by the directory. The response assertion above already
  // verifies the expected daily bucket layout for this range.
  await expect(dialog.getByRole('img', { name: '已配置 OpenAI 渠道 成功与失败调用趋势', exact: true })).toBeVisible()
})

test('渠道统计读取失败可重试且不伪装成零', async ({ page }) => {
  let broken = true
  await operatorMock(page, { handle: async (route, _url, request) => {
    if (!request.path.endsWith('/channels/statistics') || !broken) return false
    await failure(route, 503, 'unavailable', '暂不可用'); return true
  } })
  await openChannels(page)
  await expect(page.getByRole('button', { name: '统计重试', exact: true })).toBeVisible()
  await expect(page.getByRole('link', { name: /近 24 小时成功/ })).toHaveCount(0)
  broken = false
  await page.getByRole('button', { name: '统计重试', exact: true }).click()
  await page.getByRole('button', { name: '已配置 OpenAI 渠道 近 24 小时调用状态', exact: true }).click()
  await expect(page.getByRole('link', { name: /近 24 小时成功 0 次/ })).toBeVisible()
})

test('渠道错误统计拒绝非成功状态码，保存后重新打开保留配置', async ({ page }, info) => {
  let policy = { version: 3, policy: { media: {}, request: {}, errors: {} }, image_rules: { version: 1, rules: [] }, response_rules: { version: 3, rules: { mode: 'plugin', success_codes: '', failure_codes: '' } } }
  const mock = await operatorMock(page, { handle: async (route, _url, request) => {
    if (!request.path.endsWith('/policy')) return false
    if (request.method === 'PUT') {
      const body = JSON.parse(request.body)
      expect(body).toMatchObject({ expected_version: 3, expected_response_rules_version: 3 })
      policy = { ...policy, version: 4, policy: { ...policy.policy, errors: body.errors }, response_rules: { version: 4, rules: body.response_rules } }
    }
    await json(route, policy); return true
  } })
  await page.goto(`/channels?channel=${channelID}&tab=responses`)
  await connect(page, true)
  const drawer = page.getByRole('dialog')
  await expect(drawer.getByRole('region', { name: '渠道错误处理', exact: true })).toBeVisible()
  await drawer.getByRole('combobox', { name: '成功率统计' }).click()
  await page.getByRole('option', { name: '自定义状态码', exact: true }).click()
  await expect(drawer.getByText('支持逗号和范围；未列入的错误状态码不计入失败。', { exact: true })).toBeVisible()
  await drawer.getByLabel('成功状态码', { exact: true }).fill('200-299,500')
  await drawer.getByRole('button', { name: '保存设置', exact: true }).click()
  await expect(drawer.getByRole('alert')).toContainText('200–299')
  expect(mock.requests.filter(request => request.method === 'PUT')).toHaveLength(0)
  const statsReadsBeforeSave = mock.requests.filter(request => request.method === 'GET' && request.path.endsWith('/channels/statistics')).length
  await drawer.getByLabel('成功状态码', { exact: true }).fill('200-299')
  await drawer.getByLabel('失败状态码', { exact: true }).fill('401-599')
  await page.screenshot({ path: `../output/playwright/channel-response-rules-${info.project.name}.png`, fullPage: true, animations: 'disabled' })
  await drawer.getByRole('button', { name: '保存设置', exact: true }).click()
  await expect(drawer).toHaveCount(0)
  expect(mock.requests.filter(request => request.method === 'PUT')).toHaveLength(1)
  await expect.poll(() => mock.requests.filter(request => request.method === 'GET' && request.path.endsWith('/channels/statistics')).length).toBeGreaterThan(statsReadsBeforeSave)
  await page.keyboard.press('Escape')
  await expect(drawer).toHaveCount(0)
  await page.getByRole('button', { name: '已配置 OpenAI 渠道', exact: true }).click()
  await drawer.getByRole('button', { name: '错误处理', exact: true }).click()
  await expect(drawer.getByLabel('成功状态码', { exact: true })).toHaveValue('200-299')
  await expect(drawer.getByLabel('失败状态码', { exact: true })).toHaveValue('401-599')
  await expect(drawer.getByRole('button', { name: '保存设置', exact: true })).toBeDisabled()
  await noOverflow(page)
})

test('渠道响应规则冲突后重新读取而不重复写入', async ({ page }) => {
  const mock = await operatorMock(page, { handle: async (route, _url, request) => {
    if (!request.path.endsWith('/policy')) return false
    if (request.method === 'PUT') await failure(route, 409, 'version_conflict', '规则已被修改，请重新读取后编辑')
    else await json(route, { version: 3, policy: { media: {}, request: {}, errors: {} }, image_rules: { version: 1, rules: [] }, response_rules: { version: 3, rules: { mode: 'plugin', success_codes: '', failure_codes: '' } } })
    return true
  } })
  await page.goto(`/channels?channel=${channelID}&tab=responses`)
  await connect(page, true)
  const drawer = page.getByRole('dialog')
  await drawer.getByRole('combobox', { name: '成功率统计' }).click()
  await page.getByRole('option', { name: '自定义状态码', exact: true }).click()
  await drawer.getByRole('button', { name: '保存设置', exact: true }).click()
  await expect(drawer.getByRole('button', { name: '保存设置', exact: true })).toBeDisabled()
  await drawer.getByRole('button', { name: '重新读取（替换此页草稿）', exact: true }).click()
  await expect(drawer.getByRole('combobox', { name: '成功率统计' })).toHaveText('跟随协议')
  expect(mock.requests.filter(request => request.method === 'PUT')).toHaveLength(1)
})
test('新增渠道默认不限并发，默认模型路由优先级和权重', async ({ page }, info) => {
  const mock = await operatorMock(page, { channels: [] })
  await openChannels(page)
  await page.getByRole('region', { name: '渠道列表管理', exact: true }).getByRole('button', { name: '新增渠道', exact: true }).click()
  const drawer = page.getByRole('dialog', { name: '新增渠道', exact: true })
  await expect(drawer.getByLabel('渠道优先级', { exact: true })).toHaveCount(0)
  await expect(drawer.getByLabel('渠道权重', { exact: true })).toHaveCount(0)
  await drawer.getByLabel('渠道名称', { exact: true }).fill('生图调度渠道')
  await expect(drawer.getByLabel('渠道并发上限', { exact: true })).toHaveValue('0')
  await drawer.getByRole('button', { name: '新增渠道', exact: true }).click()
  const saved = page.getByRole('dialog', { name: '生图调度渠道', exact: true })
  await expect(saved.getByLabel('渠道并发上限', { exact: true })).toHaveValue('0')
  const writes = mock.requests.filter(request => request.method === 'POST')
  expect(writes).toHaveLength(1)
  expect(JSON.parse(writes[0].body)).toMatchObject({ max_remote_operations: 0, priority: 0, weight: 1 })
  expect(JSON.parse(writes[0].body)).not.toHaveProperty('initial_credential')
  await page.screenshot({ path: `../output/playwright/channel-scheduling-${info.project.name}.png`, fullPage: true, animations: 'disabled' })
  await noOverflow(page)
})

test('渠道设置默认不限且上游 Key 留空保持不变', async ({ page }) => {
  const stored = channel()
  const previous = { ...credential(), channel_id: channelID }
  const mock = await operatorMock(page, { channels: [stored], credentials: [previous], handle: async (route, _url, request) => {
    if (request.method !== 'PATCH' || !request.path.endsWith(`/channels/${channelID}`)) return false
    const body = parseOperatorJSON<Record<string, unknown>>(request.body)
    expect(body).toMatchObject({ max_remote_operations: 0 })
    expect(body).not.toHaveProperty('priority')
    expect(body).not.toHaveProperty('weight')
    expect(body).not.toHaveProperty('credential')
    Object.assign(stored, { base_url: 'https://updated.example/v1', max_remote_operations: 0, config_version: String(BigInt(exactVersion) + 1n) })
    await json(route, stored)
    return true
  } })
  await openChannels(page)
  await page.getByRole('button', { name: stored.name, exact: true }).click()
  const drawer = page.getByRole('dialog', { name: stored.name, exact: true })
  await drawer.getByLabel('上游地址', { exact: true }).fill('https://updated.example/v1')
  await drawer.getByRole('button', { name: '保存设置', exact: true }).click()
  await expect(page.getByRole('dialog')).toHaveCount(0)
  await page.getByRole('button', { name: stored.name, exact: true }).click()
  await expect(drawer.getByRole('button', { name: '保存设置', exact: true })).toBeDisabled()
  await expect(drawer.getByLabel('上游 Key', { exact: true })).toHaveValue('')
  expect(mock.requests.filter(request => request.method === 'PATCH')).toHaveLength(1)
  expect(mock.requests.some(request => request.method === 'POST' || request.path.includes('/credentials/'))).toBe(false)
  await expect(page.getByLabel(`${stored.name} 渠道并发 0`, { exact: true })).toHaveCount(1)
  await noOverflow(page)
})

test('渠道保存返回旧字段值时不误报成功并阻止直接重试', async ({ page }) => {
  const mock = await operatorMock(page, { handle: async (route, _url, request) => {
    if (request.method !== 'PATCH') return false
    await json(route, { ...channel(), config_version: String(BigInt(exactVersion) + 1n) })
    return true
  } })
  await openChannels(page)
  await page.getByRole('button', { name: '已配置 OpenAI 渠道', exact: true }).click()
  const drawer = page.getByRole('dialog')
  await drawer.getByLabel('上游地址', { exact: true }).fill('https://updated.example/v1')
  await drawer.getByRole('button', { name: '保存设置', exact: true }).click()
  await expect(drawer.getByRole('alert')).toContainText('写入结果未知')
  await expect(drawer.getByRole('button', { name: '重新读取并核对', exact: true })).toBeVisible()
  await expect(drawer.getByRole('button', { name: '保存设置', exact: true })).toBeDisabled()
  expect(mock.requests.filter(request => request.method === 'PATCH')).toHaveLength(1)
})

test('视图只由按钮控制：手机默认表格，手动切卡片后不随尺寸变化', async ({ page }, testInfo) => {
  test.skip(testInfo.project.name !== 'mobile')
  await operatorMock(page, { channels: [channel(), channel(secondChannelID, '备用渠道')] })
  await openChannels(page)
  const table = page.locator('.m2-channel-resource-table .m2-table-wrap')
  await expect(table).toBeVisible()
  await expect(page.getByRole('button', { name: '列表视图' })).toHaveAttribute('aria-pressed', 'true')
  const dimensions = await table.evaluate(el => ({ clientWidth: el.clientWidth, scrollWidth: el.scrollWidth }))
  expect(dimensions.scrollWidth).toBeGreaterThan(dimensions.clientWidth)
  await expect(page.getByRole('list', { name: '上游渠道卡片列表', exact: true })).toHaveCount(0)
  await expect(page.getByText('拖动手柄调整顺序', { exact: true })).toHaveCount(0)
  const row = page.locator('.m2-channel-row').first()
  await expect(row.getByRole('button', { name: '已配置 OpenAI 渠道', exact: true })).toBeInViewport()
  await expect(row.getByText('upstream.example', { exact: true })).toBeInViewport()
  await table.evaluate(el => { el.scrollLeft = el.scrollWidth })
  await expect(row.getByRole('switch')).toBeChecked()
  await expect(row.getByRole('switch', { name: '已配置 OpenAI 渠道 停用' })).toBeInViewport()
  await expect(row.getByRole('button', { name: '编辑渠道 已配置 OpenAI 渠道' })).toBeInViewport()
  await expect(row.getByRole('button', { name: /更多操作/ })).toHaveCount(1)
  await expect(page.locator('.m2-pagination-row')).toHaveCount(0)
  await noOverflow(page)
  const search = page.getByRole('textbox', { name: '筛选已加载渠道', exact: true })
  await search.focus()
  const searchFocus = await page.locator('.m2-channel-filter-row .m2-search').filter({ has: search }).evaluate(element => {
    const style = getComputedStyle(element)
    return { outlineWidth: style.outlineWidth, outlineStyle: style.outlineStyle, outlineOffset: style.outlineOffset, boxShadow: style.boxShadow }
  })
  expect(searchFocus).toMatchObject({ outlineWidth: '2px', outlineStyle: 'solid', outlineOffset: '-1px' })
  await search.blur()
  await page.getByRole('button', { name: '卡片视图' }).click()
  await expect(page.getByRole('button', { name: '卡片视图' })).toHaveAttribute('aria-pressed', 'true')
  await expect(page.getByRole('list', { name: '上游渠道卡片列表', exact: true })).toBeVisible()
  await page.setViewportSize({ width: 1440, height: 1000 })
  await expect(page.getByRole('list', { name: '上游渠道卡片列表', exact: true })).toBeVisible()
  const cardRows = page.locator('.m2-channel-card')
  const cardIDs = () => cardRows.evaluateAll(elements => elements.map(element => element.getAttribute('data-channel-id')))
  for (const width of [390, 320]) {
    await page.setViewportSize({ width, height: width === 320 ? 780 : 844 })
    await expect.poll(cardIDs).toEqual([channelID, secondChannelID])
    const geometry = await cardRows.evaluateAll(elements => elements.slice(0, 2).map(element => {
      const card = element.getBoundingClientRect()
      const head = element.querySelector<HTMLElement>('.m2-channel-card-head')!.getBoundingClientRect()
      const title = element.querySelector<HTMLElement>('.m2-channel-card-title')!.getBoundingClientRect()
      const actions = element.querySelector<HTMLElement>('.m2-channel-card-actions')!.getBoundingClientRect()
      return {
        overflow: element.scrollWidth - element.clientWidth,
        headInsideCard: head.left >= card.left - 1 && head.right <= card.right + 1,
        titleInsideHead: title.left >= head.left - 1 && title.right <= head.right + 1,
        actionsInsideHead: actions.left >= head.left - 1 && actions.right <= head.right + 1,
      }
    }))
    const sharedEdges = await page.evaluate(() => {
      const firstCard = document.querySelector<HTMLElement>('.m2-channel-card')
      const cardGrid = document.querySelector<HTMLElement>('.m2-resource-card-grid')
      const footer = document.querySelector<HTMLElement>('.m2-channel-resource-footer')
      const filter = document.querySelector<HTMLElement>('.m2-channel-filter-row .m2-search')
      const directory = document.querySelector<HTMLElement>('.m2-channel-directory')
      if (!firstCard || !cardGrid || !footer || !filter || !directory) return null
      const card = firstCard.getBoundingClientRect()
      const cardStyle = getComputedStyle(firstCard)
      const grid = cardGrid.getBoundingClientRect()
      const pageFooter = footer.getBoundingClientRect()
      const filterBounds = filter.getBoundingClientRect()
      const filterRowBounds = document.querySelector<HTMLElement>('.m2-channel-filter-row')!.getBoundingClientRect()
      const headingBounds = document.querySelector<HTMLElement>('.m2-channel-list-workspace > .m2-page-header .m2-page-heading')!.getBoundingClientRect()
      const browser = directory
      const surface = browser.getBoundingClientRect()
      const browserStyle = getComputedStyle(browser)
      const filterRowStyle = getComputedStyle(document.querySelector<HTMLElement>('.m2-channel-filter-row')!)
      const results = document.querySelector<HTMLElement>('.m2-channel-results')!
      const resultsBounds = results.getBoundingClientRect()
      const resultsStyle = getComputedStyle(results)
      const main = document.querySelector<HTMLElement>('.m2-main')!
      const mainBounds = main.getBoundingClientRect()
      const mainStyle = getComputedStyle(main)
      const footerParent = footer.parentElement
      const borderLeft = Number.parseFloat(browserStyle.borderLeftWidth)
      const borderRight = Number.parseFloat(browserStyle.borderRightWidth)
      return {
        cardLeft: card.left,
        surfaceLeft: surface.left,
        filterLeft: filterBounds.left,
        headingLeft: headingBounds.left,
        footerLeft: pageFooter.left,
        cardRight: card.right,
        cardBorder: cardStyle.borderWidth,
        cardRadius: cardStyle.borderTopLeftRadius,
        cardBackground: cardStyle.backgroundColor,
        cardStartGap: card.top - filterRowBounds.bottom,
        cardFooterGap: pageFooter.top - grid.bottom,
        surfaceRight: surface.right,
        footerRight: pageFooter.right,
        footerDirect: footerParent?.classList.contains('m2-channel-directory') ?? false,
        browserBorderWidth: browserStyle.borderWidth,
        browserBackground: browserStyle.backgroundColor,
        browserShadow: browserStyle.boxShadow,
        filterBorderWidth: filterRowStyle.borderWidth,
        filterBackground: filterRowStyle.backgroundColor,
        resultsBorderWidth: resultsStyle.borderWidth,
        mainBorderWidth: mainStyle.borderWidth,
        mainBackground: mainStyle.backgroundColor,
        mainPaddingLeft: mainStyle.paddingLeft,
        rightGap: innerWidth - (resultsBounds.right - Number.parseFloat(resultsStyle.paddingRight)),
        footerBorderTop: getComputedStyle(footer).borderTopWidth,
        footerSpansInnerEdge: Math.abs(pageFooter.left - (surface.left + borderLeft)) <= 1
          && Math.abs(pageFooter.right - (surface.right - borderRight)) <= 1,
        footerSpansMainInnerEdge: Math.abs(pageFooter.left - (mainBounds.left + Number.parseFloat(mainStyle.borderLeftWidth))) <= 1
          && Math.abs(pageFooter.right - (mainBounds.right - Number.parseFloat(mainStyle.borderRightWidth))) <= 1,
        footerInsideCard: Boolean(cardGrid.querySelector('.m2-channel-resource-footer')),
        gridInsideSurface: grid.left >= surface.left - 1 && grid.right <= surface.right + 1,
      }
    })
    expect(sharedEdges).not.toBeNull()
    expect(Math.abs(sharedEdges!.cardLeft - sharedEdges!.filterLeft)).toBeLessThanOrEqual(1)
    expect(sharedEdges!.cardLeft - sharedEdges!.headingLeft).toBe(0)
    expect(sharedEdges!.cardBorder).toBe('1px')
    expect(sharedEdges!.cardRadius).not.toBe('0px')
    expect(sharedEdges!.cardBackground).not.toBe('rgba(0, 0, 0, 0)')
    expect(sharedEdges!.cardStartGap).toBe(12)
    expect(sharedEdges!.cardFooterGap).toBe(12)
    expect(sharedEdges!.footerDirect).toBe(true)
    expect(sharedEdges!.browserBorderWidth).toBe('0px')
    expect(sharedEdges!.browserBackground).toBe('rgba(0, 0, 0, 0)')
    expect(sharedEdges!.browserShadow).toBe('none')
    expect(sharedEdges!.filterBorderWidth).toBe('0px')
    expect(sharedEdges!.filterBackground).toBe('rgba(0, 0, 0, 0)')
    expect(sharedEdges!.resultsBorderWidth).toBe('0px')
    expect(sharedEdges!.mainBorderWidth).toBe('1px 1px 0px')
    expect(sharedEdges!.mainBackground).not.toBe('rgba(0, 0, 0, 0)')
    expect(sharedEdges!.mainPaddingLeft).toBe('16px')
    expect(sharedEdges!.rightGap).toBeGreaterThanOrEqual(12)
    expect(sharedEdges!.footerBorderTop).toBe('1px')
    expect(sharedEdges!.footerSpansInnerEdge).toBe(true)
    expect(sharedEdges!.footerSpansMainInnerEdge).toBe(true)
    expect(sharedEdges!.footerInsideCard).toBe(false)
    expect(sharedEdges!.gridInsideSurface).toBe(true)
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth + 1)).toBe(true)
    expect(geometry.every(item => item.overflow <= 1 && item.headInsideCard && item.titleInsideHead && item.actionsInsideHead)).toBe(true)
  }
  await page.setViewportSize({ width: 390, height: 844 })
  await expect.poll(cardIDs).toEqual([channelID, secondChannelID])
  const dragHandle = page.getByRole('button', { name: '调整 备用渠道 的顺序', exact: true })
  const dragStart = (await dragHandle.boundingBox())!
  const firstCard = (await cardRows.first().boundingBox())!
  await page.mouse.move(dragStart.x + dragStart.width / 2, dragStart.y + dragStart.height / 2)
  await page.mouse.down()
  await page.mouse.move(firstCard.x + 20, firstCard.y + 5, { steps: 8 })
  await expect(cardRows.first()).toHaveAttribute('data-drop-placement', 'before')
  const cardPreview = page.locator('.m2-channel-drag-preview--card')
  await expect(cardPreview).toBeVisible()
  const previewStyles = await cardPreview.evaluate(element => {
    const preview = getComputedStyle(element)
    const card = getComputedStyle(element.querySelector('.m2-channel-card')!)
    return { previewBorder: preview.borderWidth, previewShadow: preview.boxShadow, cardBorder: card.borderWidth, cardOutline: card.outlineStyle, cardShadow: card.boxShadow }
  })
  expect(previewStyles).toEqual({ previewBorder: '0px', previewShadow: 'none', cardBorder: '0px', cardOutline: 'none', cardShadow: 'none' })
  await page.mouse.up()
  await expect.poll(cardIDs).toEqual([secondChannelID, channelID])
  await page.screenshot({ path: '../.playwright-mcp/channel-final-review/mobile-list-responsive.png', fullPage: true, animations: 'disabled' })
  await page.getByRole('button', { name: '列表视图' }).click()
  await expect(table).toBeVisible()
  await table.evaluate(el => { el.scrollLeft = el.scrollWidth })
  await expect(page.locator('.m2-channel-row').first()).toHaveAttribute('data-channel-id', secondChannelID)
  await page.locator(`.m2-channel-row[data-channel-id="${channelID}"]`).getByRole('button', { name: '编辑渠道 已配置 OpenAI 渠道' }).click()
  await expect(page.getByRole('dialog').getByRole('button', { name: '基本设置', exact: true })).toHaveAttribute('aria-pressed', 'true')
})

test('桌面渠道目录沿用共享外壳，分页分隔线铺满外壳内沿且内容保留边距', async ({ page }, testInfo) => {
  test.skip(testInfo.project.name !== 'desktop')
  await operatorMock(page, { channels: [channel()] })
  await openChannels(page)
  const surface = await page.locator('.m2-channel-directory').evaluate(element => {
    const main = element.closest<HTMLElement>('.m2-main')!
    const pageHeader = element.parentElement?.parentElement?.querySelector<HTMLElement>('.m2-page-header')
    if (!pageHeader) throw new Error('渠道页标题未找到')
    const toolbar = element.querySelector<HTMLElement>('.m2-channel-filter-row')!
    const filter = toolbar.querySelector<HTMLElement>('.m2-search')!
    const results = element.querySelector<HTMLElement>('.m2-channel-results')!
    const table = element.querySelector<HTMLElement>('.m2-channel-resource-table')!
    const footer = element.querySelector<HTMLElement>('.m2-channel-resource-footer')!
    const mainBounds = main.getBoundingClientRect()
    const footerBounds = footer.getBoundingClientRect()
    const mainStyle = getComputedStyle(main)
    const pageHeaderBounds = pageHeader.getBoundingClientRect()
    const directoryBounds = element.getBoundingClientRect()
    const resultsBounds = results.getBoundingClientRect()
    const filterBounds = filter.getBoundingClientRect()
    const tableBounds = table.getBoundingClientRect()
    const resultsStyle = getComputedStyle(results)
    const directoryStyle = getComputedStyle(element)
    return {
      directoryBorder: directoryStyle.borderWidth,
      directoryBackground: directoryStyle.backgroundColor,
      directoryShadow: directoryStyle.boxShadow,
      mainBorder: getComputedStyle(main).borderWidth,
      mainBorderTop: getComputedStyle(main).borderTopWidth,
      mainBackground: getComputedStyle(main).backgroundColor,
      mainPaddingLeft: getComputedStyle(main).paddingLeft,
      toolbarBorder: getComputedStyle(toolbar).borderWidth,
      resultsBorder: getComputedStyle(results).borderWidth,
      tableBorder: getComputedStyle(table).borderWidth,
      tableRadius: getComputedStyle(table).borderTopLeftRadius,
      tableBackground: getComputedStyle(table).backgroundColor,
      filterToTableGap: tableBounds.top - filterBounds.bottom,
      tableToFooterGap: footerBounds.top - tableBounds.bottom,
      footerBorderTop: getComputedStyle(footer).borderTopWidth,
      footerIsInsideDirectory: footer.parentElement === element,
      rightGap: innerWidth - (resultsBounds.right - Number.parseFloat(resultsStyle.paddingRight)),
      footerSpansMainInnerEdge: Math.abs(footerBounds.left - (mainBounds.left + Number.parseFloat(mainStyle.borderLeftWidth))) <= 1
        && Math.abs(footerBounds.right - (mainBounds.right - Number.parseFloat(mainStyle.borderRightWidth))) <= 1,
      mainPaddingBottom: mainStyle.paddingBottom,
      mainPaddingTop: mainStyle.paddingTop,
      headerToDirectoryGap: directoryBounds.top - pageHeaderBounds.bottom,
      headerToSearchGap: filterBounds.top - pageHeaderBounds.bottom,
    }
  })
  expect(surface.directoryBorder).toBe('0px')
  expect(surface.directoryBackground).toBe('rgba(0, 0, 0, 0)')
  expect(surface.directoryShadow).toBe('none')
  expect(surface.mainBorderTop).toBe('1px')
  expect(surface.mainBackground).not.toBe('rgba(0, 0, 0, 0)')
  expect(surface.mainPaddingLeft).toBe('24px')
  expect(surface.toolbarBorder).toBe('0px')
  expect(surface.resultsBorder).toBe('0px')
  expect(surface.tableBorder).toBe('1px')
  expect(surface.tableRadius).not.toBe('0px')
  expect(surface.tableBackground).not.toBe('rgba(0, 0, 0, 0)')
  expect(surface.filterToTableGap).toBe(12)
  expect(surface.tableToFooterGap).toBe(12)
  expect(surface.footerBorderTop).toBe('1px')
  expect(surface.footerIsInsideDirectory).toBe(true)
  expect(surface.footerSpansMainInnerEdge).toBe(true)
  expect(surface.mainPaddingBottom).toBe('0px')
  expect(surface.mainPaddingTop).toBe('12px')
  expect(surface.headerToDirectoryGap).toBe(14)
  expect(surface.headerToSearchGap).toBe(22)
  expect(surface.rightGap).toBeGreaterThanOrEqual(12)
})

test('渠道末列提供编辑和更多操作，在同一抽屉管理基本设置、模型和规则', async ({ page }) => {
  await operatorMock(page, { handle: async (route, _url, request) => {
    if (request.method === 'GET' && request.path.endsWith('/policy')) {
      await json(route, { version: 1, policy: { media: {}, request: {}, errors: {} }, image_rules: { version: 1, rules: [] }, response_rules: { version: 1, rules: { mode: 'plugin', success_codes: '', failure_codes: '' } } })
      return true
    }
    if (request.method === 'GET' && request.path.endsWith(`/channels/${channelID}/models`)) {
      await json(route, { object: 'list', data: [] })
      return true
    }
  } })
  await openChannels(page)
  const row = page.locator('.m2-channel-row').first()
  const actions = row.locator('.m2-resource-row-actions')
  await expect(actions.getByRole('button')).toHaveCount(2)
  await expect(actions.getByRole('button', { name: '编辑渠道 已配置 OpenAI 渠道' })).toBeVisible()
  await expect(actions.getByRole('button', { name: /更多操作/ })).toBeVisible()
  await expect(row.getByText('配置模型', { exact: true })).toHaveCount(0)
  await expect(row.getByRole('button', { name: /更多操作/ })).toHaveCount(1)
  await actions.getByRole('button', { name: '编辑渠道 已配置 OpenAI 渠道' }).click()
  const drawer = page.getByRole('dialog')
  await expect(drawer.getByRole('button', { name: '基本设置', exact: true })).toHaveAttribute('aria-pressed', 'true')
  await drawer.getByRole('button', { name: '渠道模型', exact: true }).click()
  await expect(drawer.getByRole('button', { name: '渠道模型', exact: true })).toHaveAttribute('aria-pressed', 'true')
  for (const [tab, region] of [['媒体处理', '渠道媒体处理'], ['请求规则', '渠道请求规则'], ['错误处理', '渠道错误处理']]) {
    await drawer.getByRole('button', { name: tab, exact: true }).click()
    await expect(drawer.getByRole('button', { name: tab, exact: true })).toHaveAttribute('aria-pressed', 'true')
    await expect(drawer.getByRole('region', { name: region, exact: true })).toBeVisible()
  }
  await noOverflow(page)
})

test('列表聚焦渠道运营信息，不展示模型数量且没有逐渠道模型请求', async ({ page }) => {
  const first = { ...channel(), model_count: 47 }
  const second = channel(secondChannelID, '未配置模型的渠道')
  const state = await operatorMock(page, { channels: [first, second], handle: async (route, _url, request) => {
    if (request.method !== 'PATCH' || !request.path.endsWith('/status')) return false
    first.status = 'DISABLED'
    first.config_version = String(BigInt(exactVersion) + 1n)
    const response: Record<string, unknown> = { ...first }
    delete response.model_count
    await json(route, response)
    return true
  } })
  await openChannels(page)
  const row = page.locator(`[data-channel-id="${channelID}"]`)
  await expect(row.getByText('47 个模型', { exact: true })).toHaveCount(0)
  await expect(page.locator(`[data-channel-id="${secondChannelID}"]`).getByText('0 个模型', { exact: true })).toHaveCount(0)
  await expect(row.locator('.m2-channel-host')).toHaveText('upstream.example')
  await expect(row.locator('.m2-channel-host')).toHaveAttribute('title', 'https://upstream.example/v1')
  await expect(page.getByRole('columnheader', { name: '上游地址', exact: true })).toHaveCount(0)
  await row.getByRole('switch').click()
  await expect(row.getByRole('switch')).toHaveAttribute('aria-checked', 'false')
  await expect(row.getByText('47 个模型', { exact: true })).toHaveCount(0)
  first.model_count = 48
  await page.getByRole('button', { name: '刷新', exact: true }).click()
  await expect(row.getByText('48 个模型', { exact: true })).toHaveCount(0)
  expect(state.requests.filter(request => /\/channels\/[^/]+\/models$/.test(request.path))).toHaveLength(0)
})

test('列表没有模型数量时也不显示占位文案', async ({ page }) => {
  await operatorMock(page, { handle: async (route, _url, request) => {
    if (request.method !== 'GET' || !request.path.endsWith('/channels')) return false
    const response: Record<string, unknown> = { ...channel() }
    delete response.model_count
    await json(route, { object: 'list', data: [response] })
    return true
  } })
  await openChannels(page)
  await expect(page.locator('.m2-channel-model-meta')).toHaveCount(0)
})

test('操作列固定右侧，横向滚动和悬浮时按钮保持可见可点击', async ({ page }, testInfo) => {
  test.skip(testInfo.project.name !== 'desktop')
  await operatorMock(page, { channels: [channel(), channel(secondChannelID, '备用渠道')] })
  await openChannels(page)
  const collapseSidebar = page.getByRole('button', { name: '收起侧边栏', exact: true })
  if (await collapseSidebar.isVisible()) await collapseSidebar.click()
  for (const width of [1536, 1498, 1440, 1280, 1170, 1100, 768, 390]) {
    await page.setViewportSize({ width, height: 1000 })
    const table = page.locator('.m2-channel-resource-table .m2-table-wrap')
    await expect(table).toHaveCount(1)
    await expect(page.getByRole('list', { name: '上游渠道卡片列表', exact: true })).toHaveCount(0)
    const row = page.locator('.m2-channel-row').first()
    const status = row.getByRole('switch')
    const edit = row.getByRole('button', { name: '编辑渠道 已配置 OpenAI 渠道' })
    const more = row.getByRole('button', { name: '更多操作：已配置 OpenAI 渠道' })
    const actionCell = row.locator('.m2-channel-actions-cell')
    const dimensions = await table.evaluate(el => ({
      clientWidth: el.clientWidth,
      scrollWidth: el.scrollWidth,
      rectWidth: el.getBoundingClientRect().width,
      tableRectWidth: el.querySelector('table')!.getBoundingClientRect().width,
      minimumTableWidth: Number.parseFloat(getComputedStyle(el.querySelector('table')!).minWidth),
    }))
    const horizontallyScrollable = dimensions.scrollWidth > dimensions.clientWidth + 1
    const shouldScroll = dimensions.clientWidth < dimensions.minimumTableWidth - 1
    expect(horizontallyScrollable, `unexpected horizontal overflow at ${width}px (${dimensions.scrollWidth}px / ${dimensions.clientWidth}px; minimum ${dimensions.minimumTableWidth}px)`).toBe(shouldScroll)
    const originalActionBox = (await actionCell.boundingBox())!
    const controlsCell = row.locator('.m2-channel-controls-cell')
    await expect(controlsCell).toHaveCount(1)
    const orderCell = controlsCell.locator('.m2-channel-control-slot--order')
    const dragHandle = row.getByRole('button', { name: /调整 .* 的顺序/ })
    const orderBox = (await orderCell.boundingBox())!
    const dragBox = (await dragHandle.boundingBox())!
    expect(Math.abs((dragBox.x + dragBox.width / 2) - (orderBox.x + orderBox.width / 2))).toBeLessThan(1)
    const opticalGaps = await controlsCell.evaluate(cell => {
      const rail = cell.querySelector<HTMLElement>('.m2-channel-control-rail')!
      const svg = rail.querySelector<SVGSVGElement>('.m2-channel-drag-handle svg')!
      const checkbox = rail.querySelector<HTMLElement>('.m2-table-checkbox > span')!
      const railBox = rail.getBoundingClientRect()
      const svgBox = svg.getBoundingClientRect()
      const checkboxBox = checkbox.getBoundingClientRect()
      const scale = svgBox.width / svg.viewBox.baseVal.width
      const stroke = Number(svg.getAttribute('stroke-width')) * scale / 2
      const circles = [...svg.querySelectorAll('circle')]
      const iconLeft = svgBox.left + Math.min(...circles.map(circle => (Number(circle.getAttribute('cx')) - Number(circle.getAttribute('r'))) * scale)) - stroke
      const iconRight = svgBox.left + Math.max(...circles.map(circle => (Number(circle.getAttribute('cx')) + Number(circle.getAttribute('r'))) * scale)) + stroke
      return { outside: iconLeft - railBox.left, between: checkboxBox.left - iconRight }
    })
    expect(Math.abs(opticalGaps.outside - opticalGaps.between)).toBeLessThan(2)
    expect(await dragHandle.isDisabled()).toBe(false)
    const idleHandleColor = await dragHandle.evaluate(el => getComputedStyle(el).color)
    await dragHandle.hover()
    await expect.poll(() => dragHandle.evaluate(el => getComputedStyle(el).color)).not.toBe(idleHandleColor)
    const hoverStyle = await dragHandle.evaluate(el => ({ hovered: el.matches(':hover'), button: getComputedStyle(el).color, icon: getComputedStyle(el.querySelector('svg')!).color }))
    expect(hoverStyle.hovered).toBe(true)
    expect(hoverStyle.icon).not.toBe(idleHandleColor)
    expect(await dragHandle.evaluate(el => getComputedStyle(el).backgroundColor)).toBe('rgba(0, 0, 0, 0)')
    for (const fraction of horizontallyScrollable ? [0, .5, 1] : [0]) {
      await table.evaluate((el, fraction) => { el.scrollLeft = (el.scrollWidth - el.clientWidth) * fraction }, fraction)
      await expect(status).toBeInViewport()
      await expect(edit).toBeInViewport()
      await expect(more).toBeInViewport()
      const original = (await edit.boundingBox())!
      await edit.hover()
      const switchBox = (await status.boundingBox())!
      const editBox = (await edit.boundingBox())!
      const moreBox = (await more.boundingBox())!
      const actionBox = (await actionCell.boundingBox())!
      const tableBox = (await table.boundingBox())!
      expect(switchBox.x + switchBox.width).toBeLessThan(editBox.x)
      expect(editBox.x + editBox.width).toBeLessThan(moreBox.x)
      expect(editBox.x).toBeCloseTo(original.x, 0)
      expect(editBox.y).toBeCloseTo(original.y, 0)
      expect(editBox.width).toBeCloseTo(original.width, 2)
      expect(editBox.height).toBeCloseTo(original.height, 2)
      expect(Math.abs(actionBox.x - originalActionBox.x)).toBeLessThan(1)
      expect(Math.abs(actionBox.x + actionBox.width - tableBox.x - tableBox.width)).toBeLessThan(1)
      await expect.poll(() => row.evaluate(el => {
        const colors = [el, el.querySelector('.m2-channel-actions-cell')!].map(cell => getComputedStyle(cell).backgroundColor)
        return { visible: colors[0] !== 'rgba(0, 0, 0, 0)', uniform: new Set(colors).size === 1 }
      })).toEqual({ visible: true, uniform: true })
      expect(await row.evaluate(el => el.getBoundingClientRect().height)).toBe(68)
      expect(await table.evaluate(el => el.scrollWidth <= el.clientWidth + 1)).toBe(!horizontallyScrollable)
      // Hit testing catches controls covered by another table cell.
      for (const control of [status, edit, more]) {
        const hit = await control.evaluate(el => {
          const rect = el.getBoundingClientRect()
          const target = document.elementFromPoint(rect.x + rect.width / 2, rect.y + rect.height / 2)
          return !!target && el.contains(target)
        })
        expect(hit, `viewport ${width}, scroll fraction ${fraction}, control ${await control.getAttribute('aria-label')}`).toBe(true)
      }
    }
    await noOverflow(page)
  }
})

test('拖动顺序在启停、筛选、刷新和重新登录后保持', async ({ page }, info) => {
  const first = channel(channelID, '渠道 A')
  const second = { ...channel(secondChannelID, '渠道 B'), updated_at: '2026-10-12T12:00:00Z' }
  const third = channel(createdChannelID, '渠道 C')
  const mock = await operatorMock(page, { channels: [first, second, third] })
  await openChannels(page)
  const rows = page.locator('.m2-channel-row')
  const ids = () => rows.evaluateAll(elements => elements.map(element => element.getAttribute('data-channel-id')))
  await expect.poll(ids).toEqual([channelID, secondChannelID, createdChannelID])
  const handle = page.getByRole('button', { name: '调整 渠道 B 的顺序', exact: true })
  const start = (await handle.boundingBox())!
  const destination = (await rows.first().boundingBox())!
  await page.mouse.move(start.x + start.width / 2, start.y + start.height / 2)
  await page.mouse.down()
  await page.mouse.move(destination.x + 20, destination.y + 5, { steps: 6 })
  // A noninteractive floating copy follows the pointer while rows make space.
  await expect(rows.first()).toHaveAttribute('data-drop-placement', 'before')
  const preview = page.locator('.m2-channel-drag-preview')
  await expect(preview).toBeVisible()
  await expect(preview).toHaveAttribute('aria-hidden', 'true')
  await expect(preview).toHaveAttribute('inert', '')
  await expect(preview).toContainText('渠道 B')
  await expect.poll(async () => (await rows.first().boundingBox())!.y).toBeGreaterThan(destination.y + 20)
  await expect(handle).toBeFocused()
  expect(await preview.evaluate(el => getComputedStyle(el).pointerEvents)).toBe('none')
  expect(await preview.evaluate(el => getComputedStyle(el).boxShadow)).not.toBe('none')
  expect(await handle.evaluate(el => getComputedStyle(el).outlineWidth)).toBe('0px')
  // Full-page screenshots can resize a mobile viewport, which cancels a drag.
  await page.screenshot({ path: `../output/playwright/channel-drag-table-${info.project.name}.png`, fullPage: false })
  await expect.poll(ids).toEqual([channelID, secondChannelID, createdChannelID])
  await page.mouse.up()
  const expected = [secondChannelID, channelID, createdChannelID]
  await expect.poll(ids).toEqual(expected)
  await expect(preview).toHaveCount(0)
  await expect(page.locator('body')).not.toHaveAttribute('data-channel-dragging')
  expect(await rows.evaluateAll(nodes => nodes.every(node => !(node as HTMLElement).style.transform))).toBe(true)
  await page.getByRole('switch', { name: '渠道 A 停用', exact: true }).click()
  await expect(page.getByRole('switch', { name: '渠道 A 启用', exact: true })).toBeVisible()
  await expect.poll(ids).toEqual(expected)
  await page.getByRole('textbox', { name: '筛选已加载渠道' }).fill('渠道 A')
  await expect(rows).toHaveCount(1)
  await page.getByRole('textbox', { name: '筛选已加载渠道' }).fill('')
  await expect.poll(ids).toEqual(expected)
  // Simulate the service changing its response order during a refresh.
  mock.channels.reverse()
  await page.getByRole('button', { name: '刷新', exact: true }).click()
  await expect.poll(ids).toEqual(expected)
  await page.reload()
  await expect.poll(ids).toEqual(expected)
  if ((page.viewportSize()?.width ?? 1440) <= 800) await page.getByRole('button', { name: '打开导航', exact: true }).click()
  await page.getByRole('button', { name: '退出登录', exact: true }).click()
  await connect(page)
  await expect.poll(ids).toEqual(expected)
  await noStoredSecrets(page)
  expect(mock.requests.filter(request => request.method !== 'GET')).toHaveLength(1)
})

test('排序支持键盘，取消拖动不会保存新位置', async ({ page }) => {
  await operatorMock(page, { channels: [channel(channelID, '渠道 A'), channel(secondChannelID, '渠道 B')] })
  await openChannels(page)
  const rows = page.locator('.m2-channel-row')
  const ids = () => rows.evaluateAll(elements => elements.map(element => element.getAttribute('data-channel-id')))
  const handle = page.getByRole('button', { name: '调整 渠道 A 的顺序', exact: true })
  await handle.focus()
  await page.keyboard.press('ArrowDown')
  await expect.poll(ids).toEqual([secondChannelID, channelID])
  await expect(handle).toBeFocused()
  const start = (await handle.boundingBox())!
  const destination = (await rows.first().boundingBox())!
  await page.mouse.move(start.x + start.width / 2, start.y + start.height / 2)
  await page.mouse.down()
  await page.mouse.move(destination.x + 20, destination.y + 5, { steps: 6 })
  await page.keyboard.press('Escape')
  await page.mouse.up()
  await expect.poll(ids).toEqual([secondChannelID, channelID])
  await expect(page.locator('[data-drop-placement]')).toHaveCount(0)
  await expect(page.locator('.m2-channel-drag-preview')).toHaveCount(0)
  await page.mouse.move(start.x + start.width / 2, start.y + start.height / 2)
  await page.mouse.down()
  await page.mouse.move(destination.x + 20, destination.y + 5, { steps: 6 })
  await expect(rows.first()).toHaveAttribute('data-drop-placement', 'before')
  await page.mouse.move(start.x + start.width / 2, start.y + start.height / 2, { steps: 6 })
  await page.mouse.up()
  await expect.poll(ids).toEqual([secondChannelID, channelID])
  await expect(page.locator('[data-drop-placement]')).toHaveCount(0)
})

test('轻点手柄与拖出列表不改变顺序，减少动态效果仍能拖动', async ({ page }) => {
  await page.emulateMedia({ reducedMotion: 'reduce' })
  const mock = await operatorMock(page, { channels: [channel(channelID, '渠道 A'), channel(secondChannelID, '渠道 B')] })
  await openChannels(page)
  const rows = page.locator('.m2-channel-row')
  const ids = () => rows.evaluateAll(elements => elements.map(element => element.getAttribute('data-channel-id')))
  const handle = page.getByRole('button', { name: '调整 渠道 B 的顺序', exact: true })
  const start = (await handle.boundingBox())!
  const destination = (await rows.first().boundingBox())!
  await page.mouse.move(start.x + start.width / 2, start.y + start.height / 2)
  await page.mouse.down()
  await page.mouse.move(start.x + start.width / 2 + 2, start.y + start.height / 2 + 1)
  await expect(page.locator('.m2-channel-drag-preview')).toHaveCount(0)
  await page.mouse.up()
  await expect.poll(ids).toEqual([channelID, secondChannelID])
  await page.mouse.down()
  await page.mouse.move(destination.x + 20, destination.y + 5, { steps: 6 })
  await expect(page.locator('.m2-channel-drag-preview')).toBeVisible()
  expect(await rows.evaluateAll(nodes => nodes.every(node => parseFloat(getComputedStyle(node).transitionDuration) <= .001))).toBe(true)
  const tableBody = (await page.locator('.m2-channel-directory .m2-channel-resource-table tbody').boundingBox())!
  await page.mouse.move(start.x + start.width / 2, tableBody.y + tableBody.height + 80, { steps: 4 })
  await expect(page.locator('.m2-channel-drag-preview')).toHaveAttribute('data-drop-valid', 'false')
  await page.mouse.up()
  await expect(page.locator('.m2-channel-drag-preview')).toHaveCount(0)
  await expect.poll(ids).toEqual([channelID, secondChannelID])
  await expect(page.locator('body')).not.toHaveAttribute('data-channel-dragging')
  expect(mock.requests.filter(request => request.method !== 'GET')).toHaveLength(0)
})

test('长表格边缘滚动后按指针位置落位，筛选变化会清理拖动状态', async ({ page }) => {
  const channels = Array.from({ length: 18 }, (_, index) => channel(`chn_${String(index + 1).padStart(26, '0')}`, `滚动渠道 ${index + 1}`))
  await operatorMock(page, { channels })
  await openChannels(page)
  const rows = page.locator('.m2-channel-row')
  const scrollport = page.locator('.m2-channel-resource-table .m2-table-wrap')
  const scrollTop = () => scrollport.evaluate(element => element.scrollTop)
  const ids = () => rows.evaluateAll(elements => elements.map(element => element.getAttribute('data-channel-id')))
  const handle = page.getByRole('button', { name: '调整 滚动渠道 1 的顺序', exact: true })
  const start = (await handle.boundingBox())!
  const viewport = page.viewportSize()!
  await page.mouse.move(start.x + start.width / 2, start.y + start.height / 2)
  await page.mouse.down()
  await page.mouse.move(start.x + start.width / 2, viewport.height - 8, { steps: 12 })
  await expect(page.locator('.m2-channel-drag-preview')).toBeVisible()
  await expect.poll(scrollTop).toBeGreaterThan(80)
  await page.keyboard.press('Escape')
  await page.mouse.up()
  await expect(page.locator('.m2-channel-drag-preview')).toHaveCount(0)
  await expect.poll(ids).toEqual(channels.map(channel => channel.id))
  await scrollport.evaluate(element => element.scrollTo({ top: 0 }))
  const commitPosition = (await handle.boundingBox())!
  await page.mouse.move(commitPosition.x + commitPosition.width / 2, commitPosition.y + commitPosition.height / 2)
  await page.mouse.down()
  await page.mouse.move(commitPosition.x + commitPosition.width / 2, viewport.height - 8, { steps: 12 })
  await expect.poll(scrollTop).toBeGreaterThan(80)
  await expect.poll(() => scrollport.evaluate(element => element.scrollTop >= element.scrollHeight - element.clientHeight - 1)).toBe(true)
  const tableBody = (await page.locator('.m2-channel-directory .m2-channel-resource-table tbody').boundingBox())!
  await page.mouse.move(commitPosition.x + commitPosition.width / 2, tableBody.y + tableBody.height - 2, { steps: 3 })
  await expect(rows.last()).toHaveAttribute('data-drop-placement', 'after')
  await page.mouse.up()
  const reordered = [...channels.slice(1), channels[0]].map(channel => channel.id)
  await expect.poll(ids).toEqual(reordered)
  await expect(page.locator('.m2-channel-drag-preview')).toHaveCount(0)
  await scrollport.evaluate(element => element.scrollTo({ top: 0 }))
  const filterHandle = page.getByRole('button', { name: '调整 滚动渠道 2 的顺序', exact: true })
  const position = (await filterHandle.boundingBox())!
  await page.mouse.move(position.x + position.width / 2, position.y + position.height / 2)
  await page.mouse.down()
  await page.mouse.move(position.x + position.width / 2, position.y + position.height / 2 + 30, { steps: 4 })
  await expect(page.locator('.m2-channel-drag-preview')).toBeVisible()
  await page.getByRole('textbox', { name: '筛选已加载渠道' }).fill('滚动渠道 18')
  await expect(rows).toHaveCount(1)
  await expect(page.locator('.m2-channel-drag-preview')).toHaveCount(0)
  await expect(page.locator('body')).not.toHaveAttribute('data-channel-dragging')
  await page.mouse.up()
})

test('触屏手柄可拖动窄屏表格行，系统取消手势不会保存排序', async ({ page }, info) => {
  test.skip(!info.project.use.hasTouch, '使用触屏设备验证真实触摸手势')
  await operatorMock(page, { channels: [channel(channelID, '渠道 A'), channel(secondChannelID, '渠道 B')] })
  await openChannels(page)
  await expect(page.locator('.m2-channel-resource-table .m2-table-wrap')).toBeVisible()
  await expect(page.getByRole('list', { name: '上游渠道卡片列表', exact: true })).toHaveCount(0)
  const rows = page.locator('.m2-channel-row')
  const ids = () => rows.evaluateAll(elements => elements.map(element => element.getAttribute('data-channel-id')))
  const handle = page.getByRole('button', { name: '调整 渠道 B 的顺序', exact: true })
  const start = (await handle.boundingBox())!
  const destination = (await rows.first().boundingBox())!
  const cdp = await page.context().newCDPSession(page)
  async function lift() {
    await cdp.send('Input.dispatchTouchEvent', { type: 'touchStart', touchPoints: [{ x: start.x + start.width / 2, y: start.y + start.height / 2 }] })
    await cdp.send('Input.dispatchTouchEvent', { type: 'touchMove', touchPoints: [{ x: destination.x + 20, y: destination.y + 5 }] })
    await expect(page.locator('.m2-channel-drag-preview')).toBeVisible()
  }
  await lift()
  await cdp.send('Input.dispatchTouchEvent', { type: 'touchCancel', touchPoints: [] })
  await expect(page.locator('.m2-channel-drag-preview')).toHaveCount(0)
  await expect.poll(ids).toEqual([channelID, secondChannelID])
  await lift()
  await cdp.send('Input.dispatchTouchEvent', { type: 'touchEnd', touchPoints: [] })
  await expect.poll(ids).toEqual([secondChannelID, channelID])
  await expect(page.locator('.m2-channel-drag-preview')).toHaveCount(0)
  await cdp.detach()
})

test('渠道列表状态按钮直接启停并使用最新配置版本', async ({ page }, info) => {
  const mock = await operatorMock(page)
  await openChannels(page)
  const row = page.locator('.m2-channel-row').first()

  await row.getByRole('switch', { name: '已配置 OpenAI 渠道 停用' }).click()
  await expect(row.getByRole('switch', { name: '已配置 OpenAI 渠道 启用' })).toBeVisible()
  await expect(row.getByRole('switch')).not.toBeChecked()
  const toast = page.locator('.m2-toast')
  await expect(toast).toContainText('已停用「已配置 OpenAI 渠道」。')
  await expect.poll(() => toast.evaluate(element => {
    const bounds = element.getBoundingClientRect()
    return { centered: Math.abs(bounds.x + bounds.width / 2 - innerWidth / 2) < 2, aboveContent: bounds.top >= 12 && bounds.bottom < 120, fits: bounds.left >= 16 && bounds.right <= innerWidth - 16, radius: getComputedStyle(element).borderRadius }
  })).toEqual({ centered: true, aboveContent: true, fits: true, radius: '14px' })
  await page.screenshot({ path: `../output/playwright/feedback-toast-${info.project.name}.png`, animations: 'disabled' })
  await toast.getByRole('button', { name: '关闭提示', exact: true }).click()
  await expect(toast).toBeHidden()

  await row.getByRole('switch', { name: '已配置 OpenAI 渠道 启用' }).click()
  await expect(row.getByRole('switch', { name: '已配置 OpenAI 渠道 停用' })).toBeVisible()
  await expect(row.getByRole('switch')).toBeChecked()
  await expect(toast).toContainText('已启用「已配置 OpenAI 渠道」。')
  if (info.project.name === 'desktop') {
    await toast.hover()
    await page.waitForTimeout(3500)
    await expect(toast).toBeVisible()
  }
  await page.mouse.move(1, 1)
  await expect(toast).toBeHidden({ timeout: 6000 })

  const statusWrites = mock.requests.filter(request => request.method === 'PATCH' && request.path.endsWith('/status'))
  expect(statusWrites).toHaveLength(2)
  expect(statusWrites[0].path).toBe(`/operator/v1/tenants/${tenantID}/channels/${channelID}/status`)
  expect(statusWrites[0].body).toContain(`"status":"DISABLED","expected_version":${exactVersion}`)
  expect(statusWrites[1].body).toContain(`"status":"ACTIVE","expected_version":${BigInt(exactVersion) + 1n}`)
})

for (const dirty of [false, true]) {
  test(`Toast 点击、展开和关闭不会关闭${dirty ? '有草稿的' : '未修改的'}渠道抽屉`, async ({ page }, info) => {
    const mock = await operatorMock(page)
    await openChannels(page)
    const row = page.locator('.m2-channel-row').first()
    for (let index = 1; index <= 3; index++) {
      await row.getByRole('switch').click()
      await expect(page.locator('.m2-toast')).toHaveCount(index)
    }
    await row.getByRole('button', { name: '编辑渠道 已配置 OpenAI 渠道', exact: true }).click()
    const drawer = page.getByRole('dialog', { name: '已配置 OpenAI 渠道', exact: true })
    await expect(drawer).toBeVisible()
    await expect(page).toHaveURL(new RegExp(`channel=${channelID}`))
    if (dirty) await drawer.getByLabel('渠道名称', { exact: true }).fill('未保存的渠道名称')
    const interact = (target: Locator) => info.project.name === 'mobile' ? target.tap() : target.click()
    const assertEditor = async () => {
      await expect(page.getByRole('alertdialog')).toHaveCount(0)
      await expect(drawer).toBeVisible()
      await expect(drawer.getByLabel('渠道名称', { exact: true })).toHaveValue(dirty ? '未保存的渠道名称' : '已配置 OpenAI 渠道')
      await expect(page).toHaveURL(new RegExp(`channel=${channelID}`))
    }
    await interact(page.locator('.m2-toast-message').first())
    await assertEditor()
    await interact(page.locator('.m2-toast-toggle'))
    await assertEditor()
    for (let remaining = 2; remaining >= 0; remaining--) {
      await interact(page.locator('.m2-toast button[aria-label="关闭提示"]').first())
      await expect(page.locator('.m2-toast')).toHaveCount(remaining)
      await assertEditor()
    }
    // Toast protection must not disable intentional backdrop/close-button dismissal.
    if (info.project.name === 'desktop') await page.mouse.click(20, 200)
    else await drawer.getByRole('button', { name: '关闭', exact: true }).tap()
    if (dirty) {
      const confirm = page.getByRole('alertdialog', { name: '放弃未保存的内容？', exact: true })
      await expect(confirm).toBeVisible()
      await confirm.getByRole('button', { name: '继续填写', exact: true }).click()
      await assertEditor()
      await drawer.getByRole('button', { name: '关闭', exact: true }).click()
      await confirm.getByRole('button', { name: '放弃更改', exact: true }).click()
    }
    await expect(drawer).toHaveCount(0)
    expect(mock.requests.filter(request => request.method === 'PATCH')).toHaveLength(3)
  })
}

test('多个渠道共享一次批量运行状态查询，筛选不会增加查询', async ({ page }) => {
  const mock = await operatorMock(page, { channels: [channel(), { ...channel(secondChannelID, '备用渠道'), max_remote_operations: 32 }], runtime: { in_flight: 3 } })
  await openChannels(page)
  await expect(page.getByLabel('已配置 OpenAI 渠道 渠道并发 3', { exact: true })).toBeVisible()
  await expect(page.getByLabel('备用渠道 渠道并发 3', { exact: true })).toBeVisible()
  await page.getByLabel(/筛选已加载渠道|搜索渠道/).filter({ visible: true }).fill('备用')
  await expect(page.locator('.m2-channel-row')).toHaveCount(1)
  const runtimeRequests = mock.requests.filter(request => request.method === 'GET' && request.path.endsWith('/runtime'))
  expect(runtimeRequests).toHaveLength(1)
  expect(runtimeRequests[0].path).toBe(`/operator/v1/tenants/${tenantID}/channels/runtime`)
  expect(new URL(runtimeRequests[0].url).searchParams.get('channel_ids')).toBe([channelID, secondChannelID].sort().join(','))
})

test('列表每五秒只轮询一次批量并发查询', async ({ page }) => {
  await page.clock.install()
  const mock = await operatorMock(page, { channels: [channel(), channel(secondChannelID, '备用渠道')], runtime: { in_flight: 3 } })
  await openChannels(page)
  await expect(page.getByLabel('备用渠道 渠道并发 3', { exact: true })).toBeVisible()
  expect(mock.requests.filter(request => request.path.endsWith('/runtime'))).toHaveLength(1)
  await page.clock.fastForward(5000)
  await expect.poll(() => mock.requests.filter(request => request.path.endsWith('/runtime')).length).toBe(2)
  await expect(page.getByLabel('备用渠道 渠道并发 3', { exact: true })).toBeVisible()
})

test('超过一百个已加载渠道顺序分批查询并发', async ({ page }) => {
  const channels = Array.from({ length: 101 }, (_, index) => channel(`chn_${String(index).padStart(26, '0')}`, `渠道 ${index}`))
  const batches: string[][] = []
  let active = 0
  let maxActive = 0
  await operatorMock(page, { channels, handle: async (route, url, request) => {
    if (request.method !== 'GET' || !request.path.endsWith('/channels/runtime')) return false
    const ids = (url.searchParams.get('channel_ids') ?? '').split(',')
    batches.push(ids)
    active += 1
    maxActive = Math.max(maxActive, active)
    await new Promise(resolve => setTimeout(resolve, 50))
    await json(route, { data: ids.map(channel_id => ({ channel_id, in_flight: 0, limit: 20, available: 20, captured_at: now })) })
    active -= 1
    return true
  } })
  await openChannels(page)
  await expect.poll(() => batches.length, { timeout: 10_000 }).toBe(2)
  await expect(page.getByLabel('渠道 100 渠道并发 0', { exact: true })).toBeVisible({ timeout: 10_000 })
  expect(batches.map(batch => batch.length)).toEqual([100, 1])
  expect(batches.flat()).toEqual(channels.map(channel => channel.id).sort())
  expect(maxActive).toBe(1)
})

test('渠道运行状态加载时不伪造 0 / limit', async ({ page }) => {
  let release!: () => void
  const responseReady = new Promise<void>(resolve => { release = resolve })
  await operatorMock(page, { runtime: { in_flight: 3 }, handle: async (_route, _url, request) => {
    if (request.path.endsWith('/channels/runtime')) await responseReady
    return false
  } })
  await page.goto('/channels')
  await connect(page)
  const cell = page.locator('.m2-channel-row').first().locator('.m2-channel-runtime-cell')
  try {
    await expect(cell).toHaveText('/ 不限读取中')
    await expect(cell.locator('strong')).toHaveCount(0)
  } finally { release() }
  await expect(cell).toHaveText('3/ 不限')
})

test('渠道运行状态不可用时显示明确状态而不是默认并发', async ({ page }) => {
  await operatorMock(page, { runtime: { status: 503 } })
  await openChannels(page)
  const cell = page.locator('.m2-channel-row').first().locator('.m2-channel-runtime-cell')
  await expect(cell).toHaveText('—/ 不限投影未就绪')
  await expect(cell).toHaveAttribute('aria-label', /暂不可用/)
})

test('渠道运行状态刷新失败时保留最近值并标记过期', async ({ page }) => {
  const mock = await operatorMock(page, { channels: [channel(), { ...channel(secondChannelID, '备用渠道'), max_remote_operations: 32 }], runtime: { in_flight: 3 } })
  await openChannels(page)
  const cell = page.locator('.m2-channel-row').first().locator('.m2-channel-runtime-cell')
  await expect(cell).toHaveText('3/ 不限')
  mock.failRuntime()
  await page.getByRole('button', { name: '刷新', exact: true }).click()
  await expect(cell).toContainText('数据已过期')
  await expect(cell).toContainText('3')
  await expect(page.getByLabel('备用渠道 渠道并发数据已过期，最近值 3', { exact: true })).toBeVisible()
  expect(mock.requests.filter(request => request.path.endsWith('/runtime'))).toHaveLength(2)
})

test('已加载渠道变化且批量读取失败时保留原渠道快照，新渠道显示未就绪', async ({ page }) => {
  const mock = await operatorMock(page, { runtime: { in_flight: 3 } })
  await openChannels(page)
  await expect(page.getByLabel('已配置 OpenAI 渠道 渠道并发 3', { exact: true })).toBeVisible()
  mock.channels.push({ ...channel(secondChannelID, '新增备用渠道'), max_remote_operations: 32 })
  mock.failRuntime()
  await page.getByRole('button', { name: '刷新', exact: true }).click()
  await expect(page.getByLabel('已配置 OpenAI 渠道 渠道并发数据已过期，最近值 3', { exact: true })).toBeVisible()
  await expect(page.getByLabel('新增备用渠道 渠道并发 暂不可用', { exact: true })).toBeVisible()
})

test('渠道运行状态响应时间戳异常时显示不可用', async ({ page }) => {
  await operatorMock(page, { runtime: { malformed: true } })
  await openChannels(page)
  const cell = page.locator('.m2-channel-row').first().locator('.m2-channel-runtime-cell')
  await expect(cell).toHaveText('—/ 不限投影未就绪')
})

test('首个凭据与渠道一起提交，直接在同一抽屉配置模型', async ({ page }, info) => {
  const mock = await operatorMock(page)
  await openChannels(page)
  await page.getByRole('button', { name: '新增渠道', exact: true }).click()
  const drawer = page.getByRole('dialog', { name: '新增渠道', exact: true })
  await drawer.getByLabel('渠道名称', { exact: true }).filter({ visible: true }).fill('一次配置渠道')
  await drawer.getByLabel('上游 Key', { exact: true }).filter({ visible: true }).fill(upstreamSecret)
  await expect(drawer.getByRole('button', { name: '添加请求头', exact: true })).toHaveCount(0)
  await expect(drawer.getByRole('region', { name: '自定义请求头', exact: true })).toHaveCount(0)
  await drawer.getByRole('button', { name: '新增渠道', exact: true }).click()
  await expect(page.getByRole('region', { name: '渠道模型配置', exact: true })).toBeVisible()
  await expect(page.getByRole('dialog')).toHaveCount(1)
  const writes = mock.requests.filter(request => request.method === 'POST')
  expect(writes).toHaveLength(1)
  expect(writes[0].path).toBe(`/operator/v1/tenants/${tenantID}/channels`)
  const { initial_credential: initial } = JSON.parse(writes[0].body)
  expect(initial.name).toBe('default')
  expect(initial.secret).toBe(upstreamSecret)
  expect(mock.channels.at(-1)).not.toHaveProperty('initial_credential')
  await page.getByRole('button', { name: '基本设置', exact: true }).click()
  const settings = page.getByRole('dialog', { name: '一次配置渠道', exact: true })
  await expect(settings.getByRole('region', { name: '渠道认证', exact: true })).toBeVisible()
  await expect(settings.getByRole('button', { name: '添加请求头', exact: true })).toHaveCount(0)
  await expect(settings.getByRole('region', { name: '自定义请求头', exact: true })).toHaveCount(0)
  await expect(settings.getByLabel('上游 Key', { exact: true })).toHaveValue('')
  await expect(settings).not.toContainText(upstreamSecret)
  await page.screenshot({ path: `../output/playwright/channel-auth-only-${info.project.name}.png`, animations: 'disabled' })
  await noStoredSecrets(page)
  await noOverflow(page)
})

test('渠道和首个凭据提交被拒绝时清空秘密，不追加单独凭据写入', async ({ page }) => {
  const mock = await operatorMock(page, { handle: async (route, _url, request) => {
    if (request.method === 'POST' && request.path.endsWith('/channels')) {
      await failure(route, 400, 'invalid_request', 'Invalid initial credential')
      return true
    }
  } })
  await openChannels(page)
  await page.getByRole('button', { name: '新增渠道', exact: true }).click()
  const drawer = page.getByRole('dialog', { name: '新增渠道', exact: true })
  await drawer.getByLabel('渠道名称', { exact: true }).filter({ visible: true }).fill('拒绝保存渠道')
  await drawer.getByLabel('上游 Key', { exact: true }).filter({ visible: true }).fill(upstreamSecret)
  await drawer.getByRole('button', { name: '新增渠道', exact: true }).click()
  await expect(drawer.getByText('渠道或凭据未通过校验，均未保存。请核对字段并重新填写凭据。')).toBeVisible()
  await expect(drawer.getByLabel('上游 Key', { exact: true }).filter({ visible: true })).toHaveValue('')
  await expect(drawer.getByLabel('渠道名称', { exact: true }).filter({ visible: true })).toHaveValue('拒绝保存渠道')
  expect(mock.requests.filter(request => request.method === 'POST')).toHaveLength(1)
  expect(mock.channels).toHaveLength(1)
  expect(mock.credentials).toHaveLength(0)
  await noStoredSecrets(page)
})

test('渠道编辑始终复用一个右侧抽屉，取消返回当前渠道', async ({ page }, info) => {
  await operatorMock(page)
  await openChannels(page)
  await page.getByRole('button', { name: '新增渠道', exact: true }).click()
  await expect(page.locator('[role="dialog"]')).toHaveCount(1)
  await expect(page.getByRole('dialog')).toHaveClass(/m2-sheet/)
  await page.screenshot({ path: `../output/playwright/channel-workspace-${info.project.name}-create.png`, fullPage: true, animations: 'disabled' })
  await page.getByRole('button', { name: '取消', exact: true }).click()
  await page.getByRole('button', { name: '已配置 OpenAI 渠道', exact: true }).click()
  await expect(page.locator('[role="dialog"]')).toHaveCount(1)
  await expect(page.getByRole('dialog')).toHaveAccessibleName('已配置 OpenAI 渠道')
  await expect(page.getByRole('dialog').locator('details')).toHaveCount(0)
  await page.screenshot({ path: `../output/playwright/channel-workspace-${info.project.name}-connection.png`, fullPage: true, animations: 'disabled' })
  await expect(page.getByRole('dialog').getByLabel('渠道并发上限', { exact: true })).toBeVisible()
  await expect(page.getByRole('dialog').getByRole('button', { name: '填入官方地址', exact: true })).toHaveCount(0)
  await expect(page.getByRole('dialog').getByLabel('上游地址', { exact: true })).toBeVisible()
  await expect(page.getByRole('dialog')).toHaveAccessibleName('已配置 OpenAI 渠道')
  await page.getByRole('button', { name: '基本设置', exact: true }).click()
  await expect(page.getByRole('dialog').getByRole('region', { name: '渠道认证', exact: true })).toBeVisible()
  await expect(page.getByRole('dialog').getByLabel('上游 Key', { exact: true })).toBeVisible()
  await page.screenshot({ path: `../output/playwright/channel-workspace-${info.project.name}-credential.png`, fullPage: true, animations: 'disabled' })
  await page.getByRole('button', { name: '关闭', exact: true }).click()
  await expect(page.getByRole('dialog')).toHaveCount(0)
  await noOverflow(page)
})

test('渠道抽屉可切换全部协议插件并保存迁移协议', async ({ page }) => {
  const mock = await operatorMock(page, { handle: async (route, _url, request) => {
    if (request.method !== 'PATCH' || !request.path.endsWith(`/channels/${channelID}`)) return false
    const body = JSON.parse(request.body)
    expect(body.protocol).toBe('GEMINI')
    expect(body.adapter_revision).toBe('gemini/images/v1')
    await json(route, { ...channel(), protocol: body.protocol, adapter_revision: body.adapter_revision, config_version: '9007199254740994' })
    return true
  } })
  await openChannels(page)
  await page.getByRole('button', { name: '已配置 OpenAI 渠道', exact: true }).click()
  const select = page.getByRole('combobox', { name: '渠道协议插件', exact: true })
  await select.click()
  await expect(page.getByRole('option', { name: 'Gemini 图片上游 · images/v1', exact: true })).toHaveCount(1)
  await page.getByRole('option', { name: 'Gemini 图片上游 · images/v1', exact: true }).click()
  await expect(select).toContainText('Gemini 图片上游 · images/v1')
  await expect(page.locator('.m2-channel-migration-note')).toHaveText('已选择 Gemini 图片上游 · images/v1。请确认上游地址和 Key 与插件匹配。')
  await page.getByLabel('上游 Key', { exact: true }).filter({ visible: true }).fill('gemini-test-key')
  await page.getByRole('button', { name: '保存设置', exact: true }).click()
  await expect(page.getByRole('dialog')).toHaveCount(0)
  expect(mock.requests.filter(request => request.method === 'PATCH')).toHaveLength(1)
})

for (const replaceKey of [false, true]) test(`兼容渠道插件切换${replaceKey ? '保留新 Key 草稿并版本化替换' : '留空保留已配置 Key'}`, async ({ page }) => {
  const stored = { ...channel(), adapter_revision: 'openai/images/v1' }
  const previous = { ...credential(), channel_id: channelID }
  const mock = await operatorMock(page, { channels: [stored], credentials: [previous], handle: async (route, _url, request) => {
    if (request.method !== 'PATCH' || !request.path.endsWith(`/channels/${channelID}`)) return false
    const body = parseOperatorJSON<Record<string, unknown>>(request.body)
    expect(body).toMatchObject({ protocol: 'GEMINI', adapter_revision: 'gemini/images/v1', expected_version: exactVersion })
    if (replaceKey) expect(body.credential).toMatchObject({ secret: upstreamSecret, replaces_credential_id: credentialID, expected_version: exactVersion })
    else expect(body).not.toHaveProperty('credential')
    Object.assign(stored, { protocol: 'GEMINI', adapter_revision: 'gemini/images/v1', config_version: String(BigInt(exactVersion) + 1n) })
    await json(route, stored)
    return true
  } })
  await page.goto(`/channels?channel=${channelID}`); await connect(page, true)
  const drawer = page.getByRole('dialog')
  const key = drawer.getByLabel('上游 Key', { exact: true })
  await expect(key).toHaveAttribute('placeholder', '已配置，留空保持不变')
  if (replaceKey) await key.fill(upstreamSecret)
  await drawer.getByRole('combobox', { name: '渠道协议插件', exact: true }).click()
  await page.getByRole('option', { name: 'Gemini 图片上游 · images/v1', exact: true }).click()
  await expect(key).toHaveValue(replaceKey ? upstreamSecret : '')
  await expect(key).toHaveAttribute('placeholder', '已配置，留空保持不变')
  await drawer.getByRole('button', { name: '保存设置', exact: true }).click()
  await expect(page.getByRole('dialog')).toHaveCount(0)
  await page.getByRole('button', { name: stored.name, exact: true }).click()
  await expect(key).toHaveValue('')
  expect(mock.requests.filter(request => request.method === 'PATCH')).toHaveLength(1)
  expect(mock.requests.some(request => request.path.includes('/credentials/') || request.method === 'POST')).toBe(false)
  await noStoredSecrets(page)
})

test('兼容渠道插件切换在新增渠道时保留 Key 草稿', async ({ page }) => {
  const mock = await operatorMock(page)
  await page.goto('/channels?new=1&plugin=openai&version=images%2Fv1'); await connect(page, true)
  const drawer = page.getByRole('dialog', { name: '新增渠道', exact: true })
  await drawer.getByLabel('渠道名称', { exact: true }).fill('兼容插件新渠道')
  await drawer.getByLabel('上游 Key', { exact: true }).fill(upstreamSecret)
  await drawer.getByRole('combobox', { name: '渠道协议插件', exact: true }).click()
  await page.getByRole('option', { name: 'Gemini 图片上游 · images/v1', exact: true }).click()
  await expect(drawer.getByLabel('上游 Key', { exact: true })).toHaveValue(upstreamSecret)
  await drawer.getByRole('button', { name: '新增渠道', exact: true }).click()
  await expect(page.getByRole('region', { name: '渠道模型配置', exact: true })).toBeVisible()
  const writes = mock.requests.filter(request => request.method === 'POST')
  expect(writes).toHaveLength(1)
  expect(JSON.parse(writes[0].body)).toMatchObject({ protocol: 'GEMINI', adapter_revision: 'gemini/images/v1', initial_credential: { secret: upstreamSecret } })
  await noStoredSecrets(page)
})

for (const profile of ['jimeng-images', 'firefly-images']) test(`CUSTOM 渠道插件切换至 ${profile} 要求完整凭据并版本化替换`, async ({ page }) => {
  const provider = (id: string) => ({
    ...plugin('OPENAI'), origin: 'trusted',
    manifest: { ...plugin('OPENAI').manifest, key: { kind: 'provider', id, version: '1.0.0' }, name: id, protocol_family: { id: `media2api/${id}`, name: id, author: 'Media2API', category: 'official' } },
    provider_binding: { protocol: 'CUSTOM', adapter_revision: `plugin/${id}/1.0.0` },
  })
  const original = provider('studio-images'), target = provider(profile)
  const stored = { ...channel(), protocol: 'CUSTOM', adapter_revision: original.provider_binding.adapter_revision }
  const previous = { ...credential(), channel_id: channelID }
  const mock = await operatorMock(page, { channels: [stored], credentials: [previous], handle: async (route, _url, request) => {
    if (request.path === '/operator/v1/plugins') {
      await json(route, { data: [original, target], scope: 'operator_process', snapshot_id: 'structured-providers' })
      return true
    }
    if (request.method !== 'PATCH' || !request.path.endsWith(`/channels/${channelID}`)) return false
    const body = parseOperatorJSON<Record<string, unknown>>(request.body)
    expect(body).toMatchObject({ adapter_revision: target.provider_binding.adapter_revision, expected_version: exactVersion })
    expect(body).not.toHaveProperty('protocol')
    const change = body.credential as { secret: string }
    expect(change).toMatchObject({ replaces_credential_id: credentialID, expected_version: exactVersion })
    expect(JSON.parse(change.secret)).toEqual(profile === 'jimeng-images'
      ? { access_key_id: 'test-access-id', secret_access_key: upstreamSecret }
      : { api_key: upstreamSecret, headers: { 'x-api-key': 'test-client-id' } })
    Object.assign(stored, { adapter_revision: target.provider_binding.adapter_revision, config_version: String(BigInt(exactVersion) + 1n) })
    await json(route, stored)
    return true
  } })
  await page.goto(`/channels?channel=${channelID}`); await connect(page, true)
  const drawer = page.getByRole('dialog')
  await expect(drawer.getByLabel('上游 Key', { exact: true })).toHaveAttribute('placeholder', '已配置，留空保持不变')
  await drawer.getByLabel('上游 Key', { exact: true }).fill('discard-incompatible-draft')
  await drawer.getByRole('combobox', { name: '渠道协议插件', exact: true }).click()
  await page.getByRole('option', { name: `${profile} · 1.0.0`, exact: true }).click()
  const first = drawer.getByLabel(profile === 'jimeng-images' ? 'Access Key ID' : 'Access Token', { exact: true })
  const second = drawer.getByLabel(profile === 'jimeng-images' ? 'Secret Access Key' : 'Adobe Client ID', { exact: true })
  await expect(first).toHaveValue('')
  await expect(second).toHaveValue('')
  await drawer.getByRole('button', { name: '保存设置', exact: true }).click()
  await expect(drawer.getByRole('alert')).toBeVisible()
  expect(mock.requests.filter(request => request.method === 'PATCH')).toHaveLength(0)
  await first.fill(profile === 'jimeng-images' ? 'test-access-id' : upstreamSecret)
  await drawer.getByRole('button', { name: '保存设置', exact: true }).click()
  await expect(drawer.getByRole('alert')).toContainText(profile === 'jimeng-images' ? 'Secret Access Key' : 'Client ID')
  expect(mock.requests.filter(request => request.method === 'PATCH')).toHaveLength(0)
  await second.fill(profile === 'jimeng-images' ? upstreamSecret : 'test-client-id')
  await drawer.getByRole('button', { name: '保存设置', exact: true }).click()
  await expect(page.getByRole('dialog')).toHaveCount(0)
  expect(mock.requests.filter(request => request.method === 'PATCH')).toHaveLength(1)
  expect(mock.requests.some(request => request.path.includes('/credentials/') || request.method === 'POST')).toBe(false)
  await noStoredSecrets(page)
})

test('渠道基本设置不再显示独立改用其他协议入口', async ({ page }) => {
  const mock = await operatorMock(page)
  await openChannels(page)
  await page.getByRole('button', { name: '已配置 OpenAI 渠道', exact: true }).click()
  await expect(page.getByRole('region', { name: '渠道基本设置', exact: true })).toBeVisible()
  await expect(page.getByRole('button', { name: '改用其他协议', exact: true })).toHaveCount(0)
  expect(mock.requests.filter(request => request.method !== 'GET')).toHaveLength(0)
})

test('未登录访问渠道转到独立登录页，没有假渠道或管理请求', async ({ page }) => {
  let calls = 0
  await page.route('**/operator/v1/**', async route => { calls++; await failure(route, 500, 'unexpected', 'Not connected') })
  await page.goto('/channels')
  await expect(page).toHaveURL(/\/login$/)
  await expect(page.getByRole('form', { name: '登录', exact: true })).toBeVisible()
  await expect(page.getByRole('navigation', { name: '主导航' })).toHaveCount(0)
  await expect(page.getByRole('button', { name: '新增渠道', exact: true })).toHaveCount(0)
  await expect(page.getByText(/演示 · 不保存|OpenAI 图片服务|Gemini 图片服务/)).toHaveCount(0)
  expect(calls).toBe(0)
  await noOverflow(page)
})

test('真实渠道按游标加载，筛选仅针对已加载项且列表不逐渠道读取凭据', async ({ page }) => {
  const cursors: (string | null)[] = []
  const mock = await operatorMock(page, { handle: async (route, url, request) => {
    if (request.path !== `/operator/v1/tenants/${tenantID}/channels` || request.method !== 'GET') return false
    expect(url.searchParams.get('limit')).toBe('20')
    const after = url.searchParams.get('after'); cursors.push(after)
    await json(route, { object: 'list', data: after ? [{ ...channel(secondChannelID, '备用 Gemini 渠道'), protocol: 'GEMINI', status: 'DISABLED' }] : [channel()], ...(!after ? { next_after: 'next-channel-page' } : {}) })
    return true
  } })
  await openChannels(page)
  await expect(page.getByRole('button', { name: '已配置 OpenAI 渠道', exact: true })).toBeVisible()
  await expect(page.getByRole('combobox', { name: '协议筛选', exact: true })).toBeVisible()
  await expect(page.getByRole('textbox', { name: '筛选已加载渠道', exact: true })).toBeVisible()
  await page.getByRole('textbox', { name: '筛选已加载渠道', exact: true }).fill('备用')
  await expect(page.getByText('已加载渠道中没有匹配项', { exact: true })).toBeVisible()
  await expect(page.getByRole('button', { name: '已配置 OpenAI 渠道', exact: true })).toHaveCount(0)
  await page.locator('.m2-channel-resource-footer').getByRole('button', { name: '下一页', exact: true }).click()
  await expect(page.getByRole('button', { name: '备用 Gemini 渠道', exact: true })).toBeVisible()
  await expect(page.locator('.m2-channel-resource-footer').getByRole('button', { name: '下一页', exact: true })).toHaveCount(1)
  await expect(page.getByRole('textbox', { name: '筛选已加载渠道', exact: true })).toHaveValue('备用')
  expect(cursors).toEqual([null, 'next-channel-page'])
  expect(mock.requests.filter(request => request.path.endsWith('/credentials'))).toHaveLength(0)
  await page.getByLabel(/筛选已加载渠道|搜索渠道/).filter({ visible: true }).fill('备用')
  await expect(page.getByRole('button', { name: '已配置 OpenAI 渠道', exact: true })).toHaveCount(0)
  await expect(page.getByRole('button', { name: '备用 Gemini 渠道', exact: true })).toBeVisible()
  await page.getByRole('button', { name: '备用 Gemini 渠道', exact: true }).click()
  await expect(page).toHaveURL(new RegExp(`channel=${secondChannelID}`))
  const drawer = page.getByRole('dialog', { name: '备用 Gemini 渠道', exact: true })
  await expect(drawer).toBeVisible()
  await expect(drawer.getByRole('region', { name: '渠道配置' })).toContainText('Gemini')
  await expect(page.getByRole('button', { name: /编辑渠道|删除渠道/ })).toHaveCount(0)
  await page.goBack()
  await expect(page.getByLabel(/筛选已加载渠道|搜索渠道/).filter({ visible: true })).toHaveValue('备用')
  await noOverflow(page)
})

test('渠道详情从右侧抽屉打开并可关闭回到原列表', async ({ page }) => {
  await operatorMock(page)
  await openChannels(page)
  await page.getByRole('button', { name: '已配置 OpenAI 渠道', exact: true }).click()
  const drawer = page.getByRole('dialog', { name: '已配置 OpenAI 渠道', exact: true })
  await expect(drawer).toBeVisible()
  await expect(drawer.getByRole('group', { name: '渠道配置内容', exact: true })).toBeVisible()
  await drawer.getByRole('button', { name: '关闭', exact: true }).click()
  await expect(drawer).toHaveCount(0)
  await expect(page).toHaveURL(/\/channels$/)
  await expect(page.getByRole('button', { name: '已配置 OpenAI 渠道', exact: true })).toBeVisible()
})

test('连接配置在渠道抽屉内通过版本化 PATCH 保存', async ({ page }) => {
  let saved = false
  const mock = await operatorMock(page, { handle: async (route, _url, request) => {
    if (request.method !== 'PATCH' || request.path !== `/operator/v1/tenants/${tenantID}/channels/${channelID}`) return false
    const body = JSON.parse(request.body) as Record<string, unknown>
    expect(body).toMatchObject({ name: '更新后的渠道', base_url: 'https://edited-upstream.example/v1', max_remote_operations: 64 })
    expect(request.body).toContain(`"expected_version":${exactVersion}`)
    saved = true
    await json(route, { ...channel(), name: '更新后的渠道', base_url: 'https://edited-upstream.example/v1', max_remote_operations: 64, config_version: String(BigInt(exactVersion) + 1n) })
    return true
  } })
  await openChannels(page)
  await page.getByRole('button', { name: '已配置 OpenAI 渠道', exact: true }).click()
  const editor = page.getByRole('dialog', { name: '已配置 OpenAI 渠道', exact: true })
  await editor.getByLabel('渠道名称', { exact: true }).filter({ visible: true }).fill('更新后的渠道')
  await editor.getByLabel('上游地址', { exact: true }).filter({ visible: true }).fill('https://edited-upstream.example/v1')
  await expect(editor.getByLabel('渠道并发上限', { exact: true })).toHaveValue('0')
  await editor.getByLabel('渠道并发上限', { exact: true }).fill('64')
  await editor.getByRole('button', { name: '保存设置', exact: true }).click()
  await expect(editor).toHaveCount(0)
  await expect(page.getByRole('dialog')).toHaveCount(0)
  expect(saved).toBe(true)
  await expect(page.getByRole('button', { name: '更新后的渠道', exact: true })).toBeVisible()
  await noOverflow(page)
  expect(mock.requests.some(request => request.method === 'PATCH' && request.path.endsWith(`/channels/${channelID}`))).toBe(true)
})

test('单一渠道 Key 输入随渠道配置通过版本化 PATCH 替换', async ({ page }) => {
  const initialCredential = { ...credential(), channel_id: channelID }
  const mock = await operatorMock(page, { credentials: [initialCredential], handle: async (route, _url, request) => {
    if (request.method !== 'PATCH' || request.path !== `/operator/v1/tenants/${tenantID}/channels/${channelID}`) return false
    const body = parseOperatorJSON<Record<string, unknown>>(request.body)
    expect(body).toMatchObject({ name: '已配置 OpenAI 渠道' })
    expect(String(body.expected_version)).toBe(exactVersion)
    expect(body.credential).toMatchObject({ secret: upstreamSecret, replaces_credential_id: credentialID, expected_version: exactVersion })
    await json(route, { ...channel(), config_version: String(BigInt(exactVersion) + 1n) })
    return true
  } })
  await openChannels(page)
  await page.getByRole('button', { name: '已配置 OpenAI 渠道', exact: true }).click()
  const drawer = page.getByRole('dialog', { name: '已配置 OpenAI 渠道', exact: true })
  await drawer.getByLabel('上游 Key', { exact: true }).fill(upstreamSecret)
  await drawer.getByRole('button', { name: '保存设置', exact: true }).click()
  await expect(page.getByRole('dialog')).toHaveCount(0)
  await page.getByRole('button', { name: /^(已配置 OpenAI 渠道|渠道统一配置)$/, exact: true }).click()
  await expect(drawer.getByLabel('上游 Key', { exact: true })).toHaveValue('')
  expect(mock.requests.filter(request => request.method === 'PATCH')).toHaveLength(1)
  expect(mock.requests.some(request => request.path.includes('/credentials/'))).toBe(false)
  expect(mock.requests.some(request => request.body.includes(upstreamSecret))).toBe(true)
  await noStoredSecrets(page)
  await noOverflow(page)
})

test('渠道详情链接自动查找后续分页中的渠道', async ({ page }) => {
  const cursors: (string | null)[] = []
  await operatorMock(page, { handle: async (route, url, request) => {
    if (request.method !== 'GET' || !request.path.endsWith('/channels')) return false
    cursors.push(url.searchParams.get('after'))
    await json(route, url.searchParams.has('after') ? { object: 'list', data: [channel(secondChannelID, '插件关联渠道')] } : { object: 'list', data: [channel()], next_after: 'older-channels' })
    return true
  } })
  await page.goto(`/channels?channel=${secondChannelID}`); await connect(page, true)
  await expect(page.getByRole('dialog', { name: '插件关联渠道', exact: true })).toBeVisible()
  expect(cursors).toEqual([null, 'older-channels'])
})

test('精确插件预选跨目录分页，保存绑定并带入模型路由入口', async ({ page }) => {
  const studio = { ...plugin('OPENAI'), origin: 'trusted', manifest: { ...plugin('OPENAI').manifest, key: { kind: 'provider', id: 'studio-images', version: 'v2' }, name: 'Studio Images', description: '工作室图片服务' }, provider_binding: { protocol: 'OPENAI', adapter_revision: 'plugin/studio-images/v2' } }
  const mock = await operatorMock(page, { channels: [], handle: async (route, url, request) => {
    if (request.path.endsWith(`/channels/${createdChannelID}/models`)) { await json(route, { object: 'list', data: [] }); return true }
    if (request.path !== '/operator/v1/plugins') return false
    await json(route, { scope: 'operator_process', snapshot_id: 'exact-plugin', data: url.searchParams.has('after') ? [studio] : [plugin('OPENAI')], ...(url.searchParams.has('after') ? {} : { next_after: 'studio-page' }) })
    return true
  } })
  await page.goto('/channels?new=1&plugin=studio-images&version=v2'); await connect(page, true)
  const dialog = page.getByRole('dialog', { name: '新增渠道', exact: true })
  await expect(dialog).toBeVisible()
  await expect(dialog.getByRole('combobox', { name: '渠道协议插件', exact: true })).toContainText('Studio Images · v2')
  await dialog.getByLabel('渠道名称', { exact: true }).filter({ visible: true }).fill('工作室渠道')
  await dialog.getByRole('button', { name: '新增渠道', exact: true }).click()
  await expect(dialog).toHaveCount(0)
  const request = mock.requests.find(item => item.method === 'POST' && item.path.endsWith('/channels'))!
  expect(JSON.parse(request.body)).toMatchObject({ protocol: 'OPENAI', adapter_revision: 'plugin/studio-images/v2' })
  await page.getByRole('button', { name: '基本设置', exact: true }).click()
  await expect(page.getByRole('combobox', { name: '渠道协议插件', exact: true })).toContainText('Studio Images')
  await page.getByRole('button', { name: '渠道模型', exact: true }).click()
  await expect(page).toHaveURL(new RegExp(`/channels\\?channel=${createdChannelID}&tab=models$`))
  await expect(page.getByRole('region', { name: '渠道模型配置', exact: true })).toBeVisible()
  await expect(page.getByText('还没有映射，可以拉取上游模型或添加一行。', { exact: true })).toBeVisible()
  await expect(page.getByRole('button', { name: '添加一行', exact: true })).toBeEnabled()
  await expect(page.getByRole('button', { name: '保存设置', exact: true })).toBeDisabled()
})

test('不存在的插件版本不默认选中其他插件，关闭后不会再次打开', async ({ page }) => {
  const mock = await operatorMock(page)
  await page.goto('/channels?new=1&plugin=openai&version=missing'); await connect(page, true)
  const dialog = page.getByRole('dialog', { name: '新增渠道', exact: true })
  await expect(dialog.getByText('指定插件或版本不可用，请选择其他插件。')).toBeVisible()
  await expect(dialog.getByRole('combobox', { name: '渠道协议插件', exact: true })).not.toContainText('OpenAI 图片上游')
  await expect(dialog.getByRole('button', { name: '新增渠道', exact: true })).toBeDisabled()
  await dialog.getByRole('button', { name: '取消', exact: true }).click()
  await expect(dialog).toHaveCount(0)
  await expect(page).toHaveURL(/\/channels$/)
  await page.getByRole('button', { name: '刷新', exact: true }).click()
  await expect(dialog).toHaveCount(0)
  expect(mock.requests.filter(item => item.method === 'POST')).toHaveLength(0)
})

test('成功响应丢失精确插件绑定时标记结果未知并阻止重试', async ({ page }) => {
  const mock = await operatorMock(page, { handle: async (route, _url, request) => {
    if (request.method !== 'POST' || !request.path.endsWith('/channels')) return false
    await json(route, channel(createdChannelID), 201); return true
  } })
  await openChannels(page)
  await page.getByRole('button', { name: '新增渠道', exact: true }).click()
  const dialog = page.getByRole('dialog', { name: '新增渠道', exact: true })
  await dialog.getByLabel('渠道名称', { exact: true }).filter({ visible: true }).fill('精确绑定')
  await dialog.getByRole('button', { name: '新增渠道', exact: true }).click()
  await expect(dialog.getByRole('alert')).toContainText('写入结果未知')
  await expect(dialog.getByRole('button', { name: '新增渠道', exact: true })).toBeDisabled()
  expect(mock.requests.filter(item => item.method === 'POST')).toHaveLength(1)
})

test('渠道读取503可显式恢复，失败时不显示空目录或假数据', async ({ page }) => {
  let unavailable = true
  let reads = 0
  await operatorMock(page, { handle: async (route, _url, request) => {
    if (request.method !== 'GET' || !request.path.endsWith('/channels')) return false
    reads++
    if (!unavailable) return false
    await failure(route, 503, 'operator_unavailable', '渠道目录暂不可用'); return true
  } })
  await openChannels(page)
  await expect(page.getByRole('alert')).toContainText(/读取.*失败|暂不可用/)
  await expect(page.getByText(/暂无渠道|没有匹配|演示 · 不保存/)).toHaveCount(0)
  expect(reads).toBe(1)
  unavailable = false
  await page.getByRole('button', { name: '重新读取', exact: true }).click()
  await expect(page.getByRole('button', { name: '已配置 OpenAI 渠道', exact: true })).toBeVisible()
  expect(reads).toBe(2)
})

for (const hasKey of [false, true]) test(`渠道配置链接回落到基本设置并一次保存${hasKey ? '替换' : '首个'} Key`, async ({ page }, info) => {
  const stored = channel()
  const previous = { ...credential(), channel_id: channelID }
  const mock = await operatorMock(page, { channels: [stored], credentials: hasKey ? [previous] : [], handle: async (route, _url, request) => {
    if (request.method !== 'PATCH' || !request.path.endsWith(`/channels/${channelID}`)) return false
    const body = parseOperatorJSON<Record<string, unknown>>(request.body)
    expect(body.name).toBe('渠道统一配置')
    expect(String(body.expected_version)).toBe(exactVersion)
    const change = body.credential as Record<string, unknown>
    expect(change.secret).toBe(upstreamSecret)
    if (hasKey) {
      expect(change.replaces_credential_id).toBe(credentialID)
      expect(String(change.expected_version)).toBe(exactVersion)
    } else expect(change).not.toHaveProperty('replaces_credential_id')
    stored.name = '渠道统一配置'; stored.config_version = String(BigInt(exactVersion) + 1n)
    await json(route, stored)
    return true
  } })
  await page.goto(`/channels?channel=${channelID}&tab=keys`)
  await connect(page, true)
  const drawer = page.getByRole('dialog')
  await expect(drawer.getByLabel('上游 Key', { exact: true })).toBeVisible()
  await expect(drawer.getByRole('combobox', { name: '凭据填写方式' })).toHaveCount(0)
  await page.screenshot({ path: `../output/playwright/channel-basic-${info.project.name}.png`, fullPage: true, animations: 'disabled' })
  await drawer.getByLabel('渠道名称', { exact: true }).fill('渠道统一配置')
  await drawer.getByLabel('上游 Key', { exact: true }).fill(upstreamSecret)
  await drawer.getByRole('button', { name: '保存设置', exact: true }).click()
  await expect(page.getByRole('dialog')).toHaveCount(0)
  await page.getByRole('button', { name: /^(已配置 OpenAI 渠道|渠道统一配置)$/, exact: true }).click()
  await expect(drawer.getByLabel('上游 Key', { exact: true })).toHaveValue('')
  await expect(drawer.getByRole('button', { name: '保存设置', exact: true })).toBeDisabled()
  expect(mock.requests.filter(request => request.method === 'PATCH')).toHaveLength(1)
  expect(mock.requests.filter(request => request.method === 'POST')).toHaveLength(0)
  expect(mock.requests.some(request => request.path.includes('/credentials/') || request.method === 'POST' && request.path.endsWith('/credentials'))).toBe(false)
  await noStoredSecrets(page)
  await noOverflow(page)
})

for (const failureMode of ['conflict', 'lost response', 'refresh failure']) test(`渠道 Key ${failureMode} 后必须核对且不重复提交`, async ({ page }) => {
  const stored = channel()
  let writes = 0
  let failRead = false
  const mock = await operatorMock(page, { channels: [stored], handle: async (route, _url, request) => {
    if (failRead && request.method === 'GET' && request.path.endsWith('/credentials')) { await failure(route, 503, 'unavailable', '读取失败'); return true }
    if (request.method !== 'PATCH') return false
    writes++
    if (failureMode === 'conflict') await failure(route, 409, 'configuration_version_conflict', '配置已变化，请重新读取核对。')
    else if (failureMode === 'lost response') await route.abort('failed')
    else { failRead = true; stored.config_version = String(BigInt(exactVersion) + 1n); await json(route, stored) }
    return true
  } })
  await openChannels(page)
  await page.getByRole('button', { name: '已配置 OpenAI 渠道', exact: true }).click()
  const drawer = page.getByRole('dialog')
  await drawer.getByLabel('上游 Key', { exact: true }).fill(upstreamSecret)
  await drawer.getByRole('button', { name: '保存设置', exact: true }).click()
  await expect(drawer.getByRole('button', { name: '重新读取并核对' })).toBeVisible()
  await expect(drawer.getByRole('button', { name: '保存设置', exact: true })).toBeDisabled()
  expect(writes).toBe(1)
  failRead = true
  await drawer.getByRole('button', { name: '重新读取并核对' }).click()
  await expect(drawer.getByText('重新读取失败，请重试。核对成功前不能再次保存。', { exact: true })).toBeVisible()
  await expect(drawer.getByRole('button', { name: '保存设置', exact: true })).toBeDisabled()
  failRead = false
  await drawer.getByRole('button', { name: '重新读取并核对' }).click()
  await expect(drawer.getByRole('button', { name: '重新读取并核对' })).toHaveCount(0)
  await expect(drawer.getByLabel('上游 Key', { exact: true })).toHaveValue('')
  expect(mock.requests.filter(request => request.method === 'PATCH')).toHaveLength(1)
  await noStoredSecrets(page)
})
