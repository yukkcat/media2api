import { useInfiniteQuery } from '@tanstack/react-query'
import { useOperatorSession } from '@/app/session'
import { ErrorState, LoadingState } from '@/shared/ui'
import type { Channel } from '@/shared/domain/channels'
import { modelPageURL, readChannelModels, type ChannelModelMapping } from './model-data'
import { ChannelModelSelector } from './model-selector'
import './models.css'

export function ChannelModels({ channel, active, onManageKeys }: { channel: Channel; active: boolean; onManageKeys: () => void }) {
  const { api, tenant, sessionId } = useOperatorSession()
  const tenantID = tenant!.id
  const models = useInfiniteQuery({ queryKey: ['channel-models', sessionId, tenantID, channel.id], enabled: active, initialPageParam: undefined as string | undefined, queryFn: async ({ pageParam, signal }) => readChannelModels(await api!.get<unknown>(modelPageURL(`/operator/v1/tenants/${tenantID}/channels/${channel.id}/models`, pageParam), signal), tenantID, channel.id), getNextPageParam: page => page.next_after || undefined, retry: false, refetchOnWindowFocus: false })
  async function syncSaved(expected: ChannelModelMapping[], signal: AbortSignal) {
    let result = await models.refetch({ throwOnError: true })
    const cursors = new Set<string>()
    // A newly saved model can be beyond the pages currently loaded. Read its
    // actual mapping before clearing the draft so removal uses its revision ID.
    while (!signal.aborted) {
      const saved = new Map(result.data?.pages.flatMap(page => page.data).map(row => [row.model.public_id, row.route.upstream_model_id]))
      if (!result.data?.pages.at(-1)?.next_after) {
        if (saved.size === expected.length && expected.every(mapping => saved.get(mapping.public_id) === mapping.upstream_model_id)) return
        throw new Error('保存后的映射与提交内容不一致，请重新读取核对。')
      }
      const cursor = result.data?.pages.at(-1)?.next_after
      if (!cursor || cursors.has(cursor)) throw new Error('未能读取全部已保存的模型，请重新读取核对。')
      cursors.add(cursor)
      result = await models.fetchNextPage({ throwOnError: true })
    }
  }
  if (models.isPending) return <LoadingState label="读取渠道模型…" />
  if (!models.data) return <ErrorState message="读取渠道模型失败。" onRetry={() => void models.refetch()} />
  return <>
    {models.error && <ErrorState message="读取渠道模型失败，当前选择已保留。" onRetry={() => void models.refetch()} />}
    <ChannelModelSelector channel={channel} rows={models.data.pages.flatMap(page => page.data)} active={active} onManageKeys={onManageKeys} hasMore={!!models.hasNextPage} loadingMore={models.isFetchingNextPage} onLoadMore={() => void models.fetchNextPage()} onReload={() => void models.refetch()} onSyncSaved={syncSaved} />
  </>
}
