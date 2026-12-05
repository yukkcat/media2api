import { describe, expect, it, vi } from 'vitest'
import { OperatorClient, OperatorError, operatorInt64, parseOperatorJSON } from '../src/shared/api/transport'

function response(body: unknown, status = 200, headers?: HeadersInit): Response {
  return new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json', ...headers } })
}

function pendingFetch() {
  const pending: { resolve: (response: Response) => void; signal: AbortSignal }[] = []
  const fetcher = vi.fn((_input: RequestInfo | URL, options?: RequestInit) => new Promise<Response>((resolve, reject) => {
    const signal = options!.signal!
    signal.addEventListener('abort', () => reject(new DOMException('aborted', 'AbortError')), { once: true })
    pending.push({ resolve, signal })
  }))
  return { pending, fetcher }
}

describe('Operator transport', () => {
  it('sends a versioned Client Key DELETE body and accepts 204', async () => {
    const fetcher = vi.fn().mockResolvedValue(new Response(null, { status: 204 }))
    const client = new OperatorClient('operator-token', { fetch: fetcher })
    const path = '/operator/v1/tenants/ten_01ARZ3NDEKTSV4RRFFQ69G5FAV/client-keys/ck_01ARZ3NDEKTSV4RRFFQ69G5FB0'
    await expect(client.delete(path, { expected_version: operatorInt64('9007199254740993') })).resolves.toBeUndefined()
    expect(fetcher).toHaveBeenCalledWith(path, expect.objectContaining({
      method: 'DELETE', headers: { Accept: 'application/json', Authorization: 'Bearer operator-token', 'Content-Type': 'application/json' },
    }))
    expect(fetcher.mock.calls[0][1]?.body).toBe('{"expected_version":9007199254740993}')
  })

  it('rejects DELETE query parameters before dispatch', async () => {
    const fetcher = vi.fn()
    const client = new OperatorClient('operator-token', { fetch: fetcher })
    await expect(client.delete('/operator/v1/tenants/tenant/client-keys/ck_01ARZ3NDEKTSV4RRFFQ69G5FB0?expected_version=1', {}))
      .rejects.toMatchObject({ code: 'invalid_path', outcomeUnknown: false })
    expect(fetcher).not.toHaveBeenCalled()
  })

  it('reads a verified image through the authenticated same-origin transport', async () => {
    const bytes = new Uint8Array([137, 80, 78, 71])
    const fetcher = vi.fn().mockResolvedValue(new Response(bytes, { headers: { 'Content-Type': 'image/png' } }))
    const client = new OperatorClient('operator-token', { fetch: fetcher })
    const path = '/operator/v1/tenants/tenant/jobs/job/artifacts/artifact/content'
    const image = await client.getImage(path, undefined, bytes.byteLength)
    expect(image.type).toBe('image/png')
    expect([...new Uint8Array(await image.arrayBuffer())]).toEqual([...bytes])
    expect(fetcher).toHaveBeenCalledWith(path, expect.objectContaining({
      method: 'GET', redirect: 'error', credentials: 'omit', mode: 'same-origin', cache: 'no-store',
      headers: { Accept: 'image/png, image/jpeg, image/webp, image/gif, image/svg+xml', Authorization: 'Bearer operator-token' },
    }))
    client.close()
  })

  it('accepts an image larger than the former fixed preview limit when its recorded size matches', async () => {
    const size = 64 * 1024 * 1024 + 1
    const bytes = new Uint8Array(size)
    const fetcher = vi.fn().mockResolvedValue(new Response(bytes, { headers: { 'Content-Type': 'image/png' } }))
    const client = new OperatorClient('token', { fetch: fetcher })
    const image = await client.getImage('/operator/v1/tenants/tenant/jobs/job/artifacts/artifact/content', undefined, String(size))
    expect(image.size).toBe(size)
    client.close()
  })

  it('rejects mismatched image Content-Length before reading the response body', async () => {
    let pulled = false
    const stream = new ReadableStream<Uint8Array>({ pull(controller) { pulled = true; controller.enqueue(new Uint8Array(4)); controller.close() } }, { highWaterMark: 0 })
    const fetcher = vi.fn().mockResolvedValue(new Response(stream, { headers: { 'Content-Type': 'image/png', 'Content-Length': '5' } }))
    const client = new OperatorClient('token', { fetch: fetcher })
    await expect(client.getImage('/operator/v1/tenants/tenant/jobs/job/artifacts/artifact/content', undefined, 4)).rejects.toMatchObject({ code: 'invalid_image' })
    expect(pulled).toBe(false)
    client.close()
  })

  it('stops an unbounded image stream when it exceeds the recorded artifact size', async () => {
    let canceled = false
    let reads = 0
    const stream = new ReadableStream<Uint8Array>({
      pull(controller) { reads += 1; controller.enqueue(new Uint8Array(4)) },
      cancel() { canceled = true },
    }, { highWaterMark: 0 })
    const fetcher = vi.fn().mockResolvedValue(new Response(stream, { headers: { 'Content-Type': 'image/png' } }))
    const client = new OperatorClient('token', { fetch: fetcher })
    await expect(client.getImage('/operator/v1/tenants/tenant/jobs/job/artifacts/artifact/content', undefined, 5)).rejects.toMatchObject({ code: 'invalid_image' })
    await vi.waitFor(() => expect(canceled).toBe(true))
    expect(reads).toBe(2)
    client.close()
  })

  it('rejects non-images and keeps image errors in the ordinary authenticated response path', async () => {
    const fetcher = vi.fn()
      .mockResolvedValueOnce(new Response('<html>not an image</html>', { headers: { 'Content-Type': 'text/html' } }))
      .mockResolvedValueOnce(response({ error: { code: 'not_found', message: 'No retained image' } }, 404))
    const client = new OperatorClient('token', { fetch: fetcher })
    await expect(client.getImage('/operator/v1/tenants/tenant/jobs/job/artifacts/artifact/content')).rejects.toMatchObject({ code: 'invalid_image' })
    await expect(client.getImage('/operator/v1/tenants/tenant/jobs/job/artifacts/artifact/content')).rejects.toMatchObject({ status: 404, code: 'not_found' })
    client.close()
  })

  it('cancels an in-flight image read when the caller closes the preview', async () => {
    const { fetcher } = pendingFetch()
    const client = new OperatorClient('token', { fetch: fetcher })
    const cancellation = new AbortController()
    const image = client.getImage('/operator/v1/tenants/tenant/jobs/job/artifacts/artifact/content', cancellation.signal)
    await vi.waitFor(() => expect(fetcher).toHaveBeenCalledOnce())
    cancellation.abort()
    await expect(image).rejects.toMatchObject({ name: 'AbortError' })
    client.close()
  })

  it('sends the in-memory bearer only to the fixed same-origin API with redirects and persistent credentials disabled', async () => {
    const fetcher = vi.fn().mockResolvedValue(response({ data: [] }))
    const client = new OperatorClient('test-operator-token', { fetch: fetcher })
    await client.get('/operator/v1/tenants?limit=20')
    expect(fetcher).toHaveBeenCalledOnce()
    expect(fetcher).toHaveBeenCalledWith('/operator/v1/tenants?limit=20', expect.objectContaining({
      method: 'GET', redirect: 'error', credentials: 'omit', mode: 'same-origin', cache: 'no-store',
      headers: { Accept: 'application/json', Authorization: 'Bearer test-operator-token' },
    }))
    expect(JSON.stringify(client)).not.toContain('test-operator-token')
    client.close()
  })

  it.each([
    'https://example.com/operator/v1/tenants', '//example.com/operator/v1/tenants', '/v1/images/generations',
    '/operator/v11/tenants', '/operator/v1/../../v1/images', '/operator/v1/%2e%2e/secret',
    '/operator/v1/tenants#fragment', '/operator/v1\\evil', '/operator/v1/tenants\n',
    '/operator/v1/%2E/secret', '/operator/v1/%252e%252e/secret', '/operator/v1/plugin%2Fsecret',
    '/operator/v1/plugin%5Csecret', '/operator/v1/plugin%00secret', '/operator/v1/plugin%20secret', '/operator/v1/plugin%GG',
  ])('rejects an unsafe path before sending credentials: %s', async (path) => {
    const fetcher = vi.fn()
    const client = new OperatorClient('token', { fetch: fetcher })
    await expect(client.get(path)).rejects.toMatchObject({ code: 'invalid_path' })
    expect(fetcher).not.toHaveBeenCalled()
  })

  it('allows an encoded semantic-version build suffix without changing the requested path', async () => {
    const fetcher = vi.fn().mockResolvedValue(response({ status: 'DRAFT' }))
    const client = new OperatorClient('token', { fetch: fetcher })
    const path = '/operator/v1/protocol-plugins/my-images/versions/1.0.0-rc.1%2Bbuild.3'
    await client.put(path, { expected_version: 0 })
    expect(fetcher).toHaveBeenCalledWith(path, expect.objectContaining({ method: 'PUT' }))
    client.close()
  })

  it('limits active reads to four, starts queued reads when slots free, and cancels both active and queued work', async () => {
    const { pending, fetcher } = pendingFetch()
    const client = new OperatorClient('token', { fetch: fetcher })
    const results = Array.from({ length: 8 }, (_, index) => client.get(`/operator/v1/tenants?limit=${index + 1}`).catch((error: unknown) => error))
    await vi.waitFor(() => expect(fetcher).toHaveBeenCalledTimes(4))
    pending[0].resolve(response({ data: [] }))
    await vi.waitFor(() => expect(fetcher).toHaveBeenCalledTimes(5))
    client.close()
    const settled = await Promise.all(results)
    expect(settled[0]).toEqual({ data: [] })
    for (const result of settled.slice(1)) expect(result).toMatchObject({ name: 'AbortError' })
    expect(fetcher).toHaveBeenCalledTimes(5)
    await expect(client.get('/operator/v1/plugins')).rejects.toMatchObject({ name: 'AbortError' })
  })

  it('removes a canceled queue entry without consuming a later slot', async () => {
    const { pending, fetcher } = pendingFetch()
    const client = new OperatorClient('token', { fetch: fetcher })
    const reads = Array.from({ length: 4 }, () => client.get('/operator/v1/tenants').catch((error: unknown) => error))
    const cancellation = new AbortController()
    const canceled = client.get('/operator/v1/plugins', cancellation.signal).catch((error: unknown) => error)
    const next = client.get('/operator/v1/tenants?limit=1').catch((error: unknown) => error)
    await vi.waitFor(() => expect(fetcher).toHaveBeenCalledTimes(4))
    cancellation.abort()
    expect(await canceled).toMatchObject({ name: 'AbortError' })
    pending[0].resolve(response({ data: [] }))
    await vi.waitFor(() => expect(fetcher).toHaveBeenCalledTimes(5))
    expect(fetcher.mock.calls[4][0]).toBe('/operator/v1/tenants?limit=1')
    client.close()
    await Promise.all([...reads, next])
  })

  it('does not fetch when the caller signal was already canceled', async () => {
    const fetcher = vi.fn()
    const controller = new AbortController()
    controller.abort()
    await expect(new OperatorClient('token', { fetch: fetcher }).get('/operator/v1/tenants', controller.signal)).rejects.toMatchObject({ name: 'AbortError' })
    expect(fetcher).not.toHaveBeenCalled()
  })

  it('401 closes the connection immediately, notifies once, and aborts all other work', async () => {
    const { pending, fetcher } = pendingFetch()
    const onUnauthorized = vi.fn()
    const client = new OperatorClient('token', { fetch: fetcher, onUnauthorized })
    const results = Array.from({ length: 6 }, () => client.get('/operator/v1/tenants').catch((error: unknown) => error))
    await vi.waitFor(() => expect(fetcher).toHaveBeenCalledTimes(4))
    pending[0].resolve(response({ error: { code: 'unauthorized' } }, 401))
    const settled = await Promise.all(results)
    expect(settled[0]).toMatchObject({ status: 401, code: 'unauthorized' })
    for (const error of settled.slice(1)) expect(error).toMatchObject({ name: 'AbortError' })
    expect(onUnauthorized).toHaveBeenCalledOnce()
    expect(fetcher).toHaveBeenCalledTimes(4)
  })

  it('drops responses from a canceled scope even when an underlying fetch ignores abort', async () => {
    let resolveOld!: (response: Response) => void
    const fetcher = vi.fn()
      .mockImplementationOnce(() => new Promise<Response>((resolve) => { resolveOld = resolve }))
      .mockResolvedValue(response({ current: true }))
    const client = new OperatorClient('token', { fetch: fetcher })
    const old = client.get('/operator/v1/tenants').catch((error: unknown) => error)
    await vi.waitFor(() => expect(fetcher).toHaveBeenCalledOnce())
    client.cancelPending()
    expect(await client.get('/operator/v1/plugins')).toEqual({ current: true })
    resolveOld(response({ stale: true }))
    expect(await old).toMatchObject({ name: 'AbortError' })
    client.close()
  })

  it('preserves HTTP error details and Retry-After without automatically retrying', async () => {
    const fetcher = vi.fn().mockResolvedValue(response({ error: { code: 'operator_unavailable', message: '服务忙碌', request_id: 'req-1' } }, 503, { 'Retry-After': '7' }))
    const client = new OperatorClient('token', { fetch: fetcher })
    await expect(client.get('/operator/v1/tenants')).rejects.toMatchObject({ status: 503, code: 'operator_unavailable', message: '服务忙碌', requestId: 'req-1', retryAfter: 7 })
    expect(fetcher).toHaveBeenCalledOnce()
  })

  it('does not let an unavailable channel runtime snapshot block model configuration', async () => {
    const fetcher = vi.fn()
      .mockResolvedValueOnce(response({ error: { code: 'operator_unavailable' } }, 503, { 'Retry-After': '1' }))
      .mockResolvedValueOnce(response({ data: [] }))
    const client = new OperatorClient('token', { fetch: fetcher })
    const runtime = '/operator/v1/tenants/tenant/channels/channel/runtime'
    const models = '/operator/v1/tenants/tenant/channels/channel/models?limit=20'
    await expect(client.get(runtime)).rejects.toMatchObject({ status: 503, retryAfter: 1 })
    await expect(client.get(models)).resolves.toEqual({ data: [] })
    expect(fetcher).toHaveBeenCalledTimes(2)
    client.close()
  })

  it('does not let an unavailable model runtime batch block model configuration', async () => {
    const fetcher = vi.fn()
      .mockResolvedValueOnce(response({ error: { code: 'operator_unavailable' } }, 503, { 'Retry-After': '1' }))
      .mockResolvedValueOnce(response({ data: [] }))
    const client = new OperatorClient('token', { fetch: fetcher })
    const runtime = '/operator/v1/tenants/tenant/models/runtime?model_ids=pm_01ARZ3NDEKTSV4RRFFQ69G5FB1'
    await expect(client.get(runtime)).rejects.toMatchObject({ status: 503, retryAfter: 1 })
    await expect(client.get('/operator/v1/tenants/tenant/model-routing')).resolves.toEqual({ data: [] })
    expect(fetcher).toHaveBeenCalledTimes(2)
    client.close()
  })

  it('rejects new and queued reads during a connection cooldown and permits only an explicit retry after expiry', async () => {
    const now = vi.spyOn(Date, 'now').mockReturnValue(1_800_000_000_000)
    const { pending, fetcher } = pendingFetch()
    const client = new OperatorClient('token', { fetch: fetcher })
    try {
      const active = Array.from({ length: 4 }, () => client.get('/operator/v1/tenants').catch((error: unknown) => error))
      const queued = client.get('/operator/v1/plugins').catch((error: unknown) => error)
      await vi.waitFor(() => expect(fetcher).toHaveBeenCalledTimes(4))
      pending[0].resolve(response({ error: { code: 'busy' } }, 503, { 'Retry-After': '7' }))
      expect(await active[0]).toMatchObject({ status: 503, retryAfter: 7 })
      expect(await queued).toMatchObject({ status: 503, code: 'retry_after', retryAfter: 7 })
      now.mockReturnValue(1_800_000_002_100)
      await expect(client.get('/operator/v1/plugins')).rejects.toMatchObject({ code: 'retry_after', retryAfter: 5 })
      const canceled = new AbortController()
      canceled.abort()
      await expect(client.get('/operator/v1/plugins', canceled.signal)).rejects.toMatchObject({ name: 'AbortError' })
      now.mockReturnValue(1_800_000_007_000)
      expect(fetcher).toHaveBeenCalledTimes(4)
      const explicitRetry = client.get('/operator/v1/plugins')
      await vi.waitFor(() => expect(fetcher).toHaveBeenCalledTimes(5))
      pending[4].resolve(response({ data: [] }))
      expect(await explicitRetry).toEqual({ data: [] })
      client.close()
      await Promise.all(active)
    } finally {
      client.close()
      now.mockRestore()
    }
  })

  it('honors an HTTP-date Retry-After on 429, including non-JSON responses', async () => {
    const start = Date.parse('Thu, 10 Sep 2026 15:00:00 GMT')
    const now = vi.spyOn(Date, 'now').mockReturnValue(start)
    const fetcher = vi.fn()
      .mockResolvedValueOnce(new Response('Busy', { status: 429, headers: { 'Retry-After': 'Thu, 10 Sep 2026 15:00:03 GMT' } }))
      .mockResolvedValue(response({ data: [] }))
    const client = new OperatorClient('token', { fetch: fetcher })
    try {
      await expect(client.get('/operator/v1/tenants')).rejects.toMatchObject({ status: 429, code: 'invalid_response', retryAfter: 3 })
      client.cancelPending()
      await expect(client.get('/operator/v1/plugins')).rejects.toMatchObject({ status: 429, code: 'retry_after', retryAfter: 3 })
      expect(fetcher).toHaveBeenCalledOnce()
      now.mockReturnValue(start + 3_000)
      expect(await client.get('/operator/v1/plugins')).toEqual({ data: [] })
      expect(fetcher).toHaveBeenCalledTimes(2)
    } finally {
      client.close()
      now.mockRestore()
    }
  })

  it.each([undefined, 'invalid', '-1', '0', 'Thu, 10 Sep 2020 15:00:00 GMT'])('allows immediate explicit retries without a positive valid Retry-After: %s', async (header) => {
    const fetcher = vi.fn()
      .mockResolvedValueOnce(response({ error: { code: 'busy' } }, 503, header === undefined ? {} : { 'Retry-After': header }))
      .mockResolvedValue(response({ data: [] }))
    const client = new OperatorClient('token', { fetch: fetcher })
    await expect(client.get('/operator/v1/tenants')).rejects.toMatchObject({ status: 503 })
    expect(await client.get('/operator/v1/tenants')).toEqual({ data: [] })
    expect(fetcher).toHaveBeenCalledTimes(2)
    client.close()
  })

  it('preserves catalog conflict code for the page-specific snapshot reset', async () => {
    const fetcher = vi.fn().mockResolvedValue(response({ error: { code: 'plugin_catalog_changed', message: 'snapshot changed', request_id: 'req-2' } }, 409))
    await expect(new OperatorClient('token', { fetch: fetcher }).get('/operator/v1/plugins')).rejects.toMatchObject({ status: 409, code: 'plugin_catalog_changed' })
  })

  it('rejects a redirect or non-JSON response without treating it as an empty page', async () => {
    const fetcher = vi.fn()
      .mockResolvedValueOnce(new Response('', { status: 302, headers: { Location: 'https://example.com' } }))
      .mockResolvedValueOnce(new Response('<!doctype html>', { status: 200 }))
    const client = new OperatorClient('token', { fetch: fetcher })
    await expect(client.get('/operator/v1/tenants')).rejects.toMatchObject({ code: 'redirect_rejected' })
    await expect(client.get('/operator/v1/tenants')).rejects.toMatchObject({ code: 'invalid_response' })
  })

  it('keeps int64 maxima and versions exact before any JavaScript Number conversion', async () => {
    const raw = '{"config_version":9007199254740993,"provider_budget_limit":9223372036854775807,"minimum":-9223372036854775808,"small":20,"nested":{"version":9007199254740992}}'
    const expected = { config_version: '9007199254740993', provider_budget_limit: '9223372036854775807', minimum: '-9223372036854775808', small: 20, nested: { version: '9007199254740992' } }
    expect(parseOperatorJSON(raw)).toEqual(expected)
    const fetcher = vi.fn().mockResolvedValue(new Response(raw))
    expect(await new OperatorClient('token', { fetch: fetcher }).get('/operator/v1/tenants')).toEqual(expected)
  })

  it('uses a safe connection error instead of exposing a raw fetch failure', async () => {
    const fetcher = vi.fn().mockRejectedValue(new Error('raw details'))
    const error = await new OperatorClient('token', { fetch: fetcher }).get('/operator/v1/tenants').catch((error: unknown) => error)
    expect(error).toBeInstanceOf(OperatorError)
    expect(error).toMatchObject({ status: 0, code: 'network_error' })
    expect((error as Error).message).not.toContain('raw details')
  })

  it.each(['post', 'patch'] as const)('sends %s JSON fields in the body with the same connection safeguards and no persistent body state', async (method) => {
    const fetcher = vi.fn().mockResolvedValue(response({ id: 'created', config_version: 1 }, method === 'post' ? 201 : 200))
    const client = new OperatorClient('operator-secret', { fetch: fetcher })
    const body = { name: '上游密钥', secret: 'credential-secret', numeric_label: '9223372036854775807' }
    expect(await client[method]('/operator/v1/tenants/tenant/channels/channel/credentials', body)).toEqual({ id: 'created', config_version: 1 })
    expect(fetcher).toHaveBeenCalledOnce()
    expect(fetcher).toHaveBeenCalledWith('/operator/v1/tenants/tenant/channels/channel/credentials', expect.objectContaining({
      method: method.toUpperCase(), body: JSON.stringify(body), redirect: 'error', credentials: 'omit',
      mode: 'same-origin', cache: 'no-store', referrerPolicy: 'no-referrer',
      headers: { Accept: 'application/json', Authorization: 'Bearer operator-secret', 'Content-Type': 'application/json' },
    }))
    expect(JSON.stringify(client)).not.toContain('secret')
    client.close()
  })

  it('round trips int64 versions as exact JSON integers without coercing other text fields', async () => {
    const fetcher = vi.fn()
      .mockResolvedValueOnce(new Response('{"config_version":9007199254740993}'))
      .mockResolvedValueOnce(new Response('{"config_version":9007199254740994}'))
    const client = new OperatorClient('token', { fetch: fetcher })
    const current = await client.get<{ config_version: string }>('/operator/v1/tenants')
    const result = await client.patch('/operator/v1/tenants/tenant/channels/channel/status', {
      expected_version: operatorInt64(current.config_version), max: operatorInt64('9223372036854775807'),
      min: operatorInt64('-9223372036854775808'), small: operatorInt64(1),
      label: '9007199254740993', status: 'DISABLED',
    })
    expect(fetcher.mock.calls[1][1].body).toBe('{"expected_version":9007199254740993,"max":9223372036854775807,"min":-9223372036854775808,"small":1,"label":"9007199254740993","status":"DISABLED"}')
    expect(result).toEqual({ config_version: '9007199254740994' })
  })

  it.each(['9223372036854775808', '-9223372036854775809', '1.5', '1e3', ' 1', '01', '', NaN, Infinity, 9007199254740992])('rejects an inexact or out-of-range integer before encoding: %s', (value) => {
    expect(() => operatorInt64(value)).toThrow(OperatorError)
  })

  it.each([9007199254740992, Infinity, NaN])('does not silently encode an unsafe Number body field: %s', async (value) => {
    const fetcher = vi.fn()
    const client = new OperatorClient('token', { fetch: fetcher })
    await expect(client.patch('/operator/v1/tenants/tenant/channels/channel/status', { expected_version: value })).rejects.toMatchObject({ code: 'invalid_body', outcomeUnknown: false })
    expect(fetcher).not.toHaveBeenCalled()
  })

  it('sanitizes serialization failures without dispatching or exposing secret body content', async () => {
    const fetcher = vi.fn()
    const client = new OperatorClient('token', { fetch: fetcher })
    const body = { toJSON: () => { throw new Error('credential-secret') } }
    const error = await client.post('/operator/v1/tenants/tenant/channels', body).catch((error: unknown) => error)
    expect(error).toMatchObject({ code: 'invalid_body', outcomeUnknown: false })
    expect((error as Error).message).not.toContain('credential-secret')
    expect(fetcher).not.toHaveBeenCalled()
  })

  it.each(['https://example.com/operator/v1/tenants', '/v1/images/generations', '/operator/v1/tenants?secret=credential-secret'])('rejects an unsafe write path without sending its token or body: %s', async (path) => {
    const fetcher = vi.fn()
    const client = new OperatorClient('token', { fetch: fetcher })
    await expect(client.post(path, { secret: 'credential-secret' })).rejects.toMatchObject({ code: 'invalid_path', outcomeUnknown: false })
    expect(fetcher).not.toHaveBeenCalled()
  })

  it('returns an uncertain write outcome for a network failure and never retries or exposes transport details', async () => {
    const fetcher = vi.fn().mockRejectedValue(new Error('credential-secret raw fetch details'))
    const client = new OperatorClient('token', { fetch: fetcher })
    const error = await client.post('/operator/v1/tenants/tenant/channels', { secret: 'credential-secret' }).catch((error: unknown) => error)
    expect(error).toMatchObject({ status: 0, code: 'write_outcome_unknown', outcomeUnknown: true })
    expect((error as Error).message).toContain('不要直接重复提交')
    expect((error as Error).message).not.toContain('credential-secret')
    expect(fetcher).toHaveBeenCalledOnce()
  })

  it.each([200, 201, 502])('marks a non-JSON write response as uncertain for HTTP %s', async (status) => {
    const fetcher = vi.fn().mockResolvedValue(new Response('proxy HTML credential-secret', { status, headers: { 'X-Request-ID': 'req-write' } }))
    const error = await new OperatorClient('token', { fetch: fetcher }).post('/operator/v1/tenants/tenant/channels', {}).catch((error: unknown) => error)
    expect(error).toMatchObject({ status, code: 'invalid_response', outcomeUnknown: true, requestId: 'req-write' })
    expect((error as Error).message).not.toContain('credential-secret')
    expect(fetcher).toHaveBeenCalledOnce()
  })

  it('preserves a confirmed write conflict without refetching a version or resubmitting', async () => {
    const fetcher = vi.fn().mockResolvedValue(response({ error: { code: 'configuration_version_conflict', message: '刷新配置', request_id: 'req-conflict' } }, 409))
    await expect(new OperatorClient('token', { fetch: fetcher }).patch('/operator/v1/tenants/tenant/channels/channel/status', { expected_version: operatorInt64('9007199254740993'), status: 'DISABLED' })).rejects.toMatchObject({
      status: 409, code: 'configuration_version_conflict', outcomeUnknown: false, requestId: 'req-conflict',
    })
    expect(fetcher).toHaveBeenCalledOnce()
  })

  it('shares the read queue with writes and distinguishes unsent cancellation from an uncertain dispatched write', async () => {
    const { fetcher } = pendingFetch()
    const client = new OperatorClient('token', { fetch: fetcher })
    const dispatched = client.post('/operator/v1/tenants/tenant/channels', {}).catch((error: unknown) => error)
    const reads = Array.from({ length: 3 }, () => client.get('/operator/v1/tenants').catch((error: unknown) => error))
    const queued = client.patch('/operator/v1/tenants/tenant/channels/channel/status', {}).catch((error: unknown) => error)
    await vi.waitFor(() => expect(fetcher).toHaveBeenCalledTimes(4))
    client.cancelPending()
    expect(await dispatched).toMatchObject({ code: 'write_outcome_unknown', outcomeUnknown: true })
    expect(await queued).toMatchObject({ name: 'AbortError' })
    for (const error of await Promise.all(reads)) expect(error).toMatchObject({ name: 'AbortError' })
    expect(fetcher).toHaveBeenCalledTimes(4)
    client.close()
  })

  it('does not dispatch a write with an already canceled caller signal', async () => {
    const fetcher = vi.fn()
    const cancellation = new AbortController()
    cancellation.abort()
    await expect(new OperatorClient('token', { fetch: fetcher }).post('/operator/v1/tenants/tenant/channels', {}, cancellation.signal)).rejects.toMatchObject({ name: 'AbortError' })
    expect(fetcher).not.toHaveBeenCalled()
  })

  it('401 on a write closes the connection and invalidates subsequent requests without retrying', async () => {
    const onUnauthorized = vi.fn()
    const fetcher = vi.fn().mockResolvedValue(response({ error: { code: 'invalid_operator_token' } }, 401))
    const client = new OperatorClient('token', { fetch: fetcher, onUnauthorized })
    await expect(client.post('/operator/v1/tenants/tenant/channels', {})).rejects.toMatchObject({ status: 401, code: 'unauthorized', outcomeUnknown: false })
    await expect(client.patch('/operator/v1/tenants/tenant/channels/channel/status', {})).rejects.toMatchObject({ name: 'AbortError' })
    expect(onUnauthorized).toHaveBeenCalledOnce()
    expect(fetcher).toHaveBeenCalledOnce()
  })

  it.each([429, 503])('applies an HTTP %s write cooldown to queued writes and reads without automatic resubmission', async (status) => {
    const now = vi.spyOn(Date, 'now').mockReturnValue(1_800_000_000_000)
    const { pending, fetcher } = pendingFetch()
    const client = new OperatorClient('token', { fetch: fetcher })
    try {
      const write = client.post('/operator/v1/tenants/tenant/channels', {}).catch((error: unknown) => error)
      const reads = Array.from({ length: 3 }, () => client.get('/operator/v1/tenants').catch((error: unknown) => error))
      const queued = client.patch('/operator/v1/tenants/tenant/channels/channel/status', {}).catch((error: unknown) => error)
      await vi.waitFor(() => expect(fetcher).toHaveBeenCalledTimes(4))
      pending[0].resolve(response({ error: { code: 'busy' } }, status, { 'Retry-After': '5' }))
      expect(await write).toMatchObject({ status, retryAfter: 5, outcomeUnknown: false })
      expect(await queued).toMatchObject({ code: 'retry_after', retryAfter: 5, outcomeUnknown: false })
      await expect(client.get('/operator/v1/plugins')).rejects.toMatchObject({ code: 'retry_after' })
      expect(fetcher).toHaveBeenCalledTimes(4)
      now.mockReturnValue(1_800_000_005_000)
      const explicitWrite = client.post('/operator/v1/tenants/tenant/channels', {})
      await vi.waitFor(() => expect(fetcher).toHaveBeenCalledTimes(5))
      pending[4].resolve(response({ id: 'created' }, 201))
      expect(await explicitWrite).toEqual({ id: 'created' })
      client.close()
      await Promise.all(reads)
    } finally {
      client.close()
      now.mockRestore()
    }
  })
})
