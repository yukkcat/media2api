import { useQuery, useQueryClient } from '@tanstack/react-query'
import { Activity, ArrowRight, ChartColumn, Check, CheckCircle2, CircleGauge, CircleX, Clock3, Layers3, LoaderCircle, Server, Timer } from 'lucide-react'
import { lazy, Suspense, useCallback, useEffect, useMemo, useState, type ReactNode } from 'react'
import { Link } from 'react-router-dom'
import { useOperatorSession } from '@/app/session'
import { protocolLabels, type ChannelRuntimeMap } from '@/shared/domain/channels'
import { formatModelCount } from '@/shared/domain/model-statistics'
import { formatDuration } from '@/shared/domain/formatting'
import { HoverSummary } from '@/shared/components/hover-summary'
import { formatStatisticsTimestamp } from '@/shared/statistics-window'
import { chartCount, chartPoint } from './data'
import { buildOverviewAnalytics, type OverviewAnalytics } from './analytics'
import { readOverviewRuntime, type OverviewData } from './queries'
import { OVERVIEW_RUNTIME_INTERVAL_MS, overviewLiveQueryPolicy, overviewStatisticsQueryOptions, overviewStatisticsRefreshInterval, type OverviewQueryData } from './query-policy'
import type { OverviewModel } from './api'
import { RefreshButton } from '@/shared/components/refresh-button'
import { ConnectionNotice, EmptyState, ErrorState, LoadingState } from '@/shared/components/feedback'
import { ConsolePage } from '@/shared/components/console-page'
import { PageHeader } from '@/shared/components/structure'
import { chartLegend, chartTooltip, getModelChartColors, type ChartPalette } from '@/shared/components/chart-theme'
import { HoverDetails } from '@/shared/components/hover-details'
import { QueryRangeControl, type AppliedRange } from './query-range-control'
import { appliedRangeLabel } from './range'
import { formatOverviewAxisLabel, overviewTimeScale, type OverviewTimeScale } from './chart-time'
import '../support-pages.css'
import './overview.css'
import { keepPreviousDataWithinScope, useVisibleRefetchInterval } from '@/shared/query-policy'

const EChart = lazy(() => import('@/shared/components/echart'))
const numberFormatter = new Intl.NumberFormat('zh-CN')

function timeChartGrid(scale: OverviewTimeScale, top: number) {
  // Leave room for half of a full cross-year label at either end of the axis.
  return { left: 44, right: 36, top, bottom: scale === 'hour' ? 44 : 30, containLabel: false }
}

function timeAxis(labels: string[], scale: OverviewTimeScale, palette: ChartPalette) {
  const crossesYear = labels.length > 1 && formatOverviewAxisLabel(labels[0], 'day', true).slice(0, 4) !== formatOverviewAxisLabel(labels[labels.length - 1], 'day', true).slice(0, 4)
  return {
    type: 'category' as const,
    data: labels,
    axisTick: { show: false },
    axisLine: { show: false },
    axisLabel: {
      color: palette.muted, fontSize: 10, lineHeight: 14, margin: 10,
      interval: 'auto' as const, hideOverlap: true, showMinLabel: true, showMaxLabel: true,
      formatter: (value: string) => formatOverviewAxisLabel(value, scale, crossesYear),
    },
  }
}

type CapacitySummary = {
  inFlight: number | null
  boundedInFlight: number
  limit: number | null
  availableSlots: number
  unlimitedInFlight: number
  percent: number | null
}

export function Overview({ onConnect }: { onConnect: () => void }) {
  const session = useOperatorSession()
  const isConnected = session.connected && !!session.tenant
  return <ConsolePage className="m2-overview-page" layout={isConnected ? 'viewport' : 'natural'}>
    {(!session.connected || !session.tenant) && <PageHeader title="概览" />}
    {!session.connected ? <ConnectionNotice onConnect={onConnect} /> : !session.tenant ? <EmptyState title="暂无可管理的配置范围" description="管理服务尚未返回可用的配置范围。" /> : <ConnectedOverview key={`${session.sessionId}/${session.tenant.id}`} />}
  </ConsolePage>
}

function ConnectedOverview() {
  const { api, sessionId, tenant } = useOperatorSession()
  const queryClient = useQueryClient()
  const [range, setRange] = useState<AppliedRange>({ preset: '24h' })
  const rangeLabel = appliedRangeLabel(range)
  // Historical aggregates are expensive and do not need the same cadence as
  // the live concurrency projection. The runtime query below remains on a
  // 30-second interval.
  const statisticsRefetchInterval = useVisibleRefetchInterval(overviewStatisticsRefreshInterval(range))
  const runtimeRefetchInterval = useVisibleRefetchInterval(OVERVIEW_RUNTIME_INTERVAL_MS)
  const query = useQuery({
    ...overviewStatisticsQueryOptions(api!, sessionId, tenant!.id, range),
    refetchInterval: statisticsRefetchInterval,
  })
  const runtimeChannelIDs = useMemo(() => query.data?.channels.map(channel => channel.id).sort() ?? [], [query.data?.channels])
  const runtimeQueryKey = useMemo(() => ['overview-runtime', sessionId, tenant!.id, ...runtimeChannelIDs], [sessionId, tenant, runtimeChannelIDs])
  const runtimeQuery = useQuery<ChannelRuntimeMap>({
    ...overviewLiveQueryPolicy,
    queryKey: runtimeQueryKey,
    queryFn: ({ signal }) => readOverviewRuntime(api!, tenant!.id, runtimeChannelIDs, signal),
    enabled: !!query.data && !query.isPlaceholderData,
    initialData: () => query.data?.runtime,
    initialDataUpdatedAt: query.dataUpdatedAt,
    staleTime: 20_000,
    refetchInterval: runtimeRefetchInterval,
    placeholderData: keepPreviousDataWithinScope(['overview-runtime', sessionId, tenant!.id]),
  })
  useEffect(() => {
    if (query.data && !query.isPlaceholderData) queryClient.setQueryData(runtimeQueryKey, query.data.runtime)
  }, [query.data, query.isPlaceholderData, queryClient, runtimeQueryKey])
  const refresh = () => void query.refetch({ cancelRefetch: false })

  return <>
    <PageHeader title="概览" actions={<>
      <span className="m2-overview-range-label" aria-label={`当前统计范围：${rangeLabel}`}>{rangeLabel}</span>
      <RefreshButton onClick={refresh} refreshing={query.isFetching || runtimeQuery.isFetching} aria-label="刷新概览" />
      <QueryRangeControl value={range} onChange={setRange} />
    </>} />
    <div className="m2-overview-scroll-region">
      {query.isPending ? <LoadingState label="正在读取监控数据…" /> : query.error && !query.data ? <ErrorState message={query.error instanceof Error ? query.error.message : '读取配置资源失败。'} onRetry={refresh} /> : query.data && <>
        {query.error && <ErrorState compact message={`刷新失败，继续显示最近一次成功加载的数据。${query.error instanceof Error ? ` ${query.error.message}` : ''}`} onRetry={refresh} />}
        <OverviewDashboard data={query.data} runtime={runtimeQuery.data ?? query.data.runtime} runtimeAvailable={runtimeQuery.data ? runtimeChannelIDs.length === 0 || Object.keys(runtimeQuery.data).length === runtimeChannelIDs.length : query.data.runtimeAvailable} updatedAt={query.dataUpdatedAt} />
      </>}
    </div>
  </>
}

function OverviewDashboard({ data, runtime, runtimeAvailable, updatedAt }: { data: OverviewQueryData; runtime: ChannelRuntimeMap; runtimeAvailable: boolean; updatedAt: number }) {
  const capacity = useMemo(() => buildCapacity(runtime, runtimeAvailable), [runtime, runtimeAvailable])
  const { models, modelStatistics, modelStatisticsAvailable, channels, channelStatistics } = data
  const analytics = useMemo(() => buildOverviewAnalytics({ models, modelStatistics, modelStatisticsAvailable, channels, channelStatistics }), [models, modelStatistics, modelStatisticsAvailable, channels, channelStatistics])
  const rangeLabel = data.rangeLabel

  return <>
    <div className="m2-overview-sheet">
      <OverviewSummaryCards summary={data.summary} completionLatency={data.completionLatency} rangeLabel={rangeLabel} window={data.window} channelFailedTotal={analytics.channelFailedTotal} channelStatisticsAvailable={data.channelStatisticsAvailable} />
      <div className="m2-overview-top-grid">
        <ConcurrencyPanel capacity={capacity} runtimeAvailable={runtimeAvailable} channelCount={data.channels.length} activeJobs={data.summary.in_flight} />
        <CallsPanel analytics={analytics} models={data.models} available={data.modelStatisticsAvailable} modelsAvailable={data.modelsAvailable} rangeLabel={rangeLabel} />
      </div>
      <div className="m2-overview-analytics-grid">
        <ModelDistributionPanel analytics={analytics} models={data.models} available={data.modelStatisticsAvailable} rangeLabel={rangeLabel} />
        <CompletionResultsPanel analytics={analytics} models={data.models} available={data.modelStatisticsAvailable} rangeLabel={rangeLabel} />
        <ModelLatencyPanel analytics={analytics} models={data.models} available={data.modelStatisticsAvailable} rangeLabel={rangeLabel} />
        <ChannelLatencyPanel analytics={analytics} available={data.channelStatisticsAvailable} rangeLabel={rangeLabel} />
      </div>
      <div className="m2-overview-operations-grid">
        <ChannelPerformancePanel data={data} runtime={runtime} analytics={analytics} rangeLabel={rangeLabel} />
        <ModelPerformancePanel analytics={analytics} available={data.modelStatisticsAvailable} modelsAvailable={data.modelsAvailable} rangeLabel={rangeLabel} />
      </div>
    </div>
    <footer className="m2-overview-footer"><span>统计更新于 {formatStatisticsTimestamp(updatedAt)} · {data.statisticsAutoRefresh ? '每 5 分钟刷新' : '手动刷新'}</span><span>并发来自渠道实时快照，每 30 秒刷新；调用趋势按用户任务统计，渠道重试不重复计数</span></footer>
  </>
}

function usageWindowPath(status: 'SUCCEEDED' | 'FAILED', window: OverviewData['window']) {
  const params = new URLSearchParams({ status, time_field: 'terminal_at', from: window.from, to: window.to })
  return `/usage?${params.toString()}`
}

function OverviewSummaryCards({ summary, completionLatency, rangeLabel, window, channelFailedTotal, channelStatisticsAvailable }: { summary: OverviewData['summary']; completionLatency: OverviewData['completionLatency']; rangeLabel: string; window: OverviewData['window']; channelFailedTotal: bigint; channelStatisticsAvailable: boolean }) {
  const total = summary.succeeded + summary.failed
  const successRate = total ? summary.success_rate * 100 : null
  const hasCompletedTasks = total > 0n
  const preChannelFailed = channelStatisticsAvailable && summary.failed > channelFailedTotal ? summary.failed - channelFailedTotal : 0n
  const failedDetail = !hasCompletedTasks
    ? '暂无已完成任务'
    : !summary.failed
      ? `${rangeLabel}暂无失败`
      : preChannelFailed > 0n
        ? `渠道失败 ${formatCount(channelFailedTotal)} | 前置失败 ${formatCount(preChannelFailed)}`
        : '最终失败的用户任务'
  const failedTitle = preChannelFailed > 0n
    ? `达到最终失败状态的用户任务（按完成时间统计）。其中上游渠道调用失败 ${formatCount(channelFailedTotal)} 次，未进入渠道的前置准备或路由失败 ${formatCount(preChannelFailed)} 个任务。点击查看对应时间窗口日志。`
    : '达到最终失败状态的用户任务（按完成时间统计），不按渠道尝试次数重复计算。点击查看对应时间窗口日志。'

  return <section className="m2-overview-summary-grid" aria-label={`${rangeLabel}运行概况`}>
    <MetricCard
      label="成功率"
      value={successRate !== null ? `${successRate.toFixed(1)}%` : '—'}
      detail={total ? `${formatCount(summary.succeeded)} / ${formatCount(total)} 个已完成任务` : '暂无已完成任务'}
      tone="neutral"
      icon={<CircleGauge size={18} strokeWidth={1.8} aria-hidden="true" />}
      title="成功任务数除以成功与失败的已完成任务数（按任务完成时间落入统计窗口计算）"
    />
    <MetricCard
      label="成功任务"
      value={hasCompletedTasks ? formatCount(summary.succeeded) : '—'}
      detail={hasCompletedTasks ? '已完成并可交付结果' : '暂无已完成任务'}
      tone="success"
      to={summary.succeeded > 0n ? usageWindowPath('SUCCEEDED', window) : undefined}
      icon={<CheckCircle2 size={18} strokeWidth={1.8} aria-hidden="true" />}
      title="按完成时间落入当前范围的成功用户任务；渠道重试不会重复计数。点击按完成时间查看日志。"
    />
    <MetricCard
      label="失败任务"
      value={hasCompletedTasks ? formatCount(summary.failed) : '—'}
      detail={failedDetail}
      tone="danger"
      to={summary.failed > 0n ? usageWindowPath('FAILED', window) : undefined}
      icon={<CircleX size={18} strokeWidth={1.8} aria-hidden="true" />}
      title={failedTitle}
    />
    <MetricCard
      label="平均耗时"
      value={completionLatency && completionLatency.samples > 0 ? formatDuration(completionLatency.average_ms) : '—'}
      detail={completionLatency ? (completionLatency.samples > 0 ? `P50 ${formatDuration(completionLatency.p50_ms)} · P95 ${formatDuration(completionLatency.p95_ms)}` : '暂无成功任务耗时样本') : '完成耗时暂不可用'}
      tone="activity"
      icon={<Timer size={18} strokeWidth={1.8} aria-hidden="true" />}
      title={`成功任务从提交到完成的平均耗时，包含排队、重试和结果保存。${completionLatency ? `样本数 ${formatCount(completionLatency.samples)}。` : ''}P50 为中位数，P95 表示约 95% 的成功任务在该时间内完成。`}
    />
  </section>
}

function MetricCard({ label, value, detail, tone, icon, title, to }: { label: string; value: string; detail: string; tone: 'neutral' | 'success' | 'danger' | 'activity'; icon: ReactNode; title: string; to?: string }) {
  return <article className={`m2-overview-summary-card is-${tone}${to ? ' is-interactive' : ''}`} title={title}>
    <div className="m2-overview-summary-card-head"><span className="m2-overview-summary-card-label"><span>{label}</span></span><span className="m2-overview-summary-card-icon">{icon}</span></div>
    {to ? <Link className="m2-overview-summary-card-link" to={to}><strong className="m2-overview-summary-card-value">{value}</strong></Link> : <strong className="m2-overview-summary-card-value">{value}</strong>}
    <span className="m2-overview-summary-card-detail">{detail}</span>
  </article>
}

function CallsPanel({ analytics, models, available, modelsAvailable, rangeLabel }: { analytics: OverviewAnalytics; models: OverviewModel[]; available: boolean; modelsAvailable: boolean; rangeLabel: string }) {
  const modelAnalytics = analytics.modelOverview
  const timeScale = overviewTimeScale(analytics.statisticsWindow?.from ?? '', analytics.statisticsWindow?.to ?? '')
  const totalCompleted = modelAnalytics.rows.reduce((total, row) => total + row.total, 0n)
  const modelTrendOption = useCallback((palette: ChartPalette) => {
    const colorMap = getModelChartColors(modelAnalytics.trend.series.map(series => series.name), models.map(model => model.public_id))
    const colors = modelAnalytics.trend.series.map(series => colorMap[series.name])
    const topSeriesByHour = Array.from({ length: modelAnalytics.trend.labels.length }, (_, hour) => {
      for (let index = modelAnalytics.trend.series.length - 1; index >= 0; index -= 1) {
        if (modelAnalytics.trend.series[index].data[hour] > 0) return index
      }
      return -1
    })
    return {
      color: colors,
      grid: timeChartGrid(timeScale, modelAnalytics.trend.series.length > 5 ? 56 : 48),
      legend: chartLegend(palette, { selectedMode: true }),
      tooltip: chartTooltip(palette, value => numberFormatter.format(value), 'shadow', undefined, { compact: true, truncateSeriesName: true }),
      xAxis: {
        ...timeAxis(modelAnalytics.trend.labels, timeScale, palette), boundaryGap: true,
      },
      yAxis: {
        type: 'value', min: 0, minInterval: 1, splitNumber: 3,
        axisTick: { show: false }, axisLine: { show: false },
        axisLabel: { color: palette.muted, fontSize: 10, margin: 10, formatter: (value: number) => numberFormatter.format(value) },
        splitLine: { lineStyle: { color: palette.border, opacity: .72, type: 'dashed' } },
      },
      series: modelAnalytics.trend.series.map((series, index) => ({
        id: `model-jobs:${series.id}`, name: series.name, type: 'bar', stack: 'model-jobs', barMaxWidth: 24,
        data: series.data.map((value, hour) => ({
          ...chartPoint(modelAnalytics.trend.bucketIDs[hour], value),
          itemStyle: { color: colors[index], borderRadius: topSeriesByHour[hour] === index ? [4, 4, 0, 0] : 0 },
        })),
        emphasis: { focus: 'none', scale: false },
      })),
    }
  }, [modelAnalytics, models, timeScale])

  const emptyTitle = !modelsAvailable ? '模型目录暂不可用' : models.length === 0 ? '尚未配置模型' : available ? `${rangeLabel}暂无调用` : '模型统计暂不可用'
  const emptyDescription = !modelsAvailable ? '模型目录未读取成功，刷新后重试。' : models.length === 0 ? '配置公开模型后，这里会显示调用趋势。' : available ? '当前时间范围内没有已完成任务。' : '模型统计接口未返回完整数据，请稍后刷新。'

  return <section className="m2-overview-section m2-overview-calls" aria-labelledby="overview-calls-title">
    <div className="m2-overview-section-head">
      <div><h2 id="overview-calls-title"><span className="m2-overview-section-icon is-distribution"><ChartColumn size={18} strokeWidth={1.8} aria-hidden="true" /></span>调用趋势</h2><p className="m2-overview-section-subtitle">{available ? `共 ${formatCount(totalCompleted)} 次已完成请求` : '调用统计暂不可用'}</p></div>
    </div>
    <div className="m2-overview-calls-plot">
      {available && modelAnalytics.trend.series.length
        ? <Suspense fallback={<ChartLoading />}><EChart label={`${rangeLabel}各模型${timeScale === 'hour' ? '每小时' : '每天'}完成任务数`} option={modelTrendOption} height={280} /></Suspense>
        : <OverviewEmpty title={emptyTitle} description={emptyDescription} />}
    </div>
    <div className="m2-overview-chart-foot"><span>成功与最终失败任务，不重复计算渠道重试</span><Link to="/model-monitor" className="m2-overview-link">模型监控<ArrowRight size={13} aria-hidden="true" /></Link></div>
  </section>
}

function AnalyticsPanel({ title, subtitle, icon, iconTone, children, className = '' }: { title: string; subtitle?: ReactNode; icon?: ReactNode; iconTone?: 'distribution' | 'results' | 'model-latency' | 'channel-latency'; children: ReactNode; className?: string }) {
  return <section className={`m2-overview-section m2-overview-analytics-panel ${className}`.trim()} aria-label={title}>
    <div className="m2-overview-section-head"><div><h2>{icon && <span className={`m2-overview-section-icon${iconTone ? ` is-${iconTone}` : ''}`}>{icon}</span>}{title}</h2>{subtitle && <p className="m2-overview-section-subtitle">{subtitle}</p>}</div></div>
    {children}
  </section>
}

function ModelDistributionPanel({ analytics, models, available, rangeLabel }: { analytics: OverviewAnalytics; models: OverviewModel[]; available: boolean; rangeLabel: string }) {
  const modelAnalytics = analytics.modelOverview
  const option = useCallback((palette: ChartPalette) => {
    const colors = getModelChartColors(modelAnalytics.rows.filter(row => row.total > 0n).map(row => row.name), models.map(model => model.public_id))
    const rows = modelAnalytics.rows.filter(row => row.total > 0n).slice(0, 8).reverse()
    return {
      grid: { left: 104, right: 20, top: 8, bottom: 26 },
      tooltip: chartTooltip(palette, value => numberFormatter.format(value), 'shadow', undefined, { compact: true }),
      xAxis: { type: 'value', min: 0, minInterval: 1, splitNumber: 3, axisTick: { show: false }, axisLabel: { color: palette.muted, fontSize: 10 }, axisLine: { show: false }, splitLine: { lineStyle: { color: palette.border, opacity: .72, type: 'dashed' } } },
      yAxis: { type: 'category', data: rows.map(row => row.name), axisTick: { show: false }, axisLine: { show: false }, axisLabel: { color: palette.muted, fontSize: 10, width: 90, overflow: 'truncate' } },
       series: [{ id: 'model-distribution', name: '完成任务', type: 'bar', barMaxWidth: 17, data: rows.map(row => ({ ...chartPoint(row.id, chartCount(row.total)), itemStyle: { color: colors[row.name], borderRadius: [0, 4, 4, 0] } })), emphasis: { focus: 'none', scale: false } }],
    }
  }, [modelAnalytics.rows, models])
  const empty = !available ? '模型统计暂不可用' : `${rangeLabel}暂无已完成任务`
  return <AnalyticsPanel title="模型请求分布" iconTone="distribution" icon={<Layers3 size={16} strokeWidth={1.8} aria-hidden="true" />}>
    {modelAnalytics.rows.some(row => row.total > 0n) ? <Suspense fallback={<ChartLoading />}><EChart label={`${rangeLabel}模型请求分布`} option={option} height={224} /></Suspense> : <OverviewEmpty title={empty} description={models.length ? '完成一次请求后，这里会显示各模型的使用量。' : '配置并发布模型后，这里会显示使用量。'} />}
  </AnalyticsPanel>
}

function CompletionResultsPanel({ analytics, models, available, rangeLabel }: { analytics: OverviewAnalytics; models: OverviewModel[]; available: boolean; rangeLabel: string }) {
  const trend = analytics.completionTrend
  const timeScale = overviewTimeScale(analytics.statisticsWindow?.from ?? '', analytics.statisticsWindow?.to ?? '')
  const option = useCallback((palette: ChartPalette) => ({
    color: [palette.positive, palette.danger],
    grid: timeChartGrid(timeScale, 40),
    legend: chartLegend(palette, { selectedMode: true }),
    tooltip: chartTooltip(palette, value => numberFormatter.format(value), 'line', undefined, { compact: true }),
    xAxis: { ...timeAxis(trend.map(bucket => bucket.from), timeScale, palette), boundaryGap: false },
    yAxis: { type: 'value', min: 0, minInterval: 1, splitNumber: 3, axisTick: { show: false }, axisLine: { show: false }, axisLabel: { color: palette.muted, fontSize: 10 }, splitLine: { lineStyle: { color: palette.border, opacity: .72, type: 'dashed' } } },
    series: [
      { id: 'completion:succeeded', name: '成功', type: 'line', smooth: 0.2, showSymbol: false, connectNulls: false, lineStyle: { width: 2, color: palette.positive }, itemStyle: { color: palette.positive }, areaStyle: { color: palette.positive, opacity: 0.06 }, emphasis: { focus: 'none', scale: false }, data: trend.map(bucket => chartPoint(bucket.id, chartCount(bucket.succeeded))) },
      { id: 'completion:failed', name: '失败', type: 'line', smooth: 0.2, showSymbol: false, connectNulls: false, lineStyle: { width: 2, color: palette.danger }, itemStyle: { color: palette.danger }, areaStyle: { color: palette.danger, opacity: 0.06 }, emphasis: { focus: 'none', scale: false }, data: trend.map(bucket => chartPoint(bucket.id, chartCount(bucket.failed))) },
    ],
  }), [trend, timeScale])
  const hasData = trend.some(bucket => bucket.succeeded > 0n || bucket.failed > 0n)
  return <AnalyticsPanel title="调用结果趋势" iconTone="results" icon={<Check size={16} strokeWidth={1.8} aria-hidden="true" />} subtitle="成功 / 失败任务">
    {available && hasData ? <Suspense fallback={<ChartLoading />}><EChart label={`${rangeLabel}调用结果趋势`} option={option} height={224} /></Suspense> : <OverviewEmpty title={available ? `${rangeLabel}暂无已完成调用` : '调用统计暂不可用'} description={models.length ? '完成请求后，这里会分别显示成功与失败数量。' : '配置模型并完成一次请求后，这里会显示调用结果趋势。'} />}
  </AnalyticsPanel>
}

function ModelLatencyPanel({ analytics, models, available, rangeLabel }: { analytics: OverviewAnalytics; models: OverviewModel[]; available: boolean; rangeLabel: string }) {
  const timeScale = overviewTimeScale(analytics.statisticsWindow?.from ?? '', analytics.statisticsWindow?.to ?? '')
  const latencyTrend = analytics.modelOverview.latencyTrend
  const colors = useMemo(() => getModelChartColors(latencyTrend.series.map(series => series.name), models.map(model => model.public_id)), [latencyTrend.series, models])
  const option = useCallback((palette: ChartPalette) => ({
    grid: timeChartGrid(timeScale, 38),
    legend: chartLegend(palette, { data: latencyTrend.series.map(series => series.name), icon: 'circle', itemWidth: 7, itemHeight: 7, itemGap: 14 }),
    tooltip: chartTooltip(palette, value => formatDuration(value), 'line', item => `${item.seriesName ?? ''} ${item.seriesId?.endsWith(':p50') ? 'P50' : 'P95'}`, { compact: true }),
    xAxis: { ...timeAxis(latencyTrend.labels, timeScale, palette), boundaryGap: false },
    yAxis: { type: 'value', min: 0, splitNumber: 3, axisTick: { show: false }, axisLine: { show: false }, axisLabel: { color: palette.muted, fontSize: 10, formatter: (value: number) => formatDuration(value) }, splitLine: { lineStyle: { color: palette.border, opacity: .72, type: 'dashed' } } },
    series: latencyTrend.series.flatMap(series => {
      const color = colors[series.name]
      return [
        { id: `model-latency:${series.id}:p50`, name: series.name, type: 'line', smooth: false, symbol: 'circle', symbolSize: 7, showSymbol: true, connectNulls: false, data: series.p50.map((value, index) => chartPoint(latencyTrend.bucketIDs[index], value)), lineStyle: { width: 1.5, type: 'dashed', color, opacity: 0.82 }, itemStyle: { color: palette.surface, borderColor: color, borderWidth: 1.5 }, emphasis: { focus: 'none', scale: false, lineStyle: { width: 1.5, type: 'dashed', color, opacity: 0.82 }, itemStyle: { color: palette.surface, borderColor: color, borderWidth: 1.5 } }, z: 3 },
        { id: `model-latency:${series.id}:p95`, name: series.name, type: 'line', smooth: false, symbol: 'circle', symbolSize: 6, showSymbol: true, connectNulls: false, data: series.p95.map((value, index) => chartPoint(latencyTrend.bucketIDs[index], value)), lineStyle: { width: 2, color }, itemStyle: { color, borderColor: palette.surface, borderWidth: 1 }, emphasis: { focus: 'none', scale: false, lineStyle: { width: 2, color }, itemStyle: { color, borderColor: palette.surface, borderWidth: 1 } }, z: 2 },
      ]
    }),
  }), [colors, latencyTrend, timeScale])
  return <AnalyticsPanel title="模型上游耗时" iconTone="model-latency" icon={<Clock3 size={16} strokeWidth={1.8} aria-hidden="true" />} subtitle={<>
    <span>P50 / P95 · 按模型</span>
    <span className="m2-overview-quantile-legend" aria-label="空心点为 P50，实心点为 P95">
      <span><i className="is-p50" aria-hidden="true" />P50</span>
      <span><i className="is-p95" aria-hidden="true" />P95</span>
    </span>
  </>}>
    {available && latencyTrend.series.length ? <Suspense fallback={<ChartLoading />}><EChart label={`${rangeLabel}各模型上游耗时趋势。按模型颜色，空心点为 P50，实心点为 P95；图例可筛选模型。`} option={option} height={224} /></Suspense> : <OverviewEmpty title={available ? '暂无模型耗时样本' : '模型统计暂不可用'} description="有成功请求并记录耗时后，这里会显示模型的 P50 与 P95。" />}
  </AnalyticsPanel>
}

function ChannelLatencyPanel({ analytics, available, rangeLabel }: { analytics: OverviewAnalytics; available: boolean; rangeLabel: string }) {
  const ranking = analytics.channelLatencyRanking
  const option = useCallback((palette: ChartPalette) => ({
    grid: { left: 112, right: 22, top: 38, bottom: 26 },
    legend: chartLegend(palette, { data: ['P50', 'P95'] }),
    tooltip: chartTooltip(palette, value => formatDuration(Math.round(value * 1000)), 'shadow', undefined, { compact: true }),
    xAxis: {
      type: 'value', min: 0, splitNumber: 3,
      axisLabel: { color: palette.muted, fontSize: 10, formatter: (value: number) => `${numberFormatter.format(value)} s` },
      axisLine: { show: false }, axisTick: { show: false },
      splitLine: { lineStyle: { color: palette.border, opacity: .72, type: 'dashed' } },
    },
    yAxis: {
      type: 'category', inverse: true, data: ranking.map(item => item.channel.name),
      axisLabel: { color: palette.muted, fontSize: 10, width: 96, overflow: 'truncate' },
      axisLine: { show: false }, axisTick: { show: false },
    },
    series: [
      { id: 'channel-latency:p50', name: 'P50', type: 'bar', barMaxWidth: 9, itemStyle: { color: palette.muted, borderRadius: [0, 3, 3, 0], opacity: .48 }, emphasis: { focus: 'none', scale: false }, data: ranking.map(item => chartPoint(item.channel.id, item.p50 / 1000)) },
      { id: 'channel-latency:p95', name: 'P95', type: 'bar', barMaxWidth: 9, itemStyle: { color: palette.positive, borderRadius: [0, 3, 3, 0] }, emphasis: { focus: 'none', scale: false }, data: ranking.map(item => chartPoint(item.channel.id, item.p95 / 1000)) },
    ],
  }), [ranking])
  return <AnalyticsPanel title="渠道上游耗时" iconTone="channel-latency" icon={<Activity size={16} strokeWidth={1.8} aria-hidden="true" />} subtitle="P50 / P95 · 按渠道">
    {available && ranking.length
      ? <Suspense fallback={<ChartLoading />}><EChart label={`${rangeLabel}各渠道成功请求 P50 与 P95 响应耗时，按 P95 从高到低排列`} option={option} height={224} /></Suspense>
      : <OverviewEmpty title={available ? '暂无渠道耗时样本' : '渠道统计暂不可用'} description={available ? '有成功上游调用并记录耗时后，这里会显示渠道 P50 与 P95。' : '请刷新概览重试。'} />}
    <p className="m2-overview-chart-foot">上游派发到完成 · 不含排队和结果存储</p>
  </AnalyticsPanel>
}

function ChannelPerformancePanel({ data, runtime, analytics, rangeLabel }: { data: OverviewData; runtime: ChannelRuntimeMap; analytics: OverviewAnalytics; rangeLabel: string }) {
  const rows = analytics.channelPerformanceRows
  return <section className="m2-overview-section m2-overview-channel-panel" aria-labelledby="overview-channel-title">
    <div className="m2-overview-section-head"><div><h2 id="overview-channel-title"><span className="m2-overview-section-icon is-channel-latency"><Server size={18} strokeWidth={1.8} aria-hidden="true" /></span>渠道表现</h2><p className="m2-overview-section-subtitle">{rangeLabel} · 优先关注成功率低或暂无样本的渠道</p></div><Link className="m2-overview-link" to="/channels">全部渠道 <ArrowRight size={13} aria-hidden="true" /></Link></div>
    {rows.length ? <div className="m2-overview-channel-list">{rows.slice(0, 6).map(row => <div className="m2-overview-channel-row" key={row.channel.id}>
      <Link className="m2-overview-performance-link" to={`/channels?channel=${encodeURIComponent(row.channel.id)}`}>
        <span className={`m2-overview-channel-dot is-${row.health}`} aria-hidden="true" />
        <span className="m2-overview-channel-main"><strong>{row.channel.name}</strong><small>{protocolLabels[row.channel.protocol]} · {runtime[row.channel.id] ? `${runtime[row.channel.id].in_flight} / ${runtime[row.channel.id].limit || '不限'} 并发` : '并发暂不可用'}</small></span>
      </Link>
      <span className="m2-overview-channel-rate">
        <HoverDetails label={`${row.channel.name}成功率详情`} trigger={<span className={`m2-overview-state-chip is-${row.health}`}>{row.successRate === null ? '—' : `${row.successRate.toFixed(1)}%`}</span>}>
          <HoverSummary title={row.channel.name} rows={[
            ['统计范围', rangeLabel],
            ['成功', data.channelStatisticsAvailable ? formatCount(row.stat?.succeeded ?? 0) : '—'],
            ['失败', data.channelStatisticsAvailable ? formatCount(row.stat?.failed ?? 0) : '—'],
          ]} note={!data.channelStatisticsAvailable ? '渠道统计暂不可用' : row.successRate === null ? '暂无已完成调用' : row.health === 'success' ? '成功率良好 · ≥ 99%' : row.health === 'mixed' ? '成功率待关注 · 90%–99%' : '成功率偏低 · < 90%'} />
        </HoverDetails>
        <small>{row.stat?.latency_samples ? `P95 ${formatDuration(row.stat.latency_p95_ms)}` : '暂无耗时样本'}</small>
      </span>
    </div>)}</div> : <OverviewEmpty title="暂无上游渠道" description="添加渠道后，这里会显示实际调用健康。" action={<Link to="/channels">添加渠道 <ArrowRight size={13} /></Link>} />}
    {!data.channelStatisticsAvailable && rows.length > 0 && <p className="m2-overview-panel-note">渠道统计暂不可用；当前列表仅显示配置和实时并发。</p>}
  </section>
}

function ModelPerformancePanel({ analytics, available, modelsAvailable, rangeLabel }: { analytics: OverviewAnalytics; available: boolean; modelsAvailable: boolean; rangeLabel: string }) {
  const healthLabels = { critical: '成功率偏低 · < 80%', attention: '成功率待关注 · 80%–95%', idle: '暂无已完成调用', healthy: '成功率良好 · ≥ 95%', unavailable: '统计暂不可用' } as const
  const rows = analytics.modelPerformanceRows

  return <section className="m2-overview-section m2-overview-model-panel" aria-labelledby="overview-model-title">
    <div className="m2-overview-section-head"><div><h2 id="overview-model-title"><span className="m2-overview-section-icon is-model-latency"><Layers3 size={18} strokeWidth={1.8} aria-hidden="true" /></span>模型表现</h2><p className="m2-overview-section-subtitle">{rangeLabel} · 成功率较低的模型优先显示</p></div><Link className="m2-overview-link" to="/model-monitor">模型监控 <ArrowRight size={13} aria-hidden="true" /></Link></div>
    {rows.length ? <div className="m2-overview-model-list">{rows.slice(0, 6).map(({ model, stat, health, successRate }) => {
      const lifecycle = model.status === 'DISABLED' ? '已停用' : model.active_revision_id ? '已发布' : '未发布'
      const activity = stat ? `完成 ${formatModelCount(stat.succeeded + stat.failed)} · 执行中 ${formatModelCount(stat.in_flight)}` : available ? '暂无任务统计' : '统计暂不可用'
      const latency = stat?.latency_samples ? `P95 ${formatDuration(stat.latency_p95_ms)}` : '暂无耗时样本'
      return <div className="m2-overview-model-row" key={model.id}>
        <Link className="m2-overview-performance-link" to="/model-monitor">
          <span className={`m2-overview-channel-dot is-${health}`} aria-hidden="true" />
          <span className="m2-overview-model-main"><strong>{model.public_id}</strong><small>{lifecycle} · {activity}</small></span>
        </Link>
        <span className="m2-overview-model-rate">
          <HoverDetails label={`${model.public_id}成功率详情`} trigger={<span className={`m2-overview-state-chip is-${health}`}>{successRate === null ? '—' : `${(successRate / 100).toFixed(1)}%`}</span>}>
            <HoverSummary title={model.public_id} rows={[
              ['统计范围', rangeLabel], ['发布状态', lifecycle],
              ['成功', available ? formatModelCount(stat?.succeeded ?? 0n) : '—'],
              ['失败', available ? formatModelCount(stat?.failed ?? 0n) : '—'],
            ]} note={healthLabels[health]} />
          </HoverDetails>
          <small>{latency}</small>
        </span>
      </div>
    })}</div> : <OverviewEmpty title={modelsAvailable ? '暂无公开模型' : '模型目录暂不可用'} description={modelsAvailable ? '配置并发布模型后，这里会显示实际调用表现。' : '模型目录未读取成功，刷新后重试。'} action={<Link to="/models">模型管理 <ArrowRight size={13} /></Link>} />}
  </section>
}

function ChartLoading() {
  return <div className="m2-overview-chart-loading" role="status"><LoaderCircle size={15} aria-hidden="true" /><span>载入图表</span></div>
}

function formatCount(value: bigint | number) {
  return typeof value === 'bigint' ? value.toLocaleString('zh-CN') : numberFormatter.format(value)
}

function buildCapacity(runtime: ChannelRuntimeMap, available: boolean): CapacitySummary {
  if (!available) return { inFlight: null, boundedInFlight: 0, limit: null, availableSlots: 0, unlimitedInFlight: 0, percent: null }
  const values = Object.values(runtime)
  const bounded = values.filter(item => item.limit > 0)
  const unlimited = values.filter(item => item.limit === 0)
  const limit = bounded.reduce((total, item) => total + item.limit, 0)
  const boundedInFlight = bounded.reduce((total, item) => total + item.in_flight, 0)
  return {
    inFlight: values.reduce((total, item) => total + item.in_flight, 0),
    boundedInFlight,
    limit: limit || null,
    availableSlots: bounded.reduce((total, item) => total + item.available, 0),
    unlimitedInFlight: unlimited.reduce((total, item) => total + item.in_flight, 0),
    percent: limit ? Math.min(100, boundedInFlight / limit * 100) : null,
  }
}

function ConcurrencyPanel({ capacity, runtimeAvailable, channelCount, activeJobs }: { capacity: CapacitySummary; runtimeAvailable: boolean; channelCount: number; activeJobs: bigint }) {
  const percent = capacity.percent === null ? null : Math.round(capacity.percent)
  const channelInFlight = BigInt(capacity.inFlight ?? 0)
  const stagedOrQueued = activeJobs > channelInFlight ? activeJobs - channelInFlight : 0n
  return <section className="m2-overview-section m2-overview-capacity" aria-labelledby="overview-capacity-title">
    <div className="m2-overview-section-head">
      <div><h2 id="overview-capacity-title"><span className="m2-overview-section-icon is-channel-latency"><Activity size={18} strokeWidth={1.8} aria-hidden="true" /></span>实时并发</h2></div>
      <Link className="m2-overview-link" to="/usage?status=active">进行中日志 <ArrowRight size={13} aria-hidden="true" /></Link>
    </div>
    <div className="m2-overview-capacity-current">
      {percent !== null ? <>
        <div className="m2-overview-capacity-value"><strong>{numberFormatter.format(capacity.boundedInFlight)}</strong><span>/ {numberFormatter.format(capacity.limit!)} 并发</span></div>
        <HoverDetails label="查看有限额渠道容量" trigger={<span className="m2-overview-capacity-percent">{percent}%</span>}>
          <HoverSummary title="并发与在途任务说明" rows={[
            ['有限额渠道并发', numberFormatter.format(capacity.boundedInFlight)],
            ['容量合计', numberFormatter.format(capacity.limit!)],
            ['可用容量', numberFormatter.format(capacity.availableSlots)],
            ['网关在途任务', formatCount(activeJobs)],
            ...(stagedOrQueued > 0n ? [['准备 / 排队 / 收尾', formatCount(stagedOrQueued)] as [string, string]] : []),
          ]} note="渠道并发仅统计已派发到上游的远程调用；准备参考图、排队或保存结果的任务计入网关在途任务。" />
        </HoverDetails>
      </> : <>
        <div className="m2-overview-capacity-value"><strong>{capacity.inFlight === null ? '—' : numberFormatter.format(capacity.inFlight)}</strong><span>个请求正在执行</span></div>
        <span className={`m2-overview-live${runtimeAvailable ? ' is-live' : ''}`}><i aria-hidden="true" />{runtimeAvailable ? '实时' : '不可用'}</span>
      </>}
    </div>
    {percent !== null ? <>
      <div className="m2-overview-capacity-meter">
        <div className="m2-overview-capacity-meter-head"><span>有限额渠道占用比例</span><strong>可用 {numberFormatter.format(capacity.availableSlots)}</strong></div>
        <div className="m2-overview-capacity-track" role="progressbar" aria-label="有限额渠道并发占用" aria-valuemin={0} aria-valuemax={100} aria-valuenow={percent} aria-valuetext={`有限额渠道 ${numberFormatter.format(capacity.boundedInFlight)} / ${numberFormatter.format(capacity.limit!)}，占用 ${percent}%`}><span style={{ width: `${capacity.percent}%` }} /></div>
        <div className="m2-overview-capacity-slots" role="img" aria-label={`占用比例示意：${percent}%，格子仅表示比例，不代表固定并发数`}>
          {Array.from({ length: 64 }, (_, index) => <span key={index} className={index < Math.round(capacity.percent! / 100 * 64) ? 'is-filled' : ''} aria-hidden="true" />)}
        </div>
      </div>
      <div className="m2-overview-capacity-facts is-three-cols">
        <div><span>全渠道并发</span><strong>{numberFormatter.format(capacity.inFlight!)}</strong></div>
        <div><span>不限额并发</span><strong>{numberFormatter.format(capacity.unlimitedInFlight)}</strong></div>
        <div title="包含准备输入、排队等待、上游处理及结果保存中的全部未结束任务"><span>网关在途</span><Link className="m2-overview-fact-link" to="/usage?status=active"><strong>{formatCount(activeJobs)}</strong></Link></div>
      </div>
    </> : <div className="m2-overview-capacity-empty" role="status">
      <Activity size={18} strokeWidth={1.7} aria-hidden="true" />
      <strong>{runtimeAvailable ? channelCount ? '暂无可计算的容量上限' : '暂无上游渠道' : '并发快照暂不可用'}</strong>
      <p>{runtimeAvailable ? channelCount ? `渠道未设置有限并发上限；全渠道当前并发 ${numberFormatter.format(capacity.inFlight ?? 0)} 个请求，网关在途任务 ${formatCount(activeJobs)} 个。` : '添加上游渠道后，这里会显示实时并发状态。' : '刷新后重试；实时数据不可用时不会显示为 0。'}</p>
    </div>}
  </section>
}

function OverviewEmpty({ title, description, action }: { title: string; description: string; action?: ReactNode }) {
  return <div className="m2-overview-empty"><strong>{title}</strong><p>{description}</p>{action}</div>
}
