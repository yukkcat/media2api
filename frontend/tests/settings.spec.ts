import { expect, test, type Route } from '@playwright/test'
import { chooseOption } from './select-helpers'

const token = 'browser-test-only-operator-token-000000000000'
const updatedAt = '2026-11-11T00:00:00Z'

test('全局代理使用普通输入框并通过统一保存操作更新', async ({ page }) => {
  let settings = {
    config_version: 1, storage_mode: 'LOCAL', default_storage_profile_id: null, storage_profiles: [], response_delivery_policy: 'REQUEST',
    default_output_format: 'NONE', upload_timeout_seconds: 60,
    artifact_url_ttl_seconds: 900, output_save_mode: 'ON_DEMAND', output_retention_hours: 0, local_public_endpoint: 'http://localhost:8080',
    outbound_proxy_configured: true, outbound_proxy_display: 'socks5h://127.0.0.1:1080',
    retry_enabled: true, retry_status_codes: '429,500-503', retry_max_retries: 2, retry_route_preference: 'OTHER_CHANNELS_FIRST',
    cooldown_enabled: true, cooldown_status_codes: '429', cooldown_seconds: 0, updated_at: updatedAt,
  }
  const saves: Record<string, unknown>[] = []
  const respond = (route: Route, value: unknown) => route.fulfill({ contentType: 'application/json', body: JSON.stringify(value) })
  await page.route('**/operator/v1/**', async route => {
    const path = new URL(route.request().url()).pathname
    if (path === '/operator/v1/tenants') return respond(route, { object: 'list', data: [{ id: 'ten_01ARZ3NDEKTSV4RRFFQ69G5FAV', name: '代理设置验收', status: 'ACTIVE', created_at: updatedAt, updated_at: updatedAt }] })
    if (path === '/operator/v1/system-settings') {
      if (route.request().method() === 'PUT') {
        const body = route.request().postDataJSON() as Record<string, unknown>
        saves.push(body)
        expect(body).not.toHaveProperty('outbound_proxy_configured')
        expect(body).not.toHaveProperty('outbound_proxy_display')
        settings = { ...settings, config_version: settings.config_version + 1, outbound_proxy_configured: 'outbound_proxy_url' in body ? body.outbound_proxy_url !== '' : settings.outbound_proxy_configured, outbound_proxy_display: 'outbound_proxy_url' in body ? (body.outbound_proxy_url ? 'socks5h://127.0.0.1:1080' : '') : settings.outbound_proxy_display }
      }
      return respond(route, settings)
    }
    return respond(route, { object: 'list', data: [] })
  })
  await page.goto('/settings')
  await page.getByLabel('管理令牌', { exact: true }).fill(token)
  await page.getByRole('button', { name: '登录', exact: true }).click()
  const proxy = page.getByRole('textbox', { name: '全局代理', exact: true })
  const save = page.getByRole('button', { name: '保存设置', exact: true })
  await expect(proxy).toHaveValue('socks5h://127.0.0.1:1080')
  await expect(page.getByText('socks5h://127.0.0.1:1080', { exact: true })).toHaveCount(0)
  await expect(proxy).toHaveJSProperty('type', 'text')
  await expect(page.getByText('全局代理', { exact: true })).toBeVisible()
  await expect(page.getByRole('button', { name: /清除代理|取消清除/ })).toHaveCount(0)
  async function persist() {
    const count = saves.length
    await save.click()
    await expect.poll(() => saves.length).toBe(count + 1)
    await expect(save).toBeEnabled()
    const dismiss = page.getByRole('button', { name: '关闭提示', exact: true })
    await dismiss.click()
    await expect(dismiss).toHaveCount(0)
    return saves.at(-1)!
  }
  expect(await persist()).not.toHaveProperty('outbound_proxy_url')
  await proxy.fill(' socks5h://user:test-password@127.0.0.1:1080 ')
  expect(await persist()).toHaveProperty('outbound_proxy_url', 'socks5h://user:test-password@127.0.0.1:1080')
  await expect(proxy).toHaveValue('socks5h://127.0.0.1:1080')
  await proxy.fill(' ')
  await proxy.fill('')
  expect(await persist()).toHaveProperty('outbound_proxy_url', '')
  await expect(proxy).toHaveAttribute('placeholder', 'http://127.0.0.1:7890')
  await expect(page.getByText('已保存地址会直接显示；输入新地址并保存即可替换，清空并保存会移除代理。', { exact: true })).toBeVisible()
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1)).toBe(true)
})

test('云存储通过弹窗配置并选择默认项，凭据只写入不回显', async ({ page }) => {
  const updatedAt = '2026-11-11T00:00:00Z'
  let settings: Record<string, unknown> = {
    config_version: 1, storage_mode: 'LOCAL', default_storage_profile_id: null, storage_profiles: [],
    response_delivery_policy: 'REQUEST', default_output_format: 'NONE',
    upload_timeout_seconds: 60, artifact_url_ttl_seconds: 900, output_save_mode: 'ON_DEMAND', output_retention_hours: 0,
    local_public_endpoint: 'http://localhost:8080', outbound_proxy_configured: false,
    retry_enabled: true, retry_status_codes: '429,500-503', retry_max_retries: 2, retry_route_preference: 'OTHER_CHANNELS_FIRST',
    cooldown_enabled: true, cooldown_status_codes: '429', cooldown_seconds: 0, updated_at: updatedAt,
  }
  const writes: Record<string, unknown>[] = []
  const probes: Route[] = []
  let rejectedWrites = 0
  const respond = (route: Route, value: unknown) => route.fulfill({ contentType: 'application/json', body: JSON.stringify(value) })
  async function dismissNotices() {
    const close = page.getByRole('button', { name: '关闭提示', exact: true })
    await expect(close.first()).toBeVisible()
    // A collapsed stack exposes its next close button after the front toast leaves.
    await expect.poll(() => close.evaluateAll(buttons => {
      buttons.forEach(button => (button as HTMLButtonElement).click())
      return buttons.length
    })).toBe(0)
  }
  await page.route('**/operator/v1/**', async route => {
    const path = new URL(route.request().url()).pathname
    if (path === '/operator/v1/tenants') return respond(route, { object: 'list', data: [{ id: 'ten_01ARZ3NDEKTSV4RRFFQ69G5FAV', name: '存储设置验收', status: 'ACTIVE', created_at: updatedAt, updated_at: updatedAt }] })
    if (path.startsWith('/operator/v1/system-settings/storage-profiles/') && path.endsWith('/test')) {
      probes.push(route)
      return
    }
    if (path === '/operator/v1/system-settings') {
      if (route.request().method() === 'PUT') {
        const body = route.request().postDataJSON() as Record<string, unknown>
        if (body.storage_mode === 'LOCAL' && body.default_storage_profile_id !== null || 'retain_outputs' in body || 'retain_local_copy' in body) {
          rejectedWrites += 1
          return route.fulfill({ status: 400, contentType: 'application/json', body: JSON.stringify({ error: { code: 'invalid_request', message: '存储配置无效。' } }) })
        }
        writes.push(body)
        const submitted = body.storage_profiles as Record<string, unknown>[]
        const storageProfiles = submitted.map(profile => {
          const { access_key, secret_key, ...redacted } = profile
          const previous = (settings.storage_profiles as Record<string, unknown>[]).find(item => item.id === profile.id)
          return {
            ...redacted,
            provider: 'S3',
            access_key_configured: access_key === undefined ? Boolean(previous?.access_key_configured) : Boolean(access_key),
            secret_key_configured: secret_key === undefined ? Boolean(previous?.secret_key_configured) : Boolean(secret_key),
            in_use: false,
          }
        })
        settings = { ...settings, ...body, config_version: Number(settings.config_version) + 1, storage_profiles: storageProfiles }
        delete settings.outbound_proxy_url
      }
      return respond(route, settings)
    }
    return respond(route, { object: 'list', data: [] })
  })
  await page.goto('/settings')
  await page.getByLabel('管理令牌', { exact: true }).fill(token)
  await page.getByRole('button', { name: '登录', exact: true }).click()
  await page.getByRole('button', { name: '存储配置', exact: true }).click()
  const saveMode = page.getByRole('combobox', { name: '默认保存方式', exact: true })
  await expect(saveMode).toHaveText('按需')
  await saveMode.click()
  await expect(page.getByRole('option')).toHaveText(['按需', '保存每张图片'])
  await page.keyboard.press('Escape')
  await expect(page.getByRole('switch', { name: '长期保存生成结果', exact: true })).toHaveCount(0)
  await expect(page.getByRole('switch', { name: '保留本地副本', exact: true })).toHaveCount(0)
  await expect(page.getByRole('combobox', { name: '云存储失败时', exact: true })).toHaveCount(0)
  const defaultStorage = page.getByRole('combobox', { name: '默认存储', exact: true })
  await defaultStorage.click()
  await expect(page.getByRole('option', { name: '跟随环境配置', exact: true })).toHaveCount(0)
  await expect(page.getByRole('option', { name: '本地磁盘', exact: true })).toHaveCount(1)
  await page.keyboard.press('Escape')
  await page.getByRole('button', { name: '添加存储', exact: true }).click()
  const profileDialog = page.getByRole('dialog', { name: '添加云存储' })
  await expect(page.locator('.m2-storage-profile-row')).toHaveCount(0)
  await profileDialog.getByLabel('配置名称').fill('R2 主存储')
  await chooseOption(page, profileDialog.getByRole('combobox', { name: '参数预设', exact: true }), 'Cloudflare R2')
  await expect(profileDialog.getByLabel('Region')).toHaveValue('auto')
  await profileDialog.getByLabel('S3 Endpoint').fill('https://account.r2.cloudflarestorage.com')
  await profileDialog.getByLabel('Bucket').fill('images')
  await profileDialog.getByLabel('Access Key').fill('r2-access')
  await profileDialog.getByLabel('Secret Key').fill('r2-secret')
  await profileDialog.getByRole('button', { name: '添加并保存', exact: true }).click()
  await expect.poll(() => writes.length).toBe(1)
  await expect(profileDialog).toHaveCount(0)
  await expect(page.locator('.m2-storage-profile-row')).toHaveCount(1)
  await dismissNotices()

  await page.getByRole('button', { name: '添加存储', exact: true }).click()
  const cosDialog = page.getByRole('dialog', { name: '添加云存储' })
  await cosDialog.getByLabel('配置名称').fill('COS 备用存储')
  await chooseOption(page, cosDialog.getByRole('combobox', { name: '参数预设', exact: true }), '腾讯云 COS')
  await cosDialog.getByLabel('S3 Endpoint').fill('https://cos.ap-guangzhou.myqcloud.com')
  await cosDialog.getByLabel('Bucket').fill('images-backup')
  await cosDialog.getByLabel('Region').fill('ap-guangzhou')
  await cosDialog.getByLabel('Access Key').fill('cos-access')
  await cosDialog.getByLabel('Secret Key').fill('cos-secret')
  await cosDialog.getByRole('button', { name: '添加并保存', exact: true }).click()
  await expect.poll(() => writes.length).toBe(2)
  await expect(cosDialog).toHaveCount(0)
  await expect(page.locator('.m2-storage-profile-row')).toHaveCount(2)
  await dismissNotices()

  await page.getByRole('button', { name: '编辑', exact: true }).first().click()
  const editDialog = page.getByRole('dialog', { name: '编辑云存储' })
  await expect(editDialog.getByLabel('Secret Key')).toHaveValue('')
  await expect(editDialog.getByLabel('Secret Key')).toHaveAttribute('placeholder', '已配置，留空保持不变')
  await expect(editDialog.getByRole('button', { name: /清除|清空/ })).toHaveCount(0)
  await editDialog.getByLabel('对外 S3 端点').fill('https://images.example.com')
  await editDialog.getByRole('button', { name: '保存配置', exact: true }).click()
  await expect.poll(() => writes.length).toBe(3)
  await expect(editDialog).toHaveCount(0)
  await dismissNotices()
  const editRequestProfiles = writes[2].storage_profiles as Record<string, unknown>[]
  expect(editRequestProfiles.find(profile => profile.name === 'R2 主存储')).toHaveProperty('public_endpoint', 'https://images.example.com')
  for (const profile of editRequestProfiles) {
    expect(profile).not.toHaveProperty('access_key')
    expect(profile).not.toHaveProperty('secret_key')
  }

  await chooseOption(page, page.getByRole('combobox', { name: '默认存储', exact: true }), 'R2 主存储')
  const backupRow = page.getByRole('article').filter({ hasText: 'COS 备用存储' })
  const backupID = editRequestProfiles.find(profile => profile.name === 'COS 备用存储')!.id
  const testBackup = backupRow.getByRole('button', { name: '测试', exact: true })
  await testBackup.click()
  await expect.poll(() => probes.length).toBe(1)
  await expect(backupRow.getByRole('button', { name: '测试中…', exact: true })).toBeDisabled()
  const probeRequest = probes[0].request()
  expect(new URL(probeRequest.url()).pathname).toBe(`/operator/v1/system-settings/storage-profiles/${backupID}/test`)
  expect(probeRequest.method()).toBe('POST')
  expect(probeRequest.postData()).toBeNull()
  await probes[0].fulfill({ status: 502, json: { error: { code: 'storage_test_failed', message: '无法完成存储读写测试，请检查存储权限。' } } })
  await expect(page.getByRole('alert').filter({ hasText: 'COS 备用存储 测试失败：无法完成存储读写测试，请检查存储权限。' })).toBeVisible()
  await dismissNotices()
  await testBackup.click()
  await expect.poll(() => probes.length).toBe(2)
  await probes[1].fulfill({ json: { message: '存储读写测试通过。' } })
  await expect(page.getByRole('status').filter({ hasText: 'COS 备用存储：存储读写测试通过。' })).toBeVisible()
  await dismissNotices()
  expect(writes).toHaveLength(3)
  expect(settings.default_storage_profile_id).toBeNull()
  await expect(defaultStorage).toHaveText('R2 主存储')
  await expect(page.getByRole('switch', { name: '保留本地副本', exact: true })).toHaveCount(0)
  await page.getByRole('button', { name: '保存设置', exact: true }).click()
  await expect.poll(() => writes.length).toBe(4)
  await expect(page.getByRole('button', { name: '保存设置', exact: true })).toBeEnabled()
  await dismissNotices()
  expect(writes[3].storage_mode).toBe('PROFILE')
  expect(writes[3].default_storage_profile_id).toBeTruthy()
  expect(writes[3]).not.toHaveProperty('storage_failure_policy')
  const firstSave = writes[0].storage_profiles as Record<string, unknown>[]
  const secondSave = writes[1].storage_profiles as Record<string, unknown>[]
  const finalSave = writes[3].storage_profiles as Record<string, unknown>[]
  expect(finalSave).toHaveLength(2)
  expect(finalSave.map(profile => profile.provider)).toEqual(['S3', 'S3'])
  expect(firstSave[0]).toHaveProperty('access_key', 'r2-access')
  expect(firstSave[0]).toHaveProperty('secret_key', 'r2-secret')
  expect(secondSave.find(profile => profile.name === 'COS 备用存储')).toHaveProperty('access_key', 'cos-access')
  expect(secondSave.find(profile => profile.name === 'COS 备用存储')).toHaveProperty('secret_key', 'cos-secret')
  expect(finalSave[0]).not.toHaveProperty('access_key')
  expect(finalSave[0]).not.toHaveProperty('secret_key')

  await chooseOption(page, defaultStorage, '本地磁盘')
  await expect(page.getByRole('switch', { name: '保留本地副本', exact: true })).toHaveCount(0)
  await page.getByRole('button', { name: '保存设置', exact: true }).click()
  await expect.poll(() => writes.length).toBe(5)
  await expect(page.getByRole('button', { name: '保存设置', exact: true })).toBeEnabled()
  await dismissNotices()
  expect(writes[4]).toMatchObject({ storage_mode: 'LOCAL', default_storage_profile_id: null })

  await chooseOption(page, defaultStorage, 'R2 主存储')
  await page.getByRole('button', { name: '保存设置', exact: true }).click()
  await expect.poll(() => writes.length).toBe(6)
  await expect(page.getByRole('button', { name: '保存设置', exact: true })).toBeEnabled()
  await dismissNotices()
  expect(writes[5]).toMatchObject({ storage_mode: 'PROFILE', default_storage_profile_id: writes[3].default_storage_profile_id })

  await page.getByRole('button', { name: '移除 COS 备用存储' }).click()
  const removeDialog = page.getByRole('alertdialog', { name: '移除云存储配置？' })
  await removeDialog.getByRole('button', { name: '移除配置', exact: true }).click()
  await expect.poll(() => writes.length).toBe(7)
  await expect(removeDialog).toHaveCount(0)
  await expect(page.locator('.m2-storage-profile-row')).toHaveCount(1)
  await dismissNotices()
  expect(writes[6]).toMatchObject({ storage_mode: 'PROFILE', default_storage_profile_id: writes[3].default_storage_profile_id })

  await page.getByRole('button', { name: '移除 R2 主存储' }).click()
  await removeDialog.getByRole('button', { name: '移除配置', exact: true }).click()
  await expect.poll(() => writes.length).toBe(8)
  await expect(removeDialog).toHaveCount(0)
  await expect(page.locator('.m2-storage-profile-row')).toHaveCount(0)
  await dismissNotices()
  await expect(defaultStorage).toHaveText('本地磁盘')
  await expect(page.getByRole('switch', { name: '保留本地副本', exact: true })).toHaveCount(0)
  expect(writes[7]).toMatchObject({ storage_mode: 'LOCAL', default_storage_profile_id: null, storage_profiles: [] })

  await page.getByRole('button', { name: '保存设置', exact: true }).click()
  await expect.poll(() => writes.length).toBe(9)
  await expect(page.getByRole('button', { name: '保存设置', exact: true })).toBeEnabled()
  await dismissNotices()
  expect(writes[8]).toMatchObject({ storage_mode: 'LOCAL', default_storage_profile_id: null, output_save_mode: 'ON_DEMAND' })
  const hours = page.getByRole('spinbutton', { name: '图片保留时间（小时）', exact: true })
  await chooseOption(page, saveMode, '保存每张图片')
  await hours.fill('24')
  await page.getByRole('button', { name: '保存设置', exact: true }).click()
  await expect.poll(() => writes.length).toBe(10)
  await dismissNotices()
  expect(writes[9]).toMatchObject({ output_save_mode: 'MANAGED', output_retention_hours: 24 })
  await expect(hours).toHaveValue('24')
  await chooseOption(page, saveMode, '按需')
  await expect(hours).toHaveValue('24')
  await page.getByRole('button', { name: '保存设置', exact: true }).click()
  await expect.poll(() => writes.length).toBe(11)
  await dismissNotices()
  expect(writes[10]).toMatchObject({ output_save_mode: 'ON_DEMAND', output_retention_hours: 24 })
  expect(rejectedWrites).toBe(0)
  expect(JSON.stringify(settings)).not.toContain('r2-secret')
  expect(JSON.stringify(settings)).not.toContain('cos-secret')
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1)).toBe(true)
})

test('系统更新合并版本信息并强制刷新状态', async ({ page }) => {
  const current: Record<string, unknown> = {
    current_version: 'v1.0.0', latest_version: 'v1.0.0', update_available: false,
    release_url: 'https://github.com/yukkcat/media2api/releases', release_notes: '',
    published_at: null, status: 'CURRENT',
  }
  const settings = {
    config_version: 1, storage_mode: 'LOCAL', default_storage_profile_id: null, storage_profiles: [],
    response_delivery_policy: 'REQUEST', default_output_format: 'NONE',
    upload_timeout_seconds: 60, artifact_url_ttl_seconds: 900, output_save_mode: 'ON_DEMAND', output_retention_hours: 0,
    local_public_endpoint: 'http://localhost:8080', outbound_proxy_configured: false,
    retry_enabled: true, retry_status_codes: '429', retry_max_retries: 2, retry_route_preference: 'OTHER_CHANNELS_FIRST',
    cooldown_enabled: true, cooldown_status_codes: '429', cooldown_seconds: 0, updated_at: updatedAt,
  }
  let forceQuery = ''
  await page.route('**/operator/v1/**', async route => {
    const url = new URL(route.request().url())
    if (url.pathname === '/operator/v1/tenants') return route.fulfill({ contentType: 'application/json', body: JSON.stringify({ object: 'list', data: [{ id: 'ten_01ARZ3NDEKTSV4RRFFQ69G5FAV', name: '更新测试', status: 'ACTIVE', created_at: updatedAt, updated_at: updatedAt }] }) })
    if (url.pathname === '/operator/v1/system-settings') return route.fulfill({ contentType: 'application/json', body: JSON.stringify(settings) })
    if (url.pathname === '/operator/v1/system/update-status') {
      forceQuery = url.searchParams.get('force') ?? ''
      const value = forceQuery === 'true' ? {
        ...current, latest_version: 'v1.2.0', update_available: true, status: 'UPDATE_AVAILABLE',
        release_url: 'https://github.com/yukkcat/media2api/releases/tag/v1.2.0',
        release_notes: '修复更新检查。',
      } : current
      return route.fulfill({ contentType: 'application/json', body: JSON.stringify(value) })
    }
    return route.fulfill({ contentType: 'application/json', body: JSON.stringify({ object: 'list', data: [] }) })
  })
  await page.goto('/settings')
  await page.getByLabel('管理令牌', { exact: true }).fill(token)
  await page.getByRole('button', { name: '登录', exact: true }).click()
  await page.getByRole('button', { name: '查看版本与更新' }).click()
  const dialog = page.getByRole('dialog', { name: '版本与更新' })
  await expect(dialog.getByText('已是最新版本', { exact: true })).toBeVisible()
  await expect(dialog.getByText('v1.0.0', { exact: true })).toHaveCount(1)
  await expect(dialog.getByRole('button', { name: '一键更新', exact: true })).toHaveCount(0)
  await dialog.getByRole('button', { name: '检查更新', exact: true }).click()
  await expect.poll(() => forceQuery).toBe('true')
  await expect(dialog.getByText('发现新版本', { exact: true })).toBeVisible()
  await expect(dialog.getByText('v1.2.0', { exact: true })).toBeVisible()
  await expect(dialog.getByRole('button', { name: '一键更新', exact: true })).toBeVisible()
  await expect(dialog.getByText('更新日志', { exact: true })).toHaveCount(0)
  await expect(dialog.getByText(/检查于|来源：|来自 GitHub CHANGELOG/)).toHaveCount(0)
  await expect(dialog.getByText('修复更新检查。', { exact: true })).toBeVisible()
  await expect(dialog.getByRole('link', { name: '查看 GitHub Releases' })).toHaveCount(0)
  await expect(dialog.getByText('控制台不会自动替换或重启。', { exact: false })).toHaveCount(0)
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1)).toBe(true)
})

test('开发版本弹窗显示远端 CHANGELOG 内容', async ({ page }) => {
  const settings = {
    config_version: 1, storage_mode: 'LOCAL', default_storage_profile_id: null, storage_profiles: [],
    response_delivery_policy: 'REQUEST', default_output_format: 'NONE',
    upload_timeout_seconds: 60, artifact_url_ttl_seconds: 900, output_save_mode: 'ON_DEMAND', output_retention_hours: 0,
    local_public_endpoint: 'http://localhost:8080', outbound_proxy_configured: false,
    retry_enabled: true, retry_status_codes: '429', retry_max_retries: 2, retry_route_preference: 'OTHER_CHANNELS_FIRST',
    cooldown_enabled: true, cooldown_status_codes: '429', cooldown_seconds: 0, updated_at: updatedAt,
  }
  await page.route('**/operator/v1/**', async route => {
    const url = new URL(route.request().url())
    if (url.pathname === '/operator/v1/tenants') return route.fulfill({ contentType: 'application/json', body: JSON.stringify({ object: 'list', data: [{ id: 'ten_01ARZ3NDEKTSV4RRFFQ69G5FAV', name: '云端更新', status: 'ACTIVE', created_at: updatedAt, updated_at: updatedAt }] }) })
    if (url.pathname === '/operator/v1/system-settings') return route.fulfill({ contentType: 'application/json', body: JSON.stringify(settings) })
    if (url.pathname === '/operator/v1/system/update-status') return route.fulfill({ contentType: 'application/json', body: JSON.stringify({
      current_version: 'dev', latest_version: '', update_available: false, release_url: 'https://github.com/yukkcat/media2api/releases', release_notes: '# 更新日志\n\n## 未发布\n\n- [测试] 远端变更预览。',
      published_at: null, status: 'DEVELOPMENT',
    }) })
    return route.fulfill({ contentType: 'application/json', body: JSON.stringify({ object: 'list', data: [] }) })
  })
  await page.goto('/settings')
  await page.getByLabel('管理令牌', { exact: true }).fill(token)
  await page.getByRole('button', { name: '登录', exact: true }).click()
  await page.getByRole('button', { name: '查看版本与更新' }).click()
  const dialog = page.getByRole('dialog', { name: '版本与更新' })
  await expect(dialog.getByText('开发版本', { exact: true })).toBeVisible()
  await expect(dialog.getByText(/当前为开发版本|本地更新日志|检查于|来源：|来自 GitHub CHANGELOG/)).toHaveCount(0)
  await expect(dialog.getByText('远端变更预览。', { exact: true })).toBeVisible()
  await expect(dialog.getByText('暂无 Release 页面', { exact: true })).toHaveCount(0)
  await expect(dialog.locator('.m2-update-version-card').getByText('开发版', { exact: true })).toBeVisible()
  await expect(dialog.locator('.m2-update-version-card').getByText('—', { exact: true })).toHaveCount(0)
})

test('系统更新检查失败可重试且窄屏不横向溢出', async ({ page }) => {
  await page.setViewportSize({ width: 375, height: 812 })
  const settings = {
    config_version: 1, storage_mode: 'LOCAL', default_storage_profile_id: null, storage_profiles: [],
    response_delivery_policy: 'REQUEST', default_output_format: 'NONE',
    upload_timeout_seconds: 60, artifact_url_ttl_seconds: 900, output_save_mode: 'ON_DEMAND', output_retention_hours: 0,
    local_public_endpoint: 'http://localhost:8080', outbound_proxy_configured: false,
    retry_enabled: true, retry_status_codes: '429', retry_max_retries: 2, retry_route_preference: 'OTHER_CHANNELS_FIRST',
    cooldown_enabled: true, cooldown_status_codes: '429', cooldown_seconds: 0, updated_at: updatedAt,
  }
  let checks = 0
  await page.route('**/operator/v1/**', async route => {
    const url = new URL(route.request().url())
    if (url.pathname === '/operator/v1/tenants') return route.fulfill({ contentType: 'application/json', body: JSON.stringify({ object: 'list', data: [{ id: 'ten_01ARZ3NDEKTSV4RRFFQ69G5FAV', name: '更新失败测试', status: 'ACTIVE', created_at: updatedAt, updated_at: updatedAt }] }) })
    if (url.pathname === '/operator/v1/system-settings') return route.fulfill({ contentType: 'application/json', body: JSON.stringify(settings) })
    if (url.pathname === '/operator/v1/system/update-status') {
      checks++
      return route.fulfill({ contentType: 'application/json', body: JSON.stringify({
        current_version: 'dev', latest_version: '', update_available: false,
        release_url: 'https://github.com/yukkcat/media2api/releases', release_notes: '',
        status: 'CHECK_FAILED',
      }) })
    }
    return route.fulfill({ contentType: 'application/json', body: JSON.stringify({ object: 'list', data: [] }) })
  })
  await page.goto('/settings')
  await page.getByLabel('管理令牌', { exact: true }).fill(token)
  await page.getByRole('button', { name: '登录', exact: true }).click()
  await page.getByRole('button', { name: '查看版本与更新' }).click()
  const dialog = page.getByRole('dialog', { name: '版本与更新' })
  await expect(dialog.getByText('检查失败', { exact: true })).toBeVisible()
  await dialog.getByRole('button', { name: '检查更新', exact: true }).click()
  await expect.poll(() => checks).toBe(2)
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1)).toBe(true)
})
