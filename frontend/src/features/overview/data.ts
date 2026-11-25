import type { PublicModel } from '@/shared/domain/models'
import type { ModelStatistics } from '@/shared/domain/model-statistics'
import { statisticsBucketLayout } from '@/shared/statistics-window'

export type OverviewModel = Pick<PublicModel, 'id' | 'public_id' | 'status' | 'active_revision_id'>

export type OverviewModelRow = {
  id: string
  name: string
  status: PublicModel['status']
  published: boolean
  succeeded: bigint
  failed: bigint
  in_flight: bigint
  total: bigint
  latency_samples: number
  latency_p50_ms: number
  latency_p95_ms: number
  buckets: ModelStatistics['data'][string]['buckets']
}

export type CompletionSummary = {
  succeeded: bigint
  failed: bigint
  inFlight: bigint
  total: bigint
}

export function summarizeModelStatistics(statistics: ModelStatistics | null): CompletionSummary {
  return Object.values(statistics?.data ?? {}).reduce((summary, model) => ({
    succeeded: summary.succeeded + model.succeeded,
    failed: summary.failed + model.failed,
    inFlight: summary.inFlight + model.in_flight,
    total: summary.total + model.succeeded + model.failed,
  }), { succeeded: 0n, failed: 0n, inFlight: 0n, total: 0n })
}

export function buildCompletionTrend(statistics: ModelStatistics | null) {
  const models = Object.values(statistics?.data ?? {})
  const referenceBuckets = models[0]?.buckets ?? []
  const ids = statisticsBucketIDs(statistics, referenceBuckets.length)
  return referenceBuckets.map((bucket, index) => {
    const succeeded = models.reduce((total, model) => total + (model.buckets[index]?.succeeded ?? 0n), 0n)
    const failed = models.reduce((total, model) => total + (model.buckets[index]?.failed ?? 0n), 0n)
    const total = succeeded + failed
    const successRate = total ? Number((succeeded * 1000n + total / 2n) / total) / 10 : null
    return { id: ids[index], from: bucket.from, to: bucket.to, succeeded, failed, total, successRate }
  })
}

// Clipped edge buckets keep their natural hour/day identity as a rolling
// query advances, without changing the precise boundaries used in tooltips.
function statisticsBucketIDs(statistics: ModelStatistics | null, count: number): string[] {
  if (!statistics) return []
  const layout = statisticsBucketLayout(Date.parse(statistics.from), Date.parse(statistics.to))
  return Array.from({ length: count }, (_, index) => layout ? new Date(layout.originMs + index * layout.widthMs).toISOString() : String(index))
}

export function chartPoint(id: string, value: number | null) {
  return { id, name: id, value }
}

export function chartCount(value: bigint): number {
  const maximum = BigInt(Number.MAX_SAFE_INTEGER)
  return value > maximum ? Number.MAX_SAFE_INTEGER : Number(value)
}

export function buildModelOverview(models: OverviewModel[], statistics: ModelStatistics | null) {
  const rows: OverviewModelRow[] = statistics ? models.flatMap(model => {
    const stat = statistics.data[model.id]
    return stat ? [{
      id: model.id,
      name: model.public_id,
      status: model.status,
      published: Boolean(model.active_revision_id),
      succeeded: stat.succeeded,
      failed: stat.failed,
      in_flight: stat.in_flight,
      total: stat.succeeded + stat.failed,
      latency_samples: stat.latency_samples,
      latency_p50_ms: stat.latency_p50_ms,
      latency_p95_ms: stat.latency_p95_ms,
      buckets: stat.buckets,
    }] : []
  }).sort((left, right) => left.total === right.total ? left.name.localeCompare(right.name) : left.total > right.total ? -1 : 1) : []

  // Keep stacked series stable when the traffic ranking changes.
  const activeRows = rows.filter(row => row.total > 0n).sort((left, right) => left.name.localeCompare(right.name) || left.id.localeCompare(right.id))
  const referenceBuckets = activeRows[0]?.buckets ?? (statistics ? Object.values(statistics.data)[0]?.buckets : undefined)
  const labels = Array.from({ length: referenceBuckets?.length ?? 0 }, (_, index) => referenceBuckets?.[index]?.from ?? '')
  const bucketIDs = statisticsBucketIDs(statistics, labels.length)
  const bucketWindows = Array.from({ length: referenceBuckets?.length ?? 0 }, (_, index) => referenceBuckets?.[index] ?? null)
  const series = activeRows.map(row => ({ id: row.id, name: row.name, data: row.buckets.map(bucket => chartCount(bucket.succeeded + bucket.failed)) }))
  const latencyRows = rows.filter(row => row.latency_samples > 0)
    .sort((left, right) => right.latency_p95_ms - left.latency_p95_ms)
    .slice(0, 6)
  const latencyTrend = {
    bucketIDs,
    labels: Array.from({ length: latencyRows[0]?.buckets.length ?? referenceBuckets?.length ?? 0 }, (_, index) => latencyRows[0]?.buckets[index]?.from ?? referenceBuckets?.[index]?.from ?? ''),
    bucketWindows: Array.from({ length: latencyRows[0]?.buckets.length ?? referenceBuckets?.length ?? 0 }, (_, index) => latencyRows[0]?.buckets[index] ?? referenceBuckets?.[index] ?? null),
    series: latencyRows.map(row => ({
      id: row.id,
      name: row.name,
      p50: row.buckets.map(bucket => bucket.latency_samples ? bucket.latency_p50_ms : null),
      p95: row.buckets.map(bucket => bucket.latency_samples ? bucket.latency_p95_ms : null),
    })),
  }
  return { rows, trend: { labels, bucketIDs, bucketWindows, series }, latencyTrend }
}
