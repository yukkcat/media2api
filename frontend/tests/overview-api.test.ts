import { describe, expect, it } from 'vitest'
import { readTenantOverview } from '../src/features/overview/api'
import { statisticsBucketBounds, statisticsBucketLayout } from '../src/shared/statistics-window'

const modelID = 'pm_01ARZ3NDEKTSV4RRFFQ69G5FB0'
const revisionID = 'mr_01ARZ3NDEKTSV4RRFFQ69G5FC0'
const channelID = 'chn_01ARZ3NDEKTSV4RRFFQ69G5FAX'
const window = { from: '2026-10-20T00:00:00Z', to: '2026-10-21T00:00:00Z' }
const layout = statisticsBucketLayout(Date.parse(window.from), Date.parse(window.to))!
const modelBuckets = Array.from({ length: layout.count }, (_, index) => {
  const bounds = statisticsBucketBounds(layout, index)
  const last = index === layout.count - 1
  return { from: new Date(bounds.fromMs).toISOString(), to: new Date(bounds.toMs).toISOString(), succeeded: last ? 8 : 0, failed: last ? 2 : 0, latency_samples: last ? 8 : 0, latency_p50_ms: last ? 1200 : 0, latency_p95_ms: last ? 2500 : 0 }
})
const channelBuckets = modelBuckets.map(({ from, to, succeeded, failed }) => ({ from, to, succeeded, failed }))

function response(overrides: Record<string, unknown> = {}) {
  return {
    generated_at: window.to,
    from: window.from,
    to: window.to,
    summary: { succeeded: '8', failed: 2, in_flight: '1', success_rate: 0.8, completion_samples: 8, average_completion_ms: '15000', completion_p50_ms: 10000, completion_p95_ms: '30000' },
    runtime_available: true,
    runtime_captured_at: window.to,
    models: [{ id: modelID, public_id: 'studio-image', status: 'ACTIVE', active_revision_id: revisionID, succeeded: '8', failed: 2, in_flight: 1, latency_samples: 8, latency_p50_ms: 1200, latency_p95_ms: '2500' }],
    channels: [{ id: channelID, name: '主图渠道', protocol: 'OPENAI', status: 'ACTIVE', model_count: '1', max_remote_operations: 8, in_flight: 2, limit: 8, available: 6, captured_at: window.to, succeeded: 8, failed: 2, latency_samples: 8, latency_p50_ms: 1200, latency_p95_ms: 2500 }],
    model_statistics: { from: window.from, to: window.to, data: [{ model_id: modelID, succeeded: 8, failed: 2, in_flight: 1, latency_samples: 8, latency_p50_ms: 1200, latency_p95_ms: 2500, buckets: modelBuckets }] },
    channel_statistics: { from: window.from, to: window.to, data: [{ channel_id: channelID, succeeded: 8, failed: 2, latency_samples: 8, latency_p50_ms: 1200, latency_p95_ms: 2500, buckets: channelBuckets }] },
    ...overrides,
  }
}

describe('tenant overview contract reader', () => {
  it('projects int64 values and optional runtime into the page model', () => {
    const value = readTenantOverview(response(), window)
    expect(value.summary.succeeded).toBe(8n)
    expect(value.summary.average_completion_ms).toBe(15000)
    expect(value.models[0].latency_p95_ms).toBe(2500)
    expect(value.model_statistics.data[modelID].buckets).toHaveLength(layout.count)
    expect(value.channel_statistics[channelID].buckets).toHaveLength(layout.count)
    expect(value.channels[0]).toMatchObject({ protocol: 'OPENAI', max_remote_operations: 8, in_flight: 2, available: 6 })
  })

  it('accepts an empty tenant without treating missing runtime as an error', () => {
    const value = readTenantOverview(response({ models: [], channels: [], model_statistics: { from: window.from, to: window.to, data: [] }, channel_statistics: { from: window.from, to: window.to, data: [] }, runtime_available: true }), window)
    expect(value.models).toEqual([])
    expect(value.channels).toEqual([])
    expect(value.runtime_available).toBe(true)
  })

  it('rejects a response whose shared time window differs from the request', () => {
    expect(() => readTenantOverview(response({ to: '2026-10-22T00:00:00Z' }), window)).toThrow('时间范围')
  })

  it('rejects partial runtime data when the response marks runtime as available', () => {
    const malformed = response({ channels: [{ ...response().channels[0], available: undefined }] })
    expect(() => readTenantOverview(malformed, window)).toThrow('实时并发')
  })
})
