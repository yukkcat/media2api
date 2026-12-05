import type { Count as ChannelCount } from '@/shared/domain/channel-statistics'
import { modelHealth, successRateBasisPoints, type ModelStatistics } from '@/shared/domain/model-statistics'
import { SUCCESS_RATE_GOOD_MIN, SUCCESS_RATE_WARNING_MIN } from '@/shared/domain/success-rate'
import type { OverviewChannel, OverviewModel } from './api'
import { buildCompletionTrend, buildModelOverview } from './data'
import type { OverviewData } from './queries'

/**
 * Derived values used by the overview panels.
 *
 * Keep these calculations in one place so every panel reads the same snapshot
 * and the dashboard does not repeatedly walk the model/channel collections.
 */
export type ChannelLatencyRow = {
  channel: OverviewChannel
  p50: number
  p95: number
}

export type ChannelPerformanceHealth = 'empty' | 'success' | 'mixed' | 'failure'

export type ChannelPerformanceRow = {
  channel: OverviewChannel
  stat: ChannelCount | undefined
  total: number
  successRate: number | null
  health: ChannelPerformanceHealth
}

export type ModelPerformanceHealth = 'critical' | 'attention' | 'idle' | 'healthy' | 'unavailable'

export type ModelPerformanceRow = {
  model: OverviewModel
  stat: ModelStatistics['data'][string] | undefined
  health: ModelPerformanceHealth
  successRate: number | null
}

export type OverviewAnalytics = {
  modelOverview: ReturnType<typeof buildModelOverview>
  completionTrend: ReturnType<typeof buildCompletionTrend>
  statisticsWindow: { from: string; to: string } | null
  channelFailedTotal: bigint
  channelLatencyRanking: ChannelLatencyRow[]
  channelPerformanceRows: ChannelPerformanceRow[]
  modelPerformanceRows: ModelPerformanceRow[]
}

const modelHealthOrder: Record<Exclude<ModelPerformanceHealth, 'unavailable'> | 'unavailable', number> = {
  critical: 0,
  attention: 1,
  idle: 2,
  healthy: 3,
  unavailable: 4,
}

/**
 * Build all derived overview data from a single query result.
 *
 * The returned arrays are already ordered the same way as the existing page:
 * latency and performance panels can still apply their existing display slices
 * without changing the visible behavior.
 */
// Runtime telemetry is deliberately outside the input: a concurrency tick
// must not rebuild historical series, rankings or model health.
export type OverviewAnalyticsInput = Pick<OverviewData, 'models' | 'modelStatistics' | 'modelStatisticsAvailable' | 'channels' | 'channelStatistics'>

export function buildOverviewAnalytics(data: OverviewAnalyticsInput): OverviewAnalytics {
  const modelOverview = buildModelOverview(data.models, data.modelStatistics)
  const completionTrend = buildCompletionTrend(data.modelStatistics)
  const statisticsWindow = data.modelStatistics ? { from: data.modelStatistics.from, to: data.modelStatistics.to } : null

  const channelLatencyRanking = data.channels.flatMap(channel => {
    const stat = data.channelStatistics[channel.id]
    return stat?.latency_samples ? [{ channel, p50: stat.latency_p50_ms, p95: stat.latency_p95_ms }] : []
  }).sort((left, right) => right.p95 - left.p95).slice(0, 6)

  const channelPerformanceRows = data.channels.map(channel => {
    const stat = data.channelStatistics[channel.id]
    const total = stat ? stat.succeeded + stat.failed : 0
    const successRate = total ? stat!.succeeded / total * 100 : null
    const health: ChannelPerformanceHealth = successRate === null ? 'empty' : successRate >= SUCCESS_RATE_GOOD_MIN ? 'success' : successRate >= SUCCESS_RATE_WARNING_MIN ? 'mixed' : 'failure'
    return { channel, stat, total, successRate, health }
  }).sort((left, right) => (left.successRate ?? -1) - (right.successRate ?? -1))

  const modelPerformanceRows = data.models.map(model => {
    const stat = data.modelStatistics?.data[model.id]
    const health: ModelPerformanceHealth = !data.modelStatisticsAvailable ? 'unavailable' : stat ? modelHealth(stat) : 'idle'
    const successRate = stat ? successRateBasisPoints(stat) : null
    return { model, stat, health, successRate }
  }).sort((left, right) => {
    const healthRank = modelHealthOrder[left.health] - modelHealthOrder[right.health]
    if (healthRank) return healthRank
    const leftFailures = left.stat?.failed ?? 0n
    const rightFailures = right.stat?.failed ?? 0n
    if (leftFailures !== rightFailures) return leftFailures > rightFailures ? -1 : 1
    return left.model.public_id.localeCompare(right.model.public_id)
  })

  const channelFailedTotal = data.channels.reduce((sum, channel) => sum + BigInt(data.channelStatistics[channel.id]?.failed ?? 0), 0n)

  return { modelOverview, completionTrend, statisticsWindow, channelFailedTotal, channelLatencyRanking, channelPerformanceRows, modelPerformanceRows }
}

