import { Pencil, Trash2 } from 'lucide-react'
import type { Channel } from '@/shared/domain/channels'
import type { ModelRouting } from '@/shared/domain/models'
import type { ProviderPlugin } from '@/shared/domain/plugins'
import { ResourceRowActions, ResourceStatusAction, TableCheckbox } from '@/shared/components/resource-actions'
import { ResourceCard } from '@/shared/components/resource-directory'
import { ChannelIcon } from './editor'

export type ModelDisplayProps = {
  entry: ModelRouting
  channels: ReadonlyMap<string, Channel>
  plugins: ProviderPlugin[]
  concurrency?: number
  runtimeFailed: boolean
  selected: boolean
  selectionDisabled: boolean
  disabled: boolean
  busy: boolean
  onSelect: (selected: boolean) => void
  onEdit: () => void
  onDelete: () => void
  onStatusChange: (enabled: boolean) => void
}

function ModelSelection({ entry, selected, selectionDisabled, onSelect }: ModelDisplayProps) {
  return <TableCheckbox label={`选择模型 ${entry.model.public_id}`} checked={selected} onChange={onSelect} disabled={selectionDisabled} />
}

function ModelName({ entry, disabled, onEdit }: ModelDisplayProps) {
  return <button type="button" className="m2-model-name" title={entry.model.public_id} onClick={onEdit} disabled={disabled}>{entry.model.public_id}</button>
}

function ModelChannels({ entry: { routes }, channels, plugins }: ModelDisplayProps) {
  const active = routes.filter(route => route.status === 'ACTIVE' && channels.get(route.channel_id)?.status === 'ACTIVE').length
  return <div className="m2-model-channel-summary">
    {routes.length ? <>
      <div className="m2-model-channel-names">
        {routes.slice(0, 2).map(route => {
          const channel = channels.get(route.channel_id)
          return <span key={route.channel_id} title={channel?.name ?? '渠道已移除'}>{channel && <ChannelIcon channel={channel} plugins={plugins} />}<span>{channel?.name ?? '渠道已移除'}</span></span>
        })}
        {routes.length > 2 && <span title={routes.slice(2).map(route => channels.get(route.channel_id)?.name ?? '渠道已移除').join('、')}>+{routes.length - 2}</span>}
      </div>
      <small>{active} / {routes.length} 个已启用</small>
    </> : <span className="m2-muted">待关联渠道</span>}
  </div>
}

function runtimeTitle(failed: boolean) {
  return failed ? '运行时刷新失败，显示最近一次占用' : '该模型在所有渠道合计的执行中任务数'
}

function ModelRuntime({ concurrency, runtimeFailed }: ModelDisplayProps) {
  return <span className="m2-model-runtime-value">{concurrency ?? '—'}{runtimeFailed && concurrency !== undefined ? '*' : ''}</span>
}

function ModelStatus({ entry: { model }, busy, disabled, onStatusChange }: ModelDisplayProps) {
  return <ResourceStatusAction label={`模型 ${model.public_id}`} active={model.status === 'ACTIVE'} busy={busy} disabled={disabled} onChange={onStatusChange} />
}

function ModelActions(props: ModelDisplayProps & { includeStatus?: boolean }) {
  const { entry: { model }, disabled, onEdit, onDelete, includeStatus } = props
  return <ResourceRowActions
    label={model.public_id}
    disabled={disabled}
    leadingAction={includeStatus ? <ModelStatus {...props} /> : undefined}
    primaryAction={{ label: `编辑模型 ${model.public_id}`, icon: <Pencil size={15} />, onSelect: onEdit }}
    actions={[{ key: 'delete', label: '删除模型', icon: <Trash2 size={15} />, destructive: true, onSelect: onDelete }]}
  />
}

export function ModelRow(props: ModelDisplayProps) {
  return <tr className={`m2-model-row${props.selected ? ' is-selected' : ''}`}>
    <td className="m2-resource-select-cell"><ModelSelection {...props} /></td>
    <td><ModelName {...props} /></td>
    <td><ModelChannels {...props} /></td>
    <td title={runtimeTitle(props.runtimeFailed)}><ModelRuntime {...props} /></td>
    <td className="m2-resource-actions-cell"><ModelActions {...props} includeStatus /></td>
  </tr>
}

export function ModelCard(props: ModelDisplayProps) {
  return <ResourceCard aria-label={props.entry.model.public_id} className={`m2-model-card${props.selected ? ' is-selected' : ''}`}>
    <header className="m2-model-card-header">
      <div className="m2-model-card-identity"><ModelSelection {...props} /><h2><ModelName {...props} /></h2></div>
      <ModelActions {...props} includeStatus />
    </header>
    <div className="m2-model-card-details">
      <div className="m2-model-card-channels"><span className="m2-model-card-label">关联渠道</span><ModelChannels {...props} /></div>
      <div className="m2-model-card-runtime" title={runtimeTitle(props.runtimeFailed)}><span className="m2-model-card-label">执行中</span><ModelRuntime {...props} /></div>
    </div>
  </ResourceCard>
}
