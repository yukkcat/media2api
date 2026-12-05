import { useEffect, useMemo } from 'react'
import { useInfiniteQuery } from '@tanstack/react-query'
import { useOperatorSession } from '@/app/session'
import { readPluginPage } from '@/shared/api/operator-catalog'
import { comparePluginVersions } from '@/shared/domain/plugin-order'
import { pluginDisplayName } from '@/shared/domain/protocol-display'
import { inspectPluginPages } from '@/shared/domain/plugin-catalog-pages'
import type { ProviderPlugin } from '@/shared/domain/plugins'

export type ClientProtocolOption = {
  id: string
  label: string
  category: 'official' | 'platform' | 'custom'
  capabilities: string[]
  pluginID: string
  pluginVersion: string
  plugin?: ProviderPlugin
  runtimeRevision?: string
}

/** Read published client protocol permissions for authorization pickers. */
export function useClientProtocols() {
  const { api, sessionId } = useOperatorSession()
  const query = useInfiniteQuery({
    queryKey: ['key-protocol-options', sessionId], enabled: !!api,
    initialPageParam: undefined as string | undefined,
    queryFn: async ({ pageParam, signal }) => {
      const params = new URLSearchParams({ kind: 'client', limit: '100' })
      if (pageParam) params.set('after', pageParam)
      return readPluginPage(await api!.get<unknown>(`/operator/v1/plugins?${params}`, signal), 'client')
    },
    getNextPageParam: (_page, pages, _param, params) => inspectPluginPages(pages, params).nextAfter, retry: false,
  })
  const pagination = useMemo(() => inspectPluginPages(query.data?.pages ?? [], query.data?.pageParams ?? []), [query.data])
  const error = query.error ?? pagination.error
  const { hasNextPage, isFetchingNextPage, fetchNextPage } = query
  useEffect(() => {
    if (hasNextPage && !isFetchingNextPage && !error) void fetchNextPage()
  }, [hasNextPage, isFetchingNextPage, fetchNextPage, error])
  const options = useMemo<ClientProtocolOption[]>(() => [...new Map((query.data?.pages.flatMap(page => page.data) ?? [])
    .filter(plugin => plugin.manifest.lifecycle === 'published' && plugin.client_permission)
    .sort((a, b) => comparePluginVersions(a.manifest.key.version, b.manifest.key.version))
    .map(plugin => {
      const family = plugin.manifest.protocol_family
      const category = family?.category ?? (plugin.origin === 'custom' ? 'custom' : plugin.origin === 'builtin' ? 'platform' : 'official')
      return [plugin.client_permission!, {
        id: plugin.client_permission!,
        label: pluginDisplayName(plugin),
        category,
        capabilities: [...plugin.manifest.capabilities],
        pluginID: plugin.manifest.key.id,
        pluginVersion: plugin.manifest.key.version,
        plugin,
        ...(plugin.runtime_revision ? { runtimeRevision: plugin.runtime_revision } : {}),
      } satisfies ClientProtocolOption]
    })).values()], [query.data])
  return { ...query, error, options, complete: !!api && !!query.data?.pages.length && !query.isPending && !error && !query.hasNextPage }
}
