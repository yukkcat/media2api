import { useEffect, useId, useRef, useState } from 'react'
import { useInfiniteQuery, useQueryClient } from '@tanstack/react-query'
import { CircleAlert, Download, KeyRound, LoaderCircle, Plus, RefreshCw, X } from 'lucide-react'
import { useOperatorSession } from '@/app/session'
import { OperatorError, operatorInt64 } from '@/shared/api/transport'
import { Button, ErrorState, IconButton, Modal, SearchInput, Segmented, TextArea, TextInput } from '@/shared/ui'
import type { Channel } from '@/shared/domain/channels'
import { unifiedAsyncAdapterRevision } from '@/shared/domain/plugins'
import { createUUID } from '@/shared/domain/uuid'
import { readChannel, readCredential } from '@/shared/api/operator-catalog'
import { readDiscovery, type ChannelModel, type ChannelModelMapping, type Discovery } from './model-data'
import { ChannelDraft, useChannelBusy, useChannelSave } from './workspace'
import type { PreparedChannelSave } from './draft-save'
import { mappingChanges, mappingJSON, parseMappingJSON, savedMappings, type MappingDraft } from './mapping-draft'

type Props = { channel: Channel; rows: ChannelModel[]; active: boolean; onManageKeys: () => void; hasMore: boolean; loadingMore: boolean; onLoadMore: () => void; onReload: () => void; onSyncSaved: (mappings: ChannelModelMapping[], signal: AbortSignal) => Promise<void> }

function discoveryFailure(cause: unknown) {
  if (cause instanceof OperatorError) {
    const messages: Record<string, string> = {
      model_discovery_unsupported: '此协议暂不支持拉取目录，请直接填写上游提供的模型 ID。',
      model_discovery_target_denied: '渠道地址不符合目录拉取的网络访问规则，请检查上游地址。',
      model_discovery_disabled: '渠道或当前 Key 已停用，请在基本设置中检查。',
      parent_not_found: '渠道或当前 Key 已不存在，请重新读取渠道配置。',
      invalid_response: '上游返回的目录格式无法识别，请直接填写模型 ID。',
      operator_unavailable: '目录服务暂时不可用，可以稍后重试或直接填写模型 ID。',
    }
    if (messages[cause.code]) return messages[cause.code]
    if (cause.code === 'model_discovery_failed' && cause.message) return cause.message
    if (cause.status === 403) return '当前管理账号没有拉取目录的权限。'
    if (cause.status === 429) return '请求过于频繁，请稍后重试。'
  }
  return '请检查渠道的上游地址和 Key；也可以直接填写上游提供的模型 ID。'
}

export function ChannelModelSelector({ channel, rows, active, onManageKeys, hasMore, loadingMore, onLoadMore, onReload, onSyncSaved }: Props) {
  const { api, tenant, sessionId } = useOperatorSession()
  const saveSettings = useChannelSave()
  const workspaceBusy = useChannelBusy()
  const queryClient = useQueryClient()
  const tenantID = tenant!.id
  const base = `/operator/v1/tenants/${tenantID}/channels/${channel.id}`
  const formID = useId()
  const [draft, setDraft] = useState<MappingDraft[] | null>(null)
  const [mode, setMode] = useState('table')
  const [jsonText, setJSONText] = useState('')
  const [version, setVersion] = useState<Channel['config_version'] | null>(null)
  const [preview, setPreview] = useState<Discovery | null>(null)
  const [discoveryOpen, setDiscoveryOpen] = useState(false)
  const [discoverySearch, setDiscoverySearch] = useState('')
  const [discoveryChoices, setDiscoveryChoices] = useState<Set<string>>(() => new Set())
  const [discovering, setDiscovering] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [discoveryError, setDiscoveryError] = useState('')
  const [blocked, setBlocked] = useState(false)
  const scope = useRef<AbortController | null>(null)
  const discoveryRequest = useRef<AbortController | null>(null)
  const discoveryTrigger = useRef<HTMLButtonElement>(null)
  useEffect(() => { const controller = new AbortController(); scope.current = controller; return () => { controller.abort(); discoveryRequest.current?.abort() } }, [])
  const supportsDiscovery = channel.adapter_revision !== unifiedAsyncAdapterRevision && ['OPENAI', 'GEMINI', 'MEDIA2API'].includes(channel.protocol)
  const credentials = useInfiniteQuery({ queryKey: ['credentials', sessionId, tenantID, channel.id], enabled: supportsDiscovery && active, initialPageParam: undefined as undefined, queryFn: async ({ signal }) => {
    try { return { object: 'list' as const, data: [readCredential(await api!.get<unknown>(`${base}/credentials`, signal), tenantID, channel.id)] } }
    catch (cause) { if (cause instanceof OperatorError && cause.status === 404) return { object: 'list' as const, data: [] }; throw cause }
  }, getNextPageParam: () => undefined, retry: false, refetchOnWindowFocus: false })
  const keys = credentials.data?.pages.flatMap(page => page.data).filter(key => key.status === 'ACTIVE' && key.secret_configured) ?? []
  const selectedCredential = keys[0]
  useEffect(() => {
    discoveryRequest.current?.abort(); discoveryRequest.current = null
    setDiscovering(false); setPreview(null); setDiscoveryError(''); setDiscoveryChoices(new Set())
  }, [channel.base_url, channel.adapter_revision, channel.template_revision, selectedCredential?.id, selectedCredential?.config_version])
  useEffect(() => {
    if (!active) { discoveryRequest.current?.abort(); discoveryRequest.current = null; setDiscovering(false); setDiscoveryOpen(false) }
  }, [active])
  function cancelDiscovery() { discoveryRequest.current?.abort(); discoveryRequest.current = null; setDiscovering(false) }
  function closeDiscovery() {
    cancelDiscovery(); setDiscoveryOpen(false); setDiscoveryError(''); setPreview(null); setDiscoveryChoices(new Set()); setDiscoverySearch('')
    queueMicrotask(() => discoveryTrigger.current?.focus())
  }
  function openDiscovery() { setDiscoveryOpen(true); setPreview(null); setDiscoveryChoices(new Set()); setDiscoverySearch(''); void discover() }
  async function discover() {
    if (!selectedCredential || discovering || busy || blocked || channel.status !== 'ACTIVE') return
    setDiscovering(true); setDiscoveryError('')
    const request = new AbortController()
    discoveryRequest.current = request
    const signal = request.signal
    try {
      const value = await api!.post<unknown>(`${base}/model-discoveries`, { credential_id: selectedCredential.id }, signal)
      const result = readDiscovery(value, channel.protocol, selectedCredential.id)
      if (!signal.aborted) {
        const currentIDs = new Set(result.data.map(item => item.id))
        setDiscoveryChoices(current => new Set([...current].filter(id => currentIDs.has(id))))
        setPreview(result)
      }
    } catch (cause) { if (!signal.aborted) setDiscoveryError(discoveryFailure(cause)) }
    finally { if (discoveryRequest.current === request) { discoveryRequest.current = null; setDiscovering(false) } }
  }
  const baseline = savedMappings(rows)
  let selected = draft ?? baseline
  let validationError = ''
  let changes: ReturnType<typeof mappingChanges> = { mappings: [], remove_revision_ids: [] }
  try {
    if (mode === 'json') selected = parseMappingJSON(jsonText)
    changes = mappingChanges(selected, rows)
  } catch (cause) { validationError = (cause as Error).message }
  const { mappings, remove_revision_ids: remove } = changes
  const changed = mappings.length + remove.length > 0
  const dirty = !!validationError || changed
  const selectedUpstream = new Set(selected.map(row => row.upstream_model_id.trim()).filter(Boolean))
  const selectedNames = new Set(selected.map(row => row.public_id.trim()).filter(Boolean))
  const discoveryRows = (preview?.data ?? []).filter(item => `${item.id} ${item.display_name ?? ''}`.toLowerCase().includes(discoverySearch.trim().toLowerCase()))
  const canDiscover = (id: string) => !selectedUpstream.has(id) && !selectedNames.has(id)
  const eligibleDiscoveryRows = discoveryRows.filter(item => canDiscover(item.id))
  function edit(next: MappingDraft[]) {
    setVersion(current => current ?? channel.config_version)
    setDraft(next); setError('')
  }
  function editMapping(key: string, patch: Partial<MappingDraft>) { edit(selected.map(row => row.key === key ? { ...row, ...patch } : row)) }
  function addMapping() {
    const key = createUUID()
    edit([...selected, { key, public_id: '', upstream_model_id: '' }])
    setTimeout(() => document.getElementById(`mapping-${key}`)?.focus(), 0)
  }
  function switchMode(next: string) {
    if (busy || blocked || hasMore || next === mode) return
    try {
      if (next === 'json') setJSONText(mappingJSON(selected))
      else setDraft(parseMappingJSON(jsonText))
      setMode(next); setError('')
    } catch (cause) { setError((cause as Error).message) }
  }
  function reset() { setDraft(null); setMode('table'); setJSONText(''); setVersion(null); setBlocked(false); setError('') }
  function reload() { reset(); onReload(); void queryClient.invalidateQueries({ queryKey: ['channels', sessionId, tenantID] }) }
  function confirmDiscovery() {
    const additions = [...discoveryChoices].filter(canDiscover).map(id => ({ key: createUUID(), public_id: id, upstream_model_id: id }))
    if (additions.length) edit([...selected, ...additions])
    closeDiscovery()
  }
  function prepare(): PreparedChannelSave | null {
    if (busy || blocked || hasMore || !dirty) return null
    if (validationError) { setError(validationError); return null }
    if (!changed) return null
    if (remove.length + mappings.length > 500) { setError('每次最多保存 500 项变更，请分批选择。'); return null }
    if (mappings.some(mapping => !mapping.expected_revision_id) && channel.adapter_revision === 'custom-json/v1' && !channel.template_revision) { setError('请在基本设置中选择已发布的协议插件版本。'); return null }
    return async versions => {
      const signal = scope.current!.signal
      const expectedVersion = versions.channel(version ?? channel.config_version)
      let confirmed = false
      cancelDiscovery()
      setBusy(true); setError('')
      try {
        const value = await api!.post<unknown>(`${base}/model-selections`, { expected_version: operatorInt64(expectedVersion), add: [], ...(mappings.length ? { mappings } : {}), remove_revision_ids: remove, ...(channel.template_revision ? { template_revision: channel.template_revision } : {}) }, signal)
        const saved = readChannel(value, tenantID, true)
        if (saved.id !== channel.id || BigInt(saved.config_version) <= BigInt(expectedVersion)) throw new OperatorError(200, 'invalid_response', '保存结果未知，请重新读取核对。', null, null, true)
        if (signal.aborted) return false
        confirmed = true
        versions.recordChannel(expectedVersion, saved.config_version)
        await Promise.all([onSyncSaved(selected, signal), ...['channels', 'model-channels', 'public-models', 'model-routing', 'key-model-options', 'playground-models', 'guide-models'].map(key => queryClient.invalidateQueries({ queryKey: [key, sessionId] }, { throwOnError: true }))])
        await queryClient.invalidateQueries({ queryKey: ['channel-models', sessionId, tenantID], predicate: query => query.queryKey[3] !== channel.id }, { throwOnError: true })
        if (signal.aborted) return false
        reset()
        return true
      } catch (cause) {
        if (!signal.aborted) {
          const unknown = cause instanceof OperatorError && cause.outcomeUnknown
          setError(confirmed ? '模型已保存，但列表刷新失败。请重新读取核对。' : unknown ? '保存结果未知，请重新读取核对后再修改。' : cause instanceof Error ? cause.message : '保存失败，请重试。')
          setBlocked(confirmed || unknown || cause instanceof OperatorError && cause.status === 409)
        }
        return false
      } finally { if (!signal.aborted) setBusy(false) }
    }
  }
  const disabled = workspaceBusy || blocked || hasMore
  return <section className="m2-channel-models" aria-label="渠道模型配置">
    <ChannelDraft tab="models" dirty={dirty} busy={busy} blocked={blocked} prepare={prepare} />
    <div className="m2-channel-editor-toolbar">
      <div className="m2-channel-toolbar-primary">
        <Segmented size="sm" ariaLabel="映射编辑方式" disabled={disabled} value={mode} onChange={switchMode} options={[{ value: 'table', label: '表格' }, { value: 'json', label: 'JSON' }]} />
      </div>
      <div className="m2-channel-toolbar-secondary">
        {supportsDiscovery && <Button size="sm" ref={discoveryTrigger} type="button" disabled={!selectedCredential || disabled || mode === 'json' || !!validationError || channel.status !== 'ACTIVE'} onClick={openDiscovery}><Download size={14} />拉取模型</Button>}
        <IconButton size="sm" label="刷新渠道模型" disabled={dirty || workspaceBusy || discovering} onClick={reload}><RefreshCw size={14} /></IconButton>
      </div>
    </div>
    <Modal
      open={discoveryOpen}
      title="拉取上游模型"
      description={`${channel.name} · ${channel.base_url || '未填写上游地址'}`}
      onClose={closeDiscovery}
      busy={discovering}
      width="640px"
      layer="above-sheet"
      className="m2-model-discovery-modal"
      footer={<div className="m2-model-discovery-footer">
        <span aria-live="polite"><strong>{discoveryChoices.size}</strong> 个模型待加入</span>
        <div>
          <Button size="sm" type="button" variant="quiet" onClick={closeDiscovery}>取消</Button>
          <Button size="sm" type="button" variant="primary" disabled={!preview || discovering} onClick={confirmDiscovery}>加入待保存</Button>
        </div>
      </div>}
    >
      <div className="m2-model-discovery-content" aria-busy={discovering || undefined}>
        {!selectedCredential && <div className="m2-model-discovery-empty-state">
          <KeyRound size={22} />
          <strong>没有可用的上游 Key</strong>
          <Button size="sm" type="button" onClick={() => { closeDiscovery(); onManageKeys() }}>配置上游 Key</Button>
        </div>}
        {discoveryError && <div className="m2-model-discovery-error" role="alert">
          <CircleAlert size={17} />
          <div>
            <strong>无法拉取上游模型目录</strong>
            <p>{discoveryError}</p>
            <div className="m2-model-recovery-actions">
              <Button size="sm" type="button" disabled={discovering} onClick={() => void discover()}>重试拉取</Button>
              <Button size="sm" type="button" variant="quiet" onClick={() => { closeDiscovery(); onManageKeys() }}>检查地址和 Key</Button>
            </div>
          </div>
        </div>}
        {discovering && !preview && <p className="m2-model-discovery-state" role="status"><LoaderCircle size={16} className="m2-spin" />正在拉取上游模型…</p>}
        {preview && <>
          <SearchInput label="搜索拉取的模型" placeholder="搜索模型 ID 或名称" value={discoverySearch} onChange={setDiscoverySearch} />
          <div className="m2-model-discovery-results-head">
            <span>{discoverySearch ? `${discoveryRows.length} / ${preview.data.length} 个模型` : `${preview.data.length} 个模型`}{preview.truncated ? ' · 目录未全部返回' : ''}</span>
            <div className="m2-model-discovery-selection">
              <Button size="sm" type="button" variant="quiet" aria-label="全选当前结果" disabled={!eligibleDiscoveryRows.length} onClick={() => setDiscoveryChoices(current => new Set([...current, ...eligibleDiscoveryRows.map(item => item.id)]))}>全选</Button>
              <Button size="sm" type="button" variant="quiet" aria-label="取消当前选择" disabled={!discoveryRows.some(item => discoveryChoices.has(item.id))} onClick={() => setDiscoveryChoices(current => { const next = new Set(current); for (const item of discoveryRows) next.delete(item.id); return next })}>取消选择</Button>
            </div>
          </div>
          <div className="m2-model-options m2-model-discovery-options" role="group" aria-label="拉取的模型">
            {discoveryRows.map(item => <label key={item.id} className="m2-model-option">
              <input type="checkbox" aria-label={item.id} checked={!canDiscover(item.id) || discoveryChoices.has(item.id)} disabled={!canDiscover(item.id)} onChange={event => setDiscoveryChoices(current => { const next = new Set(current); if (event.target.checked) next.add(item.id); else next.delete(item.id); return next })} />
              <span><strong>{item.id}</strong>{item.display_name && item.display_name !== item.id && <small>{item.display_name}</small>}</span>
              {!canDiscover(item.id) && <small>已添加</small>}
            </label>)}
            {!discoveryRows.length && <p className="m2-model-discovery-empty">{preview.data.length ? '没有匹配的模型' : '上游没有返回模型'}</p>}
          </div>
        </>}
      </div>
    </Modal>
    <form id={formID} className="m2-model-selector" onSubmit={event => { event.preventDefault(); void saveSettings() }}>
      {supportsDiscovery && !credentials.isPending && !credentials.error && !keys.length && <Button size="sm" type="button" onClick={onManageKeys}>配置上游 Key</Button>}
      {credentials.error && <ErrorState message="读取上游 Key 失败。" compact onRetry={() => void credentials.refetch()} />}
      <div className="m2-model-picked">
        {mode === 'json' ? <label className="m2-field m2-mapping-json"><span className="sr-only">模型映射 JSON</span><TextArea aria-label="模型映射 JSON" rows={14} spellCheck={false} value={jsonText} disabled={disabled} onChange={event => { setJSONText(event.target.value); setVersion(current => current ?? channel.config_version); setError('') }} /></label> : selected.length ? <><div className="m2-mapping-columns" aria-hidden="true"><span>对外名称</span><span>上游模型</span><span /></div><ul className="m2-mapping-rows" aria-label="已配置映射">{selected.map((entry, index) => <li key={entry.key}><label><span className="m2-mapping-mobile-label">对外名称</span><TextInput id={`mapping-${entry.key}`} aria-label={`对外名称 ${index + 1}`} value={entry.public_id} placeholder="例如 gpt-6-1" disabled={disabled} onChange={event => editMapping(entry.key, { public_id: event.target.value })} /></label><label><span className="m2-mapping-mobile-label">上游模型</span><TextInput aria-label={`上游模型 ${index + 1}`} value={entry.upstream_model_id} placeholder="例如 gpt-6" disabled={disabled} onChange={event => editMapping(entry.key, { upstream_model_id: event.target.value })} /></label><IconButton type="button" label={`移除映射 ${index + 1}`} disabled={disabled} onClick={() => edit(selected.filter(row => row.key !== entry.key))}><X size={14} /></IconButton></li>)}</ul></> : <div className="m2-mapping-empty">{supportsDiscovery ? '还没有映射，可以拉取上游模型或添加一行。' : '还没有映射，请按上游提供的模型 ID 添加一行。'}</div>}
      </div>
      {mode === 'table' && <div className="m2-rule-add"><Button size="sm" type="button" disabled={disabled} onClick={addMapping}><Plus size={14} />添加一行</Button></div>}
      {hasMore && <Button size="sm" type="button" variant="quiet" disabled={loadingMore || busy} onClick={onLoadMore}>{loadingMore ? '正在加载…' : '加载其余映射后编辑'}</Button>}
      {error && <ErrorState message={error} compact />}
      {blocked && <Button size="sm" type="button" onClick={reload}>重新读取并核对</Button>}
    </form>
  </section>
}
