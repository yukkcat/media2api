import { useToast } from '@/shared/components/toasts'
import { useEffect, useId, useRef, useState, type FormEvent } from 'react'
import { useInfiniteQuery, useQuery, useQueryClient } from '@tanstack/react-query'
import { Boxes, Plus } from 'lucide-react'
import { useOperatorSession } from '@/app/session'
import { OperatorError } from '@/shared/api/transport'
import type { Channel } from '@/shared/domain/channels'
import { readChannel, readProviderPage } from '@/shared/api/operator-catalog'
import { Button, SearchInput, Select } from '@/shared/components/primitives'
import { ConnectionNotice, EmptyState, ErrorState, LoadingState } from '@/shared/components/feedback'
import { Modal, PageHeader, Toolbar } from '@/shared/components/structure'
import { ConsolePage } from '@/shared/components/console-page'
import { ResourceTable, ResourceTableHeader } from '@/shared/components/resource-table'
import { ResourceCardGrid, ResourceDirectory, ResourceDirectoryPaginationFooter } from '@/shared/components/resource-directory'
import { ViewToggle } from '@/shared/components/view-toggle'
import { BulkActionBar, TableCheckbox } from '@/shared/components/resource-actions'
import { RefreshButton } from '@/shared/components/refresh-button'
import { useResourceSelection } from '@/shared/use-resource-selection'
import { readCursorPageTarget } from '@/shared/cursor-pagination'
import { readList, readModelRouting, readPublicModel, type ModelRouting, type PublicModel } from '@/shared/domain/models'
import { useModelRuntimes } from '@/shared/components/model-runtime'
import { ModelEditor, writeError } from './editor'
import { ModelCard, ModelRow, type ModelDisplayProps } from './model-display'
import './page.css'

async function allPages<T>(get: (after?: string) => Promise<{ data: T[]; next_after?: string }>): Promise<T[]> {
  const rows: T[] = [], seen = new Set<string>()
  let after: string | undefined
  do {
    const page = await get(after)
    rows.push(...page.data); after = page.next_after
    if (after && seen.has(after)) throw new Error('列表分页已变化，请刷新重试。')
    if (after) seen.add(after)
  } while (after)
  return rows
}
function pageURL(path: string, after?: string, limit = 100) { return `${path}${path.includes('?') ? '&' : '?'}limit=${limit}${after ? `&after=${encodeURIComponent(after)}` : ''}` }

export function ModelsPage({ onConnect }: { onConnect: () => void }) {
  const session = useOperatorSession()
  if (!session.connected || !session.tenant) return <ConsolePage className="m2-models-page"><PageHeader title="模型管理" /><ConnectionNotice onConnect={onConnect} /></ConsolePage>
  return <ConnectedModels key={`${session.sessionId}:${session.tenant.id}`} />
}

function ConnectedModels() {
  const { api, tenant, sessionId } = useOperatorSession()
  const tenantID = tenant!.id, base = `/operator/v1/tenants/${encodeURIComponent(tenantID)}`
  const client = useQueryClient()
  const selectionId = useId()
  const [filter, setFilter] = useState('all'), [search, setSearch] = useState('')
  const [pageSize, setPageSize] = useState(20)
  const [tablePageIndex, setTablePageIndex] = useState(0)
  const [jumpPageInput, setJumpPageInput] = useState('1')
  const [pageJumpStatus, setPageJumpStatus] = useState('')
  const [jumping, setJumping] = useState(false)
  const jumpSequence = useRef(0)
  const resultsRef = useRef<HTMLDivElement | null>(null)
  const [viewMode, setViewMode] = useState<'list' | 'cards'>(() => {
    try { return localStorage.getItem('media2api.models.view') === 'cards' ? 'cards' : 'list' } catch { return 'list' }
  })
  const [editor, setEditor] = useState<{ entry?: ModelRouting; channels: Channel[]; entries: ModelRouting[] } | null>(null)
  const [deleting, setDeleting] = useState<PublicModel | null>(null), [busy, setBusy] = useState<string | null>(null)
  const [deleteError, setDeleteError] = useState(''), [deleteBlocked, setDeleteBlocked] = useState(false)
  const [batchBusy, setBatchBusy] = useState(false)
  const [refreshing, setRefreshing] = useState(false)
  const batchRunning = useRef(false)
  useEffect(() => {
    try { localStorage.setItem('media2api.models.view', viewMode) } catch { /* View preference is optional. */ }
  }, [viewMode])
  const scope = useRef<AbortController | null>(null)
  useEffect(() => { const controller = new AbortController(); scope.current = controller; return () => controller.abort() }, [])
  const notify = useToast()
  const routingQuery = useInfiniteQuery({
    queryKey: ['model-routing', sessionId, tenantID, pageSize],
    initialPageParam: undefined as string | undefined,
    queryFn: ({ pageParam, signal }) => api!.get<unknown>(pageURL(`${base}/model-routing`, pageParam, pageSize), signal).then(value => readList(value, item => readModelRouting(item, tenantID))),
    getNextPageParam: page => page.next_after || undefined,
    retry: false,
    staleTime: Infinity,
    refetchOnWindowFocus: false,
  })
  const channelsQuery = useQuery({ queryKey: ['model-channels', sessionId, tenantID], queryFn: ({ signal }) => allPages(after => api!.get<unknown>(pageURL(`${base}/channels`, after), signal).then(value => readList(value, item => readChannel(item, tenantID)))), retry: false, staleTime: Infinity, refetchOnWindowFocus: false })
  const plugins = useQuery({ queryKey: ['model-provider-icons', sessionId], queryFn: ({ signal }) => allPages(after => api!.get<unknown>(pageURL('/operator/v1/plugins?kind=provider', after), signal).then(readProviderPage)), retry: false, refetchOnWindowFocus: false })
  async function refresh() {
    // The model screen owns routing + channel snapshots and its runtime
    // counters. Refreshing unrelated pages makes the console feel busy and
    // causes avoidable requests in the background.
    await Promise.all([
      client.invalidateQueries({ queryKey: ['model-routing', sessionId, tenantID] }, { throwOnError: true }),
      client.invalidateQueries({ queryKey: ['model-channels', sessionId, tenantID] }, { throwOnError: true }),
      client.invalidateQueries({ queryKey: ['model-runtime', sessionId, tenantID] }, { throwOnError: true }),
    ])
  }
  async function saved(message: string) {
    notify({ message, tone: 'success' })
    try { await refresh() } catch { notify({ message: `${message} 列表刷新失败，请点击刷新核对。`, tone: 'error' }) }
  }
  async function refreshManually() {
    if (refreshing || routingQuery.isFetching || busy || batchBusy) return
    setRefreshing(true)
    try { await refresh() }
    catch { notify({ message: '刷新失败，仍显示最近一次读取的数据，请稍后重试。', tone: 'error' }) }
    finally { setRefreshing(false) }
  }
  async function toggle(model: PublicModel, enabled: boolean) {
    if (busy || batchRunning.current) return
    setBusy(model.id)
    try {
      readPublicModel(await api!.post(`${base}/public-models/${model.id}/status`, { expected_updated_at: model.updated_at, status: enabled ? 'ACTIVE' : 'DISABLED' }), tenantID, true)
      await saved(enabled ? '模型已启用。' : '模型已停用。')
    } catch (error) { notify({ message: writeError(error), tone: 'error' }); void routingQuery.refetch() }
    finally { setBusy(null) }
  }
  async function remove() {
    if (!deleting || busy || deleteBlocked) return
    setBusy(deleting.id); setDeleteError('')
    try {
      const result = await api!.post<{ deleted: boolean }>(`${base}/public-models/${deleting.id}/delete`, { expected_updated_at: deleting.updated_at })
      if (result?.deleted !== true) throw new OperatorError(200, 'invalid_response', '删除结果未知，请刷新核对。', null, null, true)
      setDeleting(null); await saved('模型已删除。')
    } catch (error) { setDeleteError(writeError(error)); setDeleteBlocked(error instanceof OperatorError && (error.outcomeUnknown || error.status === 409)) }
    finally { setBusy(null) }
  }
  const modelPages = routingQuery.data?.pages ?? []
  const entries = modelPages.flatMap(page => page.data)
  const channels = channelsQuery.data ?? []
  const names = new Map(channels.map(channel => [channel.id, channel]))
  const matches = ({ model, routes }: ModelRouting, nextFilter: string, nextSearch: string) => (nextFilter === 'all' || model.status === nextFilter) && `${model.public_id} ${routes.map(route => `${route.upstream_model_id} ${names.get(route.channel_id)?.name ?? ''}`).join(' ')}`.toLocaleLowerCase().includes(nextSearch.trim().toLocaleLowerCase())
  const visible = entries.filter(entry => matches(entry, filter, search))
  const firstMatchingPage = (nextFilter: string, nextSearch: string) => {
    const matchingIDs = new Set(entries.filter(entry => matches(entry, nextFilter, nextSearch)).map(entry => entry.model.id))
    const index = modelPages.findIndex(page => page.data.some(entry => matchingIDs.has(entry.model.id)))
    return index >= 0 ? index : 0
  }
  const hasFilters = Boolean(search || filter !== 'all')
  const activeTablePage = Math.min(tablePageIndex, Math.max(0, modelPages.length - 1))
  const visibleModelIDs = new Set(modelPages[activeTablePage]?.data.map(entry => entry.model.id) ?? [])
  const visiblePage = visible.filter(entry => visibleModelIDs.has(entry.model.id))
  const runtime = useModelRuntimes(visiblePage.map(entry => entry.model.id))
  useEffect(() => {
    jumpSequence.current += 1
    setJumpPageInput('1')
    setPageJumpStatus('')
    setJumping(false)
    return () => { jumpSequence.current += 1 }
  }, [filter, search, pageSize])
  useEffect(() => { setTablePageIndex(0) }, [pageSize])
  useEffect(() => { setJumpPageInput(String(activeTablePage + 1)) }, [activeTablePage])
  useEffect(() => { resultsRef.current?.querySelector('.m2-table-wrap')?.scrollTo({ top: 0 }) }, [activeTablePage])
  const selection = useResourceSelection(entries.map(entry => entry.model.id), visiblePage.map(entry => entry.model.id))
  async function bulkStatus(status: 'ACTIVE' | 'DISABLED') {
    if (batchRunning.current || busy) return
    batchRunning.current = true; setBatchBusy(true)
    const signal = scope.current!.signal
    const targets = entries.filter(({ model }) => selection.selectedIDs.has(model.id) && model.status !== status)
    const failed: string[] = []
    try {
      for (const { model } of targets) {
        if (signal.aborted) return
        try {
          const result = readPublicModel(await api!.post(`${base}/public-models/${model.id}/status`, { expected_updated_at: model.updated_at, status }, signal), tenantID, true)
          if (result.id !== model.id || result.status !== status) throw new Error('更新结果不匹配')
        } catch { failed.push(model.id) }
      }
      if (signal.aborted) return
      selection.retain(failed)
      notify({ message: failed.length ? `${targets.length - failed.length} 个模型已更新，${failed.length} 个失败，已保留选择。` : targets.length ? `已${status === 'ACTIVE' ? '启用' : '停用'} ${targets.length} 个模型。` : '所选模型已经是目标状态。', tone: failed.length ? 'error' : 'success' })
      try { await refresh() } catch { notify({ message: '列表刷新失败，请手动刷新核对。', tone: 'error' }) }
    } finally { batchRunning.current = false; setBatchBusy(false) }
  }
  const selectAll = <TableCheckbox id={selectionId} label="选择当前筛选结果" checked={selection.all} indeterminate={selection.some} onChange={selection.toggleVisible} disabled={batchBusy || visiblePage.length === 0} />
  const configLoading = routingQuery.isFetching || channelsQuery.isFetching
  const itemProps = visiblePage.map(entry => {
    const props: ModelDisplayProps = {
      entry, channels: names, plugins: plugins.data ?? [], concurrency: runtime.data?.[entry.model.id]?.current_concurrency, runtimeFailed: !!runtime.error,
      selected: selection.selectedIDs.has(entry.model.id), selectionDisabled: batchBusy, disabled: !!busy || batchBusy || configLoading, busy: busy === entry.model.id,
      onSelect: checked => selection.toggle(entry.model.id, checked),
      onEdit: () => setEditor({ entry, channels: [...channels], entries: [...entries] }),
      onDelete: () => { setDeleting(entry.model); setDeleteError(''); setDeleteBlocked(false) },
      onStatusChange: value => void toggle(entry.model, value),
    }
    return props
  })
  const items = itemProps.map(props => <ModelRow key={props.entry.model.id} {...props} />)
  const emptyTitle = visible.length ? '本页没有匹配的模型' : routingQuery.hasNextPage ? '已加载模型中没有匹配项' : entries.length ? '没有匹配的模型' : '还没有模型'
  const emptyDescription = visible.length ? '使用底部翻页浏览其他已加载模型。' : routingQuery.hasNextPage ? '可继续翻页读取，或调整筛选条件。' : entries.length ? '调整搜索词或筛选条件。' : '添加第一个模型。'
  const selectAllCards = <div className="m2-model-select-all">{selectAll}<label htmlFor={selectionId}>全选</label></div>
  const goToNextTablePage = () => {
    if (activeTablePage < modelPages.length - 1) { setTablePageIndex(activeTablePage + 1); return }
    if (!routingQuery.hasNextPage || routingQuery.isFetching) return
    void routingQuery.fetchNextPage().then(result => { if (!result.isFetchNextPageError) setTablePageIndex(activeTablePage + 1) })
  }
  const totalPages = !routingQuery.hasNextPage ? Math.max(modelPages.length, 1) : undefined
  const jumpToTablePage = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault()
    const requestedPage = Number(jumpPageInput)
    if (!Number.isSafeInteger(requestedPage) || requestedPage < 1 || routingQuery.isFetching || jumping) return
    const sequence = ++jumpSequence.current
    setPageJumpStatus('')
    setJumping(true)
    try {
      const result = await readCursorPageTarget({ requestedPage, loadedPages: modelPages.length, hasMore: routingQuery.hasNextPage, fetchNextPage: routingQuery.fetchNextPage, isCurrent: () => sequence === jumpSequence.current })
      if (result.cancelled) return
      setTablePageIndex(result.targetPage - 1)
      setJumpPageInput(String(result.targetPage))
      setPageJumpStatus(result.statusMessage)
    } finally {
      if (sequence === jumpSequence.current) setJumping(false)
    }
  }
  const paginationFooter = <ResourceDirectoryPaginationFooter pageSize={pageSize} summary={`共 ${visible.length} 条`} totalPages={totalPages} canGoPrevious={activeTablePage > 0} canGoNext={activeTablePage < modelPages.length - 1 || !!routingQuery.hasNextPage} loading={routingQuery.isFetching || jumping} jumpPageInput={jumpPageInput} jumpStatus={pageJumpStatus} onPageSizeChange={setPageSize} onJumpPageInputChange={setJumpPageInput} onJumpPage={jumpToTablePage} onPrevious={() => setTablePageIndex(index => Math.max(0, index - 1))} onNext={goToNextTablePage} />
  const queryPending = routingQuery.isPending || channelsQuery.isPending
  const queryError = routingQuery.error ?? channelsQuery.error
  const fatalError = (routingQuery.error && !routingQuery.data) || (channelsQuery.error && !channelsQuery.data)
  return <ConsolePage className="m2-models-page m2-resource-viewport-page" layout="viewport">
    <div className="m2-resource-list-workspace">
    <PageHeader title="模型管理" actions={<>
      {viewMode === 'cards' && selectAllCards}
      <RefreshButton refreshing={refreshing || configLoading} onClick={() => void refreshManually()} disabled={!!busy || batchBusy} /><Button variant="primary" size="sm" onClick={() => setEditor({ channels: [...channels], entries: [...entries] })} disabled={!channelsQuery.data || configLoading || !!busy || batchBusy}><Plus size={15} />添加模型</Button>
    </>} />
    <div className="m2-resource-browser">
    <ResourceDirectory className="m2-model-directory m2-resource-directory-viewport" label="模型列表管理" footerClassName="m2-model-resource-footer m2-resource-footer" footer={(routingQuery.data || channelsQuery.data) && paginationFooter}>
    <Toolbar className="m2-model-filter-row m2-resource-filter-row"><div className="m2-toolbar-left m2-model-filter-controls m2-resource-filter-controls"><SearchInput label="搜索模型" placeholder="搜索模型或渠道" value={search} onChange={value => { setSearch(value); setTablePageIndex(firstMatchingPage(filter, value)) }} /><Select aria-label="状态筛选" value={filter} onValueChange={value => { setFilter(value); setTablePageIndex(firstMatchingPage(value, search)) }} options={[{ value: 'all', label: '全部状态' }, { value: 'ACTIVE', label: '已启用' }, { value: 'DISABLED', label: '已停用' }]} />{hasFilters && <Button className="m2-model-reset-filters" variant="quiet" size="sm" onClick={() => { setSearch(''); setFilter('all'); setTablePageIndex(0) }}>重置筛选</Button>}</div><div className="m2-toolbar-right m2-channel-view-toggle"><ViewToggle value={viewMode} onChange={setViewMode} ariaLabel="模型视图" /></div></Toolbar>
    <div className="m2-model-results m2-resource-results" ref={resultsRef}>{queryPending ? <LoadingState label="正在读取模型…" /> : fatalError ? <ErrorState message={queryError instanceof Error ? queryError.message : '读取模型失败。'} onRetry={() => { void routingQuery.refetch(); void channelsQuery.refetch() }} /> : <>{routingQuery.error && routingQuery.data && <ErrorState compact message="读取更多模型失败，已加载的数据仍保留。" onRetry={() => void routingQuery.fetchNextPage()} />}{!visiblePage.length ? <EmptyState icon={<Boxes size={21} />} title={emptyTitle} description={emptyDescription} action={!entries.length ? <Button onClick={() => setEditor({ channels: [...channels], entries: [...entries] })}><Plus size={14} />添加模型</Button> : undefined} /> : viewMode === 'cards' ? <ResourceCardGrid className="m2-model-grid" label="模型卡片列表">{itemProps.map(props => <ModelCard key={props.entry.model.id} {...props} />)}</ResourceCardGrid> : <ResourceTable label="模型管理列表" className="m2-resource-directory-table m2-model-table m2-resource-table">
      <colgroup><col className="m2-model-select-col" /><col className="m2-model-name-col" /><col className="m2-model-channels-col" /><col className="m2-model-runtime-col" /><col className="m2-model-actions-col" /></colgroup>
      <ResourceTableHeader cells={[{ key: 'select', className: 'm2-resource-select-cell m2-model-select-cell', label: selectAll }, { key: 'name', label: '模型名称' }, { key: 'channels', label: '关联渠道' }, { key: 'runtime', label: '执行中' }, { key: 'actions', className: 'm2-resource-actions-cell', label: '操作' }]} />
      <tbody>{items}</tbody>
    </ResourceTable>}</>}</div>
    </ResourceDirectory>
    </div>
    </div>
    <BulkActionBar placement="floating" count={selection.count} hiddenCount={selection.hiddenCount} onClear={selection.clear} busy={batchBusy}>
      <Button variant="quiet" size="sm" disabled={batchBusy || !!busy} onClick={() => void bulkStatus('ACTIVE')}>批量启用</Button>
      <Button variant="quiet" size="sm" disabled={batchBusy || !!busy} onClick={() => void bulkStatus('DISABLED')}>批量停用</Button>
    </BulkActionBar>
    {editor && <ModelEditor key={editor.entry?.model.id ?? 'new-model'} entry={editor.entry} channels={editor.channels} entries={editor.entries} plugins={plugins.data ?? []} onClose={() => setEditor(null)} onSaved={() => { setEditor(null); void saved('模型已保存。') }} />}
    {deleting && <Modal open title="删除模型" busy={!!busy} onClose={() => setDeleting(null)} footer={<div className="m2-dialog-actions"><Button onClick={() => setDeleting(null)} disabled={!!busy || batchBusy}>取消</Button><Button variant="danger" onClick={() => void remove()} disabled={!!busy || deleteBlocked}>{busy ? '删除中…' : '删除模型'}</Button></div>}><p className="m2-dialog-copy">删除「{deleting.public_id}」及其渠道关联，API Key 将不能再调用这个模型。已受理的任务和历史日志会保留。</p>{deleteError && <ErrorState message={deleteError} compact />}</Modal>}
  </ConsolePage>
}
