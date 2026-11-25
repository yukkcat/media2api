import { QueryClient, QueryObserver, focusManager } from '@tanstack/react-query'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { OperatorClient } from '../src/shared/api/transport'
import { readOverviewData, type OverviewData } from '../src/features/overview/queries'
import { OVERVIEW_CACHE_TIME_MS, overviewStatisticsQueryOptions, overviewStatisticsRefreshInterval } from '../src/features/overview/query-policy'
import type { AppliedRange } from '../src/features/overview/range'
import type { StatisticsWindow } from '../src/shared/statistics-window'

vi.mock('../src/features/overview/queries', () => ({ readOverviewData: vi.fn() }))

const api = {} as OperatorClient
const historicRange: AppliedRange = { preset: 'custom', from: '2026-10-01T00:00:00.000Z', to: '2026-10-02T00:00:00.000Z' }
const clients: QueryClient[] = []
const subscriptions: Array<() => void> = []

function makeClient() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  client.mount()
  clients.push(client)
  return client
}

function snapshot(window: StatisticsWindow): OverviewData {
  return {
    window, generatedAt: window.to,
    summary: { succeeded: 4n, failed: 1n, in_flight: 0n, success_rate: 0.8, completion_samples: 4, average_completion_ms: 1000, completion_p50_ms: 1000, completion_p95_ms: 1000 },
    channels: [], models: [], channelStatistics: {}, modelStatistics: null,
    completionLatency: { samples: 4, average_ms: 1000, p50_ms: 1000, p95_ms: 1000 },
    runtime: {}, runtimeAvailable: true, channelStatisticsAvailable: true, modelsAvailable: true, modelStatisticsAvailable: false,
  }
}

beforeEach(() => {
  vi.mocked(readOverviewData).mockReset()
  vi.mocked(readOverviewData).mockImplementation(async (_api, _tenant, window) => snapshot(window))
  focusManager.setFocused(true)
})

afterEach(() => {
  subscriptions.splice(0).forEach(unsubscribe => unsubscribe())
  clients.splice(0).forEach(client => { client.unmount(); client.clear() })
  focusManager.setFocused(undefined)
  vi.useRealTimers()
})

describe('overview query refresh and cache policy', () => {
  it('resolves a rolling window at request time even when query options were created earlier', async () => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-10-27T08:00:00.000Z'))
    const client = makeClient()
    const options = overviewStatisticsQueryOptions(api, 1, 'tenant-a', { preset: '24h' })
    vi.setSystemTime(new Date('2026-10-27T08:07:00.000Z'))
    const first = await client.fetchQuery(options)
    expect(first.window).toEqual({ from: '2026-10-26T08:07:00.000Z', to: '2026-10-27T08:07:00.000Z' })
    vi.setSystemTime(new Date('2026-10-27T08:13:00.000Z'))
    const second = await client.fetchQuery(options)
    expect(second.window.to).toBe('2026-10-27T08:13:00.000Z')
    expect(readOverviewData).toHaveBeenCalledTimes(2)
  })

  it('reuses an in-flight request across manual refresh and focus without clearing the previous snapshot', async () => {
    const client = makeClient()
    const options = overviewStatisticsQueryOptions(api, 1, 'tenant-a', { preset: '24h' })
    const previous = await client.fetchQuery(options)
    const observer = new QueryObserver(client, options)
    subscriptions.push(observer.subscribe(() => {}))
    let finish!: (value: OverviewData) => void
    vi.mocked(readOverviewData).mockImplementationOnce(() => new Promise(resolve => { finish = resolve }))
    const first = observer.refetch({ cancelRefetch: false })
    const second = observer.refetch({ cancelRefetch: false })
    focusManager.setFocused(false)
    focusManager.setFocused(true)
    await Promise.resolve()
    await Promise.resolve()
    expect(readOverviewData).toHaveBeenCalledTimes(2)
    expect(vi.mocked(readOverviewData).mock.calls[1][3].aborted).toBe(false)
    expect(observer.getCurrentResult()).toMatchObject({ data: previous, isFetching: true, isPending: false })
    finish(snapshot(previous.window))
    await Promise.all([first, second])
    expect(observer.getCurrentResult().isFetching).toBe(false)
  })

  it('refreshes immediately after regaining focus even when the cached data is still fresh', async () => {
    const client = makeClient()
    const options = overviewStatisticsQueryOptions(api, 1, 'tenant-a', { preset: '24h' })
    await client.fetchQuery(options)
    const observer = new QueryObserver(client, options)
    subscriptions.push(observer.subscribe(() => {}))
    expect(readOverviewData).toHaveBeenCalledTimes(1)
    focusManager.setFocused(false)
    await Promise.resolve()
    expect(readOverviewData).toHaveBeenCalledTimes(1)
    focusManager.setFocused(true)
    await vi.waitFor(() => expect(readOverviewData).toHaveBeenCalledTimes(2))
  })

  it('shows an existing historical range immediately and keeps its cache for 30 minutes', async () => {
    vi.useFakeTimers()
    const client = makeClient()
    const options = overviewStatisticsQueryOptions(api, 1, 'tenant-a', historicRange)
    const cached = await client.fetchQuery(options)
    await vi.advanceTimersByTimeAsync(10 * 60_000)
    const observer = new QueryObserver(client, options)
    const unsubscribe = observer.subscribe(() => {})
    expect(observer.getCurrentResult()).toMatchObject({ data: cached, isPending: false, isFetching: false })
    expect(readOverviewData).toHaveBeenCalledTimes(1)
    expect(cached.statisticsAutoRefresh).toBe(false)
    expect(overviewStatisticsRefreshInterval(historicRange)).toBe(false)
    unsubscribe()
    await vi.advanceTimersByTimeAsync(OVERVIEW_CACHE_TIME_MS - 1)
    expect(client.getQueryData(options.queryKey)).toBeDefined()
    await vi.advanceTimersByTimeAsync(1)
    expect(client.getQueryData(options.queryKey)).toBeUndefined()
  })

  it('retains the last successful data when a background refresh fails', async () => {
    const client = makeClient()
    const options = overviewStatisticsQueryOptions(api, 1, 'tenant-a', historicRange)
    const cached = await client.fetchQuery(options)
    const observer = new QueryObserver(client, options)
    subscriptions.push(observer.subscribe(() => {}))
    vi.mocked(readOverviewData).mockRejectedValueOnce(new Error('temporarily unavailable'))
    await observer.refetch({ cancelRefetch: false })
    expect(observer.getCurrentResult()).toMatchObject({ data: cached, isRefetchError: true, isPending: false })
  })
})
