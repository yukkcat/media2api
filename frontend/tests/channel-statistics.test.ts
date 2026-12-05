import { describe, expect, it } from 'vitest'
import { bucketState, readChannelStatistics } from '../src/features/channels/statistics-data'
import { statisticsBuckets } from './channel-statistics-fixture'
import { validateResponseRules } from '../src/features/channels/response-rules-data'

describe('channel response rules', () => {
  it('accepts valid success and failure ranges', () => {
    expect(validateResponseRules({ mode: 'custom', success_codes: '200-299', failure_codes: '400-599' })).toBe('')
    expect(validateResponseRules({ mode: 'custom', success_codes: '200,201', failure_codes: '429,500-504' })).toBe('')
  })
  it('rejects malformed codes and non-2xx success codes', () => {
    for (const success_codes of ['199', '200-', '300-200', '200,', '600', '']) expect(validateResponseRules({ mode: 'custom', success_codes, failure_codes: '400-599' })).not.toBe('')
    for (const success_codes of ['200,300', '200,500', '200-300']) expect(validateResponseRules({ mode: 'custom', success_codes, failure_codes: '400-599' })).toBe('状态码须在 200–299 之间。')
  })
  it('rejects success and redirect codes in the failure range', () => {
    for (const failure_codes of ['200', '302', '399-500', '500-600']) expect(validateResponseRules({ mode: 'custom', success_codes: '200-299', failure_codes })).toBe('状态码须在 400–599 之间。')
  })
})
describe('channel statistics', () => {
  const sample = { from: '2026-10-11T00:00:00Z', to: '2026-10-12T00:00:00Z', data: [{ channel_id: 'channel-1', succeeded: 0, failed: 0, latency_samples: 0, latency_p50_ms: 0, latency_p95_ms: 0, buckets: statisticsBuckets('2026-10-11T00:00:00Z') }] }
  it('preserves real zero counts and the exact window', () => {
    expect(readChannelStatistics(sample, ['channel-1'])['channel-1']).toEqual({ ...sample.data[0], from: sample.from, to: sample.to })
  })
  it('rejects missing, duplicate, cross-scope and malformed counts', () => {
    for (const data of [[], [sample.data[0], sample.data[0]], [{ channel_id: 'other', succeeded: 1, failed: 0 }], [{ ...sample.data[0], succeeded: -1 }], [{ ...sample.data[0], failed: '0' }]]) expect(() => readChannelStatistics({ ...sample, data }, ['channel-1'])).toThrow()
  })
  it('requires complete ordered hours with totals matching the buckets', () => {
    const buckets = sample.data[0].buckets
    for (const invalid of [undefined, buckets.slice(1), [...buckets].reverse(), [...buckets.slice(0, 23), { ...buckets[23], succeeded: 1 }], [...buckets.slice(0, 23), { ...buckets[23], to: sample.from }]]) {
      expect(() => readChannelStatistics({ ...sample, data: [{ ...sample.data[0], buckets: invalid }] }, ['channel-1'])).toThrow()
    }
  })
  it('grades idle, 100%, >=90% good, 70%-90% mixed and <70% failed hours consistently', () => {
    const bucket = sample.data[0].buckets[0]
    expect(bucketState(bucket)).toBe('empty')
    expect(bucketState({ ...bucket, succeeded: 1, failed: 0 })).toBe('success')
    expect(bucketState({ ...bucket, succeeded: 9, failed: 1 })).toBe('good')
    expect(bucketState({ ...bucket, succeeded: 8, failed: 2 })).toBe('mixed')
    expect(bucketState({ ...bucket, succeeded: 6, failed: 4 })).toBe('failure')
    expect(bucketState({ ...bucket, succeeded: 0, failed: 1 })).toBe('failure')
  })

  it('accepts clipped rolling edges and rejects buckets that move with the query start', () => {
    const from = '2026-10-11T00:27:00Z', to = '2026-10-12T00:27:00Z'
    const buckets = statisticsBuckets(from, 3, 1)
    const response = { from, to, data: [{ ...sample.data[0], succeeded: 3, failed: 1, buckets }] }
    expect(readChannelStatistics(response, ['channel-1'])['channel-1'].buckets).toHaveLength(25)
    expect(buckets[0].to).toBe('2026-10-11T01:00:00.000Z')
    expect(buckets[24].from).toBe('2026-10-12T00:00:00.000Z')
    const shifted = buckets.map((bucket, index) => ({ ...bucket, from: new Date(Date.parse(from) + index * 3_600_000).toISOString() }))
    expect(() => readChannelStatistics({ ...response, data: [{ ...response.data[0], buckets: shifted }] }, ['channel-1'])).toThrow()
  })
})
