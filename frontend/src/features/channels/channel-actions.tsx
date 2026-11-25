import { Activity, Boxes, Pencil, RefreshCw, Trash2 } from 'lucide-react'
import { ResourceRowActions, ResourceStatusAction } from '@/shared/ui'
import type { Channel } from '@/shared/domain/channels'
import type { ChannelsController } from './use-channels'

export function ChannelActions({ channel, controller, onOpenStatistics }: { channel: Channel; controller: ChannelsController; onOpenStatistics: () => void }) {
  const active = channel.status === 'ACTIVE'
  const statusBusy = !!controller.statusBusy[channel.id]
  const disabled = controller.bulkBusy || statusBusy
  return <ResourceRowActions
    label={channel.name}
    leadingAction={<ResourceStatusAction
      label={channel.name}
      active={active}
      busy={statusBusy}
      disabled={disabled}
      className="m2-channel-status-action"
      onChange={() => void controller.toggleChannelStatus(channel)}
    />}
    primaryAction={{ label: `编辑渠道 ${channel.name}`, icon: <Pencil size={15} />, onSelect: () => controller.openChannel(channel) }}
    disabled={disabled}
    actions={[
      { key: 'statistics', label: '查看调用状态', icon: <Activity size={15} />, onSelect: onOpenStatistics },
      { key: 'models', label: '查看渠道模型', icon: <Boxes size={15} />, onSelect: () => controller.openChannel(channel, 'models') },
      { key: 'refresh', label: '刷新渠道数据', icon: <RefreshCw size={15} />, onSelect: controller.refreshChannels },
      { key: 'delete', label: '删除渠道', icon: <Trash2 size={15} />, onSelect: () => controller.requestDeletion([channel]), destructive: true },
    ]}
  />
}
