import { describe, expect, it, vi } from 'vitest'
import { executeRecordedRequest, HttpExchangeError, prepareRequest, redactExchangeError, type RequestEvent, type RequestSettings } from '../src/features/playground/request'

const settings: RequestSettings = { endpoint: 'https://example.test', key: 'real-api-key', channelID: '', protocol: 'OPENAI', model: 'public-image', prompt: 'cat', negativePrompt: '', count: 1, delivery: 'url' }
const prepared = prepareRequest(settings, '/native/status', { task: 'task-1' })

describe('recorded HTTP exchanges', () => {
  it('records explicit POST polling phase through request, headers and complete response', async () => {
    const events: RequestEvent[] = []
    let release!: (body: string) => void
    const body = new Promise<string>(resolve => { release = resolve })
    const response = { status: 200, ok: true, headers: new Headers({ 'X-Request-ID': 'req-1' }), text: () => body } as Response
    const pending = executeRecordedRequest(prepared, { phase: 'poll', key: settings.key, signal: new AbortController().signal, onEvent: event => events.push(event), fetcher: vi.fn().mockResolvedValue(response) })
    await Promise.resolve()
    expect(events.map(event => event.state)).toEqual(['pending', 'headers_received'])
    expect(events[1].response).toMatchObject({ status: 200, body: '', bodyState: 'pending', headers: { 'x-request-id': 'req-1' } })
    expect(events.every(event => event.phase === 'poll')).toBe(true)
    release('{"status":"ready","api_key":"provider-secret"}')
    const result = await pending
    expect(result.decoded).toEqual({ status: 'ready', api_key: 'provider-secret' })
    expect(events.at(-1)).toMatchObject({ state: 'completed', response: { bodyState: 'complete' } })
    expect(events.at(-1)?.response?.body).toContain('<REDACTED>')
    expect(events.at(-1)?.endedAt).toBeDefined()
    expect(new Set(events.map(event => event.id)).size).toBe(1)
    expect(JSON.stringify(events)).not.toContain(settings.key)
  })

  it('records a network rejection without inventing an HTTP response or exposing fetch errors', async () => {
    const events: RequestEvent[] = []
    const pending = executeRecordedRequest(prepared, { phase: 'submit', key: settings.key, signal: new AbortController().signal, onEvent: event => events.push(event), fetcher: vi.fn().mockRejectedValue(new Error('https://user:password@example.test/?api_key=secret')) })
    await expect(pending).rejects.toBeInstanceOf(HttpExchangeError)
    expect(events.at(-1)).toMatchObject({ state: 'failed', response: null })
    expect(JSON.stringify(events)).not.toContain('password')
    expect(JSON.stringify(events)).not.toContain('api_key=secret')
  })

  it('retains HTTP metadata when the body disconnects', async () => {
    const events: RequestEvent[] = []
    const response = { status: 502, ok: false, headers: new Headers({ 'X-Request-ID': 'req-error' }), text: () => Promise.reject(new Error('stream lost secret')) } as Response
    await expect(executeRecordedRequest(prepared, { phase: 'result', key: settings.key, signal: new AbortController().signal, onEvent: event => events.push(event), fetcher: vi.fn().mockResolvedValue(response) })).rejects.toBeInstanceOf(HttpExchangeError)
    expect(events.at(-1)).toMatchObject({ state: 'interrupted', response: { status: 502, bodyState: 'interrupted', headers: { 'x-request-id': 'req-error' } } })
    expect(events.at(-1)?.error).toContain('正文读取中断')
    expect(JSON.stringify(events)).not.toContain('stream lost secret')
  })

  it('records cancellation during body reception separately from server cancellation requests', async () => {
    const events: RequestEvent[] = []
    const controller = new AbortController()
    let release!: () => void
    const body = new Promise<string>(resolve => { release = () => resolve('{}') })
    const response = { status: 200, ok: true, headers: new Headers(), text: () => body } as Response
    const pending = executeRecordedRequest(prepared, { phase: 'poll', key: settings.key, signal: controller.signal, onEvent: event => events.push(event), fetcher: vi.fn().mockResolvedValue(response) })
    await Promise.resolve()
    controller.abort(); release()
    await expect(pending).rejects.toBeInstanceOf(HttpExchangeError)
    expect(events.at(-1)).toMatchObject({ phase: 'poll', state: 'canceled', response: { status: 200, bodyState: 'interrupted' } })
  })

  it('keeps HTTP error responses complete and does not reinterpret application TypeErrors as network failures', async () => {
    const events: RequestEvent[] = []
    const response = new Response('{"error":{"message":"invalid input"}}', { status: 400 })
    const result = await executeRecordedRequest(prepared, { phase: 'cancel', key: settings.key, signal: new AbortController().signal, onEvent: event => events.push(event), fetcher: vi.fn().mockResolvedValue(response) })
    expect(result.event).toMatchObject({ phase: 'cancel', state: 'failed', response: { status: 400, bodyState: 'complete' } })
    expect(result.event.error).toBeUndefined()
  })

  it('redacts known credentials and credential-bearing error text', () => {
    const safe = redactExchangeError('real-api-key Bearer upstream-token https://user:pwd@example.test/?api_key=upstream-secret password=pwd', settings.key)
    expect(safe).not.toContain('real-api-key')
    expect(safe).not.toContain('upstream-token')
    expect(safe).not.toContain('upstream-secret')
    expect(safe).not.toContain('user:pwd')
    expect(safe).not.toContain('password=pwd')
  })

  it('bounds request display while preserving the transport body', () => {
    const payload = { prompt: 'x'.repeat(100_000), api_key: 'hidden', contents: [{ parts: [{ inlineData: { mimeType: 'image/png', data: 'a'.repeat(100_000) } }] }] }
    const request = prepareRequest(settings, '/v1/images', payload)
    expect(request.init.body).toBe(JSON.stringify(payload))
    expect(request.snapshot.truncated).toBe(true)
    expect(request.snapshot.body.length).toBeLessThanOrEqual(65_538)
    expect(request.snapshot.body).not.toContain('"hidden"')
  })
})
