import { useCallback, useEffect, useState } from 'react'
import { CheckCircle2, CircleAlert, ExternalLink, RefreshCw, Sparkles } from 'lucide-react'
import type { components } from '@/shared/api/generated'
import { OperatorError, type OperatorClient } from '@/shared/api/transport'
import { Button, ErrorState, LoadingState, Modal } from '@/shared/ui'
import { parseReleaseNotes, splitInlineCode } from './release'
import './control.css'

type UpdateStatus = components['schemas']['SystemUpdateStatus']

function dateLabel(value: string) {
  const date = new Date(value)
  return Number.isFinite(date.valueOf()) ? date.toLocaleDateString('zh-CN', { year: 'numeric', month: '2-digit', day: '2-digit' }) : ''
}

function statusLabel(status: UpdateStatus['status']) {
  switch (status) {
    case 'CURRENT': return '已是最新版本'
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

type UpdatePanelProps = {
  status: UpdateStatus | null
  loading: boolean
  refreshing: boolean
  error: string | null
  onRefresh: () => void
}

function UpdatePanel({ status, loading, refreshing, error, onRefresh }: UpdatePanelProps) {
  const statusTone = status?.status === 'CURRENT' ? 'is-current' : status?.status === 'UPDATE_AVAILABLE' ? 'is-update' : status?.status === 'CHECK_FAILED' ? 'is-failed' : 'is-development'

  return <>
    <p className="m2-update-stage-note">本项目仍处于测试阶段，数据库结构和数据模型可能发生破坏性或不兼容变更，历史记录也可能无法兼容。升级前请备份重要数据；测试数据不保证保留。</p>
    {loading ? <LoadingState label="正在检查更新…" /> : error && !status ? <ErrorState message={error} onRetry={onRefresh} /> : status ? <>
      <div className={`m2-update-summary ${statusTone}`}>
        <div className="m2-update-summary-icon">{status.status === 'UPDATE_AVAILABLE' ? <Sparkles size={18} /> : status.status === 'CHECK_FAILED' ? <CircleAlert size={18} /> : <CheckCircle2 size={18} />}</div>
        <strong className="m2-update-summary-title">{statusLabel(status.status)}</strong>
        <Button type="button" variant="quiet" size="sm" onClick={onRefresh} disabled={refreshing}><RefreshCw size={14} className={refreshing ? 'm2-spin' : undefined} />{refreshing ? '检查中…' : '检查更新'}</Button>
      </div>
      {error && <ErrorState compact message={error} onRetry={onRefresh} />}
      <div className="m2-update-versions">
        <div className="m2-update-version-card is-current">
          <span>当前版本</span>
          <strong>{currentVersionLabel(status.current_version)}</strong>
        </div>
        <div className="m2-update-version-card">
          <span>最新版本</span>
          <strong>{latestVersionLabel(status.latest_version)}</strong>
          {status.published_at && <small>发布于 {dateLabel(status.published_at)}</small>}
        </div>
      </div>
      <div className="m2-update-notes">
        {parseReleaseNotes(status.release_notes).map(entry => <section className="m2-update-release" key={`${entry.version}-${entry.date}`}>
          <div className="m2-update-release-heading"><strong>{entry.version === '未发布' ? '未发布' : entry.version}</strong>{entry.date && <span>{entry.date}</span>}{entry.version === status.latest_version && <em>最新</em>}{entry.version === status.current_version && <em className="is-current">当前</em>}</div>
          <ul>{entry.items.map((item, index) => <li key={`${entry.version}-${index}`}><span className="m2-update-item-type">{item.type}</span><span>{splitInlineCode(item.content).map((segment, segmentIndex) => segment.kind === 'code' ? <code key={segmentIndex}>{segment.content}</code> : <span key={segmentIndex}>{segment.content}</span>)}</span></li>)}</ul>
        </section>)}
        {!status.release_notes && <p className="m2-update-notes-empty">暂无更新日志。</p>}
      </div>
      {status.release_url && <div className="m2-update-actions"><a href={status.release_url} target="_blank" rel="noreferrer noopener">查看 GitHub Releases <ExternalLink size={13} /></a></div>}
    </> : null}
  </>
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

export function SystemUpdateControl({ api }: { api: OperatorClient }) {
  const [open, setOpen] = useState(false)
  const update = useSystemUpdateStatus(api)
  const label = update.status?.status === 'UPDATE_AVAILABLE' ? '发现更新' : '版本'
  return <>
    <Button type="button" variant="quiet" size="sm" className={`m2-update-trigger${update.status?.status === 'UPDATE_AVAILABLE' ? ' is-update' : ''}`} onClick={() => setOpen(true)} aria-label="查看版本与更新">
      <RefreshCw size={14} className={update.loading ? 'm2-spin' : undefined} />{label}
    </Button>
    <Modal open={open} title="版本与更新" width="620px" onClose={() => setOpen(false)}>
      <UpdatePanel {...update} onRefresh={update.refresh} />
    </Modal>
  </>
}

