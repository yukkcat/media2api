import { expect, test, type Locator, type Page, type Route } from '@playwright/test'
import type { PluginDescriptor } from '../src/shared/api/types'
import pluginDocumentation from './fixtures/plugin-documentation.json' with { type: 'json' }
import { chooseOption } from './select-helpers'
import { starterClient, starterProvider } from '../src/features/plugins/protocol-plugin-data'
import { currentUpdateStatus } from './fixtures/system-update'

const token = 'browser-test-only-operator-token-000000000000'
const tenant = {
  id: 'ten_01ARZ3NDEKTSV4RRFFQ69G5FAV',
  name: '插件资料验收',
  status: 'ACTIVE',
  created_at: '2026-09-10T00:00:00Z',
  updated_at: '2026-09-10T00:00:00Z',
}

function fixture(key: keyof typeof pluginDocumentation): PluginDescriptor {
  return structuredClone(pluginDocumentation[key]) as PluginDescriptor
}

function named(key: keyof typeof pluginDocumentation, name: string, version = '1.0.0'): PluginDescriptor {
  const entry = fixture(key)
  const id = name.toLowerCase().replaceAll(' ', '-')
  entry.origin = 'trusted'
  entry.manifest.key.id = id + '-' + entry.manifest.key.kind
  entry.manifest.key.version = version
  entry.manifest.protocol_family = { id: 'test/' + id, name, category: 'custom', author: 'Documentation Test' }
  return entry
}

async function json(route: Route, body: unknown) {
  await route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(body) })
}

async function openCatalog(page: Page, entries: PluginDescriptor[]) {
  await page.route('**/operator/v1/**', async route => {
    const request = route.request()
    const { pathname } = new URL(request.url())
    expect(request.method()).toBe('GET')
    expect(request.headers().authorization).toBe('Bearer ' + token)
    if (pathname === '/operator/v1/system/update-status') return json(route, currentUpdateStatus)
    if (pathname === '/operator/v1/system/update') return json(route, { supported: true, phase: 'IDLE', current_version: 'v1.0.0', target_version: '', error_code: '', updated_at: '2026-12-03T00:00:00Z' })
    if (pathname === '/operator/v1/plugin-sources') return json(route, { data: [] })
    if (pathname === '/operator/v1/plugin-runtime') return json(route, { observed_at: '2026-12-03T00:00:00Z', nodes: [] })
    if (pathname === '/operator/v1/tenants') return json(route, { object: 'list', data: [tenant] })
    if (pathname === '/operator/v1/plugins') {
      return json(route, { data: entries, scope: 'operator_process', snapshot_id: 'plugin-documentation-test' })
    }
    throw new Error('Unexpected Operator API request: ' + pathname)
  })
  await page.goto('/plugins')
  await page.getByLabel('管理令牌', { exact: true }).fill(token)
  await page.getByRole('button', { name: '登录', exact: true }).click()
  await expect(page.getByRole('heading', { name: '协议插件', exact: true })).toBeVisible()
}

function rowButtonPattern(name: string) {
  return new RegExp('^' + name.replace(/[.*+?^${}()|[\]\\]/g, '\\$&') + '(?:，|$)')
}

async function openDetail(page: Page, name: string) {
  await page.getByRole('button', { name: rowButtonPattern(name) }).click()
  const detail = page.getByRole('dialog', { name, exact: true })
  await expect(detail).toBeVisible()
  return detail
}

async function section(detail: Locator, label: string) {
  await detail.getByRole('group', { name: '插件详情内容', exact: true })
    .getByRole('button', { name: label, exact: true }).click()
}

async function noHorizontalOverflow(page: Page, detail: Locator) {
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1)).toBe(true)
  await expect.poll(() => detail.evaluate(element => {
    const { left, right } = element.getBoundingClientRect()
    return left >= -1 && right <= window.innerWidth + 1
  })).toBe(true)
}

const pairedCases = [
  {
    id: 'openai-images', name: 'OpenAI Images', slug: 'openai',
    clientPurpose: '接收 OpenAI 格式请求，转换为平台图片任务',
    providerPurpose: '将平台图片任务转换为 OpenAI 上游请求',
    publicModel: '公开模型 ID，例如 image-pro；参考模型用于查看上游取值范围',
    firstModel: 'gpt-image-2.6-sunburst', secondModel: 'gpt-image-2.6-flare',
    parameter: '生成质量', changed: 'high', initial: 'medium',
    clientEndpoint: 'https://your-media2api.example.com/v1/images/generations',
    providerEndpoint: 'https://api.openai.com/v1/images/generations',
    providerKey: 'YOUR_OPENAI_API_KEY',
  },
  {
    id: 'gemini-images', name: 'Gemini Images', slug: 'gemini',
    clientPurpose: '接收 Gemini 格式请求，转换为平台图片任务',
    providerPurpose: '将平台图片任务转换为 Gemini 上游请求',
    publicModel: '路由配置中的公开模型 ID，例如 image-pro；不是 Google 上游模型名',
    firstModel: 'gemini-3.1-flash-image', secondModel: 'gemini-3-pro-image',
    parameter: '宽高比', changed: '16:9', initial: '使用上游默认',
    clientEndpoint: 'https://your-media2api.example.com/v1beta/models/image-pro:generateContent',
    providerEndpoint: 'https://generativelanguage.googleapis.com/v1beta/models/gemini-3.1-flash-image:generateContent',
    providerKey: 'YOUR_GEMINI_API_KEY',
  },
] as const

for (const item of pairedCases) {
  test(item.name + ' 的两种文档用途分别显示真实接口与密钥，切换后重置参考参数', async ({ page }, testInfo) => {
    const client = fixture(('client/' + item.id) as keyof typeof pluginDocumentation)
    const provider = fixture(('provider/' + item.id) as keyof typeof pluginDocumentation)
    await openCatalog(page, [client, provider])
    const detail = await openDetail(page, item.name)
    const source = detail.getByRole('combobox', { name: '文档用途', exact: true })
    await expect(source).toContainText('平台调用文档')
    await expect(detail.getByText(item.clientPurpose, { exact: true })).toBeVisible()
    await chooseOption(page, source, '上游接口文档')
    await expect(detail.getByText(item.providerPurpose, { exact: true })).toBeVisible()

    await section(detail, '接口文档')
    await expect(detail.getByRole('region', { name: '接口文档', exact: true })).toContainText(item.firstModel)
    await chooseOption(page, source, '平台调用文档')
    await expect(detail.getByRole('region', { name: '接口文档', exact: true })).toContainText(item.publicModel)

    await section(detail, '调用示例')
    const code = detail.locator('pre[aria-label="请求代码"]')
    await expect(code).toContainText(item.clientEndpoint)
    await expect(code).toContainText('YOUR_CLIENT_KEY')
    await expect(code).not.toContainText(item.providerKey)
    const model = detail.getByRole('combobox', { name: '参考模型', exact: true })
    await chooseOption(page, model, item.secondModel)
    await chooseOption(page, detail.getByRole('combobox', { name: item.parameter, exact: true }), item.changed)
    // A reference model must not replace the platform's public model in a client request.
    await expect(code).toContainText(item.clientEndpoint)
    await expect(code).toContainText('image-pro')

    await chooseOption(page, source, '上游接口文档')
    await expect(model).toContainText(item.firstModel)
    await expect(detail.getByRole('combobox', { name: item.parameter, exact: true })).toContainText(item.initial)
    await expect(code).toContainText(item.providerEndpoint)
    await expect(code).toContainText(item.providerKey)
    await expect(code).not.toContainText('YOUR_CLIENT_KEY')
    await expect(code).toContainText(item.firstModel)
    await noHorizontalOverflow(page, detail)
    await page.screenshot({ path: testInfo.outputPath(item.slug + '-provider-documentation.png'), animations: 'disabled' })

    await chooseOption(page, source, '平台调用文档')
    await expect(model).toContainText(item.firstModel)
    await expect(detail.getByRole('combobox', { name: item.parameter, exact: true })).toContainText(item.initial)
    await expect(code).toContainText(item.clientEndpoint)
    await noHorizontalOverflow(page, detail)
  })
}

test('异步任务同时提供调用与上游示例，返回资料不伪造 HTTP 状态码', async ({ page }, testInfo) => {
  await openCatalog(page, [fixture('client/unified-async'), fixture('provider/unified-async')])
  const detail = await openDetail(page, 'M2A Async Jobs')
  await section(detail, '调用示例')
  const source = detail.getByRole('combobox', { name: '文档用途', exact: true })
  await expect(detail.locator('pre[aria-label="请求代码"]')).toContainText('https://your-media2api.example.com/v1/jobs')
  await detail.getByRole('button', { name: '返回示例', exact: true }).click()
  await expect(detail.locator('pre[aria-label="返回 JSON"]')).toContainText('"status": "QUEUED"')
  await expect(detail.getByText('JSON 示例', { exact: true })).toBeVisible()
  await expect(detail.getByText('200 · JSON', { exact: true })).toHaveCount(0)

  await chooseOption(page, source, '上游接口文档')
  await expect(detail.locator('pre[aria-label="请求代码"]')).toContainText('https://your-upstream.example.com/v1/jobs')
  await expect(detail.locator('pre[aria-label="请求代码"]')).toContainText('YOUR_UPSTREAM_KEY')
  await detail.getByRole('button', { name: '返回示例', exact: true }).click()
  await expect(detail.getByText('JSON 示例', { exact: true })).toBeVisible()
  await noHorizontalOverflow(page, detail)
  await page.screenshot({ path: testInfo.outputPath('async-provider-response.png'), animations: 'disabled' })
})

test('缺少某个用途的资料时明确提示，单方向与全缺失资料不显示无效选择器', async ({ page }) => {
  const missingClient = named('client/openai-images', 'Provider Missing Docs')
  const missingProvider = named('provider/openai-images', 'Provider Missing Docs')
  delete missingProvider.manifest.documentation
  const noClient = named('client/openai-images', 'No Documentation')
  const noProvider = named('provider/openai-images', 'No Documentation')
  delete noClient.manifest.documentation
  delete noProvider.manifest.documentation
  const onlyProvider = named('provider/openai-images', 'Provider Only')
  await openCatalog(page, [missingClient, missingProvider, noClient, noProvider, onlyProvider])

  let detail = await openDetail(page, 'Provider Missing Docs')
  const source = detail.getByRole('combobox', { name: '文档用途', exact: true })
  await chooseOption(page, source, '上游接口文档')
  await expect(detail.getByText(/未提供接口文档和调用示例/)).toBeVisible()
  await expect(detail.getByText('接收 OpenAI 格式请求，转换为平台图片任务', { exact: true })).toHaveCount(0)
  await section(detail, '调用示例')
  await expect(detail.getByRole('status')).toContainText('未提供')
  await expect(detail.locator('pre')).toHaveCount(0)
  await chooseOption(page, source, '平台调用文档')
  await expect(detail.locator('pre[aria-label="请求代码"]')).toContainText('YOUR_CLIENT_KEY')
  await detail.getByRole('button', { name: '关闭插件详情', exact: true }).click()

  detail = await openDetail(page, 'No Documentation')
  await expect(detail.getByRole('combobox', { name: '文档用途', exact: true })).toHaveCount(0)
  await expect(detail.getByText(/未提供接口文档和调用示例/)).toBeVisible()
  await detail.getByRole('button', { name: '关闭插件详情', exact: true }).click()

  detail = await openDetail(page, 'Provider Only')
  await expect(detail.getByRole('combobox', { name: '文档用途', exact: true })).toHaveCount(0)
  await section(detail, '调用示例')
  await expect(detail.locator('pre[aria-label="请求代码"]')).toContainText('YOUR_OPENAI_API_KEY')
  await noHorizontalOverflow(page, detail)
})

test('文档用途只来自所选精确版本，不从其他版本借用上游文档', async ({ page }) => {
  const clientV1 = named('client/openai-images', 'Versioned Images')
  const providerV1 = named('provider/openai-images', 'Versioned Images')
  const clientV2 = named('client/openai-images', 'Versioned Images', '2.0.0')
  clientV2.manifest.documentation!.summary = '仅第二版调用资料'
  await openCatalog(page, [clientV1, providerV1, clientV2])
  const detail = await openDetail(page, 'Versioned Images')
  const version = detail.getByRole('combobox', { name: '插件版本', exact: true })
  await expect(version).toContainText('2.0.0 · 已发布')
  await expect(detail.getByText('仅第二版调用资料', { exact: true })).toBeVisible()
  await chooseOption(page, version, '1.0.0 · 已发布')
  await chooseOption(page, detail.getByRole('combobox', { name: '文档用途', exact: true }), '上游接口文档')
  await section(detail, '调用示例')
  await expect(detail.locator('pre[aria-label="请求代码"]')).toContainText('https://api.openai.com')

  await chooseOption(page, version, '2.0.0 · 已发布')
  await expect(detail.getByText('仅第二版调用资料', { exact: true })).toBeVisible()
  await expect(detail.getByRole('combobox', { name: '文档用途', exact: true })).toHaveCount(0)
  await section(detail, '调用示例')
  await expect(detail.locator('pre[aria-label="请求代码"]')).toContainText('YOUR_CLIENT_KEY')
  await expect(detail.locator('pre[aria-label="请求代码"]')).not.toContainText('api.openai.com')
  await expect(detail.getByRole('link', { name: /^配置 .* 渠道$/ })).toHaveCount(0)
  await noHorizontalOverflow(page, detail)
})

test('第三方资料保留尺寸选项分组，切换查询场景后恢复自定义宽高', async ({ page }, testInfo) => {
  const entry = named('provider/openai-images', 'Studio Images')
  const doc = entry.manifest.documentation!
  doc.examples = [doc.examples[0], {
    id: 'poll',
    label: '查询任务',
    request: {
      method: 'GET',
      endpoint: 'https://studio.example.com/jobs/EXAMPLE_ID',
      headers: { Authorization: 'Bearer YOUR_STUDIO_KEY' },
      body: { kind: 'none' },
    },
    response: { status: 'pending' },
    response_note: '离线响应示例。',
  }]
  await openCatalog(page, [entry])
  const detail = await openDetail(page, 'Studio Images')
  await section(detail, '调用示例')
  const size = detail.getByRole('combobox', { name: '输出尺寸', exact: true })
  await size.click()
  await expect(page.getByRole('listbox').getByText('常用尺寸', { exact: true })).toBeVisible()
  await page.getByRole('option', { name: '自定义宽高…', exact: true }).click()
  await detail.getByRole('textbox', { name: '宽度（px）', exact: true }).fill('2048')
  await detail.getByRole('textbox', { name: '高度（px）', exact: true }).fill('1536')
  await expect(detail.locator('pre[aria-label="请求代码"]')).toContainText('"size": "2048x1536"')
  const scenario = detail.getByRole('combobox', { name: '示例场景', exact: true })
  await chooseOption(page, scenario, '查询任务')
  await expect(size).toHaveCount(0)
  await expect(detail.getByRole('textbox', { name: '宽度（px）', exact: true })).toHaveCount(0)
  await expect(detail.locator('pre[aria-label="请求代码"]')).toContainText('https://studio.example.com/jobs/EXAMPLE_ID')

  await chooseOption(page, scenario, '图片生成')
  await expect(size).toContainText('自定义宽高…')
  await expect(detail.getByRole('textbox', { name: '宽度（px）', exact: true })).toHaveValue('2048')
  await expect(detail.getByRole('textbox', { name: '高度（px）', exact: true })).toHaveValue('1536')
  await expect(detail.locator('pre[aria-label="请求代码"]')).toContainText('"size": "2048x1536"')
  await noHorizontalOverflow(page, detail)
  await page.screenshot({ path: testInfo.outputPath('plugin-custom-dimensions-restored.png'), animations: 'disabled' })
})

test('真实资料保留参数控件并可展开模型说明，客户端示例不注入请求去重键', async ({ page }) => {
  const client = fixture('client/recraft-images')
  const provider = fixture('provider/recraft-images')
  await openCatalog(page, [client, provider])
  const detail = await openDetail(page, 'Recraft')
  await section(detail, '调用示例')
  await expect(detail.locator('.m2-plugin-control-group')).toHaveCount(1)
  await expect(detail.locator('pre[aria-label="请求代码"]')).not.toContainText('Idempotency-Key')
  await expect(detail.getByText(/每次提交创建新平台任务/)).toHaveCount(0)
  const notes = detail.getByRole('button', { name: '参数说明', exact: true })
  await expect(notes).toHaveAttribute('aria-expanded', 'false')
  await notes.click()
  await expect(notes).toHaveAttribute('aria-expanded', 'true')
  await expect(detail.getByText(client.manifest.documentation!.models[0].notes![0], { exact: true })).toBeVisible()
  await noHorizontalOverflow(page, detail)
})

test('公共文档仅展示一次，官方执行器包保留协议身份并可管理精确版本', async ({ page }, testInfo) => {
  const client = fixture('client/openai-images')
  const provider = fixture('provider/openai-images')
  const common = { schema_version: 'v1' as const, summary: '统一发布的公共文档', audience: '平台与上游', overview: [{ name: '说明', value: '公共资料随包更新' }], models: [], operations: [], examples: [] }
  client.manifest.key.version = provider.manifest.key.version = '1.2.0'
  client.manifest.documentation = structuredClone(common)
  provider.manifest.documentation = structuredClone(common)
  client.package_id = provider.package_id = 'openai-images'
  client.execution_key = { kind: 'client', id: 'openai-images', version: '1.0.0' }
  provider.execution_key = { kind: 'provider', id: 'openai-images', version: '1.0.0' }
  await openCatalog(page, [fixture('client/openai-images'), fixture('provider/openai-images'), client, provider])
  await expect(page.getByRole('button', { name: rowButtonPattern('OpenAI Images') })).toHaveCount(1)
  await expect(page.getByRole('link', { name: '配置 OpenAI Images 渠道', exact: true })).toHaveAttribute('href', '/channels?new=1&plugin=openai-images&version=1.2.0')
  const detail = await openDetail(page, 'OpenAI Images')
  await expect(detail.getByRole('combobox', { name: '插件版本', exact: true })).toContainText('1.2.0 · 已发布')
  await expect(detail.getByText('统一发布的公共文档', { exact: true })).toBeVisible()
  await expect(detail.getByRole('combobox', { name: '文档用途', exact: true })).toHaveCount(0)
  await expect(detail.getByRole('button', { name: '管理插件', exact: true })).toBeVisible()
  await expect(detail.getByText('协议包', { exact: true })).toBeVisible()
  await expect(detail.getByText('随应用内置', { exact: true })).toHaveCount(0)
  await detail.getByRole('button', { name: '技术元数据', exact: true }).click()
  await expect(detail.locator('.m2-plugin-property').filter({ has: page.getByText('协议包 ID', { exact: true }) })).toContainText('openai-images')
  await expect(detail.locator('.m2-plugin-property').filter({ has: page.getByText('执行器版本', { exact: true }) })).toContainText('1.0.0')
  await noHorizontalOverflow(page, detail)
  await page.screenshot({ path: testInfo.outputPath('common-package-documentation.png'), animations: 'disabled' })
})

test('远程执行器包导入、编辑资料并另存版本时保留三份资料与精确引用', async ({ page }, testInfo) => {
  const revision = 'plugin-' + 'a'.repeat(64)
  const documentation = { schema_version: 'v1' as const, summary: '公共资料', audience: '所有用途', overview: [], models: [], operations: [], examples: [] }
  const client_documentation = { ...documentation, summary: '平台调用资料' }
  const provider_documentation = { ...documentation, summary: '上游接口资料' }
  const plugin = {
    id: 'openai-images', name: 'OpenAI Images', author: 'Media2AI', version: '1.2.0', description: '远程版本',
    client_definition: { revision, executor: { id: 'openai-images', version: '1.0.0' } },
    provider_definition: { revision, executor: { id: 'openai-images', version: '1.0.0' } },
    documentation, client_documentation, provider_documentation,
  }
  const release = { source_url: 'https://raw.githubusercontent.com/o/r/main/plugin.json', sha256: 'b'.repeat(64), plugin }
  const writes: Record<string, unknown>[] = []
  let saved: Record<string, unknown> | undefined
  let firstSave = true
  await openCatalog(page, [])
  await page.route('**/operator/v1/protocol-plugins**', async route => {
    const req = route.request()
    const path = new URL(req.url()).pathname
    if (path.endsWith('/preview')) return json(route, release)
    if (req.method() === 'GET') return json(route, { data: saved ? [saved] : [] })
    if (req.method() === 'PUT') {
      if (firstSave) {
        firstSave = false
        return route.fulfill({ status: 409, contentType: 'application/json', body: JSON.stringify({ error: { code: 'plugin_executor_unavailable', message: 'Executor unavailable', request_id: 'mock' } }) })
      }
      const body = req.postDataJSON()
      writes.push(body)
      const version = decodeURIComponent(path.split('/').at(-1)!)
      saved = { ...plugin, ...body, version, runtime_revision: revision, status: 'DRAFT', draft_version: 1, created_at: '2026-11-09T00:00:00Z', updated_at: '2026-11-09T00:00:00Z' }
      return json(route, saved)
    }
    if (path.endsWith('/publish')) {
      saved = { ...saved, status: 'PUBLISHED', published_at: '2026-11-09T00:00:00Z' }
      return json(route, saved)
    }
    throw new Error('Unexpected package request: ' + path)
  })
  await page.getByRole('button', { name: '工具菜单', exact: true }).click()
  await page.getByRole('menuitem', { name: '从 GitHub 文件导入', exact: true }).click()
  const importer = page.getByRole('dialog', { name: 'GitHub 导入', exact: true })
  await importer.getByLabel('GitHub 文件地址').fill(release.source_url)
  await importer.getByRole('button', { name: '读取并校验', exact: true }).click()
  await importer.getByRole('button', { name: '载入编辑器', exact: true }).click()
  let editor = page.getByRole('dialog', { name: '新增插件', exact: true })
  await editor.getByRole('button', { name: '插件资料', exact: true }).click()
  const field = editor.getByRole('textbox', { name: '模型目录、概览、接口文档和调用示例', exact: true })
  const type = editor.getByRole('combobox', { name: '资料类型', exact: true })
  await expect(field).toHaveValue(JSON.stringify(documentation, null, 2))
  await chooseOption(page, type, '平台调用文档')
  await expect(field).toHaveValue(JSON.stringify(client_documentation, null, 2))
  const changed = { ...client_documentation, summary: '编辑后的平台资料' }
  await field.fill(JSON.stringify(changed))
  await chooseOption(page, type, '上游接口文档')
  await expect(field).toHaveValue(JSON.stringify(provider_documentation, null, 2))
  await editor.getByRole('button', { name: '保存草稿', exact: true }).click()
  await expect(editor.getByRole('alert')).toContainText('请先升级 Media2API')
  await expect(field).toBeEditable()
  await expect(editor.getByRole('button', { name: '保存草稿', exact: true })).toBeEnabled()
  await expect(editor.getByText(/写入结果需要核实/)).toHaveCount(0)
  await noHorizontalOverflow(page, editor)
  await page.screenshot({ path: testInfo.outputPath('package-documentation-editor.png'), animations: 'disabled' })
  await editor.getByRole('button', { name: '保存草稿', exact: true }).click()
  await expect.poll(() => writes.length).toBe(1)
  expect(writes[0]).toMatchObject({ documentation, client_documentation: changed, provider_documentation, client_definition: plugin.client_definition, provider_definition: plugin.provider_definition })
  editor = page.getByRole('dialog', { name: 'OpenAI Images · 1.2.0', exact: true })
  await editor.getByRole('button', { name: '发布版本', exact: true }).click()
  await expect(editor.getByText(/沿用协议标准调用地址/)).toBeVisible()
  await expect(editor.getByText(/POST \/v1\/custom\//)).toHaveCount(0)
  await editor.getByRole('button', { name: '另存新版本', exact: true }).click()
  const copy = page.getByRole('alertdialog', { name: '另存新版本', exact: true })
  await copy.getByRole('textbox', { name: '新版本号', exact: true }).fill('1.3.0')
  await copy.getByRole('button', { name: '创建草稿', exact: true }).click()
  editor = page.getByRole('dialog', { name: '新版本草稿', exact: true })
  await editor.getByRole('button', { name: '保存草稿', exact: true }).click()
  await expect.poll(() => writes.length).toBe(2)
  expect(writes[1]).toMatchObject({ documentation, client_documentation: changed, provider_documentation, client_definition: plugin.client_definition, provider_definition: plugin.provider_definition })
})


for (const mode of ['executor', 'mapping'] as const) {
  test((mode === 'executor' ? '内置执行器协议包' : 'JSON 映射协议包') + '停用时准确说明对标准接口的影响', async ({ page }) => {
    const client = fixture('client/openai-images')
    const provider = fixture('provider/openai-images')
    const id = mode === 'executor' ? 'openai-images' : 'mapping-images'
    const name = mode === 'executor' ? 'OpenAI Images' : 'Mapping Images'
    const version = client.manifest.key.version
    const revision = 'plugin-' + 'c'.repeat(64)
    for (const entry of [client, provider]) {
      entry.package_id = id
      if (mode === 'mapping') {
        entry.origin = 'custom'
        entry.manifest.protocol_family = { id: 'custom/' + id, name, category: 'custom', author: 'Test' }
      }
    }
    let record = {
      id, name, author: 'Test', version, description: '', status: 'PUBLISHED', draft_version: 1, runtime_revision: revision,
      client_definition: mode === 'executor' ? { revision, executor: { id: 'openai-images', version } } : { ...starterClient, revision },
      provider_definition: mode === 'executor' ? { revision, executor: { id: 'openai-images', version } } : { ...starterProvider, revision },
      created_at: '2026-11-09T00:00:00Z', updated_at: '2026-11-09T00:00:00Z', published_at: '2026-11-09T00:00:00Z', retired_at: undefined as string | undefined,
    }
    let retireCalls = 0
    await openCatalog(page, [client, provider])
    await page.route('**/operator/v1/protocol-plugins**', async route => {
      if (route.request().method() === 'GET') return json(route, { data: [record] })
      expect(route.request().method()).toBe('POST')
      expect(new URL(route.request().url()).pathname).toBe('/operator/v1/protocol-plugins/' + id + '/versions/' + version + '/retire')
      expect(route.request().postDataJSON()).toEqual({ expected_version: 1 })
      retireCalls++
      record = { ...record, status: 'RETIRED', draft_version: 2, retired_at: '2026-11-09T00:00:00Z' }
      return json(route, record)
    })
    const detail = await openDetail(page, name)
    await detail.getByRole('button', { name: '管理插件', exact: true }).click()
    const editor = page.getByRole('dialog', { name: name + ' · ' + version, exact: true })
    await editor.getByRole('button', { name: '使用方式', exact: true }).click()
    const description = mode === 'executor' ? '不会卸载已部署的执行器或关闭协议标准接口' : '新渠道绑定和接口调用'
    await expect(editor.getByRole('region', { name: '插件使用方式', exact: true })).toContainText(description)
    await editor.getByRole('button', { name: '停用版本', exact: true }).click()
    const confirm = page.getByRole('alertdialog', { name: '停用此插件版本？', exact: true })
    await expect(confirm).toContainText(description)
    expect(retireCalls).toBe(0)
    await confirm.getByRole('button', { name: '停用版本', exact: true }).click()
    await expect.poll(() => retireCalls).toBe(1)
    await expect(editor.getByRole('status')).toContainText(mode === 'executor' ? '协议标准接口保持原状态' : '已有任务保留原版本')
    await expect(editor.getByRole('button', { name: '停用版本', exact: true })).toHaveCount(0)
    await noHorizontalOverflow(page, editor)
  })
}

test('切换参考模型动态过滤示例场景与接口说明，并渲染模型说明 Markdown 对照表', async ({ page }, testInfo) => {
  await openCatalog(page, [
    fixture('client/gemini-images'),
    fixture('provider/gemini-images'),
    fixture('client/openai-images'),
    fixture('provider/openai-images'),
  ])

  const geminiDetail = await openDetail(page, 'Gemini Images')
  await section(geminiDetail, '模型说明')
  await expect(geminiDetail.getByRole('heading', { name: 'Gemini 生图模型官方能力对照', exact: true })).toBeVisible()
  await expect(geminiDetail.getByRole('table')).toContainText('gemini-nano-banana-2.1')
  await expect(geminiDetail.getByRole('table')).toContainText('不支持 PDF 与视频输入')
  await noHorizontalOverflow(page, geminiDetail)
  await page.screenshot({ path: testInfo.outputPath('gemini-model-guide-markdown.png'), animations: 'disabled' })

  await section(geminiDetail, '调用示例')
  const geminiModel = geminiDetail.getByRole('combobox', { name: '参考模型', exact: true })
  const geminiScenario = geminiDetail.getByRole('combobox', { name: '示例场景', exact: true })
  await chooseOption(page, geminiScenario, 'PDF 文档生图')
  await expect(geminiDetail.locator('pre[aria-label="请求代码"]')).toContainText('application/pdf')

  // Switching to gemini-3-pro-image (Text + Image only) hides PDF/video scenarios and falls back to generation.
  await chooseOption(page, geminiModel, 'gemini-3-pro-image')
  await expect(geminiScenario).toContainText('图片生成')
  await geminiScenario.click()
  await expect(page.getByRole('option', { name: 'PDF 文档生图', exact: true })).toHaveCount(0)
  await expect(page.getByRole('option', { name: '视频理解生图', exact: true })).toHaveCount(0)
  await page.getByRole('option', { name: '多图参考', exact: true }).click()

  // Switching to gemini-3.1-flash-lite-image hides multi-reference but exposes PDF/video scenarios.
  await chooseOption(page, geminiModel, 'gemini-3.1-flash-lite-image')
  await expect(geminiScenario).toContainText('图片生成')
  await geminiScenario.click()
  await expect(page.getByRole('option', { name: '多图参考', exact: true })).toHaveCount(0)
  await expect(page.getByRole('option', { name: 'PDF 文档生图', exact: true })).toBeVisible()
  await page.getByRole('option', { name: 'PDF 文档生图', exact: true }).click()

  await section(geminiDetail, '接口文档')
  await geminiDetail.getByRole('group', { name: '接口操作', exact: true }).getByRole('button', { name: '图片编辑', exact: true }).click()
  await chooseOption(page, geminiDetail.getByRole('combobox', { name: '参考模型', exact: true }), 'gemini-3-pro-image')
  await expect(geminiDetail.getByRole('region', { name: '接口文档', exact: true })).toContainText('不支持 PDF 与视频输入')
  await geminiDetail.getByRole('button', { name: '关闭插件详情', exact: true }).click()

  // OpenAI Images: SVG & GIF scenarios appear on 2.6 and hide on 2.5 / 2; bold inline code renders without literal backticks.
  const openAIDetail = await openDetail(page, 'OpenAI Images')
  const initialBox = await openAIDetail.boundingBox()
  await section(openAIDetail, '模型说明')
  await expect(openAIDetail.getByRole('heading', { name: 'OpenAI GPT Image 模型官方能力对照', exact: true })).toBeVisible()
  await expect(openAIDetail.getByRole('table')).not.toContainText('`svg`')
  if ((page.viewportSize()?.width ?? 0) >= 1200 && initialBox) {
    await expect.poll(async () => (await openAIDetail.boundingBox())?.width ?? 0).toBeGreaterThan(initialBox.width + 150)
    await page.screenshot({ path: '../output/playwright/openai-guide-wide.png', animations: 'disabled' })
    await openAIDetail.getByRole('button', { name: '放大宽屏阅读', exact: true }).click()
    await expect.poll(async () => (await openAIDetail.boundingBox())?.width ?? 0).toBeGreaterThan(1200)
    await openAIDetail.getByRole('button', { name: '收起宽屏视图', exact: true }).click()
  }
  await noHorizontalOverflow(page, openAIDetail)

  await section(openAIDetail, '调用示例')
  const openAIModel = openAIDetail.getByRole('combobox', { name: '参考模型', exact: true })
  const openAIScenario = openAIDetail.getByRole('combobox', { name: '示例场景', exact: true })
  await chooseOption(page, openAIScenario, 'SVG 矢量生图')
  await expect(openAIDetail.locator('pre[aria-label="请求代码"]')).toContainText('"output_format": "svg"')
  await chooseOption(page, openAIModel, 'gpt-image-2.5-sunburst')
  await expect(openAIScenario).toContainText('图片生成')
  await openAIScenario.click()
  await expect(page.getByRole('option', { name: 'SVG 矢量生图', exact: true })).toHaveCount(0)
  await expect(page.getByRole('option', { name: 'GIF 动图生成', exact: true })).toHaveCount(0)
  await page.keyboard.press('Escape')
  await noHorizontalOverflow(page, openAIDetail)
})
