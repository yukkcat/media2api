import { queryOptions } from '@tanstack/react-query'
import type { OperatorClient } from '@/shared/api/transport'
import { keepPreviousDataWithinScope } from '@/shared/query-policy'
import { readOverviewData, type OverviewData } from './queries'
import { appliedRangeLabel, rangeQueryKey, resolveStatisticsWindow, type AppliedRange } from './range'

export const OVERVIEW_CACHE_TIME_MS = 30 * 60_000
export const OVERVIEW_STATISTICS_INTERVAL_MS = 5 * 60_000
export const OVERVIEW_RUNTIME_INTERVAL_MS = 30_000

export type OverviewQueryData = OverviewData & { rangeLabel: string; statisticsAutoRefresh: boolean }

// QueryObserver owns the single request and polling timer. Focus and manual
// refreshes reuse that request rather than introducing another scheduler.
export const overviewLiveQueryPolicy = {
  gcTime: OVERVIEW_CACHE_TIME_MS,
  refetchOnWindowFocus: 'always',
  refetchIntervalInBackground: false,
  retry: false,
} as const

export function overviewStatisticsRefreshInterval(range: AppliedRange): number | false {
  // A custom window has fixed boundaries. Revisit, focus, and manual refresh
  // can still pick up late completions without polling unchanged history.
  return range.preset === 'custom' ? false : OVERVIEW_STATISTICS_INTERVAL_MS
}

export function overviewStatisticsQueryOptions(api: OperatorClient, sessionId: number, tenantID: string, range: AppliedRange) {
  return queryOptions<OverviewQueryData>({
    ...overviewLiveQueryPolicy,
    queryKey: ['overview-resources', sessionId, tenantID, ...rangeQueryKey(range)],
    queryFn: async ({ signal }): Promise<OverviewQueryData> => {
      // Resolve relative ranges when the request actually starts. A callback
      // saved during an older render must not freeze a rolling window.
      const window = resolveStatisticsWindow(range)
      return {
        ...await readOverviewData(api, tenantID, window, signal),
        rangeLabel: appliedRangeLabel(range),
        statisticsAutoRefresh: overviewStatisticsRefreshInterval(range) !== false,
      }
    },
    staleTime: range.preset === 'custom' ? 15 * 60_000 : OVERVIEW_STATISTICS_INTERVAL_MS,
    placeholderData: keepPreviousDataWithinScope<OverviewQueryData>(['overview-resources', sessionId, tenantID]),
  })
}
