// Manual acceptance against a prestarted, isolated F2 Operator and Vite proxy.
// Creates one Channel and one invalid Credential, then disables both. No media
// requests, cleanup, screenshots, traces, or default test/CI integration.
// Required: MEDIA2API_F2_RUNTIME_FILE and MEDIA2API_F2_ALLOW_WRITES=isolated-fixture
// Optional: MEDIA2API_F2_FRONTEND_PORT (5173), PLAYWRIGHT_CHANNEL (e.g. msedge).
import { randomUUID } from 'node:crypto'
import { readFile, writeFile } from 'node:fs/promises'
import { dirname, isAbsolute, join } from 'node:path'
import { chromium, expect } from '@playwright/test'

let stage = 'explicit-opt-in'
let browser
let reportFile

function requireCondition(condition) {
  if (!condition) throw new Error('Acceptance assertion failed')
}

function loopbackOrigin(value) {
  const url = new URL(value)
  requireCondition(url.protocol === 'http:' && ['127.0.0.1', '[::1]', 'localhost'].includes(url.hostname))
  requireCondition(!url.username && !url.password && url.pathname === '/' && !url.search && !url.hash)
  return url.origin
}

try {
  requireCondition(process.env.MEDIA2API_F2_ALLOW_WRITES === 'isolated-fixture')
  stage = 'runtime-fixture-validation'
  const runtimeFile = process.env.MEDIA2API_F2_RUNTIME_FILE
  requireCondition(typeof runtimeFile === 'string' && isAbsolute(runtimeFile))
  const runtime = JSON.parse((await readFile(runtimeFile, 'utf8')).replace(/^\uFEFF/, ''))
  requireCondition(runtime.compose_project === 'media2api-f2' && runtime.postgres_database === 'media2api_f2')
  requireCondition(/^ten_[0-9A-HJKMNP-TV-Z]{26}$/.test(runtime.tenant_id))
  requireCondition(typeof runtime.operator_token === 'string' && runtime.operator_token.length >= 32)
  const operatorOrigin = loopbackOrigin(runtime.operator_url)
  const frontendPort = process.env.MEDIA2API_F2_FRONTEND_PORT || '5173'
  requireCondition(/^\d+$/.test(frontendPort) && Number(frontendPort) >= 1024 && Number(frontendPort) <= 65535)
  const frontendOrigin = loopbackOrigin(`http://127.0.0.1:${frontendPort}`)
  requireCondition(frontendOrigin !== operatorOrigin)
  reportFile = join(dirname(runtimeFile), 'browser-manual-result.json')

  async function getJSON(origin, path) {
    const response = await fetch(`${origin}${path}`, {
      headers: { Authorization: `Bearer ${runtime.operator_token}` },
      redirect: 'error',
      signal: AbortSignal.timeout(10_000),
    })
    requireCondition(response.ok)
    return response.json()
  }

  // Validate the direct Operator and frontend proxy before any browser write.
  // Only the dedicated, single-tenant local fixture is accepted.
  stage = 'direct-and-proxied-fixture-validation'
  for (const origin of [operatorOrigin, frontendOrigin]) {
    const tenants = await getJSON(origin, '/operator/v1/tenants')
    requireCondition(Array.isArray(tenants.data) && tenants.data.length === 1 && !tenants.next_after)
    requireCondition(tenants.data[0].id === runtime.tenant_id)
    requireCondition(tenants.data[0].name === 'Frontend F2 Acceptance' && tenants.data[0].status === 'ACTIVE')
    const channels = await getJSON(origin, `/operator/v1/tenants/${runtime.tenant_id}/channels`)
    // Keep this a small fixture check; do not paginate through arbitrary data.
    requireCondition(Array.isArray(channels.data) && channels.data.length < 20 && !channels.next_after)
    for (const channel of channels.data) {
      requireCondition(channel.status === 'DISABLED')
      requireCondition(channel.base_url === 'https://acceptance-upstream.example')
    }
  }

  const nonce = randomUUID()
  const channelName = `图片服务 · 本地验收 ${nonce}`
  const keyName = `验收 Key ${nonce}`
  const fakeSecret = `local-f2-only-not-a-provider-key-${nonce}`
  const browserChannel = process.env.PLAYWRIGHT_CHANNEL
  requireCondition(!browserChannel || ['msedge', 'chrome', 'chromium'].includes(browserChannel))
  stage = 'browser-launch'
  browser = await chromium.launch({ headless: true, ...(browserChannel ? { channel: browserChannel } : {}) })
  const context = await browser.newContext({ viewport: { width: 1440, height: 1000 }, serviceWorkers: 'block' })
  const page = await context.newPage()
  page.setDefaultTimeout(15_000)
  let pageErrors = 0
  let failedAPIResponses = 0
  let apiResponses = 0
  page.on('pageerror', () => { pageErrors += 1 })
  page.on('response', response => {
    if (new URL(response.url()).pathname.startsWith('/operator/v1/')) {
      apiResponses += 1
      if (response.status() >= 400) failedAPIResponses += 1
    }
  })

  async function connect() {
    await expect(page.getByRole('form', { name: '登录', exact: true })).toBeVisible()
    await page.getByLabel('管理令牌', { exact: true }).fill(runtime.operator_token)
    await page.getByRole('button', { name: '登录', exact: true }).click()
    await expect(page.getByRole('button', { name: '退出登录', exact: true })).toBeVisible()
  }

  stage = 'connect'
  await page.goto(`${frontendOrigin}/channels`)
  await connect()
  stage = 'create-channel'
  await page.getByRole('button', { name: '新增渠道', exact: true }).click()
  let dialog = page.getByRole('dialog', { name: '新增渠道', exact: true })
  await dialog.getByRole('radio', { name: /OpenAI/ }).check()
  await dialog.getByLabel('渠道名称').fill(channelName)
  await dialog.getByLabel('服务地址').fill('https://acceptance-upstream.example')
  await dialog.getByRole('button', { name: '新增渠道', exact: true }).click()
  await expect(dialog).toHaveCount(0)
  await expect(page.getByRole('region', { name: '渠道配置', exact: true })).toContainText(channelName)
  const channelID = new URL(page.url()).searchParams.get('channel')
  requireCondition(/^chn_[0-9A-HJKMNP-TV-Z]{26}$/.test(channelID))

  stage = 'create-credential'
  await page.getByRole('button', { name: '上游 Key', exact: true }).click()
  await page.getByRole('button', { name: '添加上游 Key', exact: true }).click()
  dialog = page.getByRole('dialog', { name: '添加上游 Key', exact: true })
  await dialog.getByLabel('Key 名称').fill(keyName)
  await dialog.getByLabel('上游 Key', { exact: true }).fill(fakeSecret)
  await dialog.locator('summary').click()
  await dialog.getByLabel('优先级', { exact: true }).fill('1')
  await dialog.getByLabel('权重', { exact: true }).fill('3')
  await dialog.getByLabel('远程操作上限', { exact: true }).fill('5')
  await dialog.getByRole('button', { name: '添加上游 Key', exact: true }).click()
  await expect(dialog).toHaveCount(0)
  await expect(page.getByText(keyName, { exact: true })).toBeVisible()

  stage = 'disable-credential'
  await page.getByRole('button', { name: `${keyName} 停用`, exact: true }).click()
  dialog = page.getByRole('dialog', { name: '停用上游 Key', exact: true })
  await dialog.getByLabel('操作人', { exact: true }).fill('frontend-f2-acceptance')
  await dialog.getByLabel('操作原因').fill('验证凭据停用持久化')
  await dialog.getByRole('button', { name: '确认停用' }).click()
  await expect(dialog).toHaveCount(0)
  await expect(page.locator('.channel-credential-row').filter({ hasText: keyName }).locator('[data-status="disabled"]')).toBeVisible()

  stage = 'disable-channel'
  await page.getByRole('button', { name: '连接配置', exact: true }).click()
  await page.getByRole('button', { name: `${channelName} 停用`, exact: true }).click()
  dialog = page.getByRole('dialog', { name: '停用渠道', exact: true })
  await dialog.getByLabel('操作人', { exact: true }).fill('frontend-f2-acceptance')
  await dialog.getByLabel('操作原因').fill('验证渠道停用持久化')
  await dialog.getByRole('button', { name: '确认停用' }).click()
  await expect(dialog).toHaveCount(0)

  stage = 'reload-and-verify-persistence'
  await page.reload()
  await connect()
  await expect(page.getByRole('region', { name: '渠道配置', exact: true }).locator('[data-status="disabled"]')).toBeVisible()
  await expect(page.getByRole('button', { name: `${channelName} 启用`, exact: true })).toBeVisible()
  await page.getByRole('button', { name: '上游 Key', exact: true }).click()
  await expect(page.locator('.channel-credential-row').filter({ hasText: keyName }).locator('[data-status="disabled"]')).toBeVisible()
  await expect(page.getByRole('button', { name: `${keyName} 启用`, exact: true })).toBeVisible()
  await expect(page.getByText(/优先级 1 · 权重 3 · 并发 5/)).toBeVisible()
  const channelPath = `/operator/v1/tenants/${runtime.tenant_id}/channels`
  const persistedChannels = await getJSON(operatorOrigin, channelPath)
  const persistedChannel = persistedChannels.data.find(channel => channel.id === channelID)
  requireCondition(persistedChannel?.status === 'DISABLED' && String(persistedChannel.config_version) === '2')
  const persistedKeys = await getJSON(operatorOrigin, `${channelPath}/${channelID}/credentials`)
  const persistedKey = persistedKeys.data.find(key => key.name === keyName)
  requireCondition(persistedKey?.status === 'DISABLED' && String(persistedKey.config_version) === '2')
  requireCondition(persistedKey.priority === 1 && persistedKey.weight === 3 && persistedKey.max_remote_operations === 5)
  requireCondition(persistedKey.secret_configured === true)
  const metadata = JSON.stringify(persistedKeys)
  requireCondition(!metadata.includes(fakeSecret) && !metadata.includes('secret_envelope'))

  stage = 'browser-storage-and-layout'
  const storage = await page.evaluate(() => JSON.stringify({ local: { ...localStorage }, session: { ...sessionStorage }, cookie: document.cookie }))
  requireCondition(!storage.includes(runtime.operator_token) && !storage.includes(fakeSecret))
  await page.setViewportSize({ width: 390, height: 844 })
  requireCondition(await page.evaluate(() => document.documentElement.scrollWidth <= (visualViewport?.width ?? innerWidth) + 1))
  requireCondition(pageErrors === 0 && failedAPIResponses === 0)
  const report = {
    passed: true,
    verified_at: new Date().toISOString(),
    channel_id: channelID,
    credential_id: persistedKey.id,
    channel_name: channelName,
    key_name: keyName,
    tenant: runtime.tenant_id,
    checks: ['isolated fixture', 'channel persisted', 'credential persisted', 'status versions 2', 'reload and reconnect', 'priority/weight/limit persisted', 'secret metadata only', 'no persistent browser secrets', 'no page errors', 'mobile no overflow'],
    api_responses: apiResponses,
  }
  stage = 'write-safe-report'
  await writeFile(reportFile, `${JSON.stringify(report, null, 2)}\n`, { mode: 0o600 })
  console.log(JSON.stringify(report))
} catch {
  // Never print Playwright exceptions: they can contain filled secret values.
  const report = { passed: false, stage, message: 'Local F2 acceptance failed; inspect the named stage. No automatic retry or cleanup was performed.' }
  if (reportFile) await writeFile(reportFile, `${JSON.stringify(report, null, 2)}\n`, { mode: 0o600 }).catch(() => {})
  console.error(JSON.stringify(report))
  process.exitCode = 1
} finally {
  await browser?.close().catch(() => {})
}
