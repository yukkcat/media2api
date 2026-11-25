import { expect, test, type Page, type Route } from '@playwright/test'

const tenantID = 'ten_01ARZ3NDEKTSV4RRFFQ69G5FAV'
const token = 'directory-layout-browser-test-token'
const timestamp = '2026-11-16T00:00:00Z'
const directories = [
  { path: '/channels', title: '上游渠道', empty: '没有匹配的渠道' },
  { path: '/models', title: '模型管理', empty: '还没有模型' },
  { path: '/model-monitor', title: '模型监控', empty: '还没有可监控的模型' },
  { path: '/media', title: '媒体文件', empty: '还没有媒体文件' },
] as const

async function json(route: Route, body: unknown, status = 200) {
  await route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(body) })
}

async function mockEmptyDirectories(page: Page, handle?: (route: Route, path: string) => Promise<boolean>) {
  const unexpected: string[] = []
  await page.route('**/operator/v1/**', async route => {
    const request = route.request()
    const path = new URL(request.url()).pathname
    expect(request.method()).toBe('GET')
    expect(request.headers().authorization).toBe(`Bearer ${token}`)
    if (handle && await handle(route, path)) return
    if (path === '/operator/v1/tenants') return json(route, {
      object: 'list', data: [{ id: tenantID, name: '目录布局验收', status: 'ACTIVE', created_at: timestamp, updated_at: timestamp }],
    })
    if (path === '/operator/v1/plugins') return json(route, { data: [], scope: 'operator_process', snapshot_id: 'layout-test' })
    if (path === '/operator/v1/system/update-status') return json(route, {
      current_version: '1.0.0', latest_version: '1.0.0', update_available: false,
      release_url: '', release_notes: '', published_at: null,
      status: 'CURRENT',
    })
    if (['channels', 'model-routing', 'jobs'].some(resource => path === `/operator/v1/tenants/${tenantID}/${resource}`)) {
      return json(route, { object: 'list', data: [], total_count: 0 })
    }
    unexpected.push(`${request.method()} ${path}`)
    return json(route, { error: { code: 'unexpected', message: 'Unexpected Operator request' } }, 500)
  })
  return unexpected
}

async function openDirectory(page: Page, directory: typeof directories[number], login = true) {
  await page.goto(directory.path)
  if (login) {
    await page.getByLabel('管理令牌', { exact: true }).fill(token)
    await page.getByRole('button', { name: '登录', exact: true }).click()
  }
  await expect(page.getByRole('heading', { level: 1, name: directory.title, exact: true })).toBeVisible()
}

async function layout(page: Page, stateSelector: string) {
  await expect(page.locator(`.m2-resource-results > ${stateSelector}`)).toBeVisible()
  await expect(page.locator('.m2-resource-directory-footer')).toBeVisible()
  return page.evaluate(selector => {
    const bounds = (element: Element) => {
      const rect = element.getBoundingClientRect()
      return { left: rect.left, top: rect.top, right: rect.right, bottom: rect.bottom, width: rect.width, height: rect.height }
    }
    const results = document.querySelector('.m2-resource-results')!
    const state = results.querySelector(`:scope > ${selector}`)!
    const style = getComputedStyle(results)
    const rect = bounds(results)
    return {
      heading: bounds(document.querySelector('.m2-page-header h1')!),
      results: rect,
      footer: bounds(document.querySelector('.m2-resource-directory-footer')!),
      state: bounds(state),
      inner: {
        left: rect.left + parseFloat(style.paddingLeft),
        top: rect.top + parseFloat(style.paddingTop),
        right: rect.right - parseFloat(style.paddingRight),
        bottom: rect.bottom - parseFloat(style.paddingBottom),
      },
      stateHasCardWrapper: state.closest('.m2-card') !== null,
      viewportHeight: innerHeight,
      horizontalOverflow: document.documentElement.scrollWidth > innerWidth + 1,
    }
  }, stateSelector)
}

type DirectoryLayout = Awaited<ReturnType<typeof layout>>

function expectResultStateToFillAvailableSpace(value: DirectoryLayout) {
  // Compare with the actual padded result region, rather than a fixed height.
  for (const edge of ['left', 'top', 'right', 'bottom'] as const) {
    expect(Math.abs(value.state[edge] - value.inner[edge]), `result state ${edge}`).toBeLessThanOrEqual(1)
  }
  expect(value.stateHasCardWrapper).toBe(false)
  expect(value.horizontalOverflow).toBe(false)
  expect(value.footer.bottom).toBeLessThanOrEqual(value.viewportHeight + 1)
  expect(value.results.bottom).toBeLessThanOrEqual(value.footer.top + 1)
}

function expectSamePageFrame(actual: DirectoryLayout, reference: DirectoryLayout) {
  for (const edge of ['left', 'top', 'height'] as const) {
    expect(Math.abs(actual.heading[edge] - reference.heading[edge]), `heading ${edge}`).toBeLessThanOrEqual(1)
  }
  for (const edge of ['left', 'right', 'bottom'] as const) {
    expect(Math.abs(actual.results[edge] - reference.results[edge]), `results ${edge}`).toBeLessThanOrEqual(1)
  }
  for (const edge of ['left', 'top', 'right', 'bottom'] as const) {
    expect(Math.abs(actual.footer[edge] - reference.footer[edge]), `footer ${edge}`).toBeLessThanOrEqual(1)
  }
}

async function footerContents(page: Page) {
  await expect(page.locator('.m2-resource-directory-footer')).toBeVisible()
  return page.locator('.m2-resource-directory-footer').evaluate(footer => {
    const bounds = (rect: DOMRect) => ({ left: rect.left, top: rect.top, right: rect.right, bottom: rect.bottom })
    const elements = [...footer.querySelectorAll('button, input, select, [role="combobox"], .m2-resource-page-jump > span, .m2-resource-directory-footer-summary')]
      .filter(element => {
        const style = getComputedStyle(element)
        const rect = element.getBoundingClientRect()
        return !element.closest('[aria-hidden="true"]') && style.visibility !== 'hidden' && rect.width > 0 && rect.height > 0
      })
    return {
      footer: bounds(footer.getBoundingClientRect()),
      viewport: { left: 0, top: 0, right: innerWidth, bottom: innerHeight },
      items: elements.map(element => {
        const label = element.getAttribute('aria-label') || element.textContent?.trim() || element.tagName
        const rect = bounds(element.getBoundingClientRect())
        // Text ranges reveal clipped content even when ancestors hide overflow.
        const range = document.createRange()
        range.selectNodeContents(element)
        const textRects = [...range.getClientRects()].filter(value => value.width > 0 && value.height > 0).map(bounds)
        return { label, rect, textRects }
      }),
    }
  })
}

for (const width of [320, 375]) {
  test(`${width}px 窄屏下所有目录分页控件和摘要均完整可见`, async ({ page }, testInfo) => {
    await page.setViewportSize({ width, height: 844 })
    const unexpected = await mockEmptyDirectories(page)
    for (const directory of directories) {
      await test.step(directory.title, async () => {
        await openDirectory(page, directory, directory === directories[0])
        await expect(page.getByRole('heading', { name: directory.empty, exact: true })).toBeVisible()
        const geometry = await footerContents(page)
        await testInfo.attach(`${width}px-${directory.path.slice(1)}-footer`, {
          body: JSON.stringify(geometry, null, 2), contentType: 'application/json',
        })
        expect(geometry.items.length).toBeGreaterThanOrEqual(5)
        for (const item of geometry.items) {
          for (const [index, rect] of [item.rect, ...item.textRects].entries()) {
            for (const [boundaryName, boundary] of Object.entries({ footer: geometry.footer, viewport: geometry.viewport })) {
              const label = `${directory.title} ${width}px ${item.label} ${index === 0 ? 'control' : `text ${index}`} in ${boundaryName}`
              expect.soft(rect.left, `${label} left`).toBeGreaterThanOrEqual(boundary.left - 1)
              expect.soft(rect.top, `${label} top`).toBeGreaterThanOrEqual(boundary.top - 1)
              expect.soft(rect.right, `${label} right`).toBeLessThanOrEqual(boundary.right + 1)
              expect.soft(rect.bottom, `${label} bottom`).toBeLessThanOrEqual(boundary.bottom + 1)
            }
          }
        }
      })
    }
    expect(unexpected).toEqual([])
  })
}

test('资源目录的空状态、标题和分页使用同一页面布局，切换视图不移动', async ({ page }) => {
  const unexpected = await mockEmptyDirectories(page)
  let reference: DirectoryLayout | undefined
  for (const directory of directories) {
    await test.step(directory.title, async () => {
      await openDirectory(page, directory, directory === directories[0])
      await expect(page.getByRole('heading', { name: directory.empty, exact: true })).toBeVisible()
      const emptyLayout = await layout(page, '.m2-empty')
      expectResultStateToFillAvailableSpace(emptyLayout)
      if (reference) expectSamePageFrame(emptyLayout, reference)
      else reference = emptyLayout
      await expect(page.getByRole('button', { name: '上一页', exact: true })).toBeDisabled()
      await expect(page.getByRole('button', { name: '下一页', exact: true })).toBeDisabled()
      for (const view of ['列表视图', '卡片视图']) {
        await page.getByRole('button', { name: view, exact: true }).click()
        const switched = await layout(page, '.m2-empty')
        expectResultStateToFillAvailableSpace(switched)
        expectSamePageFrame(switched, emptyLayout)
        expect(Math.abs(switched.results.top - emptyLayout.results.top)).toBeLessThanOrEqual(1)
      }
    })
  }
  expect(unexpected).toEqual([])
})

for (const directory of directories.slice(2)) {
  test(`${directory.title}加载、失败与重试为空时保留稳定的结果区域和分页`, async ({ page }) => {
    let releaseFirst!: () => void
    const firstResponse = new Promise<void>(resolve => { releaseFirst = resolve })
    let fail = true
    const target = directory.path === '/media' ? 'jobs' : 'model-routing'
    const unexpected = await mockEmptyDirectories(page, async (route, path) => {
      if (path !== `/operator/v1/tenants/${tenantID}/${target}`) return false
      await firstResponse
      if (fail) await json(route, { error: { code: 'unavailable', message: '目录读取暂不可用' } }, 503)
      else await json(route, { object: 'list', data: [] })
      return true
    })
    try {
      await openDirectory(page, directory)
      const loadingLayout = await layout(page, '.m2-loading')
      expectResultStateToFillAvailableSpace(loadingLayout)
      releaseFirst()
      const errorLayout = await layout(page, '.m2-error:not(.is-compact)')
      expectResultStateToFillAvailableSpace(errorLayout)
      expectSamePageFrame(errorLayout, loadingLayout)
      fail = false
      await page.getByRole('button', { name: '重新读取', exact: true }).click()
      await expect(page.getByRole('heading', { name: directory.empty, exact: true })).toBeVisible()
      const emptyLayout = await layout(page, '.m2-empty')
      expectResultStateToFillAvailableSpace(emptyLayout)
      expectSamePageFrame(emptyLayout, loadingLayout)
      expect(Math.abs(emptyLayout.results.top - loadingLayout.results.top)).toBeLessThanOrEqual(1)
      expect(unexpected).toEqual([])
    } finally {
      releaseFirst()
    }
  })
}
