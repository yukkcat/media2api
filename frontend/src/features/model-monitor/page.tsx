import { useEffect, useMemo, useRef, useState, type CSSProperties } from 'react'
import { useQuery } from '@tanstack/react-query'
import { ArrowUpRight, Eye, Image, Info, Video } from 'lucide-react'
import { Link } from 'react-router-dom'
import { useOperatorSession } from '@/app/session'
import { Button, IconButton, SearchInput, Select } from '@/shared/components/primitives'
import { ConnectionNotice, EmptyState, ErrorState, LoadingState } from '@/shared/components/feedback'
import { Toolbar } from '@/shared/components/structure'
import { ResourceCard, ResourceCardGrid, ResourceDirectoryPage, ResourceDirectoryPaginationFooter } from '@/shared/components/resource-directory'
import { ResourceTable, ResourceTableHeader } from '@/shared/components/resource-table'
import { RefreshButton } from '@/shared/components/refresh-button'
import { ViewToggle } from '@/shared/components/view-toggle'
import { useResourcePagination } from '@/shared/use-resource-pagination'
import { HoverDetails } from '@/shared/components/hover-details'
import { HoverSummary } from '@/shared/components/hover-summary'
import { OverflowDetails } from '@/shared/components/overflow-details'
import { formatStatisticsTimestamp, statisticsRangeLabel } from '@/shared/statistics-window'
import { readList, readModelRouting, type ModelRouting } from '@/shared/domain/models'
import { formatModelCount, modelHealth, readModelStatistics, successRateBasisPoints, bucketHealth, type ModelCount, type ModelStatistics } from '@/shared/domain/model-statistics'
import './page.css'
import { useVisibleRefetchInterval } from '@/shared/query-policy'

type Filter = 'all' | 'attention' | 'idle'

function pageURL(path: string, after?: string) {
  return `${path}${path.includes('?') ? '&' : '?'}limit=100${after ? `&after=${encodeURIComponent(after)}` : ''}`
}

async function allPages<T>(get: (after?: string) => Promise<{ data: T[]; next_after?: string }>): Promise<T[]> {
  const rows: T[] = []
  const seen = new Set<string>()
  let after: string | undefined
  do {
    const page = await get(after)
    rows.push(...page.data)
    after = page.next_after
    if (after && seen.has(after)) throw new Error('模型列表分页异常，请刷新重试。')
    if (after) seen.add(after)
  } while (after)
  return rows
}

export function ModelMonitorPage({ onConnect }: { onConnect: () => void }) {
  const session = useOperatorSession()
  if (!session.connected || !session.tenant) return <ResourceDirectoryPage className="m2-model-monitor-page" title="模型监控" label="模型监控目录"><ConnectionNotice onConnect={onConnect} /></ResourceDirectoryPage>
  return <ConnectedModelMonitor key={`${session.sessionId}:${session.tenant.id}`} />
}

function ConnectedModelMonitor() {
  const { api, tenant, sessionId } = useOperatorSession()
  const tenantID = tenant!.id
  const base = `/operator/v1/tenants/${encodeURIComponent(tenantID)}`
  const refetchInterval = useVisibleRefetchInterval(30_000)
  const modelsQuery = useQuery({
    queryKey: ['model-monitor-models', sessionId, tenantID],
    queryFn: ({ signal }) => allPages(after => api!.get<unknown>(pageURL(`${base}/model-routing`, after), signal)
      .then(value => readList(value, item => readModelRouting(item, tenantID)))),
    retry: false,
    refetchOnWindowFocus: false,
    refetchInterval,
  })
  const models = useMemo(() => modelsQuery.data ?? [], [modelsQuery.data])
  const ids = useMemo(() => models.map(entry => entry.model.id).sort(), [models])
  const statsQuery = useQuery({
    queryKey: ['model-monitor-statistics', sessionId, tenantID, ids],
    enabled: ids.length > 0,
    queryFn: async ({ signal }) => {
      const result: Record<string, ModelCount> = Object.create(null) as Record<string, ModelCount>
      for (let start = 0; start < ids.length; start += 100) {
        const batch = ids.slice(start, start + 100)
        const modelIDs = batch.join(',')
        const response = await api!.get<unknown>(`${base}/models/statistics?model_ids=${modelIDs}`, signal)
        Object.assign(result, readModelStatistics(response, batch).data)
      }
      return result as ModelStatistics['data']
    },
    retry: false,
    refetchOnWindowFocus: false,
    refetchInterval,
  })
  return <MonitorContent models={models} modelError={modelsQuery.error instanceof Error ? modelsQuery.error : null} modelPending={modelsQuery.isPending} stats={statsQuery.data}
    statsError={statsQuery.error instanceof Error ? statsQuery.error : null} statsPending={statsQuery.isPending} refreshing={modelsQuery.isFetching || statsQuery.isFetching}
    retryModels={() => void modelsQuery.refetch()} retryStats={() => void statsQuery.refetch()} />
}

function MonitorContent({ models, modelError, modelPending, stats, statsError, statsPending, refreshing, retryModels, retryStats }: {
  models: ModelRouting[]
  modelError: Error | null
  modelPending: boolean
  stats?: ModelStatistics['data']
  statsError: Error | null
  statsPending: boolean
  refreshing: boolean
  retryModels: () => void
  retryStats: () => void
}) {
  const [filter, setFilter] = useState<Filter>('all')
  const [search, setSearch] = useState('')
  const [pageSize, setPageSize] = useState(20)
  const resultsRef = useRef<HTMLDivElement | null>(null)
  const [viewMode, setViewMode] = useState<'list' | 'cards'>(() => {
    try { return localStorage.getItem('media2api.model-monitor.view') === 'list' ? 'list' : 'cards' } catch { return 'cards' }
  })
  useEffect(() => {
    try { localStorage.setItem('media2api.model-monitor.view', viewMode) } catch { /* View preference is optional. */ }
  }, [viewMode])
  const { completed, attentionCount, idleCount } = useMemo(() => {
    let completed = 0n, attentionCount = 0, idleCount = 0
    for (const item of Object.values(stats ?? {})) {
      const health = modelHealth(item)
      completed += item.succeeded + item.failed
      if (health === 'attention' || health === 'critical') attentionCount++
      else if (health === 'idle') idleCount++
    }
    return { completed, attentionCount, idleCount }
  }, [stats])
  const filtered = useMemo(() => {
    const query = search.trim().toLocaleLowerCase()
    const priority = (item?: ModelCount) => item ? ({ critical: 0, attention: 1, idle: 2, healthy: 3 }[modelHealth(item)]) : 4
    return models.filter(entry => {
      const stat = stats?.[entry.model.id]
      const health = stat ? modelHealth(stat) : undefined
      const matchesFilter = filter === 'all' || (filter === 'attention' ? health === 'attention' || health === 'critical' : health === 'idle')
      return matchesFilter && entry.model.public_id.toLocaleLowerCase().includes(query)
    }).sort((left, right) => {
      const healthOrder = priority(stats?.[left.model.id]) - priority(stats?.[right.model.id])
      if (healthOrder) return healthOrder
      const leftStat = stats?.[left.model.id], rightStat = stats?.[right.model.id]
      if (leftStat && rightStat && leftStat.failed !== rightStat.failed) return leftStat.failed > rightStat.failed ? -1 : 1
      return left.model.public_id.localeCompare(right.model.public_id)
    })
  }, [models, stats, filter, search])

  const totalPages = Math.max(1, Math.ceil(filtered.length / pageSize))
  const pagination = useResourcePagination({ pageSize, onPageSizeChange: setPageSize, loadedPages: totalPages, totalPages, loading: refreshing, resetKey: `${filter}:${search}` })
  const visible = filtered.slice(pagination.pageIndex * pageSize, (pagination.pageIndex + 1) * pageSize)
  const hasFilters = !!search || filter !== 'all'
  useEffect(() => {
    resultsRef.current?.querySelector('.m2-resource-card-grid, .m2-table-wrap')?.scrollTo({ top: 0 })
  }, [pagination.pageIndex, pageSize, viewMode])

  function refresh() { retryModels(); if (models.length) retryStats() }

  return <ResourceDirectoryPage className="m2-model-monitor-page" title="模型监控" label="模型监控目录" resultsRef={resultsRef}
    actions={<>
      <HoverDetails label="模型监控统计说明" asChild trigger={<IconButton label="模型监控统计说明" size="sm"><Info size={16} /></IconButton>}>
        <HoverSummary title="最近 24 小时" rows={[
          ['监控模型', String(models.length)], ['已完成任务', formatModelCount(completed)],
        ]} note="按下游模型的已完成任务计算成功率；不代表上游探活。取消和进行中任务不计入成功率。" />
        <div className="m2-model-monitor-legend" aria-label="模型成功率状态说明">
          <span><i className="is-healthy" />≥90% 正常</span><span><i className="is-attention" />70%–90% 关注</span><span><i className="is-critical" />&lt;70% 偏低</span><span><i className="is-idle" />无已完成调用</span>
        </div>
      </HoverDetails>
      <RefreshButton refreshing={refreshing} onClick={refresh} />
    </>}
    toolbar={<Toolbar className="m2-resource-filter-row">
      <div className="m2-toolbar-left m2-resource-filter-controls">
        <SearchInput label="搜索模型" placeholder="搜索模型名称" value={search} onChange={setSearch} />
        <Select aria-label="模型健康筛选" value={filter} onValueChange={value => setFilter(value as Filter)} options={[
          { value: 'all', label: '全部状态' },
          { value: 'attention', label: stats ? `需关注（${attentionCount}）` : '需关注' },
          { value: 'idle', label: stats ? `无调用（${idleCount}）` : '无调用' },
        ]} />
        {hasFilters && <Button variant="quiet" size="sm" onClick={() => { setSearch(''); setFilter('all') }}>重置筛选</Button>}
      </div>
      <div className="m2-toolbar-right"><ViewToggle value={viewMode} onChange={setViewMode} ariaLabel="监控显示方式" /></div>
    </Toolbar>}
    footer={<ResourceDirectoryPaginationFooter {...pagination.footerProps} summary={`共 ${filtered.length} 个模型`} />}>
    {modelPending ? <LoadingState label="正在读取模型…" />
      : modelError && !models.length ? <ErrorState message={modelError.message || '读取模型失败。'} onRetry={retryModels} />
      : !models.length ? <EmptyState icon={<Eye size={21} />} title="还没有可监控的模型" description="先在模型管理中添加模型并关联渠道。" action={<Link className="m2-model-monitor-empty-link" to="/models">前往模型管理 <ArrowUpRight size={14} /></Link>} />
      : statsPending && !stats ? <LoadingState label="正在读取 24 小时模型状态…" />
      : statsError && !stats ? <ErrorState message={statsError.message || '读取模型统计失败。'} onRetry={retryStats} />
      : <>
        {modelError && <ErrorState compact message="刷新模型失败，仍显示上次读取的数据。" onRetry={retryModels} />}
        {statsError && <ErrorState compact message="刷新统计失败，仍显示上次读取的数据。" onRetry={retryStats} />}
        {!visible.length ? <EmptyState icon={<Eye size={21} />} title="没有符合条件的模型" description="调整搜索词或健康筛选后重试。" />
          : viewMode === 'cards' ? <ResourceCardGrid label="模型监控卡片列表" className="m2-model-monitor-grid">
            {visible.map(entry => <ModelHealthCard key={entry.model.id} entry={entry} stat={stats?.[entry.model.id]} />)}
          </ResourceCardGrid> : <ResourceTable label="模型监控列表" className="m2-resource-directory-table m2-model-monitor-table">
            <colgroup><col className="m2-model-monitor-name-col" /><col className="m2-model-monitor-status-col" />{metricLabels.map(label => <col key={label} className="m2-model-monitor-metric-col" />)}<col className="m2-model-monitor-timeline-col" /></colgroup>
            <ResourceTableHeader cells={[
              { key: 'name', label: '模型名称' }, { key: 'status', label: '状态', className: 'm2-model-monitor-centered' },
              ...metricLabels.map(label => ({ key: label, label, className: 'm2-model-monitor-centered' })),
              { key: 'timeline', label: '最近 24 小时' },
            ]} />
            <tbody>{visible.map(entry => <ModelHealthRow key={entry.model.id} entry={entry} stat={stats?.[entry.model.id]} />)}</tbody>
          </ResourceTable>}
      </>}
  </ResourceDirectoryPage>
}

type ModelHealthProps = { entry: ModelRouting; stat?: ModelCount }
const metricLabels = ['成功率', '成功', '失败', '执行中']
const healthLabels = { healthy: '运行良好', attention: '需要关注', critical: '成功率偏低', idle: '无已完成调用', unavailable: '统计暂不可用' } as const

function metricValues(stat?: ModelCount) {
  if (!stat) return ['—', '—', '—', '—']
  const rate = successRateBasisPoints(stat)
  return [rate === null ? '—' : `${(rate / 100).toFixed(2)}%`, formatModelCount(stat.succeeded), formatModelCount(stat.failed), formatModelCount(stat.in_flight)]
}

function ModelIdentity({ entry }: Pick<ModelHealthProps, 'entry'>) {
  const MediaIcon = entry.revision?.capabilities.media_kind === 'video' ? Video : Image
  const kind = entry.revision?.capabilities.media_kind === 'video' ? '视频模型' : '图片模型'
  return <div className="m2-model-health-identity">
    <span className={`m2-model-health-icon is-${entry.revision?.capabilities.media_kind ?? 'unknown'}`} role="img" aria-label={kind}><MediaIcon size={18} strokeWidth={1.8} /></span>
    <div className="m2-model-health-title"><div className="m2-model-health-name-row"><OverflowDetails label={entry.model.public_id}><h2>{entry.model.public_id}</h2></OverflowDetails>{entry.model.status === 'DISABLED' && <span className="m2-model-health-disabled">已停用</span>}</div></div>
  </div>
}

function HealthStatus({ stat }: Pick<ModelHealthProps, 'stat'>) {
  const health = stat ? modelHealth(stat) : 'unavailable'
  return <span className={`m2-model-health-status is-${health}`}><i />{healthLabels[health]}</span>
}

function modelUsagePath(publicID: string, stat?: ModelCount) {
  const params = new URLSearchParams({ model: publicID })
  if (stat?.buckets.length) {
    params.set('time_field', 'terminal_at')
    params.set('from', stat.buckets[0].from)
    params.set('to', stat.buckets[stat.buckets.length - 1].to)
  }
  return `/usage?${params.toString()}`
}

function ModelHealthCard({ entry, stat }: ModelHealthProps) {
  const health = stat ? modelHealth(stat) : 'unavailable'
  const values = metricValues(stat)
  return <ResourceCard className={`m2-model-health-card is-${health}`}>
    <header className="m2-model-health-head"><ModelIdentity entry={entry} /><HealthStatus stat={stat} /></header>
    <dl className="m2-model-health-metrics">
      {metricLabels.map((label, index) => <div key={label} className={index === 0 ? 'is-rate' : index === 2 ? 'is-failure' : ''}>
        <dt>{label}</dt><dd>{values[index]}</dd>
      </div>)}
    </dl>
    <div className="m2-model-health-timeline-head"><strong>小时状态</strong><span>{stat ? <Link className="m2-model-health-usage-link" to={modelUsagePath(entry.model.public_id, stat)}>已完成 {formatModelCount(stat.succeeded + stat.failed)} 次</Link> : '统计暂不可用'}</span></div>
    <ModelTimeline entry={entry} stat={stat} />
  </ResourceCard>
}

function ModelHealthRow({ entry, stat }: ModelHealthProps) {
  return <tr>
    <td><ModelIdentity entry={entry} /></td>
    <td className="m2-model-monitor-centered"><HealthStatus stat={stat} /></td>
    {metricValues(stat).map((value, index) => <td key={metricLabels[index]} className="m2-model-monitor-centered">{value}</td>)}
    <td><ModelTimeline entry={entry} stat={stat} /></td>
  </tr>
}

function ModelTimeline({ entry, stat }: ModelHealthProps) {
  return <>
    {stat ? <div className="m2-model-health-timeline" style={{ '--m2-model-health-bucket-count': stat.buckets.length } as CSSProperties} role="group" aria-label={`${entry.model.public_id} 最近 24 小时逐时成功与失败状态`}>
      {stat.buckets.map((bucket, index) => {
        const state = bucketHealth(bucket)
        const windowLabel = statisticsRangeLabel({ from: bucket.from, to: bucket.to })
        const detail = `${windowLabel} · 成功 ${formatModelCount(bucket.succeeded)} · 失败 ${formatModelCount(bucket.failed)}`
        return <HoverDetails key={`${bucket.from}-${index}`} label={detail} asChild focusable className="m2-model-health-bucket-trigger" trigger={<span className={`is-${state}`} aria-label={detail} />}>
          <HoverSummary title={windowLabel} rows={[
            ['成功', formatModelCount(bucket.succeeded)],
            ['失败', formatModelCount(bucket.failed)],
          ]} note={bucket.succeeded + bucket.failed === 0n ? '该时段无已完成调用' : undefined} />
        </HoverDetails>
      })}
    </div> : <div className="m2-model-health-unavailable">统计数据当前不可用</div>}
    <div className="m2-model-health-time-labels"><span>{stat ? formatStatisticsTimestamp(stat.buckets[0].from) : '—'}</span><span>{stat ? formatStatisticsTimestamp(stat.buckets[stat.buckets.length - 1].to) : '—'}</span></div>
  </>
}
