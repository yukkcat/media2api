import { useInfiniteQuery } from '@tanstack/react-query'
import { ArrowUpRight, Network, RefreshCw } from 'lucide-react'
import { Link } from 'react-router-dom'
import { useOperatorSession } from '@/app/session'
import type { PluginDescriptor } from '@/shared/api/types'
import { OperatorError } from '@/shared/api/transport'
import { readChannel, readPage, unique } from '@/shared/api/operator-catalog'
import { channelBoundToPlugin } from '@/shared/domain/channels'
import { Button, StatusBadge } from '@/shared/components/primitives'
import { EmptyState, ErrorState, LoadingState, Pagination } from '@/shared/components/feedback'
import { ConfigurePluginLink } from './plugin-actions'

export function PluginConnections({ entry }: { entry: PluginDescriptor }) {
  const { api, tenant, sessionId } = useOperatorSession()
  const binding = entry.provider_binding!
  const query = useInfiniteQuery({
    queryKey: ['plugin-channels', sessionId, tenant?.id, binding.protocol, binding.adapter_revision, binding.template_revision ?? '', entry.package_id ?? '', entry.manifest.key.version],
    enabled: !!api && !!tenant,
    initialPageParam: undefined as string | undefined,
    queryFn: async ({ pageParam, signal }) => {
      const params = new URLSearchParams({ limit: '20', protocol: binding.protocol, adapter_revision: binding.adapter_revision })
      if (pageParam) params.set('after', pageParam)
      const page = readPage(await api!.get<unknown>(`/operator/v1/tenants/${encodeURIComponent(tenant!.id)}/channels?${params}`, signal), value => readChannel(value, tenant!.id))
      // An older server may ignore filter parameters. Never present a channel
      // from another adapter as bound to this plugin. Custom adapters share
      // one adapter revision. Match their template and explicit package version
      // locally; a shared executor does not imply the same selected package.
      if (page.data.some(channel => channel.protocol !== binding.protocol || channel.adapter_revision !== binding.adapter_revision)) {
        throw new OperatorError(200, 'invalid_response', '管理服务未返回匹配的插件绑定，请更新管理服务后重试。')
      }
      return { ...page, data: page.data.filter(channel => channelBoundToPlugin(channel, entry)) }
    },
    getNextPageParam: page => page.next_after || undefined,
    retry: false,
  })
  if (!tenant) return <EmptyState title="暂无可管理的配置范围" description="管理服务尚未返回可用的配置范围。" icon={<Network size={18} />} />
  const channels = unique(query.data?.pages.flatMap(page => page.data) ?? [])
  return <div className="m2-plugin-connections">
    <div className="m2-plugin-connections-heading"><h3>绑定渠道</h3><Button variant="quiet" size="sm" onClick={() => void query.refetch()} disabled={query.isFetching}><RefreshCw size={14} className={query.isFetching ? 'm2-spin' : ''} />刷新</Button></div>
    <p className="m2-support-note">仅显示绑定此插件版本的渠道。未绑定版本的渠道继续使用各自的路由配置。</p>
    {query.isPending ? <LoadingState label="正在读取绑定渠道…" /> : query.error ? <ErrorState message={query.error instanceof OperatorError ? query.error.message : '读取绑定渠道失败，请重试。'} onRetry={() => void query.refetch()} /> : <>
      {channels.length === 0 ? <div className="m2-plugin-connections-empty"><EmptyState title="还没有绑定渠道" description="添加渠道并保存上游 Key，再配置模型路由。" icon={<Network size={18} />} /><ConfigurePluginLink entry={entry} /></div> : <ul className="m2-plugin-connections-list">{channels.map(channel => <li key={channel.id}>
        <div className="m2-plugin-connection-title"><strong title={channel.name}>{channel.name}</strong><StatusBadge status={channel.status} /></div>
        {channel.base_url && <p title={channel.base_url}>{channel.base_url}</p>}
        <div className="m2-plugin-connection-actions"><Link to={`/channels?${new URLSearchParams({ channel: channel.id })}`} className="m2-button m2-button-secondary m2-button-sm">配置<ArrowUpRight size={14} /></Link></div>
      </li>)}</ul>}
      {query.hasNextPage && <Pagination hasMore loading={query.isFetchingNextPage} onLoadMore={() => void query.fetchNextPage()} />}
    </>}
  </div>
}
