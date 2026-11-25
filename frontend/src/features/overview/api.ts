import type { components } from '@/shared/api/generated'
import { OperatorError, operatorInt64 } from '@/shared/api/transport'
import { type Channel } from '@/shared/domain/channels'
import { readChannelStatistics, type Count as ChannelCount } from '@/shared/domain/channel-statistics'
import { readModelStatistics, type ModelStatistics } from '@/shared/domain/model-statistics'
import { statisticsBucketLayout, type StatisticsWindow } from '@/shared/statistics-window'

type OverviewContract = components['schemas']['TenantOverview']

export type OverviewSummary = {
  succeeded: bigint
  failed: bigint
  in_flight: bigint
  success_rate: number
  completion_samples: number
  average_completion_ms: number
  completion_p50_ms: number
  completion_p95_ms: number
}

export type OverviewModel = {
  id: string
  public_id: string
  status: 'ACTIVE' | 'DISABLED'
  active_revision_id?: string
  succeeded: bigint
  failed: bigint
  in_flight: bigint
  latency_samples: number
  latency_p50_ms: number
  latency_p95_ms: number
  buckets: ModelStatistics['data'][string]['buckets']
}

export type OverviewChannel = {
  id: string
  name: string
  protocol: Channel['protocol']
  status: 'ACTIVE' | 'DISABLED'
  model_count: bigint
  max_remote_operations: number
  in_flight?: number
  limit?: number
  available?: number
  captured_at?: string
  succeeded: bigint
  failed: bigint
  latency_samples: number
  latency_p50_ms: number
  latency_p95_ms: number
  buckets: ChannelCount['buckets']
}

export type TenantOverview = {
  generated_at: string
  window: StatisticsWindow
  summary: OverviewSummary
  runtime_available: boolean
  runtime_captured_at?: string
  models: OverviewModel[]
  channels: OverviewChannel[]
  model_statistics: ModelStatistics
  channel_statistics: Record<string, ChannelCount>
}

function invalid(message = '概览响应不完整，请刷新重试。'): never {
  throw new OperatorError(200, 'invalid_response', message)
}

function object(value: unknown): Record<string, unknown> {
  if (!value || typeof value !== 'object' || Array.isArray(value)) return invalid()
  return value as Record<string, unknown>
}

function text(value: unknown, message = '概览响应包含无效文本。'): string {
  if (typeof value !== 'string' || !value.trim()) return invalid(message)
  return value
}

function timestamp(value: unknown): string {
  const result = text(value, '概览响应包含无效时间。')
  if (!Number.isFinite(Date.parse(result))) return invalid('概览响应包含无效时间。')
  return result
}

function int64(value: unknown, message = '概览响应包含无效整数。'): bigint {
  if (typeof value !== 'number' && typeof value !== 'string') return invalid(message)
  try {
    const exact = operatorInt64(value).value
    const result = BigInt(exact)
    if (result < 0n) return invalid(message)
    return result
  } catch {
    return invalid(message)
  }
}

function safeInt(value: unknown, message = '概览响应包含超出范围的数值。'): number {
  const result = int64(value, message)
  if (result > BigInt(Number.MAX_SAFE_INTEGER)) return invalid(message)
  return Number(result)
}

function id(value: unknown, prefix: 'pm' | 'chn' | 'mr'): string {
  const result = text(value, '概览响应包含无效资源 ID。')
  if (!new RegExp(`^${prefix}_[0-9A-HJKMNP-TV-Z]{26}$`).test(result)) return invalid('概览响应包含无效资源 ID。')
  return result
}

function status(value: unknown): 'ACTIVE' | 'DISABLED' {
  if (value !== 'ACTIVE' && value !== 'DISABLED') return invalid('概览响应包含无效状态。')
  return value
}

function protocol(value: unknown): Channel['protocol'] {
  if (value !== 'FAKE' && value !== 'OPENAI' && value !== 'GEMINI' && value !== 'MEDIA2API' && value !== 'CUSTOM') return invalid('概览响应包含无效协议。')
  return value
}

function percentilePair(item: Record<string, unknown>): { latency_samples: number; latency_p50_ms: number; latency_p95_ms: number } {
  const latency_samples = safeInt(item.latency_samples)
  const latency_p50_ms = safeInt(item.latency_p50_ms)
  const latency_p95_ms = safeInt(item.latency_p95_ms)
  if (latency_samples === 0 && (latency_p50_ms !== 0 || latency_p95_ms !== 0) || latency_p95_ms < latency_p50_ms) return invalid('概览响应包含不完整的耗时统计。')
  return { latency_samples, latency_p50_ms, latency_p95_ms }
}

function expectedWindow(value: StatisticsWindow, actualFrom: string, actualTo: string): void {
  if (!statisticsBucketLayout(Date.parse(actualFrom), Date.parse(actualTo)) || Date.parse(value.from) !== Date.parse(actualFrom) || Date.parse(value.to) !== Date.parse(actualTo)) {
    return invalid('概览与统计时间范围不一致，请刷新重试。')
  }
}

function readRuntime(item: Record<string, unknown>): Pick<OverviewChannel, 'in_flight' | 'limit' | 'available' | 'captured_at'> | undefined {
  const keys = ['in_flight', 'limit', 'available', 'captured_at']
  const present = keys.map(key => Object.hasOwn(item, key) && item[key] !== undefined)
  if (!present.some(Boolean)) return undefined
  if (!present.every(Boolean)) return invalid('概览响应包含不完整的实时并发快照。')
  const in_flight = safeInt(item.in_flight)
  const limit = safeInt(item.limit)
  const available = safeInt(item.available)
  if (available !== Math.max(0, limit - in_flight)) return invalid('概览响应包含无效的实时并发快照。')
  return { in_flight, limit, available, captured_at: timestamp(item.captured_at) }
}

export function readTenantOverview(value: unknown, window: StatisticsWindow): TenantOverview {
  const response = object(value) as Partial<OverviewContract> & Record<string, unknown>
  const from = timestamp(response.from)
  const to = timestamp(response.to)
  expectedWindow(window, from, to)
  const generated_at = timestamp(response.generated_at)
  const summaryValue = object(response.summary)
  const summary: OverviewSummary = {
    succeeded: int64(summaryValue.succeeded),
    failed: int64(summaryValue.failed),
    in_flight: int64(summaryValue.in_flight),
    success_rate: typeof summaryValue.success_rate === 'number' && Number.isFinite(summaryValue.success_rate) && summaryValue.success_rate >= 0 && summaryValue.success_rate <= 1 ? summaryValue.success_rate : invalid('概览响应包含无效成功率。'),
    completion_samples: safeInt(summaryValue.completion_samples),
    average_completion_ms: safeInt(summaryValue.average_completion_ms),
    completion_p50_ms: safeInt(summaryValue.completion_p50_ms),
    completion_p95_ms: safeInt(summaryValue.completion_p95_ms),
  }
  if (summary.completion_samples === 0 && (summary.average_completion_ms !== 0 || summary.completion_p50_ms !== 0 || summary.completion_p95_ms !== 0) || summary.completion_p95_ms < summary.completion_p50_ms) return invalid('概览响应包含不完整的完成耗时统计。')

  if (typeof response.runtime_available !== 'boolean' || !Array.isArray(response.models) || !Array.isArray(response.channels) || response.models.length > 100 || response.channels.length > 100) return invalid()
  const modelRows: Array<Pick<OverviewModel, 'id' | 'public_id' | 'status' | 'active_revision_id'> & Pick<OverviewModel, 'succeeded' | 'failed' | 'in_flight' | 'latency_samples' | 'latency_p50_ms' | 'latency_p95_ms'>> = []
  const modelIDs = new Set<string>()
  for (const raw of response.models) {
    const item = object(raw)
    const modelID = id(item.id, 'pm')
    if (modelIDs.has(modelID)) return invalid('概览响应包含重复模型。')
    modelIDs.add(modelID)
    modelRows.push({ id: modelID, public_id: text(item.public_id), status: status(item.status), ...(item.active_revision_id !== undefined ? { active_revision_id: id(item.active_revision_id, 'mr') } : {}), succeeded: int64(item.succeeded), failed: int64(item.failed), in_flight: int64(item.in_flight), ...percentilePair(item) })
  }
  const modelStatistics = readModelStatistics(response.model_statistics, [...modelIDs], { from, to }, true)
  const models: OverviewModel[] = modelRows.map(row => {
    const statistic = modelStatistics.data[row.id]
    if (row.succeeded !== statistic.succeeded || row.failed !== statistic.failed || row.in_flight !== statistic.in_flight || row.latency_samples !== statistic.latency_samples || row.latency_p50_ms !== statistic.latency_p50_ms || row.latency_p95_ms !== statistic.latency_p95_ms) return invalid('概览模型汇总与分桶统计不一致。')
    return { ...row, buckets: statistic.buckets }
  })
  const channelRows: Array<Pick<OverviewChannel, 'id' | 'name' | 'protocol' | 'status' | 'model_count' | 'max_remote_operations' | 'in_flight' | 'limit' | 'available' | 'captured_at' | 'succeeded' | 'failed' | 'latency_samples' | 'latency_p50_ms' | 'latency_p95_ms'>> = []
  const channelIDs = new Set<string>()
  const runtime: Array<Pick<OverviewChannel, 'in_flight' | 'limit' | 'available' | 'captured_at'> | undefined> = []
  for (const raw of response.channels) {
    const item = object(raw)
    const channelID = id(item.id, 'chn')
    if (channelIDs.has(channelID)) return invalid('概览响应包含重复渠道。')
    channelIDs.add(channelID)
    const channelRuntime = readRuntime(item)
    runtime.push(channelRuntime)
    channelRows.push({ id: channelID, name: text(item.name), protocol: protocol(item.protocol), status: status(item.status), model_count: int64(item.model_count), max_remote_operations: safeInt(item.max_remote_operations), ...(channelRuntime ?? {}), succeeded: int64(item.succeeded), failed: int64(item.failed), ...percentilePair(item) })
  }
  const channelStatistics = readChannelStatistics(response.channel_statistics, [...channelIDs], { from, to })
  const channels: OverviewChannel[] = channelRows.map(row => {
    const statistic = channelStatistics[row.id]
    if (row.succeeded !== BigInt(statistic.succeeded) || row.failed !== BigInt(statistic.failed) || row.latency_samples !== statistic.latency_samples || row.latency_p50_ms !== statistic.latency_p50_ms || row.latency_p95_ms !== statistic.latency_p95_ms) return invalid('概览渠道汇总与分桶统计不一致。')
    return { ...row, buckets: statistic.buckets }
  })
  if (response.runtime_available && channels.some((_, index) => !runtime[index])) return invalid('概览响应标记实时并发可用，但渠道快照不完整。')
  const runtime_captured_at = response.runtime_captured_at === undefined ? undefined : timestamp(response.runtime_captured_at)
  return { generated_at, window: { from, to }, summary, runtime_available: response.runtime_available, ...(runtime_captured_at ? { runtime_captured_at } : {}), models, channels, model_statistics: modelStatistics, channel_statistics: channelStatistics }
}
