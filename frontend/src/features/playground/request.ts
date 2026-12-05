import type { Capabilities } from '@/shared/domain/models'
import { buildSubmission, type MultipartSubmissionBody, type TestInput, type TestProtocol } from './protocols'
import type { RequestEvent, RequestPhase, RequestSnapshot, ResponseSnapshot } from '@/shared/domain/http-exchange'
import { createUUID } from '@/shared/domain/uuid'
export type { RequestEvent, RequestPhase, RequestSnapshot, ResponseSnapshot } from '@/shared/domain/http-exchange'

export type RequestSettings = TestInput & { endpoint: string; key: string; clientKeyID?: string; channelID: string; protocol: TestProtocol; modelCapabilities?: Pick<Capabilities, 'allowed_provider_options'> }
export type PreparedRequest = {
  url: string
  init: { method: 'GET' | 'POST'; headers: Headers; body?: BodyInit; credentials: 'omit'; redirect: 'error' }
  snapshot: RequestSnapshot
}

const authenticationHeaders = ['authorization', 'proxy-authorization', 'x-goog-api-key', 'x-key', 'api-key']
const sensitiveHeader = /authorization|api[-_]?key|^x-key$|token|secret|credential|password|cookie/i

function protocolAuthHeader(protocol: TestProtocol): string {
  if (protocol === 'GEMINI') return 'x-goog-api-key'
  if (protocol === 'FLUX_IMAGES') return 'x-key'
  if (protocol === 'IDEOGRAM_V4_IMAGES') return 'api-key'
  return 'authorization'
}

function encodeBody(value: unknown): { body?: BodyInit; display: string; encoding: RequestSnapshot['encoding'] } {
  if (value === undefined) return { display: '', encoding: 'none' }
  if (value && typeof value === 'object' && (value as MultipartSubmissionBody).kind === 'multipart') {
    const multipart = value as MultipartSubmissionBody
    // Documentation file names are not upload bytes. Keep this guard here too
    // so preview and execution accept exactly the same input.
    if (multipart.files.length) throw new Error('该协议的当前测试需要参考图上传，文本生图请选择生成示例。')
    const form = new FormData()
    for (const [key, field] of Object.entries(multipart.fields)) {
      if (field !== undefined && field !== null) form.append(key, String(field))
    }
    return { body: form, display: JSON.stringify(Object.fromEntries(form.entries()), null, 2), encoding: 'multipart' }
  }
  const body = JSON.stringify(value)
  return { body, display: body === undefined ? '' : JSON.stringify(JSON.parse(body), null, 2), encoding: 'json' }
}

function redactRequestBody(value: string, key: string): Pick<RequestSnapshot, 'body' | 'truncated' | 'mediaOmitted'> {
  if (!value) return { body: '' }
  let decoded: unknown = value
  try { decoded = JSON.parse(value) } catch { /* Preserve text payloads. */ }
  const snapshot = prepareResponseSnapshot({ status: 0, headers: new Headers() }, decoded, { method: 'POST', path: '' }, key)
  return { body: snapshot.body, truncated: snapshot.truncated, mediaOmitted: snapshot.mediaOmitted }
}

/** One transport definition for execution and its read-only, redacted preview. */
export function prepareRequest(settings: RequestSettings, path: string, body?: unknown, extraHeaders: Record<string, string> = {}): PreparedRequest {
  const encoded = encodeBody(body)
  const headers = new Headers(extraHeaders)
  if (!headers.has('Accept')) headers.set('Accept', 'application/json')
  // Headers normalizes casing before protected fields are replaced. A plugin
  // cannot override the selected Key with a differently-cased placeholder.
  for (const name of authenticationHeaders) headers.delete(name)
  const authHeader = protocolAuthHeader(settings.protocol)
  headers.set(authHeader, authHeader === 'authorization' ? `Bearer ${settings.key}` : settings.key)
  for (const [name, value] of [['X-Media2API-Client-Key-ID', settings.clientKeyID], ['X-Media2API-Channel', settings.channelID]] as const) {
    headers.delete(name)
    if (value) headers.set(name, value)
  }
  if (settings.protocol === 'MEDIA2API') headers.set('X-Media2API-Protocol', 'MEDIA2API')
  else if (settings.protocol === 'OPENAI' && path.startsWith('/v1/images')) headers.set('X-Media2API-Protocol', 'OPENAI')
  headers.delete('Content-Type')
  if (body !== undefined) {
    if (encoded.encoding === 'json') headers.set('Content-Type', 'application/json')
  }
  const method = body === undefined ? 'GET' : 'POST'
  const url = `${settings.endpoint.replace(/\/+$/, '')}${path}`
  const redact = (value: string) => settings.key ? value.replaceAll(settings.key, '<API_KEY>') : value
  const snapshot: RequestSnapshot = {
    method,
    url: redact(url),
    path: redact(path),
    headers: Object.fromEntries([...headers.entries()].map(([name, value]) => [name, sensitiveHeader.test(name) ? name === 'authorization' && /^Bearer\s/i.test(value) ? 'Bearer <API_KEY>' : '<API_KEY>' : redact(value)])),
    ...redactRequestBody(encoded.display, settings.key),
    encoding: encoded.encoding,
  }
  return { url, init: { method, headers, ...(encoded.body === undefined ? {} : { body: encoded.body }), credentials: 'omit', redirect: 'error' }, snapshot }
}

export function prepareSubmission(settings: RequestSettings): PreparedRequest {
  const submission = buildSubmission(settings.protocol, settings)
  const allowedProviderOptions = settings.modelCapabilities?.allowed_provider_options ?? []
  const bodyRecord = submission.body && typeof submission.body === 'object' && !('kind' in submission.body && (submission.body as MultipartSubmissionBody).kind === 'multipart')
    ? submission.body as Record<string, unknown>
    : null
  if (settings.protocol === 'OPENAI' && bodyRecord && Object.hasOwn(bodyRecord, 'output_format')) {
    // A documentation example's format is not an explicit user choice.
    const explicitFormat = ['output_format', 'format', 'outputFormat'].some(name => settings.protocolFields?.[name]?.trim())
    if (!explicitFormat) {
      delete bodyRecord.output_format
    } else if (allowedProviderOptions.length > 0 && !allowedProviderOptions.includes('output_format')) {
      throw new Error('当前公共模型未允许 output_format 参数，请使用模型支持的图片编码设置。')
    }
  }
  if (bodyRecord) {
    const activeFormat = typeof bodyRecord.output_format === 'string' ? bodyRecord.output_format.trim().toLowerCase() : ''
    if (activeFormat !== 'gif') {
      delete bodyRecord.frame_count
      delete bodyRecord.frame_duration_ms
    } else if (settings.protocol === 'OPENAI' && allowedProviderOptions.length > 0) {
      for (const option of ['frame_count', 'frame_duration_ms'] as const) {
        if (Object.hasOwn(bodyRecord, option) && !allowedProviderOptions.includes(option)) {
          throw new Error(`当前公共模型未允许 ${option} 参数，请调整模型允许的扩展参数。`)
        }
      }
    }
    if (activeFormat === 'svg' && typeof bodyRecord.n === 'number' && bodyRecord.n > 1) {
      throw new Error('SVG 矢量格式仅支持生成单张图片（n=1）。')
    }
  }
  return prepareRequest(settings, submission.path, submission.body, submission.headers)
}


/** Retain one bounded display copy; transport values and image bytes stay untouched. */
export function prepareResponseSnapshot(response: Pick<Response, 'status' | 'headers'>, value: unknown, request: Pick<RequestSnapshot, 'method' | 'path'>, key: string): ResponseSnapshot {
  const limit = 65_536
  let truncated = false
  let mediaOmitted = false
  let remaining = 2_000
  let characters = limit
  function redact(value: string) {
    // Keep the display copy bounded before redaction, including a whole Key
    // across the cut so truncation cannot expose part of that credential.
    let result = value
    if (result.length > characters) { result = result.slice(0, characters + key.length); truncated = true }
    if (key) result = result.replaceAll(key, '<API_KEY>')
    result = result.replace(/data:(?:image\/[^;,\s]+|application\/pdf|video\/[^;,\s]+);base64,[a-z\d+/=\s]+/gi, () => { mediaOmitted = true; return '<IMAGE_DATA>' })
    if (/^https?:\/\//i.test(result)) {
      try {
        const url = new URL(result)
        if (url.username || url.password) { url.username = ''; url.password = '' }
        for (const name of [...url.searchParams.keys()]) if (sensitiveHeader.test(name)) url.searchParams.set(name, '<REDACTED>')
        result = url.toString()
      } catch { /* A response string need not be a URL. */ }
    }
    if (result.length > characters) { result = result.slice(0, characters) + '…'; truncated = true }
    characters = Math.max(0, characters - result.length)
    return result
  }
  function display(value: unknown, field = '', parent = '', depth = 0, imageContainer = false): unknown {
    if (--remaining < 0 || depth > 16 || characters <= 0) { truncated = true; return '<TRUNCATED>' }
    if (sensitiveHeader.test(field)) return '<REDACTED>'
    if (typeof value === 'string') {
      if (/^(b64_json|base64|image_base64|binary_data_base64|bytesBase64Encoded|bytes_base64_encoded)$/i.test(field) || (field === 'data' && (imageContainer || /^(inlineData|inline_data)$/i.test(parent))) || (field === 'image' && /^[a-z\d+/\s]+={0,2}$/i.test(value))) { mediaOmitted = true; return '<IMAGE_DATA>' }
      return redact(value)
    }
    if (Array.isArray(value)) {
      if (value.length > 100) truncated = true
      return value.slice(0, 100).map(item => display(item, field, parent, depth + 1, imageContainer))
    }
    if (value && typeof value === 'object') {
      const record = value as Record<string, unknown>
      const mime = record.mimeType ?? record.mime_type ?? record.media_type
      const isImage = typeof mime === 'string' && (mime.startsWith('image/') || mime === 'application/pdf' || mime.startsWith('video/'))
      const entries = Object.entries(record)
      if (entries.length > 100) truncated = true
      const result: [string, unknown][] = []
      for (const [name, item] of entries.slice(0, 100)) {
        if (name.length >= characters) { truncated = true; result.push(['<TRUNCATED>', 'Remaining fields omitted']); break }
        const displayName = redact(name)
        result.push([displayName, display(item, name, field, depth + 1, isImage)])
      }
      return Object.fromEntries(result)
    }
    return value
  }
  const safeHeaders = ['content-type', 'retry-after', 'x-request-id', 'request-id', 'x-media2api-job-id']
  const headers = Object.fromEntries(safeHeaders.flatMap(name => { const item = response.headers.get(name); return item ? [[name, redact(item)]] : [] }))
  let body = typeof value === 'string' ? redact(value) : JSON.stringify(display(value), null, 2) ?? ''
  if (body.length > limit) { body = body.slice(0, limit) + '\n…'; truncated = true }
  return {
    method: request.method,
    path: request.path,
    status: response.status,
    headers,
    body,
    truncated,
    mediaOmitted,
    bodyState: 'complete',
  }
}

/** Preserve the status and headers while a response body is still being read. */
export function prepareResponseHeadersSnapshot(response: Pick<Response, 'status' | 'headers'>, request: Pick<RequestSnapshot, 'method' | 'path'>, key: string): ResponseSnapshot {
  return { ...prepareResponseSnapshot(response, '', request, key), bodyState: 'pending' }
}

/** Errors can contain credential-bearing URLs; never persist those values. */
export function redactExchangeError(value: string, key: string): string {
  let safe = key ? value.replaceAll(key, '<API_KEY>') : value
  safe = safe.replace(/\b(Bearer|Basic)\s+[^\s,;"'<>]+/gi, '$1 <REDACTED>')
    .replace(/((?:api[-_]?key|access[-_]?token|refresh[-_]?token|password|secret|credential)\s*[=:]\s*)[^\s&;,"'<>]+/gi, '$1<REDACTED>')
    .replace(/(https?:\/\/)[^\s/@]+:[^\s/@]+@/gi, '$1<REDACTED>@')
  return safe.slice(0, 65_536)
}

export class HttpExchangeError extends Error {}

/** Capture transport stages independently from protocol response validation. */
export async function executeRecordedRequest(prepared: PreparedRequest, options: {
  phase: RequestPhase
  key: string
  signal: AbortSignal
  onEvent: (event: RequestEvent) => void
  fetcher?: typeof fetch
}): Promise<{ response: Response; text: string; decoded: unknown; event: RequestEvent }> {
  let event: RequestEvent = { id: createUUID(), phase: options.phase, state: 'pending', startedAt: new Date().toISOString(), request: prepared.snapshot, response: null }
  const publish = (patch: Partial<RequestEvent>) => { event = { ...event, ...patch }; options.onEvent(event) }
  publish({})
  let response: Response
  try {
    response = await (options.fetcher ?? fetch)(prepared.url, { ...prepared.init, signal: options.signal })
    options.signal.throwIfAborted()
  } catch {
    const error = options.signal.aborted ? '本次 HTTP 请求已中止，未收到响应。' : '网络连接中断，未收到 HTTP 响应；无法确认请求结果。'
    publish({ state: options.signal.aborted ? 'canceled' : 'failed', error, endedAt: new Date().toISOString() })
    throw new HttpExchangeError(error)
  }
  publish({ state: 'headers_received', response: prepareResponseHeadersSnapshot(response, prepared.snapshot, options.key) })
  let body: string
  try {
    body = await response.text()
    options.signal.throwIfAborted()
  } catch {
    const error = options.signal.aborted ? '已收到 HTTP 响应头，正文读取已中止。' : '响应正文读取中断，已保留 HTTP 状态和响应头。'
    publish({ state: options.signal.aborted ? 'canceled' : 'interrupted', response: { ...event.response!, bodyState: 'interrupted' }, error, endedAt: new Date().toISOString() })
    throw new HttpExchangeError(error)
  }
  let decoded: unknown = body
  try { decoded = JSON.parse(body) } catch { /* Preserve non-JSON response text. */ }
  publish({ state: response.ok ? 'completed' : 'failed', response: prepareResponseSnapshot(response, decoded, prepared.snapshot, options.key), endedAt: new Date().toISOString() })
  return { response, text: body, decoded, event }
}
