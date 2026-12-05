import { useState, type ReactNode } from 'react'
import { GripVertical } from 'lucide-react'
import { ResourceTable, ResourceTableHeader, TableCheckbox } from '@/shared/ui'
import { ChannelRuntimeCell, useChannelRuntimes } from '@/shared/components/channel-runtime'
import { ProtocolIcon } from '@/shared/components/protocol-icon'
import { channelPlugin, channelPluginName, type Channel } from '@/shared/domain/channels'
import { ChannelActions } from './channel-actions'
import { useChannelDrag } from './use-channel-drag'
import { ChannelLatencyCell, ChannelStatisticsCell, ChannelSuccessCell, useChannelStatistics } from './statistics'
import { type ChannelsController } from './use-channels'
import './channel-table.css'

export type ChannelTableProps = {
  controller: ChannelsController
  channels: Channel[]
  runtime: ReturnType<typeof useChannelRuntimes>
  statistics: ReturnType<typeof useChannelStatistics>
  drag: ReturnType<typeof useChannelDrag>
  selectAll: ReactNode
}

export function ChannelDragHandle({ channel, drag, disabled }: { channel: Channel; drag: ReturnType<typeof useChannelDrag>; disabled: boolean }) {
  return <button type="button" className="m2-channel-drag-handle" aria-label={`调整 ${channel.name} 的顺序`} aria-describedby="channel-order-help" title="拖动排序，也可用上下方向键移动" disabled={disabled} onPointerDown={event => drag.onPointerDown(event, channel.id)} onPointerMove={drag.onPointerMove} onPointerUp={drag.onPointerUp} onPointerCancel={drag.onPointerCancel} onLostPointerCapture={drag.onPointerCancel} onKeyDown={event => drag.onKeyDown(event, channel.id)}><GripVertical size={18} strokeWidth={2.25} aria-hidden="true" /></button>
}

export function ChannelControlRail({ order, selection, selectionFirst = false, className = '' }: { order: ReactNode; selection: ReactNode; selectionFirst?: boolean; className?: string }) {
  return <div className={`m2-channel-control-rail${selectionFirst ? ' is-selection-first' : ''}${className ? ` ${className}` : ''}`}>
    <span className="m2-channel-control-slot m2-channel-control-slot--order">{order}</span>
    <span className="m2-channel-control-slot m2-channel-control-slot--selection">{selection}</span>
  </div>
}

/** Reusable table view for upstream channels. */
export function ChannelTable({ controller, channels, runtime, statistics, drag, selectAll }: ChannelTableProps) {
  return <ResourceTable label="上游渠道列表" className="m2-channel-resource-table m2-resource-directory-table">
    <colgroup>
      <col className="m2-channel-controls-col" />
      <col className="m2-channel-name-col" />
      <col className="m2-channel-protocol-col" />
      <col className="m2-channel-runtime-col" />
      <col className="m2-channel-latency-col" />
      <col className="m2-channel-statistics-col" />
      <col className="m2-channel-actions-col" />
    </colgroup>
    <ResourceTableHeader cells={[
      { key: 'controls', className: 'm2-channel-controls-cell', label: <ChannelControlRail order={null} selection={selectAll} /> },
      { key: 'name', className: 'm2-channel-name-cell', label: '渠道名称' },
      { key: 'protocol', className: 'm2-channel-protocol-cell', label: '协议' },
      { key: 'runtime', className: 'm2-channel-runtime-cell-wrap', label: '当前并发' },
      { key: 'latency', className: 'm2-channel-latency-cell', label: '响应耗时' },
      { key: 'statistics', className: 'm2-channel-statistics-cell', label: '成功率 / 24h 状态' },
      { key: 'actions', className: 'm2-channel-actions-cell m2-resource-actions-cell', label: '操作' },
    ]} />
    <tbody>{channels.map(channel => (
      <ChannelRow key={channel.id} channel={channel} controller={controller} runtime={runtime} statistics={statistics} drag={drag} canDrag={channels.length > 1} />
    ))}</tbody>
  </ResourceTable>
}

export function channelHost(baseURL: string | undefined): string {
  if (!baseURL) return '未填写地址'
  try { return new URL(baseURL).host || '未填写地址' } catch { return '地址格式有误' }
}

export function ChannelPluginMark({ channel, plugins }: { channel: Channel; plugins: ChannelsController['plugins'] }) {
  const plugin = channelPlugin(channel, plugins)
  return <span className="m2-channel-plugin-mark" aria-hidden="true"><ProtocolIcon protocol={channel.protocol} plugin={plugin} /></span>
}

type ChannelRowProps = {
  channel: Channel
  controller: ChannelsController
  runtime: ReturnType<typeof useChannelRuntimes>
  statistics: ReturnType<typeof useChannelStatistics>
  drag: ReturnType<typeof useChannelDrag>
  canDrag: boolean
}

function ChannelRow({ channel, controller, runtime, statistics, drag, canDrag }: ChannelRowProps) {
  const [statisticsOpen, setStatisticsOpen] = useState(false)
  const selected = controller.selectedIDs.has(channel.id)
  const pluginName = channelPluginName(channel, controller.plugins)
  return (
    <tr className={`m2-channel-row${selected ? ' is-selected' : ''}${drag.dragging === channel.id ? ' is-dragging' : ''}`} data-channel-id={channel.id} data-drop-placement={drag.drop?.target === channel.id ? drag.drop.placement : undefined}>
      <td className="m2-channel-controls-cell">
        <ChannelControlRail order={<ChannelDragHandle channel={channel} drag={drag} disabled={!canDrag} />} selection={<TableCheckbox label={`选择渠道 ${channel.name}`} checked={selected} disabled={controller.bulkBusy} onChange={checked => controller.toggleChannelSelection(channel.id, checked)} />} />
      </td>
      <td className="m2-channel-name-cell">
        <div className="m2-channel-name-content">
          <ChannelPluginMark channel={channel} plugins={controller.plugins} />
          <div className="m2-channel-identity">
            <div className="m2-table-primary">
              <button type="button" disabled={controller.bulkBusy} title={channel.name} onClick={() => controller.openChannel(channel)}>{channel.name}</button>
            </div>
            <span className="m2-channel-host" title={channel.base_url || undefined}>{channelHost(channel.base_url)}</span>
          </div>
        </div>
      </td>
      <td className="m2-channel-protocol-cell"><span className="m2-channel-protocol-tag" title={pluginName}>{pluginName}</span></td>
      <td className="m2-channel-runtime-cell-wrap">
        <ChannelRuntimeCell channel={channel} snapshot={runtime.data?.[channel.id]} loading={runtime.isPending || runtime.isFetching} failed={runtime.isError} />
      </td>
      <td className="m2-channel-latency-cell"><ChannelLatencyCell count={statistics.data?.[channel.id]} /></td>
      <td className="m2-channel-statistics-cell">
        <div className="m2-channel-health-stack">
          <ChannelSuccessCell count={statistics.data?.[channel.id]} loading={statistics.isPending} failed={statistics.isError} />
          <ChannelStatisticsCell channel={channel} query={statistics} runtime={runtime.data?.[channel.id]} open={statisticsOpen} onOpenChange={setStatisticsOpen} />
        </div>
      </td>
      <td className="m2-channel-actions-cell m2-resource-actions-cell">
        <ChannelActions channel={channel} controller={controller} onOpenStatistics={() => setStatisticsOpen(true)} />
      </td>
    </tr>
  )
}
