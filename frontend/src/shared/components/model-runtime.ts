import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useOperatorSession } from '@/app/session'
import type { ModelRuntimeMap } from '@/shared/domain/models'
import { readModelRuntimeBatch } from '@/shared/domain/models'
import { useVisibleRefetchInterval } from '@/shared/query-policy'

export function useModelRuntimes(modelIDs: string[]) {
  const { api, tenant, sessionId } = useOperatorSession()
  const queryClient = useQueryClient()
  const tenantID = tenant?.id
  const ids = [...modelIDs].sort()
  const refetchInterval = useVisibleRefetchInterval(5000)
  return useQuery({
    queryKey: ['model-runtime', sessionId, tenantID, ids] as const,
    enabled: !!api && !!tenantID && ids.length > 0,
    initialData: () => {
      const previous = queryClient.getQueryCache().findAll({ queryKey: ['model-runtime', sessionId, tenantID] })
        .filter(query => query.state.data !== undefined)
        .sort((a, b) => b.state.dataUpdatedAt - a.state.dataUpdatedAt)[0]
      if (!previous) return undefined
      const cached = previous.state.data as ModelRuntimeMap
      const snapshots: ModelRuntimeMap = {}
      for (const id of ids) if (cached[id]) snapshots[id] = cached[id]
      return Object.keys(snapshots).length ? snapshots : undefined
    },
    initialDataUpdatedAt: 0,
    queryFn: async ({ signal }) => {
      const snapshots: ModelRuntimeMap = {}
      for (let offset = 0; offset < ids.length; offset += 100) {
        const batch = ids.slice(offset, offset + 100)
        const params = new URLSearchParams({ model_ids: batch.join(',') })
        Object.assign(snapshots, readModelRuntimeBatch(await api!.get<unknown>(`/operator/v1/tenants/${encodeURIComponent(tenantID!)}/models/runtime?${params}`, signal), batch))
      }
      return snapshots
    },
    retry: false,
    refetchInterval,
    refetchOnWindowFocus: false,
  })
}
