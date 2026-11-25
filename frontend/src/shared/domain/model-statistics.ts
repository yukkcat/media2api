import { OperatorError } from '@/shared/api/transport'
import { statisticsBucketBounds, statisticsBucketLayout, type StatisticsWindow } from '@/shared/statistics-window'

export type ModelBucket = {
  from: string
  to: string
  succeeded: bigint
  failed: bigint
  latency_samples: number
  latency_p50_ms: number
  latency_p95_ms: number
}

export type ModelCount = {
  model_id: string
  succeeded: bigint
  failed: bigint
  in_flight: bigint
  latency_samples: number
  latency_p50_ms: number
  latency_p95_ms: number
  buckets: ModelBucket[]
}

export type ModelStatistics = {
  from: string
  to: string
  data: Record<string, ModelCount>
}

export type LatencyStatisticsBucket = { from: string; to: string; samples: number; p50_ms: number; p95_ms: number }
export type LatencyStatistics = { from: string; to: string; completion: CompletionLatencySummary; data: LatencyStatisticsBucket[] }
export type CompletionLatencySummary = { samples: number; average_ms: number; p50_ms: number; p95_ms: number }

const maxInt64 = 9_223_372_036_854_775_807n

function invalid(message = '模型统计响应不完整，请重试。'): never { throw new OperatorError(200, 'invalid_response', message) }
function object(value: unknown): Record<string, unknown> { if (!value || typeof value !== 'object' || Array.isArray(value)) invalid(); return value as Record<string, unknown> }
function timestamp(value: unknown): { text: string; ms: number } { if (typeof value !== 'string') invalid(); const ms = Date.parse(value); if (!Number.isFinite(ms)) invalid(); return { text: value, ms } }
function count(value: unknown): bigint { let parsed: bigint; try { if (typeof value === 'number') { if (!Number.isSafeInteger(value) || value < 0) invalid(); parsed = BigInt(value) } else if (typeof value === 'string' && /^(0|[1-9][0-9]*)$/.test(value)) parsed = BigInt(value); else invalid() } catch { return invalid() }; if (parsed > maxInt64) invalid(); return parsed }
function safeNumber(value: unknown): number { const parsed = count(value); if (parsed > BigInt(Number.MAX_SAFE_INTEGER)) invalid('模型耗时统计超出前端可表示范围，请重试。'); return Number(parsed) }

export function readModelStatistics(value: unknown, expectedIDs: string[], expectedWindow?: StatisticsWindow, allowEmpty = false): ModelStatistics {
  const response = object(value), from = timestamp(response.from), to = timestamp(response.to), layout = statisticsBucketLayout(from.ms, to.ms)
  if (!layout || !Array.isArray(response.data) || (expectedWindow && (Date.parse(expectedWindow.from) !== from.ms || Date.parse(expectedWindow.to) !== to.ms))) invalid('模型统计时间范围或数据结构不正确，请重试。')
  const expected = new Set(expectedIDs)
  if (expected.size !== expectedIDs.length || expected.size > 100 || (!allowEmpty && expected.size < 1)) invalid()
  const data: Record<string, ModelCount> = Object.create(null) as Record<string, ModelCount>
  for (const raw of response.data) {
    const row = object(raw)
    if (typeof row.model_id !== 'string' || !expected.has(row.model_id) || data[row.model_id] || !Array.isArray(row.buckets) || row.buckets.length !== layout.count) invalid()
    const buckets: ModelBucket[] = []; let succeeded = 0n, failed = 0n
    for (const [index, rawBucket] of row.buckets.entries()) {
      const bucket = object(rawBucket), bucketFrom = timestamp(bucket.from), bucketTo = timestamp(bucket.to)
      const { fromMs: expectedFrom, toMs: expectedTo } = statisticsBucketBounds(layout, index)
      if (bucketFrom.ms !== expectedFrom || bucketTo.ms !== expectedTo) invalid('模型逐时统计不完整，请重试。')
      const bucketSucceeded = count(bucket.succeeded), bucketFailed = count(bucket.failed), bucketLatencySamples = safeNumber(bucket.latency_samples), bucketLatencyP50Ms = safeNumber(bucket.latency_p50_ms), bucketLatencyP95Ms = safeNumber(bucket.latency_p95_ms)
      if (bucketLatencySamples === 0 && (bucketLatencyP50Ms !== 0 || bucketLatencyP95Ms !== 0) || bucketLatencyP95Ms < bucketLatencyP50Ms) invalid('模型逐时耗时统计不完整，请重试。')
      succeeded += bucketSucceeded; failed += bucketFailed
      buckets.push({ from: bucketFrom.text, to: bucketTo.text, succeeded: bucketSucceeded, failed: bucketFailed, latency_samples: bucketLatencySamples, latency_p50_ms: bucketLatencyP50Ms, latency_p95_ms: bucketLatencyP95Ms })
    }
    const rowSucceeded = count(row.succeeded), rowFailed = count(row.failed), latency_samples = safeNumber(row.latency_samples), latency_p50_ms = safeNumber(row.latency_p50_ms), latency_p95_ms = safeNumber(row.latency_p95_ms)
    if (latency_samples === 0 && (latency_p50_ms !== 0 || latency_p95_ms !== 0) || latency_p95_ms < latency_p50_ms) invalid('模型耗时统计不完整，请重试。')
    if (rowSucceeded !== succeeded || rowFailed !== failed) invalid('模型统计合计不一致，请重试。')
    data[row.model_id] = { model_id: row.model_id, succeeded: rowSucceeded, failed: rowFailed, in_flight: count(row.in_flight), latency_samples, latency_p50_ms, latency_p95_ms, buckets }
  }
  if (expectedIDs.some(id => !data[id])) invalid('部分模型统计缺失，请重试。')
  return { from: from.text, to: to.text, data }
}

export function readLatencyStatistics(value: unknown, expectedWindow?: StatisticsWindow): LatencyStatistics {
  const response = object(value), from = timestamp(response.from), to = timestamp(response.to), layout = statisticsBucketLayout(from.ms, to.ms)
  if (!layout || !Array.isArray(response.data) || response.data.length !== layout.count || (expectedWindow && (Date.parse(expectedWindow.from) !== from.ms || Date.parse(expectedWindow.to) !== to.ms))) invalid('全局耗时统计时间范围或数据结构不正确，请重试。')
  const rawCompletion = object(response.completion), completion = { samples: safeNumber(rawCompletion.samples), average_ms: safeNumber(rawCompletion.average_ms), p50_ms: safeNumber(rawCompletion.p50_ms), p95_ms: safeNumber(rawCompletion.p95_ms) }
  if (completion.samples === 0 && (completion.average_ms !== 0 || completion.p50_ms !== 0 || completion.p95_ms !== 0) || completion.p95_ms < completion.p50_ms) invalid('任务完成耗时统计不完整，请重试。')
  const data: LatencyStatisticsBucket[] = []
  for (const [index, raw] of response.data.entries()) {
    const row = object(raw), bucketFrom = timestamp(row.from), bucketTo = timestamp(row.to)
    const { fromMs: expectedFrom, toMs: expectedTo } = statisticsBucketBounds(layout, index)
    if (bucketFrom.ms !== expectedFrom || bucketTo.ms !== expectedTo) invalid('全局逐时耗时统计不完整，请重试。')
    const samples = safeNumber(row.samples), p50_ms = safeNumber(row.p50_ms), p95_ms = safeNumber(row.p95_ms)
    if (samples === 0 && (p50_ms !== 0 || p95_ms !== 0) || p95_ms < p50_ms) invalid('全局耗时统计不完整，请重试。')
    data.push({ from: bucketFrom.text, to: bucketTo.text, samples, p50_ms, p95_ms })
  }
  return { from: from.text, to: to.text, completion, data }
}

export function successRateBasisPoints(stat: Pick<ModelCount, 'succeeded' | 'failed'>): number | null { const total = stat.succeeded + stat.failed; if (total === 0n) return null; return Number((stat.succeeded * 10_000n + total / 2n) / total) }
export function formatModelCount(value: bigint): string { return new Intl.NumberFormat('zh-CN').format(value) }
export function modelHealth(stat: ModelCount): 'healthy' | 'attention' | 'critical' | 'idle' { const rate = successRateBasisPoints(stat); if (rate === null) return 'idle'; if (rate < 8_000) return 'critical'; if (rate < 9_500) return 'attention'; return 'healthy' }
export function bucketHealth(bucket: ModelBucket): 'empty' | 'success' | 'mixed' | 'failure' { if (bucket.succeeded === 0n && bucket.failed === 0n) return 'empty'; if (bucket.failed === 0n) return 'success'; if (bucket.succeeded === 0n) return 'failure'; return 'mixed' }
