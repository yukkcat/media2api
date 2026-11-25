import { ArrowRight, CircleAlert, Info, LoaderCircle, ChevronLeft, ChevronRight, PlugZap } from 'lucide-react'
import { type ReactNode } from 'react'
import { Button, Card } from './primitives'
import { useOperatorSession } from '@/app/session'

export function EmptyState({ title, description, action, icon }: { title: string; description?: string; action?: ReactNode; icon?: ReactNode }) {
  return <div className="m2-empty">{icon && <div className="m2-empty-icon">{icon}</div>}<h3>{title}</h3>{description && <p>{description}</p>}{action && <div className="m2-empty-action">{action}</div>}</div>
}

export function LoadingState({ label = '正在读取…' }: { label?: string }) {
  return <div className="m2-loading" role="status"><LoaderCircle size={17} className="m2-spin" />{label}</div>
}

export function ErrorState({ message, onRetry, compact = false }: { message: string; onRetry?: () => void; compact?: boolean }) {
  return <div className={`m2-error ${compact ? 'is-compact' : ''}`} role="alert"><CircleAlert size={17} /><span>{message}</span>{onRetry && <Button type="button" size="sm" variant="ghost" onClick={onRetry}>重新读取</Button>}</div>
}

export function InfoNotice({ children }: { children: ReactNode }) {
  return <div className="m2-info" role="status"><Info size={16} />{children}</div>
}

export function ConnectionNotice({ onConnect }: { onConnect: () => void }) {
  const session = useOperatorSession()
  return <Card className="m2-connection-card"><PlugZap size={22} /><h2>{session.connected ? '暂无可管理的配置范围' : '连接管理服务'}</h2><p>{session.connected ? '管理服务尚未返回可用的配置范围。' : '使用管理令牌连接，查看并配置你的图片服务。'}</p>{!session.connected && <Button variant="primary" onClick={onConnect}>连接管理服务 <ArrowRight size={15} /></Button>}{session.connectionError && <ErrorState message={session.connectionError} compact />}</Card>
}

export function Pagination({ hasMore, loading, onLoadMore }: { hasMore?: boolean; loading?: boolean; onLoadMore: () => void }) {
  if (!hasMore) return null
  return <div className="m2-load-more"><Button type="button" variant="quiet" size="sm" onClick={onLoadMore} disabled={loading}>{loading ? <><LoaderCircle size={14} className="m2-spin" />读取中</> : <>加载更多 <ChevronRight size={14} /></>}</Button></div>
}

export function CursorPagination({ children, canGoPrevious, canGoNext, loading, onPrevious, onNext }: { children: ReactNode; canGoPrevious: boolean; canGoNext: boolean; loading?: boolean; onPrevious: () => void; onNext: () => void }) {
  return <nav className="m2-cursor-pagination" aria-label="列表分页">
    <Button type="button" variant="quiet" size="icon-sm" aria-label="上一页" title="上一页" onClick={onPrevious} disabled={!canGoPrevious || loading}><ChevronLeft size={14} aria-hidden="true" /></Button>
    {children}
    <Button type="button" variant="quiet" size="icon-sm" aria-label="下一页" title="下一页" onClick={onNext} disabled={!canGoNext || loading}>{loading ? <LoaderCircle size={14} className="m2-spin" aria-hidden="true" /> : <ChevronRight size={14} aria-hidden="true" />}</Button>
  </nav>
}

/** Shared previous/next controls used by cursor-backed resource directories. */
export function ResourceCursorPagination({ page, totalPages, canGoPrevious, canGoNext, loading, onPrevious, onNext }: {
  page?: number
  totalPages?: number
  canGoPrevious: boolean
  canGoNext: boolean
  loading?: boolean
  onPrevious: () => void
  onNext: () => void
}) {
  return <nav className="m2-resource-pagination-controls" aria-label="列表分页">
    <Button type="button" variant="quiet" size="sm" onClick={onPrevious} disabled={!canGoPrevious || loading}><ChevronLeft size={14} aria-hidden="true" />上一页</Button>
    {page !== undefined && <span className="m2-resource-pagination-page" aria-label={totalPages ? `第 ${page} 页，共 ${totalPages} 页` : `第 ${page} 页`}>{totalPages ? `${page} / ${totalPages}` : `第 ${page} 页`}</span>}
    <Button type="button" variant="quiet" size="sm" onClick={onNext} disabled={!canGoNext || loading}>{loading ? <LoaderCircle size={14} className="m2-spin" aria-hidden="true" /> : <ChevronRight size={14} aria-hidden="true" />}下一页</Button>
  </nav>
}
