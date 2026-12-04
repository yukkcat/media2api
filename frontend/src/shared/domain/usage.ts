import { OperatorError } from '@/shared/api/transport'
export { formatDuration } from '@/shared/domain/formatting'
export { protocolDisplayName as protocolLabel } from './protocol-display'

export type UsageDeliveryMode = 'UPSTREAM_URL' | 'LOCAL_URL' | 'OBJECT_URL' | 'BASE64_DIRECT' | 'BASE64_STORED' | 'ARTIFACT'
export type UsageUpstreamFormat = 'URL' | 'BASE64'
export type UsageDurationTone = 'fast' | 'medium' | 'slow' | 'neutral'

export type UsageJob = {
  id: string; tenant_id: string; request_id: string; client_key_id: string; client_key_prefix: string
  downstream_protocol: string; upstream_protocol?: string; model: string; upstream_model?: string
  channel_id?: string; channel_name?: string; media_kind: string; operation: string; is_stream?: boolean; status: string
  created_at: string; updated_at: string; completed_at?: string; duration_ms?: number
  expected_outputs: number; output_count: number; delivered_outputs?: number; delivery_mode?: UsageDeliveryMode
  upstream_delivery_format?: UsageUpstreamFormat; storage_profile_name?: string; artifacts?: UsageArtifact[]; preview_urls?: string[]
  client_status_code?: number; upstream_status_code?: number
  input_tokens?: string; output_tokens?: string; response_format?: string
}
export type UsageAttempt = {
  id: string; sequence: number; channel_id: string; channel_name: string; protocol: string
  upstream_model_id: string; status: string; provider_request_id?: string; error_code?: string; error_message?: string
  upstream_status?: number; failure_class?: string; retry_scope?: string; provider_liability?: string
  created_at: string; submitted_at?: string; terminal_at?: string
}
export type UsageArtifact = {
  id: string; content_status: string; retention_status: string; media_type: string; created_at: string
  size_bytes?: number | string; width?: number; height?: number; storage_location?: 'NONE' | 'LOCAL' | 'OBJECT'; storage?: OutputStorage
}
export type OutputStorage = { expires_at: string }

export type UsageContractDocument = { body: string; truncated: boolean }
export type UsageExchangeBodyState = 'complete' | 'empty' | 'too_large' | 'invalid_json' | 'non_json' | 'interrupted'
export type UsageExchange = {
  request_id: string; method: string; path: string; request_content_type: string; request_headers: Record<string, string>; request_body: string; request_body_state: UsageExchangeBodyState | 'not_recorded'; status: number; content_type: string
  headers: Record<string, string>; body: string; body_state: UsageExchangeBodyState; created_at: string
}
export type UsageProviderExchange = {
  request_id: string; attempt_id: string; operation: 'submit' | 'poll' | 'cancel' | 'reconcile'; method: string; path: string
  request_content_type: string; request_headers: Record<string, string>; request_body: string; request_body_state: UsageExchangeBodyState
  response_status?: number; response_content_type: string; response_headers: Record<string, string>; response_body: string
  response_body_state: UsageExchangeBodyState; created_at: string
}
export type UsageDetail = { job: UsageJob; prompt: string; prompt_truncated: boolean; image_request?: UsageContractDocument; image_result?: UsageContractDocument; exchanges?: UsageExchange[]; provider_exchanges?: UsageProviderExchange[]; error_code?: string; error_message?: string; attempts: UsageAttempt[]; artifacts: UsageArtifact[]; attempts_truncated: boolean; artifacts_truncated: boolean }

function object(value: unknown): Record<string, unknown> { if (!value || typeof value !== 'object' || Array.isArray(value)) throw new Error('invalid object'); return value as Record<string, unknown> }
function text(value: unknown): string { if (typeof value !== 'string') throw new Error('invalid text'); return value }
function id(value: unknown, prefix: string): string { const result = text(value); if (!new RegExp(`^${prefix}_[0-9A-HJKMNP-TV-Z]{26}$`).test(result)) throw new Error('invalid id'); return result }
function integer(value: unknown, minimum = 0): number { if (typeof value !== 'number' || !Number.isSafeInteger(value) || value < minimum) throw new Error('invalid integer'); return value }
function optionalHTTPStatus(item: Record<string, unknown>): number | undefined {
  if (item.upstream_status === undefined) return undefined
  const status = integer(item.upstream_status, 100)
  if (status > 599) throw new Error('invalid upstream status')
  return status
}
function optionalStatusCode(item: Record<string, unknown>, key: string): number | undefined {
  const value = item[key]
  if (value === undefined || value === null) return undefined
  const status = integer(value, 100)
  if (status > 599) throw new Error(`invalid ${key}`)
  return status
}
function optionalTokenCount(item: Record<string, unknown>, key: string): string | undefined {
  if (item[key] === undefined) return undefined
  const value = text(item[key])
  if (!/^\d+$/.test(value)) throw new Error(`invalid ${key}`)
  return value
}
function bool(value: unknown): boolean { if (typeof value !== 'boolean') throw new Error('invalid boolean'); return value }
function date(value: unknown): string { const result = text(value); if (!Number.isFinite(Date.parse(result))) throw new Error('invalid date'); return result }
function optionalText(item: Record<string, unknown>, key: string): string | undefined { return item[key] === undefined ? undefined : text(item[key]) }
function optionalDate(item: Record<string, unknown>, key: string): string | undefined { return item[key] === undefined ? undefined : date(item[key]) }
function guarded<T>(read: () => T): T { try { return read() } catch { throw new OperatorError(200, 'invalid_response', '管理服务返回的使用日志不完整，请刷新重试。') } }

function readUsageArtifact(value: unknown): UsageArtifact {
  const row = object(value), size = row.size_bytes
  if (size !== undefined && !(typeof size === 'number' && Number.isSafeInteger(size) && size >= 0) && !(typeof size === 'string' && /^\d+$/.test(size))) throw new Error('invalid artifact size')
  const storageLocation = row.storage_location
  if (storageLocation !== undefined && !['NONE', 'LOCAL', 'OBJECT'].includes(text(storageLocation))) throw new Error('invalid storage location')
  return { id: id(row.id, 'art'), content_status: text(row.content_status), retention_status: text(row.retention_status), media_type: text(row.media_type), created_at: date(row.created_at), size_bytes: size as number | string | undefined, width: row.width === undefined ? undefined : integer(row.width, 1), height: row.height === undefined ? undefined : integer(row.height, 1), storage_location: storageLocation as UsageArtifact['storage_location'], storage: row.expires_at === undefined ? undefined : { expires_at: date(row.expires_at) } }
}

function readUsageArtifacts(value: unknown): UsageArtifact[] {
  if (!Array.isArray(value) || value.length > 100) throw new Error('invalid artifacts')
  return value.map(readUsageArtifact)
}

function readPreviewURLs(value: unknown): string[] | undefined {
  if (value === undefined) return undefined
  if (!Array.isArray(value) || value.length > 8) throw new Error('invalid preview_urls')
  return value.map(entry => {
    const raw = text(entry)
    if (raw.length > 2048 || !/^https?:\/\//i.test(raw)) throw new Error('invalid preview_url')
    return raw
  })
}

function readContractDocument(value: unknown): UsageContractDocument | undefined {
  if (value === undefined) return undefined
  const item = object(value), body = text(item.body)
  if ([...body].length > 65536) throw new Error('oversized image contract')
  return { body, truncated: bool(item.truncated) }
}

function readUsageExchange(value: unknown): UsageExchange {
  const row = object(value), headersValue = object(row.headers), headers: Record<string, string> = {}
  if (Object.keys(headersValue).length > 16) throw new Error('oversized response headers')
  for (const [name, header] of Object.entries(headersValue)) {
    if (!/^[a-z0-9-]{1,128}$/i.test(name)) throw new Error('invalid response header name')
    const value = text(header)
    if (value.length > 4096) throw new Error('oversized response header')
    headers[name] = value
  }
  const method = text(row.method), path = text(row.path), requestContentType = row.request_content_type === undefined ? '' : text(row.request_content_type), requestBody = row.request_body === undefined ? '' : text(row.request_body), status = integer(row.status, 100), contentType = text(row.content_type), body = text(row.body)
  if (!/^[A-Z]{3,10}$/.test(method) || !path.startsWith('/') || path.length > 2048 || path.includes('?') || status > 599 || requestContentType.length > 256 || requestBody.length > 16384 || contentType.length > 256 || body.length > 16384) throw new Error('invalid response exchange')
  const requestBodyState = row.request_body_state === undefined ? 'not_recorded' : text(row.request_body_state)
  if (!['complete', 'empty', 'too_large', 'invalid_json', 'non_json', 'interrupted', 'not_recorded'].includes(requestBodyState)) throw new Error('invalid request body state')
  const bodyState = text(row.body_state)
  if (!['complete', 'empty', 'too_large', 'invalid_json', 'non_json', 'interrupted'].includes(bodyState)) throw new Error('invalid response body state')
  if (requestBodyState !== 'complete' && requestBody !== '') throw new Error('unexpected request body')
  if (bodyState !== 'complete' && body !== '') throw new Error('unexpected response body')
  return { request_id: id(row.request_id, 'req'), method, path, request_content_type: requestContentType, request_headers: row.request_headers === undefined ? {} : readSafeHeaders(row.request_headers, 64), request_body: requestBody, request_body_state: requestBodyState as UsageExchange['request_body_state'], status, content_type: contentType, headers, body, body_state: bodyState as UsageExchangeBodyState, created_at: date(row.created_at) }
}

function readUsageExchanges(value: unknown): UsageExchange[] {
  if (!Array.isArray(value) || value.length > 100) throw new Error('invalid HTTP exchanges')
  const exchanges = value.map(readUsageExchange)
  if (new Set(exchanges.map(item => item.request_id)).size !== exchanges.length) throw new Error('duplicate HTTP exchange')
  return exchanges
}

function readSafeHeaders(value: unknown, maxHeaders = 16): Record<string, string> {
  const source = object(value), headers: Record<string, string> = {}
  if (Object.keys(source).length > maxHeaders) throw new Error('oversized exchange headers')
  for (const [name, header] of Object.entries(source)) {
    if (!/^[a-z0-9-]{1,128}$/i.test(name)) throw new Error('invalid exchange header name')
    const value = text(header)
    if (value.length > 512) throw new Error('oversized exchange header')
    headers[name] = value
  }
  return headers
}

function readUsageProviderExchange(value: unknown): UsageProviderExchange {
  const row = object(value), method = text(row.method), path = text(row.path)
  const requestState = text(row.request_body_state), responseState = text(row.response_body_state)
  const requestBody = text(row.request_body), responseBody = text(row.response_body)
  const operation = text(row.operation)
  const responseStatus = row.response_status === undefined || row.response_status === null ? undefined : integer(row.response_status, 100)
  if (!['submit', 'poll', 'cancel', 'reconcile'].includes(operation) || !/^[A-Z]{1,16}$/.test(method) || !path.startsWith('/') || path.includes('?') || path.length > 2048 ||
    !['complete', 'empty', 'too_large', 'invalid_json', 'non_json', 'interrupted'].includes(requestState) ||
    !['complete', 'empty', 'too_large', 'invalid_json', 'non_json', 'interrupted'].includes(responseState) ||
    requestBody.length > 16384 || responseBody.length > 16384 || responseStatus !== undefined && responseStatus > 599) throw new Error('invalid provider exchange')
  if (requestState !== 'complete' && requestBody !== '' || responseState !== 'complete' && responseBody !== '') throw new Error('unexpected exchange body')
  return {
    request_id: id(row.request_id, 'req'), attempt_id: id(row.attempt_id, 'att'), operation: operation as UsageProviderExchange['operation'],
    method, path, request_content_type: text(row.request_content_type), request_headers: readSafeHeaders(row.request_headers),
    request_body: requestBody, request_body_state: requestState as UsageExchangeBodyState,
    response_status: responseStatus, response_content_type: text(row.response_content_type), response_headers: readSafeHeaders(row.response_headers),
    response_body: responseBody, response_body_state: responseState as UsageExchangeBodyState, created_at: date(row.created_at),
  }
}

function readUsageProviderExchanges(value: unknown): UsageProviderExchange[] {
  if (!Array.isArray(value) || value.length > 100) throw new Error('invalid provider HTTP exchanges')
  const exchanges = value.map(readUsageProviderExchange)
  if (new Set(exchanges.map(item => item.request_id)).size !== exchanges.length) throw new Error('duplicate provider exchange')
  return exchanges
}

const validDeliveryModes = new Set<UsageDeliveryMode>(['UPSTREAM_URL', 'LOCAL_URL', 'OBJECT_URL', 'BASE64_DIRECT', 'BASE64_STORED', 'ARTIFACT'])
const validUpstreamFormats = new Set<UsageUpstreamFormat>(['URL', 'BASE64'])

function optionalDeliveryMode(item: Record<string, unknown>): UsageDeliveryMode | undefined {
  if (item.delivery_mode === undefined || item.delivery_mode === '') return undefined
  const value = text(item.delivery_mode) as UsageDeliveryMode
  if (!validDeliveryModes.has(value)) throw new Error('invalid delivery_mode')
  return value
}

function optionalUpstreamFormat(item: Record<string, unknown>): UsageUpstreamFormat | undefined {
  if (item.upstream_delivery_format === undefined || item.upstream_delivery_format === '') return undefined
  const value = text(item.upstream_delivery_format) as UsageUpstreamFormat
  if (!validUpstreamFormats.has(value)) throw new Error('invalid upstream_delivery_format')
  return value
}

// Allowlist only: list pages never retain prompts, native bodies, Base64 or raw JSON.
export function readUsageJob(value: unknown, tenant: string): UsageJob {
  return guarded(() => {
    const item = object(value)
    if (item.tenant_id !== tenant) throw new Error('invalid tenant')
    const created = date(item.created_at), completed = optionalDate(item, 'terminal_at')
    const elapsed = completed ? Date.parse(completed) - Date.parse(created) : undefined
    if (elapsed !== undefined && elapsed < 0) throw new Error('invalid duration')
    return {
      id: id(item.id, 'job'), tenant_id: id(item.tenant_id, 'ten'), request_id: id(item.request_id, 'req'),
      client_key_id: id(item.client_key_id, 'ck'), client_key_prefix: text(item.client_key_prefix),
      downstream_protocol: text(item.client_protocol), upstream_protocol: optionalText(item, 'provider_protocol'),
      model: text(item.public_model_id), upstream_model: optionalText(item, 'upstream_model_id'),
      channel_id: item.channel_id === undefined ? undefined : id(item.channel_id, 'chn'), channel_name: optionalText(item, 'channel_name'),
      media_kind: text(item.media_kind), operation: text(item.operation),
      is_stream: item.is_stream === undefined ? undefined : bool(item.is_stream),
      status: text(item.status), created_at: created,
      updated_at: date(item.updated_at), completed_at: completed, duration_ms: elapsed,
      expected_outputs: integer(item.expected_outputs), output_count: integer(item.artifact_count),
      delivered_outputs: item.delivered_outputs === undefined ? undefined : integer(item.delivered_outputs),
      delivery_mode: optionalDeliveryMode(item),
      upstream_delivery_format: optionalUpstreamFormat(item),
      storage_profile_name: optionalText(item, 'storage_profile_name'),
      client_status_code: optionalStatusCode(item, 'client_status_code'), upstream_status_code: optionalStatusCode(item, 'upstream_status_code'),
      input_tokens: optionalTokenCount(item, 'input_tokens'), output_tokens: optionalTokenCount(item, 'output_tokens'),
      response_format: optionalText(item, 'response_format'),
      artifacts: item.artifacts === undefined ? undefined : readUsageArtifacts(item.artifacts),
      preview_urls: readPreviewURLs(item.preview_urls),
    }
  })
}

export function readUsagePage(value: unknown, tenant: string): { object: 'list'; data: UsageJob[]; next_after?: string } {
  return guarded(() => {
    const page = object(value)
    if (page.object !== 'list' || !Array.isArray(page.data)) throw new Error('invalid page')
    return { object: 'list', data: page.data.map(item => readUsageJob(item, tenant)), next_after: page.next_after === undefined ? undefined : id(page.next_after, 'job') }
  })
}

export function readUsageDetail(value: unknown, tenant: string, jobID: string): UsageDetail {
  return guarded(() => {
    const item = object(value), job = readUsageJob(item.job, tenant)
    if (job.id !== jobID || !Array.isArray(item.attempts) || !Array.isArray(item.artifacts) || item.attempts.length > 100 || item.artifacts.length > 100) throw new Error('invalid detail')
    const prompt = text(item.prompt)
    if ([...prompt].length > 65536) throw new Error('oversized prompt')
    return {
      job, prompt, prompt_truncated: bool(item.prompt_truncated), error_code: optionalText(item, 'error_code'), error_message: optionalText(item, 'error_message'), attempts_truncated: bool(item.attempts_truncated), artifacts_truncated: bool(item.artifacts_truncated),
      image_request: readContractDocument(item.image_request), image_result: readContractDocument(item.image_result),
      exchanges: item.exchanges === undefined ? undefined : readUsageExchanges(item.exchanges),
      provider_exchanges: item.provider_exchanges === undefined ? undefined : readUsageProviderExchanges(item.provider_exchanges),
      attempts: item.attempts.map(value => {
        const row = object(value)
        return { id: id(row.id, 'att'), sequence: integer(row.sequence, 1), channel_id: id(row.channel_id, 'chn'), channel_name: text(row.channel_name), protocol: text(row.protocol), upstream_model_id: text(row.upstream_model_id), status: text(row.status), provider_request_id: optionalText(row, 'provider_request_id'), error_code: optionalText(row, 'error_code'), error_message: optionalText(row, 'error_message'), upstream_status: optionalHTTPStatus(row), failure_class: optionalText(row, 'failure_class'), retry_scope: optionalText(row, 'retry_scope'), provider_liability: optionalText(row, 'provider_liability'), created_at: date(row.created_at), submitted_at: optionalDate(row, 'submitted_at'), terminal_at: optionalDate(row, 'terminal_at') }
      }),
      artifacts: item.artifacts.map(readUsageArtifact),
    }
  })
}

export function readUsageFilterPage(value: unknown, tenant: string, resource: 'channels' | 'public-models' | 'client-keys') {
  return guarded(() => {
    const page = object(value), prefix = resource === 'channels' ? 'chn' : resource === 'client-keys' ? 'ck' : 'pm'
    if (page.object !== 'list' || !Array.isArray(page.data)) throw new Error('invalid page')
    return { data: page.data.map(value => { const row = object(value); if (row.tenant_id !== tenant) throw new Error('invalid tenant'); const identity = id(row.id, prefix); return { value: resource === 'public-models' ? text(row.public_id) : identity, label: resource === 'channels' ? text(row.name) : resource === 'public-models' ? text(row.public_id) : `${text(row.key_prefix)}•••• · ${identity.slice(-6)}` } }), next_after: page.next_after === undefined ? undefined : id(page.next_after, prefix) }
  })
}

export function formatUsageDate(value?: string): string { if (!value) return '—'; const stamp = new Date(value); return Number.isNaN(stamp.valueOf()) ? '—' : stamp.toLocaleString('zh-CN', { dateStyle: 'medium', timeStyle: 'short' }) }
export function statusDetailLabel(status: string, createdAt?: string, nowMs = Date.now()): string {
  if (status === 'QUEUED') {
    const created = createdAt ? Date.parse(createdAt) : NaN
    if (Number.isFinite(created) && nowMs - created >= 3000) return '排队等待'
    return '调度中'
  }
  return ({ CREATED: '已接收', PREPARING_INPUTS: '准备输入', RUNNING: '处理中', PROVIDER_PENDING: '上游处理中', STORING_ARTIFACTS: '保存结果', FINALIZING: '收尾中', RETRY_WAIT: '等待重试', RECONCILING: '校对中', CANCEL_REQUESTED: '取消中', SUCCEEDED: '成功', FAILED: '失败', CANCELED: '用户取消', REVIEW_REQUIRED: '等待确认上游结果' } as Record<string, string>)[status] ?? status
}
export function operationLabel(operation: string): string { return ({ GENERATE: '文生图', EDIT: '图片编辑', VARIATION: '图片变体', UPSCALE: '放大' } as Record<string, string>)[operation.toUpperCase()] ?? operation }

// Matches New API UsageLogsColumnDefs.jsx renderUseTime(seconds):
// < 101s -> green ('fast'), < 300s -> orange/yellow ('medium'), >= 300s -> red ('slow').
// Failed or canceled Jobs always highlight duration in red ('slow').
export function usageDurationTone(durationMs?: number, status?: string): UsageDurationTone {
  if (durationMs === undefined || !Number.isFinite(durationMs) || durationMs < 0) return 'neutral'
  if (status === 'FAILED' || status === 'CANCELED') return 'slow'
  const seconds = Math.floor(durationMs / 1000)
  if (seconds < 101) return 'fast'
  if (seconds < 300) return 'medium'
  return 'slow'
}

export function failureClassLabel(value?: string): string {
  if (!value) return '未记录'
  return ({ canceled: '已取消', transport: '网络传输', rate_limited: '上游限流', authentication: '认证失败', invalid_request: '参数错误', provider: '上游错误', internal: '平台内部错误' } as Record<string, string>)[value] ?? value
}

export function retryScopeLabel(value?: string): string {
  if (!value) return '未记录'
  return ({ none: '不重试', same_attempt: '同渠道安全重试', new_attempt_same_route: '重试当前路由', new_attempt_any_route: '可切换渠道重试', reconcile: '先查询 / 核对' } as Record<string, string>)[value] ?? value
}

export function providerLiabilityLabel(value?: string): string {
  if (!value) return '未记录'
  return ({ none: '无已确认费用', possible: '可能产生费用', confirmed: '已确认产生费用' } as Record<string, string>)[value] ?? value
}

export function statusLabel(status: string): string { return status === 'SUCCEEDED' ? '成功' : ['FAILED', 'CANCELED', 'REJECTED', 'RETRYABLE_FAILED'].includes(status) ? '失败' : '处理中' }

export type UsageDeliveryBadge = {
  mode: UsageDeliveryMode
  shortLabel: string
  label: string
  tone: 'upstream' | 'local' | 'object' | 'base64' | 'converted'
  converted: boolean
  stageSubtitle: string
  detail: string
}

type DeliveryInput = Pick<UsageJob, 'status' | 'delivery_mode' | 'upstream_delivery_format' | 'storage_profile_name' | 'response_format' | 'downstream_protocol' | 'artifacts'>

export function inferUsageDeliveryMode(item: Pick<UsageJob, 'status' | 'delivery_mode' | 'response_format' | 'downstream_protocol' | 'artifacts'>): UsageDeliveryMode | undefined {
  if (item.delivery_mode) return item.delivery_mode
  if (item.status !== 'SUCCEEDED') return undefined
  const available = (item.artifacts ?? []).filter(a => a.content_status === 'AVAILABLE')
  const hasObject = available.some(a => a.storage_location === 'OBJECT')
  const hasLocal = available.some(a => a.storage_location === 'LOCAL')
  const hasExternal = (item.artifacts ?? []).some(a => a.content_status === 'EXTERNAL')
  const fmt = item.response_format || (item.downstream_protocol === 'UNIFIED_ASYNC' ? 'ARTIFACT' : 'AUTO')
  if (fmt === 'BASE64' || (fmt === 'AUTO' && (item.downstream_protocol === 'GEMINI' || item.downstream_protocol === 'IMAGEN'))) {
    return hasObject || hasLocal ? 'BASE64_STORED' : 'BASE64_DIRECT'
  }
  if (fmt === 'ARTIFACT') {
    if (hasObject) return 'OBJECT_URL'
    if (hasLocal) return 'LOCAL_URL'
    if (hasExternal) return 'UPSTREAM_URL'
    return 'ARTIFACT'
  }
  if (hasObject) return 'OBJECT_URL'
  if (hasLocal) return 'LOCAL_URL'
  return 'UPSTREAM_URL'
}

export function resolveUsageDelivery(item: DeliveryInput): UsageDeliveryBadge | null {
  const mode = inferUsageDeliveryMode(item)
  if (!mode) return null
  const available = (item.artifacts ?? []).filter(a => a.content_status === 'AVAILABLE')
  const hasObject = mode === 'OBJECT_URL' || available.some(a => a.storage_location === 'OBJECT')
  const profileName = item.storage_profile_name?.trim() || ''
  const storageName = profileName || (hasObject ? '对象存储' : '本地')
  const objectUrlTarget = profileName ? (/url$/i.test(profileName) ? profileName : `${profileName} URL`) : '对象存储 URL'
  const upstream = item.upstream_delivery_format

  switch (mode) {
    case 'UPSTREAM_URL':
      return {
        mode,
        shortLabel: '上游 URL',
        label: '上游 URL（未落盘直通）',
        tone: 'upstream',
        converted: false,
        stageSubtitle: '响应转换（上游 URL 无落盘）',
        detail: '上下游均为 URL，直接返回上游图片链接，平台未落盘保存',
      }
    case 'BASE64_DIRECT':
      return {
        mode,
        shortLabel: 'Base64 直通',
        label: 'Base64 直通（未落盘）',
        tone: 'base64',
        converted: false,
        stageSubtitle: '响应转换（Base64 直通无落盘）',
        detail: '上下游均为 Base64，直接内联返回，平台未额外落盘保存',
      }
    case 'BASE64_STORED':
      if (upstream === 'URL') {
        return {
          mode,
          shortLabel: `URL → Base64 (${storageName})`,
          label: `URL → Base64（${storageName}转存）`,
          tone: 'converted',
          converted: true,
          stageSubtitle: `拉取上游 URL 落盘并转 Base64（${storageName}）`,
          detail: `上下游交付格式不一致：上游返回 URL，平台拉取保存至${storageName}后转为 Base64 返回客户端`,
        }
      }
      return {
        mode,
        shortLabel: `Base64 (已存${storageName})`,
        label: `Base64（已保存至${storageName}）`,
        tone: 'base64',
        converted: false,
        stageSubtitle: `${storageName}落盘与响应封装`,
        detail: `图片以 Base64 内联返回，同时按存储策略在${storageName}保留副本`,
      }
    case 'LOCAL_URL':
      if (upstream === 'BASE64') {
        return {
          mode,
          shortLabel: 'Base64 → 本地 URL',
          label: 'Base64 → 本地 URL（按需转换）',
          tone: 'converted',
          converted: true,
          stageSubtitle: 'Base64 本地落盘并生成访问链接',
          detail: '上下游交付格式不一致：上游返回 Base64，平台落盘保存至本地并生成 URL 返回客户端',
        }
      }
      if (upstream === 'URL') {
        return {
          mode,
          shortLabel: 'URL → 本地 URL',
          label: 'URL → 本地 URL（平台转存）',
          tone: 'local',
          converted: false,
          stageSubtitle: '拉取上游图片转存本地并生成链接',
          detail: '上游返回 URL，按平台策略转存至本地存储并通过平台链接交付',
        }
      }
      return {
        mode,
        shortLabel: '本地 URL',
        label: '本地 URL（平台托管）',
        tone: 'local',
        converted: false,
        stageSubtitle: '本地落盘与响应转换',
        detail: '图片保存在平台本地存储并通过平台链接交付',
      }
    case 'OBJECT_URL':
      if (upstream === 'BASE64') {
        return {
          mode,
          shortLabel: `Base64 → ${objectUrlTarget}`,
          label: `Base64 → ${objectUrlTarget}（按需转换）`,
          tone: 'converted',
          converted: true,
          stageSubtitle: `Base64 上传 ${storageName} 并生成链接`,
          detail: `上下游交付格式不一致：上游返回 Base64，平台上传至 ${storageName} 并生成托管链接返回客户端`,
        }
      }
      if (upstream === 'URL') {
        return {
          mode,
          shortLabel: `URL → ${objectUrlTarget}`,
          label: `URL → ${objectUrlTarget}（平台转存）`,
          tone: 'object',
          converted: false,
          stageSubtitle: `拉取上游图片上传 ${storageName} 并生成链接`,
          detail: `上游返回 URL，按平台策略转存至 ${storageName} 并通过托管链接交付`,
        }
      }
      return {
        mode,
        shortLabel: objectUrlTarget,
        label: `${objectUrlTarget}（平台托管）`,
        tone: 'object',
        converted: false,
        stageSubtitle: `${storageName}上传与响应转换`,
        detail: `图片保存在 ${storageName} 并通过托管链接交付`,
      }
    case 'ARTIFACT':
      return {
        mode,
        shortLabel: '异步原生',
        label: '异步任务产物',
        tone: 'local',
        converted: false,
        stageSubtitle: '产物归档与响应封装',
        detail: '通过异步任务产物接口按需读取 URL 或 Base64',
      }
  }
}
