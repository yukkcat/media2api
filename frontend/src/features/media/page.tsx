import { useEffect, useMemo, useRef, useState } from 'react'
import { useInfiniteQuery, useQueryClient } from '@tanstack/react-query'
import { Download, ExternalLink, Image as ImageIcon, Maximize2, RefreshCw, Trash2 } from 'lucide-react'
import { Link, useNavigate } from 'react-router-dom'
import { useOperatorSession } from '@/app/session'
import { Button, ConnectionNotice, EmptyState, ErrorState, LoadingState, Modal, SearchInput, Toolbar } from '@/shared/ui'
import { OverflowDetails } from '@/shared/components/overflow-details'
import { RefreshButton } from '@/shared/components/refresh-button'
import { BulkActionBar, ResourceRowActions, TableCheckbox } from '@/shared/components/resource-actions'
import { ResourceDirectoryPage, ResourceDirectoryPaginationFooter } from '@/shared/components/resource-directory'
import { ResourceTable, ResourceTableHeader } from '@/shared/components/resource-table'
import { ViewToggle, type ViewToggleValue } from '@/shared/components/view-toggle'
import { formatUsageDate, operationLabel, readUsagePage, type UsageArtifact, type UsageJob } from '@/shared/domain/usage'
import { OutputStorageDetails } from '@/shared/components/output-storage-details'
import { useResourcePagination } from '@/shared/use-resource-pagination'
import { useArtifactPreview } from '@/shared/use-artifact-preview'
import { useToast } from '@/shared/components/toasts'
import './page.css'

const imageTypes: Record<string, string> = { 'image/png': 'png', 'image/jpeg': 'jpg', 'image/webp': 'webp', 'image/gif': 'gif', 'image/svg+xml': 'svg' }

type MediaPreview = { artifact: UsageArtifact; index: number; url: string }
type MediaArtifactIdentity = { job_id: string; artifact_id: string }
type MediaGalleryItem = { kind: 'artifact'; job: UsageJob; artifact: UsageArtifact; index: number }

const mediaColumnMinWidth = 280
const mediaColumnGap = 12

function arrangeMediaColumns(items: MediaGalleryItem[], count: number, width: number) {
  const columnCount = Math.min(items.length, Math.max(1, count))
  const columns = Array.from({ length: columnCount }, () => [] as MediaGalleryItem[])
  const heights = Array.from({ length: columnCount }, () => 0)
  const itemWidth = Math.max(1, (width - mediaColumnGap * (columnCount - 1)) / columnCount)

  for (const item of items) {
    const column = heights.indexOf(Math.min(...heights))
    columns[column].push(item)
    const ratio = item.artifact.width && item.artifact.height ? item.artifact.width / item.artifact.height : 4 / 3
    heights[column] += itemWidth / ratio + 155
  }

  return columns
}

export function MediaPage({ onConnect }: { onConnect: () => void }) {
  const session = useOperatorSession()
  if (!session.connected || !session.tenant) return <ResourceDirectoryPage title="媒体文件" label="媒体文件管理" className="m2-media-page"><ConnectionNotice onConnect={onConnect} /></ResourceDirectoryPage>
  return <ConnectedMedia key={`${session.sessionId}/${session.tenant.id}`} />
}

function ConnectedMedia() {
  const { api, tenant, sessionId } = useOperatorSession()
  const queryClient = useQueryClient()
  const notify = useToast()
  const tenantID = tenant!.id
  const base = `/operator/v1/tenants/${encodeURIComponent(tenantID)}/jobs`
  const deletePath = `/operator/v1/tenants/${encodeURIComponent(tenantID)}/artifacts/delete`
  const [pageSize, setPageSize] = useState(20)
  const [search, setSearch] = useState('')
  const [debouncedSearch, setDebouncedSearch] = useState('')
  const [viewMode, setViewMode] = useState<ViewToggleValue>(() => {
    try { return localStorage.getItem('media2api.media.view') === 'list' ? 'list' : 'cards' } catch { return 'cards' }
  })
  const [preview, setPreview] = useState<MediaPreview | null>(null)
  const [selectedIDs, setSelectedIDs] = useState<Set<string>>(() => new Set())
  const [deleteRequest, setDeleteRequest] = useState<MediaArtifactIdentity[] | null>(null)
  const [deleteBusy, setDeleteBusy] = useState(false)
  const [deleteError, setDeleteError] = useState('')
  const [galleryElement, setGalleryElement] = useState<HTMLDivElement | null>(null)
  const [galleryWidth, setGalleryWidth] = useState(0)
  const resultsRef = useRef<HTMLDivElement>(null)
  useEffect(() => { const timer = window.setTimeout(() => setDebouncedSearch(search.trim()), 250); return () => window.clearTimeout(timer) }, [search])
  useEffect(() => {
    try { localStorage.setItem('media2api.media.view', viewMode) } catch { /* View preference is optional. */ }
  }, [viewMode])
  const query = useInfiniteQuery({
    queryKey: ['media-jobs', sessionId, tenantID, debouncedSearch, pageSize],
    initialPageParam: undefined as string | undefined,
    queryFn: async ({ pageParam, signal }) => {
      const params = new URLSearchParams({ limit: String(pageSize), status: 'SUCCEEDED', include_artifacts: 'true', include_hidden: 'true', managed_images_only: 'true' })
      if (debouncedSearch) params.set('search', debouncedSearch)
      if (pageParam) params.set('after', pageParam)
      const page = readUsagePage(await api!.get<unknown>(`${base}?${params}`, signal), tenantID)
      if (page.data.some(job => job.artifacts === undefined)) throw new Error('媒体文件列表不完整，请刷新重试。')
      return page
    },
    getNextPageParam: page => page.next_after || undefined,
    staleTime: 15_000,
    refetchOnWindowFocus: false,
    retry: false,
  })
  const pagination = useResourcePagination({
    pageSize, onPageSizeChange: setPageSize,
    loadedPages: query.data?.pages.length ?? 0,
    hasMore: query.hasNextPage, loading: query.isFetching,
    fetchNextPage: query.fetchNextPage, resetKey: debouncedSearch,
  })
  const jobs = useMemo(() => {
    const rows = query.data?.pages[pagination.pageIndex]?.data ?? []
    return [...new Map(rows.filter(item => item.media_kind.toLowerCase() === 'image').map(item => [item.id, item])).values()]
  }, [query.data, pagination.pageIndex])
  const galleryItems = useMemo<MediaGalleryItem[]>(() => jobs.flatMap(job =>
    (job.artifacts ?? []).flatMap((artifact, index) => artifact.media_type in imageTypes
      ? [{ kind: 'artifact' as const, job, artifact, index }]
      : []),
  ), [jobs])
  const imageCount = galleryItems.filter(item => item.kind === 'artifact').length
  const selectableItems = galleryItems.flatMap(item => item.kind === 'artifact' && canRemoveMediaArtifact(item.artifact) ? [item] : [])
  const selectableIDs = selectableItems.map(item => item.artifact.id)
  const visibleSelectedIDs = new Set([...selectedIDs].filter(id => selectableIDs.includes(id)))
  const selectedCount = visibleSelectedIDs.size
  const selectionAll = selectableIDs.length > 0 && selectableIDs.length <= 100 && selectedCount === selectableIDs.length
  const selectionSome = selectedCount > 0 && !selectionAll
  const galleryColumnCount = Math.max(1, Math.floor((galleryWidth + mediaColumnGap) / (mediaColumnMinWidth + mediaColumnGap)))
  const galleryColumns = useMemo(() => arrangeMediaColumns(galleryItems, galleryColumnCount, galleryWidth), [galleryItems, galleryColumnCount, galleryWidth])
  useEffect(() => {
    if (!galleryElement) return
    const updateWidth = () => setGalleryWidth(galleryElement.getBoundingClientRect().width)
    updateWidth()
    const observer = new ResizeObserver(updateWidth)
    observer.observe(galleryElement)
    return () => observer.disconnect()
  }, [galleryElement])
  useEffect(() => {
    setPreview(null)
    resultsRef.current?.querySelector('.m2-media-scroll, .m2-table-wrap')?.scrollTo({ top: 0 })
  }, [pagination.pageIndex, pageSize, debouncedSearch, viewMode])
  useEffect(() => { setSelectedIDs(new Set()) }, [pagination.pageIndex, pageSize, debouncedSearch])

  function toggleSelected(id: string, checked: boolean) {
    setSelectedIDs(current => {
      const next = new Set(current)
      if (checked && next.size < 100) next.add(id)
      else if (!checked) next.delete(id)
      return next
    })
  }

  function toggleVisible(checked: boolean) {
    setSelectedIDs(current => {
      const next = new Set(current)
      if (checked) {
        for (const id of selectableIDs) {
          if (!next.has(id) && next.size >= 100) break
          next.add(id)
        }
      } else for (const id of selectableIDs) next.delete(id)
      return next
    })
  }

  async function deleteSelected() {
    if (!deleteRequest?.length || deleteBusy) return
    setDeleteBusy(true)
    setDeleteError('')
    try {
      const result = await api!.post<{ removed: number }>(deletePath, { artifacts: deleteRequest })
      const removed = typeof result?.removed === 'number' ? result.removed : deleteRequest.length
      setSelectedIDs(new Set())
      setDeleteRequest(null)
      notify({ message: `已从媒体页移除 ${removed} 张图片，文件将后台清理。`, tone: 'success' })
      await queryClient.invalidateQueries({ queryKey: ['media-jobs', sessionId, tenantID] })
    } catch (error) {
      setDeleteError(error instanceof Error ? error.message : '删除图片失败，请重试。')
    } finally { setDeleteBusy(false) }
  }

  const toolbar = <Toolbar className="m2-resource-filter-row">
    <div className="m2-toolbar-left m2-resource-filter-controls">
      <SearchInput label="搜索媒体文件" placeholder="搜索模型、任务或请求" value={search} onChange={setSearch} />
      {search && <Button variant="quiet" size="sm" onClick={() => setSearch('')}>重置筛选</Button>}
      {viewMode === 'cards' && selectableIDs.length > 0 && <div className="m2-media-select-page"><TableCheckbox label="选择本页图片" checked={selectionAll} indeterminate={selectionSome} onChange={toggleVisible} disabled={deleteBusy} /><span>选择本页图片{selectableIDs.length > 100 ? '（最多 100 张）' : ''}</span></div>}
    </div>
    <div className="m2-toolbar-right"><ViewToggle value={viewMode} onChange={setViewMode} ariaLabel="媒体显示方式" /></div>
  </Toolbar>
  const footer = <ResourceDirectoryPaginationFooter {...pagination.footerProps} summary={`本页 ${jobs.length} 任务 · ${imageCount} 图`} />
  const renderGalleryItem = (item: MediaGalleryItem) => <MediaArtifact key={item.artifact.id} job={item.job} artifact={item.artifact} index={item.index} basePath={`${base}/${item.job.id}`} view={viewMode} onOpen={setPreview} selected={visibleSelectedIDs.has(item.artifact.id)} selectable={canRemoveMediaArtifact(item.artifact)} selectionLimitReached={selectedCount >= 100 && !visibleSelectedIDs.has(item.artifact.id)} onSelect={checked => toggleSelected(item.artifact.id, checked)} />
  const items = galleryItems.map(renderGalleryItem)
  return <ResourceDirectoryPage title="媒体文件" label="媒体文件管理" className="m2-media-page" resultsRef={resultsRef}
    actions={<RefreshButton refreshing={query.isFetching} onClick={() => void query.refetch()} />}
    toolbar={toolbar} footer={footer}
    overlays={<>
      <BulkActionBar placement="floating" count={selectedCount} onClear={() => setSelectedIDs(new Set())} busy={deleteBusy}>
        <Button variant="danger" size="sm" disabled={deleteBusy} onClick={() => { setDeleteError(''); setDeleteRequest(selectableItems.filter(item => visibleSelectedIDs.has(item.artifact.id)).map(item => ({ job_id: item.job.id, artifact_id: item.artifact.id }))) }}><Trash2 size={14} />移除图片</Button>
      </BulkActionBar>
      {preview && <MediaPreviewModal preview={preview} onClose={() => setPreview(null)} />}
      {deleteRequest && <Modal open title={deleteRequest.length > 1 ? `移除 ${deleteRequest.length} 张图片？` : '移除这张图片？'} description="图片文件会进入后台清理，任务记录和其他图片会保留。" busy={deleteBusy} onClose={() => { if (!deleteBusy) { setDeleteRequest(null); setDeleteError('') } }} footer={<div className="m2-dialog-actions"><Button variant="quiet" size="sm" disabled={deleteBusy} onClick={() => { setDeleteRequest(null); setDeleteError('') }}>取消</Button><Button variant="danger" size="sm" disabled={deleteBusy} onClick={() => void deleteSelected()}>{deleteBusy ? '提交中…' : deleteError ? '重试移除' : '确认移除'}</Button></div>}>
        {deleteError && <ErrorState compact message={deleteError} />}
      </Modal>}
    </>}>
    {query.isPending ? <LoadingState label="正在读取媒体文件…" /> : query.error && !query.data ? <ErrorState message={query.error instanceof Error ? query.error.message : '读取媒体文件失败。'} onRetry={() => void query.refetch()} /> : <>
      {query.error && query.data && <ErrorState compact message={query.isFetchNextPageError ? '读取更多媒体文件失败，已加载的内容仍保留。' : '刷新媒体文件失败，仍显示上次读取的内容。'} onRetry={() => query.isFetchNextPageError ? void query.fetchNextPage() : void query.refetch()} />}
      {galleryItems.length === 0 ? <EmptyState icon={<ImageIcon size={21} />} title={debouncedSearch ? '没有匹配的媒体文件' : query.hasNextPage || pagination.pageIndex > 0 ? '本页没有图片文件' : '还没有媒体文件'} description={debouncedSearch ? '调整搜索词后重试。' : query.hasNextPage ? '使用底部分页继续查看其他任务。' : '完成一次媒体生成后，已保留的文件会出现在这里。'} />
        : viewMode === 'cards' ? <div ref={setGalleryElement} className="m2-media-scroll"><div className="m2-media-grid" style={{ gridTemplateColumns: `repeat(${Math.max(1, galleryColumns.length)}, minmax(0, 1fr))` }}>{galleryColumns.map((column, index) => <div className="m2-media-column" key={index}>{column.map(renderGalleryItem)}</div>)}</div></div>
          : <ResourceTable label="媒体文件列表" className="m2-resource-directory-table m2-media-table">
            <colgroup><col className="m2-media-select-col" /><col className="m2-media-preview-col" /><col className="m2-media-model-col" /><col className="m2-media-dimensions-col" /><col className="m2-media-time-col" /><col className="m2-media-storage-col" /><col className="m2-media-actions-col" /></colgroup>
            <ResourceTableHeader cells={[{ key: 'select', className: 'm2-resource-select-cell', label: <TableCheckbox label="选择本页图片" checked={selectionAll} indeterminate={selectionSome} onChange={toggleVisible} disabled={!selectableIDs.length || deleteBusy} /> }, { key: 'preview', label: '预览' }, { key: 'model', label: '模型 / 结果' }, { key: 'dimensions', label: '尺寸' }, { key: 'time', label: '生成时间' }, { key: 'storage', label: '保存状态' }, { key: 'actions', label: '操作', className: 'm2-resource-actions-cell' }]} />
            <tbody>{items}</tbody>
          </ResourceTable>}
    </>}
  </ResourceDirectoryPage>
}

function MediaJobIdentity({ job, index, compact = false }: { job: UsageJob; index?: number; compact?: boolean }) {
  const result = `已生成 ${job.output_count} / 目标 ${job.expected_outputs}${index === undefined ? '' : ` · 第 ${index + 1} 张`}`
  const meta = <div className="m2-media-job-meta"><span>{operationLabel(job.operation)}</span><span aria-hidden="true"> · </span><span>{result}</span></div>
  return <div className="m2-media-job-identity"><OverflowDetails label={job.model}><strong>{job.model}</strong></OverflowDetails>{compact ? <OverflowDetails label={`${operationLabel(job.operation)} · ${result}`}>{meta}</OverflowDetails> : meta}</div>
}

function MediaJobLink({ job }: { job: UsageJob }) {
  return <Link className="m2-media-job-link" to={`/usage?job=${encodeURIComponent(job.id)}`} aria-label="查看使用日志" title="查看使用日志">查看请求 <ExternalLink size={13} /></Link>
}


function MediaJobHeader({ job, index }: { job: UsageJob; index?: number }) {
  return <div className="m2-media-job-head"><div><MediaJobIdentity job={job} index={index} /><time className="m2-media-created" dateTime={job.created_at}>{formatUsageDate(job.created_at)}</time></div><MediaJobLink job={job} /></div>
}

function canRemoveMediaArtifact(artifact: UsageArtifact) {
  if (!(artifact.media_type in imageTypes)) return false
  if (artifact.content_status === 'EXTERNAL' && artifact.retention_status === 'UNMANAGED') return artifact.storage_location === 'NONE'
  return artifact.content_status === 'AVAILABLE' && artifact.retention_status === 'RETAINED'
    && (artifact.storage_location === 'LOCAL' || artifact.storage_location === 'OBJECT')
    && (!artifact.storage || Date.parse(artifact.storage.expires_at) > Date.now())
}

function saveMedia({ artifact, index, url }: MediaPreview) {
  const link = document.createElement('a')
  link.href = url; link.download = `media-${index + 1}-${artifact.id}.${imageTypes[artifact.media_type] ?? 'bin'}`
  document.body.append(link); link.click(); link.remove()
}

function useMediaPreview(artifact: UsageArtifact, basePath: string) {
  return useArtifactPreview(artifact, basePath)
}

function MediaArtifact({ job, artifact, index, basePath, view, onOpen, selected, selectable, selectionLimitReached, onSelect }: { job: UsageJob; artifact: UsageArtifact; index: number; basePath: string; view: ViewToggleValue; onOpen: (preview: MediaPreview) => void; selected: boolean; selectable: boolean; selectionLimitReached: boolean; onSelect: (checked: boolean) => void }) {
  const preview = useMediaPreview(artifact, basePath)
  const navigate = useNavigate()
  const open = () => { if (preview.url) onOpen({ artifact, index, url: preview.url }) }
  const save = () => { if (preview.url) saveMedia({ artifact, index, url: preview.url }) }
  const frame = <div className="m2-media-frame" ref={preview.frame} style={view === 'cards' && artifact.width && artifact.height ? { aspectRatio: `${artifact.width} / ${artifact.height}` } : undefined}>{preview.url ? <button type="button" className="m2-media-preview" onClick={open} aria-label={`查看生成媒体文件 ${index + 1}`}><img src={preview.url} alt={`生成媒体文件 ${index + 1}`} /></button> : <div className="m2-media-placeholder">{(view === 'cards' || !preview.error) && <ImageIcon size={view === 'cards' ? 24 : 18} />}{preview.loading ? <span>正在读取…</span> : preview.error ? view === 'list' ? <Button variant="quiet" size="icon-sm" aria-label="重试读取图片" title="读取失败，重试" onClick={preview.retry}><RefreshCw size={16} /></Button> : <><span>读取失败</span><Button variant="quiet" size="sm" onClick={preview.retry}>重试</Button></> : !preview.available ? <span>文件已过期</span> : <span>暂无预览</span>}</div>}</div>
  const dimensions = artifact.width && artifact.height ? `${artifact.width} × ${artifact.height}` : artifact.media_type
  const actions = <div className="m2-media-actions"><Button size="sm" variant="quiet" disabled={!preview.url} onClick={open} title="查看原图"><Maximize2 size={13} />查看</Button><Button size="sm" variant="quiet" disabled={!preview.url} onClick={save} title="下载原图"><Download size={13} />下载</Button></div>
  if (view === 'list') return <tr className="m2-media-artifact-row">
    <td className="m2-resource-select-cell"><TableCheckbox label={mediaSelectionLabel(index, artifact, selectionLimitReached)} checked={selected} onChange={onSelect} disabled={!selectable || selectionLimitReached} /></td><td>{frame}</td><td><MediaJobIdentity job={job} index={index} compact /></td><td>{dimensions}</td><td><time dateTime={job.created_at}>{formatUsageDate(job.created_at)}</time></td>
    <td>{preview.external ? <small className="m2-media-origin-note">上游直链 · 未保存图片</small> : artifact.storage ? <OutputStorageDetails storage={artifact.storage} /> : <span className="m2-media-origin-note">{preview.available ? '已保存' : '文件已过期'}</span>}</td>
    <td className="m2-resource-actions-cell"><ResourceRowActions label={`${job.model} · 第 ${index + 1} 张`}
      primaryAction={{ label: `查看原图 ${index + 1}`, icon: <Maximize2 size={15} />, disabled: !preview.url, onSelect: open }}
      actions={[
        { key: 'download', label: '下载原图', icon: <Download size={15} />, disabled: !preview.url, onSelect: save },
        { key: 'usage', label: '查看使用日志', icon: <ExternalLink size={15} />, onSelect: () => navigate(`/usage?job=${encodeURIComponent(job.id)}`) },
      ]} /></td>
  </tr>
  return <article className="m2-resource-card m2-media-artifact"><MediaJobHeader job={job} index={index} /><div className="m2-media-frame-wrap">{frame}<div className="m2-media-selection"><TableCheckbox label={mediaSelectionLabel(index, artifact, selectionLimitReached)} checked={selected} onChange={onSelect} disabled={!selectable || selectionLimitReached} /></div></div><div className="m2-media-meta"><span>{dimensions}</span>{actions}</div>{preview.external ? <small className="m2-media-origin-note m2-media-origin-card">上游直链 · 平台未保存图片</small> : <OutputStorageDetails storage={artifact.storage} className="m2-output-storage-card" />}</article>
}

function mediaSelectionLabel(index: number, artifact: UsageArtifact, selectionLimitReached: boolean) {
  const label = `选择第 ${index + 1} 张图片`
  if (canRemoveMediaArtifact(artifact)) return selectionLimitReached ? `${label}（每批最多选择 100 张）` : label
  return `${label}（文件不可用或已移除）`
}

function MediaPreviewModal({ preview, onClose }: { preview: MediaPreview; onClose: () => void }) {
  return <Modal open title={`生成媒体文件 ${preview.index + 1}`} onClose={onClose} width="960px" className="m2-media-modal" footer={<div className="m2-media-modal-actions"><Button size="sm" onClick={() => saveMedia(preview)}><Download size={14} />下载原图</Button></div>}><div className="m2-media-modal-image"><img src={preview.url} alt={`生成媒体文件 ${preview.index + 1}`} /></div></Modal>
}
