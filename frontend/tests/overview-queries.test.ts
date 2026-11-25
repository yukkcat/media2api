import { describe, expect, it, vi } from 'vitest'
import type { OperatorClient } from '../src/shared/api/transport'
import { readOverviewData } from '../src/features/overview/queries'

const tenantID = 'ten_01ARZ3NDEKTSV4RRFFQ69G5FAV'
const window = { from: '2026-10-20T00:00:00Z', to: '2026-10-21T00:00:00Z' }

describe('overview request plan', () => {
  it('loads overview and time-series statistics in one request', async () => {
    const get = vi.fn().mockResolvedValue({
      generated_at: window.to,
      from: window.from,
      to: window.to,
      summary: { succeeded: 0, failed: 0, in_flight: 0, success_rate: 0, completion_samples: 0, average_completion_ms: 0, completion_p50_ms: 0, completion_p95_ms: 0 },
      runtime_available: true,
      models: [],
      channels: [],
      model_statistics: { from: window.from, to: window.to, data: [] },
      channel_statistics: { from: window.from, to: window.to, data: [] },
    })
    const data = await readOverviewData({ get } as unknown as OperatorClient, tenantID, window, new AbortController().signal)

    expect(get).toHaveBeenCalledTimes(1)
    expect(get.mock.calls[0][0]).toContain(`/tenants/${tenantID}/overview?`)
    expect(data.modelStatistics).toMatchObject({ from: window.from, to: window.to, data: {} })
    expect(data.channelStatistics).toEqual({})
  })
})
