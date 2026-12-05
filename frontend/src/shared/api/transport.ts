import { isSafeNumber, LosslessNumber, parse, stringify } from 'lossless-json'

export class OperatorError extends Error {
  readonly status: number
  readonly code: string
  readonly requestId: string | null
  readonly retryAfter: number | null
  readonly outcomeUnknown: boolean

  constructor(status: number, code: string, message: string, requestId: string | null = null, retryAfter: number | null = null, outcomeUnknown = false) {
    super(message)
    this.name = 'OperatorError'
    this.status = status
    this.code = code
    this.requestId = requestId
    this.retryAfter = retryAfter
    this.outcomeUnknown = outcomeUnknown
  }
}

/** Explicitly mark an int64 field for JSON number encoding; ordinary strings stay strings. */
export function operatorInt64(value: string | number): LosslessNumber {
  if ((typeof value === 'number' && !Number.isSafeInteger(value)) || !/^-?(?:0|[1-9][0-9]*)$/.test(String(value))) {
    throw new OperatorError(0, 'invalid_integer', '整数必须使用精确的十进制文本或安全整数')
  }
  const integer = BigInt(value)
  if (integer < -9223372036854775808n || integer > 9223372036854775807n) {
    throw new OperatorError(0, 'invalid_integer', '整数超出 int64 范围')
  }
  return new LosslessNumber(integer.toString())
}

function serializeBody(body: unknown): string {
  try {
    const encoded = stringify(body, (_key, value: unknown) => {
      if (typeof value === 'number' && (!Number.isFinite(value) || (Number.isInteger(value) && !Number.isSafeInteger(value)))) {
        throw new Error('unsafe number')
      }
      return value
    })
    if (encoded === undefined) throw new Error('missing body')
    return encoded
  } catch {
    // Serialization failures can contain request data; never expose their raw details.
    throw new OperatorError(0, 'invalid_body', '管理请求无法编码，请检查字段；大整数需使用精确整数编码')
  }
}

/** Decode before converting numbers: int64 values outside the safe range remain exact text. */
export function parseOperatorJSON<T>(body: string, preserve: boolean | 'channelPolicy' = false): T {
  const result = parse(body, null, (value: string) => {
    const number = Number(value)
    if (!isSafeNumber(value) || (Number.isInteger(number) && !Number.isSafeInteger(number))) return value
    return number
  }) as T
  // Template literals must retain their JSON types, including large numeric
  // constants. Ordinary management int64 fields continue to use exact text.
  if (preserve === true && result && typeof result === 'object') {
    const exact = parse(body) as Record<string, unknown>
    const restore = (target: unknown, source: unknown) => {
      if (!target || typeof target !== 'object' || !source || typeof source !== 'object') return
      for (const key of ['definition', 'client_definition', 'provider_definition']) {
        if (key in source) (target as Record<string, unknown>)[key] = (source as Record<string, unknown>)[key]
      }
    }
    restore(result, exact)
    if ('data' in result && Array.isArray(result.data) && Array.isArray(exact.data)) {
      result.data.forEach((item, index) => restore(item, (exact.data as unknown[])[index]))
    }
  }
  if (preserve === 'channelPolicy' && result && typeof result === 'object' && 'policy' in result) {
    const exact = parse(body) as { policy?: { request?: Record<string, unknown> } }
    const request = (result as { policy?: { request?: Record<string, unknown> } }).policy?.request
    if (request && exact.policy?.request) {
      for (const key of ['body_defaults', 'body_overrides']) {
        if (key in exact.policy.request) request[key] = exact.policy.request[key]
      }
    }
  }
  return result
}

function abortError(): DOMException {
  return new DOMException('管理请求已取消', 'AbortError')
}

function checkPath(path: string): void {
  // Reject control bytes before handing a path to URL normalization or fetch.
  // eslint-disable-next-line no-control-regex
  if (/[\\#\u0000-\u0020\u007f]/u.test(path)) throw new OperatorError(0, 'invalid_path', '只允许同源管理接口路径')
  const pathname = path.split('?', 1)[0]
  const safeSegment = (part: string) => {
    try {
      const decoded = decodeURIComponent(part)
      return /^[A-Za-z0-9._~+-]+$/.test(decoded) && decoded !== '.' && decoded !== '..'
    } catch { return false }
  }
  if (!/^\/operator\/v1(?:\/(?:[A-Za-z0-9._~+-]|%[A-Fa-f0-9]{2})+)*$/.test(pathname) || !pathname.split('/').slice(3).every(safeSegment)) {
    throw new OperatorError(0, 'invalid_path', '只允许同源管理接口路径')
  }
}

type Waiter = {
  signal: AbortSignal
  accept: () => void
  reject: (error: DOMException) => void
  onAbort: () => void
}

type OperatorClientOptions = {
  fetch?: typeof fetch
  onUnauthorized?: () => void
}

function errorField(value: unknown, key: string): string | null {
  if (value === null || typeof value !== 'object') return null
  const field = (value as Record<string, unknown>)[key]
  return typeof field === 'string' && field.length > 0 ? field : null
}

function retryDeadline(header: string | null, now: number): number | null {
  if (!header) return null
  const value = header.trim()
  if (/^\d+$/.test(value)) {
    const seconds = Number(value)
    return Number.isSafeInteger(seconds) ? Math.min(Number.MAX_SAFE_INTEGER, now + seconds * 1000) : null
  }
  // IMF-fixdate is the canonical HTTP-date form; reject ambiguous Date.parse inputs.
  const date = Date.parse(value)
  return Number.isFinite(date) && new Date(date).toUTCString() === value ? Math.max(now, date) : null
}

/** One in-memory connection. No arbitrary server URL, persistent token, body cache, or automatic retries. */
export class OperatorClient {
  #token: string
  #closed = false
  #controller = new AbortController()
  #active = 0
  #queue: Waiter[] = []
  #fetch: typeof fetch
  #onUnauthorized?: () => void
  #cooldown: { until: number; status: number; requestId: string | null } | null = null

  constructor(token: string, options: OperatorClientOptions = {}) {
    if (!token.trim() || /[\r\n]/.test(token)) throw new OperatorError(0, 'invalid_token', '请输入有效的管理令牌')
    this.#token = token.trim()
    this.#fetch = options.fetch ?? globalThis.fetch.bind(globalThis)
    this.#onUnauthorized = options.onUnauthorized
  }

  close(): void {
    if (this.#closed) return
    this.#closed = true
    this.#token = ''
    this.#controller.abort()
    this.#onUnauthorized = undefined
    this.#cooldown = null
  }

  /** Abort old scope requests; aborting a dispatched write does not retract its server-side effects. */
  cancelPending(): void {
    if (this.#closed) return
    this.#controller.abort()
    this.#controller = new AbortController()
  }

  #acquire(signal: AbortSignal): Promise<void> {
    if (signal.aborted || this.#closed) return Promise.reject(abortError())
    if (this.#active < 4) {
      this.#active += 1
      return Promise.resolve()
    }
    return new Promise<void>((resolve, reject) => {
      const waiter: Waiter = {
        signal,
        accept: resolve,
        reject,
        onAbort: () => {
          this.#queue = this.#queue.filter((item) => item !== waiter)
          reject(abortError())
        },
      }
      signal.addEventListener('abort', waiter.onAbort, { once: true })
      this.#queue.push(waiter)
    })
  }

  #release(): void {
    this.#active -= 1
    while (this.#queue.length > 0) {
      const waiter = this.#queue.shift()!
      waiter.signal.removeEventListener('abort', waiter.onAbort)
      if (waiter.signal.aborted || this.#closed) {
        waiter.reject(abortError())
        continue
      }
      this.#active += 1
      waiter.accept()
      break
    }
  }

  #checkCooldown(): void {
    if (!this.#cooldown) return
    const remaining = Math.ceil((this.#cooldown.until - Date.now()) / 1000)
    if (remaining <= 0) {
      this.#cooldown = null
      return
    }
    throw new OperatorError(this.#cooldown.status, 'retry_after', `管理服务暂不可用，请在 ${remaining} 秒后重试`, this.#cooldown.requestId, remaining)
  }

  async get<T>(path: string, signal?: AbortSignal): Promise<T> {
    return this.#request<T>('GET', path, undefined, signal)
  }

  async getImage(path: string, signal?: AbortSignal, expectedBytes?: number | string): Promise<Blob> {
    return this.#request<Blob>('GET', path, undefined, signal, true, expectedBytes)
  }

  async post<T>(path: string, body: unknown, signal?: AbortSignal): Promise<T> {
    return this.#request<T>('POST', path, body, signal)
  }

  async patch<T>(path: string, body: unknown, signal?: AbortSignal): Promise<T> {
    return this.#request<T>('PATCH', path, body, signal)
  }

  async put<T>(path: string, body: unknown, signal?: AbortSignal): Promise<T> {
    return this.#request<T>('PUT', path, body, signal)
  }

  async delete(path: string, body: unknown, signal?: AbortSignal): Promise<void> {
    return this.#request<void>('DELETE', path, body, signal)
  }

  async #request<T>(method: 'GET' | 'POST' | 'PATCH' | 'PUT' | 'DELETE', path: string, body: unknown, signal?: AbortSignal, image = false, expectedImageBytes?: number | string): Promise<T> {
    checkPath(path)
    const writing = method !== 'GET'
    // Keep submitted fields, including secrets and version preconditions, in JSON.
    if (writing && path.includes('?')) throw new OperatorError(0, 'invalid_path', '管理写入只能使用不含查询参数的接口路径')
    if (this.#closed) throw abortError()
    const connectionSignal = this.#controller.signal
    const request = new AbortController()
    const cancel = () => request.abort()
    connectionSignal.addEventListener('abort', cancel, { once: true })
    signal?.addEventListener('abort', cancel, { once: true })
    if (connectionSignal.aborted || signal?.aborted) request.abort()
    let acquired = false
    let dispatched = false
    let encodedBody: string | undefined

    try {
      if (request.signal.aborted) throw abortError()
      this.#checkCooldown()
      if (writing && body !== undefined) encodedBody = serializeBody(body)
      body = undefined
      await this.#acquire(request.signal)
      acquired = true
      if (request.signal.aborted) throw abortError()
      // Queued requests must also observe cooldowns established by an earlier response.
      this.#checkCooldown()
      dispatched = true
      const response = await this.#fetch(path, {
        method,
        headers: { Accept: image ? 'image/png, image/jpeg, image/webp, image/gif, image/svg+xml' : 'application/json', Authorization: `Bearer ${this.#token}`, ...(encodedBody !== undefined ? { 'Content-Type': 'application/json' } : {}) },
        ...(encodedBody !== undefined ? { body: encodedBody } : {}),
        signal: request.signal,
        redirect: 'error',
        credentials: 'omit',
        mode: 'same-origin',
        cache: 'no-store',
        referrerPolicy: 'no-referrer',
      })
      encodedBody = undefined
      if (request.signal.aborted || this.#closed) throw abortError()
      if (response.status === 401) {
        const onUnauthorized = this.#onUnauthorized
        this.close()
        onUnauthorized?.()
        throw new OperatorError(401, 'unauthorized', '管理令牌已失效，请重新连接', response.headers.get('X-Request-ID'))
      }
      if (response.redirected || (response.status >= 300 && response.status < 400)) {
        throw new OperatorError(response.status, 'redirect_rejected', writing ? '写入结果未知：管理接口发生重定向，请检查配置并刷新列表，不要直接重复提交' : '管理接口发生重定向，请检查同源代理配置', response.headers.get('X-Request-ID'), null, writing)
      }
      const receivedAt = Date.now()
      const deadline = retryDeadline(response.headers.get('Retry-After'), receivedAt)
      const retryAfter = deadline === null ? null : Math.ceil((deadline - receivedAt) / 1000)
      // Runtime projections are optional telemetry. Their transient 503/429
      // responses must not cool down unrelated configuration reads.
      const optionalRuntime = method === 'GET' && /^\/operator\/v1\/tenants\/[^/]+\/(?:channels(?:\/[^/]+)?|models)\/runtime(?:\?|$)/.test(path)
      if (!optionalRuntime && (response.status === 503 || response.status === 429) && deadline !== null && deadline > receivedAt && deadline > (this.#cooldown?.until ?? 0)) {
        this.#cooldown = { until: deadline, status: response.status, requestId: response.headers.get('X-Request-ID') }
      }
      if (image && response.ok) {
        const mediaType = response.headers.get('Content-Type')?.split(';', 1)[0].trim().toLowerCase()
        if (!mediaType || !['image/png', 'image/jpeg', 'image/webp', 'image/gif', 'image/svg+xml'].includes(mediaType)) {
          throw new OperatorError(response.status, 'invalid_image', '输出文件不是可预览的图片', response.headers.get('X-Request-ID'))
        }
        const invalidImage = () => new OperatorError(response.status, 'invalid_image', '输出图片长度与文件记录不一致', response.headers.get('X-Request-ID'))
        const parseLength = (value: number | string | undefined | null) => {
          if (value === undefined || value === null) return null
          const raw = String(value)
          if (!/^[1-9][0-9]*$/.test(raw)) throw invalidImage()
          const length = Number(raw)
          if (!Number.isSafeInteger(length)) throw invalidImage()
          return length
        }
        const recordedLength = parseLength(expectedImageBytes)
        const declaredLength = parseLength(response.headers.get('Content-Length'))
        if (recordedLength !== null && declaredLength !== null && recordedLength !== declaredLength) throw invalidImage()
        const limit = recordedLength ?? declaredLength
        if (limit === null || !response.body) throw invalidImage()
        const reader = response.body.getReader()
        const chunks: Uint8Array<ArrayBuffer>[] = []
        let received = 0
        try {
          while (true) {
            const { done, value } = await reader.read()
            if (request.signal.aborted || this.#closed) throw abortError()
            if (done) break
            if (value.byteLength > limit - received) throw invalidImage()
            chunks.push(value.buffer instanceof ArrayBuffer ? value as Uint8Array<ArrayBuffer> : new Uint8Array(value))
            received += value.byteLength
          }
          if (received !== limit) throw invalidImage()
          return new Blob(chunks, { type: mediaType }) as T
        } finally {
          if (received !== limit || request.signal.aborted || this.#closed) void reader.cancel().catch(() => {})
          reader.releaseLock()
        }
      }
      const responseBody = await response.text()
      if (request.signal.aborted || this.#closed) throw abortError()
      if (response.status === 204 && responseBody.length === 0) return undefined as T
      let decoded: unknown
      try {
        decoded = parseOperatorJSON<unknown>(responseBody, /^\/operator\/v1\/tenants\/[^/]+\/channels\/[^/]+\/policy$/.test(path) ? 'channelPolicy' : /^\/operator\/v1\/(?:protocol-plugins(?:\/|\?|$)|protocol-templates\/(?:client|provider)\/|(?:client|provider)-protocol-templates\/)/.test(path))
      } catch {
        throw new OperatorError(response.status, 'invalid_response', writing ? '写入结果未知：管理服务响应无法识别，请刷新列表核实，不要直接重复提交' : '管理服务返回了无法识别的响应，请检查服务和代理配置', response.headers.get('X-Request-ID'), retryAfter, writing)
      }
      if (!response.ok) {
        const error = decoded !== null && typeof decoded === 'object' ? (decoded as Record<string, unknown>).error : null
        throw new OperatorError(response.status, errorField(error, 'code') ?? 'request_failed', errorField(error, 'message') ?? '管理请求失败', errorField(error, 'request_id') ?? response.headers.get('X-Request-ID'), retryAfter)
      }
      return decoded as T
    } catch (error) {
      if (error instanceof OperatorError) throw error
      if (writing && dispatched) throw new OperatorError(0, 'write_outcome_unknown', '写入结果未知：请求已发出但未确认结果，请刷新列表核实，不要直接重复提交', null, null, true)
      if (request.signal.aborted || this.#closed || (error instanceof DOMException && error.name === 'AbortError')) throw abortError()
      throw new OperatorError(0, 'network_error', '无法连接管理服务，请检查 Operator 是否启动及同源代理配置')
    } finally {
      encodedBody = undefined
      body = undefined
      connectionSignal.removeEventListener('abort', cancel)
      signal?.removeEventListener('abort', cancel)
      if (acquired) this.#release()
    }
  }
}
