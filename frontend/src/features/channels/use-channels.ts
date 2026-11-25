import { useToast } from '@/shared/components/toasts'
import { useEffect, useMemo, useRef, useState } from 'react'
import { useInfiniteQuery, useQueryClient, type InfiniteData } from '@tanstack/react-query'
import { useSearchParams } from 'react-router-dom'
import { useOperatorSession } from '@/app/session'
import { OperatorError, operatorInt64 } from '@/shared/api/transport'
import type { components } from '@/shared/api/generated'
import { channelPluginFilter, channelPluginName, type Channel, type ChannelPage, type CreateChannel } from '@/shared/domain/channels'
import { availableProviderPlugins, type PluginSelection } from '@/shared/domain/plugins'
import { readChannel, readCredential, readPage, readProviderPage, unique } from '@/shared/api/operator-catalog'
import { inspectPluginPages } from '@/shared/domain/plugin-catalog-pages'
import { useChannelOrder, type DropPlacement } from './channel-order'
import { useResourceSelection } from '@/shared/use-resource-selection'

export type EditorState = { type: 'channel'; requestedPlugin?: PluginSelection }
// Keep the update payload local to the channel workspace so protocol migration
// can be validated together with the selected provider plugin revision.
export type UpdateChannelConfig = components['schemas']['UpdateChannelRequest'] & { protocol?: Channel['protocol'] }
type EditorPanel = { id: number; state: EditorState; open: boolean }

export function useChannels() {
  const { api, tenant, sessionId } = useOperatorSession(); const queryClient = useQueryClient(); const [params, setParams] = useSearchParams()
  const [pageSize, setPageSize] = useState(20)
  const [search, setSearch] = useState(''); const [protocolFilter, setProtocolFilter] = useState(''); const [statusFilter, setStatusFilter] = useState('all'); const [editorPanel, setEditorPanel] = useState<EditorPanel | null>(null); const notify = useToast(); const [statusBusy, setStatusBusy] = useState<Record<string, boolean>>({}); const editorSequence = useRef(0); const scope = useRef<AbortController | null>(null)
  const [bulkBusy, setBulkBusy] = useState(false), batchRunning = useRef(false), statusRunning = useRef(new Set<string>())
  const [deleting, setDeleting] = useState<Channel[]>([]), [deleteError, setDeleteError] = useState(''), [deleteBlocked, setDeleteBlocked] = useState(false)
  const detailID = params.get('channel'); const tab = params.get('tab'); const tenantID = tenant!.id; const previousScope = useRef({ sessionId, tenantID, detailID, tab })
  useEffect(() => { const previous = previousScope.current; const changedScope = previous.sessionId !== sessionId || previous.tenantID !== tenantID; const changedDetail = previous.detailID !== detailID || previous.tab !== tab; previousScope.current = { sessionId, tenantID, detailID, tab }; const controller = new AbortController(); scope.current = controller; if (changedScope || changedDetail) setEditorPanel(null); if (changedScope && (detailID || tab)) setParams({}); return () => controller.abort() }, [detailID, tab, sessionId, tenantID, setParams])
  useEffect(() => {
    if (params.get('new') !== '1') return
    const requestedPlugin = params.has('plugin') || params.has('version') ? { id: params.get('plugin') ?? '', version: params.get('version') ?? '' } : undefined
    setEditorPanel({ id: ++editorSequence.current, state: { type: 'channel', requestedPlugin }, open: true })
    const next = new URLSearchParams(params)
    next.delete('new'); next.delete('plugin'); next.delete('version')
    setParams(next, { replace: true })
  }, [params, setParams])
  const base = `/operator/v1/tenants/${encodeURIComponent(tenantID)}/channels`; const queryKey = ['channels', sessionId, tenantID, pageSize] as const
  const channels = useInfiniteQuery({ queryKey, initialPageParam: undefined as string | undefined, queryFn: async ({ pageParam, signal }) => readPage(await api!.get<unknown>(pageURL(base, pageParam, pageSize), signal), item => readChannel(item, tenantID)), getNextPageParam: page => page.next_after || undefined, retry: false, refetchOnWindowFocus: false })
  const loaded = useMemo(() => unique(channels.data?.pages.flatMap(page => page.data) ?? []), [channels.data])
  const { ordered: entries, move } = useChannelOrder(tenantID, loaded)
  const selected = entries.find(channel => channel.id === detailID); const detailTab = tab === 'responses' ? 'responses' : tab === 'rules' ? 'rules' : tab === 'media' ? 'media' : tab === 'models' ? 'models' : 'connection'
  useEffect(() => {
    if (detailID && !selected && channels.hasNextPage && !channels.isFetching && !channels.error && (channels.data?.pages.length ?? 0) < 5) void channels.fetchNextPage()
  }, [detailID, selected, channels])
  const credentialKey = ['credentials', sessionId, tenantID, selected?.id] as const; const credentialBase = `${base}/${selected?.id}/credentials`
  // A channel owns one active upstream Key. The endpoint returns one metadata
  // object; a missing key is a normal empty state rather than a paginated pool.
  const credentials = useInfiniteQuery({ queryKey: credentialKey, enabled: !!selected, initialPageParam: undefined as string | undefined, queryFn: async ({ signal }) => {
    try { return { object: 'list' as const, data: [readCredential(await api!.get<unknown>(credentialBase, signal), tenantID, selected!.id)] } }
    catch (cause) { if (cause instanceof OperatorError && cause.status === 404) return { object: 'list' as const, data: [] }; throw cause }
  }, getNextPageParam: () => undefined, retry: false, refetchOnWindowFocus: false })
  const catalog = useInfiniteQuery({ queryKey: ['channel-provider-options', sessionId] as const, initialPageParam: undefined as string | undefined, queryFn: async ({ pageParam, signal }) => readProviderPage(await api!.get<unknown>(`${providerPageURL(pageParam)}&kind=provider`, signal)), getNextPageParam: (_page, pages, _param, params) => inspectPluginPages(pages, params).nextAfter, retry: false, refetchOnWindowFocus: false })
  const catalogInspection = useMemo(() => inspectPluginPages(catalog.data?.pages ?? [], catalog.data?.pageParams ?? []), [catalog.data])
  const catalogError = catalog.error ?? catalogInspection.error
  useEffect(() => { if (catalogError instanceof OperatorError && catalogError.code === 'plugin_catalog_changed') { setEditorPanel(null); void queryClient.resetQueries({ queryKey: ['channel-provider-options', sessionId], exact: true }); notify({ tone: 'info', message: '插件目录已更新，请重新打开新增渠道。' }) } }, [catalogError, queryClient, sessionId, notify])
  useEffect(() => { if (catalog.hasNextPage && !catalog.isFetching && !catalogError && (catalog.data?.pages.length ?? 0) < 10) void catalog.fetchNextPage() }, [catalog, catalogError])
  const plugins = availableProviderPlugins(catalogError ? [] : catalog.data?.pages.flatMap(page => page.data) ?? [])
  const catalogState = { ...catalog, error: catalogError }
  const filtered = useMemo(() => entries.filter(channel => (!protocolFilter || channelPluginFilter(channel, plugins) === protocolFilter) && (statusFilter === 'all' || channel.status === statusFilter) && `${channel.name} ${channel.base_url ?? ''} ${channelPluginName(channel, plugins)}`.toLocaleLowerCase().includes(search.trim().toLocaleLowerCase())), [entries, plugins, protocolFilter, search, statusFilter])
  const selection = useResourceSelection(entries.map(channel => channel.id), filtered.map(channel => channel.id))
  const { selectedIDs, toggle: toggleChannelSelection, clear: clearSelection } = selection
  const selectedChannels = entries.filter(channel => selectedIDs.has(channel.id))
  function moveChannel(source: string, target: string, placement: DropPlacement) {
    if (!move(source, target, placement)) notify({ tone: 'error', message: '顺序已调整，但浏览器未能保存；刷新后可能恢复。请检查浏览器存储设置。' })
  }
  function openEditor(state: EditorState) { setEditorPanel({ id: ++editorSequence.current, state, open: true }) }
  function closeEditor() { setEditorPanel(current => current && { ...current, open: false }) }
  function releaseEditor(id: number) { setEditorPanel(current => current?.id === id && !current.open ? null : current) }
  function openChannel(channel: Channel, nextTab = 'connection') { setParams({ channel: channel.id, ...(nextTab !== 'connection' ? { tab: nextTab } : {}) }) }
  function returnToList() { setParams({}) }
  function refreshChannels() { void queryClient.invalidateQueries({ queryKey: ['channel-statistics', sessionId, tenantID] }); void queryClient.invalidateQueries({ queryKey, exact: true }); void queryClient.invalidateQueries({ queryKey: ['channel-runtime', sessionId, tenantID] }) }
  function refreshCredentials() { void queryClient.resetQueries({ queryKey: credentialKey, exact: true }) }
  async function reloadChannelSettings() {
    const [latest] = await Promise.all([channels.refetch({ throwOnError: true }), credentials.refetch({ throwOnError: true })])
    const value = latest.data?.pages.flatMap(page => page.data).find(item => item.id === selected?.id)
    if (!value) throw new Error('当前渠道读取失败。')
    return value
  }
  function invalidateChannelConsumers() { void queryClient.invalidateQueries({ queryKey: ['model-channels', sessionId, tenantID] }); void queryClient.invalidateQueries({ queryKey: ['route-channel-options', sessionId, tenantID] }); void queryClient.invalidateQueries({ queryKey: ['plugin-channels', sessionId, tenantID] }) }
  async function saveChannel(config: CreateChannel) { const signal = scope.current!.signal; const withCredential = !!config.initial_credential; const response = api!.post<unknown>(base, config, signal); if (config.initial_credential) config.initial_credential.secret = ''; const channel = readChannel(await response, tenantID, true); if (channel.protocol !== config.protocol || channel.adapter_revision !== config.adapter_revision || !matchesChannelConfig(channel, config)) throw new OperatorError(200, 'invalid_response', '写入结果未知，请刷新核实渠道的插件绑定和运行设置。', null, null, true); if (signal.aborted) return; await queryClient.cancelQueries({ queryKey, exact: true }); if (signal.aborted) return; queryClient.setQueryData<InfiniteData<ChannelPage>>(queryKey, old => mergeItem(old, channel)); void queryClient.invalidateQueries({ queryKey, exact: true }); invalidateChannelConsumers(); closeEditor(); setParams({ channel: channel.id, tab: withCredential ? 'models' : 'connection' }); notify({ tone: 'success', message: withCredential ? '渠道与上游 Key 已保存，继续选择渠道模型。' : '渠道已保存，可在基本设置中填写上游 Key。' }) }
  async function saveChannelConfig(config: UpdateChannelConfig) {
    if (!selected) throw new OperatorError(0, 'missing_channel', '未找到当前渠道，请刷新列表后重试')
    const signal = scope.current!.signal
    const response = api!.patch<unknown>(`${base}/${selected.id}`, { ...config, expected_version: operatorInt64(config.expected_version), ...(config.credential ? { credential: { ...config.credential, ...(config.credential.expected_version ? { expected_version: operatorInt64(config.credential.expected_version) } : {}) } } : {}) }, signal)
    if (config.credential) config.credential.secret = ''
    const value = await response
    const channel = readChannel(value, tenantID, true)
    if (channel.id !== selected.id || (config.protocol !== undefined && channel.protocol !== config.protocol) || (config.adapter_revision !== undefined && channel.adapter_revision !== config.adapter_revision) || !matchesChannelConfig(channel, config)) throw new OperatorError(200, 'invalid_response', '写入结果未知，请刷新列表核对渠道配置。', null, null, true)
    if (signal.aborted) throw new OperatorError(0, 'aborted', '保存结果未知，请重新读取核对。', null, null, true)
    await queryClient.cancelQueries({ queryKey, exact: true })
    if (signal.aborted) throw new OperatorError(0, 'aborted', '保存结果未知，请重新读取核对。', null, null, true)
    queryClient.setQueryData<InfiniteData<ChannelPage>>(queryKey, old => mergeItem(old, channel))
    invalidateChannelConsumers()
    void queryClient.invalidateQueries({ queryKey: ['channel-runtime', sessionId, tenantID] })
    try {
      const refreshes = [queryClient.invalidateQueries({ queryKey: credentialKey, exact: true }, { throwOnError: true })]
      // Adapter changes publish new model revisions. Invalidate every affected
      // model view, including cached mappings for other channels of that model.
      if (config.adapter_revision !== undefined || config.protocol !== undefined || config.template_revision !== undefined) {
        refreshes.push(...['channel-models', 'public-models', 'model-routing', 'key-model-options', 'playground-models', 'guide-models'].map(key => queryClient.invalidateQueries({ queryKey: [key, sessionId, tenantID] }, { throwOnError: true })))
      }
      await Promise.all(refreshes)
    } catch { throw new OperatorError(200, 'refresh_failed', '渠道已保存，但关联配置刷新失败。请重新读取核对。', null, null, true) }
    return channel
  }
  async function setChannelStatus(channel: Channel, target: Channel['status'], announce = true) {
    if (statusRunning.current.has(channel.id) || channel.status === target) return false
    statusRunning.current.add(channel.id)
    const signal = scope.current!.signal
    setStatusBusy(current => ({ ...current, [channel.id]: true }))
    try {
      const value = await api!.patch<unknown>(`${base}/${channel.id}/status`, { status: target, expected_version: operatorInt64(channel.config_version) }, signal)
      const item = readChannel(value, tenantID, true)
      if (item.id !== channel.id || item.status !== target) throw new OperatorError(200, 'invalid_response', '写入结果未知，请刷新核实。', null, null, true)
      if (signal.aborted) return
      await queryClient.cancelQueries({ queryKey, exact: true })
      if (signal.aborted) return
      queryClient.setQueryData<InfiniteData<ChannelPage>>(queryKey, old => mergeItem(old, item))
      invalidateChannelConsumers()
      if (announce) notify({ tone: 'success', message: `已${target === 'ACTIVE' ? '启用' : '停用'}「${item.name}」。` })
      return true
    } catch (cause) {
      if (!signal.aborted && announce) notify({ tone: 'error', message: cause instanceof Error ? cause.message : '状态更新失败，请重试。' })
      if (!signal.aborted && announce) refreshChannels()
      return false
    } finally {
      statusRunning.current.delete(channel.id)
      setStatusBusy(current => { const next = { ...current }; delete next[channel.id]; return next })
    }
  }
  async function toggleChannelStatus(channel: Channel) {
    if (batchRunning.current) return
    await setChannelStatus(channel, channel.status === 'ACTIVE' ? 'DISABLED' : 'ACTIVE')
  }
  async function bulkSetChannelStatus(target: Channel['status']) {
    if (batchRunning.current || statusRunning.current.size) return
    const targets = selectedChannels.filter(channel => channel.status !== target)
    if (!targets.length) { notify({ tone: 'info', message: `已选择的渠道都已${target === 'ACTIVE' ? '启用' : '停用'}。` }); return }
    batchRunning.current = true; setBulkBusy(true)
    const signal = scope.current!.signal, failed: string[] = []
    try {
      for (const channel of targets) {
        if (signal.aborted) return
        if (!await setChannelStatus(channel, target, false)) failed.push(channel.id)
      }
      if (signal.aborted) return
      selection.retain(failed)
      notify({ tone: failed.length ? 'error' : 'success', message: failed.length ? `${targets.length - failed.length} 个渠道已更新，${failed.length} 个失败，已保留选择。` : `已${target === 'ACTIVE' ? '启用' : '停用'} ${targets.length} 个渠道。` })
      await channels.refetch()
    } finally { batchRunning.current = false; setBulkBusy(false) }
  }
  function requestDeletion(targets: Channel[]) {
    if (batchRunning.current || statusRunning.current.size || !targets.length) return
    setDeleting(targets); setDeleteError(''); setDeleteBlocked(false)
  }
  function cancelDeletion() { if (!batchRunning.current) setDeleting([]) }
  async function deleteChannels() {
    if (!deleting.length || batchRunning.current || statusRunning.current.size || deleteBlocked) return
    batchRunning.current = true; setBulkBusy(true); setDeleteError('')
    const signal = scope.current!.signal, failed: Channel[] = [], errors: string[] = []
    let blocked = false
    try {
      await queryClient.cancelQueries({ queryKey, exact: true })
      for (const channel of deleting) {
        if (signal.aborted) return
        try {
          const result = await api!.post<{ deleted: boolean }>(`${base}/${channel.id}/delete`, { expected_version: operatorInt64(channel.config_version) }, signal)
          if (result?.deleted !== true) throw new OperatorError(200, 'invalid_response', '删除结果未知，请刷新核对。', null, null, true)
          if (signal.aborted) return
          queryClient.setQueryData<InfiniteData<ChannelPage>>(queryKey, old => old && ({ ...old, pages: old.pages.map(page => ({ ...page, data: page.data.filter(item => item.id !== channel.id) })) }))
        } catch (cause) {
          failed.push(channel)
          errors.push(`${channel.name}：${cause instanceof Error ? cause.message : '删除失败'}`)
          if (cause instanceof OperatorError && (cause.outcomeUnknown || cause.status === 409)) blocked = true
        }
      }
      if (signal.aborted) return
      const succeeded = deleting.length - failed.length
      selection.retain([...selectedIDs].filter(id => !deleting.some(channel => channel.id === id) || failed.some(channel => channel.id === id)))
      setDeleting(failed); setDeleteBlocked(blocked)
      setDeleteError(errors.slice(0, 3).join('；'))
      if (succeeded) notify({ tone: 'success', message: `已删除 ${succeeded} 个渠道。` })
      invalidateChannelConsumers()
      await Promise.all(['channels', 'model-channels', 'channel-models', 'public-models', 'model-routing', 'key-model-options', 'playground-models', 'client-keys'].map(key => queryClient.invalidateQueries({ queryKey: [key, sessionId, tenantID] })))
    } finally { batchRunning.current = false; setBulkBusy(false) }
  }
  function resetFilters() { setSearch(''); setProtocolFilter(''); setStatusFilter('all') }
  return { channels, pageSize, setPageSize, credentials, catalog: catalogState, entries, filtered, selected, detailID, detailTab, plugins, search, setSearch, protocolFilter, setProtocolFilter, statusFilter, setStatusFilter, moveChannel, resetFilters, editorPanel, openEditor, closeEditor, releaseEditor, openChannel, returnToList, refreshChannels, refreshCredentials, reloadChannelSettings, saveChannel, saveChannelConfig, toggleChannelStatus, bulkSetChannelStatus, statusBusy, selectedIDs, selectedChannels, toggleVisibleChannels: selection.toggleVisible, toggleChannelSelection, clearSelection, bulkBusy, deleting, deleteError, deleteBlocked, requestDeletion, cancelDeletion, deleteChannels }
}
export type ChannelsController = ReturnType<typeof useChannels>
function matchesChannelConfig(channel: Channel, config: Pick<UpdateChannelConfig, 'name' | 'base_url' | 'max_remote_operations' | 'template_revision' | 'plugin_id' | 'plugin_version'>) {
  return (config.name === undefined || channel.name === config.name)
    && (config.base_url === undefined || channel.base_url === config.base_url)
    && (config.max_remote_operations === undefined || channel.max_remote_operations === config.max_remote_operations)
    && (config.template_revision === undefined || (channel.template_revision ?? '') === config.template_revision)
    && (config.plugin_id === undefined || (channel.plugin_id ?? '') === config.plugin_id)
    && (config.plugin_version === undefined || (channel.plugin_version ?? '') === config.plugin_version)
}
function pageURL(base: string, after: string | undefined, limit: number) { const params = new URLSearchParams({ limit: String(limit) }); if (after) params.set('after', after); return `${base}?${params}` }
function providerPageURL(after?: string) { const params = new URLSearchParams({ limit: '100' }); if (after) params.set('after', after); return `/operator/v1/plugins?${params}` }
function mergeItem(old: InfiniteData<ChannelPage> | undefined, item: Channel): InfiniteData<ChannelPage> {
  if (!old?.pages.length) return { pages: [{ object: 'list', data: [item], total_count: 1 }], pageParams: [undefined] }
  const exists = old.pages.some(page => page.data.some(record => record.id === item.id))
  return { ...old, pages: old.pages.map((page, index) => ({ ...page, data: !exists && index === 0 ? [item, ...page.data] : page.data.map(record => record.id === item.id ? { ...item, model_count: item.model_count ?? record.model_count } : record) })) }
}
