import { expect, test, type Locator, type Page, type Route } from '@playwright/test'
import { chooseOption } from './select-helpers'
import { starterClient, starterProvider } from '../src/features/plugins/protocol-plugin-data'
import pluginDocumentation from './fixtures/plugin-documentation.json' with { type: 'json' }
import { statisticsBucketBounds, statisticsBucketLayout } from '../src/shared/statistics-window'

const documentedFamilies = [...new Map(Object.values(pluginDocumentation).map(entry => [entry.manifest.protocol_family.id, entry.manifest.protocol_family])).values()]

test('概览与资源目录共享页头和刷新样式，窄屏不溢出', async ({ page }, testInfo) => {
  await overviewOperatorMock(page)
  await page.route('**/operator/v1/plugins**', route => json(route, { scope: 'operator_process', snapshot_id: 'page-layout', data: Object.values(pluginDocumentation) }))
  await page.route('**/operator/v1/tenants/*/model-routing**', route => json(route, { object: 'list', data: [] }))
  await page.goto('/plugins')
  await connect(page)
  const snapshots = []
  for (const [label, path] of [['协议插件', '/plugins'], ['模型管理', '/models'], ['上游渠道', '/channels'], ['概览', '/']] as const) {
    await navigate(page, label, path)
    const header = page.locator('.m2-page-header')
    await expect(header.getByRole('heading', { level: 1, name: label, exact: true })).toBeVisible()
    const refresh = header.getByRole('button', { name: /刷新/ })
    await expect(refresh).toBeEnabled()
    await expect(header).toHaveCSS('border-bottom-width', '0px')
    await expect(header.locator('h1')).toHaveCSS('font-size', '24px')
    await noHorizontalOverflow(page)
    const snapshot = await header.evaluate(element => {
      const heading = element.querySelector('h1')!
      const button = [...element.querySelectorAll('button')].find(item => item.textContent?.trim() === '刷新')!
      const main = element.closest('.m2-main')!
      const body = element.parentElement!
      const surface = body.querySelector('.m2-resource-directory, .m2-overview-sheet')!
      const hs = getComputedStyle(heading), bs = getComputedStyle(button)
      return {
        heading: { size: hs.fontSize, weight: hs.fontWeight, lineHeight: hs.lineHeight, spacing: hs.letterSpacing, color: hs.color },
        button: { height: button.getBoundingClientRect().height, radius: bs.borderRadius, padding: bs.padding, color: bs.color, background: bs.backgroundColor, border: bs.borderColor, shadow: bs.boxShadow },
        mainInlinePadding: getComputedStyle(main).paddingLeft, gap: getComputedStyle(body).gap,
        headerX: element.getBoundingClientRect().x, headerY: element.getBoundingClientRect().y,
        headingX: heading.getBoundingClientRect().x, surfaceX: surface.getBoundingClientRect().x,
        surfaceGap: surface.getBoundingClientRect().top - element.getBoundingClientRect().bottom,
      }
    })
    expect(snapshot.headingX).toBe(snapshot.headerX)
    const resourcePage = path === '/plugins' || path === '/models' || path === '/channels'
    const expectedSurfaceX = resourcePage ? snapshot.headerX - Number.parseFloat(snapshot.mainInlinePadding) : snapshot.headerX
    expect(Math.abs(snapshot.surfaceX - expectedSurfaceX)).toBeLessThanOrEqual(1)
    const expectedGap = resourcePage ? 14 : 20
    expect(snapshot.gap).toBe(`${expectedGap}px`)
    expect(snapshot.surfaceGap).toBeCloseTo(expectedGap, 0)
    if (path === '/') {
      const scrollRegion = page.locator('.m2-overview-scroll-region')
      if (testInfo.project.name === 'desktop') {
        await expect(scrollRegion).toHaveCSS('overflow-y', 'auto')
        const dimensions = await scrollRegion.evaluate(element => ({ client: element.clientHeight, content: element.scrollHeight }))
        expect(dimensions.content).toBeGreaterThan(dimensions.client)
        const headerTop = await header.evaluate(element => element.getBoundingClientRect().top)
        await scrollRegion.evaluate(element => { element.scrollTop = 160 })
        expect(await header.evaluate(element => element.getBoundingClientRect().top)).toBe(headerTop)
        await expect(header.getByRole('button', { name: '刷新概览' })).toBeVisible()
        expect(await page.evaluate(() => document.scrollingElement!.scrollHeight <= document.scrollingElement!.clientHeight + 1)).toBe(true)
      } else {
        await expect(scrollRegion).toHaveCSS('overflow-y', 'visible')
      }
    }
    if (path !== '/' && snapshots.length) {
      expect(snapshot.heading).toEqual(snapshots[0].heading)
      expect(snapshot.button).toEqual(snapshots[0].button)
      expect(snapshot.mainInlinePadding).toBe(snapshots[0].mainInlinePadding)
      expect(snapshot.headerX).toBe(snapshots[0].headerX)
      expect(snapshot.headerY).toBe(snapshots[0].headerY)
    }
    snapshots.push(snapshot)
    if (path === '/plugins' || path === '/models') await page.screenshot({ path: testInfo.outputPath(`${path.slice(1)}-header.png`), fullPage: false, animations: 'disabled' })
  }
  await testInfo.attach('page-header-metrics', { body: JSON.stringify(snapshots), contentType: 'application/json' })
})

test('GitHub 导入只预览，已有版本禁止覆盖，新版本经编辑保存后才发布', async ({ page }, testInfo) => {
  const revision = `plugin-${'a'.repeat(64)}`
  const plugin = { id: 'github-images', name: 'GitHub 图片插件', author: 'test-author', version: '1.1.0', description: '导入验收', client_definition: { ...starterClient, revision }, provider_definition: { ...starterProvider, revision } }
  const release = { source_url: 'https://raw.githubusercontent.com/owner/repo/main/plugin.json', sha256: 'b'.repeat(64), plugin }
  const record = { ...plugin, status: 'PUBLISHED', runtime_revision: revision, draft_version: 1, created_at: '2026-10-15T00:00:00Z', updated_at: '2026-10-15T00:00:00Z', published_at: '2026-10-15T00:00:00Z' }
  let duplicate = true
  const writes: string[] = []
  await operatorMock(page, route => json(route, catalog([])))
  await page.route('**/operator/v1/protocol-plugins**', async route => {
    const request = route.request()
    const path = new URL(request.url()).pathname
    if (path.endsWith('/preview')) { expect(request.method()).toBe('POST'); return json(route, release) }
    if (request.method() === 'GET') return json(route, { data: duplicate ? [record] : [] })
    writes.push(path)
    if (request.method() === 'PUT') {
      expect(request.postDataJSON()).toMatchObject({ name: plugin.name, expected_version: 0 })
      const { published_at: ignored, ...draft } = record
      void ignored
      return json(route, { ...draft, status: 'DRAFT' })
    }
    if (path.endsWith('/publish')) return json(route, record)
    return json(route, { error: { code: 'unexpected', message: 'unexpected write' } }, 500)
  })
  await page.goto('/plugins'); await connect(page)
  await page.getByRole('button', { name: '工具菜单', exact: true }).click()
  await page.getByRole('menuitem', { name: '从 GitHub 文件导入', exact: true }).click()
  const sheet = page.getByRole('dialog', { name: 'GitHub 导入', exact: true })
  await sheet.getByLabel('GitHub 文件地址').fill('https://github.com/owner/repo/blob/main/plugin.json')
  await sheet.getByRole('button', { name: '读取并校验', exact: true }).click()
  await expect(sheet.getByRole('alert')).toContainText('此版本已存在')
  await expect(sheet.getByRole('button', { name: '载入编辑器', exact: true })).toBeDisabled()
  expect(writes).toEqual([])
  duplicate = false
  await sheet.getByRole('button', { name: '读取并校验', exact: true }).click()
  await expect(sheet.getByRole('button', { name: '载入编辑器', exact: true })).toBeEnabled()
  await noHorizontalOverflow(page)
  await page.screenshot({ path: testInfo.outputPath('github-plugin-import.png'), fullPage: true, animations: 'disabled' })
  await sheet.getByRole('button', { name: '载入编辑器', exact: true }).click()
  const editor = page.getByRole('dialog', { name: '新增插件', exact: true })
  await expect(editor.getByLabel('插件名称', { exact: true })).toHaveValue(plugin.name)
  await expect(editor.getByLabel('版本', { exact: true })).toHaveValue('1.1.0')
  expect(writes).toEqual([])
  await editor.getByRole('button', { name: '保存草稿', exact: true }).click()
  await expect(page.getByText('草稿已保存。', { exact: true })).toBeVisible()
  expect(writes).toEqual(['/operator/v1/protocol-plugins/github-images/versions/1.1.0'])
  await page.getByRole('button', { name: '发布版本', exact: true }).click()
  await expect(page.getByText('此版本已发布，可用于渠道和接口调用。', { exact: true })).toBeVisible()
  expect(writes).toHaveLength(2)
  expect(writes[1]).toBe('/operator/v1/protocol-plugins/github-images/versions/1.1.0/publish')
})

// These fixtures exercise the browser boundary without contacting a deployed
// Operator service or putting real credentials in a browser trace.
const testToken = 'browser-test-only-operator-token-000000000000'
const tenantID = 'ten_01ARZ3NDEKTSV4RRFFQ69G5FAV'
const tenant = {
  id: tenantID,
  name: '本地验收',
  status: 'ACTIVE',
  created_at: '2026-09-10T00:00:00Z',
  updated_at: '2026-09-10T00:00:00Z',
}

function descriptor(id: string, name: string, kind: 'client' | 'provider' = 'client') {
  const providerBinding: { protocol: string; adapter_revision: string; template_revision?: string } = {
    protocol: 'GEMINI',
    adapter_revision: 'gemini-generate-content-v1',
  }
  return {
    manifest: {
      key: { kind, id, version: 'v1' },
      api_version: 'v1',
      schema_version: 'v1',
      name,
      description: '浏览器验收使用的协议描述',
      capabilities: ['image.generate'],
      lifecycle: 'published',
      documentation: undefined as object | undefined,
      protocol_family: undefined as { id: string; name: string; category: 'official' | 'platform' | 'custom'; author: string } | undefined,
    },
    origin: 'builtin',
    routes: kind === 'client' ? ['POST /v1/images/generations'] : [],
    ...(kind === 'provider' ? { provider_binding: providerBinding } : {}),
  }
}

function catalog(data: ReturnType<typeof descriptor>[], nextAfter?: string, snapshotID = 'snapshot-a') {
  return { data, scope: 'operator_process', snapshot_id: snapshotID, ...(nextAfter ? { next_after: nextAfter } : {}) }
}

async function json(route: Route, body: unknown, status = 200) {
  await route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(body) })
}

async function operatorMock(page: Page, plugins?: (route: Route, url: URL) => Promise<void>, tenants = [tenant]) {
  await page.route('**/operator/v1/**', async route => {
    const url = new URL(route.request().url())
    expect(route.request().headers().authorization).toBe(`Bearer ${testToken}`)
    if (url.pathname === '/operator/v1/tenants') return json(route, { object: 'list', data: tenants })
    if (url.pathname === '/operator/v1/plugins' && plugins) return plugins(route, url)
    if (/\/tenants\/[^/]+\/overview$/.test(url.pathname)) return json(route, {
      generated_at: new Date().toISOString(),
      from: url.searchParams.get('from'),
      to: url.searchParams.get('to'),
      summary: { succeeded: 0, failed: 0, in_flight: 0, success_rate: 0, completion_samples: 0, average_completion_ms: 0, completion_p50_ms: 0, completion_p95_ms: 0 },
      runtime_available: true,
      models: [],
      channels: [],
      model_statistics: { from: url.searchParams.get('from'), to: url.searchParams.get('to'), data: [] },
      channel_statistics: { from: url.searchParams.get('from'), to: url.searchParams.get('to'), data: [] },
    })
    if (/\/tenants\/[^/]+\/(channels|public-models|client-keys|jobs|model-routing)$/.test(url.pathname)) return json(route, { object: 'list', data: [] })
    return json(route, { error: { code: 'unexpected_browser_request', message: 'Unexpected request in browser test' } }, 500)
  })
}

const overviewFrom = '2026-10-20T00:00:00Z'
const overviewTo = '2026-10-21T00:00:00Z'
const overviewChannels = [
  { id: 'chn_01ARZ3NDEKTSV4RRFFQ69G5FAX', tenant_id: tenantID, name: '主图渠道', protocol: 'OPENAI', adapter_revision: 'openai-images-v1', status: 'ACTIVE', config_version: 1, max_remote_operations: 8, created_at: overviewFrom, updated_at: overviewFrom },
  { id: 'chn_01ARZ3NDEKTSV4RRFFQ69G5FAY', tenant_id: tenantID, name: '备用渠道', protocol: 'GEMINI', adapter_revision: 'gemini-images-v1', status: 'ACTIVE', config_version: 1, max_remote_operations: 0, created_at: overviewFrom, updated_at: overviewFrom },
]

type OverviewRange = { from: string; to: string }

async function selectOverviewCalendarRange(page: Page, query: Locator, fromDate: string, toDate: string) {
  const trigger = query.getByRole('button', { name: '选择日期范围', exact: true })
  await trigger.click()
  const calendar = page.locator('.m2-overview-query-calendar-popover[data-state="open"] .m2-calendar')
  await expect(calendar).toBeVisible()
  await expect(calendar.locator('.m2-calendar-month')).toHaveCount(1)

  async function chooseDate(date: string) {
    const dayButton = calendar.getByRole('button', { name: new RegExp(`^${date}(?:，已选择)?$`) })
    for (let attempt = 0; attempt < 48; attempt++) {
      if (await dayButton.count()) break
      const visibleDates = await calendar.locator('button[aria-label^="20"]').evaluateAll(elements => elements.map(element => element.getAttribute('aria-label')!.slice(0, 10)).sort())
      expect(visibleDates.length, 'calendar should expose accessible day buttons').toBeGreaterThan(0)
      await calendar.getByRole('button', { name: date < visibleDates[0] ? '上个月' : '下个月', exact: true }).click()
    }
    await expect(dayButton).toBeVisible()
    await dayButton.click()
  }

  await chooseDate(fromDate)
  await expect(calendar).toBeVisible()
  await chooseDate(toDate)
  await expect(calendar).toBeHidden()
  await expect(trigger).toContainText(fromDate)
  await expect(trigger).toContainText(toDate)
}

async function chooseOverviewRangePreset(page: Page, select: Locator, label: string) {
  await select.click()
  const option = page.getByRole('option', { name: label, exact: true })
  await expect(option).toBeVisible()
  await option.click()
  await expect(select).toHaveAttribute('data-state', 'closed')
  await expect(select).toContainText(label)
}

function overviewBuckets(succeeded: number, failed: number, range: OverviewRange = { from: overviewFrom, to: overviewTo }) {
  const start = Date.parse(range.from)
  const end = Date.parse(range.to)
  const layout = statisticsBucketLayout(start, end)!
  const count = layout.count
  return Array.from({ length: count }, (_, index) => ({
    from: new Date(statisticsBucketBounds(layout, index).fromMs).toISOString(),
    to: new Date(statisticsBucketBounds(layout, index).toMs).toISOString(),
    succeeded: index === count - 1 ? succeeded : 0,
    failed: index === 0 ? failed : 0,
    latency_samples: index === Math.max(0, count - 2) ? Math.min(succeeded, 4) : index === count - 1 ? succeeded - Math.min(succeeded, 4) : 0,
    latency_p50_ms: index === Math.max(0, count - 2) && succeeded ? 900 : index === count - 1 && succeeded ? 1200 : 0,
    latency_p95_ms: index === Math.max(0, count - 2) && succeeded ? 1800 : index === count - 1 && succeeded ? 2500 : 0,
  }))
}

const overviewPublicModel = { id: 'pm_01ARZ3NDEKTSV4RRFFQ69G5FB0', tenant_id: tenantID, public_id: 'studio-image', status: 'ACTIVE', active_revision_id: 'mr_01ARZ3NDEKTSV4RRFFQ69G5FC0', created_at: overviewFrom, updated_at: overviewFrom }

async function overviewOperatorMock(page: Page, runtimeMode: 'valid' | 'malformed' = 'valid', modelLatencyMode: 'multiple-points' | 'single-point' = 'multiple-points', completionMode: 'valid' | 'empty' | 'malformed' | 'unavailable' = 'valid', chartMode: 'sample' | 'empty' = 'sample', modelCount = 1) {
  await page.route('**/operator/v1/**', async route => {
    const url = new URL(route.request().url())
    const range = { from: url.searchParams.get('from') ?? overviewFrom, to: url.searchParams.get('to') ?? overviewTo }
    const hasChartData = chartMode === 'sample'
    const succeededCount = hasChartData ? 8 : 0
    const failedCount = hasChartData ? 2 : 0
    const models = Array.from({ length: modelCount }, (_, index) => {
      if (index === 0) return overviewPublicModel
      const suffix = String(index).padStart(26, '0')
      return { ...overviewPublicModel, id: `pm_${suffix}`, public_id: `studio-image-${index + 1}`, active_revision_id: `mr_${suffix}` }
    })
    expect(route.request().headers().authorization).toBe(`Bearer ${testToken}`)
    if (url.pathname === '/operator/v1/tenants') return json(route, { object: 'list', data: [tenant] })
    if (url.pathname.endsWith('/overview')) {
      if (completionMode === 'unavailable') return json(route, { error: { code: 'unavailable', message: 'Overview unavailable' } }, 503)
      const completion = !hasChartData || completionMode === 'empty' ? { completion_samples: 0, average_completion_ms: 0, completion_p50_ms: 0, completion_p95_ms: 0 } : completionMode === 'malformed' ? { completion_samples: 8, average_completion_ms: 15_000, completion_p50_ms: 30_000, completion_p95_ms: 10_000 } : { completion_samples: 8, average_completion_ms: 15_000, completion_p50_ms: 10_000, completion_p95_ms: 30_000 }
      const channels = overviewChannels.map(channel => ({ id: channel.id, name: channel.name, protocol: channel.protocol, status: channel.status, model_count: 1, max_remote_operations: channel.max_remote_operations, ...(runtimeMode === 'valid' ? { in_flight: channel.id === overviewChannels[0].id ? 2 : 1, limit: channel.max_remote_operations, available: Math.max(0, channel.max_remote_operations - (channel.id === overviewChannels[0].id ? 2 : 1)), captured_at: overviewTo } : {}), succeeded: hasChartData ? channel.id === overviewChannels[0].id ? 8 : 2 : 0, failed: hasChartData && channel.id === overviewChannels[0].id ? failedCount : 0, latency_samples: hasChartData ? channel.id === overviewChannels[0].id ? 8 : 2 : 0, latency_p50_ms: hasChartData ? channel.id === overviewChannels[0].id ? 1200 : 900 : 0, latency_p95_ms: hasChartData ? channel.id === overviewChannels[0].id ? 2500 : 1100 : 0 }))
      return json(route, {
        generated_at: overviewTo,
        from: range.from,
        to: range.to,
        summary: { succeeded: succeededCount, failed: failedCount, in_flight: 2, success_rate: failedCount ? 0.8 : 1, ...completion },
        runtime_available: runtimeMode === 'valid',
        ...(runtimeMode === 'valid' ? { runtime_captured_at: overviewTo } : {}),
        models: models.map(model => ({ id: model.id, public_id: model.public_id, status: model.status, active_revision_id: model.active_revision_id, succeeded: succeededCount, failed: failedCount, in_flight: 2, latency_samples: hasChartData ? 8 : 0, latency_p50_ms: hasChartData ? 1200 : 0, latency_p95_ms: hasChartData ? 2500 : 0 })),
        channels,
        model_statistics: {
          from: range.from,
          to: range.to,
          data: models.map(model => ({
            model_id: model.id,
            succeeded: succeededCount,
            failed: failedCount,
            in_flight: 2,
            latency_samples: hasChartData ? 8 : 0,
            latency_p50_ms: hasChartData ? 1200 : 0,
            latency_p95_ms: hasChartData ? 2500 : 0,
            buckets: overviewBuckets(succeededCount, failedCount, range).map((bucket, index, buckets) => {
              if (!hasChartData) return { ...bucket, latency_samples: 0, latency_p50_ms: 0, latency_p95_ms: 0 }
              if (modelLatencyMode !== 'single-point') return bucket
              const last = index === buckets.length - 1
              return { ...bucket, latency_samples: last ? 8 : 0, latency_p50_ms: last ? 1200 : 0, latency_p95_ms: last ? 2500 : 0 }
            }),
          })),
        },
        channel_statistics: {
          from: range.from,
          to: range.to,
          data: channels.map(channel => ({
            channel_id: channel.id,
            succeeded: channel.succeeded,
            failed: channel.failed,
            latency_samples: channel.latency_samples,
            latency_p50_ms: channel.latency_p50_ms,
            latency_p95_ms: channel.latency_p95_ms,
            buckets: overviewBuckets(channel.succeeded, channel.failed, range).map(({ from, to, succeeded, failed }) => ({ from, to, succeeded, failed })),
          })),
        },
      })
    }
    if (url.pathname.endsWith('/channels/runtime')) {
      if (runtimeMode === 'malformed') return json(route, { data: [] })
      const data = (url.searchParams.get('channel_ids') ?? '').split(',').map(id => {
        const channel = overviewChannels.find(item => item.id === id)!
        const in_flight = id === overviewChannels[0].id ? 2 : 1
        return { channel_id: id, in_flight, limit: channel.max_remote_operations, available: Math.max(0, channel.max_remote_operations - in_flight), captured_at: overviewTo }
      })
      return json(route, { data })
    }
    if (url.pathname.endsWith('/latency-statistics')) return json(route, { error: { code: 'unexpected_browser_request', message: 'Legacy latency endpoint should not be requested by Overview' } }, 500)
    if (url.pathname.endsWith('/public-models')) return json(route, { object: 'list', data: models })
    if (url.pathname.endsWith('/channels')) return json(route, { object: 'list', data: overviewChannels })
    return json(route, { error: { code: 'unexpected_browser_request', message: 'Unexpected overview request' } }, 500)
  })
}

async function navigate(page: Page, label: string, path: string) {
  if ((page.viewportSize()?.width ?? 1440) <= 800) {
    await page.getByRole('button', { name: '打开导航', exact: true }).click()
  }
  await page.getByRole('navigation', { name: '主导航' }).getByRole('link', { name: label, exact: true }).click()
  await expect(page).toHaveURL(new RegExp(`${path === '/' ? '/$' : `${path}$`}`))
  const heading = path === '/' ? '概览' : label
  await expect(page.getByRole('heading', { level: 1, name: heading, exact: true })).toBeVisible()
  if (path === '/channels') await expect(page.getByRole('banner').getByText(label, { exact: true })).toHaveCount(0)
}

async function connect(page: Page) {
  await expect(page.getByRole('form', { name: '登录', exact: true })).toBeVisible()
  await page.getByLabel('管理令牌', { exact: true }).fill(testToken)
  await page.getByRole('button', { name: '登录', exact: true }).click()
  if ((page.viewportSize()?.width ?? 1440) <= 800) {
    await page.getByRole('button', { name: '打开导航', exact: true }).click()
    await expect(page.getByRole('navigation', { name: '主导航' })).toBeVisible()
  }
  await expect(page.getByRole('button', { name: '退出登录', exact: true })).toBeVisible()
  if ((page.viewportSize()?.width ?? 1440) <= 800) {
    await page.locator('#m2-sidebar').getByRole('button', { name: '关闭导航', exact: true }).click()
    await expect(page.getByRole('button', { name: '打开导航', exact: true })).toBeFocused()
  }
  await expect(page.getByRole('form', { name: '登录', exact: true })).toHaveCount(0)
}

async function expectOperatorTokenStorage(page: Page, loggedIn: boolean) {
  const stored = await page.evaluate(() => ({
    local: Object.entries(localStorage).filter(([key]) => key !== 'media2api.operator-token'),
    session: Object.entries(sessionStorage),
    token: localStorage.getItem('media2api.operator-token'),
    cookies: document.cookie,
  }))
  expect(stored.token).toBe(loggedIn ? testToken : null)
  expect(JSON.stringify([stored.local, stored.session, stored.cookies])).not.toContain(testToken)
}

async function noHorizontalOverflow(page: Page) {
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1)).toBe(true)
}

async function initializeOverviewCharts(page: Page) {
  const charts = page.locator('.m2-overview-sheet .m2-echart')
  await expect(charts).toHaveCount(5)
  const chartCount = await charts.count()
  for (let index = 0; index < chartCount; index++) {
    const chart = charts.nth(index)
    await chart.scrollIntoViewIfNeeded()
    await expect(chart.locator('svg')).toBeVisible()
  }
}

async function expectPluginListActions(row: Locator) {
  await expect(row.getByRole('button', { name: /更多操作：/ })).toHaveCount(1)
  const layout = await row.locator('td').last().evaluate(cell => {
    const boundary = cell.getBoundingClientRect()
    const controls = [...cell.querySelectorAll('a, button')].map(control => control.getBoundingClientRect())
    const link = cell.querySelector('a')
    const text = document.createRange()
    if (link?.firstChild) text.selectNodeContents(link.firstChild)
    return {
      contained: controls.every(control => control.left >= boundary.left && control.right <= boundary.right),
      aligned: controls.every(control => Math.abs(control.top + control.height / 2 - controls[0].top - controls[0].height / 2) < 1),
      separated: controls.every((control, index) => index === 0 || control.left >= controls[index - 1].right),
      singleLine: !link || text.getClientRects().length === 1,
    }
  })
  expect(layout).toEqual({ contained: true, aligned: true, separated: true, singleLine: true })
}

test('插件节点状态显示实际版本和离线情况，不把注册目录当作运行状态', async ({ page }) => {
  await operatorMock(page, route => json(route, { scope: 'operator_process', snapshot_id: 'runtime-test', data: Object.values(pluginDocumentation) }))
  await page.route('**/operator/v1/plugins/runtime?**', async route => {
    const kind = new URL(route.request().url()).searchParams.get('kind')
    const timestamp = '2026-10-15T09:00:00Z'
    await json(route, { observed_at: timestamp, nodes: [{ id: (kind === 'client' ? 'a' : 'b').repeat(32), host: kind === 'client' ? 'api-node' : 'worker-node', build: 'test-build', started_at: timestamp, last_seen_at: timestamp, liveness: kind === 'client' ? 'online' : 'stale', state: kind === 'client' ? 'loaded' : 'missing' }] })
  })
  await page.goto('/plugins'); await connect(page)
  await page.getByRole('button', { name: 'OpenAI Images', exact: true }).click()
  const detail = page.getByRole('dialog', { name: 'OpenAI Images', exact: true })
  await detail.getByRole('button', { name: '节点状态', exact: true }).click()
  await expect(detail.getByText('api-node', { exact: true })).toBeVisible()
  await expect(detail.getByText('worker-node', { exact: true })).toBeVisible()
  await expect(detail.getByText('版本一致', { exact: true })).toBeVisible()
  await expect(detail.getByText('未加载', { exact: true })).toBeVisible()
  await expect(detail.getByText('离线', { exact: true })).toBeVisible()
  await noHorizontalOverflow(page)
  await page.route('**/operator/v1/plugins/runtime?**', route => json(route, { error: { code: 'operator_unavailable', message: '节点状态暂不可用' } }, 503))
  await detail.getByRole('button', { name: '刷新', exact: true }).first().click()
  await expect(detail.getByText('节点状态暂不可用', { exact: true })).toBeVisible()
  await expect(detail.getByText('api-node', { exact: true })).toHaveCount(0)
})

test('公开插件目录展示平台中间态契约但不暴露执行实现', async ({ page }) => {
  await operatorMock(page, route => json(route, catalog([descriptor('openai', 'OpenAI')])) )
  await page.goto('/login'); await connect(page); await navigate(page, '协议插件', '/plugins')
  await page.getByRole('button', { name: '工具菜单', exact: true }).click()
  await page.getByRole('menuitem', { name: '平台中间态', exact: true }).click()
  await expect(page.getByRole('dialog', { name: '平台图片中间态', exact: true })).toBeVisible()
  await expect(page.getByText('model / operation', { exact: true })).toBeVisible()
  await expect(page.getByRole('button', { name: 'JSON Schema', exact: true })).toBeVisible()
  await expect(page.getByRole('button', { name: 'Artifact Ingress', exact: true })).toHaveCount(0)
  await expect(page.getByRole('button', { name: 'Unified Async', exact: true })).toHaveCount(0)
  await expect(page.getByRole('button', { name: 'Custom JSON', exact: true })).toHaveCount(0)
  await noHorizontalOverflow(page)
})
test('全部管理页面未登录时进入独立登录页，主题和窄屏布局可用', async ({ page }) => {
  let apiCalls = 0
  await page.route('**/operator/v1/**', async route => {
    apiCalls += 1
    await json(route, { error: { code: 'unexpected_request' } }, 500)
  })
  for (const path of ['/', '/channels', '/models', '/client-keys', '/plugins', '/playground', '/usage', '/media', '/settings']) {
    await page.goto(path)
    await expect(page).toHaveURL(/\/login$/)
    await expect(page.getByRole('form', { name: '登录', exact: true })).toBeVisible()
    await expect(page.getByRole('heading', { level: 1, name: 'Media2API', exact: true })).toBeVisible()
    await expect(page.locator('.m2-login-mark')).toHaveAttribute('src', '/favicon.svg')
    await expect.poll(() => page.locator('.m2-login-mark').evaluate(node => (node as HTMLImageElement).naturalWidth)).toBe(130)
    await expect(page.getByText('控制台登录', { exact: true })).toBeVisible()
    await expect(page.getByLabel('管理令牌', { exact: true })).toBeVisible()
    await expect(page.getByRole('link', { name: 'GitHub 项目', exact: true })).toBeVisible()
    await expect(page.getByRole('navigation', { name: '主导航' })).toHaveCount(0)
    await expect(page.getByRole('dialog')).toHaveCount(0)
    await expect(page.getByLabel('管理令牌', { exact: true })).toHaveValue('')
    await noHorizontalOverflow(page)
  }
  await expect(page.getByRole('button', { name: '选择配色主题', exact: true })).toHaveCount(0)
  await page.evaluate(() => localStorage.setItem('media2api.theme-preset', 'anthropic'))
  await page.reload()
  await expect(page.getByRole('form', { name: '登录', exact: true })).toBeVisible()
  await expect(page.locator('html')).not.toHaveAttribute('data-theme-preset', 'anthropic')
  expect(await page.evaluate(() => localStorage.getItem('media2api.theme-preset'))).toBeNull()
  await page.getByRole('button', { name: '切换深色主题', exact: true }).click()
  await expect(page.locator('html')).toHaveAttribute('data-theme', 'dark')
  await page.reload()
  await expect(page.locator('html')).toHaveAttribute('data-theme', 'dark')
  await page.getByRole('button', { name: '切换浅色主题', exact: true }).click()
  await expect(page.locator('html')).toHaveAttribute('data-theme', 'light')
  expect(apiCalls).toBe(0)
})

test('登录后保留一级中文导航，全部页面和主题可用', async ({ page }, testInfo) => {
  await operatorMock(page, route => json(route, catalog([descriptor('openai', 'OpenAI 对外验收')])))
  await page.goto('/login')
  await connect(page)
  await expect(page).toHaveURL(/\/$/)
  await expect(page.getByRole('heading', { level: 1, name: '概览', exact: true })).toBeVisible()
  await expect(page.getByRole('heading', { name: '实时并发', exact: true })).toBeVisible()
  await expect(page.getByRole('heading', { name: '调用趋势', exact: true })).toBeVisible()
  await expect(page.getByText('添加上游渠道后，这里会显示实时并发状态。', { exact: true })).toBeVisible()
  await page.screenshot({ path: `../output/playwright/console-shell-review-overview-${testInfo.project.name}.png`, fullPage: true, animations: 'disabled' })
  if ((page.viewportSize()?.width ?? 1440) <= 800) {
    await page.getByRole('button', { name: '打开导航', exact: true }).click()
    const navigation = page.getByRole('navigation', { name: '主导航' })
    await expect(navigation.getByRole('link')).toHaveCount(10)
    await expect(navigation.getByRole('heading', { name: '工作区', exact: true })).toBeVisible()
    await expect(navigation.getByRole('heading', { name: '资源', exact: true })).toBeVisible()
    await expect(navigation.getByRole('heading', { name: '调用', exact: true })).toBeVisible()
    await expect(navigation.getByRole('heading', { name: '观测', exact: true })).toBeVisible()
    await expect(navigation.getByRole('heading', { name: '系统', exact: true })).toBeVisible()
    await page.screenshot({ path: '../output/playwright/console-shell-review-navigation-mobile.png', fullPage: true, animations: 'disabled' })
    await page.locator('#m2-sidebar').getByRole('button', { name: '关闭导航', exact: true }).click()
  } else {
    await expect(page.getByRole('button', { name: '打开导航', exact: true })).toHaveCount(0)
    await expect(page.getByRole('button', { name: '收起侧边栏', exact: true })).toBeVisible()
    await expect(page.getByRole('navigation', { name: '主导航' }).getByRole('link')).toHaveCount(10)
  }
  for (const [label, path] of [
    ['概览', '/'], ['上游渠道', '/channels'], ['模型管理', '/models'], ['协议插件', '/plugins'],
    ['API 密钥', '/client-keys'], ['测试运行', '/playground'], ['使用日志', '/usage'], ['媒体文件', '/media'], ['系统设置', '/settings'],
  ]) {
    await navigate(page, label, path)
    if (path === '/channels') await page.screenshot({ path: `../output/playwright/console-shell-review-channels-${testInfo.project.name}.png`, fullPage: true, animations: 'disabled' })
    await noHorizontalOverflow(page)
  }
  await page.getByRole('button', { name: '切换深色主题', exact: true }).click()
  await expect(page.locator('html')).toHaveAttribute('data-theme', 'dark')
  await page.getByRole('button', { name: '切换浅色主题', exact: true }).click()
  await expect(page.locator('html')).toHaveAttribute('data-theme', 'light')
})

test('概览保留核心指标与趋势，并展示渠道和模型表现', async ({ page }, testInfo) => {
  await page.setViewportSize(testInfo.project.name === 'mobile' ? { width: 375, height: 844 } : { width: 1280, height: 1000 })
  const modelRoutingRequests: string[] = []
  const jobRequests: string[] = []
  const overviewRequests: string[] = []
  const activityRequests: string[] = []
  const pageErrors: string[] = []
  page.on('pageerror', error => pageErrors.push(error.message))
  page.on('request', request => {
    const path = new URL(request.url()).pathname
    if (path.endsWith('/model-routing')) modelRoutingRequests.push(request.url())
    if (/\/jobs$/.test(path)) jobRequests.push(request.url())
    if (path.endsWith('/overview')) overviewRequests.push(request.url())
    if (path.endsWith('/activity')) activityRequests.push(request.url())
  })
  await overviewOperatorMock(page, 'valid', 'single-point')
  await page.goto('/login')
  await connect(page)
  expect(activityRequests).toHaveLength(0)
  await noHorizontalOverflow(page)

  await expect(page.locator('.m2-topbar')).toHaveCSS('border-bottom-width', '0px')
  const queryButton = page.getByRole('button', { name: /查询时间，当前为近 24 小时/ })
  await queryButton.click()
  await expect(page.getByRole('heading', { name: '查询时间', exact: true })).toBeVisible()
  await expect(page.getByText('48 小时以内按小时显示，更长范围按天显示。')).toBeVisible()
  await page.getByRole('button', { name: '取消', exact: true }).click()
  await expect(page.getByRole('heading', { name: '查询时间', exact: true })).toHaveCount(0)
  const metrics = page.locator('.m2-overview-summary-card')
  await expect(metrics).toHaveCount(4)
  const summaryCardHeights = await metrics.evaluateAll(cards => cards.map(card => Math.round(card.getBoundingClientRect().height)))
  expect(Math.max(...summaryCardHeights)).toBeLessThanOrEqual(132)
  await expect(metrics.nth(0)).toContainText('成功率')
  await expect(metrics.nth(0).locator('.m2-overview-summary-card-value')).toHaveText('80.0%')
  await expect(metrics.nth(1)).toContainText('成功任务')
  await expect(metrics.nth(1).locator('.m2-overview-summary-card-value')).toHaveText('8')
  await expect(metrics.nth(2)).toContainText('失败任务')
  await expect(metrics.nth(2)).toContainText('2')
  await expect(metrics.nth(3)).toContainText('平均耗时')
  await expect(metrics.nth(3).locator('.m2-overview-summary-card-value')).toHaveText('15.0 s')
  await expect(metrics.nth(3)).toContainText('P50 10.0 s')
  await expect(metrics.nth(3)).toContainText('P95 30.0 s')
  await expect(metrics.nth(3)).toHaveAttribute('title', /包含排队、重试和结果保存/)
  await expect(page.getByRole('heading', { name: '需要处理', exact: true })).toHaveCount(0)
  await expect(page.locator('.m2-overview-attention')).toHaveCount(0)
  await expect(metrics.nth(2)).toContainText('2')
  await expect(page.locator('.m2-overview-call-summary')).toHaveCount(0)
  await expect(page.getByRole('heading', { name: '实时并发', exact: true })).toBeVisible()
  await expect(page.getByRole('progressbar', { name: '有限额渠道并发占用' })).toHaveAttribute('aria-valuenow', '25')
  await expect(page.locator('.m2-overview-capacity-slots > span')).toHaveCount(64)
  await expect(page.locator('.m2-overview-capacity-slots > span.is-filled')).toHaveCount(16)
  await expect(page.locator('.m2-overview-capacity-value strong')).toHaveText('2')
  await expect(page.locator('.m2-overview-capacity-value span')).toHaveText('/ 8 并发')
  await expect(page.locator('.m2-overview-capacity-percent')).toHaveText('25%')
  await expect(page.locator('.m2-overview-capacity-facts strong').nth(0)).toHaveText('3')
  await expect(page.locator('.m2-overview-capacity-facts strong').nth(1)).toHaveText('1')
  await expect(page.locator('.m2-overview-capacity-meter-head')).toContainText('有限额渠道占用比例')
  await expect(page.locator('.m2-overview-capacity-meter-head')).toContainText('可用 6')
  await expect(page.locator('.m2-overview-capacity-note')).toHaveCount(0)
  await expect(page.locator('.m2-overview-capacity-facts')).toContainText('不限额渠道并发')
  const capacityDetails = page.getByRole('button', { name: '查看有限额渠道容量', exact: true })
  await capacityDetails.focus()
  const hoverDetails = page.locator('.m2-hover-details-content')
  await expect(hoverDetails).toBeVisible()
  await expect(hoverDetails).toContainText('容量合计8')
  await expect(hoverDetails).toContainText('可用容量6')
  await expect(hoverDetails).toHaveCSS('font-size', '10px')
  await expect(hoverDetails).toHaveCSS('font-weight', '400')
  await expect(hoverDetails).toHaveCSS('border-radius', '8px')
  const hoverShadow = await hoverDetails.evaluate(element => getComputedStyle(element).boxShadow)
  expect(hoverShadow).not.toBe('none')
  await page.keyboard.press('Escape')
  await expect(hoverDetails).toHaveCount(0)
  await expect(capacityDetails).toBeFocused()
  await page.mouse.move(0, 0)
  await expect(page.locator('.m2-overview-sheet .m2-echart')).toHaveCount(5)
  const populatedCallPanelHeight = await page.locator('.m2-overview-calls').evaluate(element => element.getBoundingClientRect().height)
  expect(populatedCallPanelHeight).toBeGreaterThanOrEqual(testInfo.project.name === 'mobile' ? 376 : 392)
  const populatedAnalyticsHeights = await page.locator('.m2-overview-analytics-panel').evaluateAll(elements => elements.map(element => element.getBoundingClientRect().height))
  expect(Math.min(...populatedAnalyticsHeights)).toBeGreaterThanOrEqual(332)
  await expect(page.getByRole('heading', { name: '调用趋势', exact: true })).toBeVisible()
  await expect(page.getByRole('img', { name: '近 24 小时各模型每小时完成任务数' })).toBeVisible()
  await expect(page.getByRole('heading', { name: '模型请求分布', exact: true })).toBeVisible()
  await expect(page.getByRole('heading', { name: '调用结果趋势', exact: true })).toBeVisible()
  await expect(page.getByRole('heading', { name: '调用活跃度', exact: true })).toHaveCount(0)
  await expect(page.getByRole('heading', { name: '成功耗时', exact: true })).toHaveCount(0)
  await expect(page.getByRole('heading', { name: '模型上游耗时', exact: true })).toBeVisible()
  const resultChartContainer = page.locator('.m2-overview-analytics-panel[aria-label="调用结果趋势"] .m2-echart')
  await resultChartContainer.scrollIntoViewIfNeeded()
  await expect(resultChartContainer.locator('svg')).toBeVisible()
  await expect(resultChartContainer.locator('svg')).toContainText('成功')
  await expect(resultChartContainer.locator('svg')).toContainText('失败')
  const resultChart = resultChartContainer.locator('svg')
  const successLegend = resultChart.locator('text').filter({ hasText: /^成功$/ }).first()
  const successLegendColor = await successLegend.getAttribute('fill')
  await successLegend.click()
  await expect(successLegend).not.toHaveAttribute('fill', successLegendColor!)
  await successLegend.click()
  await expect(successLegend).toHaveAttribute('fill', successLegendColor!)
  const failureLegend = resultChart.locator('text').filter({ hasText: /^失败$/ }).first()
  const failureLegendColor = await failureLegend.getAttribute('fill')
  await failureLegend.click()
  await expect(failureLegend).not.toHaveAttribute('fill', failureLegendColor!)
  await failureLegend.click()
  await expect(failureLegend).toHaveAttribute('fill', failureLegendColor!)
  const modelLatency = page.locator('.m2-overview-analytics-panel[aria-label="模型上游耗时"]')
  await expect(modelLatency).toContainText('P50')
  await expect(modelLatency).toContainText('P95')
  await expect(modelLatency.locator('.m2-overview-quantile-legend .is-p50')).toBeVisible()
  await expect(modelLatency.locator('.m2-overview-quantile-legend .is-p95')).toBeVisible()
  const latencyChart = modelLatency.getByRole('img', { name: '近 24 小时各模型上游耗时趋势。按模型颜色，空心点为 P50，实心点为 P95；图例可筛选模型。' })
  await expect(latencyChart).toBeVisible()
  await latencyChart.scrollIntoViewIfNeeded()
  await expect(latencyChart.locator('svg')).toBeVisible()
  await expect(modelLatency.locator('.m2-echart svg')).toContainText('studio-image')
  await expect(modelLatency.locator('.m2-echart svg text').filter({ hasText: /\d{2}:\d{2}$/ }).first()).toBeVisible()
  const latencyBounds = (await latencyChart.boundingBox())!
  const latencyFinalTick = (await latencyChart.locator('svg text').filter({ hasText: /^[0-9]{2}:[0-9]{2}$/ }).last().boundingBox())!
  await page.mouse.move(latencyFinalTick.x + latencyFinalTick.width / 2, latencyBounds.y + latencyBounds.height / 2)
  const latencyTooltip = page.locator('.m2-chart-tooltip:visible').last()
  await expect(latencyTooltip).toBeVisible()
  await expect(latencyTooltip).toHaveCSS('border-radius', '8px')
  await expect.poll(() => latencyTooltip.evaluate(element => getComputedStyle(element).boxShadow)).toBe(hoverShadow)
  await expect(latencyTooltip).toContainText('P50')
  await expect(latencyTooltip).toContainText('P95')
  await expect(latencyTooltip).toContainText('studio-image')
  await expect(latencyTooltip.locator('.m2-chart-tooltip-value')).toHaveCount(2)
  await expect(latencyTooltip).toHaveCSS('overflow-y', 'auto')
  await expect(latencyTooltip).not.toHaveCSS('max-height', 'none')
  expect(await latencyTooltip.evaluate(element => element.parentElement === document.body)).toBe(true)
  const latencyTooltipBounds = (await latencyTooltip.boundingBox())!
  expect(latencyTooltipBounds.y).toBeGreaterThanOrEqual(0)
  expect(latencyTooltipBounds.y + latencyTooltipBounds.height).toBeLessThanOrEqual(page.viewportSize()!.height + 1)
  await expect(latencyTooltip.locator('> div > div:first-child')).toHaveText(/^\d{4}-\d{2}-\d{2}$/)
  await expect.poll(async () => (await latencyTooltip.boundingBox())?.width ?? Number.POSITIVE_INFINITY).toBeLessThan(latencyBounds.width)
  await latencyChart.screenshot({ path: testInfo.outputPath('overview-model-latency-tooltip.png'), animations: 'disabled' })
  await page.mouse.move(latencyBounds.x + 50, latencyBounds.y + latencyBounds.height / 2)
  await expect(latencyTooltip).toBeHidden()
  await page.mouse.move(0, 0)
  const initialLatencySvg = await latencyChart.locator('svg').evaluateHandle(element => element)
  const refreshResponse = page.waitForResponse(response => new URL(response.url()).pathname.endsWith('/overview'))
  await page.getByRole('button', { name: '刷新概览', exact: true }).click()
  await refreshResponse
  await expect.poll(() => latencyChart.locator('svg').evaluate((element, initial) => element === initial, initialLatencySvg)).toBe(true)
  const channelLatency = page.locator('.m2-overview-analytics-panel[aria-label="渠道上游耗时"]')
  await expect(channelLatency.getByRole('img', { name: '近 24 小时各渠道成功请求 P50 与 P95 响应耗时，按 P95 从高到低排列' })).toBeVisible()
  await channelLatency.scrollIntoViewIfNeeded()
  await expect(channelLatency.locator('.m2-echart svg')).toBeVisible()
  await expect(channelLatency.locator('.m2-echart svg')).toContainText('主图渠道')
  await expect(channelLatency.locator('.m2-echart svg')).toContainText('备用渠道')
  await expect(page.getByRole('heading', { name: '渠道表现', exact: true })).toBeVisible()
  const channelPerformance = page.locator('.m2-overview-channel-row').filter({ hasText: '主图渠道' })
  await expect(channelPerformance).toContainText('OpenAI')
  await expect(channelPerformance.locator('.m2-overview-channel-rate')).toContainText('80.0%')
  await expect(channelPerformance.locator('.m2-overview-channel-rate small')).toContainText('P95 2.50 s')
  await expect(page.getByRole('heading', { name: '最近请求', exact: true })).toHaveCount(0)
  await expect(page.getByRole('heading', { name: '模型表现', exact: true })).toBeVisible()
  await expect.poll(() => page.locator('.m2-overview-sheet > div').evaluateAll(elements => elements.map(element => element.className))).toEqual([
    'm2-overview-top-grid',
    'm2-overview-analytics-grid',
    'm2-overview-operations-grid',
  ])
  const modelPerformance = page.locator('.m2-overview-model-row').filter({ hasText: 'studio-image' })
  await expect(modelPerformance).toContainText('已发布 · 完成 10 · 执行中 2')
  await expect(modelPerformance.locator('.m2-overview-model-rate')).toContainText('80.0%')
  await expect(modelPerformance.locator('.m2-overview-model-rate small')).toHaveText('P95 2.50 s')
  const modelDetails = modelPerformance.getByRole('button', { name: 'studio-image成功率详情', exact: true })
  if (testInfo.project.name === 'mobile') await modelDetails.tap()
  else await modelDetails.hover()
  await expect(hoverDetails).toBeVisible()
  await expect(hoverDetails).toContainText('studio-image')
  await expect(hoverDetails).toContainText('成功8')
  await expect(hoverDetails).toContainText('失败2')
  await expect(hoverDetails).toContainText('成功率待关注')
  await expect(modelDetails).toHaveAttribute('aria-expanded', 'true')
  const detailsBounds = (await hoverDetails.boundingBox())!
  expect(detailsBounds.x).toBeGreaterThanOrEqual(0)
  expect(detailsBounds.x + detailsBounds.width).toBeLessThanOrEqual(page.viewportSize()!.width)
  await page.screenshot({ path: testInfo.outputPath('overview-status-details.png'), animations: 'disabled' })
  if (testInfo.project.name === 'mobile') await modelDetails.tap()
  else {
    await hoverDetails.hover()
    await expect(hoverDetails).toBeVisible()
    await page.mouse.move(0, 0)
  }
  await expect(hoverDetails).toHaveCount(0)
  await expect(modelPerformance.locator('.m2-overview-performance-link')).toHaveAttribute('href', '/model-monitor')
  expect(modelRoutingRequests).toEqual([])
  expect(jobRequests).toEqual([])
  expect(overviewRequests.length).toBeGreaterThan(0)
  expect(pageErrors).toEqual([])
  await expect(page.getByRole('heading', { name: '模型状态', exact: true })).toHaveCount(0)
  await expect(page.getByRole('button', { name: '服务器状态', exact: true })).toHaveCount(0)
  if ((page.viewportSize()?.width ?? 1440) <= 900) {
    await expect.poll(() => page.locator('.m2-overview-top-grid').evaluate(element => getComputedStyle(element).gridTemplateColumns.split(' ').length)).toBe(1)
  }
  const calls = page.getByRole('img', { name: '近 24 小时各模型每小时完成任务数' })
  await calls.scrollIntoViewIfNeeded()
  const bounds = (await calls.boundingBox())!
  const callsFinalTick = (await calls.locator('svg text').filter({ hasText: /^[0-9]{2}:[0-9]{2}$/ }).last().boundingBox())!
  await page.mouse.move(callsFinalTick.x + callsFinalTick.width / 2, bounds.y + 100)
  const tooltip = page.locator('.m2-chart-tooltip:visible').last()
  await expect(tooltip).toBeVisible()
  await expect(tooltip).toContainText('studio-image')
  await expect(tooltip.locator('> div > div:first-child')).toHaveText(/^\d{4}-\d{2}-\d{2}$/)
  await expect(tooltip.locator('.m2-chart-tooltip-value')).toHaveText('8')
  await expect(tooltip.locator('.m2-chart-tooltip-value')).toHaveCSS('font-weight', '400')
  await expect(tooltip.locator('> div > div:first-child')).toHaveCSS('font-weight', '400')
  await expect(tooltip).not.toContainText('个任务')
  const tooltipBounds = (await tooltip.boundingBox())!
  expect(tooltipBounds.x).toBeGreaterThanOrEqual(bounds.x)
  expect(tooltipBounds.x + tooltipBounds.width).toBeLessThanOrEqual(bounds.x + bounds.width + 1)
  await calls.screenshot({ path: testInfo.outputPath('overview-calls-tooltip.png'), animations: 'disabled' })
  const modelLegend = calls.locator('svg text').filter({ hasText: /^studio-image$/ })
  const legendColor = (await modelLegend.getAttribute('fill'))!
  await modelLegend.click()
  await expect(modelLegend).not.toHaveAttribute('fill', legendColor)
  await modelLegend.click()
  await expect(modelLegend).toHaveAttribute('fill', legendColor)
  // Capture the resting page, not a scrolled chart interaction or focus state.
  await page.getByRole('heading', { name: '概览', exact: true, level: 1 }).click()
  await page.mouse.move(0, 0)
  await page.evaluate(() => window.scrollTo(0, 0))
  await expect(page.locator('.m2-chart-tooltip:visible')).toHaveCount(0)
  await page.screenshot({ path: testInfo.outputPath('overview-concurrency-and-calls.png'), fullPage: true, animations: 'disabled' })
  await noHorizontalOverflow(page)
  await page.getByRole('button', { name: '切换深色主题', exact: true }).click()
  await expect(page.locator('html')).toHaveAttribute('data-theme', 'dark')
  await page.screenshot({ path: testInfo.outputPath('overview-dark.png'), fullPage: true, animations: 'disabled' })
  await noHorizontalOverflow(page)
  expect(pageErrors).toEqual([])
})

test('模型趋势的长提示框可滚动查看全部模型', async ({ page }) => {
  await overviewOperatorMock(page, 'valid', 'multiple-points', 'valid', 'sample', 32)
  await page.goto('/login')
  await connect(page)
  const chart = page.getByRole('img', { name: '近 24 小时各模型每小时完成任务数' })
  await chart.scrollIntoViewIfNeeded()
  const bounds = (await chart.boundingBox())!
  const finalTick = (await chart.locator('svg text').filter({ hasText: /^[0-9]{2}:[0-9]{2}$/ }).last().boundingBox())!
  await page.mouse.move(finalTick.x + finalTick.width / 2, bounds.y + bounds.height / 2)
  const tooltip = page.locator('.m2-chart-tooltip:visible').filter({ hasText: 'studio-image-32' }).last()
  await expect(tooltip).toBeVisible()
  await expect(tooltip.locator('.m2-chart-tooltip-value')).toHaveCount(32)
  const scrollMetrics = await tooltip.evaluate(element => ({
    clientHeight: element.clientHeight,
    scrollHeight: element.scrollHeight,
    overflowY: getComputedStyle(element).overflowY,
  }))
  expect(scrollMetrics.overflowY).toBe('auto')
  expect(scrollMetrics.scrollHeight).toBeGreaterThan(scrollMetrics.clientHeight)
  expect(await tooltip.evaluate(element => element.parentElement === document.body)).toBe(true)
  await tooltip.evaluate(element => { element.scrollTop = element.scrollHeight })
  const lastRow = (await tooltip.locator('.m2-chart-tooltip-value').last().boundingBox())!
  const tooltipBounds = (await tooltip.boundingBox())!
  expect(lastRow.y + lastRow.height).toBeLessThanOrEqual(tooltipBounds.y + tooltipBounds.height + 1)
})

test('实时并发轮询只更新并发，不重绘历史图表或重置图例', async ({ page }) => {
  const historyRequests: string[] = []
  let runtimeRequests = 0
  page.on('request', request => {
    const path = new URL(request.url()).pathname
    if (/\/(overview|models\/statistics|channels\/statistics)$/.test(path)) historyRequests.push(request.url())
  })
  await page.clock.install({ time: new Date('2026-10-26T12:34:00Z') })
  await overviewOperatorMock(page)
  await page.route('**/channels/runtime?**', async route => {
    runtimeRequests++
    const refreshed = runtimeRequests > 0
    const data = overviewChannels.map((channel, index) => {
      const in_flight = index === 0 ? refreshed ? 5 : 2 : refreshed ? 2 : 1
      return { channel_id: channel.id, in_flight, limit: channel.max_remote_operations, available: Math.max(0, channel.max_remote_operations - in_flight), captured_at: new Date().toISOString() }
    })
    await json(route, { data })
  })
  await page.goto('/login')
  await connect(page)
  const totalConcurrency = page.locator('.m2-overview-capacity-facts > div').filter({ hasText: '全渠道并发' }).locator('strong')
  await expect(totalConcurrency).toHaveText('3')
  expect(runtimeRequests).toBe(0)
  await initializeOverviewCharts(page)
  await expect(page.locator('.m2-overview-sheet .m2-echart svg')).toHaveCount(5)

  const resultChart = page.locator('.m2-overview-analytics-panel[aria-label="调用结果趋势"] .m2-echart svg')
  const successLegend = resultChart.locator('text').filter({ hasText: /^成功$/ }).first()
  const selectedColor = await successLegend.getAttribute('fill')
  await successLegend.click()
  await expect(successLegend).not.toHaveAttribute('fill', selectedColor!)
  const hiddenColor = await successLegend.getAttribute('fill')
  await page.mouse.move(0, 0)
  // Finish initial/legend animation before observing: only the runtime query's
  // next 30-second tick is allowed to make changes in the following interval.
  await page.clock.pauseAt(new Date(await page.evaluate(() => Date.now()) + 500))
  await page.clock.runFor(500)
  const historicalRequestSnapshot = [...historyRequests]
  expect(historicalRequestSnapshot.length).toBeGreaterThan(0)
  await page.evaluate(() => {
    const mutations: string[] = []
    const charts = document.querySelectorAll('.m2-overview-sheet .m2-echart')
    const observers = Array.from(charts, chart => {
      const observer = new MutationObserver(records => {
        mutations.push(...records.map(record => `${record.type}:${(record.target as Element).nodeName}:${record.attributeName ?? ''}`))
      })
      // Observe the wrapper too, so replacing its entire SVG cannot evade this
      // check. No private ECharts instance or internal model is inspected.
      observer.observe(chart, { subtree: true, attributes: true, childList: true, characterData: true })
      return observer
    })
    ;(window as unknown as { chartMutations: () => string[] }).chartMutations = () => {
      observers.forEach(observer => observer.disconnect())
      return mutations
    }
  })

  const runtimeTick = page.waitForResponse(response => new URL(response.url()).pathname.endsWith('/channels/runtime'))
  await page.clock.runFor(30_000)
  await runtimeTick
  await page.clock.runFor(400)
  await expect(totalConcurrency).toHaveText('7')
  expect(runtimeRequests).toBe(1)
  expect(historyRequests).toEqual(historicalRequestSnapshot)
  await expect(successLegend).toHaveAttribute('fill', hiddenColor!)
  expect(await page.evaluate(() => (window as unknown as { chartMutations: () => string[] }).chartMutations())).toEqual([])
})

test('手动刷新复用概览并发快照，不额外请求实时接口', async ({ page }) => {
  let overviewRequests = 0
  let runtimeRequests = 0
  page.on('request', request => {
    const pathname = new URL(request.url()).pathname
    if (pathname.endsWith('/overview')) overviewRequests++
    if (pathname.endsWith('/channels/runtime')) runtimeRequests++
  })
  await overviewOperatorMock(page)
  await page.goto('/login')
  await connect(page)
  await expect(page.locator('.m2-overview-summary-card').nth(1).locator('.m2-overview-summary-card-value')).toHaveText('8')
  expect(overviewRequests).toBe(1)
  expect(runtimeRequests).toBe(0)

  const refreshed = page.waitForResponse(response => new URL(response.url()).pathname.endsWith('/overview'))
  await page.getByRole('button', { name: '刷新概览', exact: true }).click()
  await refreshed
  expect(overviewRequests).toBe(2)
  expect(runtimeRequests).toBe(0)
})

test.describe('概览时间筛选', () => {
test.use({ timezoneId: 'America/New_York' })

test('查询时间下拉在鼠标悬浮和键盘移动时清晰高亮', async ({ page }, testInfo) => {
  test.skip(testInfo.project.name === 'mobile', '鼠标悬浮反馈在桌面验证')
  await overviewOperatorMock(page)
  await page.goto('/login')
  await connect(page)
  for (const theme of ['light', 'dark']) {
    if (theme === 'dark') await page.getByRole('button', { name: '切换深色主题', exact: true }).click()
    await page.getByRole('button', { name: /^查询时间，当前为/ }).click()
    const query = page.getByRole('dialog', { name: '查询时间', exact: true })
    await query.getByRole('combobox', { name: '时间范围', exact: true }).click()
    const option = page.getByRole('option', { name: '近 7 天', exact: true })
    await option.hover()
    await expect(option).toHaveAttribute('data-highlighted', '')
    const hoverColor = await option.evaluate(element => getComputedStyle(element).getPropertyValue('--m2-accent-soft').trim())
    const toRgb = (hex: string) => `rgb(${[1, 3, 5].map(index => Number.parseInt(hex.slice(index, index + 2), 16)).join(', ')})`
    await expect(option).toHaveCSS('background-color', toRgb(hoverColor))
    await expect(option).toHaveAttribute('aria-selected', 'false')
    await expect(page.getByRole('option', { name: '近 24 小时', exact: true })).toHaveAttribute('data-state', 'checked')
    await page.keyboard.press('ArrowDown')
    const next = page.getByRole('option', { name: '近 30 天', exact: true })
    await expect(next).toHaveAttribute('data-highlighted', '')
    await expect(next).toHaveCSS('background-color', toRgb(hoverColor))
    await page.screenshot({ path: testInfo.outputPath(`query-menu-${theme}.png`) })
    await expect(option).not.toHaveAttribute('data-highlighted', '')
    await expect(option).toHaveCSS('background-color', 'rgba(0, 0, 0, 0)')
    await page.keyboard.press('Escape')
    await query.getByRole('button', { name: '取消', exact: true }).click()
    await expect(page.locator('.m2-overview-range-label')).toHaveText('近 24 小时')
  }
})

test('已有时间可用数字分段覆盖，起止时间独立并按北京时间查询', async ({ page }) => {
  await page.clock.setFixedTime(new Date('2026-10-26T12:34:00Z'))
  await overviewOperatorMock(page)
  await page.goto('/login')
  await connect(page)
  await page.getByRole('button', { name: /^查询时间，当前为/ }).click()
  const query = page.getByRole('dialog', { name: '查询时间', exact: true })
  await chooseOverviewRangePreset(page, query.getByRole('combobox', { name: '时间范围', exact: true }), '自定义时间')
  const from = query.getByLabel('开始时间', { exact: true })
  const to = query.getByLabel('结束时间', { exact: true })
  await expect(from).toHaveValue('20:34')
  await expect(to).toHaveValue('20:34')
  await from.fill('18:27')
  await expect(from).toHaveValue('18:27')
  await expect(to).toHaveValue('20:34')
  await to.fill('23:55')
  await expect(to).toHaveValue('23:55')
  await expect(from).toHaveValue('18:27')
  const request = page.waitForRequest(request => {
    const url = new URL(request.url())
    return url.pathname.endsWith('/overview') && url.searchParams.get('from') === '2026-10-25T10:27:00.000Z' && url.searchParams.get('to') === '2026-10-26T15:55:00.000Z'
  })
  await query.getByRole('button', { name: '应用查询', exact: true }).click()
  await request
  await expect(query).toHaveCount(0)
  await page.getByRole('button', { name: /^查询时间，当前为/ }).click()
  await expect(from).toHaveValue('18:27')
  await expect(to).toHaveValue('23:55')
})

test('概览不显示统一处理提醒并保留四项摘要指标', async ({ page }, testInfo) => {
  await page.setViewportSize(testInfo.project.name === 'mobile' ? { width: 375, height: 844 } : { width: 1280, height: 1000 })
  await page.clock.setFixedTime(new Date('2026-10-26T12:34:00Z'))
  const statisticsRequests: string[] = []
  page.on('request', request => {
    const pathname = new URL(request.url()).pathname
    if (pathname.endsWith('/overview') || pathname.endsWith('/models/statistics') || pathname.endsWith('/channels/statistics')) statisticsRequests.push(request.url())
  })
  await overviewOperatorMock(page)
  await page.goto('/login')
  await connect(page)

  await expect(page.getByRole('heading', { name: '需要处理', exact: true })).toHaveCount(0)
  await expect(page.locator('.m2-overview-attention')).toHaveCount(0)
  await expect(page.getByRole('heading', { name: '运行正常', exact: true })).toHaveCount(0)
  const metrics = page.locator('.m2-overview-summary-card')
  await expect(metrics).toHaveCount(4)
  await expect(metrics.nth(0).locator('.m2-overview-summary-card-icon svg')).toHaveClass(/lucide-circle-gauge/)
  await expect(metrics.nth(1).locator('.m2-overview-summary-card-icon svg')).toHaveClass(/lucide-circle-check-big|lucide-circle-check/)
  await expect(metrics.nth(2).locator('.m2-overview-summary-card-icon svg')).toHaveClass(/lucide-circle-x/)
  await expect(metrics.nth(3).locator('.m2-overview-summary-card-icon svg')).toHaveClass(/lucide-timer/)

  await expect(page.locator('.m2-overview-sheet .m2-echart')).toHaveCount(5)
  const initialRequestCount = statisticsRequests.length
  const queryButton24h = page.getByRole('button', { name: /查询时间，当前为近 24 小时/ })
  const buttonStyle = await queryButton24h.evaluate(element => ({ height: getComputedStyle(element).height, radius: getComputedStyle(element).borderRadius, background: getComputedStyle(element).backgroundColor }))
  await expect(page.getByRole('button', { name: '刷新概览', exact: true })).toHaveCSS('height', buttonStyle.height)
  await expect(page.getByRole('button', { name: '刷新概览', exact: true })).toHaveCSS('border-radius', buttonStyle.radius)
  await queryButton24h.click()
  const query = page.getByRole('dialog').filter({ has: page.getByRole('heading', { name: '查询时间', exact: true }) })
  await expect(query).toBeVisible()
  const rangeSelect = query.getByRole('combobox', { name: '时间范围', exact: true })
  await expect(rangeSelect).toBeFocused()
  await expect(query.locator('input[type="datetime-local"], input[type="date"]')).toHaveCount(0)
  await expect(page.locator('.m2-calendar')).toHaveCount(0)
  await chooseOverviewRangePreset(page, rangeSelect, '近 7 天')
  expect(statisticsRequests).toHaveLength(initialRequestCount)
  await query.getByRole('button', { name: '取消', exact: true }).click()
  await expect(queryButton24h).toBeFocused()
  await expect(page.locator('.m2-overview-range-label')).toHaveText('近 24 小时')
  expect(statisticsRequests).toHaveLength(initialRequestCount)
  await queryButton24h.click()
  await expect(rangeSelect).toContainText('近 24 小时')
  await chooseOverviewRangePreset(page, rangeSelect, '自定义时间')
  const dateRange = query.getByRole('button', { name: '选择日期范围', exact: true })
  await selectOverviewCalendarRange(page, query, '2026-10-01', '2026-10-23')
  await expect(dateRange).toContainText('2026-10-01')
  await expect(dateRange).toContainText('2026-10-23')
  await expect(page.locator('.m2-calendar')).toHaveCount(0)
  await query.getByLabel('开始时间', { exact: true }).fill('00:05')
  await query.getByLabel('结束时间', { exact: true }).fill('23:55')
  await expect(query.getByLabel('开始时间', { exact: true })).toHaveAttribute('type', 'time')
  await expect(query).toContainText('范围不超过 31 天')
  const applyButton = query.getByRole('button', { name: '应用查询', exact: true })
  // The query and its submit action share the same compact button size.
  await expect(applyButton).toHaveCSS('height', buttonStyle.height)
  await expect(query.getByRole('button', { name: '取消', exact: true })).toHaveCSS('height', buttonStyle.height)
  await expect(applyButton).toHaveCSS('border-radius', buttonStyle.radius)
  await expect(applyButton).not.toHaveCSS('background-color', buttonStyle.background)
  const dateRangeBounds = (await dateRange.boundingBox())!
  const startTimeBounds = (await query.getByLabel('开始时间', { exact: true }).boundingBox())!
  const endTimeBounds = (await query.getByLabel('结束时间', { exact: true }).boundingBox())!
  expect(startTimeBounds.y).toBeGreaterThan(dateRangeBounds.y)
  if ((page.viewportSize()?.width ?? 1440) <= 600) expect(endTimeBounds.y).toBeGreaterThan(startTimeBounds.y)
  else expect(endTimeBounds.y).toBeCloseTo(startTimeBounds.y, 0)
  await noHorizontalOverflow(page)
  await query.screenshot({ path: testInfo.outputPath('overview-query-custom.png'), animations: 'disabled' })
  // Browser timezone is New York: HH:mm still means Beijing wall-clock time.
  expect(await page.evaluate(() => Intl.DateTimeFormat().resolvedOptions().timeZone)).toBe('America/New_York')
  const customWindow = { from: '2026-09-30T16:05:00.000Z', to: '2026-10-23T15:55:00.000Z' }
  const expectedRangeLabel = '2026-10-01 00:05 – 2026-10-23 23:55'
  const overviewRequest = page.waitForRequest(request => {
    const url = new URL(request.url())
    return url.pathname.endsWith('/overview') && url.searchParams.get('from') === customWindow.from && url.searchParams.get('to') === customWindow.to
  })
  await query.getByRole('button', { name: '应用查询', exact: true }).click()
  await overviewRequest
  await expect.poll(() => statisticsRequests.length).toBe(initialRequestCount + 1)
  for (const request of statisticsRequests.slice(initialRequestCount)) {
    const url = new URL(request)
    expect(url.searchParams.get('from')).toBe(customWindow.from)
    expect(url.searchParams.get('to')).toBe(customWindow.to)
  }
  await expect(query).toHaveCount(0)
  await expect(metrics).toHaveCount(4)
  await expect(page.locator('.m2-overview-range-label')).toHaveText(expectedRangeLabel)
  const labelBounds = await metrics.evaluateAll(cards => cards.map(card => {
    const label = card.querySelector<HTMLElement>('.m2-overview-summary-card-label')!
    const icon = card.querySelector<HTMLElement>('.m2-overview-summary-card-icon')!
    const cardRect = card.getBoundingClientRect()
    const labelRect = label.getBoundingClientRect()
    const iconRect = icon.getBoundingClientRect()
    return {
      insideCard: labelRect.left >= cardRect.left && labelRect.right <= cardRect.right && labelRect.top >= cardRect.top && labelRect.bottom <= cardRect.bottom,
      beforeIcon: labelRect.right <= iconRect.left,
    }
  }))
  expect(labelBounds).toEqual(Array.from({ length: 4 }, () => ({ insideCard: true, beforeIcon: true })))
  await page.locator('.m2-overview-summary-grid').screenshot({ path: testInfo.outputPath('overview-summary-custom-range.png'), animations: 'disabled' })
  await noHorizontalOverflow(page)

  await page.getByRole('button', { name: `查询时间，当前为${expectedRangeLabel}`, exact: true }).click()
  await chooseOverviewRangePreset(page, rangeSelect, '近 30 天')
  await query.getByRole('button', { name: '应用查询', exact: true }).click()
  await expect(query).toHaveCount(0)
  await expect(page.locator('.m2-overview-range-label')).toHaveText('近 30 天')
  await page.locator('.m2-overview-summary-grid').screenshot({ path: testInfo.outputPath('overview-summary-30-days.png'), animations: 'disabled' })
  const queryButton = page.getByRole('button', { name: /查询时间，当前为近 30 天/ })
  await queryButton.click()
  await chooseOverviewRangePreset(page, rangeSelect, '近 7 天')
  await query.getByRole('button', { name: '应用查询', exact: true }).click()
  await expect(query).toHaveCount(0)
  await expect(page.locator('.m2-overview-range-label')).toHaveText('近 7 天')
  const sevenDayQueryButton = page.getByRole('button', { name: /查询时间，当前为近 7 天/ })
  await sevenDayQueryButton.click()
  await expect(rangeSelect).toBeFocused()
  await page.keyboard.press('Escape')
  await expect(query).toHaveCount(0)
  await expect(sevenDayQueryButton).toBeFocused()
})

test('概览查询校验范围并在48小时边界与跨年时显示清晰日期轴', async ({ page }, testInfo) => {
  await page.emulateMedia({ reducedMotion: 'reduce' })
  await page.setViewportSize(testInfo.project.name === 'mobile' ? { width: 375, height: 844 } : { width: 1280, height: 1000 })
  await page.clock.setFixedTime(new Date('2026-10-26T12:34:00Z'))
  const statisticsRequests: string[] = []
  page.on('request', request => {
    const path = new URL(request.url()).pathname
    if (path.endsWith('/overview') || path.endsWith('/models/statistics') || path.endsWith('/channels/statistics')) statisticsRequests.push(request.url())
  })
  await overviewOperatorMock(page)
  await page.goto('/login')
  await connect(page)
  await expect(page.locator('.m2-overview-sheet .m2-echart')).toHaveCount(5)
  const query = page.getByRole('dialog', { name: '查询时间', exact: true })
  async function fillRange(fromDate: string, fromTime: string, toDate: string, toTime: string) {
    await selectOverviewCalendarRange(page, query, fromDate, toDate)
    await query.getByLabel('开始时间', { exact: true }).fill(fromTime)
    await query.getByLabel('结束时间', { exact: true }).fill(toTime)
  }
  async function applyRange(fromDate: string, fromTime: string, toDate: string, toTime: string) {
    await page.getByRole('button', { name: /^查询时间，当前为/ }).click()
    await chooseOverviewRangePreset(page, query.getByRole('combobox', { name: '时间范围', exact: true }), '自定义时间')
    await fillRange(fromDate, fromTime, toDate, toTime)
    const requestCount = statisticsRequests.length
    await query.getByRole('button', { name: '应用查询', exact: true }).click()
    await expect(query).toHaveCount(0)
    await expect.poll(() => statisticsRequests.length).toBe(requestCount + 1)
    await noHorizontalOverflow(page)
  }
  const calls = page.locator('.m2-overview-calls .m2-echart')
  const results = page.getByRole('region', { name: '调用结果趋势', exact: true }).locator('.m2-echart')
  const latency = page.getByRole('region', { name: '模型上游耗时', exact: true }).locator('.m2-echart')
  const timeCharts = [calls, results, latency]
  await applyRange('2026-10-01', '08:00', '2026-10-03', '08:00')
  await expect(calls).toHaveAttribute('aria-label', /各模型每小时完成任务数$/)
  for (const chart of timeCharts) {
    await chart.scrollIntoViewIfNeeded()
    await expect(chart.locator('svg text').filter({ hasText: /^10-0[123]$/ }).first()).toBeVisible()
    await expect(chart.locator('svg text').filter({ hasText: /^[0-9]{2}:[0-9]{2}$/ }).first()).toBeVisible()
    expect(await chart.locator('svg text').filter({ hasText: /^10-0[123]$|^[0-9]{2}:[0-9]{2}$/ }).evaluateAll(elements => elements.every(element => {
      const chart = element.closest('svg')!.getBoundingClientRect()
      const label = element.getBoundingClientRect()
      return label.left >= chart.left && label.right <= chart.right + 1 && label.bottom <= chart.bottom + 1
    }))).toBe(true)
  }
  await applyRange('2026-10-01', '08:00', '2026-10-03', '08:01')
  await expect(calls).toHaveAttribute('aria-label', /各模型每天完成任务数$/)
  for (const chart of timeCharts) {
    await expect(chart.locator('svg text').filter({ hasText: /^10-0[123]$/ }).first()).toBeVisible()
    await expect(chart.locator('svg text').filter({ hasText: /^[0-9]{2}:[0-9]{2}$/ })).toHaveCount(0)
  }
  await applyRange('2025-12-15', '00:00', '2026-01-15', '00:00')
  for (const chart of timeCharts) {
    await expect(chart.locator('svg text').filter({ hasText: /^2025-12-[0-9]{2}$/ }).first()).toBeVisible()
    await expect(chart.locator('svg text').filter({ hasText: /^2026-01-[0-9]{2}$/ }).first()).toBeVisible()
    expect(await chart.locator('svg text').filter({ hasText: /^202[56]-[0-9]{2}-[0-9]{2}$/ }).evaluateAll(elements => elements.every(element => {
      const chart = element.closest('svg')!.getBoundingClientRect()
      const label = element.getBoundingClientRect()
      return label.left >= chart.left && label.right <= chart.right + 1 && label.bottom <= chart.bottom + 1
    }))).toBe(true)
    await chart.scrollIntoViewIfNeeded()
    const bounds = (await chart.boundingBox())!
    const finalTick = (await chart.locator('svg text').filter({ hasText: '2026-01-14' }).last().boundingBox())!
    await page.mouse.move(finalTick.x + finalTick.width / 2, bounds.y + 100)
    const tooltip = page.locator('.m2-chart-tooltip:visible').filter({ hasText: chart === results ? '成功' : 'studio-image' }).last()
    await expect(tooltip).toBeVisible()
    await expect(tooltip).toContainText('2026-01-14')
    await expect(tooltip.locator('.m2-chart-tooltip-value')).not.toHaveCount(0)
  }
  await page.getByRole('heading', { name: '概览', exact: true, level: 1 }).click()
  await page.mouse.move(0, 0)
  await page.screenshot({ path: testInfo.outputPath('overview-cross-year-31-days.png'), fullPage: true, animations: 'disabled' })
  await page.getByRole('button', { name: /^查询时间，当前为/ }).click()
  const requestCount = statisticsRequests.length
  for (const invalid of [
    ['2025-12-14', '00:00', '2026-01-15', '00:00', '最多 31 天'],
    ['2026-01-15', '12:00', '2026-01-15', '11:00', '结束时间须晚于开始时间'],
    ['2026-01-01', '', '2026-01-02', '00:00', '24 小时'],
  ]) {
    await fillRange(invalid[0], invalid[1], invalid[2], invalid[3])
    await query.getByRole('button', { name: '应用查询', exact: true }).click()
    await expect(query.getByRole('alert')).toContainText(invalid[4])
    expect(statisticsRequests).toHaveLength(requestCount)
  }
  await query.getByRole('button', { name: '取消', exact: true }).click()
  await expect(page.locator('.m2-overview-range-label')).toHaveText('2025-12-15 00:00 – 2026-01-15 00:00')
  await noHorizontalOverflow(page)
})
})

test('并发快照响应缺少渠道时显示不可用，不误报为空闲', async ({ page }) => {
  await overviewOperatorMock(page, 'malformed')
  await page.goto('/login')
  await connect(page)

  await expect(page.getByText('并发快照暂不可用', { exact: true })).toBeVisible()
  await expect(page.locator('.m2-overview-summary-card').nth(3).locator('.m2-overview-summary-card-value')).toHaveText('15.0 s')
  await expect(page.locator('.m2-overview-capacity-value strong')).toHaveText('—')
  await expect(page.getByRole('progressbar', { name: '有限额渠道并发占用' })).toHaveCount(0)
})

test('概览空态与有数据等高，并保留实时并发进度', async ({ page }, testInfo) => {
  await page.setViewportSize(page.viewportSize()?.width && page.viewportSize()!.width <= 800 ? { width: 375, height: 844 } : { width: 1280, height: 1000 })
  await overviewOperatorMock(page, 'valid', 'multiple-points', 'valid', 'empty')
  await page.goto('/login')
  await connect(page)

  await expect(page.locator('.m2-overview-summary-card-value')).toHaveCount(4)
  await expect(page.locator('.m2-overview-summary-card-value').first()).toHaveText('—')
  await expect(page.getByRole('progressbar', { name: '有限额渠道并发占用' })).toHaveAttribute('aria-valuenow', '25')
  await expect(page.locator('.m2-overview-capacity-slots > span.is-filled')).toHaveCount(16)
  await expect(page.locator('.m2-overview-calls-plot > .m2-overview-empty')).toBeVisible()
  const emptyPanels = page.locator('.m2-overview-analytics-panel > .m2-overview-empty')
  await expect(emptyPanels).toHaveCount(4)
  await expect(page.locator('.m2-overview-sheet .m2-echart')).toHaveCount(0)
  await page.evaluate(() => document.fonts.ready)
  const measureChartHeights = () => page.evaluate(() => {
    const selectors = ['.m2-overview-calls', '.m2-overview-calls-plot', '.m2-overview-analytics-panel', '.m2-overview-analytics-panel > :is(.m2-echart, .m2-overview-empty)']
    return selectors.flatMap(selector => Array.from(document.querySelectorAll(selector), element => element.getBoundingClientRect().height))
  })
  const emptyHeights = await measureChartHeights()
  await page.screenshot({ path: testInfo.outputPath('overview-empty-stable-height.png'), fullPage: true, animations: 'disabled' })
  await noHorizontalOverflow(page)

  // Compare the same panels in the same viewport after data arrives.
  await page.unroute('**/operator/v1/**')
  await overviewOperatorMock(page)
  await page.getByRole('button', { name: '刷新概览', exact: true }).click()
  await expect(page.locator('.m2-overview-sheet .m2-echart')).toHaveCount(5)
  const populatedHeights = await measureChartHeights()
  expect(populatedHeights).toHaveLength(emptyHeights.length)
  for (let index = 0; index < emptyHeights.length; index++) {
    expect(Math.abs(populatedHeights[index] - emptyHeights[index]), `chart panel/slot ${index} retains its height`).toBeLessThanOrEqual(1)
  }
  await testInfo.attach('overview-state-heights', { body: JSON.stringify({ emptyHeights, populatedHeights }), contentType: 'application/json' })
  await noHorizontalOverflow(page)
})

test('统一概览摘要直接提供完成耗时', async ({ page }) => {
    await overviewOperatorMock(page, 'valid', 'multiple-points', 'empty')
    await page.goto('/login')
    await connect(page)
    const metrics = page.locator('.m2-overview-summary-card')
    await expect(metrics.nth(0).locator('.m2-overview-summary-card-value')).toHaveText('80.0%')
    await expect(metrics.nth(1).locator('.m2-overview-summary-card-value')).toHaveText('8')
    await expect(metrics.nth(2).locator('.m2-overview-summary-card-value')).toHaveText('2')
    await expect(metrics.nth(3).locator('.m2-overview-summary-card-value')).toHaveText('—')
    await expect(metrics.nth(3)).toContainText('暂无成功任务耗时样本')
    await expect(page.locator('.m2-overview-capacity-value strong')).toHaveText('2')
    await expect(page.locator('.m2-overview-sheet .m2-echart')).toHaveCount(5)
    await noHorizontalOverflow(page)
  })

test('桌面导航栏折叠保留图标提示并记录偏好', async ({ page }) => {
  test.skip((page.viewportSize()?.width ?? 1440) <= 800, '此交互只适用于桌面侧栏')
  await operatorMock(page)
  await page.goto('/channels')
  await connect(page)
  const sidebar = page.locator('#m2-sidebar')
  const channelLink = sidebar.locator('.m2-nav-item').filter({ hasText: '上游渠道' })
  await expect(channelLink).toHaveClass(/is-active/)
  await expect(channelLink).toHaveCSS('display', 'flex')
  const iconBox = await channelLink.locator('.m2-nav-icon').boundingBox()
  const labelBox = await channelLink.locator('.m2-nav-label').boundingBox()
  expect(iconBox).not.toBeNull()
  expect(labelBox).not.toBeNull()
  expect(labelBox!.x).toBeGreaterThan(iconBox!.x)
  await page.getByRole('button', { name: '收起侧边栏', exact: true }).click()
  await expect(sidebar).toHaveClass(/is-collapsed/)
  await expect(sidebar).toHaveCSS('width', '56px')
  await channelLink.hover()
  await expect(page.getByRole('tooltip')).toHaveText('上游渠道')
  await expect.poll(() => page.evaluate(() => localStorage.getItem('media2api.sidebar-collapsed'))).toBe('true')
  await page.screenshot({ path: '../output/playwright/console-shell-review-collapsed-desktop.png', fullPage: true, animations: 'disabled' })
  await page.getByRole('button', { name: '展开侧边栏', exact: true }).click()
  await expect(sidebar).not.toHaveClass(/is-collapsed/)
  await expect(sidebar).toHaveCSS('width', '208px')
  await expect.poll(() => page.evaluate(() => localStorage.getItem('media2api.sidebar-collapsed'))).toBe('false')
})

test('概览图表加载后收起侧栏不等待主布局动画', async ({ page }) => {
  test.skip((page.viewportSize()?.width ?? 1440) <= 800, '此交互只适用于桌面侧栏')
  await overviewOperatorMock(page)
  await page.goto('/login')
  await connect(page)
  await initializeOverviewCharts(page)
  await page.evaluate(() => window.scrollTo(0, 0))

  const app = page.locator('.m2-app')
  const transition = await app.evaluate(element => getComputedStyle(element).transition)
  expect(transition).not.toContain('grid-template-columns')
  await page.getByRole('button', { name: '收起侧边栏', exact: true }).click()
  await expect(page.locator('#m2-sidebar')).toHaveClass(/is-collapsed/)
  await expect(page.locator('.m2-overview-sheet .m2-echart svg')).toHaveCount(5)
  await noHorizontalOverflow(page)
})

test('导航在 800px 临界点切换为移动抽屉且不产生横向溢出', async ({ page }, testInfo) => {
  await operatorMock(page)
  await page.goto('/channels')
  await connect(page)
  const sidebar = page.locator('#m2-sidebar')
  const menu = page.getByRole('button', { name: '打开导航', exact: true })

  await page.setViewportSize({ width: 320, height: 844 })
  await expect(menu).toBeVisible()
  await expect(sidebar).toHaveCSS('visibility', 'hidden')
  await noHorizontalOverflow(page)

  await page.setViewportSize({ width: 349, height: 844 })
  await expect(menu).toBeVisible()
  await expect(sidebar).toHaveCSS('visibility', 'hidden')
  await noHorizontalOverflow(page)
  await page.screenshot({ path: testInfo.outputPath(`shell-349-${testInfo.project.name}.png`), fullPage: true, animations: 'disabled' })

  await page.setViewportSize({ width: 801, height: 844 })
  await expect(sidebar).toHaveCSS('position', 'sticky')
  await expect(sidebar.locator('.m2-nav-label').first()).toBeVisible()
  await expect(menu).toBeHidden()
  await noHorizontalOverflow(page)
  await page.screenshot({ path: testInfo.outputPath(`shell-801-${testInfo.project.name}.png`), fullPage: true, animations: 'disabled' })
  await page.getByRole('button', { name: '收起侧边栏', exact: true }).click()
  await expect(sidebar).toHaveCSS('width', '56px')

  await page.setViewportSize({ width: 800, height: 844 })
  await expect(menu).toBeVisible()
  await expect(sidebar).toHaveCSS('visibility', 'hidden')
  await menu.click()
  await expect(sidebar).toBeVisible()
  await expect(sidebar.getByRole('navigation', { name: '主导航' })).toBeVisible()
  await expect(sidebar.locator('.m2-brand strong')).toBeVisible()
  await expect(sidebar.locator('.m2-nav-label').first()).toBeVisible()
  await noHorizontalOverflow(page)
  await page.screenshot({ path: testInfo.outputPath(`shell-drawer-800-${testInfo.project.name}.png`), fullPage: true, animations: 'disabled' })
})

test('登录令牌长度在本地验证，显示切换和回车提交可用，等待时不能重复提交', async ({ page }) => {
  let tenantReads = 0
  let release!: () => void
  const responseGate = new Promise<void>(resolve => { release = resolve })
  await page.route('**/operator/v1/**', async route => {
    expect(route.request().headers().authorization).toBe(`Bearer ${testToken}`)
    const path = new URL(route.request().url()).pathname
    if (path === '/operator/v1/tenants') {
      tenantReads++
      await responseGate
      return json(route, { object: 'list', data: [tenant] })
    }
    if (path.endsWith('/public-models')) return json(route, { object: 'list', data: [] })
    return json(route, {}, 500)
  })
  const destination = '/playground'
  await page.goto(destination)
  const input = page.getByLabel('管理令牌', { exact: true })
  await expect(input).toHaveAttribute('type', 'password')
  await input.fill('123456')
  await page.getByRole('button', { name: '登录', exact: true }).click()
  await expect(page.getByRole('alert')).toContainText('32 字节')
  expect(tenantReads).toBe(0)
  await page.getByRole('button', { name: '显示管理令牌', exact: true }).click()
  await expect(input).toHaveAttribute('type', 'text')
  await page.getByRole('button', { name: '隐藏管理令牌', exact: true }).click()
  await expect(input).toHaveAttribute('type', 'password')
  await input.fill(testToken)
  await input.press('Enter')
  await expect(page.getByRole('button', { name: '登录中…', exact: true })).toBeDisabled()
  await expect(input).toBeDisabled()
  await expect.poll(() => tenantReads).toBe(1)
  await page.keyboard.press('Enter')
  expect(tenantReads).toBe(1)
  release()
  await expect(page).toHaveURL(/\/playground$/)
  await expect(page.getByRole('heading', { level: 1, name: '测试运行', exact: true })).toBeVisible()
  await expectOperatorTokenStorage(page, true)
})

test('无效管理令牌停留在登录页，失败后清空输入并显示错误', async ({ page }) => {
  await page.route('**/operator/v1/**', route => json(route, {
    error: { code: 'unauthorized', message: 'Invalid operator token', request_id: 'browser-unauthorized' },
  }, 401))
  await page.goto('/')
  await page.getByLabel('管理令牌', { exact: true }).fill(testToken)
  await page.getByRole('button', { name: '登录', exact: true }).click()
  await expect(page).toHaveURL(/\/login$/)
  await expect(page.getByRole('form', { name: '登录', exact: true })).toBeVisible()
  await expect(page.getByRole('alert')).toHaveCount(1)
  await expect(page.getByRole('alert')).toBeVisible()
  await expect(page.getByLabel('管理令牌', { exact: true })).toHaveValue('')
  await expect(page.getByRole('button', { name: '退出登录', exact: true })).toHaveCount(0)
  await expect(page.getByRole('navigation', { name: '主导航' })).toHaveCount(0)
  await expectOperatorTokenStorage(page, false)
  await noHorizontalOverflow(page)
})

test('登录后在已安装插件中本地搜索，退出清除访问权限且刷新保持登录', async ({ page }) => {
  const kinds: (string | null)[] = []
  await operatorMock(page, async (route, url) => {
    kinds.push(url.searchParams.get('kind'))
    await json(route, catalog([descriptor('gemini', 'Gemini 上游验收', 'provider'), descriptor('openai', 'OpenAI 对外验收')]))
  })
  await page.goto('/')
  await connect(page)
  await navigate(page, '协议插件', '/plugins')
  await expect(page.getByRole('heading', { name: 'OpenAI 对外验收', exact: true })).toBeVisible()
  const search = page.getByRole('textbox', { name: '筛选已安装插件', exact: true })
  await search.fill('OpenAI')
  await expect(page.getByRole('heading', { name: 'Gemini 上游验收', exact: true })).toHaveCount(0)
  await expect(page.getByRole('heading', { name: 'OpenAI 对外验收', exact: true })).toBeVisible()
  await search.fill('Gemini')
  await expect(page.getByRole('heading', { name: 'Gemini 上游验收', exact: true })).toBeVisible()
  await expect(page.getByRole('heading', { name: 'OpenAI 对外验收', exact: true })).toHaveCount(0)
  expect(kinds).toEqual([null])
  await page.getByRole('button', { name: /^Gemini 上游验收/ }).click()
  const detail = page.getByRole('dialog', { name: 'Gemini 上游验收', exact: true })
  await detail.getByRole('button', { name: '技术元数据', exact: true }).click()
  await expect(detail.getByText('gemini-generate-content-v1', { exact: true })).toBeVisible()
  await expect(detail.getByText('v1', { exact: true }).first()).toBeVisible()
  await noHorizontalOverflow(page)
  await page.getByRole('button', { name: '关闭插件详情' }).click()
  if ((page.viewportSize()?.width ?? 1440) <= 800) await page.getByRole('button', { name: '打开导航', exact: true }).click()
  await page.getByRole('button', { name: '退出登录', exact: true }).click()
  await expect(page).toHaveURL(/\/login$/)
  await expect(page.getByRole('heading', { name: 'Gemini 上游验收', exact: true })).toHaveCount(0)
  await expect(page.getByRole('navigation', { name: '主导航' })).toHaveCount(0)
  await page.goBack()
  await expect(page).toHaveURL(/\/login$/)
  await expect(page.getByRole('form', { name: '登录', exact: true })).toBeVisible()
  await expectOperatorTokenStorage(page, false)
  await connect(page)
  expect(await page.evaluate(() => localStorage.getItem('media2api.operator-token'))).toBe(testToken)
  await page.reload()
  await expect(page).not.toHaveURL(/\/login$/)
  if ((page.viewportSize()?.width ?? 1440) <= 800) await page.getByRole('button', { name: '打开导航', exact: true }).click()
  await expect(page.getByRole('button', { name: '退出登录', exact: true })).toBeVisible()
  await expect(page.getByRole('form', { name: '登录', exact: true })).toHaveCount(0)
})

test('手机导航抽屉限制键盘焦点并在 Escape 后回到菜单按钮', async ({ page }) => {
  test.skip((page.viewportSize()?.width ?? 1440) > 800, '此交互只适用于手机导航抽屉')
  await operatorMock(page)
  await page.goto('/')
  await connect(page)
  const trigger = page.getByRole('button', { name: '打开导航', exact: true })
  await trigger.click()
  const drawer = page.getByRole('dialog', { name: '控制台导航', exact: true })
  await expect(drawer).toBeVisible()
  const first = drawer.getByRole('link', { name: 'Media2API · 查看 GitHub 仓库（新窗口）', exact: true })
  const last = drawer.getByRole('button', { name: '退出登录', exact: true })
  await expect(drawer.getByRole('button', { name: '关闭导航', exact: true })).toBeFocused()
  await expect(first).toBeVisible()
  await last.focus()
  await page.keyboard.press('Tab')
  await expect(first).toBeFocused()
  await page.keyboard.press('Shift+Tab')
  await expect(last).toBeFocused()
  await page.keyboard.press('Escape')
  await expect(drawer).toHaveCount(0)
  await expect(trigger).toBeFocused()
  await expect(page.locator('body')).not.toHaveCSS('overflow', 'hidden')
})

test('Gemini 插件分开官方与平台示例，按模型限制分辨率并支持参考图', async ({ page }, testInfo) => {
  test.setTimeout(60_000)
  const client = descriptor('gemini-images', 'Gemini Images')
  client.manifest.key.version = '1.0.0'
  client.routes = ['/v1beta/models/']
  const provider = descriptor('gemini-images', 'Gemini Native Provider', 'provider')
  provider.manifest.key.version = '1.0.0'
  provider.provider_binding = { protocol: 'GEMINI', adapter_revision: 'gemini-native/v1' }
  client.manifest.documentation = pluginDocumentation['client/gemini-images'].manifest.documentation
  provider.manifest.documentation = pluginDocumentation['provider/gemini-images'].manifest.documentation
  await operatorMock(page, route => json(route, catalog([client, provider])))
  await page.goto('/plugins')
  await connect(page)
  const trigger = page.getByRole('button', { name: 'Gemini Native Provider', exact: true })
  await trigger.click()
  let detail = page.getByRole('dialog', { name: 'Gemini Native Provider', exact: true })
  await expect(detail.getByRole('button', { name: '支持情况', exact: true })).toHaveCount(0)
  await expect(detail.getByLabel('插件信息').getByText('1.0.0', { exact: true })).toBeVisible()
  await expect(detail.getByText('2026-12-05', { exact: true })).toBeVisible()
  await expect(detail.getByRole('button', { name: '技术元数据', exact: true })).toHaveAttribute('aria-expanded', 'false')
  await noHorizontalOverflow(page)
  await page.screenshot({ path: testInfo.outputPath('gemini-overview.png'), fullPage: true, animations: 'disabled' })
  await detail.getByRole('button', { name: '接口文档', exact: true }).click()
  await expect(detail.getByRole('group', { name: '接口信息', exact: true })).toHaveCount(0)
  await expect(detail.getByRole('button', { name: '请求配置', exact: true })).toHaveCount(0)
  await noHorizontalOverflow(page)
  await page.screenshot({ path: testInfo.outputPath('gemini-interface.png'), fullPage: true, animations: 'disabled' })
  await expect(detail.getByRole('heading', { name: /直接调用|Google Gemini 图片接口/ })).toHaveCount(0)
  await expect(detail.getByText('imageConfig.imageSize', { exact: true })).toBeVisible()
  await expect(detail.getByLabel('请求代码', { exact: true })).toHaveCount(0)
  await detail.getByRole('button', { name: '图片编辑', exact: true }).click()
  await expect(detail.getByText('inlineData / fileData', { exact: true })).toBeVisible()
  await detail.getByRole('button', { name: '调用示例', exact: true }).click()
  await expect(detail.getByRole('group', { name: '接口信息', exact: true })).toHaveCount(0)
  const code = detail.getByLabel('请求代码', { exact: true })
  const resolution = detail.getByRole('combobox', { name: '输出分辨率', exact: true })
  await expect(resolution).toContainText('使用上游默认')
  await chooseOption(page, resolution, '4K')
  await expect(code).toContainText('"imageSize": "4K"')
  await expect(code).toContainText('"imageConfig"')
  await expect(code).not.toContainText('Idempotency-Key')
  await chooseOption(page, detail.getByRole('combobox', { name: '宽高比', exact: true }), '16:9')
  await expect(resolution).toContainText('4K · 5504 × 3072')
  await noHorizontalOverflow(page)
  await page.screenshot({ path: testInfo.outputPath('gemini-official-examples.png'), fullPage: true, animations: 'disabled' })
  await page.evaluate(() => { document.documentElement.dataset.theme = 'dark' })
  await page.screenshot({ path: testInfo.outputPath('gemini-examples-dark.png'), fullPage: true, animations: 'disabled' })
  await page.evaluate(() => { delete document.documentElement.dataset.theme })
  await chooseOption(page, detail.getByRole('combobox', { name: '示例场景', exact: true }), '多图参考')
  await expect(code).toContainText('reference-1.png')
  await expect(code).toContainText('reference-2.png')
  await expect(code).toContainText('--data-binary')
  await expect(code).not.toContainText(/python3|import base64|requests\.post/)
  await expect(detail.getByText(/^准备 reference/)).toHaveCount(0)
  const language = detail.getByRole('combobox', { name: '示例语言', exact: true })
  await chooseOption(page, language, 'Python')
  await expect(code).toContainText('requests.post')
  for (const label of ['JavaScript', 'TypeScript', 'Go', 'Java', 'C#', 'PHP']) {
    await chooseOption(page, language, label)
    await expect(code).toContainText('reference-1.png')
    await expect(code).toContainText('reference-2.png')
    await expect(code).toContainText('imageSize')
    await expect(code).toContainText('4K')
    await expect(code).toContainText('16:9')
    await expect(code).toContainText('generativelanguage.googleapis.com')
    await expect(code).not.toContainText('requests.post')
    await expect(detail.getByRole('button', { name: '复制请求示例', exact: true })).toBeVisible()
  }
  await chooseOption(page, language, 'Python')
  await expect(code).toContainText('lookup(image, ["thought"])')
  await expect(code).not.toContainText('curl ')
  await detail.getByRole('button', { name: '返回示例', exact: true }).click()
  await expect(detail.getByLabel('返回 JSON', { exact: true })).toContainText('inlineData')
  await expect(detail.getByRole('button', { name: '复制返回示例', exact: true })).toBeVisible()
  await expect(language).toHaveCount(0)
  await detail.getByRole('button', { name: '请求示例', exact: true }).click()
  await expect(language).toContainText('Python')
  await expect(code).toContainText('requests.post')
  await chooseOption(page, language, 'cURL')
  await expect(code).not.toContainText('requests.post')
  await chooseOption(page, detail.getByRole('combobox', { name: '参考模型', exact: true }), 'gemini-2.5-flash-image')
  await expect(detail.getByRole('combobox', { name: '输出分辨率', exact: true })).toBeDisabled()
  await expect(code).not.toContainText('imageSize')
  await chooseOption(page, detail.getByRole('combobox', { name: '参考模型', exact: true }), 'gemini-3-pro-image')
  await expect(detail.getByRole('combobox', { name: '输出分辨率', exact: true })).toContainText('使用上游默认')
  await detail.getByRole('combobox', { name: '输出分辨率', exact: true }).click()
  await expect(page.getByRole('option', { name: /^0\.5K/ })).toHaveCount(0)
  await page.keyboard.press('Escape')
  await expect(detail).toBeVisible()
  await detail.getByRole('button', { name: '概览', exact: true }).click()
  await expect(detail.getByText('2026-12-05', { exact: true })).toBeVisible()
  await page.getByRole('button', { name: '关闭插件详情' }).click()
  await expect(trigger).toBeFocused()
  await page.getByRole('button', { name: 'Gemini Images', exact: true }).click()
  detail = page.getByRole('dialog', { name: 'Gemini Images', exact: true })
  await detail.getByRole('button', { name: '调用示例', exact: true }).click()
  await expect(detail.getByRole('group', { name: '接口信息', exact: true })).toHaveCount(0)
  await expect(detail.getByRole('combobox', { name: '参考模型', exact: true })).toBeVisible()
  await expect(detail.getByRole('combobox', { name: '输出分辨率', exact: true })).toBeEnabled()
  await chooseOption(page, detail.getByRole('combobox', { name: '输出分辨率', exact: true }), '4K')
  await chooseOption(page, detail.getByRole('combobox', { name: '示例场景', exact: true }), '单图编辑')
  const platformCode = detail.getByLabel('请求代码', { exact: true })
  await expect(platformCode).toContainText('/v1beta/models/image-pro:generateContent')
  await expect(platformCode).toContainText('YOUR_CLIENT_KEY')
  await expect(platformCode).not.toContainText('Idempotency-Key')
  await expect(platformCode).toContainText('"imageConfig"')
  await expect(platformCode).not.toContainText('responseFormat')
  await expect(platformCode).toContainText('"imageSize": "4K"')
  await expect(platformCode).toContainText('reference.png')
  await noHorizontalOverflow(page)
  await page.screenshot({ path: testInfo.outputPath('gemini-platform-edit.png'), fullPage: true, animations: 'disabled' })
})

test('OpenAI 插件拆分概览、接口文档和调用示例，并按模型生成上游示例', async ({ page }, testInfo) => {
  test.setTimeout(60_000)
  const client = descriptor('openai-images', 'OpenAI Images')
  client.manifest.key.version = '1.0.0'
  client.routes = ['/v1/images/generations', '/v1/images/edits']
  const provider = descriptor('openai-images', 'OpenAI Images Provider', 'provider')
  provider.manifest.key.version = '1.0.0'
  provider.provider_binding = { protocol: 'OPENAI', adapter_revision: 'openai-images-v1' }
  client.manifest.documentation = pluginDocumentation['client/openai-images'].manifest.documentation
  provider.manifest.documentation = pluginDocumentation['provider/openai-images'].manifest.documentation
  await operatorMock(page, route => json(route, catalog([client, provider])))
  await page.goto('/plugins')
  await connect(page)

  const clientTrigger = page.getByRole('button', { name: 'OpenAI Images', exact: true })
  await clientTrigger.click()
  let detail = page.getByRole('dialog', { name: 'OpenAI Images', exact: true })
  for (const name of ['概览', '接口文档', '调用示例']) {
    await expect(detail.getByRole('button', { name, exact: true })).toBeVisible()
  }
  await expect(detail.getByRole('button', { name: '支持情况', exact: true })).toHaveCount(0)
  await expect(detail.getByRole('button', { name: '概览', exact: true })).toHaveAttribute('aria-pressed', 'true')
  await detail.getByRole('button', { name: '接口文档', exact: true }).click()
  await expect(detail.getByRole('group', { name: '接口信息', exact: true })).toHaveCount(0)
  await expect(detail.getByRole('button', { name: '请求配置', exact: true })).toHaveCount(0)
  await expect(detail.getByLabel('请求代码', { exact: true })).toHaveCount(0)
  await detail.getByRole('button', { name: '调用示例', exact: true }).click()
  await expect(detail.getByRole('group', { name: '接口信息', exact: true })).toHaveCount(0)
  await expect(detail.getByLabel('请求代码', { exact: true })).toContainText('https://your-media2api.example.com')
  await expect(detail.getByLabel('请求代码', { exact: true })).toContainText('image-pro')
  await noHorizontalOverflow(page)
  await page.keyboard.press('Escape')
  await expect(clientTrigger).toBeFocused()

  await page.getByRole('button', { name: 'OpenAI Images Provider', exact: true }).click()
  detail = page.getByRole('dialog', { name: 'OpenAI Images Provider', exact: true })
  await detail.getByRole('button', { name: '接口文档', exact: true }).click()
  await expect(detail.getByRole('group', { name: '接口信息', exact: true })).toHaveCount(0)
  await detail.getByRole('button', { name: '图片编辑', exact: true }).click()
  await expect(detail.getByRole('group', { name: '接口信息', exact: true })).toHaveCount(0)
  await expect(detail.getByText(/multipart：PNG \/ JPEG \/ WebP/)).toBeVisible()
  await expect(detail.getByRole('link', { name: 'OpenAI 官方编辑接口', exact: true })).toHaveAttribute('href', 'https://developers.openai.com/api/reference/resources/images/methods/edit')

  await detail.getByRole('button', { name: '调用示例', exact: true }).click()
  await expect(detail.getByRole('group', { name: '接口信息', exact: true })).toHaveCount(0)
  const code = detail.getByLabel('请求代码', { exact: true })
  await expect(code).toContainText('https://api.openai.com/v1/images/generations')
  await expect(code).toContainText('Authorization: Bearer YOUR_OPENAI_API_KEY')
  await expect(code).toContainText('"model": "gpt-image-2.6-sunburst"')
  await expect(code).not.toContainText(/YOUR_MEDIA2API_CLIENT_KEY|Idempotency-Key|response_format|style/)
  const sizeSelect = detail.getByRole('combobox', { name: '输出尺寸', exact: true })
  await sizeSelect.focus()
  await page.keyboard.press('Enter')
  await expect(page.getByRole('listbox')).toBeVisible()
  await expect(page.getByRole('option', { name: '2K · 2048 × 2048（实验性）', exact: true })).toBeVisible()
  await page.keyboard.press('Escape')
  await expect(page.getByRole('listbox')).toHaveCount(0)
  await expect(detail).toBeVisible()
  await expect(sizeSelect).toBeFocused()
  await chooseOption(page, sizeSelect, '2K · 2048 × 2048（实验性）')
  await expect(code).toContainText('"size": "2048x2048"')
  await expect(detail.getByText(/当前尺寸 2048x2048 属于实验性大尺寸/)).toBeVisible()
  await chooseOption(page, sizeSelect, '4K 横向 · 3840 × 2160（实验性）')
  await expect(sizeSelect.locator('.m2-select-value')).toHaveCSS('white-space', 'nowrap')
  await expect(sizeSelect.locator('.m2-select-value')).toHaveCSS('text-overflow', 'ellipsis')
  const containedValue = await sizeSelect.evaluate(button => {
    const value = button.querySelector('.m2-select-value')!.getBoundingClientRect()
    const bounds = button.getBoundingClientRect()
    return value.top >= bounds.top && value.bottom <= bounds.bottom && value.right <= bounds.right
  })
  expect(containedValue).toBe(true)
  const qualitySelect = detail.getByRole('combobox', { name: '生成质量', exact: true })
  await qualitySelect.focus()
  await page.keyboard.press('Enter')
  await expect(page.getByRole('option', { name: 'medium', exact: true })).toBeFocused()
  await page.keyboard.press('End')
  await expect(page.getByRole('option', { name: 'max', exact: true })).toBeFocused()
  await page.keyboard.press('Enter')
  await expect(qualitySelect).toContainText('max')
  await expect(qualitySelect).toBeFocused()
  await expect(code).toContainText('"size": "3840x2160"')
  await expect(code).toContainText('"quality": "max"')
  await expect(code).not.toContainText('4096x4096')
  await chooseOption(page, detail.getByRole('combobox', { name: '示例语言', exact: true }), 'Python')
  await expect(code).toContainText('json=payload')
  await expect(code).toContainText('base64.b64decode(data, validate=True)')

  await chooseOption(page, detail.getByRole('combobox', { name: '示例场景', exact: true }), '多图参考')
  await expect(code).toContainText('https://api.openai.com/v1/images/edits')
  await expect(code).toContainText('reference-1.png')
  await expect(code).toContainText('reference-2.png')
  await expect(code).toContainText('data=payload, files=files')
  await chooseOption(page, detail.getByRole('combobox', { name: '示例场景', exact: true }), '蒙版编辑')
  await expect(code).toContainText('mask.png')
  for (const label of ['JavaScript', 'TypeScript', 'Go', 'Java', 'C#', 'PHP']) {
    await chooseOption(page, detail.getByRole('combobox', { name: '示例语言', exact: true }), label)
    await expect(code).toContainText('https://api.openai.com/v1/images/edits')
    await expect(code).toContainText('reference.png')
    await expect(code).toContainText('mask.png')
    await expect(code).toContainText('3840x2160')
    await expect(code).toContainText('max')
  }
  await chooseOption(page, detail.getByRole('combobox', { name: '示例语言', exact: true }), 'TypeScript')
  await noHorizontalOverflow(page)
  await page.screenshot({ path: testInfo.outputPath('openai-typescript-mask.png'), fullPage: true, animations: 'disabled' })
  await chooseOption(page, detail.getByRole('combobox', { name: '示例语言', exact: true }), 'cURL')
  await expect(code).toContainText('mask=@"mask.png";type=image/png')
  await expect(code).not.toContainText('Content-Type:')

  await chooseOption(page, detail.getByRole('combobox', { name: '参考模型', exact: true }), 'gpt-image-2')
  await expect(sizeSelect).toContainText('1024 × 1024')
  await expect(qualitySelect).toContainText('medium')
  await sizeSelect.click()
  await expect(page.getByRole('option', { name: '2K · 2048 × 2048（实验性）', exact: true })).toBeVisible()
  await expect(page.getByRole('option', { name: '自定义宽高…', exact: true })).toBeVisible()
  await page.keyboard.press('Escape')
  await qualitySelect.click()
  await expect(page.getByRole('option', { name: 'max', exact: true })).toHaveCount(0)
  await expect(page.getByRole('option', { name: 'xhigh', exact: true })).toHaveCount(0)
  await page.keyboard.press('Escape')
  await expect(code).toContainText('"model": "gpt-image-2"')
  await expect(code).toContainText('"quality": "medium"')
  await expect(code).toContainText('https://api.openai.com/v1/images/generations')
  await expect(code).not.toContainText(/mask.png|3840x2160/)
  await noHorizontalOverflow(page)

  await detail.getByRole('button', { name: '概览', exact: true }).click()
  await expect(detail.getByText('2026-12-05', { exact: true })).toBeVisible()
  await expect(detail.getByLabel('插件信息').getByText('1.0.0', { exact: true })).toBeVisible()
  await expect(detail.getByText('API 版本', { exact: true })).not.toBeVisible()
  await expect(detail.getByRole('link', { name: 'OpenAI 官方生成接口', exact: true })).toHaveAttribute('href', 'https://developers.openai.com/api/reference/resources/images/methods/generate')
  await noHorizontalOverflow(page)
  await page.screenshot({ path: testInfo.outputPath('openai-overview.png'), fullPage: true, animations: 'disabled' })
  await detail.getByRole('button', { name: '技术元数据', exact: true }).click()
  await expect(detail.getByText('API 版本', { exact: true })).toBeVisible()
})

test('OpenAI 自定义尺寸校验、示例更新与切换模型时重置草稿', async ({ page }) => {
  const provider = descriptor('openai-images', 'OpenAI Images Provider', 'provider')
  provider.manifest.key.version = '1.0.0'
  provider.provider_binding = { protocol: 'OPENAI', adapter_revision: 'openai-images-v1' }
  provider.manifest.documentation = pluginDocumentation['provider/openai-images'].manifest.documentation
  await operatorMock(page, route => json(route, catalog([provider])))
  await page.goto('/plugins')
  await connect(page)
  await page.getByRole('button', { name: 'OpenAI Images Provider', exact: true }).click()
  const detail = page.getByRole('dialog', { name: 'OpenAI Images Provider', exact: true })
  await detail.getByRole('button', { name: '调用示例', exact: true }).click()
  const sizes = detail.getByRole('combobox', { name: '输出尺寸', exact: true })
  const code = detail.getByLabel('请求代码', { exact: true })
  await chooseOption(page, sizes, '2048 × 1152')
  await chooseOption(page, sizes, '自定义宽高…')
  const width = detail.getByLabel('宽度（px）', { exact: true })
  const height = detail.getByLabel('高度（px）', { exact: true })
  await expect(width).toHaveValue('2048')
  await expect(height).toHaveValue('1152')
  await height.fill('1536')
  await expect(code).toContainText('"size": "2048x1536"')
  await expect(width).toHaveAttribute('aria-invalid', 'false')
  await chooseOption(page, detail.getByRole('combobox', { name: '示例语言', exact: true }), 'Python')
  await expect(code).toContainText('"size": "2048x1536"')
  await chooseOption(page, detail.getByRole('combobox', { name: '示例场景', exact: true }), '单图编辑')
  await expect(code).toContainText('https://api.openai.com/v1/images/edits')
  await expect(code).toContainText('"size": "2048x1536"')

  for (const invalid of ['', '2001', '4096', '16']) {
    await width.fill(invalid)
    await expect(width).toHaveAttribute('aria-invalid', 'true')
    await expect(code).toHaveCount(0)
    await expect(detail.getByRole('button', { name: '复制请求示例', exact: true })).toHaveCount(0)
    await expect(detail.getByText('修正参数后显示请求示例。', { exact: true })).toBeVisible()
  }
  await width.fill('3840')
  await height.fill('1024')
  await expect(width).toHaveAttribute('aria-invalid', 'true')
  await height.fill('2160')
  await expect(width).toHaveAttribute('aria-invalid', 'false')
  await expect(code).toContainText('"size": "3840x2160"')
  await expect(detail.getByText(/当前尺寸 3840x2160 属于实验性大尺寸/)).toBeVisible()
  await chooseOption(page, detail.getByRole('combobox', { name: '示例语言', exact: true }), 'cURL')
  await expect(code).toContainText("--form-string 'size=3840x2160'")
  await noHorizontalOverflow(page)

  await chooseOption(page, sizes, '自动 · auto')
  await expect(width).toHaveCount(0)
  await expect(code).toContainText("--form-string 'size=auto'")
  await chooseOption(page, sizes, '自定义宽高…')
  await expect(width).toHaveValue('3840')
  await chooseOption(page, detail.getByRole('combobox', { name: '参考模型', exact: true }), 'gpt-image-2')
  await expect(width).toHaveCount(0)
  await expect(sizes).toContainText('1024 × 1024')
  await expect(code).toContainText('"model": "gpt-image-2"')
  await expect(code).toContainText('https://api.openai.com/v1/images/generations')
  await expect(code).not.toContainText(/reference.png|3840x2160/)
  await chooseOption(page, sizes, '自定义宽高…')
  await expect(width).toHaveValue('1024')
  await expect(height).toHaveValue('1024')
  await width.fill('2048')
  await height.fill('1536')
  await expect(width).toHaveAttribute('aria-invalid', 'false')
  await expect(code).toContainText('"size": "2048x1536"')
  await noHorizontalOverflow(page)
})

test('插件示例不沿用到未知版本或同名可信扩展', async ({ page }) => {
  const unknown = descriptor('openai-images', 'OpenAI 未知版本', 'provider')
  unknown.manifest.key.version = 'openai-images-v99'
  unknown.provider_binding = { protocol: 'OPENAI', adapter_revision: 'openai-images-v99' }
  const trusted = descriptor('openai-images', 'OpenAI 可信扩展', 'provider')
  trusted.manifest.key.version = 'openai-images-v1'
  trusted.provider_binding = { protocol: 'OPENAI', adapter_revision: 'openai-images-v1' }
  trusted.origin = 'trusted'
  await operatorMock(page, route => json(route, catalog([unknown, trusted])))
  await page.goto('/plugins')
  await connect(page)
  for (const name of ['OpenAI 未知版本', 'OpenAI 可信扩展']) {
    await page.getByRole('button', { name, exact: true }).click()
    const detail = page.getByRole('dialog', { name, exact: true })
    await expect(detail.getByText(/此版本未提供接口文档和调用示例/)).toBeVisible()
    await expect(detail.getByRole('button', { name: /接口文档|调用示例|支持情况/, exact: true })).toHaveCount(0)
    await expect(detail.getByText('openai-images', { exact: true })).toBeVisible()
    await detail.getByRole('button', { name: '技术元数据', exact: true }).click()
    await expect(detail.getByText('Schema 版本', { exact: true })).toBeVisible()
    await page.keyboard.press('Escape')
  }
})

test('插件分页遇到目录409变更时丢弃旧页并从第一页重读', async ({ page }) => {
  const cursors: (string | null)[] = []
  let changed = false
  await operatorMock(page, async (route, url) => {
    const after = url.searchParams.get('after')
    cursors.push(after)
    if (after === 'old-second') return json(route, catalog([descriptor('old-b', '旧快照第二页')], 'old-third'))
    if (after === 'old-third') {
      changed = true
      return json(route, { error: { code: 'plugin_catalog_changed', message: 'Restart from first page' } }, 409)
    }
    return json(route, changed
      ? catalog([descriptor('new-a', '新快照插件')], undefined, 'snapshot-b')
      : catalog([descriptor('old-a', '旧快照第一页')], 'old-second'))
  })
  await page.goto('/plugins')
  await connect(page)
  await expect(page.getByRole('heading', { name: '旧快照第一页', exact: true })).toBeVisible()
  await page.getByRole('button', { name: '加载更多', exact: true }).click()
  await expect(page.getByRole('heading', { name: '旧快照第二页', exact: true })).toBeVisible()
  await page.getByRole('button', { name: '加载更多', exact: true }).click()
  await expect(page.getByRole('heading', { name: '新快照插件', exact: true })).toBeVisible()
  await expect(page.getByRole('heading', { name: /旧快照/ })).toHaveCount(0)
  await expect(page.getByRole('button', { name: '加载更多', exact: true })).toHaveCount(0)
  await expect(page.getByRole('status')).toContainText('从第一页重新读取')
  expect(cursors).toEqual([null, 'old-second', 'old-third', null])
})

test('插件手动刷新保留目录并重建分页，失败仍显示最近快照', async ({ page }) => {
  const cursors: (string | null)[] = []
  let refreshed = false, unavailable = false
  let releaseRefresh: () => void = () => undefined
  const pendingRefresh = new Promise<void>(resolve => { releaseRefresh = resolve })
  await operatorMock(page, async (route, url) => {
    const after = url.searchParams.get('after')
    cursors.push(after)
    if (unavailable) return json(route, { error: { code: 'operator_unavailable', message: 'Temporarily unavailable' } }, 503)
    if (refreshed) {
      await pendingRefresh
      return json(route, after === 'new-second'
        ? catalog([descriptor('new-b', '新快照第二页')], undefined, 'snapshot-b')
        : catalog([descriptor('new-a', '新快照第一页')], 'new-second', 'snapshot-b'))
    }
    return json(route, after === 'old-second'
      ? catalog([descriptor('old-b', '旧快照第二页')])
      : catalog([descriptor('old-a', '旧快照第一页')], 'old-second'))
  })
  await page.goto('/plugins'); await connect(page)
  await page.getByRole('button', { name: '加载更多', exact: true }).click()
  const directory = page.getByLabel('协议插件列表管理', { exact: true })
  await expect(directory.getByRole('heading', { name: '旧快照第二页', exact: true })).toBeVisible()
  const refresh = page.getByRole('button', { name: '刷新已安装插件', exact: true })
  await expect(directory.getByRole('button', { name: '刷新已安装插件', exact: true })).toHaveCount(0)
  await expect(refresh).toHaveClass(/m2-button-secondary/)
  refreshed = true
  await refresh.click()
  await expect.poll(() => cursors.length).toBe(3)
  await expect(refresh).toBeDisabled()
  await expect(refresh).toHaveAttribute('aria-busy', 'true')
  await expect(directory.getByRole('heading', { name: /旧快照/ })).toHaveCount(2)
  releaseRefresh()
  await expect(directory.getByRole('heading', { name: /新快照/ })).toHaveCount(2)
  await expect(directory.getByRole('heading', { name: /旧快照/ })).toHaveCount(0)
  await expect(refresh).toBeEnabled()
  await expect(page.getByLabel('操作提示', { exact: true })).toHaveCount(0)
  expect(cursors).toEqual([null, 'old-second', null, 'new-second'])
  unavailable = true
  await refresh.click()
  await expect(page.getByRole('alert')).toContainText('仍显示最近一次成功加载的数据')
  await expect(directory.getByRole('heading', { name: /新快照/ })).toHaveCount(2)
  await expect(directory).toContainText('当前结果 2 / 2 个已加载协议')
  await expect(refresh).toBeEnabled()
  unavailable = false
  await page.getByRole('button', { name: '重新读取', exact: true }).click()
  await expect(page.getByRole('alert')).toHaveCount(0)
  expect(cursors).toEqual([null, 'old-second', null, 'new-second', null, null, 'new-second'])
})

test('可信第三方插件使用目录资料直接展示，不按品牌选择前端模板', async ({ page }) => {
  const trusted = descriptor('studio-custom-images', 'Studio 图片插件', 'provider')
  trusted.origin = 'trusted'
  const doc = structuredClone(pluginDocumentation['provider/gemini-images'].manifest.documentation)
  doc.summary = 'Studio 自定义图片协议'
  doc.overview = [{ name: '模型说明', value: '{{model}} · {{name}}' }]
  doc.examples.forEach(example => { example.request.endpoint = example.request.endpoint.replace('generativelanguage.googleapis.com', 'studio.example.com') })
  for (const model of doc.models) model.controls[0].options.push({ value: 'custom', label: 'Studio 自定义比例' })
  trusted.manifest.documentation = doc
  await operatorMock(page, route => json(route, catalog([trusted])))
  await page.goto('/plugins'); await connect(page)
  await page.getByRole('button', { name: /^Studio 图片插件(?:$|，当前版本)/ }).click()
  const detail = page.getByRole('dialog', { name: 'Studio 图片插件', exact: true })
  await expect(detail.getByText('Studio 自定义图片协议', { exact: true })).toBeVisible()
  await expect(detail.getByText(`${doc.models[0].id} · ${doc.models[0].facts.name}`, { exact: true })).toBeVisible()
  await detail.getByRole('button', { name: '调用示例', exact: true }).click()
  await expect(detail.getByLabel('请求代码', { exact: true })).toContainText('https://studio.example.com')
  await chooseOption(page, detail.getByRole('combobox', { name: '宽高比', exact: true }), 'Studio 自定义比例')
  await expect(detail.getByLabel('请求代码', { exact: true })).toContainText('"aspectRatio": "custom"')
  await expect(detail.getByRole('group', { name: '自定义尺寸', exact: true })).toHaveCount(0)
  await detail.getByRole('button', { name: '返回示例', exact: true }).click()
  await expect(detail.getByLabel('返回 JSON', { exact: true })).toContainText('inlineData')
  await chooseOption(page, detail.getByRole('combobox', { name: '参考模型', exact: true }), doc.models[1].label)
  await detail.getByRole('button', { name: '概览', exact: true }).click()
  await expect(detail.getByText(`${doc.models[1].id} · ${doc.models[1].facts.name}`, { exact: true })).toBeVisible()
  await noHorizontalOverflow(page)
})

test('已登录会话收到401后清除目录并回到登录，重新验证后返回原页面', async ({ page }) => {
  let expired = false
  await operatorMock(page, async route => {
    await json(route, expired
      ? { error: { code: 'unauthorized', message: 'Operator token expired' } }
      : catalog([descriptor('private-view', '仅连接时可见插件')]), expired ? 401 : 200)
  })
  await page.goto('/plugins')
  await connect(page)
  await expect(page.getByRole('heading', { name: '仅连接时可见插件', exact: true })).toBeVisible()
  expired = true
  await page.getByRole('button', { name: '刷新已安装插件', exact: true }).click()
  await expect(page).toHaveURL(/\/login$/)
  await expect(page.getByRole('button', { name: '退出登录', exact: true })).toHaveCount(0)
  await expect(page.getByRole('heading', { name: '仅连接时可见插件', exact: true })).toHaveCount(0)
  await expect(page.getByRole('alert')).toHaveCount(1)
  await expect(page.getByRole('alert')).toContainText('管理令牌无效或已失效，请重新登录')
  await expectOperatorTokenStorage(page, false)
  expired = false
  await connect(page)
  await expect(page).toHaveURL(/\/plugins$/)
  await expect(page.getByRole('heading', { name: '仅连接时可见插件', exact: true })).toBeVisible()
})

test('登录状态跨标签页共享，刷新遇临时502保留凭证并支持一键重连', async ({ page, context }) => {
  let tenantDown = false
  await context.route('**/operator/v1/**', async route => {
    const path = new URL(route.request().url()).pathname
    if (path === '/operator/v1/tenants') {
      if (tenantDown) return json(route, { error: { code: 'bad_gateway', message: 'Upstream restarting' } }, 502)
      return json(route, { object: 'list', data: [tenant] })
    }
    if (path.startsWith('/operator/v1/plugins')) return json(route, catalog([descriptor('shared-tab', '跨标签共享插件')]))
    return json(route, { object: 'list', data: [] })
  })
  await page.goto('/plugins')
  await connect(page)
  await expect(page.getByRole('heading', { name: '跨标签共享插件', exact: true })).toBeVisible()

  const secondTab = await context.newPage()
  await secondTab.goto('/plugins')
  await expect(secondTab).toHaveURL(/\/plugins$/)
  await expect(secondTab.getByRole('heading', { name: '跨标签共享插件', exact: true })).toBeVisible()
  await secondTab.close()

  tenantDown = true
  await page.reload()
  await expect(page.getByRole('heading', { name: '管理服务暂时不可用', exact: true })).toBeVisible()
  await expect(page).toHaveURL(/\/plugins$/)
  await expectOperatorTokenStorage(page, true)

  tenantDown = false
  await page.getByRole('button', { name: '重新连接', exact: true }).click()
  await expect(page.getByRole('heading', { name: '跨标签共享插件', exact: true })).toBeVisible()
})

test('已安装插件503展示读取失败，显式重试后恢复而非假装空列表', async ({ page }) => {
  let available = false
  let reads = 0
  await operatorMock(page, async route => {
    reads += 1
    await json(route, available
      ? catalog([descriptor('recovered', '恢复后协议')])
      : { error: { code: 'operator_unavailable', message: 'Temporarily unavailable' } }, available ? 200 : 503)
  })
  await page.goto('/plugins')
  await connect(page)
  await expect(page.getByRole('alert')).toContainText('读取已安装插件失败')
  await expect(page.getByRole('heading', { name: '暂无已安装协议', exact: true })).toHaveCount(0)
  expect(reads).toBe(1)
  available = true
  await page.getByRole('button', { name: '重新读取', exact: true }).click()
  await expect(page.getByRole('heading', { name: '恢复后协议', exact: true })).toBeVisible()
  await expect(page.getByRole('alert')).toHaveCount(0)
  expect(reads).toBe(2)
})

test('插件家族卡片和列表共享详情，配置入口保留精确上游版本', async ({ page }, testInfo) => {
  const entries = Object.values(pluginDocumentation)
  const providers = entries.filter(entry => entry.manifest.key.kind === 'provider')
  const providerFamilies = new Set(providers.map(entry => entry.manifest.protocol_family.id))
  await operatorMock(page, (route, url) => json(route, { scope: 'operator_process', snapshot_id: 'flow-v1', data: entries.filter(entry => !url.searchParams.get('kind') || entry.manifest.key.kind === url.searchParams.get('kind')) }))
  await page.goto('/plugins'); await connect(page)
  const provider = pluginDocumentation['provider/gemini-images']
  const directory = page.getByLabel('协议插件列表管理', { exact: true })
  await expect(directory).toBeVisible()
  await expect(directory.getByRole('textbox', { name: '筛选已安装插件', exact: true })).toBeVisible()
  await expect(directory.getByLabel('已安装协议分类', { exact: true })).toBeVisible()
  await expect(directory.getByRole('group', { name: '插件视图', exact: true })).toBeVisible()
  await expect(directory.getByRole('heading', { name: '协议插件', exact: true })).toHaveCount(0)
  await expect(directory.getByRole('button', { name: '新增插件', exact: true })).toHaveCount(0)
  await expect(directory.getByRole('button', { name: '工具菜单', exact: true })).toHaveCount(0)
  const group = directory.getByLabel('已安装协议插件', { exact: true })
  const views = directory.getByRole('group', { name: '插件视图', exact: true })
  const selectedView = views.getByRole('button', { name: '列表视图', exact: true })
  await expect(views).toHaveCSS('border-radius', '12px')
  await expect(selectedView).toHaveCSS('border-radius', '8px')
  const selectionStyle = await selectedView.evaluate(element => { const style = getComputedStyle(element); return { background: style.backgroundColor, shadow: style.boxShadow, height: style.height } })
  await selectedView.hover()
  await expect(selectedView).toHaveCSS('background-color', selectionStyle.background)
  await expect(selectedView).toHaveCSS('box-shadow', selectionStyle.shadow)
  await expect(selectedView).toHaveCSS('height', selectionStyle.height)
  await page.getByRole('button', { name: '卡片视图', exact: true }).click()
  await expect(group.getByRole('article')).toHaveCount(documentedFamilies.length)
  for (const family of documentedFamilies) await expect(group.getByRole('heading', { name: family.name, exact: true })).toHaveCount(1)
  await expect(group.getByLabel('支持方向')).toHaveCount(0)
  await expect(page.getByRole('combobox', { name: '使用方向', exact: true })).toHaveCount(0)
  const platformName = pluginDocumentation['provider/media2api-images'].manifest.protocol_family.name
  const platformCard = group.getByRole('article').filter({ has: page.getByRole('heading', { name: platformName, exact: true }) })
  await expect(platformCard).not.toContainText('渠道地址填写上游 API 基础地址')
  await expect(platformCard).not.toContainText('GPT Image / OpenAI Images 请求和响应形状')
  await expect(group.getByRole('link', { name: /配置.*渠道/ })).toHaveCount(providerFamilies.size)
  await expect(group.getByRole('link', { name: `配置 ${provider.manifest.protocol_family.name} 渠道`, exact: true })).toHaveAttribute('href', `/channels?${new URLSearchParams({ new: '1', plugin: provider.manifest.key.id, version: provider.manifest.key.version })}`)
  await noHorizontalOverflow(page)
  await page.screenshot({ path: testInfo.outputPath('plugin-cards.png'), fullPage: true, animations: 'disabled' })
  const category = directory.getByLabel('已安装协议分类', { exact: true })
  await category.getByRole('button', { name: '官方协议', exact: true }).click()
  await expect(group.getByRole('article')).toHaveCount(documentedFamilies.filter(family => family.category === 'official').length)
  await directory.getByRole('textbox', { name: '筛选已安装插件', exact: true }).fill('no-matching-plugin-for-directory-check')
  await expect(directory.getByRole('heading', { name: '没有匹配的已安装协议', exact: true })).toBeVisible()
  await directory.getByRole('textbox', { name: '筛选已安装插件', exact: true }).fill('')
  await category.getByRole('button', { name: '全部', exact: true }).click()
  await expect(group.getByRole('article')).toHaveCount(documentedFamilies.length)
  await page.getByRole('button', { name: '列表视图', exact: true }).click()
  const pluginListTable = group.getByRole('table')
  await expect(pluginListTable).toBeVisible()
  await expect(pluginListTable.getByRole('columnheader')).toHaveCount(3)
  const pluginRows = pluginListTable.locator('tbody tr')
  await expect(pluginRows).toHaveCount(documentedFamilies.length)
  for (const row of await pluginRows.all()) await expectPluginListActions(row)
  const tableHeaderHeight = await pluginListTable.evaluate(element => getComputedStyle(element).getPropertyValue('--m2-table-header-height').trim())
  await expect.poll(() => pluginListTable.locator('thead th').first().evaluate(element => getComputedStyle(element).height)).toBe(tableHeaderHeight)
  await expect.poll(() => pluginListTable.locator('tbody td').first().evaluate(element => getComputedStyle(element).height)).toBe('68px')
  if ((page.viewportSize()?.width ?? 1440) <= 540) {
    const scrolling = await pluginListTable.locator('..').evaluate(element => ({ client: element.clientWidth, content: element.scrollWidth }))
    expect(scrolling.content).toBeGreaterThan(scrolling.client)
    await noHorizontalOverflow(page)
  }
  const platformRow = group.getByRole('row').filter({ has: page.getByRole('heading', { name: platformName, exact: true }) })
  await expect(platformRow).not.toContainText('渠道地址填写上游 API 基础地址')
  await expect(platformRow).not.toContainText('GPT Image / OpenAI Images 请求和响应形状')
  await page.screenshot({ path: testInfo.outputPath('plugin-list.png'), fullPage: true, animations: 'disabled' })
  const providerRow = pluginListTable.getByRole('row').filter({ has: page.getByRole('heading', { name: provider.manifest.protocol_family.name, exact: true }) })
  await providerRow.getByRole('button', { name: `更多操作：${provider.manifest.protocol_family.name}`, exact: true }).click()
  await page.getByRole('menuitem', { name: '查看协议详情', exact: true }).click()
  const detail = page.getByRole('dialog', { name: provider.manifest.protocol_family.name, exact: true })
  await expect(detail).toBeVisible()
  await detail.getByRole('button', { name: '关闭插件详情', exact: true }).click()
  await expect(detail).toHaveCount(0)
  const trigger = group.getByRole('button', { name: provider.manifest.protocol_family.name, exact: true })
  await trigger.click()
  await expect.poll(async () => { const rect = await detail.boundingBox(); return Math.round(rect!.x + rect!.width) }).toBe(page.viewportSize()!.width)
  expect((await detail.boundingBox())!.y).toBe(0)
  await expect(detail.getByRole('button', { name: '关联配置', exact: true })).toBeVisible()
  await expect(detail.getByRole('button', { name: '上游调用', exact: true })).toHaveCount(0)
  await expect(detail.getByRole('button', { name: '下游接入', exact: true })).toHaveCount(0)
  await page.screenshot({ path: testInfo.outputPath('plugin-sheet.png'), fullPage: true, animations: 'disabled' })
  await page.keyboard.press('Escape')
  await expect(trigger).toBeFocused()
  await group.getByRole('link', { name: `配置 ${provider.manifest.protocol_family.name} 渠道`, exact: true }).click()
  const form = page.getByRole('dialog', { name: '新增渠道', exact: true })
  const selectedPlugin = `${provider.manifest.protocol_family.name} · ${provider.manifest.key.version}`
  const pluginSelect = form.getByRole('combobox', { name: '渠道协议插件', exact: true })
  await expect(pluginSelect).toContainText(selectedPlugin)
  await pluginSelect.click()
  await expect(page.getByRole('option')).toHaveCount(providers.length)
  await expect(page.getByRole('option', { name: selectedPlugin, exact: true })).toHaveAttribute('aria-selected', 'true')
  await page.keyboard.press('Escape')
})

test('自定义插件列表通过更多操作管理同版本双向插件', async ({ page }) => {
  const metadata = { id: 'custom/studio-images', name: 'Studio 图片插件', category: 'custom' as const, author: 'Studio' }
  const revision = `plugin-${'c'.repeat(64)}`
  const entries = (['client', 'provider'] as const).map(kind => {
    const entry = descriptor('studio-images', metadata.name, kind)
    entry.origin = 'custom'
    entry.manifest.key.version = '1.0.0'
    entry.manifest.protocol_family = metadata
    if (kind === 'provider') entry.provider_binding = { protocol: 'CUSTOM', adapter_revision: revision }
    return entry
  })
  const record = {
    id: 'studio-images', name: metadata.name, author: metadata.author, version: '1.0.0', description: '',
    status: 'PUBLISHED', runtime_revision: revision, draft_version: 1,
    created_at: tenant.created_at, updated_at: tenant.updated_at, published_at: tenant.created_at,
    client_definition: { ...starterClient, revision }, provider_definition: { ...starterProvider, revision },
  }
  await operatorMock(page, route => json(route, catalog(entries)))
  await page.route('**/operator/v1/protocol-plugins', route => json(route, { data: [record] }))
  await page.goto('/plugins'); await connect(page)
  await page.getByRole('button', { name: '列表视图', exact: true }).click()
  const row = page.getByRole('table', { name: '协议插件列表', exact: true }).getByRole('row').filter({ has: page.getByRole('heading', { name: metadata.name, exact: true }) })
  await expect(row.getByRole('link', { name: `配置 ${metadata.name} 渠道`, exact: true })).toBeVisible()
  await expectPluginListActions(row)
  await expect(row.getByRole('button', { name: '管理插件', exact: true })).toHaveCount(0)
  await row.getByRole('button', { name: `更多操作：${metadata.name}`, exact: true }).click()
  await page.getByRole('menuitem', { name: '管理插件', exact: true }).click()
  const editor = page.getByRole('dialog', { name: `${metadata.name} · 1.0.0`, exact: true })
  await expect(editor.getByLabel('插件 ID', { exact: true })).toHaveValue(record.id)
  await expect(editor.getByLabel('版本', { exact: true })).toHaveValue(record.version)
})

test('协议分类覆盖完整家族，未分类插件不被猜测归属', async ({ page }) => {
  const platform = descriptor('platform-images', '平台图片协议', 'provider')
  platform.manifest.protocol_family = { id: 'studio/platform-images', name: '平台图片协议', category: 'platform', author: 'Studio' }
  const custom = descriptor('custom-images', '自定义接入协议')
  custom.manifest.protocol_family = { id: 'studio/custom-images', name: '自定义接入协议', category: 'custom', author: 'Studio' }
  const legacy = descriptor('openai-unannotated', '未标注 OpenAI 插件')
  await operatorMock(page, route => json(route, { scope: 'operator_process', snapshot_id: 'categories', data: [...Object.values(pluginDocumentation), platform, custom, legacy] }))
  await page.goto('/plugins'); await connect(page)
  await page.getByRole('button', { name: '卡片视图', exact: true }).click()
  const directory = page.getByLabel('已安装协议插件', { exact: true })
  const category = page.getByLabel('已安装协议分类', { exact: true })
  await expect(directory.getByRole('article')).toHaveCount(documentedFamilies.length + 3)
  await category.getByRole('button', { name: '官方协议', exact: true }).click()
  const officialFamilies = documentedFamilies.filter(family => family.category === 'official')
  await expect(directory.getByRole('article')).toHaveCount(officialFamilies.length)
  for (const family of officialFamilies) await expect(directory.getByRole('heading', { name: family.name, exact: true })).toHaveCount(1)
  await expect(directory.getByRole('heading', { name: '未标注 OpenAI 插件', exact: true })).toHaveCount(0)
  await directory.getByRole('button', { name: 'Gemini Images', exact: true }).click()
  const detail = page.getByRole('dialog', { name: 'Gemini Images', exact: true })
  await expect(detail.getByRole('link', { name: /配置.*渠道/ })).toBeVisible()
  await expect(detail.getByRole('button', { name: '调用方向', exact: true })).toHaveCount(0)
  await expect(detail.getByRole('button', { name: '上游调用', exact: true })).toHaveCount(0)
  await expect(detail.getByRole('button', { name: '下游接入', exact: true })).toHaveCount(0)
  await page.keyboard.press('Escape')
  await expect(detail).toHaveCount(0)
  await category.getByRole('button', { name: '平台预设', exact: true }).click()
  await expect(directory.getByRole('article')).toHaveCount(documentedFamilies.filter(family => family.category === 'platform').length + 1)
  await expect(directory.getByRole('heading', { name: '平台图片协议', exact: true })).toBeVisible()
  await expect(directory.getByRole('heading', { name: '自定义接入协议', exact: true })).toHaveCount(0)
  await category.getByRole('button', { name: '自定义', exact: true }).click()
  await expect(directory.getByRole('article')).toHaveCount(documentedFamilies.filter(family => family.category === 'custom').length + 1)
  await expect(directory.getByRole('heading', { name: '自定义接入协议', exact: true })).toBeVisible()
  await expect(directory.getByRole('heading', { name: '平台图片协议', exact: true })).toHaveCount(0)
  await expect(directory.getByRole('heading', { name: '未标注 OpenAI 插件', exact: true })).toHaveCount(0)
  await category.getByRole('button', { name: '全部', exact: true }).click()
  await expect(directory.getByRole('article')).toHaveCount(documentedFamilies.length + 3)
  await expect(directory.getByRole('article').filter({ has: page.getByRole('heading', { name: '未标注 OpenAI 插件', exact: true }) })).toContainText('未分类')
  await noHorizontalOverflow(page)
})

test('统一插件详情同时服务下游调用和上游渠道', async ({ page }) => {
  await operatorMock(page, route => json(route, { scope: 'operator_process', snapshot_id: 'unified-detail', data: Object.values(pluginDocumentation) }))
  await page.goto('/plugins'); await connect(page)
  for (const id of ['openai-images', 'gemini-images', 'platform-images'] as const) {
    const source = pluginDocumentation[`client/${id}`]
    const name = source.manifest.protocol_family.name
    await page.getByRole('button', { name, exact: true }).click()
    const detail = page.getByRole('dialog', { name, exact: true })
    await expect(detail.getByRole('button', { name: '上游调用', exact: true })).toHaveCount(0)
    await expect(detail.getByRole('button', { name: '下游接入', exact: true })).toHaveCount(0)
    await expect(detail.getByRole('link', { name: /配置.*渠道/ })).toBeVisible()
    await expect(detail.getByRole('button', { name: '调用示例', exact: true })).toBeVisible()
    await page.keyboard.press('Escape')
    await expect(detail).toHaveCount(0)
  }
})
test('同一插件只选择一个精确版本', async ({ page }) => {
  const metadata = { id: 'studio/images', name: 'Studio Images', category: 'custom' as const, author: 'Studio' }
  const entries = (['v1', 'v2'] as const).flatMap(version => (['client', 'provider'] as const).map(kind => {
    const entry = descriptor('studio-images', 'Studio Images', kind)
    entry.manifest.key.version = version
    entry.manifest.protocol_family = metadata
    if (kind === 'provider') entry.provider_binding = { protocol: 'CUSTOM', adapter_revision: `plugin/studio-images/${version}` }
    return entry
  }))
  await operatorMock(page, route => json(route, catalog(entries)))
  await page.goto('/plugins'); await connect(page)
  const directory = page.getByLabel('已安装协议插件', { exact: true })
  const family = directory.getByRole('row').filter({ hasText: metadata.name })
  await expect(family).toHaveCount(1)
  await family.getByRole('button', { name: new RegExp(`^${metadata.name}(?:$|，当前版本)`) }).click()
  const detail = page.getByRole('dialog', { name: metadata.name, exact: true })
  const version = detail.getByRole('combobox', { name: '插件版本', exact: true })
  const configure = detail.getByRole('link', { name: '配置 Studio Images 渠道', exact: true })
  await expect(version).toContainText('v2 · 已发布')
  await expect(detail.getByLabel('插件信息').getByText('v2', { exact: true })).toBeVisible()
  await expect(configure).toHaveAttribute('href', '/channels?new=1&plugin=studio-images&version=v2')
  await chooseOption(page, version, 'v1 · 已发布')
  await expect(detail.getByLabel('插件信息').getByText('v1', { exact: true })).toBeVisible()
  await expect(configure).toHaveAttribute('href', '/channels?new=1&plugin=studio-images&version=v1')
  await expect(detail.getByRole('button', { name: '请求接口实现', exact: true })).toHaveCount(0)
  await expect(detail.getByRole('button', { name: '渠道接口实现', exact: true })).toHaveCount(0)
  await noHorizontalOverflow(page)
})
test('只注册单一方向的插件仅展示可用功能', async ({ page }) => {
  const entries = (['client', 'provider'] as const).map(kind => {
    const entry = descriptor(`studio-${kind}`, kind === 'client' ? 'Studio 下游' : 'Studio 上游', kind)
    entry.manifest.protocol_family = { id: `studio/${kind}`, name: entry.manifest.name, category: 'custom', author: 'Studio' }
    return entry
  })
  await operatorMock(page, route => json(route, catalog(entries)))
  await page.goto('/plugins'); await connect(page)
  for (const entry of entries) {
    await page.getByRole('button', { name: entry.manifest.name, exact: true }).click()
    const detail = page.getByRole('dialog', { name: entry.manifest.name, exact: true })
    await expect(detail.getByLabel('调用方向', { exact: true })).toHaveCount(0)
    await expect(detail.getByRole('button', { name: '关联配置', exact: true })).toHaveCount(entry.manifest.key.kind === 'provider' ? 1 : 0)
    await expect(detail.getByRole('link', { name: /配置.*渠道/ })).toHaveCount(entry.manifest.key.kind === 'provider' ? 1 : 0)
    await page.keyboard.press('Escape')
  }
})

test('插件关联配置按绑定版本查询，分页并保留渠道与路由入口', async ({ page }, testInfo) => {
  const provider = descriptor('studio-images', 'Studio 图片插件', 'provider')
  provider.origin = 'trusted'
  provider.provider_binding = { protocol: 'CUSTOM', adapter_revision: 'custom-json/v1', template_revision: 'plugin-studio-images-v1' }
  await operatorMock(page, route => json(route, catalog([provider])))
  const channel = { id: 'chn_01ARZ3NDEKTSV4RRFFQ69G5FAV', tenant_id: tenantID, name: 'Studio 主渠道', protocol: 'CUSTOM', adapter_revision: 'custom-json/v1', template_revision: 'plugin-studio-images-v1', base_url: 'https://studio.example.com', status: 'ACTIVE', config_version: 1, priority: 0, weight: 1, max_remote_operations: 32, created_at: tenant.created_at, updated_at: tenant.updated_at }
  const otherTemplate = { ...channel, id: 'chn_01ARZ3NDEKTSV4RRFFQ69G5FAT', name: '另一个插件版本渠道', template_revision: 'plugin-studio-images-v2' }
  const cursors: (string | null)[] = []
  await page.route('**/channels?**', async route => {
    const url = new URL(route.request().url())
    expect(url.searchParams.get('adapter_revision')).toBe(channel.adapter_revision)
    expect(url.searchParams.get('protocol')).toBe('CUSTOM')
    cursors.push(url.searchParams.get('after'))
    return json(route, url.searchParams.has('after')
      ? { object: 'list', data: [{ ...channel, id: 'chn_01ARZ3NDEKTSV4RRFFQ69G5FAW', name: 'Studio 备用渠道', status: 'DISABLED' }] }
      : { object: 'list', data: [channel, otherTemplate], next_after: 'bound-next' })
  })
  await page.goto('/plugins'); await connect(page)
  await page.getByRole('button', { name: /^Studio 图片插件(?:$|，当前版本)/ }).click()
  const detail = page.getByRole('dialog', { name: 'Studio 图片插件', exact: true })
  await detail.getByRole('button', { name: '关联配置', exact: true }).click()
  const connection = detail.locator('li').filter({ hasText: channel.name })
  await expect(connection.getByText(channel.name, { exact: true })).toBeVisible()
  await expect(connection.getByRole('link', { name: '配置', exact: true })).toHaveAttribute('href', `/channels?channel=${channel.id}`)
  await expect(detail.getByRole('link', { name: otherTemplate.name, exact: true })).toHaveCount(0)
  await detail.getByRole('button', { name: '加载更多', exact: true }).click()
  const nextConnection = detail.locator('li').filter({ hasText: 'Studio 备用渠道' })
  await expect(nextConnection.getByText('Studio 备用渠道', { exact: true })).toBeVisible()
  await expect(nextConnection.getByRole('link', { name: '配置', exact: true })).toHaveAttribute('href', '/channels?channel=chn_01ARZ3NDEKTSV4RRFFQ69G5FAW')
  expect(cursors).toEqual([null, 'bound-next'])
  await noHorizontalOverflow(page)
  await page.screenshot({ path: testInfo.outputPath('plugin-connections.png'), fullPage: true, animations: 'disabled' })
})

test('插件关联配置拒绝旧服务忽略筛选返回的其他版本渠道', async ({ page }) => {
  const provider = descriptor('gemini', 'Gemini 关联验证', 'provider')
  await operatorMock(page, route => json(route, catalog([provider])))
  await page.route('**/channels?**', route => json(route, { object: 'list', data: [{ id: 'chn_01ARZ3NDEKTSV4RRFFQ69G5FAV', tenant_id: tenantID, name: '不相关的旧渠道', protocol: 'GEMINI', status: 'ACTIVE', config_version: 1, priority: 0, weight: 1, max_remote_operations: 32, created_at: tenant.created_at, updated_at: tenant.updated_at }] }))
  await page.goto('/plugins'); await connect(page)
  await page.getByRole('button', { name: /^Gemini 关联验证(?:$|，当前版本)/ }).click()
  const detail = page.getByRole('dialog', { name: 'Gemini 关联验证', exact: true })
  await detail.getByRole('button', { name: '关联配置', exact: true }).click()
  await expect(detail.getByRole('alert')).toContainText('管理服务未返回匹配的插件绑定')
  await expect(detail.getByRole('link', { name: '不相关的旧渠道', exact: true })).toHaveCount(0)
})
