import type { RequestEvent } from '../src/shared/domain/http-exchange'
import { describe, expect, it } from 'vitest'
import { boundRequestEvents, createIndexedDBRunHistoryBackend, createRunHistoryStore, decodeRunHistory, interruptRequestEvents, maxRequestEventBytes, maxRequestEvents, requestEventsBytes, type RunHistoryBackend, type RunHistoryState } from '../src/features/playground/run-history'

function memoryBackend() {
  const values = new Map<string, unknown>()
  const backend: RunHistoryBackend = {
    get: async key => values.get(key),
    put: async (key, value) => { values.set(key, structuredClone(value)) },
    delete: async key => { values.delete(key) },
  }
  return { backend, values }
}

const request = { method: 'POST' as const, url: 'https://example.test/v1/images', path: '/v1/images', headers: { authorization: 'Bearer <API_KEY>' }, body: '{"prompt":"cat"}', encoding: 'json' as const }
const response = { method: 'POST' as const, path: '/v1/images', status: 200, headers: {}, body: '{}', truncated: false, mediaOmitted: false, bodyState: 'complete' as const }
const state: RunHistoryState = {
  status: '已完成', jobID: 'job_01ARZ3NDEKTSV4RRFFQ69G5FAV', error: '', model: 'image-test', protocol: 'OPENAI', protocolLabel: 'OpenAI Images', events: [{ id: 'submit-1', phase: 'submit', state: 'completed', startedAt: '2026-11-12T00:00:00Z', request, response }], droppedEvents: 0,
  artifacts: [{ id: 'url', media_type: 'image/png', url: 'https://example.test/image.png', width: 1024, height: 1024 }, { id: 'inline', media_type: 'image/webp', b64_json: 'YWJjZA==' }],
}

describe('playground run history', () => {
  it('round trips URL and base64 artifacts without persisting execution credentials', async () => {
    const { backend, values } = memoryBackend()
    const store = createRunHistoryStore('tenant:key:roundtrip', backend)
    expect(await store.createWriter().save(state)).toBe(true)
    const restored = await store.read()
    expect(restored).toMatchObject(state)
    expect(restored?.artifacts[1].b64_json).toBe('YWJjZA==')
    const raw = JSON.stringify(values.get('tenant:key:roundtrip'))
    expect(raw).not.toContain('real-api-key')
    expect(raw).not.toMatch(/idempotency-key/i)
    expect(raw).not.toContain('RunSettings')
  })

  it('preserves request headers when restoring a saved request snapshot', () => {
    const restored = decodeRunHistory({
      version: 2, updatedAt: new Date().toISOString(), ...state,
      events: [{ ...state.events[0], request: { ...request, headers: { ...request.headers, 'Idempotency-Key': 'legacy-key' } } }],
    })
    expect(restored?.events[0].request?.headers).toHaveProperty('Idempotency-Key', 'legacy-key')
  })

  it('does not rewrite stored request headers on read', async () => {
    const { backend, values } = memoryBackend()
    const store = createRunHistoryStore('tenant:key:legacy-header', backend)
    values.set('tenant:key:legacy-header', {
      version: 2, updatedAt: new Date().toISOString(), ...state,
      events: [{ ...state.events[0], request: { ...request, headers: { ...request.headers, 'Idempotency-Key': 'legacy-key' } } }],
    })
    await store.read()
    expect(JSON.stringify(values.get('tenant:key:legacy-header'))).toContain('Idempotency-Key')
  })

  it('normalizes pending runs to a resumable idle presentation', async () => {
    const { backend } = memoryBackend()
    const store = createRunHistoryStore('tenant:key:pending', backend)
    await store.createWriter().save({ ...state, status: '等待上游' }, { pending: true })
    expect((await store.read())?.status).toBe('等待继续')
  })

  it('isolates keys and rejects malformed or oversized records', async () => {
    const { backend } = memoryBackend()
    const first = createRunHistoryStore('tenant:key:first', backend)
    const second = createRunHistoryStore('tenant:key:second', backend)
    await first.createWriter().save(state)
    expect(await second.read()).toBeNull()
    expect(decodeRunHistory({ version: 3 })).toBeNull()
    expect(decodeRunHistory({ version: 2, updatedAt: new Date().toISOString(), ...state, artifacts: Array.from({ length: 33 }, () => ({ url: 'https://example.test/a.png' })) })).toBeNull()
    expect(decodeRunHistory({ version: 2, updatedAt: new Date().toISOString(), ...state, artifacts: [{ b64_json: 'x'.repeat(64 * 1024 * 1024 + 1) }] })).toBeNull()
    expect(decodeRunHistory({ version: 2, updatedAt: new Date().toISOString(), ...state, error: 'x'.repeat(64 * 1024 + 1) })).toBeNull()
  })

  it('projects snapshots and artifacts without retaining unknown fields', () => {
    const decoded = decodeRunHistory({
      version: 2, updatedAt: new Date().toISOString(), ...state,
      events: [{ ...state.events[0], request: { ...request, credentials: 'real-secret' }, response: { ...response, token: 'real-secret' } }],
      artifacts: [{ ...state.artifacts[0], credential: 'real-secret' }],
    })
    expect(decoded?.events[0].request).toEqual(request)
    expect(decoded?.events[0].response).toEqual(response)
    expect(decoded?.artifacts).toEqual([state.artifacts[0]])
    expect(JSON.stringify(decoded)).not.toContain('real-secret')
  })

  it('migrates legacy snapshots without inventing a request-response pairing', () => {
    const oldResponse = { ...response, method: 'GET', path: '/v1/jobs/job-1' }
    const legacy = { ...state, events: undefined, droppedEvents: undefined }
    const decoded = decodeRunHistory({ version: 1, updatedAt: new Date().toISOString(), ...legacy, request, response: oldResponse })
    expect(decoded?.version).toBe(2)
    expect(decoded?.events).toHaveLength(2)
    expect(decoded?.events[0]).toMatchObject({ request, response: null, phase: 'legacy' })
    expect(decoded?.events[1]).toMatchObject({ request: null, response: oldResponse, phase: 'legacy' })
    expect(decoded).not.toHaveProperty('request')
    expect(decoded).not.toHaveProperty('response')
  })

  it('does not claim matching legacy method/path proves an exchange either', () => {
    const legacy = { ...state, events: undefined, droppedEvents: undefined }
    const decoded = decodeRunHistory({ version: 1, updatedAt: new Date().toISOString(), ...legacy, request, response })
    expect(decoded?.events).toHaveLength(2)
    expect(decoded?.events.every(event => !(event.request && event.response))).toBe(true)
  })

  it('accepts the transitional per-call draft without merging mismatched legacy snapshots', () => {
    const decoded = decodeRunHistory({ version: 1, updatedAt: new Date().toISOString(), ...state, request, response,
      events: [{ id: 'draft-submit', phase: '提交生成请求', startedAt: state.events[0].startedAt, request, response },
        { id: 'draft-poll', phase: '查询任务状态', startedAt: state.events[0].startedAt, request: { ...request, method: 'GET' }, response: null }] })
    expect(decoded?.events[0]).toMatchObject({ phase: 'submit', state: 'completed', request, response })
    expect(decoded?.events[1]).toMatchObject({ phase: 'poll', state: 'interrupted', response: null })
  })

  it('rejects malformed, mismatched, duplicate or oversized event records', () => {
    const encoded = { version: 2, updatedAt: new Date().toISOString(), ...state }
    expect(decodeRunHistory({ ...encoded, events: [{ ...state.events[0], response: { ...response, method: 'GET' } }] })).toBeNull()
    expect(decodeRunHistory({ ...encoded, events: [state.events[0], state.events[0]] })).toBeNull()
    expect(decodeRunHistory({ ...encoded, events: [{ ...state.events[0], request: { ...request, headers: 'invalid' } }] })).toBeNull()
    expect(decodeRunHistory({ ...encoded, events: Array.from({ length: maxRequestEvents + 1 }, (_, index) => ({ ...state.events[0], id: String(index) })) })).toBeNull()
    expect(decodeRunHistory({ ...encoded, droppedEvents: -1 })).toBeNull()
    const oversized = Array.from({ length: 12 }, (_, index) => ({ ...state.events[0], id: String(index), request: { ...request, body: '中'.repeat(500_000) } }))
    expect(requestEventsBytes(oversized)).toBeGreaterThan(maxRequestEventBytes)
    expect(decodeRunHistory({ ...encoded, events: oversized })).toBeNull()
  })

  it('keeps the original submission and newest exchanges while counting evictions', () => {
    const events: RequestEvent[] = Array.from({ length: maxRequestEvents + 4 }, (_, index) => ({ ...state.events[0], phase: index === 0 ? 'submit' : 'poll', id: 'event-' + index, request: { ...request, body: '中'.repeat(150_000) }, response: null }))
    const bounded = boundRequestEvents(events, 7)
    expect(bounded.events.length).toBeLessThan(maxRequestEvents)
    expect(bounded.events[0].id).toBe('event-0')
    expect(bounded.events.at(-1)?.id).toBe('event-' + (maxRequestEvents + 3))
    expect(bounded.droppedEvents).toBe(7 + events.length - bounded.events.length)
    expect(requestEventsBytes(bounded.events)).toBeLessThanOrEqual(maxRequestEventBytes)
  })

  it('restores pending headers as interrupted without discarding their HTTP metadata', async () => {
    const { backend } = memoryBackend()
    const store = createRunHistoryStore('tenant:key:interrupted', backend)
    const pending: RequestEvent = { ...state.events[0], state: 'headers_received', response: { ...response, body: '', bodyState: 'pending' } }
    await store.createWriter().save({ ...state, events: [pending] }, { pending: true })
    const saved = (await store.read())!
    const restored = interruptRequestEvents(saved.events)
    expect(restored[0]).toMatchObject({ state: 'interrupted', response: { status: 200, bodyState: 'interrupted' } })
    expect(restored[0].endedAt).toBeDefined()
    expect(interruptRequestEvents(restored)).toEqual(restored)
  })

  it('serializes writes and permanently invalidates old writers when cleared', async () => {
    const { backend } = memoryBackend()
    const store = createRunHistoryStore('tenant:key:clear', backend)
    const stale = store.createWriter()
    await stale.save(state)
    expect(await store.clear()).toBe(true)
    expect(await stale.save({ ...state, status: 'late response' })).toBe(false)
    expect(await store.read()).toBeNull()
    expect(await store.createWriter().save({ ...state, status: 'new run' })).toBe(true)
    expect((await store.read())?.status).toBe('new run')
  })

  it('surfaces backend read failures to the caller', async () => {
    const backend: RunHistoryBackend = { get: async () => { throw new Error('storage failed') }, put: async () => undefined, delete: async () => undefined }
    await expect(createRunHistoryStore('tenant:key:failure', backend).read()).rejects.toThrow('storage failed')
  })

  it('constructs without IndexedDB and reports failures only when used', async () => {
    const original = globalThis.indexedDB
    Object.defineProperty(globalThis, 'indexedDB', { configurable: true, value: undefined })
    try {
      let store: ReturnType<typeof createRunHistoryStore> | undefined
      expect(() => { store = createRunHistoryStore('tenant:key:no-indexed-db') }).not.toThrow()
      await expect(store!.read()).rejects.toThrow('IndexedDB unavailable')
      expect(await store!.createWriter().save(state)).toBe(false)
    } finally {
      Object.defineProperty(globalThis, 'indexedDB', { configurable: true, value: original })
    }
  })

  it('waits for transaction completion instead of request success', async () => {
    let requestSuccess: (() => void) | undefined
    let transactionComplete: (() => void) | undefined
    const operation = { result: undefined, error: null, onsuccess: null, onerror: null } as unknown as IDBRequest<IDBValidKey>
    const transaction = {
      objectStore: () => ({ put: () => operation }),
      oncomplete: null, onerror: null, onabort: null, error: null,
    } as unknown as IDBTransaction
    const database = { transaction: () => transaction } as unknown as IDBDatabase
    const open = { result: database, error: null, onupgradeneeded: null, onsuccess: null, onerror: null, onblocked: null } as unknown as IDBOpenDBRequest
    const factory = { open: () => open } as unknown as IDBFactory
    const pending = createIndexedDBRunHistoryBackend(factory).put('key', { value: true })
    queueMicrotask(() => {
      open.onsuccess?.(new Event('success') as IDBVersionChangeEvent)
      requestSuccess = () => operation.onsuccess?.(new Event('success'))
      transactionComplete = () => transaction.oncomplete?.(new Event('complete'))
      requestSuccess()
    })
    let settled = false
    void pending.then(() => { settled = true })
    await new Promise(resolve => setTimeout(resolve, 0))
    expect(requestSuccess).toBeDefined()
    expect(settled).toBe(false)
    transactionComplete!()
    await expect(pending).resolves.toBeUndefined()
  })
})
