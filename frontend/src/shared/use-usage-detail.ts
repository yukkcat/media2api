import { useEffect, useRef } from 'react'
import { useQuery } from '@tanstack/react-query'
import { useOperatorSession } from '@/app/session'
import { readUsageDetail, type UsageDetail } from '@/shared/domain/usage'
import { useVisibleRefetchInterval } from '@/shared/query-policy'

type Options = { enabled?: boolean; open?: boolean; running?: boolean; intervalMs?: number }

/** Runtime viewers share one cache and poll active generation. */
export function useUsageDetail(jobID: string, { enabled = true, open = true, running = false, intervalMs = 10_000 }: Options = {}) {
  const { api, tenant, sessionId, connected } = useOperatorSession()
  const canRead = enabled && connected && !!api && !!tenant && !!jobID
  const refetchInterval = useVisibleRefetchInterval(intervalMs, current => {
    const detail = current.state.data as UsageDetail | undefined
    return canRead && !!detail && (running || !['SUCCEEDED', 'FAILED', 'CANCELED'].includes(detail.job.status))
  })
  const query = useQuery({
    queryKey: ['usage-detail', sessionId, tenant?.id, jobID],
    enabled: canRead,
    queryFn: async ({ signal }) => readUsageDetail(
      await api!.get<unknown>(`/operator/v1/tenants/${encodeURIComponent(tenant!.id)}/jobs/${encodeURIComponent(jobID)}`, signal),
      tenant!.id,
      jobID,
    ),
    staleTime: 0,
    refetchOnMount: 'always',
    refetchInterval,
    refetchOnWindowFocus: false,
    retry: false,
  })
  const refetch = query.refetch
  const previous = useRef({ canRead, open })
  useEffect(() => {
    // Opening a viewer must also refresh an already enabled diagnostic query.
    // Enabling or mounting already starts a read; reuse it instead of doubling it.
    if (canRead && previous.current.canRead && open && !previous.current.open) void refetch({ cancelRefetch: false })
    previous.current = { canRead, open }
  }, [canRead, open, jobID, refetch])
  return query
}
