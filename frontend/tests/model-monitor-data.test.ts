import { describe, expect, it } from 'vitest'
import { bucketHealth, formatModelCount, modelHealth, readLatencyStatistics, readModelStatistics, successRateBasisPoints } from '../src/features/model-monitor/data'

const modelID = 'pm_01ARZ3NDEKTSV4RRFFQ69G5FB0'
const from = Date.parse('2026-10-20T12:00:00Z')
function sample(overrides: Record<string, unknown> = {}) {
  const buckets = Array.from({ length: 24 }, (_, index) => ({
    from: new Date(from + index * 3_600_000).toISOString(),
    to: new Date(from + (index + 1) * 3_600_000).toISOString(),
    succeeded: index === 23 ? '9' : '0',
    failed: index === 23 ? '1' : '0',
    latency_samples: index === 23 ? '9' : '0',
    latency_p50_ms: index === 23 ? '1200' : '0',
    latency_p95_ms: index === 23 ? '2400' : '0',
  }))
  return {
    from: new Date(from).toISOString(),
    to: new Date(from + 24 * 3_600_000).toISOString(),
    data: [{ model_id: modelID, succeeded: '9', failed: '1', in_flight: '2', latency_samples: '9', latency_p50_ms: '1200', latency_p95_ms: '2400', buckets, ...overrides }],
  }
}

describe('model monitor statistics', () => {
  it('keeps int64 counts exact and verifies each model, hourly window and totals', () => {
    const buckets = Array.from({ length: 24 }, (_, index) => ({
      from: new Date(from + index * 3_600_000).toISOString(),
      to: new Date(from + (index + 1) * 3_600_000).toISOString(),
      succeeded: index === 23 ? '9007199254740993' : '0', failed: index === 23 ? '1' : '0',
      latency_samples: index === 23 ? '9' : '0', latency_p50_ms: index === 23 ? '1200' : '0', latency_p95_ms: index === 23 ? '2400' : '0',
    }))
    const result = readModelStatistics(sample({ succeeded: '9007199254740993', failed: '1', buckets }), [modelID])
    expect(result.data[modelID].succeeded).toBe(9_007_199_254_740_993n)
    expect(formatModelCount(result.data[modelID].succeeded)).toBe('9,007,199,254,740,993')
    expect(successRateBasisPoints(result.data[modelID])).toBe(10_000)
  })

  it('derives health from completed jobs with unified 90% / 70% thresholds and keeps empty hours distinct', () => {
    const stat = readModelStatistics(sample(), [modelID]).data[modelID]
    expect(modelHealth(stat)).toBe('healthy')
    expect(bucketHealth(stat.buckets[0])).toBe('empty')
    expect(bucketHealth(stat.buckets[23])).toBe('good')
    expect(bucketHealth({ ...stat.buckets[23], succeeded: 10n, failed: 0n })).toBe('success')
    expect(bucketHealth({ ...stat.buckets[23], succeeded: 8n, failed: 2n })).toBe('mixed')
    expect(bucketHealth({ ...stat.buckets[23], succeeded: 6n, failed: 4n })).toBe('failure')
    expect(modelHealth({ ...stat, succeeded: 0n, failed: 0n, in_flight: 3n })).toBe('idle')
    expect(modelHealth({ ...stat, succeeded: 69n, failed: 31n })).toBe('critical')
    expect(modelHealth({ ...stat, succeeded: 70n, failed: 30n })).toBe('attention')
    expect(modelHealth({ ...stat, succeeded: 89n, failed: 11n })).toBe('attention')
    expect(modelHealth({ ...stat, succeeded: 90n, failed: 10n })).toBe('healthy')
    expect(modelHealth({ ...stat, succeeded: 95n, failed: 5n })).toBe('healthy')
  })

  it('rejects missing, duplicated, out-of-window and inconsistent data', () => {
    const good = sample()
    expect(() => readModelStatistics(good, [])).toThrow()
    expect(() => readModelStatistics({ ...good, data: [] }, [modelID])).toThrow()
    expect(() => readModelStatistics({ ...good, data: [good.data[0], good.data[0]] }, [modelID])).toThrow()
    expect(() => readModelStatistics({ ...good, data: [{ ...good.data[0], succeeded: '8' }] }, [modelID])).toThrow()
    const invalidBuckets = good.data[0].buckets.map(bucket => ({ ...bucket }))
    invalidBuckets[5].to = invalidBuckets[5].from
    expect(() => readModelStatistics({ ...good, data: [{ ...good.data[0], buckets: invalidBuckets }] }, [modelID])).toThrow()
    expect(() => readModelStatistics({ ...good, to: new Date(from + 23 * 3_600_000).toISOString() }, [modelID])).toThrow()
    expect(() => readModelStatistics({ ...good, data: [{ ...good.data[0], in_flight: '-1' }] }, [modelID])).toThrow()
  })

  it('validates clipped model and upstream latency buckets with whole-hour internal boundaries', () => {
    const good = sample()
    const window = { from: '2026-10-20T12:27:00Z', to: '2026-10-20T14:45:00Z' }
    const bounds = [
      { from: window.from, to: '2026-10-20T13:00:00Z' },
      { from: '2026-10-20T13:00:00Z', to: '2026-10-20T14:00:00Z' },
      { from: '2026-10-20T14:00:00Z', to: window.to },
    ]
    const buckets = bounds.map((bound, index) => ({ ...good.data[0].buckets[index === 2 ? 23 : 0], ...bound }))
    const result = readModelStatistics({ ...window, data: [{ ...good.data[0], buckets }] }, [modelID], window)
    expect(result.data[modelID].succeeded).toBe(9n)
    expect(result.data[modelID].buckets[0]).toMatchObject(bounds[0])
    const latency = readLatencyStatistics({ ...window, completion: { samples: 0, average_ms: 0, p50_ms: 0, p95_ms: 0 }, data: bounds.map(bound => ({ ...bound, samples: 0, p50_ms: 0, p95_ms: 0 })) }, window)
    expect(latency.data).toHaveLength(3)
  })
})

describe('latency statistics', () => {
  function sampleLatency() {
    const data = Array.from({ length: 24 }, (_, index) => ({
      from: new Date(from + index * 3_600_000).toISOString(),
      to: new Date(from + (index + 1) * 3_600_000).toISOString(),
      samples: index === 23 ? '3' : '0',
      p50_ms: index === 23 ? '1250' : '0',
      p95_ms: index === 23 ? '2200' : '0',
    }))
    return { from: new Date(from).toISOString(), to: new Date(from + 24 * 3_600_000).toISOString(), completion: { samples: '2', average_ms: '3500', p50_ms: '3000', p95_ms: '5000' }, data }
  }

  it('keeps full-window Job completion latency separate from upstream Attempt buckets', () => {
    const value = sampleLatency()
    const result = readLatencyStatistics(value)
    expect(result.data[23]).toMatchObject({ samples: 3, p50_ms: 1250, p95_ms: 2200 })
    expect(result.completion).toEqual({ samples: 2, average_ms: 3500, p50_ms: 3000, p95_ms: 5000 })
    expect(() => readLatencyStatistics({ ...value, data: value.data.slice(1) })).toThrow()
  })

  it('distinguishes empty completion samples from missing or invalid summaries', () => {
    const value = sampleLatency()
    expect(readLatencyStatistics({ ...value, completion: { samples: 0, average_ms: 0, p50_ms: 0, p95_ms: 0 } }).completion.samples).toBe(0)
    for (const completion of [undefined, {}, { samples: 1, p50_ms: 10, p95_ms: 20 }, { samples: 0, average_ms: 1, p50_ms: 0, p95_ms: 0 }, { samples: 1, average_ms: -1, p50_ms: 0, p95_ms: 0 }, { samples: 0, average_ms: 0, p50_ms: 10, p95_ms: 20 }, { samples: 1, average_ms: 15, p50_ms: 20, p95_ms: 10 }, { samples: -1, average_ms: 0, p50_ms: 0, p95_ms: 0 }]) {
      expect(() => readLatencyStatistics({ ...value, completion })).toThrow()
    }
  })
})
