import { useEffect, useMemo, useRef, useState } from 'react'
import { useInfiniteQuery, useQueryClient, type InfiniteData } from '@tanstack/react-query'
import { Activity, ChevronLeft, ChevronRight, Copy, Download, Eye, Filter, Image, Maximize2, RefreshCw, Trash2 } from 'lucide-react'
import { useLocation, useNavigate } from 'react-router-dom'
import { useOperatorSession } from '@/app/session'
import { Button, ConfirmDialog, ConnectionNotice, ConsolePage, EmptyState, ErrorState, Field, LoadingState, Modal, PageHeader, ResourceTable, ResourceTableHeader, SearchInput, Segmented, Select, TextInput, Toolbar } from '@/shared/ui'
import { formatDuration, formatUsageDate, operationLabel, protocolLabel, readUsageFilterPage, readUsagePage, resolveUsageDelivery, statusDetailLabel, statusLabel, usageDurationTone, type UsageArtifact, type UsageDeliveryMode, type UsageJob } from '@/shared/domain/usage'
import './page.css'
import { BulkActionBar, ResourceRowActions, TableCheckbox } from '@/shared/components/resource-actions'
import { useResourceSelection } from '@/shared/use-resource-selection'
import { useToast } from '@/shared/components/toasts'
import { keepPreviousDataWithinScope, useVisibleRefetchInterval } from '@/shared/query-policy'
import { ResourceDirectory, ResourceDirectoryPaginationFooter } from '@/shared/components/resource-directory'
import { RefreshButton } from '@/shared/components/refresh-button'
import { DirectUrlTableThumbnail } from '@/shared/components/undelivered-image-preview'
import { UsageDetailContent } from './detail'
import { ProtocolIcon } from '@/shared/components/protocol-icon'
import { OverflowDetails } from '@/shared/components/overflow-details'
import { useUsageDetail } from '@/shared/use-usage-detail'
import { readCursorPageTarget } from '@/shared/cursor-pagination'
import { OutputStorageDetails } from '@/shared/components/output-storage-details'
import { useArtifactPreview } from '@/shared/use-artifact-preview'
import { emptyPlaygroundDraft, playgroundDraftKey, rememberPlaygroundSelection, writePlaygroundDraft } from '@/features/playground/draft'

const statusFilters = [{ value: 'all', label: '全部' }, { value: 'active', label: '进行中' }, { value: 'SUCCEEDED', label: '成功' }, { value: 'FAILED', label: '失败' }]
const deliveryFilterOptions: { value: '' | UsageDeliveryMode; label: string }[] = [
  { value: '', label: '全部' },
  { value: 'UPSTREAM_URL', label: '上游 URL（未落盘直通）' },
  { value: 'LOCAL_URL', label: '本地 URL（转存 / 托管）' },
  { value: 'OBJECT_URL', label: '对象存储 URL（转存 / 托管）' },
  { value: 'BASE64_DIRECT', label: 'Base64 直通（未落盘）' },
  { value: 'BASE64_STORED', label: 'Base64（URL 转换 / 已存副本）' },
  { value: 'ARTIFACT', label: '异步任务产物' },
]
const validDeliveryFilter = new Set<string>(deliveryFilterOptions.map(item => item.value).filter(Boolean))
const emptyFilters = { model: '', channel_id: '', client_key_id: '', delivery_mode: '', time_field: '', from: '', to: '', channel_outcome: '' }
const emptyUsagePages: ReturnType<typeof readUsagePage>[] = []
function locationStatus(search: string): string {
  const value = new URLSearchParams(search).get('status') || ''
  return statusFilters.some(option => option.value === value) ? value : 'all'
}
function locationFilters(search: string): Filters {
  const params = new URLSearchParams(search), channel = params.get('channel_id') || '', outcome = params.get('channel_outcome') || ''
  const delivery = params.get('delivery_mode') || '', timeField = params.get('time_field') || ''
  const date = (key: string) => { const value = params.get(key) || ''; return Number.isFinite(Date.parse(value)) ? value : '' }
  return {
    ...emptyFilters,
    model: params.get('model') || '',
    channel_id: /^chn_[0-9A-HJKMNP-TV-Z]{26}$/.test(channel) ? channel : '',
    channel_outcome: channel && ['success', 'failure'].includes(outcome) ? outcome : '',
    delivery_mode: validDeliveryFilter.has(delivery) ? delivery : '',
    time_field: timeField === 'terminal_at' ? 'terminal_at' : '',
    from: date('from'),
    to: date('to'),
  }
}
function localDateInput(value: string) { if (!value) return ''; const date = new Date(value); if (!Number.isFinite(date.valueOf())) return ''; return new Date(date.valueOf() - date.getTimezoneOffset() * 60_000).toISOString().slice(0, 23) }
type Filters = typeof emptyFilters
const isTerminal = (status: string) => ['SUCCEEDED', 'FAILED', 'CANCELED'].includes(status)
const tokenFormatter = new Intl.NumberFormat('zh-CN')

function formatTokenCount(value?: string) { return value === undefined ? '—' : tokenFormatter.format(BigInt(value)) }
function responseFormatLabel(value?: string) {
  return ({ URL: 'URL', BASE64: 'Base64', AUTO: '自动', ARTIFACT: '协议原生' } as Record<string, string>)[value ?? ''] ?? '协议决定'
}
function outputStorageLabel(item: UsageJob) {
  if (!item.artifacts) return '读取存储状态…'
  if (!item.artifacts.length) return item.output_count > 0 ? '输出元数据不可用' : '无输出文件'
  const upstreamLink = item.artifacts.some(artifact => artifact.content_status === 'EXTERNAL' && artifact.retention_status === 'UNMANAGED')
  const retained = item.artifacts.filter(artifact => artifact.content_status === 'AVAILABLE' && artifact.retention_status === 'RETAINED')
  const locations = new Set(retained.map(artifact => artifact.storage_location).filter((value): value is 'LOCAL' | 'OBJECT' => value === 'LOCAL' || value === 'OBJECT'))
  if (upstreamLink && retained.length) return '部分保存'
  if (upstreamLink) return '上游直链 · 未保存'
  if (!retained.length) return '已过期或未就绪'
  if (locations.size > 1) return '本地与对象存储'
  if (locations.has('LOCAL')) return '本地保存'
  if (locations.has('OBJECT')) return '对象存储保存'
  return '已保存'
}

export function UsagePage({ onConnect }: { onConnect: () => void }) {
  const session = useOperatorSession()
  if (!session.connected || !session.tenant) return <ConsolePage className="m2-usage-page"><PageHeader title="使用日志" /><ConnectionNotice onConnect={onConnect} /></ConsolePage>
  return <ConnectedUsage key={session.tenant.id + session.sessionId} />
}

function ConnectedUsage() {
  const { api, tenant, sessionId } = useOperatorSession()
  const location = useLocation()
  const navigate = useNavigate()
  const tenantID = tenant!.id
  const queryClient = useQueryClient()
  const [search, setSearch] = useState(''), [debouncedSearch, setDebouncedSearch] = useState('')
  const [status, setStatus] = useState(() => locationStatus(location.search)), [filters, setFilters] = useState<Filters>(() => locationFilters(location.search))
  const [selected, setSelected] = useState<string | null>(null), [filtersOpen, setFiltersOpen] = useState(false)
  const [pageIndex, setPageIndex] = useState(0), [pageSize, setPageSize] = useState(50)
  const [jumpPageInput, setJumpPageInput] = useState('1'), [pageJumpStatus, setPageJumpStatus] = useState('')
  const [jumping, setJumping] = useState(false)
  const jumpSequence = useRef(0)
  const resultsRef = useRef<HTMLDivElement | null>(null)
  const [hideRequest, setHideRequest] = useState<string[] | null>(null), [hideBusy, setHideBusy] = useState(false)
  const refetchInterval = useVisibleRefetchInterval(10_000, current => {
    const data = current.state.data as { pages: unknown[] } | undefined
    return !data || data.pages.length <= 1
  })
  useEffect(() => {
    setFilters(locationFilters(location.search))
    if (new URLSearchParams(location.search).has('status')) setStatus(locationStatus(location.search))
    const value = new URLSearchParams(location.search).get('job')
    setSelected(value && /^job_[0-9A-HJKMNP-TV-Z]{26}$/.test(value) ? value : null)
  }, [location.search])
  useEffect(() => { const timer = window.setTimeout(() => setDebouncedSearch(search.trim()), 300); return () => window.clearTimeout(timer) }, [search])
  useEffect(() => {
    jumpSequence.current += 1
    setPageIndex(0)
    setJumpPageInput('1')
    setPageJumpStatus('')
    setJumping(false)
    return () => { jumpSequence.current += 1 }
  }, [debouncedSearch, status, filters, pageSize])
  const base = `/operator/v1/tenants/${encodeURIComponent(tenantID)}/jobs`
  const queryKey = ['usage-jobs', sessionId, tenantID, debouncedSearch, status, filters, pageSize] as const
  const placeholderData = keepPreviousDataWithinScope<InfiniteData<ReturnType<typeof readUsagePage>, string | undefined>>(['usage-jobs', sessionId, tenantID])
  const query = useInfiniteQuery<ReturnType<typeof readUsagePage>, Error, InfiniteData<ReturnType<typeof readUsagePage>, string | undefined>, typeof queryKey, string | undefined>({
    queryKey, initialPageParam: undefined as string | undefined,
    queryFn: async ({ pageParam, signal }) => {
      const params = new URLSearchParams({ limit: String(pageSize), status, include_artifacts: 'true' })
      if (debouncedSearch) params.set('search', debouncedSearch)
      // Preserve the server's exact statistics window, including submillisecond precision.
      for (const [key, value] of Object.entries(filters)) if (value) params.set(key, (key === 'from' || key === 'to') && !/(?:Z|[+-]\d{2}:\d{2})$/i.test(value) ? new Date(value).toISOString() : value)
      if (pageParam) params.set('after', pageParam)
      return readUsagePage(await api!.get<unknown>(`${base}?${params}`, signal), tenantID)
    },
    getNextPageParam: page => page.next_after || undefined,
    // Keep live traffic inexpensive; browsing history never polls every old page.
    refetchInterval,
    placeholderData,
    refetchOnWindowFocus: false, retry: false,
  })
  const listTransition = query.isPlaceholderData
  const destructiveDisabled = hideBusy || listTransition
  const pages = query.data?.pages ?? emptyUsagePages
  const currentPageIndex = Math.min(pageIndex, Math.max(0, pages.length - 1))
  const totalPages = !query.hasNextPage ? Math.max(pages.length, 1) : undefined
  useEffect(() => { setJumpPageInput(String(currentPageIndex + 1)) }, [currentPageIndex])
  useEffect(() => { resultsRef.current?.querySelector('.m2-table-wrap')?.scrollTo({ top: 0 }) }, [currentPageIndex])
  const entries = useMemo(() => [...new Map((pages[currentPageIndex]?.data ?? []).map(item => [item.id, item])).values()], [pages, currentPageIndex])
  const loadedEntries = useMemo(() => [...new Map(pages.flatMap(page => page.data).map(item => [item.id, item])).values()], [pages])
  const selection = useResourceSelection(loadedEntries.map(item => item.id), entries.map(item => item.id))
  async function refresh() {
    selection.clear()
    setPageJumpStatus('')
    setPageIndex(0)
    queryClient.setQueryData<InfiniteData<ReturnType<typeof readUsagePage>>>(queryKey, old => old ? { pages: old.pages.slice(0, 1), pageParams: old.pageParams.slice(0, 1) } : old)
    await query.refetch()
  }
  async function goToPage(requestedPage: number) {
    if (!Number.isSafeInteger(requestedPage) || requestedPage < 1 || query.isFetching || jumping) return
    const sequence = ++jumpSequence.current
    setPageJumpStatus('')
    setJumping(true)
    try {
      const result = await readCursorPageTarget({ requestedPage, loadedPages: pages.length, hasMore: query.hasNextPage, fetchNextPage: query.fetchNextPage, isCurrent: () => sequence === jumpSequence.current })
      if (result.cancelled) return
      setPageIndex(result.targetPage - 1)
      setJumpPageInput(String(result.targetPage))
      setPageJumpStatus(result.statusMessage)
    } finally {
      if (sequence === jumpSequence.current) setJumping(false)
    }
  }
  const activeFilterCount = Object.values(filters).filter(Boolean).length
  const notify = useToast()
  async function hideLogs() {
    if (!hideRequest?.length || hideBusy) return
    setHideBusy(true)
    try {
      const result = await api!.post<{ hidden?: number }>(`${base}/hide`, { job_ids: hideRequest })
      const count = typeof result?.hidden === 'number' ? result.hidden : hideRequest.length
      selection.clear()
      setHideRequest(null)
      notify({ message: count ? `已移除 ${count} 条日志。媒体文件仍保留在媒体中心。` : '所选日志已经移除。', tone: 'success' })
      await refresh()
    } catch (error) {
      notify({ message: error instanceof Error ? error.message : '移除日志失败，请重试。', tone: 'error' })
    } finally { setHideBusy(false) }
  }
  const paginationFooter = pages.length > 0
    ? <ResourceDirectoryPaginationFooter pageSize={pageSize} summary={`第 ${currentPageIndex + 1} 页 · ${entries.length} 条记录`} totalPages={totalPages} canGoPrevious={currentPageIndex > 0} canGoNext={query.hasNextPage || currentPageIndex < pages.length - 1} loading={query.isFetching || listTransition || jumping} jumpPageInput={jumpPageInput} jumpStatus={pageJumpStatus} onPageSizeChange={value => { selection.clear(); setPageSize(value) }} onJumpPageInputChange={setJumpPageInput} onJumpPage={event => { event.preventDefault(); void goToPage(Number(jumpPageInput)) }} onPrevious={() => void goToPage(currentPageIndex)} onNext={() => void goToPage(currentPageIndex + 2)} />
    : undefined
  return <ConsolePage className="m2-usage-page m2-resource-viewport-page" layout="viewport">
    <div className="m2-resource-list-workspace">
    <PageHeader title="使用日志" actions={<RefreshButton refreshing={query.isFetching} disabled={jumping} onClick={() => void refresh()} />} />
    <div className="m2-resource-browser">
    <ResourceDirectory className="m2-usage-directory m2-resource-directory-viewport" label="使用日志管理" footerClassName="m2-resource-footer" footer={paginationFooter}>
    <Toolbar className="m2-resource-filter-row"><div className="m2-toolbar-left m2-resource-filter-controls"><SearchInput value={search} onChange={value => { selection.clear(); setSearch(value) }} label="搜索使用日志" placeholder="搜索 Job、请求 ID、模型或渠道" /><Segmented value={status} onChange={value => { selection.clear(); setStatus(value) }} options={statusFilters} ariaLabel="使用日志状态" /></div><div className="m2-toolbar-right">{filters.time_field === 'terminal_at' && <span className="m2-usage-filter-tag">按完成时间</span>}<Button variant="quiet" size="sm" aria-expanded={filtersOpen} onClick={() => setFiltersOpen(value => !value)}><Filter size={14} />筛选{activeFilterCount ? ` (${activeFilterCount})` : ''}</Button></div></Toolbar>
    <div className="m2-resource-results" ref={resultsRef}>
    {query.isPending ? <LoadingState label="正在读取使用日志…" /> : query.error && !query.data ? <ErrorState message={query.error.message || '读取使用日志失败。'} onRetry={() => void query.refetch()} /> : <>
      {query.error && <ErrorState compact message={query.isFetchNextPageError ? '读取更多日志失败，已加载的数据仍保留。' : '刷新日志失败，仍显示上次读取的数据。'} onRetry={() => query.isFetchNextPageError ? void query.fetchNextPage() : void refresh()} />}
      {entries.length === 0 ? <EmptyState icon={<Activity size={20} />} title="没有匹配的请求" description="调整筛选条件，或完成一次图片请求后再查看。" /> : <>
      <ResourceTable label="使用日志列表" className="m2-usage-table m2-resource-directory-table">
        <colgroup><col className="m2-usage-select-col" /><col className="m2-usage-time-col" /><col className="m2-usage-model-col" /><col className="m2-usage-route-col" /><col className="m2-usage-result-col" /><col className="m2-usage-metrics-col" /><col className="m2-usage-preview-col" /><col className="m2-usage-actions-col" /></colgroup>
        <ResourceTableHeader cells={[{ key: 'select', className: 'm2-resource-select-cell', label: <TableCheckbox label="选择本页记录" checked={selection.all} indeterminate={selection.some} onChange={selection.toggleVisible} disabled={destructiveDisabled} /> }, { key: 'time', label: '时间 / Job ID' }, { key: 'model', label: '模型 / 下游协议' }, { key: 'route', label: '渠道 / 上游模型' }, { key: 'result', className: 'm2-usage-result-col', label: '状态 / HTTP' }, { key: 'metrics', label: '耗时 / 交付' }, { key: 'preview', className: 'm2-usage-preview-col', label: '图片' }, { key: 'actions', className: 'm2-resource-actions-cell', label: '操作' }]} />
        <tbody>{entries.map(item => <UsageRow key={item.id} item={item} showCompletedTime={filters.time_field === 'terminal_at'} artifactBasePath={`${base}/${item.id}`} selected={selection.selectedIDs.has(item.id)} onSelect={checked => selection.toggle(item.id, checked)} onOpen={() => setSelected(item.id)} onRemove={() => setHideRequest([item.id])} disabled={destructiveDisabled} />)}</tbody>
      </ResourceTable>
      </>}
    </>}
    </div>
    </ResourceDirectory>
    </div>
    <BulkActionBar placement="floating" count={selection.count} hiddenCount={selection.hiddenCount} onClear={selection.clear} busy={hideBusy}>
      <Button variant="danger" size="sm" disabled={destructiveDisabled} onClick={() => setHideRequest([...selection.selectedIDs])}><Trash2 size={14} />移除日志</Button>
    </BulkActionBar>
    </div>
    {filtersOpen && <Modal open title="筛选使用日志" description="按模型、渠道、接入 Key 或时间范围查找请求。" width="720px" onClose={() => setFiltersOpen(false)}><UsageFilters initial={filters} onApply={next => { selection.clear(); setFilters(next); setFiltersOpen(false) }} /></Modal>}
    {selected && <UsageDetail jobID={selected} onClose={() => { setSelected(null); if (new URLSearchParams(location.search).has('job')) { const params = new URLSearchParams(location.search); params.delete('job'); navigate(`/usage?${params}`, { replace: true }) } }} />}
    {hideRequest && <ConfirmDialog open title={hideRequest.length > 1 ? `移除 ${hideRequest.length} 条日志？` : '移除这条日志？'} description="只会从使用日志列表隐藏记录，不会删除任务、调用记录或媒体文件。媒体中心仍可查看已保留的文件。" confirmLabel="移除日志" danger onClose={() => { if (!hideBusy) setHideRequest(null) }} onConfirm={() => void hideLogs()} />}
  </ConsolePage>
}

function UsageFilters({ initial, onApply }: { initial: Filters; onApply: (filters: Filters) => void }) {
  const [draft, setDraft] = useState<Filters>(initial)
  const invalidTime = !!(draft.from && draft.to && Date.parse(draft.from) >= Date.parse(draft.to))
  const set = (key: keyof Filters, value: string) => setDraft(current => ({ ...current, [key]: value, ...(key === 'channel_id' && !value ? { channel_outcome: '' } : {}) }))
  return <form className="m2-usage-filters" aria-label="使用日志筛选" onSubmit={event => { event.preventDefault(); if (!invalidTime) onApply(draft) }}>
    <CatalogFilter resource="public-models" label="模型" value={draft.model} onChange={value => set('model', value)} />
    <CatalogFilter resource="channels" label="渠道" value={draft.channel_id} onChange={value => set('channel_id', value)} />
    <CatalogFilter resource="client-keys" label="接入 Key" value={draft.client_key_id} onChange={value => set('client_key_id', value)} />
    <Field label="交付方式"><Select aria-label="交付方式筛选" value={draft.delivery_mode} onValueChange={value => set('delivery_mode', value)} options={deliveryFilterOptions} /></Field>
    {draft.channel_id && <Field label="渠道调用结果"><Select aria-label="渠道调用结果" value={draft.channel_outcome} onValueChange={value => set('channel_outcome', value)} options={[{ value: '', label: '全部' }, { value: 'success', label: '成功' }, { value: 'failure', label: '失败' }]} /></Field>}
    <Field label="时间基准"><Select aria-label="时间基准筛选" value={draft.time_field || 'created_at'} onValueChange={value => set('time_field', value === 'created_at' ? '' : value)} options={[{ value: 'created_at', label: '按接收时间（默认）' }, { value: 'terminal_at', label: '按完成时间（对齐统计）' }]} /></Field>
    <Field label="开始时间"><TextInput type="datetime-local" aria-label="开始时间" step="0.001" value={localDateInput(draft.from)} onChange={event => set('from', event.target.value)} /></Field>
    <Field label="结束时间" error={invalidTime ? '结束时间须晚于开始时间' : undefined}><TextInput type="datetime-local" aria-label="结束时间" aria-invalid={invalidTime || undefined} step="0.001" value={localDateInput(draft.to)} onChange={event => set('to', event.target.value)} /></Field>
    <div className="m2-usage-filter-actions"><Button size="sm" type="submit" disabled={invalidTime}>应用筛选</Button><Button size="sm" variant="quiet" type="button" onClick={() => { setDraft(emptyFilters); onApply(emptyFilters) }}>重置筛选</Button></div>
  </form>
}

function CatalogFilter({ resource, label, value, onChange }: { resource: 'channels' | 'public-models' | 'client-keys'; label: string; value: string; onChange: (value: string) => void }) {
  const { api, tenant, sessionId } = useOperatorSession()
  const query = useInfiniteQuery({
    queryKey: ['usage-filter-options', sessionId, tenant!.id, resource], initialPageParam: undefined as string | undefined,
    queryFn: async ({ pageParam, signal }) => { const params = new URLSearchParams({ limit: '100' }); if (pageParam) params.set('after', pageParam); return readUsageFilterPage(await api!.get<unknown>(`/operator/v1/tenants/${tenant!.id}/${resource}?${params}`, signal), tenant!.id, resource) },
    getNextPageParam: page => page.next_after, staleTime: 60_000, refetchOnWindowFocus: false, retry: false,
  })
  const options = [...new Map((query.data?.pages.flatMap(page => page.data) ?? []).map(option => [option.value, option])).values()]
  return <Field label={label}>
    <Select aria-label={label + '筛选'} value={value} options={[{ value: '', label: query.isPending ? '正在读取…' : '全部' }, ...options, ...(query.hasNextPage ? [{ value: '__more__', label: query.isFetchingNextPage ? '正在加载…' : '加载更多选项', disabled: query.isFetchingNextPage }] : [])]} onValueChange={next => { if (next === '__more__') void query.fetchNextPage(); else onChange(next) }} />
    {query.error && <button type="button" className="m2-usage-retry" onClick={() => void query.refetch()}>筛选项读取失败，重试</button>}
  </Field>
}

function UsageRow({ item, showCompletedTime, artifactBasePath, selected, onSelect, onOpen, onRemove, disabled }: { item: UsageJob; showCompletedTime?: boolean; artifactBasePath: string; selected: boolean; onSelect: (checked: boolean) => void; onOpen: () => void; onRemove: () => void; disabled: boolean }) {
  const notify = useToast()
  async function copyID(value: string) {
    try { await navigator.clipboard.writeText(value); notify({ message: '已复制', tone: 'success' }) }
    catch { notify({ message: '复制失败，请在请求详情中手动复制。', tone: 'error' }) }
  }
  const resultState = item.status === 'SUCCEEDED' ? 'success' : item.status === 'FAILED' ? 'failed' : isTerminal(item.status) ? 'warning' : 'running'
  const stageDetail = !isTerminal(item.status) ? statusDetailLabel(item.status, item.created_at) : ''
  const delivery = resolveUsageDelivery(item)
  const durationTone = usageDurationTone(item.duration_ms, item.status)
  const httpCodeClass = (code?: number) => code === undefined ? 'is-missing' : code >= 400 ? 'is-error' : code >= 300 ? 'is-warning' : 'is-ok'
  const hasTokens = item.input_tokens !== undefined || item.output_tokens !== undefined
  return <tr className={`m2-usage-row${selected ? ' is-selected' : ''}`}>
    <td className="m2-resource-select-cell" data-label="选择"><TableCheckbox label={`选择日志 ${item.id}`} checked={selected} onChange={onSelect} disabled={disabled} /></td>
    <td className="m2-usage-time-cell" data-label="时间 / Job ID"><div className="m2-usage-time-group"><button type="button" className="m2-usage-time" onClick={onOpen} title={showCompletedTime && item.completed_at ? `接收 ${formatUsageDate(item.created_at)} / 完成 ${formatUsageDate(item.completed_at)}` : undefined}>{formatUsageDate(showCompletedTime && item.completed_at ? item.completed_at : item.created_at)}</button><UsageCellText value={item.id} shortValue={`Job ${item.id.slice(-6)}`} className="m2-usage-job-id" /></div></td>
    <td data-label="模型 / 下游协议"><div className="m2-usage-model"><UsageCellText value={item.model} strong /><div className="m2-usage-model-meta"><span><ProtocolIcon protocol={item.downstream_protocol} size={14} />{protocolLabel(item.downstream_protocol)}</span><span aria-hidden="true">/</span><small>{operationLabel(item.operation)}</small>{item.is_stream !== undefined && <span className={`m2-usage-stream-pill${item.is_stream ? ' is-stream' : ''}`} title={item.is_stream ? '流式请求（SSE）' : '非流式请求'}>{item.is_stream ? '流式' : '非流'}</span>}</div></div></td>
    <td className="m2-usage-route-cell" data-label="渠道 / 上游模型"><div className="m2-usage-route"><UsageCellText value={item.channel_name || '—'} strong /><UsageCellText value={item.upstream_model || '尚未路由'} /></div></td>
    <td className="m2-usage-result-cell" data-label="状态 / HTTP"><div className="m2-usage-status-row"><span className={`m2-usage-result-status is-${resultState}`}><i aria-hidden="true" />{statusLabel(item.status)}</span>{stageDetail && stageDetail !== '处理中' && <span className="m2-usage-stage-chip">{stageDetail}</span>}</div><div className="m2-usage-http-codes" aria-label="HTTP 状态码"><span className={httpCodeClass(item.client_status_code)}><small>下游</small><b>{item.client_status_code ?? '—'}</b></span><span aria-hidden="true">/</span><span className={httpCodeClass(item.upstream_status_code)}><small>上游</small><b>{item.upstream_status_code ?? '—'}</b></span></div></td>
    <td className="m2-usage-metrics-cell" data-label="耗时 / 交付" title={`下游格式偏好：${responseFormatLabel(item.response_format)}；${outputStorageLabel(item)}`}>
      <div className="m2-usage-metrics">
        <strong className={`m2-usage-duration is-${durationTone}`}>{formatDuration(item.duration_ms)}</strong>
        {delivery && <span className={`m2-usage-delivery-badge is-${delivery.tone}`} title={delivery.detail}>{delivery.shortLabel}</span>}
      </div>
      <div className={`m2-usage-token-line${hasTokens ? '' : ' is-empty'}`} title={hasTokens ? `输入 Token ${formatTokenCount(item.input_tokens)} / 输出 Token ${formatTokenCount(item.output_tokens)}` : undefined}>
        {hasTokens ? <>
          <span className="m2-usage-token-pair is-in"><i aria-hidden="true">↑</i><b>{formatTokenCount(item.input_tokens)}</b></span>
          <span className="m2-usage-token-pair is-out"><i aria-hidden="true">↓</i><b>{formatTokenCount(item.output_tokens)}</b></span>
        </> : <span>Token —</span>}
      </div>
    </td>
    <td className="m2-usage-preview-cell" data-label="图片"><UsageArtifactStrip item={item} artifactBasePath={artifactBasePath} onOpen={onOpen} /></td>
    <td className="m2-resource-actions-cell" data-label="操作"><ResourceRowActions label={item.model} disabled={disabled} primaryAction={{ label: `查看请求 ${item.id}`, icon: <Eye size={15} />, onSelect: onOpen }} actions={[
      { key: 'job-id', label: '复制 Job ID', icon: <Copy size={15} />, onSelect: () => void copyID(item.id) },
      { key: 'request-id', label: '复制请求 ID', icon: <Copy size={15} />, onSelect: () => void copyID(item.request_id) },
      { key: 'hide', label: '移除日志', icon: <Trash2 size={15} />, destructive: true, onSelect: onRemove },
    ]} /></td>
  </tr>
}

function UsageCellText({ value, shortValue, strong = false, className = '' }: { value: string; shortValue?: string; strong?: boolean; className?: string }) {
  return <OverflowDetails label={value} focusable hoverOnly={false}>{strong ? <strong className={className}>{value}</strong> : <small className={className}>{shortValue ?? value}</small>}</OverflowDetails>
}

const previewableImageTypes = new Set(['image/png', 'image/jpeg', 'image/webp', 'image/gif', 'image/svg+xml'])

function UsageArtifactStrip({ item, artifactBasePath, onOpen }: { item: UsageJob; artifactBasePath: string; onOpen: () => void }) {
  if (item.artifacts === undefined) return <span className="m2-usage-preview-note">读取中…</span>
  const artifacts = item.artifacts.filter(artifact => previewableImageTypes.has(artifact.media_type))
  const directUrls = item.preview_urls ?? []
  const count = Math.max(item.delivered_outputs ?? 0, item.output_count, artifacts.length, directUrls.length)
  if (artifacts.length > 0) {
    const total = Math.max(count, artifacts.length)
    const extraCount = total - 1
    return <div className="m2-usage-preview-strip" aria-label={`${total} 个图片结果`}>
      <UsageArtifactThumbnail key={artifacts[0].id} artifact={artifacts[0]} index={0} total={total} basePath={artifactBasePath} onOpen={onOpen} />
      {extraCount > 0 && <button type="button" className="m2-usage-preview-more" onClick={onOpen} title={`共 ${total} 张图片，点击查看全部`}>+{extraCount}</button>}
    </div>
  }
  if (directUrls.length > 0) {
    const total = Math.max(count, directUrls.length)
    const extraCount = total - 1
    return <div className="m2-usage-preview-strip" aria-label={`${total} 个直通图片链接`}>
      <DirectUrlTableThumbnail key={directUrls[0]} rawUrl={directUrls[0]} index={0} total={total} onOpen={onOpen} />
      {extraCount > 0 && <button type="button" className="m2-usage-preview-more" onClick={onOpen} title={`共 ${total} 张图片，点击查看全部`}>+{extraCount}</button>}
    </div>
  }
  if (count > 0) {
    const extraCount = count - 1
    return <button type="button" className="m2-usage-preview-empty is-clickable" onClick={onOpen} title={`共 ${count} 张图片（未落盘保存）`}>
      <Image size={14} aria-hidden="true" />
      {extraCount > 0 && <span>+{extraCount}</span>}
    </button>
  }
  return <span className="m2-usage-preview-empty" aria-label="无图片"><Image size={14} aria-hidden="true" /><span>-</span></span>
}

function UsageArtifactThumbnail({ artifact, index, total, basePath, onOpen }: { artifact: UsageArtifact; index: number; total: number; basePath: string; onOpen: () => void }) {
  const preview = useArtifactPreview(artifact, basePath, { rootMargin: '64px' })
  const label = total > 1 ? `预览图片（共 ${total} 张）` : '预览图片'
  const retryLabel = `重试读取第 ${index + 1} 张图片`
  return <div ref={preview.frame} className="m2-usage-preview-frame">
    {preview.url ? <button type="button" className="m2-usage-preview-thumb" onClick={onOpen} aria-label={label} title={label}><img src={preview.url} alt="" /></button> : <button type="button" className="m2-usage-preview-thumb is-placeholder" onClick={preview.error ? preview.retry : onOpen} aria-label={preview.error ? retryLabel : label} title={preview.error ? `${preview.error}，点击重试` : label}>
      {preview.loading ? <span aria-hidden="true">…</span> : preview.error ? <RefreshCw size={14} aria-hidden="true" /> : !preview.available ? <span aria-hidden="true">-</span> : <Image size={14} aria-hidden="true" />}
    </button>}
  </div>
}

function UsageDetail({ jobID, onClose }: { jobID: string; onClose: () => void }) {
  const { tenant } = useOperatorSession()
  const navigate = useNavigate()
  const notify = useToast()
  const query = useUsageDetail(jobID)
  const detail = query.data
  async function copyText(value: string, message = '已复制') {
    try { await navigator.clipboard.writeText(value); notify({ message, tone: 'success' }) }
    catch { notify({ message: '复制失败，请手动选中文本复制。', tone: 'error' }) }
  }
  function openInPlayground() {
    if (!detail || !tenant) return
    const { job, prompt } = detail
    rememberPlaygroundSelection(tenant.id, job.client_key_id)
    writePlaygroundDraft(playgroundDraftKey(tenant.id, job.client_key_id), {
      ...emptyPlaygroundDraft(true),
      protocol: job.downstream_protocol === 'CUSTOM_CLIENT' || job.downstream_protocol === 'CUSTOM' ? '' : job.downstream_protocol,
      model: job.model,
      channelID: job.channel_id ?? '',
      prompt: prompt || '',
      count: String(job.expected_outputs || 1),
      delivery: job.response_format === 'BASE64' ? 'base64' : job.response_format === 'ARTIFACT' ? 'metadata' : 'url',
    })
    navigate('/playground')
  }
  return <Modal open title="请求详情" onClose={onClose} width="1160px" className="m2-detail-workspace-dialog">
    {detail ? <>
      {query.error && <div className="m2-usage-refresh-error" role="alert"><span>更新详情失败，保留上次读取的内容。</span><Button size="sm" variant="quiet" onClick={() => void query.refetch()}>重试更新</Button></div>}
      <UsageDetailContent key={jobID} detail={detail} refreshing={query.isFetching} onRefresh={() => void query.refetch()} onOpenInPlayground={openInPlayground} onCopy={(value, message) => void copyText(value, message)} artifacts={detail.artifacts.length === 0 ? null : <UsageArtifactGallery artifacts={detail.artifacts} basePath={`/operator/v1/tenants/${tenant!.id}/jobs/${jobID}`} />} />
    </> : query.isPending ? <LoadingState label="正在读取请求详情…" /> : <ErrorState message={query.error instanceof Error ? query.error.message : '读取详情失败。'} onRetry={() => void query.refetch()} />}
  </Modal>
}

const previewTypes: Record<string, string> = { 'image/png': 'png', 'image/jpeg': 'jpg', 'image/webp': 'webp', 'image/gif': 'gif', 'image/svg+xml': 'svg' }

function formatBytes(value?: number | string) {
  if (value === undefined) return ''
  const bytes = Number(value)
  if (!Number.isFinite(bytes) || bytes < 0) return ''
  if (bytes < 1024) return `${bytes} B`
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(bytes < 10 * 1024 ? 1 : 0)} KB`
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`
}

function UsageArtifactGallery({ artifacts, basePath }: { artifacts: UsageArtifact[]; basePath: string }) {
  const [expandedIndex, setExpandedIndex] = useState<number | null>(null)
  const countMode = artifacts.length === 1 ? 'single' : artifacts.length === 2 ? 'pair' : 'grid'
  useEffect(() => {
    if (expandedIndex === null || artifacts.length <= 1) return
    function onKeyDown(event: KeyboardEvent) {
      if (event.key === 'ArrowLeft') {
        event.preventDefault()
        setExpandedIndex(current => current === null ? null : (current - 1 + artifacts.length) % artifacts.length)
      } else if (event.key === 'ArrowRight') {
        event.preventDefault()
        setExpandedIndex(current => current === null ? null : (current + 1) % artifacts.length)
      }
    }
    window.addEventListener('keydown', onKeyDown)
    return () => window.removeEventListener('keydown', onKeyDown)
  }, [expandedIndex, artifacts.length])

  return <div className={`m2-usage-artifacts is-${countMode}`}>
    {artifacts.map((artifact, index) => (
      <ArtifactPreview
        key={artifact.id}
        artifact={artifact}
        index={index}
        total={artifacts.length}
        basePath={basePath}
        expanded={expandedIndex === index}
        onExpand={() => setExpandedIndex(index)}
        onClose={() => setExpandedIndex(null)}
        onPrevious={artifacts.length > 1 ? () => setExpandedIndex((index - 1 + artifacts.length) % artifacts.length) : undefined}
        onNext={artifacts.length > 1 ? () => setExpandedIndex((index + 1) % artifacts.length) : undefined}
      />
    ))}
  </div>
}

function ArtifactPreview({ artifact, index, total, basePath, expanded, onExpand, onClose, onPrevious, onNext }: { artifact: UsageArtifact; index: number; total: number; basePath: string; expanded: boolean; onExpand: () => void; onClose: () => void; onPrevious?: () => void; onNext?: () => void }) {
  const [zoomed, setZoomed] = useState(false)
  const supported = artifact.media_type in previewTypes
  const preview = useArtifactPreview(artifact, basePath, { rootMargin: '160px', enabled: supported })
  useEffect(() => { if (!expanded) setZoomed(false) }, [expanded])

  function download() {
    if (!preview.url) return
    const link = document.createElement('a')
    link.href = preview.url
    link.download = `image-${index + 1}-${artifact.id}.${previewTypes[artifact.media_type]}`
    document.body.append(link)
    link.click()
    link.remove()
  }

  const label = `输出图片 ${index + 1}`
  const dialogTitle = total > 1 ? `输出图片 ${index + 1} / ${total}` : label
  const metaParts = [
    artifact.width && artifact.height ? `${artifact.width} × ${artifact.height}` : '',
    previewTypes[artifact.media_type]?.toUpperCase() || artifact.media_type,
    formatBytes(artifact.size_bytes),
  ].filter(Boolean).join(' / ')
  return <article ref={preview.frame} className="m2-usage-artifact">
    <div className="m2-usage-artifact-frame">
      {total > 1 && <span className="m2-usage-artifact-index" aria-hidden="true">{index + 1}/{total}</span>}
      {preview.url ? <button type="button" className="m2-usage-artifact-open" onClick={onExpand} aria-label={`查看${label} 原图`} title="查看原图"><img src={preview.url} alt={label} /></button> :
        <div className="m2-usage-artifact-placeholder"><Image size={22} aria-hidden="true" /><span>{!preview.available ? '文件已过期或不可用' : !supported ? '暂不支持预览' : preview.error ?? (preview.loading ? '正在读取图片…' : '等待预览')}</span>{preview.error && <Button size="sm" variant="quiet" onClick={preview.retry}><RefreshCw size={14} />重试</Button>}</div>}
    </div>
    <div className="m2-usage-artifact-info"><div><strong>{label}</strong><span>{metaParts || '—'}</span></div><div className="m2-usage-artifact-actions"><Button size="sm" variant="quiet" onClick={onExpand} disabled={!preview.url} title="查看原图"><Maximize2 size={14} /></Button><Button size="sm" variant="quiet" onClick={download} disabled={!preview.url} title="下载原图"><Download size={14} /></Button></div></div>
    {preview.external ? <small className="m2-usage-note">上游链接 · 平台未保存图片</small> : <OutputStorageDetails storage={artifact.storage} className="m2-output-storage-card" />}
    <Modal open={expanded} title={dialogTitle} onClose={onClose} width="960px" layer="above-sheet" className="m2-usage-image-dialog" footer={<div className="m2-usage-image-actions">
      {onPrevious && onNext && <div className="m2-usage-image-nav"><Button size="sm" variant="quiet" onClick={onPrevious}><ChevronLeft size={14} />上一张</Button><Button size="sm" variant="quiet" onClick={onNext}>下一张<ChevronRight size={14} /></Button></div>}
      <div className="m2-usage-image-tools"><Button size="sm" variant="quiet" onClick={() => setZoomed(current => !current)}>{zoomed ? '适应窗口' : '原始尺寸'}</Button><Button size="sm" onClick={download}><Download size={14} />下载原图</Button></div>
    </div>}>
      {preview.url && <div className={`m2-usage-image-canvas${zoomed ? ' is-zoomed' : ''}`}><img src={preview.url} alt={label} /></div>}
    </Modal>
  </article>
}
