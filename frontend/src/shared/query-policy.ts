import type { Query } from '@tanstack/react-query'
import { useMemo, useSyncExternalStore } from 'react'

type QueryStateLike = { state: { data: unknown; fetchStatus: 'fetching' | 'paused' | 'idle' } }
type QueryKeyLike = { queryKey: readonly unknown[] }

/**
 * Keep a prior result only while the request stays within the same identity
 * scope (for example, the same session and tenant). Filter/range changes may
 * reuse a snapshot; account or tenant changes must start without one.
 */
export function keepPreviousDataWithinScope<TData>(scope: readonly unknown[]) {
  return (previousData: TData | undefined, previousQuery: QueryKeyLike | undefined): TData | undefined => {
    if (!previousQuery || scope.some((part, index) => previousQuery.queryKey[index] !== part)) return undefined
    return previousData
  }
}

function subscribeVisibility(onChange: () => void) {
  if (typeof document === 'undefined') return () => {}
  document.addEventListener('visibilitychange', onChange)
  return () => document.removeEventListener('visibilitychange', onChange)
}

function readVisibility() {
  return typeof document === 'undefined' || document.visibilityState !== 'hidden'
}

/**
 * Keep refresh policy scoped to an active tab. TanStack Query's focus manager
 * skips interval fetches in background tabs; this callback makes that policy
 * explicit at each live query and keeps terminal queries from scheduling work.
 */
export function visibleRefetchInterval(
  intervalMs: number | false,
  shouldRefetch?: (query: QueryStateLike) => boolean,
  isVisible = readVisibility(),
) {
  return <TQueryFnData, TError, TData, TQueryKey extends readonly unknown[]>(query: Query<TQueryFnData, TError, TData, TQueryKey>): number | false => {
    if (!isVisible) return false
    // QueryObserver recalculates the interval after every query state change.
    // Clearing it while fetching makes the next interval start after completion.
    if (query.state.fetchStatus !== 'idle') return false
    if (shouldRefetch && !shouldRefetch(query)) return false
    return intervalMs
  }
}

/**
 * React-aware wrapper for live queries. Re-rendering on visibility changes is
 * necessary because QueryObserver only recomputes a functional interval when
 * its options change; this lets a tab opened in the background resume polling
 * as soon as it becomes visible.
 */
export function useVisibleRefetchInterval(
  intervalMs: number | false,
  shouldRefetch?: (query: QueryStateLike) => boolean,
) {
  const isVisible = useSyncExternalStore(subscribeVisibility, readVisibility, () => true)
  return useMemo(() => visibleRefetchInterval(intervalMs, shouldRefetch, isVisible), [intervalMs, isVisible, shouldRefetch])
}
