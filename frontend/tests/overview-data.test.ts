import { describe, expect, it } from 'vitest'
import type { ModelStatistics } from '../src/features/model-monitor/data'
import { buildCompletionTrend, buildModelOverview, summarizeModelStatistics } from '../src/features/overview/data'
import { statisticsBucketBounds, statisticsBucketLayout } from '../src/shared/statistics-window'

function statistics(): ModelStatistics {
  const from = Date.UTC(2026, 9, 20, 0, 0, 0)
  const makeBuckets = (succeededAt: number, failedAt: number) => Array.from({ length: 24 }, (_, index) => ({
    from: new Date(from + index * 60 * 60 * 1000).toISOString(),
    to: new Date(from + (index + 1) * 60 * 60 * 1000).toISOString(),
    succeeded: BigInt(index === succeededAt ? 2 : 0),
    failed: BigInt(index === failedAt ? 1 : 0),
    latency_samples: 0,
    latency_p50_ms: 0,
    latency_p95_ms: 0,
  }))
  return {
    from: new Date(from).toISOString(),
    to: new Date(from + 24 * 60 * 60 * 1000).toISOString(),
    data: {
      model_a: { model_id: 'model_a', succeeded: 2n, failed: 1n, in_flight: 3n, latency_samples: 0, latency_p50_ms: 0, latency_p95_ms: 0, buckets: makeBuckets(2, 5) },
      model_b: { model_id: 'model_b', succeeded: 2n, failed: 0n, in_flight: 1n, latency_samples: 0, latency_p50_ms: 0, latency_p95_ms: 0, buckets: makeBuckets(2, -1) },
    },
  }
}

describe('overview data', () => {
  it('summarizes unique user jobs and leaves in-flight jobs out of the success rate denominator', () => {
    expect(summarizeModelStatistics(statistics())).toEqual({ succeeded: 4n, failed: 1n, inFlight: 4n, total: 5n })
    expect(summarizeModelStatistics(null)).toEqual({ succeeded: 0n, failed: 0n, inFlight: 0n, total: 0n })
  })

  it('aggregates each model once into 24 success and failure buckets', () => {
    const trend = buildCompletionTrend(statistics())
    expect(trend).toHaveLength(24)
    expect(trend[0]).toMatchObject({ from: '2026-10-20T00:00:00.000Z', to: '2026-10-20T01:00:00.000Z' })
    expect(trend[2]).toMatchObject({ succeeded: 4n, failed: 0n, total: 4n, successRate: 100 })
    expect(trend[5]).toMatchObject({ succeeded: 0n, failed: 1n, total: 1n, successRate: 0 })
    expect(trend[4].successRate).toBeNull()
  })

  it('keeps configured idle models in status while excluding them from the traffic chart', () => {
    const result = buildModelOverview([
      { id: 'model_a', public_id: 'image-a', status: 'ACTIVE', active_revision_id: 'rev_1' },
      { id: 'model_b', public_id: 'image-b', status: 'DISABLED' },
    ], statistics())
    expect(result.rows).toHaveLength(2)
    expect(result.rows[1].status).toBe('DISABLED')
    expect(result.trend.series).toHaveLength(2)
    expect(result.trend.labels).toHaveLength(24)
    expect(result.trend.bucketWindows[23]).toMatchObject({ from: '2026-10-20T23:00:00.000Z', to: '2026-10-21T00:00:00.000Z' })
    expect(result.trend.series[0]).toHaveProperty('id', 'model_a')
  })

  it('preserves both model latency percentiles for the comparison chart', () => {
    const data = statistics()
    data.data.model_a.latency_samples = 5
    data.data.model_a.latency_p50_ms = 720
    data.data.model_a.latency_p95_ms = 1840
    data.data.model_a.buckets[22] = { ...data.data.model_a.buckets[22], latency_samples: 2, latency_p50_ms: 640, latency_p95_ms: 1520 }
    data.data.model_a.buckets[23] = { ...data.data.model_a.buckets[23], latency_samples: 3, latency_p50_ms: 720, latency_p95_ms: 1840 }
    const result = buildModelOverview([
      { id: 'model_a', public_id: 'image-a', status: 'ACTIVE', active_revision_id: 'rev_1' },
    ], data)

    expect(result.rows[0]).toMatchObject({ latency_samples: 5, latency_p50_ms: 720, latency_p95_ms: 1840 })
    expect(result.latencyTrend.labels).toHaveLength(24)
    expect(result.latencyTrend.series[0].p50.slice(21)).toEqual([null, 640, 720])
    expect(result.latencyTrend.series[0].p95.slice(21)).toEqual([null, 1520, 1840])
  })

  it('shows each active model as its own series instead of grouping lower-volume models', () => {
    const base = statistics()
    const additional = Object.fromEntries(Array.from({ length: 4 }, (_, index) => {
      const id = `model_extra_${index}`
      return [id, { ...base.data.model_a, model_id: id }]
    })) as ModelStatistics['data']
    const allStatistics: ModelStatistics = { ...base, data: { ...base.data, ...additional } }
    const models = Object.keys(allStatistics.data).map(id => ({ id, public_id: `public-${id}`, status: 'ACTIVE' as const, active_revision_id: 'revision' }))
    const result = buildModelOverview(models, allStatistics)

    expect(result.trend.series).toHaveLength(6)
    expect(result.trend.series.map(series => series.name)).toEqual(expect.arrayContaining(models.map(model => model.public_id)))
    expect(result.trend.series.some(series => series.name.includes('其他'))).toBe(false)
  })

  it('keeps stacked model order stable when traffic rankings change', () => {
    const data = statistics()
    const models = [
      { id: 'model_a', public_id: 'image-a', status: 'ACTIVE' as const },
      { id: 'model_b', public_id: 'image-b', status: 'ACTIVE' as const },
    ]
    const before = buildModelOverview(models, data)
    const after = buildModelOverview(models, { ...data, data: { ...data.data, model_b: { ...data.data.model_b, succeeded: 20n } } })
    expect(before.rows[0].id).toBe('model_a')
    expect(after.rows[0].id).toBe('model_b')
    expect(before.trend.series.map(series => series.id)).toEqual(['model_a', 'model_b'])
    expect(after.trend.series.map(series => series.id)).toEqual(['model_a', 'model_b'])
  })

  it('preserves time point identities through clipped edges and an hour rollover', () => {
    function rollingSnapshot(from: string): ModelStatistics {
      const fromMs = Date.parse(from)
      const toMs = fromMs + 24 * 60 * 60 * 1000
      const layout = statisticsBucketLayout(fromMs, toMs)!
      const base = statistics().data.model_a
      const buckets = Array.from({ length: layout.count }, (_, index) => {
        const bounds = statisticsBucketBounds(layout, index)
        return { ...base.buckets[0], from: new Date(bounds.fromMs).toISOString(), to: new Date(bounds.toMs).toISOString() }
      })
      return { from, to: new Date(toMs).toISOString(), data: { model_a: { ...base, buckets } } }
    }
    const first = buildCompletionTrend(rollingSnapshot('2026-10-20T08:27:00Z'))
    const next = buildCompletionTrend(rollingSnapshot('2026-10-20T08:32:00Z'))
    const rolled = buildCompletionTrend(rollingSnapshot('2026-10-20T09:02:00Z'))
    expect(first[0].from).not.toBe(next[0].from)
    expect(first.map(bucket => bucket.id)).toEqual(next.map(bucket => bucket.id))
    expect(rolled.slice(0, -1).map(bucket => bucket.id)).toEqual(first.slice(1).map(bucket => bucket.id))
  })
})
