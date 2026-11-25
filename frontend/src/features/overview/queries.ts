import type { Count as ChannelCount } from '@/shared/domain/channel-statistics'
import type { CompletionLatencySummary, ModelStatistics } from '@/shared/domain/model-statistics'
import { readChannelRuntime, readChannelRuntimeBatch } from '@/shared/api/operator-catalog'
import type { ChannelRuntimeMap } from '@/shared/domain/channels'
import type { OperatorClient } from '@/shared/api/transport'
import { readTenantOverview, type OverviewChannel, type OverviewModel, type OverviewSummary, type TenantOverview } from './api'
import type { StatisticsWindow } from '@/shared/statistics-window'

export type OverviewData = {
  window: StatisticsWindow
  generatedAt: string
  summary: OverviewSummary
  channels: OverviewChannel[]
  channelStatistics: Record<string, ChannelCount>
  models: OverviewModel[]
  modelStatistics: ModelStatistics | null
  completionLatency: CompletionLatencySummary
  runtime: ChannelRuntimeMap
  runtimeAvailable: boolean
  channelStatisticsAvailable: boolean
  modelsAvailable: boolean
  modelStatisticsAvailable: boolean
}

function readRuntime(snapshot: TenantOverview): ChannelRuntimeMap {
  const result: ChannelRuntimeMap = {}
  if (!snapshot.runtime_available) return result
  for (const channel of snapshot.channels) {
    if (channel.in_flight === undefined || channel.limit === undefined || channel.available === undefined || !channel.captured_at) continue
    result[channel.id] = readChannelRuntime({ in_flight: channel.in_flight, limit: channel.limit, available: channel.available, captured_at: channel.captured_at })
  }
  return result
}

export async function readOverviewData(api: OperatorClient, tenantID: string, requestedWindow: StatisticsWindow, signal: AbortSignal): Promise<OverviewData> {
  const base = `/operator/v1/tenants/${encodeURIComponent(tenantID)}`
  const overviewParams = new URLSearchParams({ from: requestedWindow.from, to: requestedWindow.to })
  const snapshot = readTenantOverview(await api.get<unknown>(`${base}/overview?${overviewParams.toString()}`, signal), requestedWindow)
  const summary = snapshot.summary
  return {
    window: snapshot.window,
    generatedAt: snapshot.generated_at,
    summary,
    channels: snapshot.channels,
    channelStatistics: snapshot.channel_statistics,
    models: snapshot.models,
    modelStatistics: snapshot.model_statistics,
    completionLatency: {
      samples: summary.completion_samples,
      average_ms: summary.average_completion_ms,
      p50_ms: summary.completion_p50_ms,
      p95_ms: summary.completion_p95_ms,
    },
    runtime: readRuntime(snapshot),
    runtimeAvailable: snapshot.runtime_available,
    channelStatisticsAvailable: true,
    modelsAvailable: true,
    modelStatisticsAvailable: true,
  }
}

/**
 * Read only the short-lived channel runtime projection used by the live
 * concurrency panel. Keeping this separate from the statistics query lets the
 * dashboard refresh telemetry frequently without re-running all historical
 * aggregates.
 */
export async function readOverviewRuntime(api: OperatorClient, tenantID: string, channelIDs: readonly string[], signal: AbortSignal): Promise<ChannelRuntimeMap> {
  if (!channelIDs.length) return {}
  const base = `/operator/v1/tenants/${encodeURIComponent(tenantID)}`
  const snapshots: ChannelRuntimeMap = {}
  for (let offset = 0; offset < channelIDs.length; offset += 100) {
    const batch = channelIDs.slice(offset, offset + 100)
    const params = new URLSearchParams({ channel_ids: batch.join(',') })
    Object.assign(snapshots, readChannelRuntimeBatch(await api.get<unknown>(`${base}/channels/runtime?${params.toString()}`, signal), batch))
  }
  return snapshots
}
