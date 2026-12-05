import { useCallback, useEffect, useRef, useState } from 'react'
import { CheckCircle2, CircleAlert, Download, RefreshCw, Sparkles } from 'lucide-react'
import type { components } from '@/shared/api/generated'
import { OperatorError, type OperatorClient } from '@/shared/api/transport'
import { Button, ConfirmDialog, ErrorState, LoadingState, Modal } from '@/shared/ui'
import { compareReleaseVersions, parseReleaseNotes, splitInlineCode } from './release'
import './control.css'

type UpdateStatus = components['schemas']['SystemUpdateStatus']
type UpdateTask = components['schemas']['SystemUpdateTask']

const taskLabels: Record<UpdateTask['phase'], string> = {
  IDLE: '等待更新', CHECKING: '正在检查目标版本…', DOWNLOADING: '正在下载更新…',
  VERIFYING: '正在校验更新文件…', PREFLIGHT: '正在检查数据库兼容性…',
  RESTARTING: '正在重启服务…', SUCCEEDED: '更新成功', FAILED: '更新失败',
}

function taskActive(task: UpdateTask | null) {
  return !!task && ['CHECKING', 'DOWNLOADING', 'VERIFYING', 'PREFLIGHT', 'RESTARTING'].includes(task.phase)
}

function taskErrorMessage(code: string) {
  const messages: Record<string, string> = {
    SUPERVISION_REQUIRED: '当前部署尚未启用在线更新。请先通过安装脚本或 Docker Compose 更新部署，再使用一键更新。',
    UNSUPPORTED_PLATFORM: '当前运行平台暂不支持在线更新，请按部署文档手动升级。',
    UPDATE_DIRECTORY_UNAVAILABLE: '更新目录不可写，请检查部署的数据卷和目录权限后重试。',
    RELEASE_UNAVAILABLE: '无法读取发布信息，请检查服务器网络后重试。',
    NO_UPDATE: '当前没有可安装的新版本，请重新检查更新。',
    TARGET_CHANGED: '最新版本已变化，请重新检查更新后确认目标版本。',
    ASSET_UNAVAILABLE: '这个版本尚未提供适合当前平台的更新文件，请按部署文档手动升级。',
    DOWNLOAD_FAILED: '下载更新失败，请检查服务器网络后重试。',
    CHECKSUM_MISMATCH: '更新文件校验失败，已停止安装，请重试。',
    VERSION_MISMATCH: '更新文件的版本与目标版本不一致，已停止安装。',
    SCHEMA_INCOMPATIBLE: '新版本与现有数据库结构不兼容，已停止更新，当前服务继续运行。请备份数据后按部署文档处理。',
    PREFLIGHT_FAILED: '升级前检查未通过，已停止更新，当前服务继续运行。请检查服务器日志。',
    RESTART_FAILED: '新版本未能正常启动。请核对当前版本和服务器日志后重试。',
    INTERRUPTED: '上次更新被中断，请检查当前版本后重试。',
    STATE_UNAVAILABLE: '无法读取或保存更新状态，请检查服务器的数据卷和目录权限。',
  }
  return messages[code] ?? '在线更新暂不可用，请检查服务器日志。'
}

function dateLabel(value: string) {
  const date = new Date(value)
  return Number.isFinite(date.valueOf()) ? date.toLocaleDateString('zh-CN', { year: 'numeric', month: '2-digit', day: '2-digit' }) : ''
}

function relativeDateLabel(value: string) {
  const timestamp = new Date(value).valueOf()
  if (!Number.isFinite(timestamp)) return ''
  const seconds = Math.max(0, Math.floor((Date.now() - timestamp) / 1000))
  if (seconds < 60) return '刚刚'
  const units: Array<[number, Intl.RelativeTimeFormatUnit]> = [
    [60 * 60 * 24 * 365, 'year'], [60 * 60 * 24 * 30, 'month'], [60 * 60 * 24, 'day'],
    [60 * 60, 'hour'], [60, 'minute'],
  ]
  const formatter = new Intl.RelativeTimeFormat('zh-CN', { numeric: 'always' })
  const [duration, unit] = units.find(([size]) => seconds >= size) ?? [60, 'minute']
  return formatter.format(-Math.floor(seconds / duration), unit)
}

function statusLabel(status: UpdateStatus['status'], currentAheadOfRelease = false) {
  switch (status) {
    case 'CURRENT': return currentAheadOfRelease ? '当前版本高于最新发布' : '已是最新版本'
    case 'UPDATE_AVAILABLE': return '发现新版本'
    case 'DEVELOPMENT': return '开发版本'
    case 'CHECK_FAILED': return '检查失败'
  }
}

function currentVersionLabel(value: string) {
  return value.trim().toLowerCase() === 'dev' ? '开发版' : value || '—'
}

function latestVersionLabel(value: string) {
  return value && value.trim().toLowerCase() !== 'dev' ? value : '—'
}

function sameVersion(left: string, right: string) {
  const normalize = (value: string) => value.trim().replace(/^v/i, '').toLowerCase()
  return !!left && !!right && normalize(left) === normalize(right)
}

type UpdatePanelProps = {
  status: UpdateStatus | null
  loading: boolean
  refreshing: boolean
  error: string | null
  onRefresh: () => void
  install: ReturnType<typeof useSystemUpdateTask>
}

function UpdatePanel({ status, loading, refreshing, error, onRefresh, install }: UpdatePanelProps) {
  const [confirmVersion, setConfirmVersion] = useState<string | null>(null)
  const currentVersion = install.task?.current_version || status?.current_version || ''
  const latestVersion = status?.latest_version || ''
  const installedLatest = sameVersion(currentVersion, latestVersion)
  const currentAheadOfRelease = status?.status === 'CURRENT' && !!latestVersion && !installedLatest
  const releaseEntries = status ? parseReleaseNotes(status.release_notes) : []
  const pendingReleaseVersion = status && latestVersion
    ? releaseEntries.find(entry => {
        const cmp = compareReleaseVersions(entry.version, latestVersion)
        return cmp !== null && cmp > 0 && !sameVersion(entry.version, currentVersion)
      })?.version ?? null
    : null
  const statusTone = status?.status === 'CURRENT' ? 'is-current' : status?.status === 'UPDATE_AVAILABLE' ? 'is-update' : status?.status === 'CHECK_FAILED' ? 'is-failed' : 'is-development'

  const activeTask = taskActive(install.task)
  const hasInstallBanner = !!(install.task && (activeTask || install.task.phase === 'FAILED')) || install.checkingOutcome || install.reconnecting || !!install.error
  const installBanner = hasInstallBanner ? <div className="m2-update-install">
    {install.task && (activeTask || install.task.phase === 'FAILED') && <div className={`m2-update-progress is-${install.task.phase.toLowerCase()}`} role="status" aria-live="polite">
      <strong>{taskLabels[install.task.phase]}{install.task.target_version && <span> / {install.task.target_version}</span>}</strong>
      {activeTask && <p>{install.reconnecting ? '服务连接暂时中断，正在自动重连…' : '更新由服务器继续执行，可以关闭弹窗或刷新页面查看进度。'}</p>}
      {install.task.phase === 'FAILED' && <p>{taskErrorMessage(install.task.error_code)}</p>}
    </div>}
    {install.checkingOutcome && <p className="m2-update-status-note" role="status">更新请求的结果暂未确认，正在读取服务器状态，请勿重复提交。</p>}
    {install.reconnecting && !activeTask && <p className="m2-update-status-note" role="status">暂时无法连接更新服务，正在自动重试…</p>}
    {install.error && <ErrorState compact message={install.error} onRetry={install.refresh} />}
  </div> : null

  return <div className="m2-update-panel">
    <div className="m2-update-fixed">
      {loading ? <LoadingState label="正在检查更新…" /> : error && !status ? <>
        {installBanner}
        <ErrorState message={error} onRetry={onRefresh} />
      </> : status ? <>
        <div className={`m2-update-version-card${status.update_available ? ' is-update' : ''}${currentAheadOfRelease ? ' is-ahead' : ''}${activeTask ? ' is-installing' : ''}`}>
          <div className="m2-update-version-primary">
            <div className="m2-update-version-value">
              <span>当前版本</span>
              <strong>{currentVersionLabel(currentVersion)}</strong>
              {status.current_published_at && <small>发布于 {relativeDateLabel(status.current_published_at)} · {dateLabel(status.current_published_at)}</small>}
            </div>
            <span className="m2-update-version-divider" aria-hidden="true" />
            <div className="m2-update-version-value is-target">
              <span>最新版本</span>
              <strong>{latestVersionLabel(latestVersion)}</strong>
              {status.published_at && <small>发布于 {dateLabel(status.published_at)}</small>}
            </div>
          </div>
          <div className={`m2-update-summary ${statusTone}`}>
            <div className="m2-update-summary-icon">{status.status === 'UPDATE_AVAILABLE' ? <Sparkles size={17} /> : status.status === 'CHECK_FAILED' ? <CircleAlert size={17} /> : <CheckCircle2 size={17} />}</div>
            <div className="m2-update-summary-copy">
              <strong className="m2-update-summary-title">{statusLabel(status.status, currentAheadOfRelease)}</strong>
              {currentAheadOfRelease && <small>当前版本高于已发布版本，无需回退。</small>}
              {!currentAheadOfRelease && !status.update_available && pendingReleaseVersion && <small>仓库日志已有 {pendingReleaseVersion}，但 GitHub Release 尚未发布（可能正在构建打包或流水线未通过）。</small>}
              {status.update_available && install.task && !install.task.supported && <small>{taskErrorMessage(install.task.error_code)}</small>}
              {status.update_available && install.task?.supported && !install.busy && <small>下载并校验新版本，通过兼容性检查后自动重启。</small>}
            </div>
            <div className="m2-update-summary-actions">
              <Button type="button" variant="quiet" size="sm" onClick={onRefresh} disabled={refreshing || activeTask}><RefreshCw size={14} className={refreshing ? 'm2-spin' : undefined} />{refreshing ? '检查中…' : '检查更新'}</Button>
              {status.update_available && <Button type="button" variant="primary" size="sm" disabled={installedLatest || !install.task?.supported || install.busy || !!install.error || install.reconnecting} onClick={() => setConfirmVersion(status.latest_version || null)}>
                {install.busy ? <RefreshCw size={14} className="m2-spin" /> : <Download size={14} />}{install.busy ? '更新中…' : '一键更新'}
              </Button>}
            </div>
          </div>
          {installBanner}
          {!activeTask && <p className="m2-update-stage-note"><CircleAlert size={13} aria-hidden="true" /><span>测试阶段提示：版本升级可能包含不兼容的数据模型变更，更新前请备份重要数据。</span></p>}
        </div>
        {error && <ErrorState compact message={error} onRetry={onRefresh} />}
      </> : installBanner}
    </div>
    {status && <div className="m2-update-notes" aria-label="版本更新日志" tabIndex={0}>
        {releaseEntries.map(entry => {
          const isLatest = sameVersion(entry.version, status.latest_version)
          const isCurrent = sameVersion(entry.version, currentVersion)
          const cmpLatest = status.latest_version ? compareReleaseVersions(entry.version, status.latest_version) : null
          const isUnreleased = !isLatest && !isCurrent && cmpLatest !== null && cmpLatest > 0
          return <section className="m2-update-release" key={`${entry.version}-${entry.date}`}>
            <div className="m2-update-release-heading"><strong>{entry.version === '未发布' ? '未发布' : entry.version}</strong>{entry.date && <span>{entry.date}</span>}{isUnreleased && <em className="is-pending">待发布 Release</em>}{isLatest && <em>最新发布</em>}{isCurrent && <em className="is-current">当前</em>}</div>
            <ul>{entry.items.map((item, index) => <li key={`${entry.version}-${index}`}><span className="m2-update-item-type">{item.type}</span><span>{splitInlineCode(item.content).map((segment, segmentIndex) => segment.kind === 'code' ? <code key={segmentIndex}>{segment.content}</code> : <span key={segmentIndex}>{segment.content}</span>)}</span></li>)}</ul>
          </section>
        })}
        {!status.release_notes && <p className="m2-update-notes-empty">暂无更新日志。</p>}
      </div>}
    <ConfirmDialog open={confirmVersion !== null} title={`更新到 ${confirmVersion ?? ''}？`} description="请先备份重要数据。更新将下载并校验文件、检查数据库兼容性，然后重启服务；重启期间会短暂中断请求。" confirmLabel="已备份，开始更新" onClose={() => setConfirmVersion(null)} onConfirm={() => { const target = confirmVersion; setConfirmVersion(null); if (target) void install.start(target) }} />
  </div>
}

function useSystemUpdateStatus(api: OperatorClient) {
  const [status, setStatus] = useState<UpdateStatus | null>(null)
  const [loading, setLoading] = useState(true)
  const [refreshing, setRefreshing] = useState(false)
  const [error, setError] = useState<string | null>(null)

  const load = useCallback(async (force: boolean, signal?: AbortSignal) => {
    if (force) setRefreshing(true)
    else setLoading(true)
    setError(null)
    try {
      const query = force ? '?force=true' : ''
      const value = await api.get<UpdateStatus>(`/operator/v1/system/update-status${query}`, signal)
      setStatus(value)
    } catch (value) {
      if (value instanceof DOMException && value.name === 'AbortError') return
      setError(value instanceof OperatorError ? value.message : '读取系统更新状态失败。')
    } finally {
      if (force) setRefreshing(false)
      else setLoading(false)
    }
  }, [api])

  useEffect(() => {
    const controller = new AbortController()
    void load(false, controller.signal)
    return () => controller.abort()
  }, [load])

  return { status, loading, refreshing, error, refresh: () => void load(true) }
}

function useSystemUpdateTask(api: OperatorClient, open: boolean, onFinished: () => void) {
  const [task, setTask] = useState<UpdateTask | null>(null)
  const [submitting, setSubmitting] = useState(false)
  const [checkingOutcome, setCheckingOutcome] = useState(false)
  const [reconnecting, setReconnecting] = useState(false)
  const [submitError, setSubmitError] = useState<string | null>(null)
  const [error, setError] = useState<string | null>(null)
  const taskRef = useRef<UpdateTask | null>(null)
  const reloadTimer = useRef<number | null>(null)
  const mutationEpoch = useRef(0)
  const readSequence = useRef(0)
  const submittingRef = useRef(false)
  const finishRef = useRef(onFinished)
  finishRef.current = onFinished
  const busy = submitting || checkingOutcome || taskActive(task)
  const polling = open || busy

  useEffect(() => () => {
    if (reloadTimer.current !== null) window.clearTimeout(reloadTimer.current)
  }, [])

  const accept = useCallback((value: UpdateTask) => {
    if (typeof value.supported !== 'boolean' || !(value.phase in taskLabels)) throw new Error('invalid update state')
    const previous = taskRef.current
    taskRef.current = value
    setTask(value)
    setReconnecting(false)
    setError(null)
    setCheckingOutcome(false)
    if (taskActive(previous) && !taskActive(value)) finishRef.current()
    if (taskActive(previous) && value.phase === 'SUCCEEDED') {
      if (reloadTimer.current !== null) window.clearTimeout(reloadTimer.current)
      reloadTimer.current = window.setTimeout(() => {
        reloadTimer.current = null
        window.location.reload()
      }, 900)
    }
  }, [])

  const load = useCallback(async (signal?: AbortSignal) => {
    const epoch = mutationEpoch.current
    const sequence = ++readSequence.current
    try {
      const value = await api.get<UpdateTask>('/operator/v1/system/update', signal)
      if (signal?.aborted || submittingRef.current || epoch !== mutationEpoch.current || sequence !== readSequence.current) return
      accept(value)
    } catch (value) {
      if (signal?.aborted || value instanceof DOMException && value.name === 'AbortError') return
      if (epoch !== mutationEpoch.current || submittingRef.current || sequence !== readSequence.current) return
      // A restart can temporarily break HTTP while the server retains the task.
      setReconnecting(true)
      if (!taskActive(taskRef.current)) setError(value instanceof OperatorError ? value.message : '读取更新状态失败。')
    }
  }, [api, accept])

  useEffect(() => {
    const controller = new AbortController()
    let timer: ReturnType<typeof setTimeout> | undefined
    const poll = async () => {
      await load(controller.signal)
      if (!controller.signal.aborted && polling) timer = setTimeout(() => void poll(), 2000)
    }
    void poll()
    return () => { controller.abort(); clearTimeout(timer) }
  }, [load, polling])

  const start = useCallback(async (targetVersion: string) => {
    if (submittingRef.current || checkingOutcome || taskActive(taskRef.current) || !taskRef.current?.supported) return
    submittingRef.current = true
    mutationEpoch.current += 1
    setSubmitting(true)
    setError(null)
    setSubmitError(null)
    try {
      const value = await api.post<UpdateTask>('/operator/v1/system/update', { target_version: targetVersion })
      accept(value)
    } catch (value) {
      if (value instanceof OperatorError && value.outcomeUnknown) {
        setCheckingOutcome(true)
        setReconnecting(true)
      } else {
        setSubmitError(value instanceof OperatorError ? value.message : '启动更新失败，请刷新状态后重试。')
      }
    } finally {
      submittingRef.current = false
      mutationEpoch.current += 1
      setSubmitting(false)
      // The server is authoritative, including when the POST response was lost.
      void load()
    }
  }, [api, accept, checkingOutcome, load])

  return { task, busy, checkingOutcome, reconnecting, error: submitError || error, start, refresh: () => { setSubmitError(null); void load() } }
}

export const OPEN_SYSTEM_UPDATE_EVENT = 'media2api:open-system-update'

export function requestOpenSystemUpdate() {
  window.dispatchEvent(new CustomEvent(OPEN_SYSTEM_UPDATE_EVENT))
}

export function SystemUpdateControl({ api }: { api: OperatorClient }) {
  const [open, setOpen] = useState(false)
  const update = useSystemUpdateStatus(api)
  const install = useSystemUpdateTask(api, open, update.refresh)
  const refreshUpdate = update.refresh
  useEffect(() => {
    const handleOpen = () => {
      setOpen(true)
      refreshUpdate()
    }
    window.addEventListener(OPEN_SYSTEM_UPDATE_EVENT, handleOpen)
    return () => window.removeEventListener(OPEN_SYSTEM_UPDATE_EVENT, handleOpen)
  }, [refreshUpdate])
  const label = install.busy ? '更新中' : update.status?.status === 'UPDATE_AVAILABLE' ? '发现更新' : '版本'
  return <>
    <Button type="button" variant="quiet" size="sm" className={`m2-update-trigger${update.status?.status === 'UPDATE_AVAILABLE' ? ' is-update' : ''}`} onClick={() => setOpen(true)} aria-label="查看版本与更新">
      <RefreshCw size={14} className={update.loading || install.busy ? 'm2-spin' : undefined} />{label}
    </Button>
    <Modal open={open} title="版本与更新" width="620px" className="m2-update-modal" onClose={() => setOpen(false)}>
      <UpdatePanel {...update} onRefresh={update.refresh} install={install} />
    </Modal>
  </>
}

