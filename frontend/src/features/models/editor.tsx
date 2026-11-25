import { useMemo, useState, type FormEvent } from 'react'
import { Plus, Settings2, Trash2 } from 'lucide-react'
import { useOperatorSession } from '@/app/session'
import { OperatorError, operatorInt64 } from '@/shared/api/transport'
import { channelPlugin, type Channel } from '@/shared/domain/channels'
import { createUUID } from '@/shared/domain/uuid'
import type { ProviderPlugin } from '@/shared/domain/plugins'
import { ProtocolIcon } from '@/shared/components/protocol-icon'
import { Button, IconButton, SearchInput, TextInput } from '@/shared/components/primitives'
import { ErrorState, ResourceCursorPagination } from '@/shared/components/feedback'
import { FormSection, FormSheetFooter, managementSheetWidth, Modal, Sheet } from '@/shared/components/structure'
import { ResourceTable, ResourceTableHeader } from '@/shared/components/resource-table'
import { TableCheckbox } from '@/shared/components/resource-actions'
import { Select } from '@/shared/components/select'
import { Switch } from '@/shared/components/switch'
import { readPublicModel, type ModelRouting } from '@/shared/domain/models'
import { channelModelInventory, eligibleModelChannels, type ConfiguredUpstream } from './model-options'

export function writeError(error: unknown): string {
  if (error instanceof OperatorError && error.outcomeUnknown) return '保存结果未知，请关闭后刷新核对，不要重复提交。'
  if (error instanceof OperatorError && error.status === 409) return error.message || '配置已变化，请刷新后重试。'
  return error instanceof Error ? error.message : '保存失败，请重试。'
}

export function ChannelIcon({ channel, plugins }: { channel: Channel; plugins: ProviderPlugin[] }) {
  const plugin = channelPlugin(channel, plugins)
  return <span className="m2-model-channel-icon"><ProtocolIcon protocol={channel.protocol} plugin={plugin} size={18} /></span>
}

type DraftRoute = { key: string; channel: string; upstream: string; priority: string; weight: string; status: 'ACTIVE' | 'DISABLED'; template: string }
type Props = { entry?: ModelRouting; channels: Channel[]; entries: ModelRouting[]; plugins: ProviderPlugin[]; onClose: () => void; onSaved: () => void }
const pageSize = 10
const validNumber = (value: string, minimum = 0) => /^\d+$/.test(value) && Number(value) >= minimum && Number(value) <= 1000000

export function ModelEditor({ entry, channels, entries, plugins, onClose, onSaved }: Props) {
  const { api, tenant } = useOperatorSession()
  const inventory = channelModelInventory(entries)
  const eligible = eligibleModelChannels(channels, inventory, entry)
  const [name, setName] = useState(entry?.model.public_id ?? ''), [enabled, setEnabled] = useState(entry?.model.status !== 'DISABLED')
  const [routes, setRoutes] = useState<DraftRoute[]>(() => entry?.routes.map(route => ({ key: route.channel_id, channel: route.channel_id, upstream: route.upstream_model_id, priority: String(route.priority), weight: String(route.weight), status: route.status, template: route.template_revision ?? '' })) ?? [])
  const [search, setSearch] = useState(''), [page, setPage] = useState(0)
  const [addOpen, setAddOpen] = useState(false)
  const [dirty, setDirty] = useState(false), [busy, setBusy] = useState(false), [blocked, setBlocked] = useState(false), [error, setError] = useState('')
  const available = eligible.filter(channel => !routes.some(route => route.channel === channel.id))
  const matching = routes.filter(route => `${channels.find(channel => channel.id === route.channel)?.name ?? ''} ${route.upstream}`.toLocaleLowerCase().includes(search.trim().toLocaleLowerCase()))
  const lastPage = Math.max(0, Math.ceil(matching.length / pageSize) - 1), currentPage = Math.min(page, lastPage)
  const visible = matching.slice(currentPage * pageSize, (currentPage + 1) * pageSize)
  function update(key: string, changes: Partial<DraftRoute>) { setDirty(true); setRoutes(current => current.map(route => route.key === key ? { ...route, ...changes } : route)) }
  function targetFields(model: ConfiguredUpstream) { return { upstream: model.name, template: model.template } }
  function routeDefaults(channel: Channel) { return { priority: String(channel.priority ?? 0), weight: String(channel.weight ?? 1) } }
  function addSelected(selections: { channel: Channel; upstream: ConfiguredUpstream }[]) {
    if (!selections.length) return
    setDirty(true); setSearch(''); setPage(Math.floor((routes.length + selections.length - 1) / pageSize)); setAddOpen(false)
    setRoutes(current => [...current, ...selections.map(({ channel, upstream }) => ({ key: createUUID(), channel: channel.id, ...targetFields(upstream), ...routeDefaults(channel), status: 'ACTIVE' as const }))])
  }
  async function submit(event: FormEvent) {
    event.preventDefault()
    if (busy || blocked) return
    setError('')
    if (!name.trim()) { setError('请填写模型名称。'); return }
    if (routes.some(route => !inventory.get(route.channel)?.some(model => model.name === route.upstream))) { setError('请选择渠道已配置的上游模型；新增上游模型请到渠道中添加映射。'); return }
    if (routes.some(route => !validNumber(route.priority) || !validNumber(route.weight, 1))) { setError('优先级为 0–1000000，权重为 1–1000000 的整数。'); return }
    if (new Set(routes.map(route => route.channel)).size !== routes.length) { setError('同一个渠道只能关联一次。'); return }
    const routePayload = routes.map(route => {
      const channel = channels.find(item => item.id === route.channel)
      return channel ? { channel_id: route.channel, expected_channel_version: operatorInt64(channel.config_version), upstream_model_id: route.upstream, priority: Number(route.priority), weight: Number(route.weight), status: route.status, ...(route.template ? { template_revision: route.template } : {}) } : null
    })
    if (routePayload.some(route => route === null)) { setError('有渠道已从列表中移除，请刷新模型列表后重试。'); return }
    setBusy(true)
    try {
      const payload = { public_id: name.trim(), status: enabled ? 'ACTIVE' : 'DISABLED', ...(entry ? { model_id: entry.model.id, expected_updated_at: entry.model.updated_at } : {}), routes: routePayload }
      readPublicModel(await api!.post(`/operator/v1/tenants/${tenant!.id}/model-configurations`, payload), tenant!.id, true)
      onSaved()
    } catch (cause) { setError(writeError(cause)); setBlocked(cause instanceof OperatorError && (cause.outcomeUnknown || cause.status === 409)) }
    finally { setBusy(false) }
  }
  return <Sheet open title={entry ? '编辑模型' : '添加模型'} width={managementSheetWidth} className="m2-form-sheet m2-model-sheet" onClose={onClose} dirty={dirty} busy={busy} footer={<FormSheetFooter form="model-configuration" onCancel={onClose} submitLabel="保存模型" loading={busy} disabled={blocked || !dirty} status={error || (dirty ? '有未保存的修改' : '')} />}>
    <form id="model-configuration" className="m2-model-form" onSubmit={event => void submit(event)}>
      <fieldset disabled={busy || blocked}>
        <FormSection title="模型信息" description="下游请求使用这个公开模型名称。" action={<div className="m2-model-section-toggle"><Switch label="启用模型" checked={enabled} onChange={value => { setEnabled(value); setDirty(true) }} /></div>} className="m2-model-identity">
          <label className="m2-field"><span className="m2-field-label">模型名称<em>*</em></span><TextInput aria-label="模型名称" value={name} maxLength={256} required placeholder="例如 gpt-image-2-1k" onChange={event => { setName(event.target.value); setDirty(true) }} /></label>
        </FormSection>
        <FormSection title={<>关联渠道 <em>{routes.length}</em></>} description="模型请求会按优先级选择渠道；同级按权重分配。修改只作用于这个模型。" action={<Button type="button" size="sm" onClick={() => setAddOpen(true)} disabled={!available.length || routes.length >= 100}><Plus size={14} />添加渠道</Button>} className="m2-model-routes">
          <div className="m2-model-route-toolbar"><SearchInput label="搜索关联渠道" placeholder="搜索渠道或上游模型" value={search} onChange={value => { setSearch(value); setPage(0) }} /></div>
          {!routes.length ? <div className="m2-model-route-empty">{eligible.length ? '添加已配置模型的渠道，建立调用关联。' : '暂无可关联的渠道，请先在渠道页配置上游模型。'}</div> : <>
            <ResourceTable label="关联渠道" className="m2-resource-directory-table m2-model-route-table" footer={matching.length > pageSize ? <div className="m2-model-pagination"><span>{currentPage * pageSize + 1}–{Math.min((currentPage + 1) * pageSize, matching.length)} / {matching.length} 个渠道</span><ResourceCursorPagination canGoPrevious={currentPage > 0} canGoNext={currentPage < lastPage} onPrevious={() => setPage(currentPage - 1)} onNext={() => setPage(currentPage + 1)} /></div> : undefined} empty={!matching.length ? '没有匹配的渠道。' : undefined}>
              <colgroup><col className="m2-model-route-channel-col" /><col className="m2-model-route-upstream-col" /><col className="m2-model-route-priority-col" /><col className="m2-model-route-weight-col" /><col className="m2-model-route-status-col" /><col className="m2-model-route-actions-col" /></colgroup>
              <ResourceTableHeader cells={[{ key: 'channel', label: '渠道' }, { key: 'upstream-model', label: '实际调用模型' }, { key: 'priority', label: '优先级' }, { key: 'weight', label: '权重' }, { key: 'status', label: '启用' }, { key: 'actions', className: 'm2-resource-actions-cell', ariaLabel: '操作' }]} />
              <tbody>{visible.map(route => {
                const index = routes.indexOf(route) + 1
                const channel = channels.find(item => item.id === route.channel)
                if (!channel) return null
                const configured = inventory.get(route.channel) ?? []
                return <tr key={route.key} aria-label={`渠道配置 ${index}`}>
                  <td data-label="渠道"><Select aria-label={`渠道 ${index}`} value={route.channel} onValueChange={value => {
                    const models = inventory.get(value) ?? [], model = models.find(item => item.name === route.upstream) ?? models[0]
                    const targetChannel = channels.find(item => item.id === value)
                    if (model && targetChannel) update(route.key, { channel: value, ...targetFields(model), ...routeDefaults(targetChannel) })
                  }} options={eligible.map(item => ({ value: item.id, label: `${item.name}${item.status !== 'ACTIVE' ? ' · 已停用' : ''}`, icon: <ChannelIcon channel={item} plugins={plugins} />, disabled: routes.some(other => other.key !== route.key && other.channel === item.id) }))} /></td>
                  <td data-label="实际调用模型"><Select aria-label={`实际调用模型 ${index}`} value={route.upstream} onValueChange={value => { const model = configured.find(item => item.name === value); if (model) update(route.key, targetFields(model)) }} options={configured.map(model => ({ value: model.name, label: model.name }))} /></td>
                  <td className="m2-model-route-number-cell" data-label="优先级"><TextInput aria-label={`优先级 ${index}`} type="number" min={0} max={1000000} step={1} required value={route.priority} onChange={event => update(route.key, { priority: event.target.value })} /></td>
                  <td className="m2-model-route-number-cell" data-label="权重"><TextInput aria-label={`权重 ${index}`} type="number" min={1} max={1000000} step={1} required value={route.weight} onChange={event => update(route.key, { weight: event.target.value })} /></td>
                  <td data-label="启用"><Switch label={`启用渠道关联 ${index}`} checked={route.status === 'ACTIVE'} onChange={value => update(route.key, { status: value ? 'ACTIVE' : 'DISABLED' })} /></td>
                  <td className="m2-resource-actions-cell" data-label="操作"><div className="m2-model-route-actions"><IconButton type="button" label={`打开渠道设置 ${index}`} onClick={() => { window.location.assign(`/channels?channel=${channel.id}`) }}><Settings2 size={16} /></IconButton><IconButton type="button" label={`移除渠道关联 ${index}`} onClick={() => { setRoutes(current => current.filter(item => item.key !== route.key)); setDirty(true) }}><Trash2 size={16} /></IconButton></div></td>
                </tr>
              })}</tbody>
            </ResourceTable>
          </>}
        </FormSection>
      </fieldset>
      {error && <ErrorState message={error} compact />}
    </form>
    {addOpen && <AddChannelsModal channels={available} inventory={inventory} modelName={name} entry={entry} plugins={plugins} onClose={() => setAddOpen(false)} onConfirm={addSelected} />}
  </Sheet>
}

function AddChannelsModal({ channels, inventory, modelName, entry, plugins, onClose, onConfirm }: {
  channels: Channel[]
  inventory: Map<string, ConfiguredUpstream[]>
  modelName: string
  entry?: ModelRouting
  plugins: ProviderPlugin[]
  onClose: () => void
  onConfirm: (selections: { channel: Channel; upstream: ConfiguredUpstream }[]) => void
}) {
  const recommendations = useMemo(() => {
    const previous = new Set(entry?.routes.map(route => route.upstream_model_id) ?? [])
    return new Map(channels.map(channel => {
      const models = inventory.get(channel.id) ?? []
      return [channel.id, models.find(model => model.name === modelName.trim() || previous.has(model.name))?.name ?? '']
    }))
  }, [channels, entry, inventory, modelName])
  const [selected, setSelected] = useState<Set<string>>(() => new Set())
  const [upstreams, setUpstreams] = useState<Map<string, string>>(() => new Map(recommendations))
  const [error, setError] = useState('')
  function toggle(channelID: string, checked: boolean) {
    setSelected(current => { const next = new Set(current); if (checked) next.add(channelID); else next.delete(channelID); return next })
    setError('')
  }
  function toggleAll(checked: boolean) {
    setSelected(checked ? new Set(channels.map(channel => channel.id)) : new Set())
    setError('')
  }
  const allSelected = channels.length > 0 && selected.size === channels.length
  const someSelected = selected.size > 0 && !allSelected
  function confirm() {
    const selections = channels.filter(channel => selected.has(channel.id)).map(channel => ({ channel, upstream: (inventory.get(channel.id) ?? []).find(model => model.name === upstreams.get(channel.id)) }))
    if (!selections.length) { setError('请至少选择一个渠道。'); return }
    if (selections.some(item => !item.upstream)) { setError('请为已选择的每个渠道确认上游模型。'); return }
    onConfirm(selections as { channel: Channel; upstream: ConfiguredUpstream }[])
  }
  return <Modal open title="添加关联渠道" width="620px" className="m2-model-add-channels-modal" onClose={onClose} footer={<div className="m2-form-actions"><Button type="button" size="sm" variant="quiet" onClick={onClose}>取消</Button><Button type="button" size="sm" variant="primary" onClick={confirm} disabled={!selected.size}>添加{selected.size ? ` ${selected.size} 个渠道` : '渠道'}</Button></div>}>
    <p className="m2-model-picker-hint">为模型选择已配置的渠道和对应上游模型。</p>
    <div className="m2-model-picker-toolbar"><TableCheckbox label="全选可用渠道" checked={allSelected} indeterminate={someSelected} onChange={toggleAll} disabled={!channels.length} /><span>{selected.size ? `已选择 ${selected.size} 个渠道` : '选择要参与路由的渠道'}</span></div>
    <div className="m2-model-channel-picker">
      <ResourceTable label="可用渠道" className="m2-resource-directory-table m2-model-picker-table">
        <colgroup><col className="m2-model-picker-select-col" /><col className="m2-model-picker-channel-col" /><col className="m2-model-picker-upstream-col" /></colgroup>
        <ResourceTableHeader cells={[{ key: 'select', className: 'm2-resource-select-cell', label: <TableCheckbox label="全选可用渠道" checked={allSelected} indeterminate={someSelected} onChange={toggleAll} disabled={!channels.length} /> }, { key: 'channel', label: '渠道' }, { key: 'upstream', label: '实际调用模型' }]} />
        <tbody>{channels.map(channel => {
          const models = inventory.get(channel.id) ?? []
          const checked = selected.has(channel.id)
          return <tr className={checked ? 'is-selected' : undefined} key={channel.id}>
            <td className="m2-resource-select-cell" data-label="选择"><TableCheckbox label={`选择渠道 ${channel.name}`} checked={checked} onChange={value => toggle(channel.id, value)} /></td>
            <td data-label="渠道"><div className="m2-model-channel-option-heading"><ChannelIcon channel={channel} plugins={plugins} /><span><strong>{channel.name}</strong><small>{channel.protocol}{channel.status !== 'ACTIVE' ? ' · 已停用' : ''}</small></span></div></td>
            <td data-label="实际调用模型">{checked ? <Select aria-label={`${channel.name} 上游模型`} value={upstreams.get(channel.id) ?? ''} onValueChange={value => { setUpstreams(current => new Map(current).set(channel.id, value)); setError('') }} placeholder="选择上游模型" options={models.map(model => ({ value: model.name, label: model.name }))} /> : <span className="m2-model-channel-option-placeholder">勾选后选择上游模型</span>}</td>
          </tr>
        })}</tbody>
      </ResourceTable>
      {!channels.length && <p className="m2-model-route-empty">没有可添加的渠道。</p>}
    </div>
    {error && <ErrorState message={error} compact />}
  </Modal>
}
