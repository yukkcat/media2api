import { expect, test, type Page, type Route } from '@playwright/test'

const tenantID = 'ten_01ARZ3NDEKTSV4RRFFQ69G5FAV'
const firstID = 'pm_01ARZ3NDEKTSV4RRFFQ69G5FB0'
const secondID = 'pm_01ARZ3NDEKTSV4RRFFQ69G5FB1'
const token = 'model-monitor-browser-test-token'
const from = Date.parse('2026-10-20T12:00:00Z')
const now = new Date(from + 24 * 3_600_000).toISOString()

function model(id: string, name: string, mediaKind = 'image') {
  const revisionID = id === firstID ? 'mr_01ARZ3NDEKTSV4RRFFQ69G5FC0' : 'mr_01ARZ3NDEKTSV4RRFFQ69G5FC1'
  return {
    model: { id, tenant_id: tenantID, public_id: name, status: 'ACTIVE', active_revision_id: revisionID, created_at: now, updated_at: now },
    revision: { id: revisionID, tenant_id: tenantID, public_model_id: id, revision: 1, status: 'PUBLISHED', scheduling_domain_id: 'm2a:test', created_at: now,
      capabilities: { media_kind: mediaKind, operations: ['generate'], max_outputs: 4, max_inputs: 0, max_width: 0, max_height: 0, supports_mask: false } },
    routes: [],
  }
}

async function json(route: Route, value: unknown, status = 200) {
  await route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(value) })
}

function statistics(modelID: string, succeeded: number, failed: number, inFlight = 0) {
  const buckets = Array.from({ length: 24 }, (_, index) => ({
    from: new Date(from + index * 3_600_000).toISOString(),
    to: new Date(from + (index + 1) * 3_600_000).toISOString(),
    succeeded: index === 23 ? succeeded : 0,
    failed: index === 23 ? failed : 0,
    latency_samples: index === 23 ? succeeded : 0,
    latency_p50_ms: index === 23 && succeeded ? 1200 : 0,
    latency_p95_ms: index === 23 && succeeded ? 2400 : 0,
  }))
  return { model_id: modelID, succeeded, failed, in_flight: inFlight, latency_samples: succeeded, latency_p50_ms: succeeded ? 1200 : 0, latency_p95_ms: succeeded ? 2400 : 0, buckets }
}

function rollingStatistics(modelID: string, fromMs: number, toMs: number) {
  const originMs = Math.floor(fromMs / 3_600_000) * 3_600_000
  const count = Math.ceil((toMs - originMs) / 3_600_000)
  const buckets = Array.from({ length: count }, (_, index) => {
    const bucketFrom = Math.max(fromMs, originMs + index * 3_600_000)
    const bucketTo = Math.min(toMs, originMs + (index + 1) * 3_600_000)
    return { from: new Date(bucketFrom).toISOString(), to: new Date(bucketTo).toISOString(), succeeded: index === count - 1 ? 1 : 0, failed: 0, latency_samples: index === count - 1 ? 1 : 0, latency_p50_ms: index === count - 1 ? 1200 : 0, latency_p95_ms: index === count - 1 ? 2400 : 0 }
  })
  return { model_id: modelID, succeeded: 1, failed: 0, in_flight: 0, latency_samples: 1, latency_p50_ms: 1200, latency_p95_ms: 2400, buckets }
}

async function setup(page: Page, empty = false, longName = false, modelCount = 2) {
  const alphabet = '0123456789ABCDEFGHJKMNPQRSTVWXYZ'
  const entries = empty ? [] : modelCount === 2
    ? [model(firstID, longName ? 'gpt-image-2-image-generation-model-with-a-long-provider-specific-name' : 'gpt-image-2'), model(secondID, 'video-studio', 'video')]
    : Array.from({ length: modelCount }, (_, index) => model(`${firstID.slice(0, -1)}${alphabet[index]}`, `image-model-${String(index + 1).padStart(2, '0')}`))
  const unexpected: string[] = []
  await page.route('**/operator/v1/**', async route => {
    const request = route.request()
    const url = new URL(request.url())
    const path = url.pathname
    expect(request.headers().authorization).toBe(`Bearer ${token}`)
    if (path === '/operator/v1/tenants') return json(route, { object: 'list', data: [{ id: tenantID, name: '本地验收', status: 'ACTIVE', created_at: now, updated_at: now }] })
    if (path === '/operator/v1/system/update-status') return json(route, {
      current_version: '1.0.0', latest_version: '1.0.0', update_available: false,
      release_url: '', release_notes: '', published_at: null,
      status: 'CURRENT',
    })
    if (path === '/operator/v1/system/update') return json(route, {
      supported: false, phase: 'IDLE', current_version: '1.0.0', target_version: '', error_code: '', updated_at: now,
    })
    if (path.endsWith('/model-routing')) return json(route, { object: 'list', data: entries })
    if (path.endsWith('/models/statistics')) {
      expect(url.searchParams.get('model_ids')).toBe(entries.map(entry => entry.model.id).sort().join(','))
      return json(route, { from: new Date(from).toISOString(), to: now, data: entries.map(entry => entry.model.id === firstID ? statistics(firstID, 95, 5, 2) : statistics(entry.model.id, 0, 0, 3)) })
    }
    unexpected.push(`${request.method()} ${path}`)
    return json(route, { error: { code: 'unexpected', message: 'Unexpected Operator request' } }, 500)
  })
  await page.goto('/model-monitor')
  await page.getByLabel('管理令牌', { exact: true }).fill(token)
  await page.getByRole('button', { name: '登录', exact: true }).click()
  await expect(page.getByRole('heading', { level: 1, name: '模型监控', exact: true })).toBeVisible()
  return { unexpected }
}

test('model monitor groups downstream health by model and supports search and attention filters', async ({ page }) => {
  const { unexpected } = await setup(page)
  await expect(page.getByRole('heading', { name: 'gpt-image-2', exact: true })).toBeVisible()
  await expect(page.getByText('95.00%', { exact: true })).toBeVisible()
  await expect(page.getByText('运行良好', { exact: true })).toBeVisible()
  const healthCard = page.locator('.m2-model-health-card').first()
  await expect(healthCard).toHaveClass(/m2-resource-card/)
  await page.getByRole('button', { name: '模型监控统计说明', exact: true }).click()
  await expect(page.getByRole('tooltip')).toContainText('最近 24 小时')
  await expect(page.getByRole('tooltip')).toContainText('≥90% 正常')
  await expect(page.getByRole('tooltip')).toContainText('70%–90% 关注')
  await expect(page.locator('.m2-model-health-timeline > span.is-mixed')).toHaveCount(0)
  await expect(page.locator('.m2-model-health-timeline > span.is-good')).toHaveCount(1)
  const goodColors = () => page.evaluate(() => ({
    attentionLegend: getComputedStyle(document.querySelector('.m2-model-monitor-legend i.is-attention')!).backgroundColor,
    timelineGood: getComputedStyle(document.querySelector('.m2-model-health-timeline > span.is-good')!).backgroundColor,
  }))
  const lightColors = await goodColors()
  expect(lightColors.timelineGood).not.toBe(lightColors.attentionLegend)
  await page.evaluate(() => { document.documentElement.dataset.theme = 'dark' })
  const darkColors = await goodColors()
  expect(darkColors.timelineGood).not.toBe(darkColors.attentionLegend)
  expect(darkColors.timelineGood).not.toBe(lightColors.timelineGood)
  await page.getByRole('button', { name: '模型监控统计说明', exact: true }).click()
  await expect(page.getByRole('group', { name: /gpt-image-2 最近 24 小时/ }).locator(':scope > span')).toHaveCount(24)
  await expect(page.locator('.m2-model-health-card.is-idle .m2-model-health-status')).toHaveText(/无已完成调用/)
  await page.getByRole('combobox', { name: '模型健康筛选' }).click()
  await page.getByRole('option', { name: /需关注/ }).click()
  await expect(page.getByText('没有符合条件的模型', { exact: true })).toBeVisible()
  await page.getByRole('combobox', { name: '模型健康筛选' }).click()
  await page.getByRole('option', { name: '全部状态', exact: true }).click()
  await page.getByRole('textbox', { name: '搜索模型', exact: true }).fill('video')
  await expect(page.getByRole('heading', { name: 'video-studio', exact: true })).toBeVisible()
  await expect(page.getByRole('heading', { name: 'gpt-image-2', exact: true })).toHaveCount(0)
  expect(unexpected).toEqual([])
})

test('model monitor handles no configured models without requesting empty statistics', async ({ page }) => {
  await setup(page, true)
  await expect(page.getByText('还没有可监控的模型', { exact: true })).toBeVisible()
  await expect(page.getByRole('link', { name: /前往模型管理/ })).toHaveAttribute('href', '/models')
})

test('model monitor fits the mobile viewport without horizontal scrolling', async ({ page }) => {
  await setup(page)
  await expect(page.getByRole('heading', { name: 'gpt-image-2', exact: true })).toBeVisible()
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1)).toBe(true)
  const timeline = page.getByRole('group', { name: /gpt-image-2 最近 24 小时/ })
  expect(await timeline.boundingBox()).not.toBeNull()
})

test('model monitor keeps a clipped rolling window on one timeline row', async ({ page }) => {
  const rollingFrom = new Date(from + 30 * 60_000)
  const rollingTo = new Date(from + 24 * 3_600_000 + 30 * 60_000)
  await page.route('**/operator/v1/**', async route => {
    const request = route.request()
    const url = new URL(request.url())
    const path = url.pathname
    expect(request.headers().authorization).toBe(`Bearer ${token}`)
    if (path === '/operator/v1/tenants') return json(route, { object: 'list', data: [{ id: tenantID, name: '本地验收', status: 'ACTIVE', created_at: now, updated_at: now }] })
    if (path.endsWith('/model-routing')) return json(route, { object: 'list', data: [model(firstID, 'rolling-window-model')] })
    if (path.endsWith('/models/statistics')) return json(route, { from: rollingFrom.toISOString(), to: rollingTo.toISOString(), data: [rollingStatistics(firstID, rollingFrom.getTime(), rollingTo.getTime())] })
    return json(route, { error: { code: 'unexpected', message: 'Unexpected Operator request' } }, 500)
  })
  await page.goto('/model-monitor')
  await page.getByLabel('管理令牌', { exact: true }).fill(token)
  await page.getByRole('button', { name: '登录', exact: true }).click()
  const timeline = page.getByRole('group', { name: /rolling-window-model 最近 24 小时/ })
  await expect(timeline.locator(':scope > span')).toHaveCount(25)
  const buckets = await timeline.locator(':scope > span').all()
  const first = await buckets[0].boundingBox()
  const last = await buckets[24].boundingBox()
  expect(first).not.toBeNull()
  expect(last).not.toBeNull()
  expect(Math.abs((last?.y ?? 0) - (first?.y ?? 0))).toBeLessThanOrEqual(1)
})

test('model monitor shows bucket and truncated model details with shared hover cards', async ({ page }) => {
  const modelName = 'gpt-image-2-image-generation-model-with-a-long-provider-specific-name'
  await page.setViewportSize({ width: 390, height: 844 })
  await setup(page, false, true)

  const modelTitle = page.getByRole('heading', { name: modelName, exact: true })
  await expect(modelTitle).toHaveText(modelName)
  await modelTitle.hover()
  await expect(page.getByRole('tooltip').last()).toHaveText(modelName)

  const modelCard = page.locator('.m2-model-health-card').filter({ has: modelTitle })
  const timeline = modelCard.locator('.m2-model-health-timeline')
  const lastBucket = timeline.locator(':scope > span').nth(23)
  await lastBucket.hover()
  await expect(page.getByRole('tooltip').last()).toContainText('成功')
  await expect(page.getByRole('tooltip').last()).toContainText('95')
  await expect(page.getByRole('tooltip').last()).toContainText('失败')
  await expect(page.getByRole('tooltip').last()).toContainText('5')

  await expect(modelCard.locator('.m2-model-health-name-row')).toHaveCount(1)
  await expect(modelCard.locator('.m2-model-health-title > span')).toHaveCount(0)
  await expect(modelCard.getByText('图片模型', { exact: true })).toHaveCount(0)
  await expect(page.getByRole('tooltip').last()).toContainText('19:00')
  await expect(page.getByRole('tooltip').last()).toContainText('20:00')
  expect(await lastBucket.evaluate(element => getComputedStyle(element).cursor)).toBe('default')
})


test('model monitor shares pagination across cards and list and resets it when filtering', async ({ page }) => {
  await setup(page, false, false, 25)
  await expect(page.locator('.m2-model-health-card')).toHaveCount(20)
  await expect(page.getByText('共 25 个模型', { exact: true })).toBeVisible()
  await page.getByRole('button', { name: '下一页', exact: true }).click()
  await expect(page.locator('.m2-model-health-card')).toHaveCount(5)
  await expect(page.getByRole('spinbutton', { name: '跳转到第几页' })).toHaveValue('2')
  await page.getByRole('button', { name: '列表视图', exact: true }).click()
  await expect(page.getByRole('table', { name: '模型监控列表' }).locator('tbody tr')).toHaveCount(5)
  await expect(page.getByRole('columnheader', { name: '成功率', exact: true })).toBeVisible()
  await expect(page.getByRole('spinbutton', { name: '跳转到第几页' })).toHaveValue('2')
  await page.getByRole('textbox', { name: '搜索模型', exact: true }).fill('image-model-02')
  await expect(page.getByRole('spinbutton', { name: '跳转到第几页' })).toHaveValue('1')
  await expect(page.getByRole('table', { name: '模型监控列表' }).locator('tbody tr')).toHaveCount(1)
  await expect(page.getByRole('heading', { name: 'image-model-02', exact: true })).toBeVisible()
  await page.reload()
  await expect(page.getByRole('table', { name: '模型监控列表' })).toBeVisible()
})

test('model monitor keeps every card timeline inside its surface on a full page', async ({ page }) => {
  await setup(page, false, false, 25)
  const cards = page.locator('.m2-model-health-card')
  await expect(cards).toHaveCount(20)
  await expect(cards.locator('.m2-model-health-time-labels')).toHaveCount(20)

  const assertContentFits = async () => {
    const layout = await cards.evaluateAll(elements => elements.map(card => {
      const bounds = card.getBoundingClientRect()
      const labels = card.querySelector('.m2-model-health-time-labels')!.getBoundingClientRect()
      const timeline = card.querySelector('.m2-model-health-timeline')!.getBoundingClientRect()
      return {
        clipped: card.scrollHeight > card.clientHeight + 1,
        bottomSpace: bounds.bottom - labels.bottom,
        timelineInside: timeline.left >= bounds.left && timeline.right <= bounds.right,
      }
    }))
    for (const value of layout) {
      expect(value.clipped).toBe(false)
      expect(value.bottomSpace).toBeGreaterThanOrEqual(17)
      expect(value.timelineInside).toBe(true)
    }
  }
  await assertContentFits()
  await page.setViewportSize({ width: 320, height: 740 })
  await assertContentFits()
  await cards.last().scrollIntoViewIfNeeded()
  await expect(cards.last().locator('.m2-model-health-time-labels')).toBeInViewport()
})

test('model monitor keeps loaded statistics visible after a failed refresh', async ({ page }) => {
  await setup(page)
  await expect(page.getByRole('heading', { name: 'gpt-image-2', exact: true })).toBeVisible()
  await page.route('**/models/statistics?**', route => json(route, { error: { code: 'unavailable', message: '统计服务不可用' } }, 503))
  await page.getByRole('button', { name: '刷新', exact: true }).click()
  await expect(page.getByRole('alert')).toContainText('刷新统计失败，仍显示上次读取的数据。')
  await expect(page.getByText('95.00%', { exact: true })).toBeVisible()
  await expect(page.locator('.m2-model-health-card')).toHaveCount(2)
})
