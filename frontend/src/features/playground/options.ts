import { useQuery } from '@tanstack/react-query'
import { useOperatorSession } from '@/app/session'
import { readChannel } from '@/shared/api/operator-catalog'
import { readList, readModelRouting } from '@/shared/domain/models'

export async function loadAllPages<T>(read: (cursor?: string) => Promise<{ data: T[]; next_after?: string }>): Promise<T[]> {
  const items: T[] = []; const seen = new Set<string>(); let cursor: string | undefined
  do {
    const page = await read(cursor); items.push(...page.data); cursor = page.next_after
    if (cursor && seen.has(cursor)) throw new Error('列表分页重复，请刷新后重试。')
    if (cursor) seen.add(cursor)
  } while (cursor)
  return items
}
export function useTestOptions() {
  const { api, sessionId, tenant } = useOperatorSession()
  return useQuery({ queryKey: ['test-run-options', sessionId, tenant?.id], enabled: !!api && !!tenant, staleTime: 30_000, retry: false, queryFn: async ({ signal }) => {
    const id = tenant!.id; const base = `/operator/v1/tenants/${encodeURIComponent(id)}`
    async function collect<T>(path: string, decode: (value: unknown) => T) {
      return loadAllPages(cursor => api!.get<unknown>(`${base}/${path}?${new URLSearchParams({ limit: '100', ...(cursor ? { after: cursor } : {}) })}`, signal).then(value => readList(value, decode)))
    }
    const [channels, models] = await Promise.all([collect('channels', value => readChannel(value, id)), collect('model-routing', value => readModelRouting(value, id))])
    return { channels, models }
  } })
}
