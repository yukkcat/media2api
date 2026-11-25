// Manual F5 acceptance against a prestarted, isolated Compose stack and Vite.
// Configuration writes and Job submission use the real UI. Direct requests are
// read-only checks. No mocked business responses, traces, saved auth, or CI hook.
// Required: MEDIA2API_F5_RUNTIME_FILE (absolute JSON path),
// MEDIA2API_F5_ALLOW_WRITES=isolated-fixture. Optional: PLAYWRIGHT_CHANNEL.
// Runtime: compose_project (media2api-f5-*), postgres_database (media2api_f5),
// tenant_id, operator_token, operator_url, frontend_url, api_url,
// fake_provider_url, upstream_base_url, object_store_url.
import { createHash, randomUUID } from 'node:crypto'
import { mkdir, readFile, writeFile } from 'node:fs/promises'
import { dirname, isAbsolute, join } from 'node:path'
import { chromium, expect } from '@playwright/test'

let stage = 'explicit-opt-in'
let browser
let reportFile
const verified = []
const privateValues = []
const failedResponses = []
let cancellationDiagnostics = null

function requireCondition(condition, message = 'Acceptance assertion failed') {
  if (!condition) throw new Error(message)
}

function loopbackOrigin(value) {
  requireCondition(typeof value === 'string')
  const url = new URL(value)
  requireCondition(url.protocol === 'http:' && ['127.0.0.1', '[::1]', 'localhost'].includes(url.hostname))
  requireCondition(!url.username && !url.password && url.pathname === '/' && !url.search && !url.hash)
  return url.origin
}

function resourceID(value, prefix) {
  requireCondition(typeof value === 'string' && new RegExp(`^${prefix}_[0-9A-HJKMNP-TV-Z]{26}$`).test(value))
  return value
}

function listData(value) {
  requireCondition(Array.isArray(value?.data) && value.data.length < 100 && !value.next_after)
  return value.data
}

try {
  requireCondition(process.env.MEDIA2API_F5_ALLOW_WRITES === 'isolated-fixture')
  // Playwright debug logging can include filled values. Do not permit it here.
  requireCondition(!process.env.DEBUG && !process.env.PWDEBUG)
  stage = 'runtime-fixture-validation'
  const runtimeFile = process.env.MEDIA2API_F5_RUNTIME_FILE
  requireCondition(typeof runtimeFile === 'string' && isAbsolute(runtimeFile))
  const runtime = JSON.parse((await readFile(runtimeFile, 'utf8')).replace(/^\uFEFF/, ''))
  privateValues.push(runtime.operator_token)
  requireCondition(/^media2api-f5-[a-z0-9][a-z0-9-]*$/.test(runtime.compose_project))
  requireCondition(runtime.postgres_database === 'media2api_f5')
  resourceID(runtime.tenant_id, 'ten')
  requireCondition(typeof runtime.operator_token === 'string' && runtime.operator_token.length >= 32)
  requireCondition(runtime.upstream_base_url === 'http://fake-provider:8090/v1')
  const operatorOrigin = loopbackOrigin(runtime.operator_url)
  const frontendOrigin = loopbackOrigin(runtime.frontend_url)
  const apiOrigin = loopbackOrigin(runtime.api_url)
  const providerOrigin = loopbackOrigin(runtime.fake_provider_url)
  const objectOrigin = loopbackOrigin(runtime.object_store_url)
  requireCondition(new Set([operatorOrigin, frontendOrigin, apiOrigin, providerOrigin, objectOrigin]).size === 5)
  const browserChannel = process.env.PLAYWRIGHT_CHANNEL
  requireCondition(!browserChannel || ['msedge', 'chrome', 'chromium'].includes(browserChannel))
  const nonce = randomUUID()
  const artifactDirectory = join(dirname(runtimeFile), `browser-${nonce}`)
  const tenantBase = `/operator/v1/tenants/${runtime.tenant_id}`
  const channelName = `F5 图片验收 ${nonce}`
  const dummyAPIKey = `local-f5-only-not-a-provider-key-${nonce}`
  const dummySecret = dummyAPIKey
  privateValues.push(dummyAPIKey, dummySecret)
  const publicModel = `f5-image-${nonce}`
  const upstreamModel = 'gpt-image-1'
  let issuedKey = ''

  async function getJSON(origin, path, token) {
    const response = await fetch(`${origin}${path}`, {
      headers: { Accept: 'application/json', ...(token ? { Authorization: `Bearer ${token}` } : {}) },
      redirect: 'error', signal: AbortSignal.timeout(15_000),
    })
    requireCondition(response.ok)
    return response.json()
  }
  const operatorGET = (path, origin = operatorOrigin) => getJSON(origin, path, runtime.operator_token)
  const publicGET = path => getJSON(apiOrigin, path, issuedKey)
  async function providerStats() {
    const value = await getJSON(providerOrigin, '/stats')
    for (const field of ['submits', 'polls', 'cancels']) requireCondition(Number.isSafeInteger(value[field]) && value[field] >= 0)
    return { submits: value.submits, polls: value.polls, cancels: value.cancels }
  }
  function metadataHasNoSecrets(value) {
    const text = JSON.stringify(value)
    requireCondition(!text.includes(runtime.operator_token) && !text.includes(dummyAPIKey))
    requireCondition(!issuedKey || !text.includes(issuedKey))
    requireCondition(!text.includes('secret_envelope'))
  }

  stage = 'direct-and-proxied-fixture-validation'
  for (const origin of [operatorOrigin, frontendOrigin]) {
    const tenants = listData(await operatorGET('/operator/v1/tenants?limit=100', origin))
    requireCondition(tenants.length === 1 && tenants[0].id === runtime.tenant_id)
    requireCondition(tenants[0].name === 'Frontend F5 Acceptance' && tenants[0].status === 'ACTIVE')
    const channels = listData(await operatorGET(`${tenantBase}/channels?limit=100`, origin))
    requireCondition(channels.every(item => item.protocol === 'MEDIA2API' && item.base_url === runtime.upstream_base_url && item.name.startsWith('F5 ')))
    const models = listData(await operatorGET(`${tenantBase}/public-models?limit=100`, origin))
    requireCondition(models.every(item => item.public_id.startsWith('f5-image-')))
    const keys = listData(await operatorGET(`${tenantBase}/client-keys?limit=100`, origin))
    requireCondition(keys.every(item => item.status === 'ACTIVE'
      && Array.isArray(item.allowed_models) && item.allowed_models.every(model => model.startsWith('f5-image-'))))
  }
  const clientPlugins = listData(await operatorGET('/operator/v1/plugins?kind=client&limit=100'))
  const openaiClient = clientPlugins.find(item => item.manifest?.lifecycle === 'published'
    && item.manifest?.key?.id === 'openai-images' && item.client_permission === 'OPENAI')
  const platformClient = clientPlugins.find(item => item.manifest?.lifecycle === 'published'
    && item.manifest?.key?.id === 'platform-images' && item.client_permission === 'MEDIA2API')
  requireCondition(!!openaiClient && !!platformClient, 'Published OpenAI and M2A client protocols are required')
  const plugins = listData(await operatorGET('/operator/v1/plugins?kind=provider&limit=100'))
  const platformPlugin = plugins.find(item => item.manifest?.lifecycle === 'published'
    && item.provider_binding?.protocol === 'MEDIA2API' && item.manifest?.capabilities?.includes('image.generate'))
  requireCondition(typeof platformPlugin?.provider_binding?.adapter_revision === 'string', 'Published M2A provider protocol is required')
  const adapterRevision = platformPlugin.provider_binding.adapter_revision
  const pluginName = platformPlugin.manifest.protocol_family?.name ?? platformPlugin.manifest.name
  const pluginVersion = platformPlugin.manifest.key.version
  const pluginLabel = pluginName.toLowerCase().includes(pluginVersion.toLowerCase())
    ? pluginName : `${pluginName} · ${pluginVersion}`
  await providerStats()
  const objectHealth = await fetch(`${objectOrigin}/minio/health/live`, { redirect: 'error', signal: AbortSignal.timeout(10_000) })
  requireCondition(objectHealth.ok)
  verified.push('isolated direct and proxied tenant', 'published OpenAI and M2A client protocols', 'published M2A provider catalog', 'object store reachable')
  await mkdir(artifactDirectory, { recursive: false })
  reportFile = join(artifactDirectory, 'browser-manual-result.json')

  stage = 'browser-launch'
  browser = await chromium.launch({ headless: true, ...(browserChannel ? { channel: browserChannel } : {}) })
  const context = await browser.newContext({ viewport: { width: 1440, height: 1000 }, serviceWorkers: 'block' })
  const page = await context.newPage()
  page.setDefaultTimeout(20_000)
  let pageErrors = 0
  let apiResponses = 0
  let failedAPIResponses = 0
  let unexpectedRequests = 0
  let publicCreates = 0
  page.on('pageerror', () => { pageErrors += 1 })
  page.on('request', request => {
    const url = new URL(request.url())
    if (url.protocol === 'http:' || url.protocol === 'https:') {
      if (![frontendOrigin, objectOrigin].includes(url.origin)) unexpectedRequests += 1
      if (url.pathname === '/v1/jobs' && request.method() === 'POST') publicCreates += 1
    }
  })
  page.on('response', async response => {
    const path = new URL(response.url()).pathname
    if (path.startsWith('/operator/v1/') || path.startsWith('/v1/')) {
      apiResponses += 1
      if (response.status() >= 400) {
        failedAPIResponses += 1
        const failure = { path, status: response.status() }
        const body = await response.json().catch(() => null)
        for (const key of ['code', 'message']) {
          let value = String(body?.error?.[key] ?? '').slice(0, 600)
          for (const secret of privateValues) if (secret) value = value.replaceAll(secret, '[redacted]')
          failure[key] = value
        }
        failedResponses.push(failure)
      }
    }
  })
  async function connect() {
    await expect(page.getByRole('form', { name: '登录', exact: true })).toBeVisible()
    await page.getByLabel('管理令牌', { exact: true }).fill(runtime.operator_token)
    await page.getByRole('button', { name: '登录', exact: true }).click()
    await expect(page.getByRole('button', { name: '退出登录', exact: true })).toBeVisible()
  }
  async function navigate(name) {
    await page.getByRole('navigation', { name: '主导航', exact: true }).getByRole('link', { name, exact: true }).click()
  }
  async function selectProjection(label) {
    await page.getByRole('combobox', { name: '结果投影', exact: true }).click()
    await page.getByRole('option', { name: label, exact: true }).click()
  }
  async function safeScreenshot(name) {
    await expect(page.getByRole('dialog')).toHaveCount(0)
    const visibleText = await page.locator('body').innerText()
    requireCondition(!visibleText.includes(runtime.operator_token) && !visibleText.includes(dummyAPIKey))
    requireCondition(!issuedKey || !visibleText.includes(issuedKey))
    await page.screenshot({ path: join(artifactDirectory, name), fullPage: true,
      mask: [page.locator('input, textarea')], animations: 'disabled' })
  }
  async function checkStorage() {
    const storage = await context.storageState({ indexedDB: true })
    const sessionStorageText = await page.evaluate(() => JSON.stringify({ ...sessionStorage }))
    metadataHasNoSecrets([storage, sessionStorageText])
  }
  async function waitForSucceeded(jobID) {
    await expect(page.getByRole('status').filter({ hasText: /^已完成$/ })).toBeVisible({ timeout: 180_000 })
    await expect(page.getByRole('button', { name: '生成图片', exact: true })).toBeEnabled({ timeout: 30_000 })
    await expect(page.getByLabel('任务 ID', { exact: true })).toHaveValue(jobID)
    await expect(page.getByRole('alert')).toHaveCount(0)
    await expect(page.getByRole('button', { name: '取消任务', exact: true })).toHaveCount(0)
  }
  async function waitForImage() {
    const image = page.getByRole('img', { name: '生成结果 1', exact: true })
    await expect(image).toBeVisible()
    await expect.poll(() => image.evaluate(node => node.complete && node.naturalWidth > 0 && node.naturalHeight > 0)).toBe(true)
    return image
  }
  async function submitJob() {
    const responsePromise = page.waitForResponse(response => new URL(response.url()).pathname === '/v1/jobs'
      && response.request().method() === 'POST')
    await page.getByRole('button', { name: '生成图片', exact: true }).click()
    const response = await responsePromise
    const job = await response.json()
    const errorCode = job?.error && typeof job.error.code === 'string' ? job.error.code : 'unknown'
    requireCondition(response.ok(), `Job creation returned HTTP ${response.status()} (${errorCode})`)
    resourceID(job.id, 'job')
    requireCondition(job.model === publicModel)
    return job
  }

  stage = 'login-and-create-channel'
  await page.goto(`${frontendOrigin}/channels`)
  stage = 'login'
  await connect()
  stage = 'open-channel-editor'
  await page.locator('header').filter({ has: page.getByRole('heading', { name: '上游渠道', exact: true }) })
    .getByRole('button', { name: '新增渠道', exact: true }).click()
  let dialog = page.getByRole('dialog', { name: '新增渠道', exact: true })
  stage = 'select-channel-plugin'
  await dialog.getByRole('combobox', { name: '渠道协议插件' }).click()
  stage = 'choose-channel-plugin-option'
  await page.getByRole('option', { name: pluginLabel, exact: true }).click()
  stage = 'fill-channel-connection'
  await dialog.getByLabel('渠道名称', { exact: true }).fill(channelName)
  await dialog.getByLabel('上游地址', { exact: true }).fill(runtime.upstream_base_url)
  stage = 'submit-channel'
  await dialog.getByLabel('上游 Key', { exact: true }).fill(dummySecret)
  await dialog.getByRole('button', { name: '新增渠道', exact: true }).click()
  dialog = page.getByRole('dialog', { name: channelName, exact: true })
  await expect(dialog.getByRole('region', { name: '渠道配置', exact: true })).toBeVisible()
  const channelID = resourceID(new URL(page.url()).searchParams.get('channel'), 'chn')

  stage = 'create-public-model-and-route'
  await dialog.getByRole('button', { name: '渠道模型', exact: true }).click()
  await expect(dialog.getByRole('button', { name: '添加一行', exact: true })).toBeVisible()
  stage = 'enter-channel-model'
  await dialog.getByRole('button', { name: '添加一行', exact: true }).click()
  await dialog.getByLabel('对外名称 1', { exact: true }).fill(publicModel)
  await dialog.getByLabel('上游模型 1', { exact: true }).fill(upstreamModel)
  stage = 'save-channel-model'
  await dialog.getByRole('button', { name: '保存模型', exact: true }).click()
  stage = 'confirm-channel-model-save'
  await expect(dialog.getByText('映射已保存', { exact: true })).toBeVisible()
  stage = 'verify-channel-model-persistence'
  const persistedModelPage = await operatorGET(`${tenantBase}/public-models?limit=100`)
  requireCondition(Array.isArray(persistedModelPage?.data), 'Public model list did not return an array')
  const persistedModels = listData(persistedModelPage)
  const selectedModel = persistedModels.find(item => item.public_id === publicModel)
  requireCondition(!!selectedModel, 'Saved model missing from public model list')
  const modelID = resourceID(selectedModel.id, 'pm')
  requireCondition(typeof selectedModel.active_revision_id === 'string', 'Saved model has no active revision')
  const revisionID = resourceID(selectedModel.active_revision_id, 'mr')
  await dialog.getByRole('button', { name: '关闭', exact: true }).click()
  await expect(dialog).toHaveCount(0)
  await expect(page).toHaveURL(`${frontendOrigin}/channels`)
  await safeScreenshot('models-desktop.png')

  stage = 'create-client-key'
  await navigate('API 密钥')
  await page.getByRole('button', { name: '创建 Key', exact: true }).first().click()
  dialog = page.getByRole('dialog', { name: '创建接入 Key', exact: true })
  await dialog.getByRole('checkbox', { name: publicModel, exact: true }).check()
  await dialog.getByRole('button', { name: '创建 Key', exact: true }).click()
  const created = page.getByRole('dialog', { name: '接入 Key 已创建', exact: true })
  await expect(created).toBeVisible()
  issuedKey = (await created.locator('code').textContent())?.trim() ?? ''
  privateValues.push(issuedKey)
  requireCondition(issuedKey.startsWith('m2a_') && issuedKey.length >= 32)
  await checkStorage()
  await created.getByRole('button', { name: '完成', exact: true }).click()
  await expect(created).toHaveCount(0)
  requireCondition(!(await page.locator('body').innerText()).includes(issuedKey))
  const persistedKeys = listData(await operatorGET(`${tenantBase}/client-keys?limit=100`))
  const clientKey = persistedKeys.find(item => item.allowed_models.length === 1 && item.allowed_models[0] === publicModel)
  const clientKeyID = resourceID(clientKey?.id, 'ck')
  requireCondition(clientKey.status === 'ACTIVE')
  // The playground exercises the internal Unified Async job seam, which is
  // intentionally not a selectable public client protocol. An unrestricted
  // fixture Key lets the page use that seam without exposing it in the UI.
  requireCondition(clientKey.protocol_mode === 'ALL' && clientKey.allowed_protocols.length === 0)
  metadataHasNoSecrets(persistedKeys)
  verified.push('configuration created through browser', 'client key authorized for model', 'key shown once and held in memory only')

  stage = 'reload-and-verify-persisted-configuration'
  await page.reload()
  await connect()
  requireCondition(!(await page.locator('body').innerText()).includes(issuedKey))
  await navigate('上游渠道')
  await page.getByRole('button', { name: channelName, exact: true }).click()
  dialog = page.getByRole('dialog', { name: channelName, exact: true })
  // The configured address is an input value, separate from the official URL hint.
  await expect(dialog.getByLabel('上游地址', { exact: true })).toHaveValue(runtime.upstream_base_url)
  await dialog.getByRole('button', { name: '渠道模型', exact: true }).click()
  await expect(dialog.getByLabel('对外名称 1', { exact: true })).toHaveValue(publicModel)
  await expect(dialog.getByLabel('上游模型 1', { exact: true })).toHaveValue(upstreamModel)
  await dialog.getByRole('button', { name: '关闭', exact: true }).click()
  await expect(dialog).toHaveCount(0)
  await expect(page).toHaveURL(`${frontendOrigin}/channels`)
  const channels = listData(await operatorGET(`${tenantBase}/channels?limit=100`))
  const persistedChannel = channels.find(item => item.id === channelID)
  requireCondition(persistedChannel?.protocol === 'MEDIA2API' && persistedChannel.status === 'ACTIVE' && persistedChannel.base_url === runtime.upstream_base_url)
  // A channel has one current upstream Key. The credentials endpoint is a
  // single metadata object, not a paginated resource collection.
  const credential = await operatorGET(`${tenantBase}/channels/${channelID}/credentials`)
  resourceID(credential?.id, 'cred')
  requireCondition(credential.name === 'default' && credential.status === 'ACTIVE' && credential.secret_configured === true)
  metadataHasNoSecrets(credential)
  const models = listData(await operatorGET(`${tenantBase}/public-models?limit=100`))
  requireCondition(models.find(item => item.id === modelID)?.active_revision_id === revisionID)
  const revisions = listData(await operatorGET(`${tenantBase}/public-models/${modelID}/revisions?limit=100`))
  const revision = revisions.find(item => item.id === revisionID)
  requireCondition(revision?.revision === 1 && revision.status === 'PUBLISHED' && revision.scheduling_domain_id === 'm2a:{img:000}')
  requireCondition(revision.capabilities.media_kind === 'image' && revision.capabilities.max_outputs === 2147483647
    && revision.capabilities.max_inputs === 2147483647 && revision.capabilities.supports_mask === true
    && ['generate', 'edit', 'variation', 'upscale'].every(operation => revision.capabilities.operations.includes(operation)))
  const routes = listData(await operatorGET(`${tenantBase}/model-revisions/${revisionID}/routes?limit=100`))
  requireCondition(routes.length === 1 && routes[0].channel_id === channelID && routes[0].adapter_revision === adapterRevision && routes[0].upstream_model_id === upstreamModel && routes[0].status === 'ACTIVE')
  verified.push('configuration survives reload and login', 'first revision active in default scheduling domain', 'route uses catalog adapter revision', 'credential metadata contains no secret')

  stage = 'generate-image-through-playground'
  await navigate('测试运行')
  await page.getByLabel('服务地址', { exact: true }).fill(frontendOrigin)
  await page.getByLabel('下游接入 Key', { exact: true }).fill(issuedKey)
  await page.getByLabel('模型 ID', { exact: true }).fill(publicModel)
  await page.getByLabel('提示词', { exact: true }).fill(`F5 acceptance image ${nonce}`)
  await selectProjection('图片 URL')
  const statsBefore = await providerStats()
  const first = await submitJob()
  const jobID = first.id
  stage = 'wait-for-generated-job'
  await waitForSucceeded(jobID)
  const image = await waitForImage()
  stage = 'download-object-store-image'
  const imageURL = new URL(await image.getAttribute('src'))
  requireCondition(imageURL.origin === objectOrigin, `Image origin ${imageURL.origin} differs from fixture object store ${objectOrigin}`)
  const imageResponse = await fetch(imageURL, { redirect: 'error', signal: AbortSignal.timeout(15_000) })
  const objectContentType = imageResponse.headers.get('content-type')?.split(';')[0].trim()
  // The current byte-store contract has no MIME parameter, so MinIO serves
  // application/octet-stream. Verify actual PNG bytes and browser decoding.
  requireCondition(imageResponse.ok && ['image/png', 'application/octet-stream'].includes(objectContentType), 'Unexpected object download status or content type')
  const urlImageBytes = Buffer.from(await imageResponse.arrayBuffer())
  requireCondition(urlImageBytes.subarray(0, 8).equals(Buffer.from([137, 80, 78, 71, 13, 10, 26, 10])), 'Downloaded object must contain PNG bytes')
  await safeScreenshot('playground-url-desktop.png')
  const statsAfter = await providerStats()
  requireCondition(statsAfter.submits - statsBefore.submits === 1 && statsAfter.polls > statsBefore.polls)
  const job = await publicGET(`/v1/jobs/${jobID}`)
  requireCondition(job.id === jobID && job.model === publicModel && job.status === 'SUCCEEDED')
  verified.push('real async Job reaches SUCCEEDED', 'URL image loads from host object store', 'one upstream Submit and at least one Poll')

  stage = 'query-same-job-through-playground'
  await page.getByRole('button', { name: '刷新状态', exact: true }).click()
  await waitForSucceeded(jobID)
  await waitForImage()

  stage = 'repeat-generation-creates-new-job'
  const repeated = await submitJob()
  requireCondition(repeated.id !== jobID)
  await waitForSucceeded(repeated.id)
  await waitForImage()
  const statsRepeated = await providerStats()
  requireCondition(statsRepeated.submits - statsBefore.submits === 2 && publicCreates === 2)
  verified.push('same request submitted twice creates two independent Jobs')

  stage = 'verify-base64-and-metadata-projections'
  const base64Result = await publicGET(`/v1/jobs/${jobID}/artifacts?projection=base64`)
  const metadataResult = await publicGET(`/v1/jobs/${jobID}/artifacts?projection=metadata`)
  const base64Artifact = listData(base64Result)[0]
  const metadataArtifact = listData(metadataResult)[0]
  requireCondition(base64Result.data.length === 1 && metadataResult.data.length === 1)
  requireCondition(base64Artifact.id === metadataArtifact.id && base64Artifact.media_type === 'image/png')
  requireCondition(typeof base64Artifact.b64_json === 'string' && base64Artifact.b64_json.length > 0)
  requireCondition(!metadataArtifact.b64_json && !metadataArtifact.url)
  const imageBytes = Buffer.from(base64Artifact.b64_json, 'base64')
  requireCondition(imageBytes.subarray(0, 8).equals(Buffer.from([137, 80, 78, 71, 13, 10, 26, 10])))
  requireCondition(imageBytes.equals(urlImageBytes))
  requireCondition(Number(metadataArtifact.size_bytes) === imageBytes.length)
  await selectProjection('Base64')
  await page.getByRole('button', { name: '刷新状态', exact: true }).click()
  await waitForSucceeded(jobID)
  const base64Image = await waitForImage()
  requireCondition((await base64Image.getAttribute('src')).startsWith('data:image/png;base64,'))
  await selectProjection('仅元数据')
  await page.getByRole('button', { name: '刷新状态', exact: true }).click()
  await waitForSucceeded(jobID)
  await expect(page.getByRole('img', { name: '生成结果 1', exact: true })).toHaveCount(0)
  await expect(page.getByText(metadataArtifact.id, { exact: true })).toBeVisible()
  const statsProjected = await providerStats()
  requireCondition(statsProjected.submits === statsRepeated.submits && statsProjected.polls === statsRepeated.polls)
  verified.push('Base64 bytes equal downloaded MinIO URL bytes and render in UI', 'metadata has same artifact without image payload', 'projection reads create no provider work')

  stage = 'browser-storage-and-layout'
  await checkStorage()
  await selectProjection('图片 URL')
  await page.getByRole('button', { name: '刷新状态', exact: true }).click()
  await waitForSucceeded(jobID)
  await waitForImage()
  await page.setViewportSize({ width: 390, height: 844 })
  requireCondition(await page.evaluate(() => document.documentElement.scrollWidth <= (visualViewport?.width ?? innerWidth) + 1))
  await safeScreenshot('playground-url-mobile.png')

  stage = 'cancel-provider-pending-job-through-playground'
  await page.setViewportSize({ width: 1440, height: 1000 })
  await page.getByRole('button', { name: '新建测试运行', exact: true }).click()
  await page.getByLabel('提示词', { exact: true }).fill(`F5 pending cancellation ${nonce}`)
  const statsBeforeCancel = await providerStats()
  const cancelJob = await submitJob()
  requireCondition(cancelJob.id !== jobID)
  // The fixture must leave enough processing polls (recommended: 10) for a
  // real upstream operation to become pending before the browser cancels it.
  await expect.poll(async () => (await publicGET(`/v1/jobs/${cancelJob.id}`)).status,
    { timeout: 90_000, intervals: [250, 500, 1000] }).toBe('PROVIDER_PENDING')
  const cancelResponsePromise = page.waitForResponse(response => new URL(response.url()).pathname === `/v1/jobs/${cancelJob.id}/cancel`
    && response.request().method() === 'POST')
  await page.getByRole('button', { name: '取消任务', exact: true }).click()
  const cancelResponse = await cancelResponsePromise
  requireCondition(cancelResponse.ok())
  const cancelAccepted = await cancelResponse.json()
  requireCondition(cancelAccepted.id === cancelJob.id && cancelAccepted.cancel_requested === true)
  const cancellationStatuses = []
  await expect.poll(async () => {
    const current = await publicGET(`/v1/jobs/${cancelJob.id}`)
    const stats = await providerStats()
    if (cancellationStatuses.at(-1) !== current.status) cancellationStatuses.push(current.status)
    cancellationDiagnostics = {
      job_status: current.status,
      cancel_requested: current.cancel_requested === true,
      observed_statuses: cancellationStatuses.slice(-8),
      provider_submit_delta: stats.submits - statsBeforeCancel.submits,
      provider_poll_delta: stats.polls - statsBeforeCancel.polls,
      provider_cancel_delta: stats.cancels - statsBeforeCancel.cancels,
    }
    return current.status
  }, { timeout: 45_000, intervals: [500, 1000, 2000] }).toBe('CANCELED')
  await expect(page.getByRole('status').filter({ hasText: /^已取消$/ })).toBeVisible({ timeout: 5_000 })
  await expect(page.getByRole('button', { name: '生成图片', exact: true })).toBeEnabled()
  await expect(page.getByRole('button', { name: '取消任务', exact: true })).toHaveCount(0)
  await expect(page.getByRole('img', { name: '生成结果 1', exact: true })).toHaveCount(0)
  await expect(page.getByRole('alert')).toHaveCount(0)
  const canceledJob = await publicGET(`/v1/jobs/${cancelJob.id}`)
  requireCondition(canceledJob.status === 'CANCELED' && canceledJob.cancel_requested === true)
  const statsAfterCancel = await providerStats()
  requireCondition(statsAfterCancel.submits - statsBeforeCancel.submits === 1 && statsAfterCancel.cancels > statsBeforeCancel.cancels)
  requireCondition(publicCreates === 3)
  await safeScreenshot('playground-canceled-desktop.png')
  await checkStorage()
  verified.push('browser cancels real PROVIDER_PENDING Job', 'provider Cancel observed and Job reaches CANCELED')

  stage = 'verify-browser-cleanliness-after-cancellation'
  requireCondition(pageErrors === 0 && failedAPIResponses === 0 && unexpectedRequests === 0)
  await page.reload()
  await connect()
  await expect(page.getByLabel('下游接入 Key', { exact: true })).toHaveValue('')
  await checkStorage()
  verified.push('no persistent browser secrets', 'no page errors or failed API responses', 'mobile no overflow', 'client key cleared after reload')

  const report = {
    passed: true, verified_at: new Date().toISOString(), compose_project: runtime.compose_project,
    tenant_id: runtime.tenant_id, channel_id: channelID, credential_id: credential.id,
    public_model: publicModel, model_id: modelID, revision_id: revisionID, adapter_revision: adapterRevision,
    client_key_id: clientKeyID, job_id: jobID, artifact_id: metadataArtifact.id,
    artifact_bytes: imageBytes.length, object_content_type: objectContentType,
    artifact_sha256: createHash('sha256').update(imageBytes).digest('hex'),
    provider_submit_delta: statsRepeated.submits - statsBefore.submits,
    provider_poll_delta: statsRepeated.polls - statsBefore.polls,
    api_responses: apiResponses, browser_job_submissions: publicCreates, checks: verified,
    cancellation: { job_id: cancelJob.id, observed_status_before: 'PROVIDER_PENDING', final_status: canceledJob.status,
      provider_submit_delta: statsAfterCancel.submits - statsBeforeCancel.submits,
      provider_cancel_delta: statsAfterCancel.cancels - statsBeforeCancel.cancels },
    screenshots: ['models-desktop.png', 'playground-url-desktop.png', 'playground-url-mobile.png', 'playground-canceled-desktop.png'],
  }
  metadataHasNoSecrets(report)
  stage = 'write-safe-report'
  await writeFile(reportFile, `${JSON.stringify(report, null, 2)}\n`, { mode: 0o600 })
  issuedKey = ''
  console.log(JSON.stringify(report))
} catch (error) {
  // Avoid full response bodies, traces and failure screenshots. Keep only a
  // bounded diagnostic with all known credentials redacted and no action log.
  let diagnostic = String(error?.stack ?? error?.message ?? 'Acceptance assertion failed').split('Call log:')[0].slice(0, 1800)
  for (const value of privateValues) if (value) diagnostic = diagnostic.replaceAll(value, '[redacted]')
  const report = { passed: false, stage, diagnostic, ...(cancellationDiagnostics ? { cancellation_diagnostics: cancellationDiagnostics } : {}), failed_responses: failedResponses, checks: verified, message: 'Local F5 acceptance failed; inspect the named stage. No automatic retry or cleanup was performed.' }
  if (reportFile) await writeFile(reportFile, `${JSON.stringify(report, null, 2)}\n`, { mode: 0o600 }).catch(() => {})
  console.error(JSON.stringify(report))
  process.exitCode = 1
} finally {
  await browser?.close().catch(() => {})
}
