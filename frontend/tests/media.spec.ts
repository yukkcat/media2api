import { expect, test, type Page, type Route } from '@playwright/test'

const token = 'media-browser-test-token-000000000000'
const tenantID = 'ten_01ARZ3NDEKTSV4RRFFQ69G5FAV'
const timestamp = '2026-11-12T12:00:00Z'

function artifact(id: string, width = 1024, height = 768) {
  return { id, content_status: 'AVAILABLE', retention_status: 'RETAINED', storage_location: 'LOCAL', media_type: 'image/png', created_at: timestamp, width, height }
}

function job(id: string, artifacts: ReturnType<typeof artifact>[]) {
  return {
    id, tenant_id: tenantID, request_id: 'req_01ARZ3NDEKTSV4RRFFQ69G5FAX', client_key_id: 'ck_01ARZ3NDEKTSV4RRFFQ69G5FAY',
    client_key_prefix: 'm2a_test', client_protocol: 'OPENAI', public_model_id: 'image-model', provider_protocol: 'GEMINI',
    media_kind: 'image', operation: 'GENERATE', status: 'SUCCEEDED', created_at: timestamp, updated_at: timestamp,
    terminal_at: timestamp, expected_outputs: artifacts.length, artifact_count: artifacts.length, artifacts,
  }
}

async function json(route: Route, value: unknown, status = 200) {
  await route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(value) })
}

async function openMedia(page: Page) {
  const single = job('job_01ARZ3NDEKTSV4RRFFQ69G5FAV', [artifact('art_01ARZ3NDEKTSV4RRFFQ69G5FAV')])
  const multiple = job('job_01ARZ3NDEKTSV4RRFFQ69G5FB0', [
    artifact('art_01ARZ3NDEKTSV4RRFFQ69G5FB1', 1024, 768),
    artifact('art_01ARZ3NDEKTSV4RRFFQ69G5FB2', 1024, 576),
    artifact('art_01ARZ3NDEKTSV4RRFFQ69G5FB3', 768, 1024),
    artifact('art_01ARZ3NDEKTSV4RRFFQ69G5FB4', 1024, 768),
  ])
  await page.route('**/operator/v1/**', async route => {
    const url = new URL(route.request().url())
    if (url.pathname === '/operator/v1/tenants') return json(route, { object: 'list', data: [{ id: tenantID, name: '媒体页面验收', status: 'ACTIVE', created_at: timestamp, updated_at: timestamp }] })
    if (url.pathname.endsWith('/jobs')) return json(route, { object: 'list', data: [single, multiple] })
    return json(route, { error: { code: 'unexpected', message: 'Unexpected request' } })
  })
  await page.goto('/media')
  await page.getByLabel('管理令牌', { exact: true }).fill(token)
  await page.getByRole('button', { name: '登录', exact: true }).click()
  await expect(page.getByRole('heading', { name: '媒体文件', exact: true })).toBeVisible()
}

test('media jobs and image results use responsive masonry without losing results', async ({ page }) => {
  await openMedia(page)
  const galleryItems = page.locator('.m2-media-grid .m2-media-artifact')
  const multiple = galleryItems.filter({ hasText: '已生成 4 / 目标 4' })
  await expect(galleryItems).toHaveCount(5)
  await expect(multiple).toHaveCount(4)
  for (const index of [1, 2, 3, 4]) await expect(multiple.filter({ hasText: `第 ${index} 张` })).toHaveCount(1)

  const layout = await page.evaluate(() => {
    const galleryItems = [...document.querySelectorAll<HTMLElement>('.m2-media-grid .m2-media-artifact')]
    const distinctColumns = (items: HTMLElement[]) => new Set(items.map(item => Math.round(item.getBoundingClientRect().left))).size
    return {
      columnCount: getComputedStyle(document.querySelector('.m2-media-grid')!).gridTemplateColumns.split(' ').length,
      columns: distinctColumns(galleryItems),
      widths: galleryItems.map(item => item.getBoundingClientRect().width),
      heights: galleryItems.map(item => item.getBoundingClientRect().height),
    }
  })
  const actionButtonHeights = await multiple.evaluateAll(items => {
    const actionButtons = items.flatMap(item => [...item.querySelectorAll<HTMLElement>('.m2-media-meta button')])
    return actionButtons.map(button => button.getBoundingClientRect().height)
  })
  if (page.viewportSize()!.width <= 560) {
    expect(layout.columns).toBe(1)
    expect(Math.min(...layout.widths)).toBeGreaterThan(300)
  } else {
    expect(layout.columnCount).toBeGreaterThanOrEqual(3)
    expect(layout.columns).toBeGreaterThanOrEqual(3)
    expect(Math.min(...layout.widths)).toBeGreaterThan(250)
  }
  expect(layout.columns).toBe(layout.columnCount)
  expect(Math.max(...layout.widths) - Math.min(...layout.widths)).toBeLessThanOrEqual(1)
  expect(Math.max(...layout.heights) - Math.min(...layout.heights)).toBeGreaterThan(20)
  if (page.viewportSize()!.width > 560) expect(Math.max(...actionButtonHeights)).toBeLessThanOrEqual(36)
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1)).toBe(true)
})

test('媒体页显示到期时间，已结束的任务不会继续轮询', async ({ page }, testInfo) => {
  await page.emulateMedia({ reducedMotion: 'reduce' })
  await page.clock.install({ time: new Date(timestamp) })
  await openMedia(page)
  const artifactID = 'art_01ARZ3NDEKTSV4RRFFQ69G5FAV'
  let reads = 0
  await page.route('**/operator/v1/tenants/' + tenantID + '/jobs?**', route => {
    reads++
    const saved = {
      ...artifact(artifactID), content_status: 'AVAILABLE', retention_status: 'RETAINED',
      expires_at: '2099-11-15T00:00:00Z',
    }
    return json(route, { object: 'list', data: [job('job_01ARZ3NDEKTSV4RRFFQ69G5FAV', [saved])] })
  })
  await page.route('**/artifacts/' + artifactID + '/content', route => route.fulfill({
    status: 200, contentType: 'image/png',
    body: Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVQIHWP4z8DwHwAFgAI/ScL/nwAAAABJRU5ErkJggg==', 'base64'),
  }))
  await page.getByRole('button', { name: '刷新', exact: true }).click()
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


test('媒体分页按任务切换，两种视图保留全部图片，翻页失败保留已有结果', async ({ page }) => {
  await openMedia(page)
  const first = job('job_01ARZ3NDEKTSV4RRFFQ69G5FAV', [
    artifact('art_01ARZ3NDEKTSV4RRFFQ69G5FAV'),
    artifact('art_01ARZ3NDEKTSV4RRFFQ69G5FAW'),
  ])
  const second = { ...job('job_01ARZ3NDEKTSV4RRFFQ69G5FB0', [artifact('art_01ARZ3NDEKTSV4RRFFQ69G5FB0')]), public_model_id: 'second-page-model' }
  let failNext = true
  await page.route('**/operator/v1/tenants/' + tenantID + '/jobs?**', route => {
    const url = new URL(route.request().url())
    expect(url.searchParams.get('limit')).toBe('20')
    expect(url.searchParams.get('include_artifacts')).toBe('true')
    expect(url.searchParams.get('managed_images_only')).toBe('true')
    if (url.searchParams.has('after')) {
      expect(url.searchParams.get('after')).toBe(first.id)
      return failNext ? json(route, { error: { code: 'unavailable', message: '暂时不可用' } }, 502) : json(route, { object: 'list', data: [second] })
    }
    return json(route, { object: 'list', data: [first], next_after: first.id })
  })
  await page.getByRole('button', { name: '刷新', exact: true }).click()
  await expect(page.locator('.m2-media-artifact')).toHaveCount(2)
  await expect(page.getByText('本页 1 任务 · 2 图', { exact: true })).toBeVisible()
  await page.getByRole('button', { name: '列表视图', exact: true }).click()
  await expect(page.getByRole('table', { name: '媒体文件列表', exact: true })).toBeVisible()
  await expect(page.locator('.m2-media-artifact-row')).toHaveCount(2)
  await page.getByRole('button', { name: '下一页', exact: true }).click()
  await expect(page.getByRole('alert')).toContainText('已加载的内容仍保留')
  await expect(page.locator('.m2-media-artifact-row')).toHaveCount(2)
  await expect(page.getByRole('spinbutton', { name: '跳转到第几页', exact: true })).toHaveValue('1')
  failNext = false
  await page.getByRole('button', { name: '下一页', exact: true }).click()
  await expect(page.getByRole('spinbutton', { name: '跳转到第几页', exact: true })).toHaveValue('2')
  await expect(page.locator('.m2-media-artifact-row')).toHaveCount(1)
  await expect(page.getByText('second-page-model', { exact: true })).toBeVisible()
  await expect(page.getByRole('button', { name: '下一页', exact: true })).toBeDisabled()
  await page.getByRole('button', { name: '上一页', exact: true }).click()
  await page.getByRole('button', { name: '卡片视图', exact: true }).click()
  await expect(page.locator('.m2-media-artifact')).toHaveCount(2)
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1)).toBe(true)
})

test('媒体搜索使用服务端筛选，无结果仍保留相同目录和分页', async ({ page }) => {
  await openMedia(page)
  let receivedSearch = ''
  await page.route('**/operator/v1/tenants/' + tenantID + '/jobs?**', route => {
    receivedSearch = new URL(route.request().url()).searchParams.get('search') ?? ''
    return json(route, { object: 'list', data: [] })
  })
  await page.getByRole('textbox', { name: '搜索媒体文件', exact: true }).fill('unknown-model')
  await expect(page.getByText('没有匹配的媒体文件', { exact: true })).toBeVisible()
  expect(receivedSearch).toBe('unknown-model')
  await expect(page.locator('.m2-resource-results > .m2-empty')).toHaveCount(1)
  await expect(page.getByRole('navigation', { name: '列表分页', exact: true })).toBeVisible()
  await expect(page.getByRole('button', { name: '上一页', exact: true })).toBeDisabled()
  await expect(page.getByRole('button', { name: '下一页', exact: true })).toBeDisabled()
})

test('媒体列表沿用共享表头和行高，次要操作收进统一菜单', async ({ page }) => {
  await openMedia(page)
  await page.getByRole('button', { name: '列表视图', exact: true }).click()
  await expect(page.locator('.m2-media-artifact-row')).toHaveCount(5)
  const layout = await page.locator('.m2-media-table').evaluate(table => {
    const style = getComputedStyle(table)
    return {
      expectedRow: Number.parseFloat(style.getPropertyValue('--m2-table-row-height')),
      expectedHeader: Number.parseFloat(style.getPropertyValue('--m2-table-header-height')),
      header: table.querySelector('thead')!.getBoundingClientRect().height,
      rows: [...table.querySelectorAll('tbody tr')].map(row => row.getBoundingClientRect().height),
      actions: [...table.querySelectorAll('.m2-resource-row-actions')].map(actions => [...actions.querySelectorAll('button')].map(button => button.getBoundingClientRect().y)),
      previews: [...table.querySelectorAll('.m2-media-frame')].map(frame => frame.getBoundingClientRect().height),
    }
  })
  expect(Math.abs(layout.header - layout.expectedHeader)).toBeLessThanOrEqual(1)
  for (const height of layout.rows) expect(Math.abs(height - layout.expectedRow)).toBeLessThanOrEqual(1)
  for (const positions of layout.actions) expect(Math.max(...positions) - Math.min(...positions)).toBeLessThanOrEqual(1)
  for (const height of layout.previews) expect(height).toBe(48)
  await page.getByRole('button', { name: '更多操作：image-model · 第 1 张', exact: true }).first().click()
  await expect(page.getByRole('menuitem', { name: '下载原图', exact: true })).toBeDisabled()
  await expect(page.getByRole('menuitem', { name: '查看使用日志', exact: true })).toBeEnabled()
})

test('媒体图片支持当前页全选、单张取消和批量移除', async ({ page }) => {
  const managed = (id: string) => ({ ...artifact(id), content_status: 'AVAILABLE', retention_status: 'RETAINED', storage_location: 'OBJECT', expires_at: '2099-11-15T00:00:00Z' })
  const third = managed('art_01ARZ3NDEKTSV4RRFFQ69G5FB9')
  const mediaJob = job('job_01ARZ3NDEKTSV4RRFFQ69G5FC0', [managed('art_01ARZ3NDEKTSV4RRFFQ69G5FC1'), managed('art_01ARZ3NDEKTSV4RRFFQ69G5FC2'), third])
  let deleteBody: unknown = null
  await page.route('**/operator/v1/**', async route => {
    const url = new URL(route.request().url())
    if (url.pathname === '/operator/v1/tenants') return json(route, { object: 'list', data: [{ id: tenantID, name: '媒体选择验收', status: 'ACTIVE', created_at: timestamp, updated_at: timestamp }] })
    if (url.pathname.endsWith('/artifacts/delete')) {
      deleteBody = route.request().postDataJSON()
      return json(route, { removed: 3 })
    }
    if (url.pathname.endsWith('/jobs')) return json(route, { object: 'list', data: [mediaJob] })
    return json(route, { error: { code: 'unexpected', message: 'Unexpected request' } })
  })
  await page.goto('/media')
  await page.getByLabel('管理令牌', { exact: true }).fill(token)
  await page.getByRole('button', { name: '登录', exact: true }).click()
  await expect(page.getByRole('heading', { name: '媒体文件', exact: true })).toBeVisible()
  await expect(page.getByLabel('选择第 1 张图片')).toBeEnabled()
  await expect(page.getByLabel('选择第 2 张图片')).toBeEnabled()
  await expect(page.getByLabel('选择第 3 张图片')).toBeEnabled()
  await expect(page.locator('.m2-media-artifact')).toHaveCount(3)
  await page.getByLabel('选择本页图片').check()
  await expect(page.getByText('已选择 3 项', { exact: true })).toBeVisible()
  await page.getByLabel('选择第 1 张图片').uncheck()
  await expect(page.getByText('已选择 2 项', { exact: true })).toBeVisible()
  await page.getByLabel('选择第 1 张图片').check()
  await page.getByRole('button', { name: '移除图片', exact: true }).click()
  await expect(page.getByRole('dialog')).toContainText('移除 3 张图片')
  await page.getByRole('button', { name: '确认移除', exact: true }).click()
  await expect(page.getByRole('status')).toContainText('已从媒体页移除 3 张图片')
  expect(deleteBody).toEqual({ artifacts: [
    { job_id: mediaJob.id, artifact_id: 'art_01ARZ3NDEKTSV4RRFFQ69G5FC1' },
    { job_id: mediaJob.id, artifact_id: 'art_01ARZ3NDEKTSV4RRFFQ69G5FC2' },
    { job_id: mediaJob.id, artifact_id: third.id },
  ] })
  await page.getByRole('button', { name: '列表视图' }).click()
  await page.getByLabel('选择本页图片').check()
  await expect(page.getByText('已选择 3 项', { exact: true })).toBeVisible()
})

test('媒体页只请求有效保存的图片，移除后显示空列表', async ({ page }) => {
  const saved = artifact('art_01ARZ3NDEKTSV4RRFFQ69G5FC3')
  let removed = false
  await page.route('**/operator/v1/**', async route => {
    const url = new URL(route.request().url())
    if (url.pathname === '/operator/v1/tenants') return json(route, { object: 'list', data: [{ id: tenantID, name: '媒体库筛选验收', status: 'ACTIVE', created_at: timestamp, updated_at: timestamp }] })
    if (url.pathname.endsWith('/artifacts/delete')) { removed = true; return json(route, { removed: 1 }) }
    if (url.pathname.endsWith('/jobs')) {
      expect(url.searchParams.get('managed_images_only')).toBe('true')
      return json(route, { object: 'list', data: removed ? [] : [job('job_01ARZ3NDEKTSV4RRFFQ69G5FC7', [saved])] })
    }
    return json(route, { error: { code: 'unexpected', message: 'Unexpected request' } })
  })
  await page.goto('/media')
  await page.getByLabel('管理令牌', { exact: true }).fill(token)
  await page.getByRole('button', { name: '登录', exact: true }).click()
  await expect(page.locator('.m2-media-artifact')).toHaveCount(1)
  await expect(page.locator('.m2-media-empty-job, .m2-media-truncated-job')).toHaveCount(0)
  await expect(page.getByLabel('选择第 1 张图片')).toBeEnabled()
  await page.getByLabel('选择本页图片').check()
  await expect(page.getByText('已选择 1 项', { exact: true })).toBeVisible()
  await page.getByRole('button', { name: '移除图片', exact: true }).click()
  await page.getByRole('button', { name: '确认移除', exact: true }).click()
  await expect(page.locator('.m2-media-artifact')).toHaveCount(0)
  await expect(page.getByText('还没有媒体文件', { exact: true })).toBeVisible()
  await expect(page.locator('.m2-media-empty-job, .m2-media-truncated-job')).toHaveCount(0)
  await page.getByRole('button', { name: '列表视图', exact: true }).click()
  await expect(page.locator('.m2-media-artifact-row')).toHaveCount(0)
})
