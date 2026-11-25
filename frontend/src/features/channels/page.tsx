import { useEffect, useId, useRef, useState, type FormEvent } from 'react'
import { Cable, Plus } from 'lucide-react'
import { useOperatorSession } from '@/app/session'
import { BulkActionBar, Button, ConnectionNotice, ConsolePage, EmptyState, ErrorState, LoadingState, Modal, PageHeader, SearchInput, Select, TableCheckbox, Toolbar, ViewToggle } from '@/shared/ui'
import { ChannelEditor } from './editors'
import { useChannels, type ChannelsController } from './use-channels'
import { channelPlugin, channelPluginName, channelPluginFilter, type Channel } from '@/shared/domain/channels'
import { compareProtocolPlugins } from '@/shared/domain/plugin-order'
import { pluginOptionLabel } from '@/shared/domain/plugins'
import { ChannelImageRules } from './image-rules'
import { ChannelModels } from './models'
import { ChannelWorkspace, useChannelBusy } from './workspace'
import { ChannelBasicSettings } from './basic-settings'
import { ChannelRuntimeCell, useChannelRuntimes } from '@/shared/components/channel-runtime'
import { RefreshButton } from '@/shared/components/refresh-button'
import { ResourceCard, ResourceCardGrid, ResourceDirectory, ResourceDirectoryPaginationFooter } from '@/shared/components/resource-directory'
import { ChannelActions } from './channel-actions'
import { useChannelDrag } from './use-channel-drag'
import { ChannelLatencyCell, ChannelStatisticsCell, ChannelSuccessCell, rangeLabel, useChannelStatistics } from './statistics'
import { ChannelResponseRules } from './response-rules'
import { ChannelMediaPolicy } from './media-policy'
import { ChannelControlRail, ChannelDragHandle, ChannelPluginMark, ChannelTable, channelHost } from './channel-table'
import { readCursorPageTarget } from '@/shared/cursor-pagination'
import './channels.css'
import './directory.css'

export function ChannelsPage({ onConnect }: { onConnect: () => void }) {
  const session = useOperatorSession()
  if (!session.connected || !session.tenant) return <ConsolePage className="m2-channels-page"><PageHeader title="上游渠道" /><ConnectionNotice onConnect={onConnect} /></ConsolePage>
  return <ConnectedChannels key={`${session.sessionId}:${session.tenant.id}`} />
}

function ConnectedChannels() {
  const controller = useChannels()
  const selected = controller.selected
  return <ConsolePage className="m2-channels-page m2-resource-viewport-page" layout="viewport">
    <ChannelList controller={controller} />
    <ChannelWorkspace key={selected?.id ?? 'new'} open={!!selected || !!controller.editorPanel?.open} title={selected?.name ?? '新增渠道'} description={selected ? channelPluginName(selected, controller.plugins) : '配置连接、凭据并选择上游模型。'} onClose={selected ? controller.returnToList : controller.closeEditor} onSelectTab={tab => { if (selected) controller.openChannel(selected, tab) }}>
      {selected && <div hidden={!!controller.editorPanel?.open}><ChannelDetail key={selected.id} controller={controller} active={!controller.editorPanel?.open} /></div>}
      <EditorLayer controller={controller} />
    </ChannelWorkspace>
    {controller.deleting.length > 0 && <Modal open title={controller.deleting.length === 1 ? '删除渠道' : '批量删除渠道'} busy={controller.bulkBusy} onClose={controller.cancelDeletion} footer={<div className="m2-dialog-actions"><Button onClick={controller.cancelDeletion} disabled={controller.bulkBusy}>{controller.deleteBlocked ? '返回列表核对' : '取消'}</Button><Button variant="danger" onClick={() => void controller.deleteChannels()} disabled={controller.bulkBusy || controller.deleteBlocked}>{controller.bulkBusy ? '删除中…' : '确认删除'}</Button></div>}>
      <p className="m2-dialog-copy">删除{controller.deleting.length === 1 ? `「${controller.deleting[0].name}」` : `所选 ${controller.deleting.length} 个渠道`}及其模型关联。仅由这些渠道提供的模型也会移除，历史使用日志保留。</p>
      {controller.deleteError && <ErrorState compact message={controller.deleteError} />}
    </Modal>}
  </ConsolePage>
}

function ChannelList({ controller }: { controller: ChannelsController }) {
  const selectionId = useId()
  const [tablePageIndex, setTablePageIndex] = useState(0)
  const [jumpPageInput, setJumpPageInput] = useState('1')
  const [pageJumpStatus, setPageJumpStatus] = useState('')
  const [jumping, setJumping] = useState(false)
  const jumpSequence = useRef(0)
  const resultsRef = useRef<HTMLDivElement | null>(null)
  const [viewMode, setViewMode] = useState<'list' | 'cards'>(() => {
    try { return localStorage.getItem('media2api.channels.view') === 'cards' ? 'cards' : 'list' } catch { return 'list' }
  })
  useEffect(() => {
    try { localStorage.setItem('media2api.channels.view', viewMode) } catch { /* View preference is optional. */ }
  }, [viewMode])
  const { channels, filtered, entries } = controller
  const channelPages = channels.data?.pages ?? []
  const activeTablePage = Math.min(tablePageIndex, Math.max(0, channelPages.length - 1))
  const currentPageChannels = channelPages[activeTablePage]?.data ?? []
  const visibleChannelIDs = new Set(currentPageChannels.map(channel => channel.id))
  const visibleFiltered = filtered.filter(channel => visibleChannelIDs.has(channel.id))
  // Both views represent the same page. Keeping one source here prevents the
  // card view from rendering every cursor page that happens to be cached.
  const runtime = useChannelRuntimes(currentPageChannels)
  const statistics = useChannelStatistics(visibleFiltered)
  const visibleSelectedCount = visibleFiltered.filter(channel => controller.selectedIDs.has(channel.id)).length
  const drag = useChannelDrag(visibleFiltered, controller.moveChannel)
  const protocolChannels = [...entries].sort((a, b) => compareProtocolPlugins(channelPlugin(a, controller.plugins), channelPlugin(b, controller.plugins)))
  const filters = [...new Map(protocolChannels.map(channel => {
    const value = channelPluginFilter(channel, controller.plugins)
    const plugin = channelPlugin(channel, controller.plugins)
    const label = plugin?.package_id ? pluginOptionLabel(plugin) : channelPluginName(channel, controller.plugins)
    return [value, { value, label }] as const
  })).values()]
  const hasFilters = Boolean(controller.search || controller.protocolFilter || controller.statusFilter !== 'all')
  useEffect(() => {
    jumpSequence.current += 1
    setTablePageIndex(0); setJumpPageInput('1'); setPageJumpStatus(''); setJumping(false)
    return () => { jumpSequence.current += 1 }
  }, [controller.search, controller.protocolFilter, controller.statusFilter, controller.pageSize])
  useEffect(() => { setJumpPageInput(String(activeTablePage + 1)) }, [activeTablePage])
  useEffect(() => { resultsRef.current?.querySelector('.m2-table-wrap')?.scrollTo({ top: 0 }) }, [activeTablePage])
  const goToNextTablePage = () => {
    if (activeTablePage < channelPages.length - 1) {
      setTablePageIndex(activeTablePage + 1)
      return
    }
    if (!channels.hasNextPage || channels.isFetching) return
    void channels.fetchNextPage().then(result => {
      if (!result.isFetchNextPageError) setTablePageIndex(activeTablePage + 1)
    })
  }
  const jumpToTablePage = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault()
    const requestedPage = Number(jumpPageInput)
    if (!Number.isSafeInteger(requestedPage) || requestedPage < 1 || channels.isFetching || jumping) return
    const sequence = ++jumpSequence.current
    setPageJumpStatus('')
    setJumping(true)
    try {
      const result = await readCursorPageTarget({ requestedPage, loadedPages: channelPages.length, hasMore: channels.hasNextPage, fetchNextPage: channels.fetchNextPage, isCurrent: () => sequence === jumpSequence.current })
      if (result.cancelled) return
      setTablePageIndex(result.targetPage - 1)
      setJumpPageInput(String(result.targetPage))
      setPageJumpStatus(result.statusMessage)
    } finally {
      if (sequence === jumpSequence.current) setJumping(false)
    }
  }
  const selectAll = <TableCheckbox id={selectionId} label="全选当前显示渠道" checked={visibleFiltered.length > 0 && visibleSelectedCount === visibleFiltered.length} indeterminate={visibleSelectedCount > 0 && visibleSelectedCount < visibleFiltered.length} onChange={checked => controller.toggleVisibleChannels(checked, visibleFiltered.map(channel => channel.id))} disabled={controller.bulkBusy || (channels.isPending && !channels.data) || visibleFiltered.length === 0} />
  const emptyTitle = filtered.length ? '本页没有匹配的渠道' : channels.hasNextPage ? '已加载渠道中没有匹配项' : '没有匹配的渠道'
  const emptyDescription = filtered.length ? '使用底部翻页浏览其他已加载渠道。' : channels.hasNextPage ? '可继续翻页读取，或调整筛选条件。' : entries.length ? '调整搜索词或筛选条件。' : '添加第一个上游渠道。'
  const emptyAction = !entries.length ? <Button onClick={() => controller.openEditor({ type: 'channel' })}><Plus size={14} />新增渠道</Button> : undefined
  const tableEmpty = <EmptyState icon={<Cable size={21} />} title={emptyTitle} description={emptyDescription} action={emptyAction} />
  // Keep the total when switching between list and cards even if the first
  // cursor page was cached before the count arrived. Every API page carries
  // the same count, so use the first defined value across the cached pages.
  const totalCount = !hasFilters ? channelPages.find(page => page.total_count !== undefined)?.total_count : undefined
  const tableSummary = `共 ${totalCount ?? filtered.length} 条`
  const totalPages = totalCount !== undefined
    ? Math.max(Math.ceil(totalCount / controller.pageSize), 1)
    // Cursor pagination cannot know the final page count until the API gives
    // us total_count or the last cursor page has been read. Never use the
    // number of pages currently cached as a denominator: while loading page 2
    // that would incorrectly render 2/2 instead of 2/3.
    : !channels.hasNextPage ? Math.max(channelPages.length, 1) : undefined
  const paginationProps = { pageSize: controller.pageSize, summary: tableSummary, totalPages, canGoPrevious: activeTablePage > 0, canGoNext: activeTablePage < channelPages.length - 1 || channels.hasNextPage, loading: channels.isFetching || jumping, jumpPageInput, jumpStatus: pageJumpStatus, onPageSizeChange: controller.setPageSize, onJumpPageInputChange: setJumpPageInput, onJumpPage: jumpToTablePage, onPrevious: () => setTablePageIndex(index => Math.max(0, index - 1)), onNext: goToNextTablePage }
  const paginationFooter = <ResourceDirectoryPaginationFooter {...paginationProps} />
  return <div className="m2-channel-list-workspace m2-resource-list-workspace">
    <PageHeader title="上游渠道" actions={<>
      {viewMode === 'cards' && <div className="m2-channel-select-all">
        {selectAll}
        <label htmlFor={selectionId}>全选</label>
      </div>}
      <RefreshButton aria-label="刷新" refreshing={channels.isFetching || runtime.isFetching || statistics.isFetching} onClick={controller.refreshChannels} />
      <Button variant="primary" size="sm" disabled={controller.bulkBusy} onClick={() => controller.openEditor({ type: 'channel' })}><Plus size={15} aria-hidden="true" />新增渠道</Button>
    </>} />
    <div className="m2-resource-browser">
    <ResourceDirectory className="m2-channel-directory m2-resource-directory-viewport" label="渠道列表管理" footerClassName="m2-channel-resource-footer m2-resource-footer" footer={paginationFooter}>
      <Toolbar className="m2-channel-filter-row m2-resource-filter-row">
        <div className="m2-toolbar-left m2-channel-filter-controls m2-resource-filter-controls">
          <SearchInput value={controller.search} onChange={controller.setSearch} label="筛选已加载渠道" placeholder="搜索名称、地址或插件" />
          <div className="m2-resource-filter-group">
            <Select aria-label="状态筛选" value={controller.statusFilter} onValueChange={value => controller.setStatusFilter(value === 'all' ? 'all' : value)} options={[{ value: 'all', label: '全部状态' }, { value: 'ACTIVE', label: '已启用' }, { value: 'DISABLED', label: '已停用' }]} />
            <Select aria-label="协议筛选" value={controller.protocolFilter || 'all'} onValueChange={value => controller.setProtocolFilter(value === 'all' ? '' : value)} options={[{ value: 'all', label: '全部插件' }, ...filters]} />
          </div>
          {hasFilters && <Button className="m2-channel-reset-filters" variant="quiet" size="sm" onClick={controller.resetFilters}>重置筛选</Button>}
        </div>
        <div className="m2-toolbar-right m2-channel-view-toggle"><ViewToggle value={viewMode} onChange={setViewMode} ariaLabel="渠道显示方式" /></div>
      </Toolbar>
      <p id="channel-order-help" className="sr-only">拖动左侧手柄排序，或聚焦手柄后按上下方向键移动。顺序保存在当前浏览器，刷新和编辑不会自动重排。</p>
      <span className="sr-only" role="status" aria-live="polite">{drag.announcement}</span>
      <div className="m2-channel-results m2-resource-results" ref={resultsRef}>
        {channels.isPending && !channels.data ? <LoadingState label="正在读取渠道…" /> : channels.error && !channels.data ? <ErrorState message="读取渠道失败，请检查管理服务后重试。" onRetry={controller.refreshChannels} /> : <>
        {channels.error && channels.data && <ErrorState compact message={channels.isFetchNextPageError ? '读取更多渠道失败，已加载的数据仍保留。' : '刷新渠道失败，仍显示上次读取的数据。'} onRetry={() => channels.isFetchNextPageError ? void channels.fetchNextPage() : controller.refreshChannels()} />}
        {viewMode === 'cards' ? <>
        {visibleFiltered.length === 0 ? tableEmpty : <ResourceCardGrid label="上游渠道卡片列表">
        {visibleFiltered.map(channel => <ChannelCard key={channel.id} channel={channel} controller={controller} runtime={runtime} statistics={statistics} drag={drag} canDrag={visibleFiltered.length > 1} />)}
        </ResourceCardGrid>}
        </> : visibleFiltered.length === 0 ? tableEmpty : <ChannelTable controller={controller} channels={visibleFiltered} runtime={runtime} statistics={statistics} drag={drag} selectAll={selectAll} />}
        </>}
      </div>
    </ResourceDirectory>
    </div>
    <BulkActionBar placement="floating" count={controller.selectedChannels.length} hiddenCount={controller.selectedChannels.length - visibleSelectedCount} onClear={controller.clearSelection} busy={controller.bulkBusy}>
      <Button type="button" variant="quiet" size="sm" disabled={controller.bulkBusy || Object.keys(controller.statusBusy).length > 0} onClick={() => void controller.bulkSetChannelStatus('ACTIVE')}>批量启用</Button>
      <Button type="button" variant="quiet" size="sm" disabled={controller.bulkBusy || Object.keys(controller.statusBusy).length > 0} onClick={() => void controller.bulkSetChannelStatus('DISABLED')}>批量停用</Button>
      <Button type="button" variant="danger" size="sm" disabled={controller.bulkBusy || Object.keys(controller.statusBusy).length > 0} onClick={() => controller.requestDeletion(controller.selectedChannels)}>批量删除</Button>
    </BulkActionBar>
  </div>
}

function ChannelCard({ channel, controller, runtime, statistics, drag, canDrag }: { channel: Channel; controller: ChannelsController; runtime: ReturnType<typeof useChannelRuntimes>; statistics: ReturnType<typeof useChannelStatistics>; drag: ReturnType<typeof useChannelDrag>; canDrag: boolean }) {
  const [statisticsOpen, setStatisticsOpen] = useState(false)
  const selected = controller.selectedIDs.has(channel.id)
  return <ResourceCard aria-label={channel.name} className={`m2-channel-card m2-channel-row${selected ? ' is-selected' : ''}${drag.dragging === channel.id ? ' is-dragging' : ''}`} data-channel-id={channel.id} data-drop-placement={drag.drop?.target === channel.id ? drag.drop.placement : undefined}>
    <header className="m2-channel-card-head">
      <div className="m2-channel-card-leading">
        <ChannelControlRail selectionFirst selection={<TableCheckbox label={`选择渠道 ${channel.name}`} checked={selected} disabled={controller.bulkBusy} onChange={checked => controller.toggleChannelSelection(channel.id, checked)} />} order={<ChannelDragHandle channel={channel} drag={drag} disabled={!canDrag} />} />
      </div>
      <div className="m2-channel-card-identity">
        <div className="m2-channel-card-title"><ChannelPluginMark channel={channel} plugins={controller.plugins} /><button type="button" disabled={controller.bulkBusy} title={channel.name} onClick={() => controller.openChannel(channel)}>{channel.name}</button></div>
        <div className="m2-channel-card-meta"><span className="m2-channel-protocol">{channelPluginName(channel, controller.plugins)}</span><span className="m2-channel-host" title={channel.base_url || undefined}>{channelHost(channel.base_url)}</span></div>
      </div>
      <div className="m2-channel-card-actions"><ChannelActions channel={channel} controller={controller} onOpenStatistics={() => setStatisticsOpen(true)} /></div>
    </header>
    <div className="m2-channel-card-metrics" aria-label={`${channel.name} 运行指标`}>
      <div className="m2-channel-card-metric"><span>当前并发</span><ChannelRuntimeCell channel={channel} snapshot={runtime.data?.[channel.id]} loading={runtime.isPending || runtime.isFetching} failed={runtime.isError} /></div>
      <div className="m2-channel-card-metric"><span>成功率</span><ChannelSuccessCell count={statistics.data?.[channel.id]} loading={statistics.isPending} failed={statistics.isError} /></div>
      <div className="m2-channel-card-metric"><span>上游 P95</span><ChannelLatencyCell count={statistics.data?.[channel.id]} /></div>
    </div>
    <section className="m2-channel-card-timeline" aria-label={`${channel.name} ${rangeLabel(statistics.range)}调用状态`}>
      <div className="m2-channel-card-timeline-heading"><span>调用状态</span><span>{rangeLabel(statistics.range)}</span></div>
      <ChannelStatisticsCell channel={channel} query={statistics} runtime={runtime.data?.[channel.id]} open={statisticsOpen} onOpenChange={setStatisticsOpen} />
    </section>
  </ResourceCard>
}

function ChannelDetail({ controller, active }: { controller: ChannelsController; active: boolean }) {
  const channel = controller.selected!
  const busy = useChannelBusy()
  const navigationRef = useRef<HTMLDivElement>(null)
  useEffect(() => {
    const navigation = navigationRef.current
    if (!navigation || !active) return
    const revealSelectedTab = () => {
      const selected = navigation.querySelector<HTMLButtonElement>('[aria-pressed=true]')
      if (!selected) return
      const bounds = navigation.getBoundingClientRect()
      const selectedBounds = selected.getBoundingClientRect()
      const inset = parseFloat(getComputedStyle(navigation).paddingInlineStart)
      const left = bounds.left + inset
      const right = bounds.right - inset
      navigation.scrollLeft += selectedBounds.left < left ? selectedBounds.left - left : selectedBounds.right > right ? selectedBounds.right - right : 0
    }
    revealSelectedTab()
    const observer = new ResizeObserver(revealSelectedTab)
    observer.observe(navigation)
    return () => observer.disconnect()
  }, [controller.detailTab, active])
  const [responsesVisited, setResponsesVisited] = useState(controller.detailTab === 'responses')
  useEffect(() => { if (controller.detailTab === 'responses') setResponsesVisited(true) }, [controller.detailTab])
  const [rulesVisited, setRulesVisited] = useState(controller.detailTab === 'rules')
  useEffect(() => { if (controller.detailTab === 'rules') setRulesVisited(true) }, [controller.detailTab])
  const [mediaVisited, setMediaVisited] = useState(controller.detailTab === 'media')
  useEffect(() => { if (controller.detailTab === 'media') setMediaVisited(true) }, [controller.detailTab])
  const tabs = [['connection', '基本设置'], ['models', '渠道模型'], ['media', '媒体处理'], ['rules', '请求规则'], ['responses', '错误处理']] as const
  return <section className="m2-channel-detail m2-channel-detail-table" role="region" aria-label="渠道配置">
    <div ref={navigationRef} className="m2-detail-tabs" role="group" aria-label="渠道配置内容">{tabs.map(([tab, label]) => <button key={tab} type="button" disabled={busy} aria-pressed={controller.detailTab === tab} className={controller.detailTab === tab ? 'is-active' : ''} onClick={() => controller.openChannel(channel, tab)}>{label}</button>)}</div>
    <div className="m2-channel-detail-body">
      <div hidden={controller.detailTab !== 'connection'}>
        <ChannelBasicSettings key={`basic:${channel.id}`} controller={controller} />
      </div>
      <div hidden={controller.detailTab !== 'models'}>
        <ChannelModels key={`models:${channel.id}`} channel={channel} active={active && controller.detailTab === 'models'} onManageKeys={() => controller.openChannel(channel, 'connection')} />
      </div>
      <div hidden={controller.detailTab !== 'responses'}>{responsesVisited && <ChannelResponseRules channel={channel} active={active && controller.detailTab === 'responses'} />}</div>
      <div hidden={controller.detailTab !== 'media'}>{mediaVisited && <ChannelMediaPolicy channel={channel} active={active && controller.detailTab === 'media'} />}</div>
      <div hidden={controller.detailTab !== 'rules'}>
        {rulesVisited && <ChannelImageRules key={`rules:${channel.id}`} channel={channel} active={active && controller.detailTab === 'rules'} />}
      </div>
    </div>
  </section>
}

function EditorLayer({ controller }: { controller: ChannelsController }) {
  const panel = controller.editorPanel
  useEffect(() => { if (panel && !panel.open) { const timer = window.setTimeout(() => controller.releaseEditor(panel.id), 220); return () => window.clearTimeout(timer) } }, [panel, controller])
  if (!panel) return null
  const lifecycle = { open: panel.open, onClose: controller.closeEditor }
  if (panel.state.type === 'channel') return <ChannelEditor key={panel.id} {...lifecycle} plugins={controller.plugins} requestedPlugin={panel.state.requestedPlugin} loading={controller.catalog.isPending} catalogError={!!controller.catalog.error} hasMorePlugins={!!controller.catalog.hasNextPage} loadingMore={controller.catalog.isFetchingNextPage} onLoadPlugins={() => void controller.catalog.fetchNextPage()} onRetryPlugins={() => void controller.catalog.refetch()} onSave={controller.saveChannel} />
  return null
}
