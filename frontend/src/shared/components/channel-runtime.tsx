import { useQuery, useQueryClient } from '@tanstack/react-query'
import { Activity, LoaderCircle } from 'lucide-react'
import { useOperatorSession } from '@/app/session'
import type { Channel, ChannelRuntime, ChannelRuntimeMap } from '@/shared/domain/channels'
import { readChannelRuntimeBatch } from '@/shared/api/operator-catalog'
import { useVisibleRefetchInterval } from '@/shared/query-policy'

export function useChannelRuntimes(channels: Channel[]) {
  const { api, tenant, sessionId } = useOperatorSession()
  const queryClient = useQueryClient()
  const tenantID = tenant?.id
  const channelIDs = channels.map(channel => channel.id).sort()
  const refetchInterval = useVisibleRefetchInterval(5000)
  return useQuery({
    queryKey: ['channel-runtime', sessionId, tenantID, channelIDs] as const,
    enabled: !!api && !!tenantID && channelIDs.length > 0,
    initialData: () => {
      // Adding another page must not discard snapshots already shown in the list.
      const previous = queryClient.getQueryCache().findAll({ queryKey: ['channel-runtime', sessionId, tenantID] })
        .filter(query => query.state.data !== undefined)
        .sort((a, b) => b.state.dataUpdatedAt - a.state.dataUpdatedAt)[0]
      if (!previous) return undefined
      const cached = previous.state.data as ChannelRuntimeMap
      const snapshots: ChannelRuntimeMap = {}
      for (const id of channelIDs) if (cached[id]) snapshots[id] = cached[id]
      return Object.keys(snapshots).length ? snapshots : undefined
    },
    initialDataUpdatedAt: 0,
    queryFn: async ({ signal }) => {
      const snapshots: ChannelRuntimeMap = {}
      // Keep each request bounded and avoid a parallel burst as pages accumulate.
      for (let offset = 0; offset < channelIDs.length; offset += 100) {
        const batch = channelIDs.slice(offset, offset + 100)
        const params = new URLSearchParams({ channel_ids: batch.join(',') })
        Object.assign(snapshots, readChannelRuntimeBatch(await api!.get<unknown>(`/operator/v1/tenants/${encodeURIComponent(tenantID!)}/channels/runtime?${params}`, signal), batch))
      }
      return snapshots
    },
    retry: false,
    refetchInterval,
    refetchOnWindowFocus: false,
  })
}

/** Compact list telemetry. A missing projection must not be presented as a confirmed idle channel. */
export function ChannelRuntimeCell({ channel, snapshot, loading, failed }: { channel: Channel; snapshot?: ChannelRuntime; loading: boolean; failed: boolean }) {
  const hasSnapshot = !!snapshot
  const idle = hasSnapshot && snapshot!.in_flight === 0
  const state = hasSnapshot ? (failed ? 'stale' : idle ? 'idle' : 'ready') : loading ? 'loading' : 'unavailable'
  const label = state === 'ready' || state === 'idle'
    ? `${channel.name} 渠道并发 ${snapshot!.in_flight}`
    : state === 'stale'
      ? `${channel.name} 渠道并发数据已过期，最近值 ${snapshot!.in_flight}`
      : `${channel.name} 渠道并发 ${state === 'loading' ? '读取中' : '暂不可用'}`
  const title = state === 'ready'
    ? `采集于 ${snapshot!.captured_at}`
    : state === 'idle'
      ? `当前没有运行中的任务；采集于 ${snapshot!.captured_at}`
    : state === 'stale'
      ? `最近一次采集于 ${snapshot!.captured_at}，刷新失败`
    : state === 'loading' ? '正在读取调度快照' : '实时调度投影暂未就绪，无法确认当前占用；请求仍由服务端并发控制'
  return <div className={`m2-channel-runtime-cell m2-channel-runtime-cell--${state}`} aria-label={label} title={title}>
    {state === 'loading' ? <LoaderCircle size={14} className="m2-spin" aria-hidden="true" /> : <Activity size={14} aria-hidden="true" />}
    {hasSnapshot && <strong>{snapshot!.in_flight}</strong>}
    {!hasSnapshot && state !== 'loading' && <strong>—</strong>}
    <span className="m2-channel-runtime-limit">/ {channel.max_remote_operations || '不限'}</span>
    {!hasSnapshot && <span className="m2-channel-runtime-state">{state === 'loading' ? '读取中' : '投影未就绪'}</span>}
    {state === 'stale' && <span className="m2-channel-runtime-state">数据已过期</span>}
  </div>
}
