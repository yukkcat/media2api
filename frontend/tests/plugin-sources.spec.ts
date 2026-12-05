import { expect, test, type Page, type Route } from '@playwright/test'
import { starterClient, starterProvider } from '../src/features/plugins/protocol-plugin-data'
import { currentUpdateStatus } from './fixtures/system-update'

const token = 'plugin-source-test-only-operator-token-000000000000'
const id = 'a'.repeat(64)
const base = '/operator/v1/plugin-sources'
const timestamp = '2026-10-29T10:00:00Z'
const officialURL = 'https://raw.githubusercontent.com/yukkcat/media2api/main/plugins/index.json'
const entry = (version = '1.0.0', repository = 'o/r') => ({ id: 'my-images', name: 'My Images', version, url: 'https://raw.githubusercontent.com/' + repository + '/main/images-' + version + '.json', sha256: (version === '1.0.0' ? 'c' : 'd').repeat(64) })
const source = () => ({ id, name: 'My repository', url: 'https://raw.githubusercontent.com/o/r/main/index.json', sha256: 'b'.repeat(64), version: 1, checked_at: timestamp, entries: [entry()], imports: [] as { plugin_id: string; version: string; source_url: string; sha256: string; imported_at: string }[] })
const plugin = (version: string) => ({ id: 'my-images', name: 'My Images', version, author: 'Test', description: '', runtime_revision: 'plugin-' + 'e'.repeat(64), status: 'PUBLISHED', draft_version: 1, created_at: timestamp, updated_at: timestamp, published_at: timestamp, client_definition: { ...starterClient, revision: 'plugin-' + 'e'.repeat(64) }, provider_definition: { ...starterProvider, revision: 'plugin-' + 'e'.repeat(64) } })
async function json(route: Route, body: unknown, status = 200) { await route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(body) }) }
async function openSources(page: Page) {
  await page.route('**/operator/v1/system/update-status**', route => {
    expect(route.request().method()).toBe('GET')
    expect(route.request().headers().authorization).toBe('Bearer ' + token)
    return json(route, currentUpdateStatus)
  })
  await page.route('**/operator/v1/system/update', route => {
    expect(route.request().method()).toBe('GET')
    expect(route.request().headers().authorization).toBe('Bearer ' + token)
    return json(route, { supported: true, phase: 'IDLE', current_version: 'v1.0.0', target_version: '', error_code: '', updated_at: timestamp })
  })
  await page.goto('/plugins')
  await page.getByLabel('管理令牌', { exact: true }).fill(token)
  await page.getByRole('button', { name: '登录', exact: true }).click()
  await page.getByRole('button', { name: '工具菜单', exact: true }).click()
  await page.getByRole('menuitem', { name: '协议包更新', exact: true }).click()
  await expect(page.getByRole('dialog', { name: '协议包更新', exact: true })).toBeVisible()
}

test('首次检查读取官方 GitHub 源，安装版本后进入本地已安装列表', async ({ page }) => {
  let saved: ReturnType<typeof source> | null = null
  const installed: ReturnType<typeof plugin>[] = []
  let firstList = true, addCalls = 0, installCalls = 0
  let finishInitialRead: () => void = () => undefined
  const initialRead = new Promise<void>(resolve => { finishInitialRead = resolve })
  await page.route('**/operator/v1/**', async route => {
    expect(route.request().headers().authorization).toBe('Bearer ' + token)
    const path = new URL(route.request().url()).pathname, method = route.request().method()
    if (path === '/operator/v1/tenants') return json(route, { object: 'list', data: [{ id: 'ten_01ARZ3NDEKTSV4RRFFQ69G5FAV', name: 'Mock', status: 'ACTIVE' }] })
    if (path === '/operator/v1/plugins') return json(route, { scope: 'operator_process', snapshot_id: 'sources-mock', data: [] })
    if (path === '/operator/v1/protocol-plugins' && method === 'GET') return json(route, { data: installed })
    if (path === base && method === 'GET') {
      if (firstList) { firstList = false; await initialRead; return json(route, { data: [] }) }
      return json(route, { data: saved ? [saved] : [] })
    }
    if (path === base && method === 'POST') { addCalls++; expect(route.request().postDataJSON()).toEqual({ url: officialURL }); saved = { ...source(), url: officialURL, entries: [entry('1.0.0', 'yukkcat/media2api')] }; return json(route, saved) }
    if (path === base + '/' + id + '/check') { expect(route.request().postDataJSON()).toEqual({ expected_version: 1 }); saved = { ...saved!, version: 2, entries: [entry('1.0.0', 'yukkcat/media2api'), entry('1.1.0', 'yukkcat/media2api')] }; return json(route, saved) }
    if (path === base + '/' + id + '/install') {
      installCalls++; expect(route.request().postDataJSON()).toEqual({ plugin_id: 'my-images', version: '1.1.0', expected_source_version: 2 })
      installed.push(plugin('1.1.0')); const current = entry('1.1.0', 'yukkcat/media2api')
      saved!.imports.push({ plugin_id: current.id, version: current.version, source_url: current.url, sha256: current.sha256, imported_at: timestamp })
      return json(route, installed[0])
    }
    throw new Error('Unexpected mutation or request: ' + method + ' ' + path)
  })
  await openSources(page)
  const check = page.getByRole('button', { name: '检查更新', exact: true })
  await expect(check).toBeDisabled()
  finishInitialRead()
  await expect(check).toBeEnabled(); await check.click()
  await expect(page.getByRole('status').filter({ hasText: '官方协议包更新源已读取' })).toBeVisible()
  expect(addCalls).toBe(1)
  await expect(page.getByRole('row').filter({ hasText: '1.0.0' })).toContainText('可同步')
  await check.click()
  const next = page.getByRole('row').filter({ hasText: '1.1.0' })
  const more = next.getByRole('button', { name: /更多操作/ })
  const actionSize = await page.evaluate(() => getComputedStyle(document.documentElement).getPropertyValue('--m2-control-small').trim())
  await expect(more).toHaveCSS('width', actionSize)
  await more.click()
  await page.getByRole('menuitem', { name: '同步到本地', exact: true }).click()
  await expect(next).toContainText('已安装')
  await expect(next).toContainText('来自该 GitHub 仓库')
  expect(installCalls).toBe(1)
  expect(addCalls).toBe(1)
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual((page.viewportSize()?.width ?? 0) + 1)
  await expect(page.getByRole('status')).toContainText('已同步到本地协议插件')
})

test('检查失败保留现有仓库快照，过期安装刷新来源后才能重试', async ({ page }) => {
  const saved = source()
  saved.url = officialURL
  saved.entries = [entry('1.0.0', 'yukkcat/media2api')]
  saved.name = 'LongSourceNameWithoutSpaces'.repeat(8)
  saved.entries[0].name = 'LongPluginNameWithoutSpaces'.repeat(8)
  let lists = 0, imports = 0
  await page.route('**/operator/v1/**', async route => {
    const path = new URL(route.request().url()).pathname
    const method = route.request().method()
    if (path === '/operator/v1/tenants') return json(route, { object: 'list', data: [{ id: 'ten_01ARZ3NDEKTSV4RRFFQ69G5FAV', name: 'Mock', status: 'ACTIVE' }] })
    if (path === '/operator/v1/plugins') return json(route, { scope: 'operator_process', snapshot_id: 'sources-mock', data: [] })
    if (path === '/operator/v1/protocol-plugins') return json(route, { data: [] })
    if (path === base && method === 'GET') { lists++; return json(route, { data: [saved] }) }
    if (path.endsWith('/check')) return json(route, { error: { code: 'plugin_source_unavailable', message: '来源暂时不可用', request_id: 'mock' } }, 502)
    if (path.endsWith('/install')) { imports++; saved.version = 2; return json(route, { error: { code: 'plugin_version_conflict', message: '来源已更新，请重新读取', request_id: 'mock' } }, 409) }
    throw new Error('Unexpected request: ' + path)
  })
  await openSources(page)
  await expect(page.getByRole('button', { name: '检查更新', exact: true })).toBeVisible()
  await expect.poll(() => page.locator('.m2-plugin-source-manager').evaluate(element => {
    const parent = element.getBoundingClientRect()
    return [...element.querySelectorAll('.m2-plugin-source-toolbar, .m2-plugin-source-table')].every(child => {
      const bounds = child.getBoundingClientRect()
      return bounds.right <= parent.right + 1 && bounds.left >= parent.left - 1
    })
  })).toBe(true)
  await page.getByRole('button', { name: '检查更新', exact: true }).click()
  await expect(page.getByRole('alert')).toContainText('来源暂时不可用')
  const available = page.getByRole('row').filter({ hasText: '1.0.0' })
  await expect(available).toContainText('可同步')
  await available.getByRole('button', { name: /更多操作/ }).click()
  await page.getByRole('menuitem', { name: '同步到本地', exact: true }).click()
  await expect(page.getByRole('alert')).toContainText('来源已更新')
  await expect.poll(() => lists).toBeGreaterThanOrEqual(3)
  expect(imports).toBe(1)
  await available.getByRole('button', { name: /更多操作/ }).click()
  await expect(page.getByRole('menuitem', { name: '同步到本地', exact: true })).toBeEnabled()
})

test('执行器版本不兼容时说明需要升级服务，保留可用的来源版本', async ({ page }) => {
  const saved = source()
  saved.url = officialURL
  saved.entries = [entry('1.0.0', 'yukkcat/media2api')]
  await page.route('**/operator/v1/**', async route => {
    const path = new URL(route.request().url()).pathname
    if (path === '/operator/v1/tenants') return json(route, { object: 'list', data: [{ id: 'ten_01ARZ3NDEKTSV4RRFFQ69G5FAV', name: 'Mock', status: 'ACTIVE' }] })
    if (path === '/operator/v1/plugins') return json(route, { scope: 'operator_process', snapshot_id: 'compatibility-mock', data: [] })
    if (path === '/operator/v1/protocol-plugins') return json(route, { data: [] })
    if (path === base) return json(route, { data: [saved] })
    if (path.endsWith('/install')) return json(route, { error: { code: 'plugin_executor_unavailable', message: 'Executor is unavailable', request_id: 'mock' } }, 409)
    throw new Error('Unexpected package request: ' + path)
  })
  await openSources(page)
  const available = page.getByRole('row').filter({ hasText: '1.0.0' })
  await available.getByRole('button', { name: /更多操作/ }).click()
  await page.getByRole('menuitem', { name: '同步到本地', exact: true }).click()
  await expect(page.getByRole('alert')).toContainText('请先升级 Media2API')
  await expect(available).toContainText('可同步')
})


test('缺少执行器的本地版本仍可管理，已发布包可停用而草稿禁止发布', async ({ page }, testInfo) => {
  const saved = source()
  saved.url = officialURL
  saved.entries = [entry('1.0.0', 'yukkcat/media2api'), entry('1.1.0', 'yukkcat/media2api')]
  const published = {
    ...plugin('1.0.0'), executor_available: false,
    client_definition: { revision: plugin('1.0.0').runtime_revision, executor: { id: 'openai-images', version: '9.0.0' } },
    provider_definition: { revision: plugin('1.0.0').runtime_revision, executor: { id: 'openai-images', version: '9.0.0' } },
  }
  const { published_at: ignored, ...baseDraft } = published
  void ignored
  const draft = { ...baseDraft, version: '1.1.0', status: 'DRAFT' }
  await page.route('**/operator/v1/**', async route => {
    const path = new URL(route.request().url()).pathname
    expect(route.request().method()).toBe('GET')
    if (path === '/operator/v1/tenants') return json(route, { object: 'list', data: [{ id: 'ten_01ARZ3NDEKTSV4RRFFQ69G5FAV', name: 'Mock', status: 'ACTIVE' }] })
    if (path === '/operator/v1/plugins') return json(route, { scope: 'operator_process', snapshot_id: 'unavailable-package-mock', data: [] })
    if (path === '/operator/v1/protocol-plugins') return json(route, { data: [published, draft] })
    if (path === base) return json(route, { data: [saved] })
    throw new Error('Unexpected unavailable package request: ' + path)
  })
  await openSources(page)
  const local = page.getByRole('row').filter({ hasText: '1.0.0' })
  await expect(local).toContainText('已安装')
  await expect(local).toContainText('执行器不可用')
  await expect(local).not.toContainText('可同步')
  await page.screenshot({ path: testInfo.outputPath('local-package-executor-unavailable.png'), animations: 'disabled' })
  await local.getByRole('button', { name: /更多操作/ }).click()
  await page.getByRole('menuitem', { name: '管理版本', exact: true }).click()
  const publishedEditor = page.getByRole('dialog', { name: 'My Images · 1.0.0', exact: true })
  await expect(publishedEditor.getByRole('status')).toContainText('执行器不可用')
  await expect(publishedEditor.getByRole('button', { name: '停用版本', exact: true })).toBeEnabled()
  await publishedEditor.getByRole('button', { name: '插件资料', exact: true }).click()
  await expect(publishedEditor.getByRole('textbox', { name: '模型目录、概览、接口文档和调用示例', exact: true })).toBeVisible()
  await publishedEditor.getByRole('button', { name: '关闭插件编辑', exact: true }).click()
  await page.getByRole('button', { name: '工具菜单', exact: true }).click()
  await page.getByRole('menuitem', { name: '协议包更新', exact: true }).click()
  const pending = page.getByRole('row').filter({ hasText: '1.1.0' })
  await expect(pending).toContainText('执行器不可用')
  await pending.getByRole('button', { name: /更多操作/ }).click()
  await page.getByRole('menuitem', { name: '管理版本', exact: true }).click()
  const draftEditor = page.getByRole('dialog', { name: 'My Images · 1.1.0', exact: true })
  await expect(draftEditor.getByRole('status')).toContainText('执行器不可用')
  await expect(draftEditor.getByRole('button', { name: '发布版本', exact: true })).toBeDisabled()
  await expect(draftEditor.getByRole('button', { name: '保存草稿', exact: true })).toBeEnabled()
})

test('自动折叠已替代的历史旧版并消除误报，支持一键更新全部及联动打开系统版本更新', async ({ page }) => {
  const gemini100 = { id: 'gemini-images', name: 'Gemini Images', version: '1.0.0', url: 'https://raw.githubusercontent.com/yukkcat/media2api/main/plugins/releases/gemini-images-1.0.0.json', sha256: '1'.repeat(64) }
  const gemini110 = { id: 'gemini-images', name: 'Gemini Images', version: '1.1.0', url: 'https://raw.githubusercontent.com/yukkcat/media2api/main/plugins/releases/gemini-images-1.1.0.json', sha256: '2'.repeat(64) }
  const flux101 = { id: 'flux-images', name: 'FLUX Images', version: '1.0.1', url: 'https://raw.githubusercontent.com/yukkcat/media2api/main/plugins/releases/flux-images-1.0.1.json', sha256: '3'.repeat(64) }
  const openai200 = { id: 'openai-images', name: 'OpenAI Images', version: '2.0.0', url: 'https://raw.githubusercontent.com/yukkcat/media2api/main/plugins/releases/openai-images-2.0.0.json', sha256: '4'.repeat(64) }
  const saved = { ...source(), url: officialURL, entries: [gemini100, gemini110, flux101, openai200] }
  const installedRecords = [
    { ...plugin('1.0.0'), id: 'gemini-images', name: 'Gemini Images', executor_available: false },
    { ...plugin('1.1.0'), id: 'gemini-images', name: 'Gemini Images', executor_available: true },
  ]
  const synced: string[] = []
  await page.route('**/operator/v1/**', async route => {
    const path = new URL(route.request().url()).pathname
    const method = route.request().method()
    if (path === '/operator/v1/system/update-status') return json(route, currentUpdateStatus)
    if (path === '/operator/v1/system/update') return json(route, { supported: true, phase: 'IDLE', current_version: 'v1.0.0', target_version: '', error_code: '', updated_at: timestamp })
    if (path === '/operator/v1/tenants') return json(route, { object: 'list', data: [{ id: 'ten_01ARZ3NDEKTSV4RRFFQ69G5FAV', name: 'Mock', status: 'ACTIVE' }] })
    if (path === '/operator/v1/plugins') return json(route, { scope: 'operator_process', snapshot_id: 'batch-update-mock', data: [] })
    if (path === '/operator/v1/protocol-plugins' && method === 'GET') return json(route, { data: installedRecords })
    if (path === base && method === 'GET') return json(route, { data: [saved] })
    if (path === base + '/' + id + '/install' && method === 'POST') {
      const body = route.request().postDataJSON() as { plugin_id: string; version: string }
      synced.push(`${body.plugin_id}@${body.version}`)
      if (body.plugin_id === 'openai-images') {
        return json(route, { error: { code: 'plugin_executor_unavailable', message: 'Executor unavailable', request_id: 'mock' } }, 409)
      }
      const added = { ...plugin(body.version), id: body.plugin_id, name: 'FLUX Images' }
      installedRecords.push(added as typeof installedRecords[number])
      return json(route, added)
    }
    throw new Error('Unexpected batch test request: ' + method + ' ' + path)
  })
  await openSources(page)
  const dialog = page.getByRole('dialog', { name: '协议包更新', exact: true })
  // Superseded 1.0.0 is folded into history and must NOT show an executor error in the main list.
  await expect(dialog.getByText('执行器不可用')).toHaveCount(0)
  await expect(dialog.locator('.m2-plugin-source-history > summary')).toContainText('历史旧版本（1）')
  await dialog.locator('.m2-plugin-source-history > summary').click()
  await expect(dialog.locator('.m2-plugin-source-history')).toContainText('当前已启用 v1.1.0')
  await expect(dialog.getByText('执行器不可用')).toHaveCount(0)

  const batchButton = dialog.getByRole('button', { name: '一键更新全部（2）', exact: true })
  await expect(batchButton).toBeVisible()
  await batchButton.click()
  await expect.poll(() => synced).toEqual(['flux-images@1.0.1', 'openai-images@2.0.0'])
  await expect(dialog.getByRole('alert')).toContainText('已同步 1 个协议包')
  await expect(dialog.getByRole('alert')).toContainText('请先升级 Media2API')
  await dialog.getByRole('button', { name: '打开版本与更新', exact: true }).click()
  await expect(page.getByRole('dialog', { name: '版本与更新', exact: true })).toBeVisible()
})

test('本地插件版本读取失败时不展示误导性的一键更新全部按钮', async ({ page }) => {
  const saved = { ...source(), url: officialURL, entries: [{ id: 'firefly-images', name: 'Adobe Firefly', version: '1.0.0', url: 'https://raw.githubusercontent.com/yukkcat/media2api/main/plugins/releases/firefly-images-1.0.0.json', sha256: '5'.repeat(64) }] }
  await page.route('**/operator/v1/**', async route => {
    const path = new URL(route.request().url()).pathname
    if (path === '/operator/v1/system/update-status') return json(route, currentUpdateStatus)
    if (path === '/operator/v1/tenants') return json(route, { object: 'list', data: [{ id: 'ten_01ARZ3NDEKTSV4RRFFQ69G5FAV', name: 'Mock', status: 'ACTIVE' }] })
    if (path === '/operator/v1/plugins') return json(route, { scope: 'operator_process', snapshot_id: 'err-mock', data: [] })
    if (path === '/operator/v1/protocol-plugins') return json(route, { error: { code: 'internal_error', message: 'unavailable', request_id: 'mock' } }, 500)
    if (path === base) return json(route, { data: [saved] })
    throw new Error('Unexpected request: ' + path)
  })
  await openSources(page)
  const dialog = page.getByRole('dialog', { name: '协议包更新', exact: true })
  await expect(dialog.getByText('读取协议包更新源或本地插件版本失败。')).toBeVisible()
  await expect(dialog.getByRole('button', { name: /一键更新全部/ })).toHaveCount(0)
})
