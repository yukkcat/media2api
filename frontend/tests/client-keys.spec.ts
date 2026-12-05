import { expect, test, type Page, type Route } from '@playwright/test'

const token = 'browser-test-only-operator-token-000000000000'
const tenantID = 'ten_01ARZ3NDEKTSV4RRFFQ69G5FAV'
const keyID = 'ck_01ARZ3NDEKTSV4RRFFQ69G5FB0'
const modelID = 'pm_01ARZ3NDEKTSV4RRFFQ69G5FB1'
const exactInteger = '9007199254740993'
const secret = 'm2a_test_only_once_secret_DO_NOT_PERSIST'
const now = '2026-09-23T00:00:00Z'
const tenant = { id: tenantID, name: '接入验收', status: 'ACTIVE', created_at: now, updated_at: now }
const model = { id: modelID, tenant_id: tenantID, public_id: 'image-pro', status: 'ACTIVE', created_at: now, updated_at: now }
const metadata = { id: keyID, tenant_id: tenantID, key_prefix: 'm2a_test', status: 'ACTIVE', config_version: exactInteger, protocol_mode: 'ALL' as 'ALL' | 'SELECTED', allowed_protocols: [] as string[], allowed_models: ['image-pro'], created_at: now, updated_at: now }

async function json(route: Route, value: unknown, status = 200) {
  const wire = JSON.stringify(value).replace(/"(config_version)":"([0-9]+)"/g, '"$1":$2')
  await route.fulfill({ status, contentType: 'application/json', body: wire })
}
async function connect(page: Page) {
  await page.route('**/client-keys/*/secret', async route => {
    expect(route.request().headers().authorization).toBe(`Bearer ${token}`)
    return json(route, { client_key: secret })
  })
  await page.route('**/operator/v1/plugins?**', async route => {
    const url = new URL(route.request().url())
    expect(route.request().headers().authorization).toBe(`Bearer ${token}`)
    expect(url.searchParams.get('kind')).toBe('client')
    return json(route, { scope: 'operator_process', snapshot_id: 'key-protocols-v1', data: [
      ['OPENAI', 'openai-images', 'OpenAI Images'], ['GEMINI', 'gemini-images', 'Gemini Images'],
    ].map(([permission, id, name]) => ({
      manifest: { key: { kind: 'client', id, version: '1.0.0' }, name, api_version: 'v1', schema_version: 'v1', capabilities: ['image.generate'], lifecycle: 'published' },
      origin: 'builtin', routes: [], client_permission: permission,
    })) })
  })
  await page.goto('/client-keys')
  await expect(page.getByRole('form', { name: '登录', exact: true })).toBeVisible()
  await page.getByLabel('管理令牌', { exact: true }).fill(token)
  await page.getByRole('button', { name: '登录', exact: true }).click()
  if ((page.viewportSize()?.width ?? 1440) <= 800) await page.getByRole('button', { name: '打开导航', exact: true }).click()
  await expect(page.getByRole('button', { name: '退出登录', exact: true })).toBeVisible()
  if ((page.viewportSize()?.width ?? 1440) <= 800) await page.locator('#m2-sidebar').getByRole('button', { name: '关闭导航', exact: true }).click()
}

test('接入 Key 列表只显示前缀，编辑时才读取完整密钥', async ({ page }, testInfo) => {
  let createBody = '', reads = 0, secretReads = 0
  let created = false
  let release!: () => void
  const delayed = new Promise<void>(resolve => { release = resolve })
  page.on('request', request => { if (new URL(request.url()).pathname.endsWith('/secret')) secretReads++ })
  await page.route('**/operator/v1/**', async request => {
    expect(request.request().headers().authorization).toBe(`Bearer ${token}`)
    const url = new URL(request.request().url())
    if (url.pathname === '/operator/v1/tenants') return json(request, { object: 'list', data: [tenant] })
    if (url.pathname.endsWith('/public-models')) {
      reads++
      return json(request, url.searchParams.has('after') ? { object: 'list', data: [model] } : { object: 'list', data: [], next_after: 'models-next-page' })
    }
    if (url.pathname.endsWith('/secret')) return json(request, { client_key: secret })
    if (url.pathname.endsWith('/client-keys')) {
      if (request.request().method() === 'GET') return json(request, { object: 'list', data: created ? [metadata] : [] })
      createBody = request.request().postData()!; await delayed; created = true
      return json(request, { client_key: secret, metadata }, 201)
    }
    return json(request, {}, 500)
  })
  await page.addInitScript(() => {
    let copied = ''
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: {
        writeText: async (value: string) => { copied = value },
        readText: async () => copied,
      },
    })
  })
  await connect(page)
  await page.getByRole('button', { name: '创建 Key', exact: true }).first().click()
  const dialog = page.getByRole('dialog', { name: '创建接入 Key', exact: true })
  const footer = dialog.locator('.m2-modal-foot')
  await expect(footer.getByRole('button', { name: '创建 Key', exact: true })).toBeVisible()
  await dialog.getByRole('button', { name: '调用格式', exact: true }).click()
  await expect(dialog.getByRole('checkbox', { name: 'OpenAI Images', exact: true })).toBeChecked()
  await expect(dialog.getByRole('checkbox', { name: 'Gemini Images', exact: true })).toBeChecked()
  await dialog.getByRole('button', { name: '模型', exact: true }).click()
  await expect(dialog.getByRole('checkbox', { name: 'image-pro', exact: true })).toBeChecked()
  await dialog.getByRole('button', { name: '创建 Key', exact: true }).click()
  await expect(dialog).toHaveAttribute('aria-busy', 'true')
  await page.keyboard.press('Escape'); await expect(dialog).toBeVisible()
  await expect(dialog.getByRole('button', { name: '关闭', exact: true })).toBeDisabled()
  release()
  const result = page.getByRole('dialog', { name: '接入 Key 已创建', exact: true })
  await expect(result.getByText(secret, { exact: true })).toBeVisible()
  await expect(result).not.toHaveClass(/(?:^|\s)m2-sheet(?:\s|$)/)
  await expect(page.locator('.m2-sheet')).toHaveCount(0)
  await expect.poll(async () => {
    const bounds = await result.boundingBox()
    const viewport = page.viewportSize()!
    return bounds ? Math.max(Math.abs(bounds.x + bounds.width / 2 - viewport.width / 2), Math.abs(bounds.y + bounds.height / 2 - viewport.height / 2)) : Number.POSITIVE_INFINITY
  }).toBeLessThanOrEqual(1)
  await result.getByRole('button', { name: '复制 Key', exact: true }).click()
  await expect(result.getByRole('button', { name: '已复制', exact: true })).toBeVisible()
  expect(await page.evaluate(() => navigator.clipboard.readText())).toBe(secret)
  await expect(page.locator('.m2-toast-success')).toHaveCount(0)
  await page.screenshot({ path: testInfo.outputPath('created-key-modal.png'), animations: 'disabled' })
  expect(createBody).not.toContain('provider_budget_limit')
  expect(createBody).not.toContain('max_pending_jobs')
  expect(JSON.parse(createBody)).toMatchObject({ protocol_mode: 'ALL', allowed_protocols: [], status: 'ACTIVE', allowed_public_model_ids: [modelID], })
  expect(reads).toBe(2)
  const stored = await page.evaluate(() => ({ local: { ...localStorage }, session: { ...sessionStorage }, cookie: document.cookie }))
  expect(JSON.stringify(stored)).not.toContain(secret)
  const { ['media2api.operator-token']: localToken, ...otherLocal } = stored.local
  expect(localToken).toBe(token)
  expect(JSON.stringify([otherLocal, stored.session, stored.cookie])).not.toContain(token)
  await result.getByRole('button', { name: '完成', exact: true }).click()
  await expect(page.getByText(secret, { exact: true })).toHaveCount(0)
  expect(secretReads).toBe(0)
  const createdRow = page.getByRole('row').filter({ has: page.getByRole('button', { name: 'm2a_test', exact: true }) })
  await expect(createdRow).not.toContainText(secret)
  await expect(createdRow.getByRole('button', { name: '查看 Key 设置：m2a_test', exact: true })).toHaveCount(0)
  await expect(createdRow).not.toHaveClass(/is-new/)
  await expect(createdRow).toHaveCSS('animation-name', 'none')
  await createdRow.getByRole('button', { name: 'm2a_test', exact: true }).click()
  const secretDialog = page.getByRole('dialog', { name: '接入 Key 设置', exact: true })
  await expect(secretDialog).toContainText(secret)
  expect(secretReads).toBe(1)
  await secretDialog.getByRole('button', { name: '模型', exact: true }).click()
  await expect(secretDialog.getByRole('checkbox', { name: 'image-pro', exact: true })).toBeChecked()
  await secretDialog.getByRole('button', { name: '调用格式', exact: true }).click()
  await expect(secretDialog.getByRole('checkbox', { name: 'OpenAI Images', exact: true })).toBeChecked()
  await expect(secretDialog.getByRole('checkbox', { name: 'Gemini Images', exact: true })).toBeChecked()
  expect(secretReads).toBe(1)
  await expect(secretDialog.locator('.m2-modal-foot').getByRole('button', { name: '保存', exact: true })).toBeVisible()
  await secretDialog.locator('.m2-modal-foot').getByRole('button', { name: '取消', exact: true }).click()
  await expect(secretDialog).toBeHidden()
  await expect(page.getByText(secret, { exact: true })).toHaveCount(0)
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth + 1)).toBe(true)
})

test('未授权模型的 Key 正常列出，可编辑授权且没有重复并发配置', async ({ page }) => {
  let current = { ...metadata, allowed_models: [] as string[], }
  let policyBody: Record<string, unknown> | null = null
  await page.route('**/operator/v1/**', async route => {
    const path = new URL(route.request().url()).pathname
    if (path === '/operator/v1/tenants') return json(route, { object: 'list', data: [tenant] })
    if (path.endsWith('/client-keys')) return json(route, { object: 'list', data: [current] })
    if (path.endsWith('/public-models')) return json(route, { object: 'list', data: [model] })
    if (path.endsWith('/policy')) {
      policyBody = route.request().postDataJSON() as Record<string, unknown>
      current = { ...current, protocol_mode: 'SELECTED', allowed_protocols: ['OPENAI'], allowed_models: [model.public_id], config_version: '9007199254740994' }
      return json(route, current)
    }
    return json(route, {}, 500)
  })
  await connect(page)
  const row = page.getByRole('row').filter({ has: page.getByRole('button', { name: 'm2a_test', exact: true }) })
  await expect(row).not.toContainText('image-pro')
  await row.getByRole('button', { name: 'm2a_test', exact: true }).click()
  const dialog = page.getByRole('dialog', { name: '接入 Key 设置', exact: true })
  await expect(dialog.getByLabel(/并发|待处理任务/)).toHaveCount(0)
  await dialog.getByRole('button', { name: '模型', exact: true }).click()
  await expect(dialog.getByRole('checkbox', { name: 'image-pro', exact: true })).toBeChecked()
  await dialog.getByRole('button', { name: '调用格式', exact: true }).click()
  await dialog.getByRole('checkbox', { name: 'Gemini Images', exact: true }).uncheck()
  await dialog.getByRole('checkbox', { name: 'OpenAI Images', exact: true }).check()
  await dialog.getByRole('button', { name: '保存', exact: true }).click()
  await expect(page.getByRole('status')).toContainText('接入 Key 已更新')
  expect(policyBody).toMatchObject({ allowed_public_model_ids: [modelID], protocol_mode: 'SELECTED', allowed_protocols: ['OPENAI'] })
  await expect(dialog).toBeHidden()
})

test('Key 启停使用精确版本并在冲突后刷新服务端状态', async ({ page }) => {
  let current = { ...metadata }
  let listReads = 0
  const patches: string[] = []
  await page.route('**/operator/v1/**', async request => {
    const url = new URL(request.request().url())
    if (url.pathname === '/operator/v1/tenants') return json(request, { object: 'list', data: [tenant] })
    if (url.pathname.endsWith('/client-keys')) { listReads++; return json(request, { object: 'list', data: [current] }) }
    if (url.pathname.endsWith(`/client-keys/${keyID}/status`)) {
      const body = request.request().postData()!; patches.push(body)
      if (patches.length === 1) { current = { ...current, status: 'DISABLED', config_version: '9007199254740994' }; return json(request, { error: { code: 'configuration_conflict', message: 'Concurrent edit' } }, 409) }
      current = { ...current, status: 'ACTIVE', config_version: '9007199254740995' }
      return json(request, current)
    }
    return json(request, {}, 500)
  })
  await connect(page)
  const row = page.getByRole('row').filter({ has: page.getByRole('button', { name: 'm2a_test', exact: true }) })
  await row.getByRole('switch', { name: '接入 Key m2a_test 停用', exact: true }).click()
  await expect(page.getByRole('alert')).toContainText('配置已被其他操作修改')
  await expect(row.getByRole('switch', { name: '接入 Key m2a_test 启用', exact: true })).toBeVisible()
  expect(listReads).toBeGreaterThan(1)
  expect(patches[0]).toContain('"expected_version":9007199254740993')
  await row.getByRole('switch', { name: '接入 Key m2a_test 启用', exact: true }).click()
  await expect(row.getByRole('switch', { name: '接入 Key m2a_test 停用', exact: true })).toBeVisible()
  expect(patches[1]).toContain('"expected_version":9007199254740994')
  expect(JSON.parse(patches[1])).toMatchObject({ status: 'ACTIVE' })
})

for (const outcome of ['success', 'conflict', 'unknown'] as const) {
  test(`Key 调用格式编辑：${outcome}`, async ({ page }) => {
    let patches = 0
    let wire = ''
    let current = { ...metadata, protocol_mode: 'SELECTED', allowed_protocols: ['OPENAI'] }
    await page.route('**/operator/v1/**', async route => {
      const path = new URL(route.request().url()).pathname
      if (path === '/operator/v1/tenants') return json(route, { object: 'list', data: [tenant] })
      if (path.endsWith('/client-keys')) return json(route, { object: 'list', data: [current] })
      if (path.endsWith('/public-models')) return json(route, { object: 'list', data: [model] })
      if (path.endsWith('/policy')) {
        patches++; wire = route.request().postData()!
        if (outcome === 'conflict') return json(route, { error: { code: 'configuration_conflict', message: 'Concurrent edit' } }, 409)
        if (outcome === 'unknown') return json(route, { invalid: true })
        current = { ...current, allowed_protocols: ['GEMINI'], config_version: '9007199254740994' }
        return json(route, current)
      }
      return json(route, {}, 500)
    })
    await connect(page)
    await page.getByRole('button', { name: 'm2a_test', exact: true }).click()
    const dialog = page.getByRole('dialog', { name: '接入 Key 设置', exact: true })
    await dialog.getByRole('button', { name: '调用格式', exact: true }).click()
    await expect(dialog.getByRole('checkbox', { name: 'OpenAI Images', exact: true })).toBeChecked()
    await expect(dialog.getByRole('checkbox', { name: 'Gemini Images', exact: true })).not.toBeChecked()
    await dialog.getByRole('checkbox', { name: 'OpenAI Images', exact: true }).uncheck()
    await dialog.getByRole('checkbox', { name: 'Gemini Images', exact: true }).check()
    await dialog.getByRole('button', { name: '保存', exact: true }).click()
    if (outcome === 'success') {
      await expect(page.getByRole('status')).toContainText('接入 Key 已更新')
      await expect(dialog).toBeHidden()
    } else {
      await expect(dialog.getByRole('alert')).toBeVisible()
      await expect(dialog.getByRole('button', { name: '保存', exact: true })).toBeDisabled()
    }
    expect(patches).toBe(1)
    expect(wire).toContain('"expected_version":9007199254740993')
    expect(JSON.parse(wire)).toMatchObject({ protocol_mode: 'SELECTED', allowed_protocols: ['GEMINI'], allowed_public_model_ids: [modelID] })
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth + 1)).toBe(true)
  })
}

test('API Key 支持选择当前筛选结果并批量删除', async ({ page }) => {
  const secondID = 'ck_01ARZ3NDEKTSV4RRFFQ69G5FB3'
  let current = [metadata, { ...metadata, id: secondID, key_prefix: 'm2a_second' }]
  const deletes: { url: string; body: string }[] = []
  await page.route('**/operator/v1/**', async route => {
    const request = route.request()
    const url = new URL(request.url())
    if (url.pathname === '/operator/v1/tenants') return json(route, { object: 'list', data: [tenant] })
    if (url.pathname.endsWith('/client-keys') && request.method() === 'GET') return json(route, { object: 'list', data: current })
    if (request.method() === 'DELETE') {
      deletes.push({ url: request.url(), body: request.postData() ?? '' })
      const id = url.pathname.split('/').at(-1)
      current = current.filter(item => item.id !== id)
      return route.fulfill({ status: 204 })
    }
    return json(route, {}, 500)
  })
  await connect(page)
  await page.getByRole('checkbox', { name: '全选当前筛选结果', exact: true }).check()
  const actions = page.getByRole('region', { name: '批量操作', exact: true })
  await expect(actions).toContainText('已选择 2 项')
  await actions.getByRole('button', { name: '批量删除', exact: true }).click()
  const dialog = page.getByRole('dialog', { name: '删除 2 个接入 Key', exact: true })
  await dialog.getByRole('button', { name: '确认删除', exact: true }).click()
  await expect(page.getByRole('status')).toContainText('已删除 2 个接入 Key')
  await expect(page.getByRole('button', { name: 'm2a_test', exact: true })).toHaveCount(0)
  await expect(page.getByRole('button', { name: 'm2a_second', exact: true })).toHaveCount(0)
  expect(deletes).toHaveLength(2)
  expect(deletes.every(item => item.body.includes(`"expected_version":${exactInteger}`))).toBe(true)
})

test('API Key 的单条删除在更多操作菜单中', async ({ page }) => {
  let current: typeof metadata | null = { ...metadata }
  let deletedBody = ''
  await page.route('**/operator/v1/**', async route => {
    const request = route.request()
    const url = new URL(request.url())
    if (url.pathname === '/operator/v1/tenants') return json(route, { object: 'list', data: [tenant] })
    if (url.pathname.endsWith('/client-keys') && request.method() === 'GET') return json(route, { object: 'list', data: current ? [current] : [] })
    if (request.method() === 'DELETE') {
      deletedBody = request.postData() ?? ''
      current = null
      return route.fulfill({ status: 204 })
    }
    return json(route, {}, 500)
  })
  await connect(page)
  await page.getByRole('button', { name: '更多操作：m2a_test', exact: true }).click()
  await page.getByRole('menuitem', { name: '删除 Key', exact: true }).click()
  const dialog = page.getByRole('dialog', { name: '删除接入 Key', exact: true })
  await expect(dialog).toContainText('已受理任务和历史日志会保留')
  await dialog.getByRole('button', { name: '确认删除', exact: true }).click()
  await expect(page.getByRole('status')).toContainText('接入 Key 已删除')
  await expect(page.getByRole('button', { name: 'm2a_test', exact: true })).toHaveCount(0)
  expect(deletedBody).toContain(`"expected_version":${exactInteger}`)
})
