import { useToast } from '@/shared/components/toasts'
import { useCallback, useEffect, useId, useMemo, useRef, useState, type FormEvent } from 'react'
import { useInfiniteQuery, useQueryClient } from '@tanstack/react-query'
import { useNavigate, useSearchParams } from 'react-router-dom'
import { Copy, KeyRound, List, Pencil, Play, Plus, Trash2 } from 'lucide-react'
import { ResourceDirectory, ResourceDirectoryPaginationFooter } from '@/shared/components/resource-directory'
import { RefreshButton } from '@/shared/components/refresh-button'
import { useOperatorSession } from '@/app/session'
import { OperatorError, operatorInt64 } from '@/shared/api/transport'
import { protocolDisplayName } from '@/shared/domain/protocol-display'
import { useClientProtocols } from '@/shared/components/client-protocols'
import { Button, ConnectionNotice, ConsolePage, DetailRow, EmptyState, ErrorState, FormSection, FormSheetFooter, LoadingState, managementSheetWidth, Modal, PageHeader, ResourceRowActions, ResourceStatusAction, ResourceTable, ResourceTableHeader, SearchInput, Segmented, Select, Sheet, Toolbar } from '@/shared/ui'
import { readPublicModel } from '@/shared/domain/models'
import { formatDate, readClientKey, readList, type ClientKey, type CreatedClientKey } from '@/shared/domain/client-keys'
import { BulkActionBar, TableCheckbox } from '@/shared/components/resource-actions'
import { useResourceSelection } from '@/shared/use-resource-selection'
import { readCursorPageTarget } from '@/shared/cursor-pagination'
import './page.css'

type ProtocolPolicy = { protocol_mode: 'ALL' | 'SELECTED'; allowed_protocols: string[] }
type KeyPolicy = ProtocolPolicy & { allowed_public_model_ids: string[] }
type CreatePayload = KeyPolicy & { status: 'ACTIVE' }
type KeyFormStatus = { busy: boolean; disabled: boolean }
type KeySheetTab = 'key' | 'models' | 'protocols'

export function ClientKeysPage({ onConnect }: { onConnect: () => void }) {
  const session = useOperatorSession()
  if (!session.connected || !session.tenant) return <ConsolePage><PageHeader title="API 密钥" /><ConnectionNotice onConnect={onConnect} /></ConsolePage>
  return <ConnectedKeys key={`${session.sessionId}:${session.tenant.id}`} />
}

function ConnectedKeys() {
  const [params, setParams] = useSearchParams()
  const navigate = useNavigate()
  const { api, tenant, sessionId } = useOperatorSession()
  const tenantID = tenant!.id
  const client = useQueryClient()
  const selectionId = useId()
  const [search, setSearch] = useState('')
  const [status, setStatus] = useState('all')
  const [pageSize, setPageSize] = useState(50)
  const [tablePageIndex, setTablePageIndex] = useState(0)
  const [jumpPageInput, setJumpPageInput] = useState('1')
  const [pageJumpStatus, setPageJumpStatus] = useState('')
  const [jumping, setJumping] = useState(false)
  const jumpSequence = useRef(0)
  const [createOpen, setCreateOpen] = useState(params.get('new') === '1')
  const [created, setCreated] = useState<CreatedClientKey | null>(null)
  const [selected, setSelected] = useState<ClientKey | null>(null)
  const [secretValues, setSecretValues] = useState<Record<string, string>>({})
  const secretValuesRef = useRef(new Map<string, string>())
  const secretRequests = useRef(new Set<string>())
  const [secretLoadingIDs, setSecretLoadingIDs] = useState<Set<string>>(() => new Set())
  const [secretErrorIDs, setSecretErrorIDs] = useState<Set<string>>(() => new Set())
  const [copiedSecretID, setCopiedSecretID] = useState('')
  const [deleteRequest, setDeleteRequest] = useState<ClientKey[] | null>(null)
  const [deleteBusy, setDeleteBusy] = useState(false)
  const [deleteError, setDeleteError] = useState('')
  const [deleteBlocked, setDeleteBlocked] = useState(false)
  const [pendingID, setPendingID] = useState<string | null>(null)
  const notify = useToast()
  const scope = useRef<AbortController | null>(null)
  useEffect(() => {
    const controller = new AbortController()
    const secretValuesCache = secretValuesRef.current
    const secretRequestIDs = secretRequests.current
    scope.current = controller
    return () => { controller.abort(); secretValuesCache.clear(); secretRequestIDs.clear() }
  }, [])
  const key = ['client-keys', sessionId, tenantID, pageSize] as const
  const base = `/operator/v1/tenants/${encodeURIComponent(tenantID)}/client-keys`
  const query = useInfiniteQuery({ queryKey: key, initialPageParam: undefined as string | undefined, queryFn: async ({ pageParam, signal }) => {
    const params = new URLSearchParams({ limit: String(pageSize) }); if (pageParam) params.set('after', pageParam)
    return readList(await api!.get<unknown>(`${base}?${params}`, signal), item => readClientKey(item, tenantID))
  }, getNextPageParam: page => page.next_after || undefined })
  const entries = useMemo(() => [...new Map((query.data?.pages.flatMap(page => page.data) ?? []).map(item => [item.id, item])).values()], [query.data])
  const shown = useMemo(() => entries.filter(item => (status === 'all' || item.status === status) && `${item.key_prefix} ${item.id}`.toLowerCase().includes(search.trim().toLowerCase())), [entries, search, status])
  const pages = query.data?.pages ?? []
  const activeTablePage = Math.min(tablePageIndex, Math.max(0, pages.length - 1))
  const visibleIDs = new Set(pages[activeTablePage]?.data.map(item => item.id) ?? [])
  const visible = shown.filter(item => visibleIDs.has(item.id))
  const totalPages = !query.hasNextPage ? Math.max(pages.length, 1) : undefined
  const selection = useResourceSelection(entries.map(item => item.id), visible.map(item => item.id))
  useEffect(() => { setJumpPageInput(String(activeTablePage + 1)) }, [activeTablePage])
  useEffect(() => { jumpSequence.current += 1; setTablePageIndex(0); setJumpPageInput('1'); setPageJumpStatus(''); setJumping(false) }, [search, status, pageSize])
  const goToNextTablePage = () => {
    if (activeTablePage < pages.length - 1) { setTablePageIndex(activeTablePage + 1); return }
    if (!query.hasNextPage || query.isFetching) return
    void query.fetchNextPage().then(result => { if (!result.isFetchNextPageError) setTablePageIndex(activeTablePage + 1) })
  }
  const jumpToTablePage = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault()
    const requestedPage = Number(jumpPageInput)
    if (!Number.isSafeInteger(requestedPage) || requestedPage < 1 || query.isFetching || jumping) return
    const sequence = ++jumpSequence.current
    setPageJumpStatus(''); setJumping(true)
    try {
      const result = await readCursorPageTarget({ requestedPage, loadedPages: pages.length, hasMore: query.hasNextPage, fetchNextPage: query.fetchNextPage, isCurrent: () => sequence === jumpSequence.current })
      if (result.cancelled) return
      setTablePageIndex(result.targetPage - 1)
      setJumpPageInput(String(result.targetPage))
      setPageJumpStatus(result.statusMessage)
    } finally { if (sequence === jumpSequence.current) setJumping(false) }
  }
  const paginationFooter = <ResourceDirectoryPaginationFooter pageSize={pageSize} summary={query.hasNextPage ? `已加载 ${entries.length} 条` : `共 ${shown.length} 条`} totalPages={totalPages} canGoPrevious={activeTablePage > 0} canGoNext={activeTablePage < pages.length - 1 || !!query.hasNextPage} loading={query.isFetching || jumping} jumpPageInput={jumpPageInput} jumpStatus={pageJumpStatus} onPageSizeChange={setPageSize} onJumpPageInputChange={setJumpPageInput} onJumpPage={jumpToTablePage} onPrevious={() => setTablePageIndex(index => Math.max(0, index - 1))} onNext={goToNextTablePage} />

  async function create(payload: CreatePayload) {
    const signal = scope.current!.signal
    const response = await api!.post<unknown>(base, payload, signal)
    if (!response || typeof response !== 'object' || !('client_key' in response) || typeof response.client_key !== 'string' || !response.client_key || !('metadata' in response)) {
      throw new OperatorError(200, 'invalid_response', '创建结果不完整，请刷新核实，避免重复创建。', null, null, true)
    }
    const metadata = readClientKey(response.metadata, tenantID, true)
    if (signal.aborted) return
    await client.cancelQueries({ queryKey: key, exact: true })
    if (signal.aborted) return
    client.setQueryData(key, (old: typeof query.data) => old ? { ...old, pages: old.pages.map((page, index) => index === 0 ? { ...page, data: [metadata, ...page.data] } : page) } : { pages: [{ object: 'list', data: [metadata] }], pageParams: [undefined] })
    setSearch('')
    setStatus('all')
    selection.clear()
    setCreated({ client_key: response.client_key, metadata })
    setCreateOpen(false)
  }

  async function removeKeys() {
    if (!deleteRequest?.length || deleteBusy || pendingID) return
    setDeleteBusy(true)
    setDeleteError('')
    setDeleteBlocked(false)
    const signal = scope.current!.signal
    const deleted: string[] = []
    const failed: { item: ClientKey; error: unknown }[] = []
    try {
      for (const item of deleteRequest) {
        if (signal.aborted) return
        try {
          await api!.delete(`${base}/${encodeURIComponent(item.id)}`, { expected_version: operatorInt64(item.config_version) }, signal)
          deleted.push(item.id)
        } catch (error) { failed.push({ item, error }) }
      }
      if (signal.aborted) return
      if (deleted.length) {
        const deletedIDs = new Set(deleted)
        await client.cancelQueries({ queryKey: key, exact: true })
        if (signal.aborted) return
        client.setQueryData(key, (old: typeof query.data) => old ? { ...old, pages: old.pages.map(page => ({ ...page, data: page.data.filter(item => !deletedIDs.has(item.id)) })) } : old)
      }
      if (failed.length) {
        selection.retain(failed.map(({ item }) => item.id))
        setDeleteRequest(failed.map(({ item }) => item))
        setDeleteError(`${deleted.length ? `已删除 ${deleted.length} 个 Key；` : ''}${failed.length} 个未能删除。${errorMessage(failed[0].error, '请刷新列表后重试。')}`)
        setDeleteBlocked(failed.some(({ error }) => error instanceof OperatorError && (error.outcomeUnknown || error.status === 404 || error.status === 409)))
        void client.invalidateQueries({ queryKey: key })
        return
      }
      selection.clear()
      setDeleteRequest(null)
      notify({ message: deleted.length === 1 ? '接入 Key 已删除。' : `已删除 ${deleted.length} 个接入 Key。`, tone: 'success' })
    } finally { if (!signal.aborted) setDeleteBusy(false) }
  }

  function closeDelete() {
    if (deleteBusy) return
    setDeleteRequest(null)
    setDeleteError('')
    setDeleteBlocked(false)
    void client.invalidateQueries({ queryKey: key })
  }

  async function toggle(item: ClientKey) {
    if (pendingID) return
    setPendingID(item.id)
    const signal = scope.current!.signal
    try {
      const nextStatus = item.status === 'ACTIVE' ? 'DISABLED' : 'ACTIVE'
      const next = readClientKey(await api!.patch<unknown>(`${base}/${item.id}/status`, { status: nextStatus, expected_version: operatorInt64(item.config_version) }, signal), tenantID, true)
      if (next.id !== item.id || next.status !== nextStatus) throw new OperatorError(200, 'invalid_response', '写入结果未知，请刷新列表核实。', null, null, true)
      if (signal.aborted) return
      await client.cancelQueries({ queryKey: key, exact: true })
      if (signal.aborted) return
      client.setQueryData(key, (old: typeof query.data) => old ? { ...old, pages: old.pages.map(page => ({ ...page, data: page.data.map(row => row.id === next.id ? next : row) })) } : old)
      notify({ message: `接入 Key 已${nextStatus === 'ACTIVE' ? '启用' : '停用'}`, tone: 'success' })
    } catch (error) {
      if (!signal.aborted) {
        notify({ message: errorMessage(error, '状态更新失败，请刷新后重试。'), tone: 'error' })
        void client.invalidateQueries({ queryKey: key })
      }
    } finally { if (!signal.aborted) setPendingID(null) }
  }

  async function savePolicy(item: ClientKey, policy: KeyPolicy) {
    if (pendingID) return
    setPendingID(item.id)
    const signal = scope.current!.signal
    try {
      const next = readClientKey(await api!.patch<unknown>(`${base}/${item.id}/policy`, { ...policy, expected_version: operatorInt64(item.config_version) }, signal), tenantID, true)
      if (next.id !== item.id || next.protocol_mode !== policy.protocol_mode || [...(next.allowed_protocols ?? [])].sort().join() !== [...policy.allowed_protocols].sort().join()) throw new OperatorError(200, 'invalid_response', '写入结果未知，请刷新核实。', null, null, true)
      if (signal.aborted) return
      await client.cancelQueries({ queryKey: key, exact: true })
      if (signal.aborted) return
      client.setQueryData(key, (old: typeof query.data) => old ? { ...old, pages: old.pages.map(page => ({ ...page, data: page.data.map(row => row.id === next.id ? next : row) })) } : old)
      setSelected(null)
      notify({ message: '接入 Key 已更新', tone: 'success' })
    } catch (error) {
      if (!signal.aborted) { void client.invalidateQueries({ queryKey: key }); throw error }
    } finally { if (!signal.aborted) setPendingID(null) }
  }

  const loadSecret = useCallback(async (item: ClientKey) => {
    if (secretRequests.current.has(item.id) || secretValuesRef.current.has(item.id)) return
    const signal = scope.current?.signal
    if (!signal || signal.aborted) return
    secretRequests.current.add(item.id)
    setSecretLoadingIDs(previous => new Set(previous).add(item.id))
    try {
      const response = await api!.get<unknown>(`${base}/${encodeURIComponent(item.id)}/secret`, signal)
      if (!response || typeof response !== 'object' || typeof (response as { client_key?: unknown }).client_key !== 'string' || !(response as { client_key: string }).client_key) throw new Error('invalid secret response')
      const value = (response as { client_key: string }).client_key
      secretValuesRef.current.set(item.id, value)
      if (!signal.aborted) {
        setSecretValues(previous => ({ ...previous, [item.id]: value }))
        setSecretErrorIDs(previous => { const next = new Set(previous); next.delete(item.id); return next })
      }
    } catch {
      if (!signal.aborted) setSecretErrorIDs(previous => new Set(previous).add(item.id))
    } finally {
      secretRequests.current.delete(item.id)
      if (!signal.aborted) setSecretLoadingIDs(previous => { const next = new Set(previous); next.delete(item.id); return next })
    }
  }, [api, base])
  function openKey(item: ClientKey) {
    setSelected(item)
    setCopiedSecretID('')
    setSecretErrorIDs(previous => { const next = new Set(previous); next.delete(item.id); return next })
    void loadSecret(item)
  }

  async function copySecret(item: ClientKey) {
    const value = secretValues[item.id]
    if (!value) return
    try {
      await navigator.clipboard.writeText(value)
      setCopiedSecretID(item.id)
    } catch {
      notify({ message: '无法访问剪贴板，请手动选中并复制。', tone: 'error' })
    }
  }

  return <ConsolePage className="m2-client-keys-page m2-resource-viewport-page" layout="viewport">
    <div className="m2-resource-list-workspace">
    <PageHeader title="API 密钥" actions={<><RefreshButton refreshing={query.isFetching} onClick={() => void query.refetch()} disabled={pendingID !== null || deleteBusy} /><Button variant="primary" size="sm" onClick={() => setCreateOpen(true)} disabled={deleteBusy}><Plus size={15} />创建 Key</Button></>} />
    <div className="m2-resource-browser">
    <ResourceDirectory className="m2-client-key-directory m2-resource-directory-viewport" label="API 密钥管理" footerClassName="m2-resource-footer" footer={query.data && paginationFooter}>
    <Toolbar className="m2-client-key-filter-row m2-resource-filter-row"><div className="m2-toolbar-left m2-client-key-filter-controls m2-resource-filter-controls"><SearchInput value={search} onChange={value => { setSearch(value); setTablePageIndex(0) }} label="筛选已加载 API 密钥" placeholder="搜索前缀或 ID" /><Select aria-label="状态筛选" value={status} onValueChange={value => { setStatus(value); setTablePageIndex(0) }} options={[{ value: 'all', label: '全部状态' }, { value: 'ACTIVE', label: '已启用' }, { value: 'DISABLED', label: '已停用' }]} />{(search || status !== 'all') && <Button className="m2-client-key-reset-filters" variant="quiet" size="sm" onClick={() => { setSearch(''); setStatus('all'); setTablePageIndex(0) }}>重置筛选</Button>}</div></Toolbar>
    <div className="m2-client-key-results m2-resource-results">
    {query.error && <ErrorState compact message={errorMessage(query.error, '读取 API 密钥失败，已加载的内容仍保留。')} onRetry={() => void query.refetch()} />}
    {query.isPending ? <LoadingState label="正在读取 API 密钥…" /> : query.data && <ResourceTable label="API 密钥列表" className="m2-client-key-resource-table m2-resource-directory-table" empty={shown.length === 0 ? <EmptyState title={entries.length ? '没有匹配的 Key' : '还没有 API 密钥'} description={entries.length ? '试试其他搜索词或状态。' : '创建后可用于下游应用调用图片接口。'} action={!entries.length ? <Button size="sm" onClick={() => setCreateOpen(true)}>创建 Key</Button> : undefined} icon={<KeyRound size={18} />} /> : undefined}>
      <ResourceTableHeader cells={[{ key: 'select', className: 'm2-resource-select-cell', label: <TableCheckbox id={selectionId} label="全选当前筛选结果" checked={selection.all} indeterminate={selection.some} onChange={selection.toggleVisible} disabled={deleteBusy || pendingID !== null || visible.length === 0} /> }, { key: 'key', label: 'Key' }, { key: 'last-used', label: '最近使用' }, { key: 'actions', className: 'm2-resource-actions-cell', label: '操作' }]} />
      <tbody>{visible.map(item => <tr key={item.id}><td className="m2-resource-select-cell"><TableCheckbox label={`选择 ${item.key_prefix}`} checked={selection.selectedIDs.has(item.id)} onChange={checked => selection.toggle(item.id, checked)} disabled={deleteBusy || pendingID !== null} /></td><td><div className="m2-key-cell"><button className="m2-key-name" disabled={pendingID !== null || deleteBusy} onClick={() => openKey(item)}><KeyRound size={15} />{item.key_prefix}</button></div></td><td className="m2-muted">{formatDate(item.last_used_at)}</td><td className="m2-resource-actions-cell"><ResourceRowActions label={item.key_prefix} leadingAction={<ResourceStatusAction label={`接入 Key ${item.key_prefix}`} active={item.status === 'ACTIVE'} busy={pendingID === item.id} disabled={pendingID !== null || deleteBusy} onChange={() => void toggle(item)} />} disabled={pendingID !== null || deleteBusy} primaryAction={{ label: `查看/编辑接入 Key ${item.key_prefix}`, icon: <Pencil size={15} />, onSelect: () => openKey(item) }} actions={[
        { key: 'test', label: '测试运行', icon: <Play size={15} />, disabled: item.status !== 'ACTIVE', onSelect: () => navigate(`/playground?${new URLSearchParams({ client_key_id: item.id })}`) },
        { key: 'usage', label: '查看使用日志', icon: <List size={15} />, onSelect: () => navigate(`/usage?${new URLSearchParams({ client_key_id: item.id })}`) },
        { key: 'delete', label: '删除 Key', icon: <Trash2 size={15} />, destructive: true, disabled: pendingID !== null || deleteBusy, onSelect: () => { setDeleteError(''); setDeleteBlocked(false); setDeleteRequest([item]) } },
      ]} /></td></tr>)}</tbody>
    </ResourceTable>}
    </div>
    </ResourceDirectory>
    </div>
    </div>
    <BulkActionBar placement="floating" count={selection.count} hiddenCount={selection.hiddenCount} onClear={selection.clear} busy={deleteBusy}>
      <Button variant="danger" size="sm" disabled={deleteBusy || pendingID !== null} onClick={() => { setDeleteError(''); setDeleteBlocked(false); setDeleteRequest(entries.filter(item => selection.selectedIDs.has(item.id))) }}><Trash2 size={14} />批量删除</Button>
    </BulkActionBar>
    {createOpen && <CreateKeyModal onClose={() => { setCreateOpen(false); setParams({}) }} onSubmit={create} />}
    {created && <CreatedKeyModal value={created} onClose={() => setCreated(null)} />}
    {deleteRequest && <Modal open title={deleteRequest.length > 1 ? `删除 ${deleteRequest.length} 个接入 Key` : '删除接入 Key'} busy={deleteBusy} onClose={closeDelete} footer={<div className="m2-dialog-actions"><Button variant="quiet" size="sm" onClick={closeDelete} disabled={deleteBusy}>取消</Button><Button variant="danger" size="sm" onClick={() => void removeKeys()} disabled={deleteBusy || deleteBlocked}>{deleteBusy ? '删除中…' : deleteError && !deleteBlocked ? '重试删除' : '确认删除'}</Button></div>}>
      <p className="m2-dialog-copy">删除后将立即停用该 Key，不能再发起新请求；已受理任务和历史日志会保留。</p>
      {deleteError && <ErrorState compact message={deleteError} />}
      {deleteRequest.length > 1 && <ul className="m2-key-delete-list">{deleteRequest.slice(0, 5).map(item => <li key={item.id}>{item.key_prefix}••••</li>)}{deleteRequest.length > 5 && <li>以及其他 {deleteRequest.length - 5} 个 Key</li>}</ul>}
    </Modal>}

    {selected && <EditKeySheet key={`${selected.id}:${selected.config_version}`} item={selected} value={secretValues[selected.id] ?? ''} loading={secretLoadingIDs.has(selected.id)} secretError={secretErrorIDs.has(selected.id)} copied={copiedSecretID === selected.id} onCopy={() => void copySecret(selected)} onRetry={() => void loadSecret(selected)} saving={pendingID === selected.id} onClose={() => { if (!pendingID) setSelected(null) }} onSubmit={policy => savePolicy(selected, policy)} />}
  </ConsolePage>
}

function CreateKeyModal({ onClose, onSubmit }: { onClose: () => void; onSubmit: (payload: CreatePayload) => Promise<void> }) {
  const [busy, setBusy] = useState(false)
  const [formStatus, setFormStatus] = useState<KeyFormStatus>({ busy: false, disabled: true })
  const [tab, setTab] = useState<Exclude<KeySheetTab, 'key'>>('models')
  const formID = useId()
  const close = () => { if (!busy) onClose() }
  return <Sheet open title="创建接入 Key" width={managementSheetWidth} className="m2-form-sheet m2-key-modal" onClose={close} busy={busy} footer={<FormSheetFooter form={formID} onCancel={close} submitLabel="创建 Key" loading={busy || formStatus.busy} disabled={formStatus.disabled} />}>
    <Segmented value={tab} onChange={value => setTab(value as Exclude<KeySheetTab, 'key'>)} options={[{ value: 'models', label: '模型' }, { value: 'protocols', label: '调用格式' }]} ariaLabel="接入 Key 授权区域" />
    <KeyPolicyForm section={tab} formID={formID} onStatusChange={setFormStatus} onSubmit={async policy => {
      setBusy(true)
      try { await onSubmit({ ...policy, status: 'ACTIVE' }) } finally { setBusy(false) }
    }} />
  </Sheet>
}

function EditKeySheet({ item, value, loading, secretError, copied, onCopy, onRetry, saving, onClose, onSubmit }: { item: ClientKey; value: string; loading: boolean; secretError: boolean; copied: boolean; onCopy: () => void; onRetry: () => void; saving: boolean; onClose: () => void; onSubmit: (policy: KeyPolicy) => Promise<void> }) {
  const formID = useId()
  const [formStatus, setFormStatus] = useState<KeyFormStatus>({ busy: false, disabled: true })
  const [tab, setTab] = useState<KeySheetTab>('key')
  return <Sheet open title="接入 Key 设置" width={managementSheetWidth} className="m2-form-sheet m2-key-modal" onClose={onClose} busy={saving} footer={tab === 'key' ? <div className="m2-form-sheet-footer"><div className="m2-form-actions"><Button variant="quiet" size="sm" onClick={onClose}>关闭</Button></div></div> : <FormSheetFooter form={formID} onCancel={onClose} submitLabel="保存" loading={saving || formStatus.busy} disabled={formStatus.disabled} />}>
    <Segmented value={tab} onChange={value => setTab(value as KeySheetTab)} options={[{ value: 'key', label: 'Key 信息' }, { value: 'models', label: '模型' }, { value: 'protocols', label: '调用格式' }]} ariaLabel="接入 Key 设置区域" />
    {tab === 'key' ? <KeyOverview item={item} value={value} loading={loading} secretError={secretError} copied={copied} onCopy={onCopy} onRetry={onRetry} /> : <KeyPolicyForm section={tab} formID={formID} initial={item} onStatusChange={setFormStatus} onSubmit={onSubmit} />}
  </Sheet>
}

function KeyOverview({ item, value, loading, secretError, copied, onCopy, onRetry }: { item: ClientKey; value: string; loading: boolean; secretError: boolean; copied: boolean; onCopy: () => void; onRetry: () => void }) {
  return <div className="m2-key-overview"><div className="m2-key-detail"><div className="m2-key-detail-head"><span>完整 Key</span><Button type="button" size="sm" variant="quiet" onClick={onCopy} disabled={!value}><Copy size={14} />{copied ? '已复制' : '复制 Key'}</Button></div>{loading && <LoadingState label="正在读取完整 Key…" />}{secretError && <ErrorState compact message="完整 Key 读取失败。" onRetry={onRetry} />}{value && <code>{value}</code>}</div><DetailRow label="Key 前缀" value={item.key_prefix} mono /><DetailRow label="状态" value={item.status === 'ACTIVE' ? '启用' : '停用'} /></div>
}

function KeyPolicyForm({ section, formID, initial, onStatusChange, onSubmit }: { section: Exclude<KeySheetTab, 'key'>; formID: string; initial?: ClientKey; onStatusChange: (status: KeyFormStatus) => void; onSubmit: (payload: KeyPolicy) => Promise<void> }) {
  const { api, tenant, sessionId } = useOperatorSession()
  const [selectedProtocolIDs, setSelectedProtocolIDs] = useState<string[]>([])
  const [selectedModelIDs, setSelectedModelIDs] = useState<string[]>([])
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const [uncertain, setUncertain] = useState(false)
  const protocolInitialized = useRef(false)
  const modelInitialized = useRef(false)
  const protocols = useClientProtocols()
  const models = useInfiniteQuery({ queryKey: ['key-model-options', sessionId, tenant!.id], initialPageParam: undefined as string | undefined, queryFn: async ({ pageParam, signal }) => {
    const params = new URLSearchParams({ limit: '100' }); if (pageParam) params.set('after', pageParam)
    return readList(await api!.get<unknown>(`/operator/v1/tenants/${tenant!.id}/public-models?${params}`, signal), item => readPublicModel(item, tenant!.id))
  }, getNextPageParam: page => page.next_after || undefined })
  const options = useMemo(() => models.data?.pages.flatMap(page => page.data) ?? [], [models.data])
  const modelsComplete = !models.isPending && !models.isFetchingNextPage && !models.hasNextPage && !models.error
  const protocolOptions = useMemo(() => [...protocols.options, ...(initial?.allowed_protocols ?? []).filter(id => !protocols.options.some(option => option.id === id)).map(id => ({ id, label: `${protocolDisplayName(id)}（不可用）`, disabled: true }))], [initial?.allowed_protocols, protocols.options])
  const protocolSelectionIsAll = protocols.options.length > 0 && selectedProtocolIDs.length === protocols.options.length && protocols.options.every(option => selectedProtocolIDs.includes(option.id))
  const formDisabled = uncertain || !modelsComplete || !options.length || !!models.error || protocols.isPending || !protocols.complete || !protocols.options.length
  useEffect(() => {
    if (protocolInitialized.current || !protocols.complete) return
    const available = protocols.options.map(option => option.id)
    const initialSelection = initial?.protocol_mode === 'SELECTED'
      ? (initial.allowed_protocols ?? []).filter(id => protocolOptions.some(option => option.id === id))
      : available
    setSelectedProtocolIDs(initialSelection)
    protocolInitialized.current = true
  }, [initial, protocols.complete, protocols.options, protocolOptions])
  useEffect(() => {
    if (models.hasNextPage && !models.isFetchingNextPage && !models.isPending && !models.error) void models.fetchNextPage()
  }, [models])
  useEffect(() => {
    if (modelInitialized.current || !modelsComplete) return
    const initialSelection = initial?.allowed_models?.length ? options.filter(option => initial.allowed_models.includes(option.public_id)).map(option => option.id) : options.map(option => option.id)
    setSelectedModelIDs(initialSelection)
    modelInitialized.current = true
  }, [initial, modelsComplete, options])
  useEffect(() => { onStatusChange({ busy, disabled: formDisabled }) }, [busy, formDisabled, onStatusChange])
  async function submit(event: FormEvent) {
    event.preventDefault()
    if (busy || uncertain) return
    if (!selectedProtocolIDs.length) { setError('请至少选择一个可用的调用格式。'); return }
    if (selectedProtocolIDs.some(id => !protocols.options.some(option => option.id === id))) { setError('请取消不可用的调用格式后再保存。'); return }
    if (!selectedModelIDs.length) { setError('请至少选择一个可用模型。'); return }
    setBusy(true); setError('')
    try { await onSubmit({ protocol_mode: protocolSelectionIsAll ? 'ALL' : 'SELECTED', allowed_protocols: protocolSelectionIsAll ? [] : selectedProtocolIDs, allowed_public_model_ids: selectedModelIDs }) }
    catch (cause) { setError(errorMessage(cause, '保存失败，请刷新后重试。')); setUncertain(cause instanceof OperatorError && (cause.outcomeUnknown || cause.status === 409)) }
    finally { setBusy(false) }
  }
  function toggleProtocol(id: string) {
    setSelectedProtocolIDs(previous => previous.includes(id) ? previous.filter(value => value !== id) : [...previous, id])
    setError('')
  }
  function toggleModel(id: string) {
    setSelectedModelIDs(previous => previous.includes(id) ? previous.filter(value => value !== id) : [...previous, id])
    setError('')
  }
  const choiceDisabled = busy || uncertain || formDisabled
  return <form id={formID} className="m2-key-form" onSubmit={submit}>
    {section === 'protocols' && <FormSection title="调用格式" className="m2-key-models" action={<div className="m2-key-section-action"><span className="m2-key-selection-count">已选 {selectedProtocolIDs.length} / {protocols.options.length}</span><div className="m2-key-selection-actions"><Button type="button" variant="quiet" size="sm" onClick={() => { setSelectedProtocolIDs(protocols.options.map(option => option.id)); setError('') }} disabled={choiceDisabled || !protocols.options.length}>全选</Button><Button type="button" variant="quiet" size="sm" onClick={() => { setSelectedProtocolIDs([]); setError('') }} disabled={choiceDisabled || !selectedProtocolIDs.length}>清空</Button></div></div>}>
      <div className="m2-key-model-options m2-key-protocol-options" role="group" aria-label="调用格式">
        {protocolOptions.map(option => <label className="m2-key-choice" key={option.id}><input type="checkbox" checked={selectedProtocolIDs.includes(option.id)} onChange={() => toggleProtocol(option.id)} disabled={choiceDisabled || ('disabled' in option && option.disabled && !selectedProtocolIDs.includes(option.id))} />{option.label}</label>)}
      </div>
    </FormSection>}
    {section === 'models' && <FormSection title="模型" className="m2-key-models" action={<div className="m2-key-section-action"><span className="m2-key-selection-count">已选 {selectedModelIDs.length} / {options.length}</span><div className="m2-key-selection-actions"><Button type="button" variant="quiet" size="sm" onClick={() => { setSelectedModelIDs(options.map(option => option.id)); setError('') }} disabled={choiceDisabled || !options.length}>全选</Button><Button type="button" variant="quiet" size="sm" onClick={() => { setSelectedModelIDs([]); setError('') }} disabled={choiceDisabled || !selectedModelIDs.length}>清空</Button></div></div>}>
      <div className="m2-key-model-options" role="group" aria-label="模型">
        {options.map(option => <label className="m2-key-choice" key={option.id}><input type="checkbox" checked={selectedModelIDs.includes(option.id)} onChange={() => toggleModel(option.id)} disabled={choiceDisabled} />{option.public_id}{option.status === 'DISABLED' ? ' · 已停用' : ''}</label>)}
      </div>
    </FormSection>}
    {models.isPending && <LoadingState label="读取模型…" />}
    {!models.isPending && !models.error && !options.length && <p className="m2-muted">请先在渠道中添加模型。</p>}
    {models.isFetchingNextPage && <LoadingState label="读取更多模型…" />}
    {(protocols.error || models.error) && <ErrorState message={protocols.error ? '读取调用格式失败。' : '读取模型失败。'} compact onRetry={() => { if (protocols.error) void protocols.refetch(); if (models.error) void models.refetch() }} />}
    {error && <ErrorState message={error} compact />}
  </form>
}

function CreatedKeyModal({ value, onClose }: { value: CreatedClientKey; onClose: () => void }) {
  const [copied, setCopied] = useState(false)
  const [error, setError] = useState('')
  async function copy() { try { await navigator.clipboard.writeText(value.client_key); setCopied(true); setError('') } catch { setError('无法访问剪贴板，请手动选中并复制。') } }
  return <Modal open title="接入 Key 已创建" onClose={onClose} footer={<div className="m2-dialog-actions"><Button variant="quiet" size="sm" onClick={onClose}>完成</Button><Button variant="primary" size="sm" onClick={() => void copy()}><Copy size={14} />{copied ? '已复制' : '复制 Key'}</Button></div>}>
    <div className="m2-created-key"><p>已创建，可在列表中查看并复制。</p><code>{value.client_key}</code>{error && <ErrorState message={error} compact />}</div>
  </Modal>
}

function errorMessage(error: unknown, fallback: string) { return error instanceof OperatorError ? error.outcomeUnknown ? '写入结果未知，请关闭窗口并刷新列表核实，避免重复提交。' : error.status === 409 ? '配置已被其他操作修改，请刷新后重试。' : error.message : fallback }
