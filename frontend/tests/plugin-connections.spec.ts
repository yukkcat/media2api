import { expect, test, type Route } from '@playwright/test'
import { chooseOption } from './select-helpers'
import { currentUpdateStatus } from './fixtures/system-update'

const tenantID = 'ten_01ARZ3NDEKTSV4RRFFQ69G5FAV'
const timestamp = '2026-11-09T00:00:00Z'
const adapter = 'studio-images/v1'
const execution = { kind: 'provider', id: 'studio-images', version: '1.0.0' }

function provider(version: string) {
  return {
    package_id: 'studio-images', execution_key: execution, origin: 'builtin', routes: [],
    manifest: { key: { ...execution, version }, api_version: 'v1', schema_version: 'v1', name: 'Studio Images', capabilities: ['image.generate'], lifecycle: 'published', protocol_family: { id: 'media2api/studio-images', name: 'Studio Images', author: 'Media2API', category: 'official' } },
    provider_binding: { protocol: 'OPENAI', adapter_revision: adapter },
  }
}

function channel(suffix: string, name: string, version?: string, packageID = 'studio-images') {
  return { id: 'chn_01ARZ3NDEKTSV4RRFFQ69G5F' + suffix, tenant_id: tenantID, name, protocol: 'OPENAI', adapter_revision: adapter, status: 'ACTIVE', config_version: 1, max_remote_operations: 20, priority: 0, weight: 1, created_at: timestamp, updated_at: timestamp, ...(version ? { plugin_id: packageID, plugin_version: version } : {}) }
}

async function json(route: Route, body: unknown) {
  await route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(body) })
}

test('云端包关联配置只显示精确版本，排除共用执行器的旧渠道和其他包', async ({ page }) => {
  await page.route('**/operator/v1/**', async route => {
    const request = route.request()
    const url = new URL(request.url())
    expect(request.method()).toBe('GET')
    if (url.pathname === '/operator/v1/system/update-status') return json(route, currentUpdateStatus)
    if (url.pathname === '/operator/v1/tenants') return json(route, { object: 'list', data: [{ id: tenantID, name: '资料包版本验收', status: 'ACTIVE', created_at: timestamp, updated_at: timestamp }] })
    if (url.pathname === '/operator/v1/plugins') return json(route, { data: [provider('1.0.0'), provider('2.0.0')], scope: 'operator_process', snapshot_id: 'plugin-connections-package-test' })
    if (url.pathname.endsWith('/channels')) {
      expect(url.searchParams.get('protocol')).toBe('OPENAI')
      expect(url.searchParams.get('adapter_revision')).toBe(adapter)
      return json(route, { object: 'list', data: [channel('AW', '旧渠道未固定资料包'), channel('AX', '基线包渠道', '1.0.0'), channel('AY', '新版包渠道', '2.0.0'), channel('AZ', '其他包渠道', '2.0.0', 'other-images')] })
    }
    throw new Error(`Unexpected request ${url.pathname}`)
  })
  await page.goto('/plugins')
  await page.getByLabel('管理令牌', { exact: true }).fill('browser-test-only-operator-token-000000000000')
  await page.getByRole('button', { name: '登录', exact: true }).click()
  await page.getByRole('button', { name: 'Studio Images', exact: true }).click()
  const detail = page.getByRole('dialog', { name: 'Studio Images', exact: true })
  const versions = detail.getByRole('combobox', { name: '插件版本', exact: true })
  const connections = detail.getByRole('region', { name: '关联配置', exact: true })
  for (const [version, name, other] of [['1.0.0', '基线包渠道', '新版包渠道'], ['2.0.0', '新版包渠道', '基线包渠道'], ['1.0.0', '基线包渠道', '新版包渠道']]) {
    await chooseOption(page, versions, `${version} · 已发布`)
    await detail.getByRole('group', { name: '插件详情内容', exact: true }).getByRole('button', { name: '关联配置', exact: true }).click()
    await expect(connections.getByText(name, { exact: true })).toBeVisible()
    await expect(connections.getByText(other, { exact: true })).toHaveCount(0)
    await expect(connections.getByText('旧渠道未固定资料包', { exact: true })).toHaveCount(0)
    await expect(connections.getByText('其他包渠道', { exact: true })).toHaveCount(0)
  }
})
