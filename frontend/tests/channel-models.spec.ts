import { expect, test, type Page, type Route } from '@playwright/test'
import { statisticsBuckets } from './channel-statistics-fixture'
import { currentUpdateStatus } from './fixtures/system-update'

const token = 'browser-test-only-operator-token-000000000000'
const tenantID = 'ten_01ARZ3NDEKTSV4RRFFQ69G5FAV'
const channelID = 'chn_01ARZ3NDEKTSV4RRFFQ69G5FAX'
const credentialID = 'cred_01ARZ3NDEKTSV4RRFFQ69G5FB0'
const now = '2026-09-25T00:00:00Z'
const channel = { id: channelID, tenant_id: tenantID, name: '图片主渠道', protocol: 'OPENAI', adapter_revision: 'openai-images-v1', status: 'ACTIVE', config_version: 1, base_url: 'https://upstream.example/v1', priority: 0, weight: 1, max_remote_operations: 20, created_at: now, updated_at: now }
const credential = { id: credentialID, tenant_id: tenantID, channel_id: channelID, name: '上游主账号', status: 'ACTIVE', config_version: 1, secret_configured: true, key_version: 'v1', max_remote_operations: 20, created_at: now, updated_at: now }
const plugin = { manifest: { key: { kind: 'provider', id: 'openai', version: 'images/v1' }, api_version: 'v1', schema_version: 'v1', name: 'OpenAI 图片', capabilities: ['image.generate'], lifecycle: 'published' }, origin: 'builtin', routes: [], provider_binding: { protocol: 'OPENAI', adapter_revision: channel.adapter_revision } }
async function json(route: Route, value: unknown, status = 200) { await route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(value) }) }
function mapping(name: string, index: number, upstream = name) {
  const modelID = `pm_01ARZ3NDEKTSV4RRFFQ69G5FB${index}`
  const revisionID = `mr_01ARZ3NDEKTSV4RRFFQ69G5FC${index}`
  return {
    model: { id: modelID, tenant_id: tenantID, public_id: name, active_revision_id: revisionID, status: 'ACTIVE', max_remote_operations: 0, created_at: now, updated_at: now },
    revision: { id: revisionID, tenant_id: tenantID, public_model_id: modelID, revision: 1, status: 'PUBLISHED', scheduling_domain_id: 'm2a:{img:000}', capabilities: { media_kind: 'image', operations: ['generate', 'edit'], max_outputs: 2147483647, max_inputs: 2147483647, max_width: 0, max_height: 0, supports_mask: true }, customer_unit: 'credit', customer_per_output: 0, provider_unit: 'usd_micros', provider_per_output: 1, billing_profile: 'DELIVERED_OUTPUTS', partial_output_policy: 'REQUIRE_ALL', price_version: 'channel-import-v1', created_at: now },
    route: { tenant_id: tenantID, model_revision_id: revisionID, channel_id: channelID, upstream_model_id: upstream, adapter_revision: channel.adapter_revision, status: 'ACTIVE', priority: 0, weight: 1, max_tenant_remote_operations: 32, max_client_key_remote_operations: 16, max_model_remote_operations: 16, created_at: now },
  }
}
type MockOptions = {
  saveError?: number
  unknown?: boolean
  discoveryFailure?: boolean
  discoveryFailureAfterFirst?: boolean
  discoveryError?: { code: string; status: number; message: string }
  delayDiscoveries?: number[]
  emptyDiscovery?: boolean
  alias?: boolean
  truncated?: boolean
  noCredentials?: boolean
  paginated?: boolean
  refreshFailure?: boolean
  savedPageFailure?: boolean
  mappingRefreshMismatch?: boolean
  externalChangeAfterModels?: boolean
}
async function mock(page: Page, options: MockOptions = {}) {
  let currentChannel = { ...channel }
  const mappings = options.alias ? [mapping('image-pro', 0, 'gpt-image-1')] : options.paginated ? [mapping('existing-a', 0), mapping('existing-b', 1)] : []
  const writes: { add: string[]; mappings?: { public_id: string; upstream_model_id: string; expected_revision_id?: string }[]; remove_revision_ids: string[]; expected_version: number }[] = []
  const configWrites: { expected_version: number; name: string; base_url: string; max_remote_operations: number }[] = []
  const writeOrder: string[] = []
  const unexpected: string[] = []
  let discoveries = 0
  const pendingDiscoveries: (() => Promise<void>)[] = []
  function respondDiscovery(route: Route, attempt: number) {
    if (options.discoveryFailure || options.discoveryError || options.discoveryFailureAfterFirst && attempt > 1) {
      const error = options.discoveryError ?? { code: 'model_discovery_failed', status: 502, message: '无法读取上游模型目录，请检查渠道地址和 Key，或直接填写模型 ID。' }
      return json(route, { error: { code: error.code, message: error.message } }, error.status)
    }
    return json(route, { object: 'list', protocol: 'OPENAI', credential_id: credentialID, fetched_at: now, truncated: !!options.truncated, data: options.emptyDiscovery ? [] : [{ id: 'gpt-image-1', display_name: 'GPT Image' }, { id: 'gemini-image' }, { id: 'another-model' }] })
  }
  await page.route('**/operator/v1/**', async route => {
    const request = route.request()
    const path = new URL(request.url()).pathname
    const method = request.method()
    expect(request.headers().authorization).toBe(`Bearer ${token}`)
    if (method === 'GET' && path === '/operator/v1/system/update-status') return json(route, currentUpdateStatus)
    if (path === '/operator/v1/tenants') return json(route, { object: 'list', data: [{ id: tenantID, name: '本地模拟验收', status: 'ACTIVE', created_at: now, updated_at: now }] })
    if (path === '/operator/v1/plugins') return json(route, { data: [plugin], snapshot_id: 'local', scope: 'operator_process' })
    if (method === 'GET' && path.endsWith('/channels')) return json(route, { object: 'list', data: [{ ...currentChannel, model_count: mappings.length }] })
    if (method === 'GET' && path.endsWith('/channels/runtime')) return json(route, { data: [{ channel_id: channelID, in_flight: 0, limit: 20, available: 20, captured_at: now }] })
    if (method === 'GET' && path.endsWith('/channels/statistics')) return json(route, { from: '2026-09-24T00:00:00Z', to: now, data: [{ channel_id: channelID, succeeded: 0, failed: 0, buckets: statisticsBuckets('2026-09-24T00:00:00Z') }] })
    if (method === 'GET' && path.endsWith('/credentials')) return options.noCredentials ? json(route, { error: { code: 'not_found', message: 'No Key' } }, 404) : json(route, credential)
    if (path.endsWith('/model-discoveries')) {
      const attempt = ++discoveries
      expect(method).toBe('POST')
      expect(request.postDataJSON()).toEqual({ credential_id: credentialID })
      if (options.delayDiscoveries?.includes(attempt)) {
        pendingDiscoveries.push(() => respondDiscovery(route, attempt))
        return
      }
      return respondDiscovery(route, attempt)
    }
    if (method === 'GET' && path.endsWith(`/channels/${channelID}/models`)) {
      if (options.refreshFailure && writes.length) return json(route, { error: { code: 'unavailable', message: '读取失败' } }, 503)
      const after = new URL(request.url()).searchParams.get('after')
      if (options.savedPageFailure && writes.length && after) return json(route, { error: { code: 'unavailable', message: '后续页读取失败' } }, 503)
      return json(route, { object: 'list', data: options.paginated ? after ? mappings.slice(1) : mappings.slice(0, 1) : mappings, ...(options.paginated && !after && mappings.length > 1 ? { next_after: mappings[0].model.id } : {}) })
    }
    if (method === 'PATCH' && path.endsWith(`/channels/${channelID}`)) {
      const body = request.postDataJSON() as typeof configWrites[number]
      configWrites.push(body)
      writeOrder.push('connection')
      if (body.expected_version !== currentChannel.config_version) return json(route, { error: { code: 'version_conflict', message: '渠道配置已变化，请重新读取核对。' } }, 409)
      currentChannel = { ...currentChannel, name: body.name, base_url: body.base_url, max_remote_operations: body.max_remote_operations, config_version: currentChannel.config_version + 1 }
      return json(route, currentChannel)
    }
    if (method === 'POST' && path.endsWith('/model-selections')) {
      const body = request.postDataJSON() as typeof writes[number]
      writes.push(body)
      writeOrder.push('models')
      if (options.saveError) return json(route, { error: { code: 'selection_conflict', message: '渠道配置已变化，请刷新核对后重新选择。' } }, options.saveError)
      for (const name of body.add) {
        const row = mappings.find(row => row.model.public_id === name)
        if (row) row.route.status = 'ACTIVE'; else mappings.push(mapping(name, mappings.length + 1))
      }
      for (const entry of body.mappings ?? []) {
        if (options.mappingRefreshMismatch) continue
        const row = mappings.find(row => row.model.public_id === entry.public_id)
        if (row) {
          expect(entry.expected_revision_id).toBe(row.revision.id)
          row.route.upstream_model_id = entry.upstream_model_id
          row.route.status = 'ACTIVE'
          const nextRevision = `mr_01ARZ3NDEKTSV4RRFFQ69G5FD${writes.length}`
          row.model.active_revision_id = nextRevision; row.revision.id = nextRevision; row.route.model_revision_id = nextRevision
        } else mappings.push(mapping(entry.public_id, mappings.length + 1, entry.upstream_model_id))
      }
      for (const id of body.remove_revision_ids) { const row = mappings.find(row => row.revision.id === id); if (row) mappings.splice(mappings.indexOf(row), 1) }
      currentChannel = { ...currentChannel, config_version: currentChannel.config_version + 1 }
      const confirmed = currentChannel
      if (options.externalChangeAfterModels) currentChannel = { ...currentChannel, config_version: currentChannel.config_version + 1, max_remote_operations: 25 }
      return json(route, options.unknown ? {} : confirmed)
    }
    unexpected.push(`${method} ${path}`)
    return json(route, { error: { code: 'unexpected', message: `${method} ${path}` } }, 500)
  })
  await page.goto(`/channels?channel=${channelID}&tab=models`)
  await page.getByLabel('管理令牌', { exact: true }).fill(token)
  await page.getByRole('button', { name: '登录', exact: true }).click()
  await expect(page.getByRole('region', { name: '渠道模型配置', exact: true })).toBeVisible()
  return { writes, configWrites, writeOrder, currentChannel: () => currentChannel, unexpected, discoveries: () => discoveries, mappings, releaseDiscoveries: async () => {
    for (const release of pendingDiscoveries.splice(0)) await release()
  } }
}
const editor = (page: Page) => page.getByRole('dialog', { name: '图片主渠道', exact: true })
async function addRow(page: Page, index: number, publicName: string, upstream: string) {
  const drawer = editor(page)
  await drawer.getByRole('button', { name: '添加一行', exact: true }).click()
  await drawer.getByLabel(`对外名称 ${index}`, { exact: true }).fill(publicName)
  await drawer.getByLabel(`上游模型 ${index}`, { exact: true }).fill(upstream)
}
async function save(page: Page) {
  await editor(page).getByRole('button', { name: '保存设置', exact: true }).click()
  await expect(editor(page)).toBeHidden()
  await expect(page).toHaveURL(/\/channels$/)
}
async function reopen(page: Page) {
  await page.getByRole('button', { name: channel.name, exact: true }).click()
  await editor(page).getByRole('button', { name: '渠道模型', exact: true }).click()
  await expect(page.getByRole('region', { name: '渠道模型配置', exact: true })).toBeVisible()
}

test('添加多行名称指向同一个上游，保存和刷新不自动添加原名', async ({ page }, info) => {
  const state = await mock(page)
  await addRow(page, 1, 'gpt-6-1', 'gpt-6')
  await addRow(page, 2, 'gpt-6-2', 'gpt-6')
  await page.screenshot({ path: info.outputPath('many-to-one.png'), fullPage: true })
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth + 1)).toBe(true)
  await save(page)
  expect(state.writes[0]).toMatchObject({ add: [], mappings: [
    { public_id: 'gpt-6-1', upstream_model_id: 'gpt-6' }, { public_id: 'gpt-6-2', upstream_model_id: 'gpt-6' },
  ], remove_revision_ids: [] })
  await reopen(page)
  await editor(page).getByRole('button', { name: '刷新渠道模型', exact: true }).click()
  await expect(editor(page).getByLabel('对外名称 2', { exact: true })).toHaveValue('gpt-6-2')
  expect(state.mappings.map(row => row.model.public_id)).toEqual(['gpt-6-1', 'gpt-6-2'])
  await expect(editor(page).getByRole('list', { name: '已配置映射' }).getByRole('listitem')).toHaveCount(2)
  await expect(editor(page).getByLabel('对外名称 1', { exact: true })).toHaveValue('gpt-6-1')
  await expect(editor(page).getByLabel('上游模型 1', { exact: true })).toHaveValue('gpt-6')
  await expect(editor(page).getByLabel('上游模型 2', { exact: true })).toHaveValue('gpt-6')
  expect(state.unexpected).toEqual([])
})

test('HTTP 环境缺少 randomUUID 时仍可手动添加、导入和拉取模型并保存', async ({ page }) => {
  await page.addInitScript(() => {
    Object.defineProperty(globalThis.crypto, 'randomUUID', { value: undefined, configurable: true })
  })
  const errors: string[] = []
  page.on('pageerror', error => errors.push(error.message))
  const state = await mock(page)
  expect(await page.evaluate(() => typeof crypto.randomUUID)).toBe('undefined')
  expect(await page.evaluate(() => typeof crypto.getRandomValues)).toBe('function')
  await addRow(page, 1, 'manual-image', 'vendor-image')
  const drawer = editor(page)
  await drawer.getByRole('button', { name: 'JSON', exact: true }).click()
  await drawer.getByLabel('模型映射 JSON').fill('{"manual-image":"vendor-image","imported-image":"vendor-image"}')
  await drawer.getByRole('button', { name: '表格', exact: true }).click()
  await expect(drawer.getByLabel('对外名称 2', { exact: true })).toHaveValue('imported-image')
  await drawer.getByRole('button', { name: '拉取模型', exact: true }).click()
  const discovery = page.getByRole('dialog', { name: '拉取上游模型' })
  await discovery.getByRole('checkbox', { name: 'gpt-image-1', exact: true }).check()
  await discovery.getByRole('button', { name: '加入待保存', exact: true }).click()
  await expect(drawer.getByLabel('对外名称 3', { exact: true })).toHaveValue('gpt-image-1')
  await save(page)
  expect(state.mappings.map(row => row.model.public_id)).toEqual(['manual-image', 'imported-image', 'gpt-image-1'])
  expect(state.unexpected).toEqual([])
  expect(errors).toEqual([])
})

test('JSON 和表格双向切换，允许多个名称共用上游', async ({ page }) => {
  const state = await mock(page)
  const drawer = editor(page)
  await drawer.getByRole('button', { name: 'JSON', exact: true }).click()
  await drawer.getByLabel('模型映射 JSON').fill('{"gpt-6-1":"gpt-6","gpt-6-2":"gpt-6"}')
  await drawer.getByRole('button', { name: '表格', exact: true }).click()
  await expect(drawer.getByLabel('上游模型 2', { exact: true })).toHaveValue('gpt-6')
  await drawer.getByRole('button', { name: 'JSON', exact: true }).click()
  expect(JSON.parse(await drawer.getByLabel('模型映射 JSON').inputValue())).toEqual({ 'gpt-6-1': 'gpt-6', 'gpt-6-2': 'gpt-6' })
  await save(page)
  expect(state.mappings).toHaveLength(2)
})

test('重复公开名称和无效 JSON 不会发送写入', async ({ page }) => {
  const state = await mock(page)
  const drawer = editor(page)
  await drawer.getByRole('button', { name: 'JSON', exact: true }).click()
  for (const value of ['{"same":"one","same":"two"}', '{bad']) {
    await drawer.getByLabel('模型映射 JSON').fill(value)
    await drawer.getByRole('button', { name: '保存设置', exact: true }).click()
    await expect(drawer.getByRole('alert')).toBeVisible()
  }
  expect(state.writes).toHaveLength(0)
})

test('改名删除旧关联，清空映射后不留下停用项', async ({ page }) => {
  const state = await mock(page, { alias: true })
  const drawer = editor(page), oldRevision = state.mappings[0].revision.id
  await drawer.getByLabel('对外名称 1', { exact: true }).fill('gpt-6-1')
  await drawer.getByLabel('上游模型 1', { exact: true }).fill('gpt-6')
  await save(page)
  expect(state.writes[0].remove_revision_ids).toEqual([oldRevision])
  expect(state.mappings.map(row => row.model.public_id)).toEqual(['gpt-6-1'])
  const revision = state.mappings[0].revision.id
  await reopen(page)
  await drawer.getByRole('button', { name: '移除映射 1', exact: true }).click()
  await save(page)
  expect(state.writes[1].remove_revision_ids).toEqual([revision])
  expect(state.mappings).toHaveLength(0)
  await reopen(page)
  await expect(drawer.getByRole('list', { name: '已配置映射' })).toHaveCount(0)
  await expect(drawer.getByText('还没有映射，可以拉取上游模型或添加一行。')).toBeVisible()
})

test('修改上游使用当前版本，保存后第二次修改使用新版本', async ({ page }) => {
  const state = await mock(page, { alias: true })
  const drawer = editor(page), original = state.mappings[0].revision.id
  await drawer.getByLabel('上游模型 1', { exact: true }).fill('gpt-image-2')
  await save(page)
  expect(state.writes[0].mappings?.[0].expected_revision_id).toBe(original)
  const next = state.mappings[0].revision.id
  expect(next).not.toBe(original)
  await reopen(page)
  await drawer.getByLabel('上游模型 1', { exact: true }).fill('gpt-image-3')
  await save(page)
  expect(state.writes[1].mappings?.[0].expected_revision_id).toBe(next)
})

test('一次保存模型与基本设置，后续配置只使用本次模型回执的新版本', async ({ page }) => {
  const state = await mock(page)
  const drawer = editor(page)
  await addRow(page, 1, 'studio-image', 'vendor-image')
  await drawer.getByRole('button', { name: '基本设置', exact: true }).click()
  await drawer.getByRole('textbox', { name: '上游地址', exact: true }).fill('https://new-upstream.example/v1')
  await save(page)
  expect(state.writeOrder).toEqual(['models', 'connection'])
  expect(state.writes[0].expected_version).toBe(1)
  expect(state.configWrites[0]).toMatchObject({ expected_version: 2, base_url: 'https://new-upstream.example/v1' })
  expect(state.currentChannel().config_version).toBe(3)
  expect(state.mappings).toHaveLength(1)
  expect(state.unexpected).toEqual([])
})

test('模型保存后读取到外部新版本，基本设置仍使用自身回执并保留冲突草稿', async ({ page }) => {
  const state = await mock(page, { externalChangeAfterModels: true })
  const drawer = editor(page)
  await addRow(page, 1, 'studio-image', 'vendor-image')
  await drawer.getByRole('button', { name: '基本设置', exact: true }).click()
  await drawer.getByRole('textbox', { name: '上游地址', exact: true }).fill('https://my-draft.example/v1')
  await drawer.getByRole('button', { name: '保存设置', exact: true }).click()
  await expect(drawer.getByRole('alert')).toContainText('渠道配置已变化，请重新读取核对。')
  await expect(drawer.getByRole('textbox', { name: '上游地址', exact: true })).toHaveValue('https://my-draft.example/v1')
  await expect(drawer.getByRole('button', { name: '保存设置', exact: true })).toBeDisabled()
  expect(state.writeOrder).toEqual(['models', 'connection'])
  expect(state.configWrites[0].expected_version).toBe(2)
  expect(state.currentChannel()).toMatchObject({ config_version: 3, max_remote_operations: 25, base_url: channel.base_url })
  expect(state.mappings).toHaveLength(1)
  expect(state.unexpected).toEqual([])
})

test('拉取目录搜索批量加入，只在保存时写入', async ({ page }, info) => {
  const state = await mock(page)
  const drawer = editor(page)
  const actionHeight = await drawer.evaluate(element => getComputedStyle(element).getPropertyValue('--m2-control-small').trim())
  await expect(drawer.getByRole('button', { name: '拉取模型', exact: true })).toHaveCSS('height', actionHeight)
  await expect(drawer.getByRole('button', { name: '刷新渠道模型', exact: true })).toHaveCSS('height', actionHeight)
  await expect(drawer.getByRole('group', { name: '映射编辑方式' })).toHaveCSS('height', actionHeight)
  await drawer.getByRole('button', { name: '拉取模型', exact: true }).click()
  const discovery = page.getByRole('dialog', { name: '拉取上游模型' })
  await expect(discovery.getByRole('checkbox', { name: 'gpt-image-1', exact: true })).toBeVisible()
  await expect(discovery.getByRole('button', { name: '加入待保存', exact: true })).toHaveCSS('height', actionHeight)
  const overlay = page.locator('.m2-dialog-overlay.m2-dialog-above-sheet')
  const overlayZ = await overlay.evaluate(element => Number(getComputedStyle(element).zIndex))
  expect(overlayZ).toBeGreaterThan(await page.locator('.m2-sheet').evaluate(element => Number(getComputedStyle(element).zIndex)))
  expect(await discovery.evaluate(element => Number(getComputedStyle(element).zIndex))).toBeGreaterThan(overlayZ)
  await discovery.getByRole('textbox', { name: '搜索拉取的模型' }).fill('image')
  await discovery.getByRole('button', { name: '全选当前结果', exact: true }).click()
  await page.screenshot({ path: info.outputPath('discovery.png'), fullPage: true, animations: 'disabled' })
  await discovery.getByRole('button', { name: '加入待保存', exact: true }).click()
  await expect(page.getByRole('dialog')).toHaveCount(1)
  expect(state.writes).toHaveLength(0)
  await save(page)
  expect(state.writes[0].mappings?.map(row => row.public_id).sort()).toEqual(['gemini-image', 'gpt-image-1'])
  expect(state.unexpected).toEqual([])
})

test('上游已经有别名时拉取目录不会再加入原名', async ({ page }) => {
  const state = await mock(page, { alias: true })
  await editor(page).getByRole('button', { name: '拉取模型', exact: true }).click()
  const discovery = page.getByRole('dialog', { name: '拉取上游模型' })
  const existing = discovery.getByRole('checkbox', { name: 'gpt-image-1', exact: true })
  await expect(existing).toBeChecked()
  await expect(existing).toBeDisabled()
  await discovery.getByRole('button', { name: '加入待保存', exact: true }).click()
  await expect(editor(page).getByRole('button', { name: '保存设置', exact: true })).toBeDisabled()
  expect(state.mappings.map(row => row.model.public_id)).toEqual(['image-pro'])
})

test('拉取失败提供中文恢复入口，仍可直接添加映射', async ({ page }) => {
  const state = await mock(page, { discoveryFailure: true })
  const drawer = editor(page)
  await drawer.getByRole('button', { name: '拉取模型', exact: true }).click()
  const discovery = page.getByRole('dialog', { name: '拉取上游模型' })
  await expect(discovery).toContainText('无法拉取上游模型目录')
  await expect(discovery).not.toContainText('Unable to read')
  await discovery.getByRole('button', { name: '取消', exact: true }).click()
  await addRow(page, 1, 'studio-image', 'vendor-image')
  await save(page)
  expect(state.writes).toHaveLength(1)
})

test('上游认证失败展示后端诊断原因，而不是通用连接错误', async ({ page }) => {
  await mock(page, {
    discoveryError: {
      code: 'model_discovery_failed',
      status: 502,
      message: '上游拒绝认证（HTTP 401），请检查渠道 Key。',
    },
  })
  const drawer = editor(page)
  await drawer.getByRole('button', { name: '拉取模型', exact: true }).click()
  const discovery = page.getByRole('dialog', { name: '拉取上游模型' })
  await expect(discovery).toContainText('上游拒绝认证（HTTP 401），请检查渠道 Key。')
  await expect(discovery).not.toContainText('无法连接上游')
  await expect(discovery).toContainText('检查地址和 Key')
})

test('空目录和截断目录可识别，不影响手动映射', async ({ page }) => {
  await mock(page, { emptyDiscovery: true, truncated: true })
  await editor(page).getByRole('button', { name: '拉取模型', exact: true }).click()
  const discovery = page.getByRole('dialog', { name: '拉取上游模型' })
  await expect(discovery).toContainText('上游没有返回模型')
  await expect(discovery).toContainText('目录未全部返回')
  await discovery.getByRole('button', { name: '取消', exact: true }).click()
  await addRow(page, 1, 'studio-image', 'vendor-image')
  await save(page)
})

test('取消拉取后迟到响应不能覆盖草稿', async ({ page }) => {
  const state = await mock(page, { delayDiscoveries: [1] })
  const drawer = editor(page)
  await drawer.getByRole('button', { name: '拉取模型', exact: true }).click()
  const discovery = page.getByRole('dialog', { name: '拉取上游模型' })
  await expect(discovery).toContainText('正在拉取上游模型')
  await discovery.getByRole('button', { name: '取消', exact: true }).click()
  await addRow(page, 1, 'kept', 'target')
  await state.releaseDiscoveries()
  await expect(discovery).toHaveCount(0)
  await expect(drawer.getByLabel('对外名称 1', { exact: true })).toHaveValue('kept')
})

test('没有上游 Key 也可以配置映射', async ({ page }) => {
  const state = await mock(page, { noCredentials: true })
  await expect(editor(page).getByRole('button', { name: '配置上游 Key', exact: true })).toBeVisible()
  await addRow(page, 1, 'manual', 'upstream')
  await save(page)
  expect(state.unexpected).toEqual([])
})

test('切换页签保留编辑，取消并确认放弃后恢复现有映射', async ({ page }) => {
  await mock(page, { alias: true })
  const drawer = editor(page)
  await drawer.getByLabel('对外名称 1', { exact: true }).fill('draft-alias')
  await drawer.getByRole('button', { name: '基本设置', exact: true }).click()
  await drawer.getByRole('button', { name: '渠道模型', exact: true }).click()
  await expect(drawer.getByLabel('对外名称 1', { exact: true })).toHaveValue('draft-alias')
  await drawer.getByRole('button', { name: '取消', exact: true }).click()
  await page.getByRole('alertdialog', { name: '放弃未保存的内容？', exact: true }).getByRole('button', { name: '放弃更改', exact: true }).click()
  await expect(drawer).toBeHidden()
  await reopen(page)
  await expect(drawer.getByLabel('对外名称 1', { exact: true })).toHaveValue('image-pro')
  await expect(drawer.getByRole('button', { name: '保存设置', exact: true })).toBeDisabled()
})

for (const options of [{ saveError: 409 }, { unknown: true }, { refreshFailure: true }, { mappingRefreshMismatch: true }]) {
  test(`保存冲突或核对失败保留草稿并防止重复写入 ${JSON.stringify(options)}`, async ({ page }) => {
    const state = await mock(page, options)
    await addRow(page, 1, 'draft-name', 'target')
    const drawer = editor(page)
    await drawer.getByRole('button', { name: '保存设置', exact: true }).click()
    await expect(drawer.getByRole('button', { name: '重新读取并核对', exact: true })).toBeVisible()
    await expect(drawer.getByRole('button', { name: '保存设置', exact: true })).toBeDisabled()
    await expect(drawer.getByLabel('对外名称 1', { exact: true })).toHaveValue('draft-name')
    expect(state.writes).toHaveLength(1)
  })
}

test('分页完整加载后才能编辑，不会误删未加载关联', async ({ page }) => {
  const state = await mock(page, { paginated: true })
  const drawer = editor(page)
  await expect(drawer.getByRole('button', { name: '添加一行', exact: true })).toBeDisabled()
  await drawer.getByRole('button', { name: '加载其余映射后编辑', exact: true }).click()
  await expect(drawer.getByLabel('对外名称 2', { exact: true })).toHaveValue('existing-b')
  await addRow(page, 3, 'new-alias', 'existing-a')
  await save(page)
  expect(state.mappings).toHaveLength(3)
  expect(state.writes[0].remove_revision_ids).toEqual([])
})

test('保存后后续页读取失败保留草稿并防止重复保存', async ({ page }) => {
  const state = await mock(page, { paginated: true, savedPageFailure: true })
  const drawer = editor(page)
  await drawer.getByRole('button', { name: '加载其余映射后编辑', exact: true }).click()
  await addRow(page, 3, 'new-alias', 'existing-a')
  await drawer.getByRole('button', { name: '保存设置', exact: true }).click()
  await expect(drawer).toContainText('模型已保存，但列表刷新失败。请重新读取核对。')
  await expect(drawer.getByLabel('对外名称 3', { exact: true })).toHaveValue('new-alias')
  await expect(drawer.getByRole('button', { name: '保存设置', exact: true })).toBeDisabled()
  expect(state.writes).toHaveLength(1)
})
