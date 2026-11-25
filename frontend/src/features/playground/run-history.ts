import type { Artifact } from './protocols'
import { isRequestEventPending, type RequestEvent, type RequestPhase, type RequestSnapshot, type ResponseSnapshot } from '@/shared/domain/http-exchange'

export type RunHistoryState = {
  status: string
  jobID: string
  artifacts: Artifact[]
  error: string
  model: string
  protocol: string | null
  protocolLabel: string
  events: RequestEvent[]
  droppedEvents: number
}

export type SavedRunHistory = RunHistoryState & { version: 2; updatedAt: string }
export type RunHistoryBackend = {
  get: (key: string) => Promise<unknown>
  put: (key: string, value: unknown) => Promise<void>
  delete: (key: string) => Promise<void>
}

type Queue = { generation: number; tail: Promise<void> }
const queues = new Map<string, Queue>()
const databaseName = 'media2api-playground'
const storeName = 'run-history'
const maxArtifacts = 32
const maxArtifactData = 64 * 1024 * 1024
const maxSnapshotBody = 1024 * 1024
export const maxRequestEvents = 32
export const maxRequestEventBytes = 8 * 1024 * 1024
const isRecord = (value: unknown): value is Record<string, unknown> => !!value && typeof value === 'object' && !Array.isArray(value)
const text = (value: unknown, limit: number): value is string => typeof value === 'string' && value.length <= limit

function projectHeaders(value: unknown): Record<string, string> | null {
  if (!isRecord(value) || Object.keys(value).length > 128) return null
  const projected: Record<string, string> = {}
  for (const [name, header] of Object.entries(value)) {
    if (!text(name, 256) || !text(header, 16_384)) return null
    projected[name] = header
  }
  return projected
}

function projectRequest(value: unknown): RequestSnapshot | null {
  if (!isRecord(value)) return null
  const headers = projectHeaders(value.headers)
  if ((value.method !== 'GET' && value.method !== 'POST') || !text(value.url, 16_384) || !text(value.path, 16_384) ||
    !headers || !text(value.body, maxSnapshotBody) || !['none', 'json', 'multipart'].includes(String(value.encoding))) return null
  return { method: value.method, url: value.url, path: value.path, headers, body: value.body, encoding: value.encoding as RequestSnapshot['encoding'], ...(value.truncated === true ? { truncated: true } : {}), ...(value.mediaOmitted === true ? { mediaOmitted: true } : {}) }
}

function projectResponse(value: unknown): ResponseSnapshot | null {
  if (!isRecord(value)) return null
  const headers = projectHeaders(value.headers)
  if ((value.method !== 'GET' && value.method !== 'POST') || !text(value.path, 16_384) ||
    typeof value.status !== 'number' || !Number.isInteger(value.status) || value.status < 0 || value.status > 599 ||
    !headers || !text(value.body, maxSnapshotBody) || typeof value.truncated !== 'boolean' || typeof value.mediaOmitted !== 'boolean') return null
  if (value.bodyState !== undefined && !['pending', 'complete', 'interrupted'].includes(String(value.bodyState))) return null
  return { method: value.method, path: value.path, status: value.status, headers, body: value.body, truncated: value.truncated, mediaOmitted: value.mediaOmitted, bodyState: value.bodyState as ResponseSnapshot['bodyState'] ?? 'complete' }
}

const phases: RequestPhase[] = ['submit', 'poll', 'result', 'cancel', 'replay', 'legacy']
function projectEvent(value: unknown): RequestEvent | null {
  if (!isRecord(value) || !text(value.id, 128) || !value.id || !text(value.startedAt, 64) || !Number.isFinite(Date.parse(value.startedAt)) ||
    !phases.includes(value.phase as RequestPhase) || !['pending', 'headers_received', 'completed', 'failed', 'canceled', 'interrupted'].includes(String(value.state)) ||
    (value.endedAt !== undefined && (!text(value.endedAt, 64) || !Number.isFinite(Date.parse(value.endedAt))))) return null
  const request = value.request === null ? null : projectRequest(value.request)
  const response = value.response === null ? null : projectResponse(value.response)
  if ((value.request !== null && !request) || (value.response !== null && !response) || (!request && !response) ||
    (value.error !== undefined && !text(value.error, 65_536))) return null
  if (request && response && (request.method !== response.method || request.path !== response.path)) return null
  if (!request && value.phase !== 'legacy') return null
  if (value.state === 'headers_received' && response?.bodyState !== 'pending') return null
  return { id: value.id, phase: value.phase as RequestPhase, state: value.state as RequestEvent['state'], startedAt: value.startedAt,
    ...(value.endedAt ? { endedAt: value.endedAt } : {}), request, response, ...(value.error ? { error: value.error } : {}) }
}

/** A v1 first request and latest response are not proof of one HTTP exchange. */
export function migrateLegacyExchanges(request: RequestSnapshot | null, response: ResponseSnapshot | null, timestamp: string): RequestEvent[] {
  const events: RequestEvent[] = []
  if (request) events.push({ id: 'legacy-request', phase: 'legacy', state: 'interrupted', startedAt: timestamp, request, response: null, error: '旧记录只保留首次请求，未记录对应响应。' })
  if (response) events.push({ id: 'legacy-response', phase: 'legacy', state: response.status >= 400 ? 'failed' : 'completed', startedAt: timestamp, request: null, response: { ...response, bodyState: 'complete' } })
  return events
}

function migrateDraftEvents(value: unknown): RequestEvent[] | null {
  if (!Array.isArray(value) || value.length > maxRequestEvents) return null
  const events: RequestEvent[] = []
  const oldPhases: Record<string, RequestPhase> = { '提交生成请求': 'submit', '查询任务状态': 'poll', '读取图片结果': 'result', '取消任务': 'cancel', '请求上游结果': 'poll', '运行请求': 'legacy' }
  for (const item of value) {
    if (!isRecord(item) || !text(item.id, 128) || !text(item.startedAt, 64) || !Number.isFinite(Date.parse(item.startedAt))) return null
    const request = item.request === null ? null : projectRequest(item.request)
    const response = item.response === null ? null : projectResponse(item.response)
    if ((item.request !== null && !request) || (item.response !== null && !response) || (!request && !response) || (item.error !== undefined && !text(item.error, 65_536))) return null
    const phase = phases.includes(item.phase as RequestPhase) ? item.phase as RequestPhase : oldPhases[String(item.phase)] ?? 'legacy'
    // The draft stored per-call pairs, except a synthetic legacy pair inherited from v1.
    if (phase === 'legacy' || request && response && (request.method !== response.method || request.path !== response.path)) {
      events.push(...migrateLegacyExchanges(request, response, item.startedAt).map(event => ({ ...event, id: item.id + '-' + event.id })))
      continue
    }
    events.push({ id: item.id, phase, startedAt: item.startedAt, request, response,
      state: item.error ? 'failed' : response ? response.status >= 400 ? 'failed' : 'completed' : 'interrupted',
      ...(item.error ? { error: item.error } : {}) })
  }
  return new Set(events.map(event => event.id)).size === events.length ? events : null
}

export function interruptRequestEvents(events: RequestEvent[], error = '页面已离开或刷新，未完整收到本次 HTTP 响应。', state: 'interrupted' | 'canceled' = 'interrupted'): RequestEvent[] {
  return events.map(event => isRequestEventPending(event) ? {
    ...event, state, error, endedAt: new Date().toISOString(),
    response: event.response ? { ...event.response, bodyState: 'interrupted' } : null,
  } : event)
}

function projectArtifact(value: unknown): Artifact | null {
  if (!isRecord(value)) return null
  if (value.id !== undefined && !text(value.id, 512)) return null
  if (value.media_type !== undefined && !text(value.media_type, 256)) return null
  if (value.url !== undefined && !text(value.url, 16_384)) return null
  if (value.b64_json !== undefined && typeof value.b64_json !== 'string') return null
  for (const field of ['width', 'height'] as const) if (value[field] !== undefined && (!Number.isSafeInteger(value[field]) || Number(value[field]) <= 0)) return null
  const projected: Artifact = {
    ...(value.id === undefined ? {} : { id: value.id }),
    ...(value.media_type === undefined ? {} : { media_type: value.media_type }),
    ...(value.url === undefined ? {} : { url: value.url }),
    ...(value.b64_json === undefined ? {} : { b64_json: value.b64_json }),
    ...(value.width === undefined ? {} : { width: value.width as number }),
    ...(value.height === undefined ? {} : { height: value.height as number }),
  }
  return Object.keys(projected).length ? projected : null
}

export function decodeRunHistory(value: unknown): SavedRunHistory | null {
  if (!isRecord(value) || ![1, 2].includes(Number(value.version)) || !text(value.updatedAt, 64) || !Number.isFinite(Date.parse(value.updatedAt))) return null
  if (!text(value.status, 128) || !text(value.jobID, 128) || !text(value.error, 64 * 1024) || !text(value.model, 512) ||
    !(value.protocol === null || text(value.protocol, 256)) || !text(value.protocolLabel, 512) ||
    !Array.isArray(value.artifacts) || value.artifacts.length > maxArtifacts) return null
  const artifacts = value.artifacts.map(projectArtifact)
  if (artifacts.some(item => item === null) || artifacts.reduce((size, item) => size + (item?.b64_json?.length ?? 0), 0) > maxArtifactData) return null
  let events: RequestEvent[]
  let droppedEvents = 0
  if (value.version === 1) {
    const request = value.request === null ? null : projectRequest(value.request)
    const response = value.response === null ? null : projectResponse(value.response)
    if ((value.request !== null && !request) || (value.response !== null && !response)) return null
    const migrated = value.events === undefined ? migrateLegacyExchanges(request, response, value.updatedAt) : migrateDraftEvents(value.events)
    if (!migrated) return null
    const bounded = boundRequestEvents(migrated)
    events = bounded.events; droppedEvents = bounded.droppedEvents
  } else {
    if (!Array.isArray(value.events) || value.events.length > maxRequestEvents ||
      !Number.isSafeInteger(value.droppedEvents) || Number(value.droppedEvents) < 0) return null
    const projected = value.events.map(projectEvent)
    if (projected.some(event => !event)) return null
    events = projected as RequestEvent[]
    if (new Set(events.map(event => event.id)).size !== events.length || requestEventsBytes(events) > maxRequestEventBytes) return null
    droppedEvents = value.droppedEvents as number
  }
  return {
    version: 2, updatedAt: value.updatedAt, status: value.status, jobID: value.jobID,
    artifacts: artifacts as Artifact[], error: value.error, model: value.model,
    protocol: value.protocol, protocolLabel: value.protocolLabel, events, droppedEvents,
  }
}

function encodeRunHistory(state: RunHistoryState, pending: boolean): SavedRunHistory | null {
  return decodeRunHistory({ ...state, version: 2, updatedAt: new Date().toISOString(), status: pending ? '等待继续' : state.status })
}

export function createIndexedDBRunHistoryBackend(factory?: IDBFactory): RunHistoryBackend {
  let opened: Promise<IDBDatabase> | undefined
  function database() {
    if (!opened) opened = new Promise((resolve, reject) => {
      const available = factory ?? globalThis.indexedDB
      if (!available) { reject(new Error('IndexedDB unavailable')); return }
      const request = available.open(databaseName, 1)
      request.onupgradeneeded = () => { if (!request.result.objectStoreNames.contains(storeName)) request.result.createObjectStore(storeName) }
      request.onsuccess = () => resolve(request.result)
      request.onerror = () => reject(request.error ?? new Error('IndexedDB unavailable'))
      request.onblocked = () => reject(new Error('IndexedDB upgrade blocked'))
    })
    return opened
  }
  async function transaction<T>(mode: IDBTransactionMode, action: (store: IDBObjectStore) => IDBRequest<T>): Promise<T> {
    const db = await database()
    return new Promise((resolve, reject) => {
      const tx = db.transaction(storeName, mode)
      const operation = action(tx.objectStore(storeName))
      let result: T
      operation.onsuccess = () => { result = operation.result }
      operation.onerror = () => reject(operation.error ?? new Error('IndexedDB request failed'))
      tx.oncomplete = () => resolve(result)
      tx.onerror = () => reject(tx.error ?? new Error('IndexedDB transaction failed'))
      tx.onabort = () => reject(tx.error ?? new Error('IndexedDB transaction aborted'))
    })
  }
  return {
    get: key => transaction('readonly', store => store.get(key)),
    put: (key, value) => transaction('readwrite', store => store.put(value, key)).then(() => undefined),
    delete: key => transaction('readwrite', store => store.delete(key)).then(() => undefined),
  }
}

function queueFor(key: string) {
  let queue = queues.get(key)
  if (!queue) { queue = { generation: 0, tail: Promise.resolve() }; queues.set(key, queue) }
  return queue
}

const browserBackend = createIndexedDBRunHistoryBackend()

export function requestEventsBytes(events: RequestEvent[]): number {
  return new TextEncoder().encode(JSON.stringify(events)).byteLength
}

/** Keep the original submission and the newest calls, with visible omission accounting. */
export function boundRequestEvents(events: RequestEvent[], droppedEvents = 0): { events: RequestEvent[]; droppedEvents: number } {
  const bounded = [...events]
  const originalID = bounded.find(event => event.phase === 'submit' || event.phase === 'legacy' && event.request)?.id
  while (bounded.length > maxRequestEvents || requestEventsBytes(bounded) > maxRequestEventBytes) {
    // Avoid dropping the latest in-flight exchange unless it alone exceeds the budget.
    const index = bounded.length > 1 && bounded[0].id === originalID ? 1 : 0
    bounded.splice(index, 1); droppedEvents++
  }
  return { events: bounded, droppedEvents }
}

export function createRunHistoryStore(key: string, backend: RunHistoryBackend = browserBackend) {
  const queue = queueFor(key)
  function enqueue(work: () => Promise<void>) {
    const result = queue.tail.then(work)
    queue.tail = result.catch(() => undefined)
    return result
  }
  return {
    async read(): Promise<SavedRunHistory | null> {
      await queue.tail
      const raw = await backend.get(key)
      return decodeRunHistory(raw)
    },
    createWriter() {
      const generation = queue.generation
      return {
        save(state: RunHistoryState, { pending = false }: { pending?: boolean } = {}): Promise<boolean> {
          const value = encodeRunHistory(state, pending)
          if (!value || generation !== queue.generation) return Promise.resolve(false)
          return enqueue(async () => {
            if (generation !== queue.generation) return
            await backend.put(key, value)
          }).then(() => generation === queue.generation).catch(() => false)
        },
      }
    },
    clear(): Promise<boolean> {
      queue.generation++
      return enqueue(() => backend.delete(key)).then(() => true).catch(() => false)
    },
  }
}
