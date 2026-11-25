import { useQuery } from '@tanstack/react-query'
import { RefreshCw, Server } from 'lucide-react'
import { useOperatorSession } from '@/app/session'
import type { PluginDescriptor } from '@/shared/api/types'
import { Button, StatusBadge } from '@/shared/components/primitives'
import { EmptyState, ErrorState, LoadingState } from '@/shared/components/feedback'
import { readPluginRuntime } from './plugin-runtime-data'
import { useVisibleRefetchInterval } from '@/shared/query-policy'

export function PluginRuntime({ entries }: { entries: PluginDescriptor[] }) {
  return <div className="m2-plugin-runtime"><p className="m2-support-note">节点每 15 秒上报实际加载版本；超过 90 秒未上报标为离线。此状态不改变渠道绑定。执行器引用包按其精确引用检查实际加载状态。</p>{entries.map(entry => <RuntimeGroup key={JSON.stringify(entry.manifest.key)} entry={entry} />)}</div>
}

function RuntimeGroup({ entry }: { entry: PluginDescriptor }) {
  const { api, sessionId } = useOperatorSession()
  const key = entry.manifest.key
  const refetchInterval = useVisibleRefetchInterval(15000)
  const query = useQuery({
    queryKey: ['plugin-runtime', sessionId, key.kind, key.id, key.version], enabled: !!api,
    queryFn: async ({ signal }) => readPluginRuntime(await api!.get<unknown>(`/operator/v1/plugins/runtime?${new URLSearchParams({ kind: key.kind, plugin_id: key.id, version: key.version })}`, signal)),
    refetchInterval, retry: false,
  })
  return <section className="m2-plugin-runtime-group">
    <div className="m2-plugin-connections-heading"><h3>{key.kind === 'client' ? 'API 节点' : 'Worker 节点'}</h3><Button variant="quiet" size="sm" disabled={query.isFetching} onClick={() => void query.refetch()}><RefreshCw size={14} className={query.isFetching ? 'm2-spin' : ''} />刷新</Button></div>
    {query.isPending ? <LoadingState label="读取节点状态…" /> : query.error ? <ErrorState message={query.error instanceof Error ? query.error.message || '读取节点状态失败。' : '读取节点状态失败。'} onRetry={() => void query.refetch()} /> : <>
      {!query.data?.nodes.length ? <EmptyState title="暂无节点上报" description="启动对应角色后显示实际加载状态。" icon={<Server size={18} />} /> : <ul className="m2-plugin-runtime-list">{query.data.nodes.map(node => <li key={node.id}>
        <div className="m2-plugin-runtime-heading"><strong title={node.id}>{node.host}</strong><StatusBadge status={node.liveness === 'online' ? 'online' : 'offline'}>{node.liveness === 'online' ? '在线' : node.liveness === 'stopped' ? '已停止' : '离线'}</StatusBadge><StatusBadge status={node.state === 'loaded' ? 'online' : 'warning'}>{node.state === 'loaded' ? '版本一致' : node.state === 'missing' ? '未加载' : '版本不一致'}</StatusBadge></div>
        <div className="m2-plugin-runtime-meta"><span>构建 {node.build || '未知'}</span><span>上报于 {new Date(node.last_seen_at).toLocaleString('zh-CN')}</span>{node.accepts_new === false && <span>停止接收新调用</span>}</div>
      </li>)}</ul>}
    </>}
  </section>
}
