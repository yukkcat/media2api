import { expect, test, type Page, type Route } from '@playwright/test'
import { chooseOption } from './select-helpers'
import { statisticsBuckets } from './channel-statistics-fixture'
import { currentUpdateStatus } from './fixtures/system-update'

const tenantID = 'ten_01ARZ3NDEKTSV4RRFFQ69G5FAV'
const channelID = 'chn_01ARZ3NDEKTSV4RRFFQ69G5FAX'
const modelID = 'pm_01ARZ3NDEKTSV4RRFFQ69G5FB0'
const originalRevision = 'mr_01ARZ3NDEKTSV4RRFFQ69G5FC0'
const nextRevision = 'mr_01ARZ3NDEKTSV4RRFFQ69G5FC1'
const now = '2026-09-29T00:00:00Z'
const originalAdapter = 'plugin/studio-images/v1'
const nextAdapter = 'plugin/studio-images/v2'

function plugin(version: string) {
  return { manifest: { key: { kind: 'provider', id: 'studio-images', version }, api_version: 'v1', schema_version: 'v1', name: `Studio Images ${version}`, capabilities: ['image.generate'], lifecycle: 'published' }, origin: 'trusted', routes: [], provider_binding: { protocol: 'OPENAI', adapter_revision: `plugin/studio-images/${version}` } }
}

async function json(route: Route, value: unknown, status = 200) {
  await route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(value) })
}

async function fixture(page: Page, mode: 'executor' | 'package' | 'seeded' = 'executor') {
  let current = { ...(mode === 'package' ? { plugin_id: 'studio-images', plugin_version: '2.0.0' } : {}), id: channelID, tenant_id: tenantID, name: '图片生产渠道', protocol: 'OPENAI', adapter_revision: originalAdapter, status: 'ACTIVE', config_version: 1, base_url: 'https://upstream.example/v1', model_count: 1, max_remote_operations: 20, created_at: now, updated_at: now }
  let revisionID = originalRevision
  let routeStatus = 'ACTIVE'
  const removals: string[][] = []
  const reads: string[] = []
  const patches: Record<string, unknown>[] = []
  const packaged = (version: string) => ({ ...plugin('v1'), package_id: 'studio-images', execution_key: { ...plugin('v1').manifest.key, ...(mode === 'seeded' ? { version: '2.0.0' } : {}) }, manifest: { ...plugin('v1').manifest, name: 'Studio Images', key: { ...plugin('v1').manifest.key, version } } })
  await page.route('**/operator/v1/**', async route => {
    const request = route.request()
    const path = new URL(request.url()).pathname
    if (request.method() === 'GET' && path === '/operator/v1/system/update-status') return json(route, currentUpdateStatus)
    if (path === '/operator/v1/tenants') return json(route, { object: 'list', data: [{ id: tenantID, name: '模拟验收', status: 'ACTIVE', created_at: now, updated_at: now }] })
    if (path === '/operator/v1/plugins') return json(route, { data: mode === 'seeded' ? [packaged('2.0.0'), packaged('2.1.0')] : mode === 'package' ? [plugin('v1'), packaged('2.0.0'), packaged('2.1.0')] : [plugin('v1'), plugin('v2')], snapshot_id: 'local', scope: 'operator_process' })
    if (request.method() === 'GET' && path.endsWith('/channels')) return json(route, { object: 'list', data: [current] })
    if (request.method() === 'GET' && path.endsWith('/channels/runtime')) return json(route, { data: [{ channel_id: channelID, in_flight: 0, limit: 32, available: 32, captured_at: now }] })
    if (request.method() === 'GET' && path.endsWith('/channels/statistics')) return json(route, { from: '2026-09-28T00:00:00Z', to: now, data: [{ channel_id: channelID, succeeded: 0, failed: 0, buckets: statisticsBuckets('2026-09-28T00:00:00Z') }] })
    if (request.method() === 'GET' && path.endsWith('/credentials')) return json(route, { error: { code: 'not_found', message: 'No Key' } }, 404)
    if (request.method() === 'GET' && path.endsWith('/models')) {
      reads.push(revisionID)
      return json(route, { object: 'list', data: routeStatus === 'ACTIVE' ? [{
        model: { id: modelID, tenant_id: tenantID, public_id: 'studio-image', active_revision_id: revisionID, status: 'ACTIVE', created_at: now, updated_at: now },
        revision: { id: revisionID, tenant_id: tenantID, public_model_id: modelID, revision: current.config_version, status: 'PUBLISHED', scheduling_domain_id: 'm2a:{img:000}', capabilities: { media_kind: 'image', operations: ['generate', 'edit'], max_outputs: 4, max_inputs: 4, max_width: 0, max_height: 0, supports_mask: true }, created_at: now },
        route: { tenant_id: tenantID, model_revision_id: revisionID, channel_id: channelID, upstream_model_id: 'studio-image', adapter_revision: current.adapter_revision, status: routeStatus, priority: 0, weight: 1, created_at: now },
      }] : [] })
    }
    if (request.method() === 'PATCH' && path.endsWith(`/channels/${channelID}`)) {
      const body = request.postDataJSON()
      patches.push(body)
      if (mode === 'package') {
        expect(body).toMatchObject({ plugin_id: 'studio-images', plugin_version: '2.1.0', expected_version: 1 })
        for (const field of ['adapter_revision', 'template_revision', 'protocol', 'credential']) expect(body).not.toHaveProperty(field)
        current = { ...current, plugin_version: '2.1.0', config_version: 2 }
      } else if (mode === 'seeded') {
        expect(body).toMatchObject({ name: '旧渠道保留执行器', expected_version: 1 })
        for (const field of ['plugin_id', 'plugin_version', 'adapter_revision', 'template_revision', 'credential']) expect(body).not.toHaveProperty(field)
        current = { ...current, name: '旧渠道保留执行器', config_version: 2 }
      } else {
        expect(body).toMatchObject({ adapter_revision: nextAdapter, expected_version: 1 })
        current = { ...current, adapter_revision: nextAdapter, config_version: 2 }
        revisionID = nextRevision
      }
      return json(route, current)
    }
    if (request.method() === 'POST' && path.endsWith('/model-selections')) {
      const body = request.postDataJSON()
      expect(body.expected_version).toBe(2)
      removals.push(body.remove_revision_ids)
      routeStatus = 'DISABLED'
      current = { ...current, config_version: 3, model_count: 0 }
      return json(route, current)
    }
    throw new Error(`Unexpected mock request: ${request.method()} ${path}`)
  })
  await page.goto(`/channels?channel=${channelID}&tab=models`)
  await page.getByLabel('管理令牌', { exact: true }).fill('browser-test-only-operator-token-000000000000')
  await page.getByRole('button', { name: '登录', exact: true }).click()
  await expect(page.getByRole('list', { name: '已配置映射', exact: true }).getByRole('textbox', { name: '对外名称 1', exact: true })).toHaveValue('studio-image')
  return { removals, reads, patches }
}

test('更换插件后模型页刷新到新修订版，后续移除提交新的模型版本', async ({ page }, testInfo) => {
  const state = await fixture(page)
  expect(state.reads).toContain(originalRevision)
  await page.getByRole('button', { name: '基本设置', exact: true }).click()
  await chooseOption(page, page.getByRole('combobox', { name: '渠道协议插件', exact: true }), 'Studio Images v2')
  await page.getByRole('button', { name: '保存设置', exact: true }).click()
  await expect(page.getByRole('dialog', { name: '图片生产渠道', exact: true })).toBeHidden()
  await page.getByRole('button', { name: '图片生产渠道', exact: true }).click()
  await page.screenshot({ path: `../output/playwright/channel-settings-${testInfo.project.name}.png`, fullPage: true })
  await page.getByRole('button', { name: '渠道模型', exact: true }).click()
  await expect.poll(() => state.reads.includes(nextRevision)).toBe(true)
  await page.screenshot({ path: `../output/playwright/channel-mappings-${testInfo.project.name}.png`, fullPage: true })
  await page.getByRole('button', { name: '移除映射 1', exact: true }).click()
  await page.getByRole('button', { name: '保存设置', exact: true }).click()
  await expect.poll(() => state.removals).toEqual([[nextRevision]])
  await expect(page.getByRole('dialog', { name: '图片生产渠道', exact: true })).toBeHidden()
  await page.getByRole('button', { name: '图片生产渠道', exact: true }).click()
  await page.getByRole('button', { name: '渠道模型', exact: true }).click()
  await expect(page.getByRole('list', { name: '已配置映射', exact: true })).toHaveCount(0)
})


test('同一执行器的云端资料包版本独立选择，保存后保留模型修订和认证', async ({ page }) => {
  const state = await fixture(page, 'package')
  await page.getByRole('button', { name: '基本设置', exact: true }).click()
  const selector = page.getByRole('combobox', { name: '渠道协议插件', exact: true })
  await expect(selector).toContainText('Studio Images · 2.0.0')
  await chooseOption(page, selector, 'Studio Images · 2.1.0')
  await page.getByRole('button', { name: '保存设置', exact: true }).click()
  await expect(page.getByRole('dialog', { name: '图片生产渠道', exact: true })).toBeHidden()
  expect(state.patches).toHaveLength(1)
  await page.getByRole('button', { name: '图片生产渠道', exact: true }).click()
  await expect(page.getByRole('combobox', { name: '渠道协议插件', exact: true })).toContainText('Studio Images · 2.1.0')
  await page.getByRole('button', { name: '渠道模型', exact: true }).click()
  await expect(page.getByRole('list', { name: '已配置映射', exact: true }).getByRole('textbox', { name: '对外名称 1', exact: true })).toHaveValue('studio-image')
  expect(state.reads.every(revision => revision === originalRevision)).toBe(true)
})


test('旧原生渠道展示已种入的同版资料包，编辑名称不自动改成包绑定', async ({ page }) => {
  const state = await fixture(page, 'seeded')
  await page.getByRole('button', { name: '基本设置', exact: true }).click()
  await expect(page.getByRole('combobox', { name: '渠道协议插件', exact: true })).toContainText('Studio Images · 2.0.0')
  await page.getByRole('textbox', { name: '渠道名称', exact: true }).fill('旧渠道保留执行器')
  await page.getByRole('button', { name: '保存设置', exact: true }).click()
  await expect(page.getByRole('dialog', { name: '图片生产渠道', exact: true })).toBeHidden()
  expect(state.patches).toHaveLength(1)
  expect(state.reads.every(revision => revision === originalRevision)).toBe(true)
})
