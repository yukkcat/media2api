import { useEffect, useMemo, useRef, useState } from 'react'
import { readArtifacts, responseObject, retryDelay, type TestProtocol } from './protocols'
import { nativePoll, readNativeTask, type NativePoll } from './protocol-tasks'
import { prepareRequest, prepareSubmission, executeRecordedRequest, redactExchangeError, type PreparedRequest, type RequestEvent, type RequestPhase, type RequestSettings } from './request'
import { clearRequestPreview, readRequestPreview } from './request-history'
import { boundRequestEvents, createRunHistoryStore, interruptRequestEvents, migrateLegacyExchanges, type RunHistoryState } from './run-history'
import { cacheArtifactImages } from './artifact-cache'

export type RunSettings = RequestSettings & { protocolLabel: string }
type Run = { settings: RunSettings; controller: AbortController; jobID: string; poll?: NativePoll; deadline: number; writer: ReturnType<ReturnType<typeof createRunHistoryStore>['createWriter']> }
type State = RunHistoryState & { busy: boolean; canCancel: boolean }
type StorageStatus = 'loading' | 'saving' | 'saved' | 'error' | 'idle'
const empty: State = { busy: false, status: '等待运行', jobID: '', artifacts: [], error: '', model: '', protocol: null, protocolLabel: '', canCancel: false, events: [], droppedEvents: 0 }
function savedCustomRevision(state: State): string {
  const encoded = state.events.find(event => event.request)?.request?.path.match(/^\/v1\/custom\/([^/?#]+)\/jobs(?:\/[^/?#]+)?$/)?.[1]
  try { return encoded ? decodeURIComponent(encoded) : '' } catch { return '' }
}
const canQueryJob = (state: State) => ['UNIFIED_ASYNC', 'MEDIA2API'].includes(state.protocol ?? '') || (!!state.protocol?.startsWith('CUSTOM_CLIENT:') && !!savedCustomRevision(state))
const terminal = new Set(['SUCCEEDED', 'FAILED', 'CANCELED'])
const labels: Record<string, string> = { CREATED: '已创建', QUEUED: '排队中', PREPARING_INPUTS: '准备输入', RUNNING: '执行中', PROVIDER_PENDING: '等待上游', RETRY_WAIT: '等待重试', RECONCILING: '对账中', STORING_ARTIFACTS: '保存图片', FINALIZING: '收尾中', SUCCEEDED: '已完成', FAILED: '失败', CANCELED: '失败', CANCEL_REQUESTED: '取消中', REVIEW_REQUIRED: '等待确认上游结果' }
const message = (error: unknown) => error instanceof Error ? error.message : '请求失败，请检查服务状态。'
class UnknownOutcomeError extends Error {}
const isCustomProtocol = (protocol: string) => protocol.startsWith('CUSTOM_CLIENT:')
const customRevision = (settings: RunSettings) => settings.protocolContext?.customTemplateRevision ?? settings.protocol.slice('CUSTOM_CLIENT:'.length)
function record(value: unknown): Record<string, unknown> | null {
  return value && typeof value === 'object' && !Array.isArray(value) ? value as Record<string, unknown> : null
}

function hasArtifactResult(value: unknown, protocol: TestProtocol): boolean {
  try { readArtifacts(value, protocol); return true } catch { return false }
}

function isTerminalResponse(value: unknown, protocol: TestProtocol): boolean {
  const { status } = readNativeTask(protocol, value)
  return ['succeeded', 'success', 'completed', 'ready', 'fail', 'failed', 'error', 'canceled', 'cancelled', 'timeout'].includes(status)
}

export function useTestRun(storageKey: string) {
  const [state, setState] = useState<State>(empty)
  const [storageStatus, setStorageStatus] = useState<StorageStatus>('loading')
  const [restoring, setRestoring] = useState(true)
  const history = useMemo(() => createRunHistoryStore(storageKey), [storageKey])
  const stateRef = useRef(state)
  const epoch = useRef(0)
  const saveVersion = useRef(0)
  const active = useRef<Run | null>(null)
  const locked = useRef(false)
  const timer = useRef<ReturnType<typeof setTimeout> | null>(null)
  const restoreController = useRef<AbortController | null>(null)
  function stop() {
    if (timer.current) clearTimeout(timer.current)
    timer.current = null
    active.current?.controller.abort(); active.current = null; locked.current = false
    restoreController.current?.abort()
  }
  function display(next: State) { stateRef.current = next; setState(next) }
  function persist(next: State, writer: Run['writer']) {
    const version = ++saveVersion.current
    const generation = epoch.current
    setStorageStatus('saving')
    void writer.save(next, { pending: next.busy }).then(saved => {
      if (generation === epoch.current && version === saveVersion.current) setStorageStatus(saved ? 'saved' : 'error')
    })
  }
  useEffect(() => {
    const lifecycle = epoch
    const generation = ++lifecycle.current
    const controller = new AbortController()
    restoreController.current = controller
    const valid = () => !controller.signal.aborted && generation === epoch.current
    setRestoring(true); setStorageStatus('loading')
    void history.read().then(async saved => {
      if (!valid()) return
      // Migrate the old redacted request-only record into the single run store.
      const legacy = saved ? null : readRequestPreview(storageKey)
      const restored: State = { ...empty, ...(saved ?? (legacy ? { protocol: legacy.protocol, protocolLabel: legacy.protocolLabel, events: migrateLegacyExchanges(legacy.request, legacy.response, new Date().toISOString()), status: '历史请求' } : {})), busy: false, canCancel: false }
      restored.events = interruptRequestEvents(restored.events)
      if (restored.status === '已取消') { restored.status = '失败'; restored.error ||= '用户取消了本次任务。' }
      display(restored)
      setStorageStatus(saved ? 'saved' : 'idle'); setRestoring(false)
      const writer = history.createWriter()
      if (legacy || saved?.events.some(event => event.state === 'pending' || event.state === 'headers_received')) {
        setStorageStatus('saving')
        const migrated = await writer.save(restored)
        if (migrated && legacy) clearRequestPreview(storageKey)
        if (!valid()) return
        setStorageStatus(migrated ? 'saved' : 'error')
      }
      if (restored.artifacts.some(item => item.url && !item.b64_json)) {
        const artifacts = await cacheArtifactImages(restored.artifacts, controller.signal)
        if (valid() && stateRef.current === restored && artifacts.some((item, index) => item !== restored.artifacts[index])) {
          const next = { ...restored, artifacts }
          display(next); persist(next, writer)
        }
      }
    }).catch(() => { if (valid()) { setStorageStatus('error'); setRestoring(false) } })
    return () => {
      const run = active.current
      if (run) {
        const next = { ...stateRef.current, events: interruptRequestEvents(stateRef.current.events) }
        stateRef.current = next
        void run.writer.save(next, { pending: next.busy })
      }
      lifecycle.current++; controller.abort()
      if (timer.current) clearTimeout(timer.current)
      active.current?.controller.abort(); active.current = null; locked.current = false
    }
  }, [history, storageKey])
  const current = (run: Run) => active.current === run && !run.controller.signal.aborted
  function update(run: Run, patch: Partial<State>) {
    if (!current(run)) return
    const detail = patch.error
    const safeError = detail === undefined ? {} : { error: redactExchangeError(detail, run.settings.key) }
    const next = { ...stateRef.current, ...patch, ...safeError }
    display(next); persist(next, run.writer)
  }
  function finish(run: Run, patch: Partial<State>) {
    if (!current(run)) return
    locked.current = false
    update(run, { busy: false, ...patch })
    const original = patch.artifacts
    if (original?.some(item => item.url && !item.b64_json)) {
      void cacheArtifactImages(original, run.controller.signal).then(artifacts => {
        if (current(run) && stateRef.current.artifacts === original && artifacts.some((item, index) => item !== original[index])) update(run, { artifacts })
      })
    }
  }
  function updateEvent(run: Run, event: RequestEvent) {
    if (!current(run)) return
    const safe = { ...event, ...(event.error ? { error: redactExchangeError(event.error, run.settings.key) } : {}) }
    const events = stateRef.current.events
    const next = events.some(item => item.id === event.id) ? events.map(item => item.id === event.id ? safe : item) : [...events, safe]
    update(run, boundRequestEvents(next, stateRef.current.droppedEvents))
  }
  function fail(run: Run, error: unknown) {
    finish(run, { error: message(error), status: run.jobID ? '等待继续' : '请求未完成' })
  }

  async function send(run: Run, prepared: PreparedRequest, phase: RequestPhase) {
    const s = run.settings
    const hasBody = prepared.init.method === 'POST'
    const { response, text: responseText, decoded, event } = await executeRecordedRequest(prepared, {
      phase, key: s.key, signal: run.controller.signal, onEvent: event => {
        updateEvent(run, event)
        const id = event.response?.headers['x-media2api-job-id']
        if (id && /^job_[0-9A-HJKMNP-TV-Z]{26}$/.test(id)) { run.jobID = id; update(run, { jobID: id }) }
      },
    })
    if (!current(run)) throw new Error('请求已停止。')
    try {
      let value: Record<string, unknown> = {}
      if (!responseText.trim()) {
        const detail = 'API 地址返回空响应（HTTP ' + response.status + '）。'
        if (hasBody && response.ok) throw new UnknownOutcomeError(detail + ' 本次提交状态无法确认。')
        throw new Error(detail)
      }
      try { value = responseObject(decoded) } catch {
        const detail = 'API 地址返回了非 JSON 内容（HTTP ' + response.status + '）。'
        if (!response.ok || !hasBody) throw new Error(detail)
        throw new UnknownOutcomeError(detail + ' 本次提交状态无法确认。')
      }
      const task = readNativeTask(s.protocol, value)
      if (/^job_[0-9A-HJKMNP-TV-Z]{26}$/.test(task.jobID)) { run.jobID = task.jobID; update(run, { jobID: task.jobID }) }
      const nextPoll = nativePoll(s.protocol, s.model, run.jobID, value, s.endpoint, s.delivery === 'base64')
      if (nextPoll) run.poll = nextPoll
      const pending = response.status === 202 || (!!run.poll && !hasArtifactResult(value, s.protocol) && !isTerminalResponse(value, s.protocol))
      if (!response.ok) {
        if (run.jobID && [503, 504].includes(response.status) && ['OPENAI', 'GEMINI'].includes(s.protocol)) return { pending: true, value, delay: retryDelay(response.headers.get('Retry-After')) }
        const error = record(value.error) ?? value
        const code = typeof error.code === 'string' ? error.code : ''
        const errorText = typeof error.message === 'string' ? error.message : ''
        if (code === 'public_model_unavailable' || errorText === 'Public Model is unavailable or this Client Key is not authorized to use it') throw new Error('接口返回 HTTP ' + response.status + '：模型不可用（可能不存在或未启用），或该接入 Key 未授权使用此模型。请检查模型状态和 Key 的模型授权。')
        throw new Error('接口返回 HTTP ' + response.status + '：' + (errorText || '请求失败。'))
      }
      return { pending, value, delay: retryDelay(response.headers.get('Retry-After')) }
    } catch (cause) {
      updateEvent(run, { ...event, state: 'failed', error: message(cause) })
      throw cause
    }
  }
  function request(run: Run, phase: RequestPhase, path: string, body?: unknown, extraHeaders: Record<string, string> = {}) {
    return send(run, prepareRequest(run.settings, path, body, extraHeaders), phase)
  }
  function schedule(run: Run, delay: number) {
    if (!current(run)) return
    if (Date.now() >= run.deadline) { finish(run, { status: '等待继续', error: '已停止自动查询；任务可能仍在执行，可刷新状态继续。' }); return }
    timer.current = setTimeout(() => {
      if (Date.now() >= run.deadline) { finish(run, { status: '等待继续', error: '已停止自动查询；任务可能仍在执行，可刷新状态继续。' }); return }
      void poll(run).catch(error => fail(run, error))
    }, Math.min(delay, run.deadline - Date.now()))
  }
  async function accept(run: Run, result: { pending: boolean; value: Record<string, unknown>; delay: number }) {
    if (!current(run)) return
    const { value } = result; const protocol = run.settings.protocol
    if (typeof value.id === 'string' && /^job_[0-9A-HJKMNP-TV-Z]{26}$/.test(value.id)) run.jobID = value.id
    update(run, { jobID: run.jobID, ...(typeof value.model === 'string' ? { model: value.model } : {}) })
    if (protocol === 'UNIFIED_ASYNC') {
      if (!run.jobID || typeof value.status !== 'string' || !Object.hasOwn(labels, value.status)) throw new Error('任务 ID 或状态不完整。')
      const status = value.status
      update(run, { status: labels[status], canCancel: !terminal.has(status) && status !== 'CANCEL_REQUESTED' && value.cancel_requested !== true })
      if (status === 'SUCCEEDED') {
        const artifacts = await request(run, 'result', `/v1/jobs/${encodeURIComponent(run.jobID)}/artifacts?projection=${run.settings.delivery}`)
        finish(run, { artifacts: readArtifacts(artifacts.value, protocol), canCancel: false }); return
      }
      if (terminal.has(status)) {
        const error = value.error && typeof value.error === 'object' ? value.error as Record<string, unknown> : {}
        finish(run, { canCancel: false, error: typeof error.message === 'string' ? error.message : status === 'CANCELED' ? '用户取消了本次任务。' : '任务执行失败。' }); return
      }
    } else if (isCustomProtocol(protocol)) {
      const status = typeof value.status === 'string' ? value.status.toLowerCase() : ''
      if (status === 'canceled' || status === 'cancelled') { finish(run, { status: '失败', error: '用户取消了本次任务。', canCancel: false }); return }
      if (status === 'failed') {
        const error = value.error && typeof value.error === 'object' ? value.error as Record<string, unknown> : {}
        finish(run, { status: '失败', canCancel: false, error: typeof error.message === 'string' ? error.message : '自定义协议任务执行失败。' }); return
      }
      if (!result.pending && (status === 'succeeded' || status === 'completed' || Array.isArray(value.data) || Array.isArray(value.artifacts) || Array.isArray(value.outputs))) {
        finish(run, { status: '已完成', artifacts: readArtifacts(value, protocol), canCancel: false }); return
      }
      if (!run.jobID) throw new Error('自定义协议响应未包含任务 ID。')
      update(run, { status: status === 'accepted' ? '已受理' : '等待上游', canCancel: true })
    } else {
      const task = readNativeTask(protocol, value)
      const { status } = task
      if (['canceled', 'cancelled'].includes(status)) { finish(run, { status: '失败', error: '用户取消了本次任务。', canCancel: false }); return }
      if (['failed', 'fail', 'error', 'timeout'].includes(status)) {
        const detail = task.error || '上游任务执行失败。'
        finish(run, { status: '失败', canCancel: false, error: detail }); return
      }
      if (!result.pending) { finish(run, { status: '已完成', artifacts: readArtifacts(value, protocol), canCancel: false }); return }
      if (!run.jobID) throw new Error('异步响应未包含任务 ID。')
      update(run, { status: '等待上游', canCancel: protocol === 'MEDIA2API' })
    }
    if (!run.poll && !canQueryJob(stateRef.current)) {
      finish(run, { status: '等待继续', canCancel: false, error: '任务已受理，但当前协议没有任务查询接口。再次提交会创建新任务，请先确认上游任务状态。' })
      return
    }
    schedule(run, result.delay)
  }
  async function poll(run: Run) {
    if (!current(run)) return
    if (run.settings.protocol === 'UNIFIED_ASYNC') return accept(run, await request(run, 'poll', `/v1/jobs/${encodeURIComponent(run.jobID)}`))
    if (run.settings.protocol === 'MEDIA2API') return accept(run, await request(run, 'poll', `/v1/images/jobs/${encodeURIComponent(run.jobID)}`))
    if (isCustomProtocol(run.settings.protocol)) return accept(run, await request(run, 'poll', `/v1/custom/${encodeURIComponent(customRevision(run.settings))}/jobs/${encodeURIComponent(run.jobID)}`))
    if (run.poll) return accept(run, await request(run, 'poll', run.poll.path, run.poll.body, run.poll.headers))
    throw new Error('当前协议没有任务查询接口；再次提交会创建新任务，已停止自动重发。')
  }
  async function submit(settings: RunSettings) {
    if (locked.current || restoring) return
    const submission = prepareSubmission(settings)
    stop(); locked.current = true
    const run: Run = { settings: { ...settings }, controller: new AbortController(), jobID: '', deadline: Date.now() + 5 * 60_000, writer: history.createWriter() }
    active.current = run
    display({ ...empty, busy: true, status: '正在提交到 Media2API', model: settings.model, protocol: settings.protocol, protocolLabel: settings.protocolLabel, events: [] })
    persist(stateRef.current, run.writer)
    try { await accept(run, await send(run, submission, 'submit')) } catch (error) { fail(run, error) }
  }
  async function resume(cancel = false) {
    const run = active.current
    if (!run || (locked.current && !cancel) || !run.jobID) return
    if (timer.current) clearTimeout(timer.current)
    // Cancel must not overlap a pending poll; abort it before replacing scope.
    update(run, { events: interruptRequestEvents(stateRef.current.events,
      cancel ? '已停止本次状态查询，正在发送取消请求。' : '已停止本次状态查询，正在继续查询。',
      cancel ? 'canceled' : 'interrupted') })
    run.controller.abort()
    const next: Run = { ...run, controller: new AbortController(), deadline: Date.now() + 5 * 60_000 }
    active.current = next; locked.current = true
    update(next, { busy: true, error: '', status: cancel ? '正在取消' : '查询中', ...(cancel ? { canCancel: false } : {}) })
    try {
      if (cancel && ['UNIFIED_ASYNC', 'MEDIA2API'].includes(next.settings.protocol)) await accept(next, await request(next, 'cancel', `${next.settings.protocol === 'UNIFIED_ASYNC' ? '/v1/jobs' : '/v1/images/jobs'}/${encodeURIComponent(next.jobID)}/cancel`, {}))
      else if (cancel && isCustomProtocol(next.settings.protocol)) await accept(next, await request(next, 'cancel', `/v1/custom/${encodeURIComponent(customRevision(next.settings))}/jobs/${encodeURIComponent(next.jobID)}/cancel`, {}))
      else await poll(next)
    } catch (error) { fail(next, error) }
  }
  function clearHistory() {
    stop(); const generation = ++epoch.current; const version = ++saveVersion.current
    display(empty); setRestoring(false); setStorageStatus('saving')
    clearRequestPreview(storageKey)
    void history.clear().then(cleared => { if (generation === epoch.current && version === saveVersion.current) setStorageStatus(cleared ? 'idle' : 'error') })
  }
  async function refresh(credentials?: Pick<RunSettings, 'endpoint' | 'key' | 'clientKeyID'>) {
    if (active.current) return resume()
    const saved = stateRef.current
    if (!credentials?.key || !saved.jobID || !canQueryJob(saved) || restoring) return
    stop(); locked.current = true
    // Restored tasks may only query known jobs, never replay a generation POST.
    const settings: RunSettings = { ...credentials, protocol: saved.protocol!, protocolLabel: saved.protocolLabel, model: saved.model, prompt: '', negativePrompt: '', count: 1, delivery: 'url', channelID: '', ...(saved.protocol?.startsWith('CUSTOM_CLIENT:') ? { protocolContext: { customTemplateRevision: savedCustomRevision(saved) } } : {}) }
    const run: Run = { settings, controller: new AbortController(), jobID: saved.jobID, deadline: Date.now() + 5 * 60_000, writer: history.createWriter() }
    active.current = run
    update(run, { busy: true, error: '', status: '查询中' })
    try { await poll(run) } catch (error) { fail(run, error) }
  }
  async function lookup(settings: RunSettings, jobID: string) {
    if (locked.current || restoring) return
    if (!/^job_[0-9A-HJKMNP-TV-Z]{26}$/.test(jobID)) throw new Error('请输入完整任务 ID。')
    if (!['UNIFIED_ASYNC', 'MEDIA2API'].includes(settings.protocol) && !isCustomProtocol(settings.protocol)) throw new Error('当前调用格式不能通过任务 ID 查询，请从原请求继续。')
    stop(); locked.current = true
    const run: Run = { settings: { ...settings }, controller: new AbortController(), jobID, deadline: Date.now() + 5 * 60_000, writer: history.createWriter() }
    active.current = run
    display({ ...empty, busy: true, status: '查询中', jobID, model: settings.model, protocol: settings.protocol, protocolLabel: settings.protocolLabel })
    persist(stateRef.current, run.writer)
    try { await poll(run) } catch (error) { fail(run, error) }
  }
  const requestSnapshot = state.events.find(event => event.phase === 'submit')?.request ?? state.events.find(event => event.request)?.request ?? null
  const responseSnapshot = state.events.at(-1)?.response ?? null
  const canRefresh = !!state.jobID && (canQueryJob(state) || !!active.current?.poll)
  return { ...state, request: requestSnapshot, response: responseSnapshot, restoring, storageStatus, hasRecord: !!(state.protocol || state.events.length || state.artifacts.length), canRefresh, submit, lookup, refresh, cancel: () => resume(true), reset: clearHistory, clearHistory }
}
