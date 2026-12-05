import { OperatorError } from '@/shared/api/transport'
import { classifyCountBucket, type BucketHealthState } from '@/shared/domain/success-rate'
import { statisticsBucketBounds, statisticsBucketLayout, type StatisticsWindow } from '@/shared/statistics-window'

export type Bucket = { from: string; to: string; succeeded: number; failed: number }
export type Count = Bucket & { channel_id: string; buckets: Bucket[]; latency_samples: number; latency_p50_ms: number; latency_p95_ms: number }

const validCount = (value: number) => Number.isSafeInteger(value) && value >= 0
const countOrZero = (value: unknown) => value === undefined ? 0 : typeof value === 'number' ? value : typeof value === 'string' && /^\d+$/.test(value) ? Number(value) : Number.NaN

export function bucketState(bucket: Bucket): BucketHealthState {
  return classifyCountBucket(bucket.succeeded, bucket.failed)
}

export function readChannelStatistics(value: unknown, ids: string[], expectedWindow?: StatisticsWindow): Record<string, Count> {
  const data = value as { from?: unknown; to?: unknown; data?: unknown }
  if (!data || typeof data.from !== 'string' || typeof data.to !== 'string' || !Number.isFinite(Date.parse(data.from)) || !Number.isFinite(Date.parse(data.to)) || Date.parse(data.from) >= Date.parse(data.to) || !Array.isArray(data.data)) throw new OperatorError(200, 'invalid_response', '渠道统计不完整，请刷新。')
  const result: Record<string, Count> = {}
  const fromMs = Date.parse(data.from), toMs = Date.parse(data.to)
  const layout = statisticsBucketLayout(fromMs, toMs)
  if (!layout || (expectedWindow && (Date.parse(expectedWindow.from) !== fromMs || Date.parse(expectedWindow.to) !== toMs))) throw new OperatorError(200, 'invalid_response', '渠道统计时间范围不完整，请刷新。')
  for (const row of data.data as Count[]) {
    if (!row || !ids.includes(row.channel_id) || result[row.channel_id] || !validCount(row.succeeded) || !validCount(row.failed) || !Array.isArray(row.buckets) || row.buckets.length !== layout.count) throw new OperatorError(200, 'invalid_response', '渠道统计不完整，请刷新。')
    const latency_samples = countOrZero(row.latency_samples), latency_p50_ms = countOrZero(row.latency_p50_ms), latency_p95_ms = countOrZero(row.latency_p95_ms)
    if (!validCount(latency_samples) || !validCount(latency_p50_ms) || !validCount(latency_p95_ms) || (latency_samples === 0 && (latency_p50_ms !== 0 || latency_p95_ms !== 0)) || (latency_samples > 0 && latency_p95_ms < latency_p50_ms)) throw new OperatorError(200, 'invalid_response', '渠道耗时统计不完整，请刷新。')
    let succeeded = 0, failed = 0
    for (const [index, bucket] of row.buckets.entries()) {
      const { fromMs: expectedFrom, toMs: expectedTo } = statisticsBucketBounds(layout, index)
      if (!bucket || typeof bucket.from !== 'string' || typeof bucket.to !== 'string' || Date.parse(bucket.from) !== expectedFrom || Date.parse(bucket.to) !== expectedTo || !validCount(bucket.succeeded) || !validCount(bucket.failed)) throw new OperatorError(200, 'invalid_response', '渠道分时统计不完整，请刷新。')
      succeeded += bucket.succeeded; failed += bucket.failed
    }
    if (succeeded !== row.succeeded || failed !== row.failed) throw new OperatorError(200, 'invalid_response', '渠道统计合计不一致，请刷新。')
    result[row.channel_id] = { ...row, latency_samples, latency_p50_ms, latency_p95_ms, from: data.from, to: data.to }
  }
  if (ids.some(id => !result[id])) throw new OperatorError(200, 'invalid_response', '部分渠道统计缺失，请刷新。')
  return result
}
