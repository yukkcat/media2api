import { useToast } from '@/shared/components/toasts'
import { useEffect, useMemo, useState } from 'react'
import { useInfiniteQuery, useQuery, useQueryClient } from '@tanstack/react-query'
import { Boxes, ChevronDown, Download, ExternalLink, Plus, RefreshCw, Wrench } from 'lucide-react'
import { useOperatorSession } from '@/app/session'
import type { PluginCatalogPage } from '@/shared/api/types'
import { OperatorError } from '@/shared/api/transport'
import { Button, ConnectionNotice, ConsolePage, EmptyState, ErrorState, LoadingState, PageHeader, Pagination, Segmented, SearchInput, Toolbar, ViewToggle } from '@/shared/ui'
import { ResourceCardGrid, ResourceDirectory, ResourceDirectoryFooter } from '@/shared/components/resource-directory'
import { RefreshButton } from '@/shared/components/refresh-button'
import { readPluginPage } from '@/shared/api/operator-catalog'
import { PluginCard, PluginList } from './plugin-card'
import { PluginDetail } from './plugin-detail'
import { ProtocolPluginEditor } from './protocol-plugin-editor'
import { PluginReleaseImport } from './plugin-release-import'
import { PluginSources } from './plugin-sources'
import { ImageConversionPreviewDialog } from './image-conversion-preview'
import { ImageContractSheet } from './image-contract'
import { NewApiPluginExportDialog } from './newapi-plugin-export-dialog'
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuLabel, DropdownMenuSeparator, DropdownMenuTrigger } from '@/shared/components/ui/dropdown-menu'
import type { PluginReleaseInput } from './plugin-release-data'
import type { PluginIdentity } from './protocol-plugin-data'
import { groupPluginFamilies, type PluginFamily } from './plugin-families'
import { categoryLabels } from './plugin-labels'
import { inspectPluginPages } from '@/shared/domain/plugin-catalog-pages'
import { readPluginSources } from './plugin-source-data'
import { pluginVersionStatus } from './plugin-version-status'
import '../support-pages.css'
import './plugins.css'

type Category = keyof typeof categoryLabels | ''
export function PluginsPage({ onConnect }: { onConnect: () => void }) {
  const session = useOperatorSession()
  if (!session.connected) return <ConsolePage className="m2-plugins-page m2-support-page"><PageHeader title="协议插件" /><ConnectionNotice onConnect={onConnect} /></ConsolePage>
  return <ConsolePage className="m2-plugins-page m2-support-page m2-resource-viewport-page" layout="viewport"><ConnectedCatalog key={session.sessionId} /></ConsolePage>
}

function ConnectedCatalog() {
  const { api, sessionId } = useOperatorSession()
  const queryClient = useQueryClient()
  const [category, setCategory] = useState<Category>('')
  const [view, setView] = useState<'cards' | 'list'>(() => {
    try { return localStorage.getItem('media2api.plugins.view') === 'cards' ? 'cards' : 'list' } catch { return 'list' }
  })
  const [generation, setGeneration] = useState(0)
  const notify = useToast()
  const [search, setSearch] = useState('')
  const [selected, setSelected] = useState<PluginFamily | null>(null)
  const [detailSelection, setDetailSelection] = useState(0)
  const [detailOpen, setDetailOpen] = useState(false)
  const [editor, setEditor] = useState<{ identity?: PluginIdentity; imported?: PluginReleaseInput } | null>(null)
  const [importing, setImporting] = useState(false)
  const [sourcesOpen, setSourcesOpen] = useState(false)
  const [previewOpen, setPreviewOpen] = useState(false)
  const [intermediateOpen, setIntermediateOpen] = useState(false)
  const [newApiExportOpen, setNewApiExportOpen] = useState(false)
  useEffect(() => {
    try { localStorage.setItem('media2api.plugins.view', view) } catch { /* View preference is optional. */ }
  }, [view])
  const queryKey = useMemo(() => ['plugins', sessionId, 'families', generation] as const, [generation, sessionId])
  const result = useInfiniteQuery({
    queryKey, enabled: !!api, initialPageParam: undefined as string | undefined,
    queryFn: async ({ pageParam, signal }) => {
      const params = new URLSearchParams({ limit: '100' })
      if (pageParam) params.set('after', pageParam)
      return readPluginPage(await api!.get<unknown>(`/operator/v1/plugins?${params}`, signal))
    },
    getNextPageParam: (_page: PluginCatalogPage, pages, _param, params) => inspectPluginPages(pages, params).nextAfter,
    retry: false,
  })
  const sources = useQuery({
    queryKey: ['plugin-sources', sessionId],
    enabled: !!api,
    retry: false,
    queryFn: async ({ signal }) => readPluginSources(await api!.get('/operator/v1/plugin-sources', signal)),
  })
  useEffect(() => {
    if (!(result.error instanceof OperatorError) || result.error.code !== 'plugin_catalog_changed') return
    queryClient.removeQueries({ queryKey, exact: true })
    setSelected(null)
    notify({ message: '协议插件列表已更新，已从第一页重新读取。', tone: 'info' })
    setGeneration(value => value + 1)
  }, [result.error, queryClient, queryKey, notify])
  const catalog = useMemo(() => {
    try { return { families: groupPluginFamilies(result.data?.pages.flatMap(page => page.data) ?? []), error: !!inspectPluginPages(result.data?.pages ?? [], result.data?.pageParams ?? []).error } }
    catch { return { families: [], error: true } }
  }, [result.data])
  const shown = useMemo(() => {
    const needle = search.trim().toLowerCase()
    return catalog.families.filter(family => (!category || family.category === category)
      && (!needle || `${family.name} ${family.author ?? ''} ${family.entries.map(entry => `${entry.manifest.name} ${entry.manifest.key.id} ${entry.manifest.documentation?.overview.find(field => field.name === '接口格式')?.value ?? ''} ${entry.manifest.documentation?.models.map(model => `${model.id} ${model.label}`).join(' ') ?? ''}`).join(' ')}`.toLowerCase().includes(needle)))
  }, [catalog.families, category, search])
  const versionStatuses = useMemo(() => new Map(catalog.families.map(family => [family.key, pluginVersionStatus(family, sources.data ?? [])])), [catalog.families, sources.data])
  const updatableCount = useMemo(() => [...versionStatuses.values()].filter(status => status?.updateAvailable).length, [versionStatuses])
  const hasUpdates = updatableCount > 0
  const activeCatalogVersions = useMemo(() => {
    const map = new Map<string, string>()
    for (const family of catalog.families) {
      const status = versionStatuses.get(family.key)
      if (!status?.current) continue
      const packageIDs = [...new Set(family.entries.map(entry => entry.package_id || entry.manifest.key.id))]
      if (packageIDs.length === 1 && packageIDs[0]) map.set(packageIDs[0], status.current)
    }
    return map
  }, [catalog.families, versionStatuses])
  // A later page can supply another implementation. Keep the open family current.
  const detailFamily = catalog.families.find(family => family.key === selected?.key) ?? selected
  function refresh() {
    // Re-read from page one with fresh cursors while retaining the last snapshot.
    void result.refetch({ cancelRefetch: false })
  }
  function resetCatalog() {
    queryClient.removeQueries({ queryKey, exact: true })
    setSelected(null); setGeneration(value => value + 1)
  }
  function select(family: PluginFamily) {
    setDetailSelection(value => value + 1)
    setSelected(family); setDetailOpen(true)
  }
  function manage(identity: PluginIdentity) {
    setDetailOpen(false)
    setEditor({ identity })
  }
  function changed() {
    resetCatalog()
    void queryClient.invalidateQueries({ queryKey: ['protocol-plugin-versions', sessionId] })
    void queryClient.invalidateQueries({ queryKey: ['channel-provider-options', sessionId] })
    void queryClient.invalidateQueries({ queryKey: ['key-protocol-options', sessionId] })
    void queryClient.invalidateQueries({ queryKey: ['plugin-channels', sessionId] })
  }
  function defer(action: () => void) {
    window.setTimeout(action, 0)
  }
  return <>
    <div className="m2-resource-list-workspace">
    <PageHeader title="协议插件" actions={<>
      {hasUpdates && <Button variant="secondary" size="sm" onClick={() => setSourcesOpen(true)}><Download size={14} />插件更新（{updatableCount}）</Button>}
      <DropdownMenu modal={false}>
        <DropdownMenuTrigger asChild><Button variant="quiet" size="sm" aria-label="工具菜单"><Wrench size={14} />工具<ChevronDown size={13} aria-hidden="true" /></Button></DropdownMenuTrigger>
        <DropdownMenuContent align="end" sideOffset={6} collisionPadding={8}>
          <DropdownMenuLabel>协议工具</DropdownMenuLabel>
          <DropdownMenuItem onSelect={() => defer(() => setIntermediateOpen(true))}><Wrench size={15} aria-hidden="true" />平台中间态</DropdownMenuItem>
          <DropdownMenuItem onSelect={() => defer(() => setPreviewOpen(true))}><Boxes size={15} aria-hidden="true" />转换预览</DropdownMenuItem>
          <DropdownMenuItem onSelect={() => defer(() => setSourcesOpen(true))}><RefreshCw size={15} aria-hidden="true" /><span className="m2-plugin-update-menu-label">协议包更新{hasUpdates && <span className="m2-plugin-update-dot" aria-hidden="true" />}</span>{hasUpdates && <span className="sr-only">有可用插件更新</span>}</DropdownMenuItem>
          <DropdownMenuItem onSelect={() => defer(() => setImporting(true))}><ExternalLink size={15} aria-hidden="true" />从 GitHub 文件导入</DropdownMenuItem>
          <DropdownMenuItem onSelect={() => defer(() => setNewApiExportOpen(true))}><Download size={15} aria-hidden="true" />导出 New API 插件</DropdownMenuItem>
          <DropdownMenuSeparator />
          <DropdownMenuItem onSelect={() => defer(() => window.open('https://github.com/yukkcat/media2api/blob/main/docs/plugins.md', '_blank', 'noopener,noreferrer'))}><ExternalLink size={15} aria-hidden="true" />开发文档</DropdownMenuItem>
        </DropdownMenuContent>
      </DropdownMenu>
      <RefreshButton aria-label="刷新已安装插件" refreshing={result.isFetching} onClick={refresh} />
      <Button variant="primary" size="sm" onClick={() => setEditor({})}><Plus size={15} />新增插件</Button>
    </>} />
    <div className="m2-resource-browser">
    <ResourceDirectory className="m2-plugin-directory m2-resource-directory-viewport" label="协议插件列表管理" footerClassName="m2-plugin-resource-footer m2-resource-footer" footer={result.data && !catalog.error && <ResourceDirectoryFooter summary={`当前结果 ${shown.length} / ${catalog.families.length} 个已加载协议`}>{result.hasNextPage && !result.error && <Pagination hasMore loading={result.isFetching} onLoadMore={() => void result.fetchNextPage()} />}</ResourceDirectoryFooter>}>
    <Toolbar className="m2-plugin-filter-row m2-resource-filter-row"><div className="m2-toolbar-left m2-plugin-filter-controls m2-resource-filter-controls"><SearchInput value={search} onChange={setSearch} label="筛选已安装插件" placeholder="搜索协议或参考模型" /><Segmented value={category} onChange={value => setCategory(value as Category)} ariaLabel="已安装协议分类" options={[{ value: '', label: '全部' }, ...Object.entries(categoryLabels).map(([value, label]) => ({ value, label }))]} /></div><div className="m2-toolbar-right m2-plugin-view-toggle"><ViewToggle value={view} onChange={setView} ariaLabel="插件视图" /></div></Toolbar>
    <div className="m2-plugin-results m2-resource-results" aria-label="已安装协议插件">
    {(result.error || catalog.error) && <ErrorState compact={!!result.data && !catalog.error} message={catalog.error ? '插件归属信息不一致，请更新目录后重试。' : result.data ? '读取已安装插件失败，仍显示最近一次成功加载的数据，请稍后重试。' : '读取已安装插件失败，请稍后显式重试。'} onRetry={refresh} />}
    {result.isPending ? <LoadingState label="正在读取已安装插件…" /> : catalog.error || !result.data ? null : shown.length === 0 ? <EmptyState title={catalog.families.length ? '没有匹配的已安装协议' : '暂无已安装协议'} description="更换筛选条件、检查协议包更新，或新增本地协议插件。" icon={<Boxes size={19} />} />
      : view === 'cards'
        ? <ResourceCardGrid className="m2-plugin-grid" label="协议插件卡片列表">{shown.map(family => <PluginCard key={family.key} family={family} versionStatus={versionStatuses.get(family.key)} onSelect={() => select(family)} onManage={manage} />)}</ResourceCardGrid>
        : <PluginList families={shown} versionStatuses={versionStatuses} onSelect={select} onManage={manage} />}
    </div>
    </ResourceDirectory>
    </div>
    </div>
    <PluginDetail key={detailSelection} family={detailFamily} open={detailOpen} onClose={() => setDetailOpen(false)} onManage={manage} />
    {importing && <PluginReleaseImport onClose={() => setImporting(false)} onImport={release => { setImporting(false); setEditor({ imported: release.plugin }) }} />}
    {sourcesOpen && <PluginSources onClose={() => setSourcesOpen(false)} onManage={identity => { setSourcesOpen(false); setEditor({ identity }) }} onChanged={changed} activeCatalogVersions={activeCatalogVersions} />}
    {previewOpen && <ImageConversionPreviewDialog onClose={() => setPreviewOpen(false)} />}
    {intermediateOpen && <ImageContractSheet open onClose={() => setIntermediateOpen(false)} />}
    {newApiExportOpen && <NewApiPluginExportDialog onClose={() => setNewApiExportOpen(false)} />}
    {editor && <ProtocolPluginEditor identity={editor.identity} imported={editor.imported} onClose={() => setEditor(null)} onChanged={changed} />}
  </>
}
