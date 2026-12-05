import { statisticsBuckets } from './channel-statistics-fixture'
import { expect, test, type Locator, type Page, type Route } from '@playwright/test'
import { chooseOption } from './select-helpers'
import type { components } from '../src/shared/api/generated'

// Every management request is fulfilled here; these tests never call an upstream.
const token = 'browser-test-only-operator-token-000000000000'
const tenantID = 'ten_01ARZ3NDEKTSV4RRFFQ69G5FAV'
const channelID = 'chn_01ARZ3NDEKTSV4RRFFQ69G5FAX'
const now = '2026-09-25T00:00:00Z'
const channel = { id: channelID, tenant_id: tenantID, name: '规则验收渠道', protocol: 'OPENAI', adapter_revision: 'openai-images-v1', status: 'ACTIVE', config_version: 1, base_url: 'https://upstream.example/v1', priority: 0, weight: 1, max_remote_operations: 20, created_at: now, updated_at: now }
const plugin = { manifest: { key: { kind: 'provider', id: 'openai', version: 'images/v1' }, api_version: 'v1', schema_version: 'v1', name: 'OpenAI 图片', capabilities: ['image.generate'], lifecycle: 'published' }, origin: 'builtin', routes: [], provider_binding: { protocol: 'OPENAI', adapter_revision: channel.adapter_revision } }
type Write = components['schemas']['SaveChannelPolicy']

async function json(route: Route, value: unknown, status = 200) {
  await route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(value) })
}

async function mockRules(page: Page, options: { delaySave?: boolean; startOnRules?: boolean; conflictSave?: boolean; conflictSaveAt?: number; settingsFailures?: number; systemStorage?: 'LOCAL' | 'PROFILE'; saveMode?: 'ON_DEMAND' | 'MANAGED'; initialMedia?: components['schemas']['ChannelMediaPolicy'] } = {}) {
  const writes: Write[] = []
  const reads: string[] = []
  const unexpected: string[] = []
  let policy: components['schemas']['ChannelPolicy'] = {
    version: 1,
    policy: { media: options.initialMedia ?? {}, request: {}, errors: {} },
    image_rules: { version: 1, rules: [] },
    response_rules: { version: 1, rules: { mode: 'plugin', success_codes: '', failure_codes: '' } },
  }
  let pendingSave: Route | undefined
  let conflicts = options.conflictSave || options.conflictSaveAt ? 1 : 0
  let settingsFailures = options.settingsFailures ?? 0
  const rulesPath = `/operator/v1/tenants/${tenantID}/channels/${channelID}/policy`
  async function completeSave(route: Route) {
    const body = route.request().postDataJSON() as Write
    expect(body.expected_version).toBe(policy.version)
    if (body.image_rules) expect(body.expected_image_rules_version).toBe(policy.image_rules.version)
    if (body.response_rules) expect(body.expected_response_rules_version).toBe(policy.response_rules.version)
    policy = {
      version: Number(policy.version) + 1,
      policy: {
        media: body.media ?? policy.policy.media,
        request: body.request ?? policy.policy.request,
        errors: body.errors ?? policy.policy.errors,
      },
      image_rules: body.image_rules ? { version: Number(policy.image_rules.version) + 1, rules: body.image_rules } : policy.image_rules,
      response_rules: body.response_rules ? { version: Number(policy.response_rules.version) + 1, rules: body.response_rules } : policy.response_rules,
    }
    await json(route, policy)
  }
  await page.route('**/operator/v1/**', async route => {
    const request = route.request()
    const path = new URL(request.url()).pathname
    const method = request.method()
    expect(request.headers().authorization).toBe(`Bearer ${token}`)
    if (method === 'GET' && path === '/operator/v1/tenants') return json(route, { object: 'list', data: [{ id: tenantID, name: '本地规则验收', status: 'ACTIVE', created_at: now, updated_at: now }] })
    if (method === 'GET' && path === '/operator/v1/plugins') return json(route, { data: [plugin], snapshot_id: 'rules-test', scope: 'operator_process' })
    if (method === 'GET' && path === '/operator/v1/system/update-status') return json(route, { current_version: '1.0.0', latest_version: '1.0.0', update_available: false, release_url: 'https://example.test/releases/1.0.0', release_notes: '', published_at: null, status: 'CURRENT' })
    if (method === 'GET' && path === '/operator/v1/system/update') return json(route, { supported: true, phase: 'IDLE', current_version: '1.0.0', target_version: '', error_code: '', updated_at: now })
    if (method === 'GET' && path === '/operator/v1/system-settings') {
      if (settingsFailures-- > 0) return json(route, { error: { code: 'unavailable', message: '系统设置暂不可用。' } }, 503)
      return json(route, { storage_mode: options.systemStorage ?? 'PROFILE', output_save_mode: options.saveMode ?? 'ON_DEMAND', output_retention_hours: 24, storage_profiles: [{ id: 'oss-1', name: '生产 OSS' }], default_storage_profile_id: options.systemStorage === 'LOCAL' ? null : 'oss-1' })
    }
    if (method === 'GET' && path.endsWith('/channels')) return json(route, { object: 'list', data: [channel] })
    if (method === 'GET' && path.endsWith('/channels/runtime')) return json(route, { data: [{ channel_id: channelID, in_flight: 0, limit: 32, available: 32, captured_at: now }] })
    if (method === 'GET' && path.endsWith('/channels/statistics')) return json(route, { from: '2026-09-24T00:00:00Z', to: now, data: [{ channel_id: channelID, succeeded: 0, failed: 0, buckets: statisticsBuckets('2026-09-24T00:00:00Z') }] })
    if (method === 'GET' && path.endsWith('/credentials')) return json(route, { error: { code: 'not_found', message: 'No Key' } }, 404)
    if (method === 'GET' && path.endsWith(`/channels/${channelID}/models`)) return json(route, { object: 'list', data: [] })
    if (method === 'GET' && path === rulesPath) { reads.push(path); return json(route, policy) }
    if (method === 'PUT' && path === rulesPath) {
      writes.push(request.postDataJSON() as Write)
      if (conflicts && (!options.conflictSaveAt || writes.length === options.conflictSaveAt)) {
        conflicts--
        policy = { ...policy, version: Number(policy.version) + 1, image_rules: { version: Number(policy.image_rules.version) + 1, rules: [{ path: 'generation.negative_prompt', action: 'default', value: '服务器已有规则' }] } }
        return json(route, { error: { code: 'version_conflict', message: '规则版本已更新，请重新读取核对。' } }, 409)
      }
      if (options.delaySave) { pendingSave = route; return }
      return completeSave(route)
    }
    unexpected.push(`${method} ${path}`)
    return json(route, { error: { code: 'unexpected_test_request', message: `${method} ${path}` } }, 500)
  })
  await page.goto(`/channels?channel=${channelID}${options.startOnRules === false ? '' : '&tab=rules'}`)
  await page.getByLabel('管理令牌', { exact: true }).fill(token)
  await page.getByRole('button', { name: '登录', exact: true }).click()
  await expect(page.getByRole('dialog', { name: channel.name, exact: true })).toBeVisible()
  if (options.startOnRules !== false) await expect(page.getByRole('region', { name: '渠道请求规则', exact: true })).toBeVisible()
  return { reads, writes, unexpected, releaseSave: async () => { if (!pendingSave) throw new Error('No pending mock save'); await completeSave(pendingSave) } }
}

async function ruleEditor(page: Page) {
  const editor = page.getByRole('dialog', { name: channel.name, exact: true })
  await expect(editor).toBeVisible()
  await expect(page.getByRole('dialog')).toHaveCount(1)
  await expect(editor.getByRole('button', { name: '编辑规则', exact: true })).toHaveCount(0)
  return editor
}
async function reopen(page: Page, tab = '请求规则') {
  await page.getByRole('button', { name: channel.name, exact: true }).click()
  const editor = await ruleEditor(page)
  await editor.getByRole('button', { name: tab, exact: true }).click()
  return editor
}
async function saveSettings(page: Page, reopenTab?: string) {
  const editor = await ruleEditor(page)
  await editor.getByRole('button', { name: '保存设置', exact: true }).click()
  await expect(editor).toBeHidden()
  await expect(page).toHaveURL(/\/channels$/)
  if (reopenTab) await reopen(page, reopenTab)
}

async function expectUsableFooter(editor: Locator) {
  const layout = await editor.evaluate(sheet => {
    const body = sheet.querySelector<HTMLElement>(':scope > .m2-modal-body')!
    const footer = sheet.querySelector<HTMLElement>(':scope > .m2-modal-foot')!
    const bodyBounds = body.getBoundingClientRect()
    const footerBounds = footer.getBoundingClientRect()
    return { pageFits: document.documentElement.scrollWidth <= innerWidth + 1, bodyFits: body.scrollWidth <= body.clientWidth + 1, footerFits: footerBounds.left >= 0 && footerBounds.right <= innerWidth + 1 && footerBounds.bottom <= innerHeight + 1, separateFromBody: bodyBounds.bottom <= footerBounds.top + 1 }
  })
  expect(layout).toEqual({ pageFits: true, bodyFits: true, footerFits: true, separateFromBody: true })
  await expect(editor.locator(':scope > .m2-modal-foot').getByRole('button', { name: '保存设置', exact: true })).toBeVisible()
}

test('规则统一底栏保存后关闭，预设操作不提交且等待保存期间禁止重复操作', async ({ page }, info) => {
  const state = await mockRules(page, { delaySave: true })
  await expect(page.getByText('未设置参数规则', { exact: true })).toBeVisible()
  await expect(page.getByLabel('请求 JSON', { exact: true })).toHaveCount(0)
  await page.screenshot({ path: `../output/playwright/channel-rules-open-${info.project.name}.png`, animations: 'disabled' })
  const editor = await ruleEditor(page)
  await editor.getByRole('button', { name: '添加规则', exact: true }).click()
  await chooseOption(page, editor.getByRole('combobox', { name: '尺寸与比例处理方式', exact: true }), '强制覆盖')
  await chooseOption(page, editor.getByRole('combobox', { name: '图片比例', exact: true }), '16:9')
  await chooseOption(page, editor.getByRole('combobox', { name: '图片分辨率', exact: true }), '2K')
  await page.screenshot({ path: `../output/playwright/channel-rules-filled-${info.project.name}.png`, animations: 'disabled' })
  expect(state.writes).toHaveLength(0)
  await expectUsableFooter(editor)
  await editor.getByRole('button', { name: '保存设置', exact: true }).click()
  await expect.poll(() => state.writes.length).toBe(1)
  await expect(editor.getByRole('button', { name: '保存中…', exact: true })).toBeDisabled()
  await expect(editor.getByRole('button', { name: '取消', exact: true })).toBeDisabled()
  await expect(editor.getByRole('button', { name: '关闭', exact: true })).toBeDisabled()
  await expect(editor.getByRole('button', { name: '基本设置', exact: true })).toBeDisabled()
  await expect(editor.getByRole('button', { name: '渠道模型', exact: true })).toBeDisabled()
  expect(state.writes[0]).toMatchObject({ expected_version: 1, expected_image_rules_version: 1, image_rules: [{ path: 'output.geometry', action: 'set', value: { mode: 'constrained', ratio_label: { value: '16:9' }, resolution: { value: '2K' } } }] })
  await state.releaseSave()
  await expect(editor).toBeHidden()
  await expect(page).toHaveURL(/\/channels$/)
  expect(state.unexpected).toEqual([])
})

test('规则页关闭始终关闭渠道抽屉，草稿确认可继续填写或放弃', async ({ page }, info) => {
  const state = await mockRules(page)
  let editor = await ruleEditor(page)
  await editor.getByRole('button', { name: '关闭', exact: true }).click()
  await expect(page.getByRole('dialog')).toHaveCount(0)
  await expect(page.getByRole('alertdialog', { name: '放弃未保存的内容？', exact: true })).toHaveCount(0)
  await page.getByRole('button', { name: channel.name, exact: true }).click()
  await page.getByRole('button', { name: '请求规则', exact: true }).click()
  editor = await ruleEditor(page)
  await editor.getByRole('button', { name: '添加规则', exact: true }).click()
  await chooseOption(page, editor.getByRole('combobox', { name: '第 1 条规则参数', exact: true }), '反向提示词')
  await editor.getByLabel('反向提示词值', { exact: true }).fill('避免模糊')
  await editor.getByRole('button', { name: '关闭', exact: true }).click()
  const confirm = page.getByRole('alertdialog', { name: '放弃未保存的内容？', exact: true })
  await expect(confirm).toBeVisible()
  await expect(confirm.getByRole('button', { name: '继续填写', exact: true })).toBeFocused()
  expect(await confirm.evaluate(element => element.closest('.m2-sheet') === null)).toBe(true)
  await page.screenshot({ path: `../output/playwright/feedback-confirm-${info.project.name}.png`, animations: 'disabled' })
  await page.keyboard.press('Tab')
  await expect(confirm.getByRole('button', { name: '放弃更改', exact: true })).toBeFocused()
  await page.keyboard.press('Tab')
  await expect(confirm.getByRole('button', { name: '继续填写', exact: true })).toBeFocused()
  await page.mouse.click(10, 10)
  await expect(confirm).toBeVisible()
  await page.keyboard.press('Escape')
  await expect(confirm).toBeHidden()
  await expect(editor.getByRole('button', { name: '关闭', exact: true })).toBeFocused()
  await expect(editor.getByLabel('反向提示词值', { exact: true })).toHaveValue('避免模糊')
  await editor.getByRole('button', { name: '关闭', exact: true }).click()
  await confirm.getByRole('button', { name: '继续填写', exact: true }).click()
  await expect(editor.getByLabel('反向提示词值', { exact: true })).toHaveValue('避免模糊')
  await expectUsableFooter(editor)
  await editor.getByRole('button', { name: '关闭', exact: true }).click()
  await confirm.getByRole('button', { name: '放弃更改', exact: true }).click()
  await expect(page.getByRole('dialog')).toHaveCount(0)
  await page.getByRole('button', { name: channel.name, exact: true }).click()
  await page.getByRole('button', { name: '请求规则', exact: true }).click()
  editor = await ruleEditor(page)
  await expect(editor.getByText('未设置参数规则', { exact: true })).toBeVisible()
  expect(state.writes).toHaveLength(0)
  expect(state.unexpected).toEqual([])
})

test('规则长表单滚动时底栏始终可用且手机无横向溢出', async ({ page }, info) => {
  const state = await mockRules(page)
  const editor = await ruleEditor(page)
  await editor.getByRole('button', { name: '添加规则', exact: true }).click()
  await chooseOption(page, editor.getByRole('combobox', { name: '尺寸与比例处理方式', exact: true }), '强制覆盖')
  await editor.getByRole('button', { name: 'JSON', exact: true }).click()
  const jsonInput = editor.getByLabel('参数规则 JSON', { exact: true })
  await expect(jsonInput).toBeVisible()
  await jsonInput.focus()
  await expectUsableFooter(editor)
  const body = editor.locator(':scope > .m2-modal-body')
  const footer = editor.locator(':scope > .m2-modal-foot')
  const before = await footer.boundingBox()
  await body.evaluate(element => { element.scrollTop = element.scrollHeight })
  await expectUsableFooter(editor)
  const after = await footer.boundingBox()
  expect(after?.y).toBe(before?.y)
  await page.screenshot({ path: `../output/playwright/channel-rules-footer-${info.project.name}.png`, animations: 'disabled' })
  expect(state.writes).toHaveLength(0)
  expect(state.unexpected).toEqual([])
})

test('规则首次进入才加载，切换标签保留草稿且始终使用同一个底栏', async ({ page }) => {
  const state = await mockRules(page, { startOnRules: false })
  const editor = await ruleEditor(page)
  expect(state.reads).toHaveLength(0)
  await expect(editor.getByRole('button', { name: '保存设置', exact: true })).toBeVisible()
  await editor.getByRole('button', { name: '请求规则', exact: true }).click()
  await expect(editor.getByRole('button', { name: '添加规则', exact: true })).toBeVisible()
  expect(state.reads).toHaveLength(1)
  await editor.getByRole('button', { name: '添加规则', exact: true }).click()
  await chooseOption(page, editor.getByRole('combobox', { name: '第 1 条规则参数', exact: true }), '反向提示词')
  await editor.getByLabel('反向提示词值', { exact: true }).fill('切换后保留的草稿')

  await editor.getByRole('button', { name: '基本设置', exact: true }).click()
  await expect(editor.getByRole('button', { name: '保存设置', exact: true })).toBeVisible()
  await expect(editor.locator(':scope > .m2-modal-foot').getByRole('button')).toHaveCount(2)
  await editor.getByRole('button', { name: '渠道模型', exact: true }).click()
  await expect(editor.getByRole('button', { name: '保存设置', exact: true })).toBeEnabled()
  await expect(editor.locator(':scope > .m2-modal-foot').getByRole('button')).toHaveCount(2)
  await editor.getByRole('button', { name: '请求规则', exact: true }).click()
  await expect(editor.getByLabel('反向提示词值', { exact: true })).toHaveValue('切换后保留的草稿')
  await expect(editor.getByRole('button', { name: '保存设置', exact: true })).toBeEnabled()
  expect(state.reads).toHaveLength(1)
  await editor.getByRole('button', { name: '取消', exact: true }).click()
  await page.getByRole('alertdialog', { name: '放弃未保存的内容？', exact: true }).getByRole('button', { name: '放弃更改', exact: true }).click()
  await expect(editor).toBeHidden()
  await reopen(page)
  await expect(editor.getByText('未设置参数规则', { exact: true })).toBeVisible()
  await expect(editor.getByRole('button', { name: '保存设置', exact: true })).toBeDisabled()
  expect(state.writes).toHaveLength(0)
  expect(state.unexpected).toEqual([])
})

test('规则版本冲突保留草稿并在核对后使用最新版本保存', async ({ page }) => {
  const state = await mockRules(page, { conflictSave: true })
  const editor = await ruleEditor(page)
  await editor.getByRole('button', { name: '添加规则', exact: true }).click()
  await chooseOption(page, editor.getByRole('combobox', { name: '第 1 条规则参数', exact: true }), '反向提示词')
  await editor.getByLabel('反向提示词值', { exact: true }).fill('我的规则')
  await editor.getByRole('button', { name: '保存设置', exact: true }).click()
  await expect(editor.getByText('规则版本已更新，请重新读取核对。', { exact: true })).toBeVisible()
  await expect(editor.getByLabel('反向提示词值', { exact: true })).toHaveValue('我的规则')
  await expect(editor.getByRole('button', { name: '保存设置', exact: true })).toBeDisabled()
  await editor.getByRole('button', { name: '重新读取（替换此页草稿）', exact: true }).click()
  await expect(editor.getByLabel('反向提示词值', { exact: true })).toHaveValue('服务器已有规则')
  await editor.getByLabel('反向提示词值', { exact: true }).fill('核对后的规则')
  await saveSettings(page)
  expect(state.writes.map(write => write.expected_version)).toEqual([1, 2])
  expect(state.writes[1].image_rules).toEqual([{ path: 'generation.negative_prompt', action: 'default', value: '核对后的规则' }])
  expect(state.unexpected).toEqual([])
})


test('表单和 JSON 共用草稿和工具栏，非法 JSON 不提交，删除规则持久化', async ({ page }, info) => {
  const state = await mockRules(page)
  const editor = await ruleEditor(page)
  await editor.getByRole('button', { name: '添加规则', exact: true }).click()
  await expect(editor.getByRole('combobox', { name: '尺寸与比例处理方式', exact: true })).toContainText('未传时补入')
  await chooseOption(page, editor.getByRole('combobox', { name: '图片比例', exact: true }), '16:9')
  await editor.getByRole('button', { name: 'JSON', exact: true }).click()
  const input = editor.getByLabel('参数规则 JSON', { exact: true })
  const original = await input.inputValue()
  expect(JSON.parse(original)[0].value.ratio_label.value).toBe('16:9')
  const modeControl = editor.getByLabel('规则编辑方式', { exact: true })
  const addButton = editor.getByRole('button', { name: '添加规则', exact: true })
  await expect(addButton).toBeVisible()
  const modeBounds = (await modeControl.boundingBox())!
  const addBounds = (await addButton.boundingBox())!
  expect(modeBounds.x + modeBounds.width).toBeLessThan(addBounds.x)
  expect(Math.abs(modeBounds.y + modeBounds.height / 2 - addBounds.y - addBounds.height / 2)).toBeLessThan(1)
  await input.fill('{')
  await addButton.click()
  await expect(editor.getByRole('alert')).toContainText('JSON 格式不正确，请修改后添加规则')
  await expect(input).toHaveValue('{')
  expect(state.writes).toHaveLength(0)
  await editor.getByRole('button', { name: '表单', exact: true }).click()
  await expect(editor.getByRole('alert')).toContainText('JSON 格式不正确')
  await expect(input).toHaveValue('{')
  await editor.getByRole('button', { name: '保存设置', exact: true }).click()
  expect(state.writes).toHaveLength(0)
  await input.fill(original)
  await addButton.click()
  const added = JSON.parse(await input.inputValue())
  expect(added[0]).toEqual(JSON.parse(original)[0])
  expect(added[1].path).toBe('generation.negative_prompt')
  expect(state.writes).toHaveLength(0)
  await editor.getByRole('button', { name: '表单', exact: true }).click()
  await expect(editor.getByRole('combobox', { name: '图片比例', exact: true })).toContainText('16:9')
  await editor.getByRole('button', { name: '删除反向提示词规则', exact: true }).click()
  await expectUsableFooter(editor)
  await page.screenshot({ path: `../output/playwright/channel-rule-toolbar-${info.project.name}.png`, animations: 'disabled' })
  await saveSettings(page, '请求规则')
  expect(state.writes[0].image_rules![0].action).toBe('default')
  await chooseOption(page, editor.getByRole('combobox', { name: '尺寸与比例处理方式', exact: true }), '移除参数')
  await expect(editor.getByRole('combobox', { name: '图片比例', exact: true })).toHaveCount(0)
  await editor.getByRole('button', { name: 'JSON', exact: true }).click()
  expect(JSON.parse(await input.inputValue())).toEqual([{ path: 'output.geometry', action: 'remove' }])
  await saveSettings(page, '请求规则')
  expect(state.writes[1].image_rules).toEqual([{ path: 'output.geometry', action: 'remove' }])
  await editor.getByRole('button', { name: '删除尺寸与比例规则', exact: true }).click()
  await expect(editor.getByText('未设置参数规则', { exact: true })).toBeVisible()
  await saveSettings(page)
  await expect.poll(() => state.writes.length).toBe(3)
  expect(state.writes[2].image_rules).toEqual([])
  expect(state.unexpected).toEqual([])
})

test('统一保存媒体与请求规则草稿，顺序推进版本且全部成功后关闭', async ({ page }, info) => {
  const state = await mockRules(page)
  const editor = await ruleEditor(page)
  await editor.getByRole('switch', { name: '同协议参数透传', exact: true }).click()
  await editor.getByRole('button', { name: '媒体处理', exact: true }).click()
  const media = editor.getByRole('region', { name: '渠道媒体处理', exact: true })
  await expect(media.getByRole('switch', { name: '参考图转换', exact: true })).toHaveCount(0)
  const referenceTransport = media.getByRole('combobox', { name: '参考图发送方式', exact: true })
  await expect(referenceTransport).toHaveCount(0)
  await expect(media.getByText('参考图处理', { exact: true })).toHaveCount(0)
  await chooseOption(page, media.getByRole('combobox', { name: '响应格式处理', exact: true }), '遵循协议原生')
  await chooseOption(page, media.getByRole('combobox', { name: '图片格式处理', exact: true }), '跟随上游原生')
  await chooseOption(page, media.getByRole('combobox', { name: '结果存储', exact: true }), '云存储')
  await expect(media.getByText('系统当前使用按需。', { exact: true })).toBeVisible()
  await saveSettings(page)
  expect(state.writes).toHaveLength(2)
  expect(state.writes[0]).toEqual({ expected_version: 1, media: { response_format_mode: 'NATIVE', output_format_mode: 'NATIVE', storage: 'S3' } })
  expect(state.writes[1]).toMatchObject({ expected_version: 2, request: { passthrough: true }, image_rules: [], expected_image_rules_version: 1 })
  expect(state.writes[1].media).toBeUndefined()
  await reopen(page)
  await expect(editor.getByRole('switch', { name: '同协议参数透传', exact: true })).toBeChecked()
  await expect(editor.getByRole('button', { name: '保存设置', exact: true })).toBeDisabled()
  await editor.getByRole('button', { name: '媒体处理', exact: true }).click()
  await expect(media.getByRole('combobox', { name: '响应格式处理', exact: true })).toContainText('遵循协议原生')
  await expect(referenceTransport).toHaveCount(0)
  await expectUsableFooter(editor)
  await page.screenshot({ path: `../output/playwright/channel-media-${info.project.name}.png`, animations: 'disabled' })
  expect(state.unexpected).toEqual([])
})

test('保存前校验隐藏标签，任意草稿无效时零写入并定位出错标签', async ({ page }) => {
  const state = await mockRules(page)
  const editor = await ruleEditor(page)
  await editor.getByRole('button', { name: 'JSON', exact: true }).click()
  await editor.getByLabel('参数规则 JSON', { exact: true }).fill('{')
  await editor.getByRole('button', { name: '媒体处理', exact: true }).click()
  await chooseOption(page, editor.getByRole('combobox', { name: '响应格式处理', exact: true }), '遵循协议原生')
  await editor.getByRole('button', { name: '保存设置', exact: true }).click()
  await expect(editor).toBeVisible()
  await expect(editor.getByRole('region', { name: '渠道请求规则', exact: true })).toBeVisible()
  await expect(editor.getByRole('alert')).toContainText('JSON 格式不正确')
  await expect(editor.getByLabel('参数规则 JSON', { exact: true })).toHaveValue('{')
  expect(state.writes).toHaveLength(0)
  await editor.getByRole('button', { name: '媒体处理', exact: true }).click()
  await expect(editor.getByRole('combobox', { name: '响应格式处理', exact: true })).toContainText('遵循协议原生')
  expect(state.unexpected).toEqual([])
})

test('多个标签部分成功后冲突保留抽屉，恢复后不重复保存已成功标签', async ({ page }) => {
  const state = await mockRules(page, { conflictSaveAt: 2 })
  const editor = await ruleEditor(page)
  await editor.getByRole('button', { name: '添加规则', exact: true }).click()
  await chooseOption(page, editor.getByRole('combobox', { name: '第 1 条规则参数', exact: true }), '反向提示词')
  await editor.getByLabel('反向提示词值', { exact: true }).fill('仍需保存的规则')
  await editor.getByRole('button', { name: '媒体处理', exact: true }).click()
  await chooseOption(page, editor.getByRole('combobox', { name: '响应格式处理', exact: true }), '遵循协议原生')
  await editor.getByRole('button', { name: '保存设置', exact: true }).click()
  await expect(editor.getByRole('region', { name: '渠道请求规则', exact: true })).toBeVisible()
  await expect(editor.getByRole('alert')).toContainText('规则版本已更新，请重新读取核对。')
  await expect(editor.getByLabel('反向提示词值', { exact: true })).toHaveValue('仍需保存的规则')
  await expect(editor.getByRole('button', { name: '保存设置', exact: true })).toBeDisabled()
  expect(state.writes.map(write => write.expected_version)).toEqual([1, 2])
  expect(state.writes[0].media).toEqual({ response_format_mode: 'NATIVE' })
  await editor.getByRole('button', { name: '重新读取（替换此页草稿）', exact: true }).click()
  await expect(editor.getByLabel('反向提示词值', { exact: true })).toHaveValue('服务器已有规则')
  await editor.getByLabel('反向提示词值', { exact: true }).fill('核对后继续保存')
  await saveSettings(page)
  expect(state.writes.map(write => write.expected_version)).toEqual([1, 2, 3])
  expect(state.writes[2].media).toBeUndefined()
  expect(state.writes[2].image_rules).toEqual([{ path: 'generation.negative_prompt', action: 'default', value: '核对后继续保存' }])
  expect(state.unexpected).toEqual([])
})

test('渠道未覆盖保存方式时显示全局保存方式和存储位置', async ({ page }) => {
  const state = await mockRules(page, { saveMode: 'MANAGED' })
  const editor = await ruleEditor(page)
  await editor.getByRole('button', { name: '媒体处理', exact: true }).click()
  const media = editor.getByRole('region', { name: '渠道媒体处理', exact: true })
  await expect(media.getByText('系统当前使用云存储。', { exact: true })).toBeVisible()
  await expect(media.getByText('系统当前使用保存每张图片。', { exact: true })).toBeVisible()
  await expect(media.getByRole('switch', { name: '云存储失败回退本地', exact: true })).toHaveCount(0)
  await expect(editor.getByRole('button', { name: '保存设置', exact: true })).toBeDisabled()
  expect(state.writes).toHaveLength(0)
  expect(state.unexpected).toEqual([])
})

test('本地处理策略可保存，重新打开保留选择和请求语义', async ({ page }) => {
  const state = await mockRules(page)
  const editor = await ruleEditor(page)
  await editor.getByRole('button', { name: '媒体处理', exact: true }).click()
  const media = editor.getByRole('region', { name: '渠道媒体处理', exact: true })
  await chooseOption(page, media.getByRole('combobox', { name: '图片格式处理', exact: true }), 'Media2API 本地处理')
  await chooseOption(page, media.getByRole('combobox', { name: '响应格式处理', exact: true }), 'Media2API 本地处理')
  await saveSettings(page)
  expect(state.writes[0]).toEqual({ expected_version: 1, media: { output_format_mode: 'LOCAL', response_format_mode: 'LOCAL' } })
  await reopen(page, '媒体处理')
  await expect(media.getByRole('combobox', { name: '图片格式处理', exact: true })).toContainText('Media2API 本地处理')
  await expect(media.getByRole('combobox', { name: '响应格式处理', exact: true })).toContainText('Media2API 本地处理')
  await expect(editor.getByRole('button', { name: '保存设置', exact: true })).toBeDisabled()
  expect(state.writes).toHaveLength(1)
  expect(state.unexpected).toEqual([])
})

test('系统默认值读取失败不展示猜测的开关状态，重试后恢复操作', async ({ page }) => {
  const state = await mockRules(page, { settingsFailures: 1 })
  const editor = await ruleEditor(page)
  await editor.getByRole('button', { name: '媒体处理', exact: true }).click()
  const media = editor.getByRole('region', { name: '渠道媒体处理', exact: true })
  await expect(media.getByRole('alert')).toContainText('未能读取系统参数默认值')
  await expect(media.getByRole('switch', { name: '云存储失败回退本地', exact: true })).toHaveCount(0)
  await media.getByRole('button', { name: '重新读取', exact: true }).click()
  await expect(media.getByText('系统当前使用云存储。', { exact: true })).toBeVisible()
  await expect(media.getByText('系统当前使用按需。', { exact: true })).toBeVisible()
  await expect(media.getByRole('alert')).toHaveCount(0)
  await expect(editor.getByRole('button', { name: '保存设置', exact: true })).toBeDisabled()
  expect(state.writes).toHaveLength(0)
  expect(state.unexpected).toEqual([])
})

for (const mode of ['LOCAL', 'PROFILE'] as const) test(`系统存储为 ${mode} 时显示实际默认存储`, async ({ page }) => {
  const state = await mockRules(page, { systemStorage: mode })
  const editor = await ruleEditor(page)
  await editor.getByRole('button', { name: '媒体处理', exact: true }).click()
  const media = editor.getByRole('region', { name: '渠道媒体处理', exact: true })
  await expect(media.getByText(mode === 'PROFILE' ? '系统当前使用云存储。' : '系统当前使用本地存储。', { exact: true })).toBeVisible()
  await expect(editor.getByRole('button', { name: '保存设置', exact: true })).toBeDisabled()
  expect(state.writes).toHaveLength(0)
  expect(state.unexpected).toEqual([])
})

test('系统默认本地时渠道可以选择具体云配置', async ({ page }) => {
  const state = await mockRules(page, { systemStorage: 'LOCAL' })
  const editor = await ruleEditor(page)
  await editor.getByRole('button', { name: '媒体处理', exact: true }).click()
  const media = editor.getByRole('region', { name: '渠道媒体处理', exact: true })
  const storage = media.getByRole('combobox', { name: '结果存储', exact: true })
  await expect(media.getByText('系统当前使用本地存储。', { exact: true })).toBeVisible()
  await chooseOption(page, storage, '生产 OSS')
  await expect(storage).toHaveText('生产 OSS')
  await saveSettings(page)
  expect(state.writes[0].media).toEqual({ storage: 'S3', storage_profile_id: 'oss-1' })
  expect(state.unexpected).toEqual([])
})

test('渠道按需、永久保留和跟随系统是独立选择', async ({ page }) => {
  const state = await mockRules(page, { systemStorage: 'LOCAL', saveMode: 'ON_DEMAND' })
  const editor = await ruleEditor(page)
  await editor.getByRole('button', { name: '媒体处理', exact: true }).click()
  const mode = editor.getByRole('combobox', { name: '保存方式', exact: true })
  const hours = editor.getByRole('spinbutton', { name: '图片保留时间（小时）', exact: true })
  await expect(editor.getByText('系统当前使用按需。', { exact: true })).toBeVisible()
  await chooseOption(page, mode, '保存每张图片')
  await expect(hours).toHaveAttribute('placeholder', '24')
  await hours.fill('0')
  await chooseOption(page, editor.getByRole('combobox', { name: '结果存储', exact: true }), '生产 OSS')
  await saveSettings(page, '媒体处理')
  expect(state.writes[0].media).toEqual({ output_save_mode: 'MANAGED', output_retention_hours: 0, storage: 'S3', storage_profile_id: 'oss-1' })
  await expect(hours).toHaveValue('0')
  await chooseOption(page, mode, '按需')
  await expect(hours).toHaveValue('0')
  await saveSettings(page, '媒体处理')
  expect(state.writes[1].media).toEqual({ output_save_mode: 'ON_DEMAND', output_retention_hours: 0, storage: 'S3', storage_profile_id: 'oss-1' })
  await chooseOption(page, mode, '跟随系统')
  await saveSettings(page)
  expect(state.writes[2].media).toEqual({ output_retention_hours: 0, storage: 'S3', storage_profile_id: 'oss-1' })
})

for (const format of ['URL', 'INHERIT'] as const) test(`旧参考图 ${format} 配置不再显示，保存媒体设置时清理兼容字段`, async ({ page }) => {
  const state = await mockRules(page, { initialMedia: { reference_transport: 'BASE64', reference_conversion: true, reference_format: format } })
  const editor = await ruleEditor(page)
  await editor.getByRole('button', { name: '媒体处理', exact: true }).click()
  const media = editor.getByRole('region', { name: '渠道媒体处理', exact: true })
  const transport = media.getByRole('combobox', { name: '参考图发送方式', exact: true })
  await expect(transport).toHaveCount(0)
  await expect(media.getByText('参考图处理', { exact: true })).toHaveCount(0)
  await expect(editor.getByRole('button', { name: '保存设置', exact: true })).toBeDisabled()
  expect(state.writes).toHaveLength(0)
  await chooseOption(page, media.getByRole('combobox', { name: '图片格式处理', exact: true }), '跟随上游原生')
  await saveSettings(page, '媒体处理')
  expect(state.writes[0].media).toEqual({ output_format_mode: 'NATIVE' })
  expect(state.unexpected).toEqual([])
})

test('任意请求体和请求头可编辑，非法配置不保存', async ({ page }, info) => {
  const state = await mockRules(page, { startOnRules: false })
  const editor = await ruleEditor(page)
  await expect(editor.getByLabel('上游 Key', { exact: true })).toHaveValue('')
  await expect(editor.getByRole('button', { name: '添加请求头', exact: true })).toHaveCount(0)
  await expect(editor.getByRole('region', { name: '自定义请求头', exact: true })).toHaveCount(0)
  await editor.getByRole('button', { name: '请求规则', exact: true }).click()
  await editor.getByRole('switch', { name: '上游请求体规则', exact: true }).click()
  await editor.getByRole('switch', { name: '请求头覆盖', exact: true }).click()
  const defaults = editor.getByLabel('补充缺失字段', { exact: true })
  const overrides = editor.getByLabel('强制设置字段', { exact: true })
  const headers = editor.getByLabel('请求头 JSON', { exact: true })
  for (const input of [defaults, overrides, headers]) {
    await expect(input).toHaveValue('')
    const example = await input.getAttribute('placeholder')
    expect(JSON.parse(example!)).toBeInstanceOf(Object)
    await expect(input).toHaveAttribute('aria-describedby', /\S+/)
  }
  await editor.getByLabel('补充缺失字段', { exact: true }).fill('{"vendor_option":{"enabled":true}}')
  await editor.getByLabel('强制设置字段', { exact: true }).fill('{"vendor_option":{"mode":"fast"}}')
  await editor.getByLabel('移除字段', { exact: true }).fill('quality')
  await editor.getByLabel('请求头 JSON', { exact: true }).fill('{"X-Vendor-Feature":"image"}')
  await editor.getByRole('button', { name: '保存设置', exact: true }).click()
  await expect(editor.getByRole('alert')).toContainText('JSON Pointer')
  expect(state.writes).toHaveLength(0)
  await editor.getByLabel('移除字段', { exact: true }).fill('/quality\n/vendor_option/unused')
  await editor.getByLabel('请求头 JSON', { exact: true }).fill('{"X-Vendor-Feature":42}')
  await editor.getByRole('button', { name: '保存设置', exact: true }).click()
  await expect(editor.getByRole('alert')).toContainText('请求头的值必须是字符串')
  expect(state.writes).toHaveLength(0)
  await editor.getByLabel('请求头 JSON', { exact: true }).fill('{"X-Vendor-Feature":"image"}')
  await saveSettings(page, '基本设置')
  expect(state.writes[0]).toMatchObject({
    request: { body_enabled: true, headers_enabled: true, body_defaults: { vendor_option: { enabled: true } }, body_overrides: { vendor_option: { mode: 'fast' } }, body_remove: ['/quality', '/vendor_option/unused'], headers: { 'X-Vendor-Feature': 'image' } },
  })
  expect(state.writes).toHaveLength(1)
  await expect(editor.getByLabel('上游 Key', { exact: true })).toHaveValue('')
  await expect(editor.getByRole('button', { name: '添加请求头', exact: true })).toHaveCount(0)
  await editor.getByRole('button', { name: '请求规则', exact: true }).click()
  await expect(editor.getByRole('switch', { name: '请求头覆盖', exact: true })).toBeChecked()
  await expect(editor.getByLabel('请求头 JSON', { exact: true })).toHaveValue(JSON.stringify({ 'X-Vendor-Feature': 'image' }, null, 2))
  await page.screenshot({ path: `../output/playwright/channel-header-rules-${info.project.name}.png`, animations: 'disabled' })

  // Clearing a configured JSON field removes the override; placeholder examples
  // must never become configuration, including after saving and reopening.
  await defaults.fill('')
  await overrides.fill('  \n  ')
  await headers.fill('')
  await editor.getByLabel('移除字段', { exact: true }).fill('')
  await page.screenshot({ path: `../output/playwright/channel-request-examples-${info.project.name}.png`, animations: 'disabled' })
  await saveSettings(page)
  expect(state.writes[1]).toMatchObject({
    request: { body_enabled: true, headers_enabled: true, body_defaults: {}, body_overrides: {}, body_remove: [], headers: {} },
  })
  await reopen(page)
  for (const input of [defaults, overrides, headers]) await expect(input).toHaveValue('')
  await expect(editor.getByRole('button', { name: '保存设置', exact: true })).toBeDisabled()
  expect(state.writes).toHaveLength(2)
  expect(state.unexpected).toEqual([])
})

test('重试和冷却策略只在系统设置中管理，不出现在渠道错误处理', async ({ page }) => {
  const state = await mockRules(page, { startOnRules: false })
  const editor = await ruleEditor(page)
  await editor.getByRole('button', { name: '错误处理', exact: true }).click()
  await expect(editor.getByText('重试与冷却', { exact: true })).toHaveCount(0)
  await expect(editor.getByLabel('允许重试的上游 HTTP 状态码')).toHaveCount(0)
  await expect(editor.getByLabel('触发冷却的上游 HTTP 状态码')).toHaveCount(0)
  await expect(editor.getByRole('switch', { name: '失败重试', exact: true })).toHaveCount(0)
  await expect(editor.getByRole('switch', { name: '失败冷却', exact: true })).toHaveCount(0)
  expect(state.writes).toHaveLength(0)
  expect(state.unexpected).toEqual([])
})

test('错误规则只保存对外错误覆盖，不修改全局重试和冷却策略', async ({ page }) => {
  const state = await mockRules(page, { startOnRules: false })
  const editor = await ruleEditor(page)
  await editor.getByRole('button', { name: '错误处理', exact: true }).click()
  await editor.getByRole('button', { name: '添加错误规则', exact: true }).click()
  await editor.getByLabel('规则 1 对外状态码', { exact: true }).fill('202')
  await editor.getByRole('button', { name: '保存设置', exact: true }).click()
  await expect(editor.getByRole('alert')).toContainText('对外状态码应为 400–599')
  expect(state.writes).toHaveLength(0)
  await editor.getByLabel('规则 1 对外状态码', { exact: true }).fill('503')
  await editor.getByLabel('规则 1 错误关键词', { exact: true }).fill('capacity')
  await editor.getByLabel('规则 1 对外信息', { exact: true }).fill('渠道繁忙，请稍后重试。')
  await saveSettings(page)
  expect(state.writes[0]).toEqual({
    expected_version: 1,
    errors: { rules: [{ enabled: true, upstream_status: '502-504', message_contains: 'capacity', public_status: 503, public_message: '渠道繁忙，请稍后重试。' }] },
    response_rules: { mode: 'plugin', success_codes: '', failure_codes: '' }, expected_response_rules_version: 1,
  })
  expect(state.writes[0].request).toBeUndefined()
  expect(state.writes[0].media).toBeUndefined()
  expect(state.unexpected).toEqual([])
})
