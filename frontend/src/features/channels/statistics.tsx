import { useQuery } from '@tanstack/react-query'
import { Link } from 'react-router-dom'
import { lazy, Suspense, useCallback, useState } from 'react'
import { useOperatorSession } from '@/app/session'
import { ErrorState, managementSheetWidth, Sheet } from '@/shared/ui'
import type { ChartPalette } from '@/shared/components/echart'
import { bucketState, readChannelStatistics, type Bucket, type Count } from '@/shared/domain/channel-statistics'
import { getSuccessTone } from '@/shared/domain/success-rate'
import type { Channel, ChannelRuntime } from '@/shared/domain/channels'
import { keepPreviousDataWithinScope, useVisibleRefetchInterval } from '@/shared/query-policy'
import { chartLegend, chartTooltip } from '@/shared/components/chart-theme'
import { DAY_MS, rollingStatisticsWindow } from '@/shared/statistics-window'
import { QueryRangeControl, rangeQueryKey, resolveStatisticsWindow, type AppliedRange } from '@/features/overview/query-range-control'

const EChart = lazy(() => import('@/shared/components/echart'))

export function useChannelStatistics(channels: Channel[]) {
  const { api, tenant, sessionId } = useOperatorSession()
  const ids = channels.map(channel => channel.id).sort()
  const idsKey = ids.join(',')
  const [range, setRange] = useState<AppliedRange>({ preset: '24h' })
  const refetchInterval = useVisibleRefetchInterval(range.preset === '24h' ? 30_000 : false)
  const query = useQuery<Record<string, Count>>({
    queryKey: ['channel-statistics', sessionId, tenant!.id, idsKey, ...rangeQueryKey(range)], enabled: ids.length > 0,
    queryFn: async ({ signal }) => {
      const window = range.preset === '24h' ? rollingStatisticsWindow(DAY_MS) : resolveStatisticsWindow(range)
      const result: Record<string, Count> = {}
      for (let start = 0; start < ids.length; start += 100) {
        const batch = ids.slice(start, start + 100)
        const params = new URLSearchParams({ channel_ids: batch.join(','), from: window.from, to: window.to })
        const value = await api!.get<unknown>(`/operator/v1/tenants/${tenant!.id}/channels/statistics?${params}`, signal)
        Object.assign(result, readChannelStatistics(value, batch, window))
      }
      return result
    },
    staleTime: 30_000,
    placeholderData: keepPreviousDataWithinScope<Record<string, Count>>(['channel-statistics', sessionId, tenant!.id, idsKey, ...rangeQueryKey(range)]),
    refetchInterval, refetchOnWindowFocus: false, retry: false,
  })
  return { ...query, range, setRange }
}

export function ChannelStatisticsCell({
  channel,
  query,
  runtime,
  open,
  onOpenChange,
}: {
  channel: Channel
  query: ReturnType<typeof useChannelStatistics>
  runtime?: ChannelRuntime
  open?: boolean
  onOpenChange?: (open: boolean) => void
}) {
  return <div className="m2-channel-statistics">
    <ChannelTimeline channel={channel} count={query.data?.[channel.id]} runtime={runtime} range={query.range} setRange={query.setRange} open={open} onOpenChange={onOpenChange} failed={query.isError} onRetry={() => void query.refetch()} />
  </div>
}

function formatLatency(value: number): string {
  if (value < 1000) return `${value} ms`
  return `${(value / 1000).toFixed(value >= 10_000 ? 0 : 1)} s`
}

export function ChannelLatencyCell({ count }: { count?: Count }) {
  if (!count || count.latency_samples === 0) return <span className="m2-channel-latency-empty" title="当前统计范围没有可用的成功耗时样本">—</span>
  return <div className="m2-channel-latency" title={`基于 ${count.latency_samples.toLocaleString('zh-CN')} 次成功调用，统计上游派发到完成`}>
    <span>P50 <strong>{formatLatency(count.latency_p50_ms)}</strong></span>
    <span>P95 <strong>{formatLatency(count.latency_p95_ms)}</strong></span>
  </div>
}

export function ChannelSuccessCell({ count, loading, failed }: { count?: Count; loading: boolean; failed: boolean }) {
  if (!count) {
    const label = loading ? '成功率统计读取中' : failed ? '成功率统计暂不可用' : '暂无成功率统计'
    return <span className={`m2-channel-success-empty${loading ? ' is-loading' : ''}`} title={label} aria-label={label}>{loading ? '读取中' : '—'}</span>
  }
  const total = count.succeeded + count.failed
  const rate = total ? (count.succeeded / total) * 100 : undefined
  const tone = getSuccessTone(rate)
  const roundedRate = rate === undefined ? '—' : `${rate.toFixed(1)}%`
  return <div className={`m2-channel-success is-${tone}`} aria-label={`当前统计范围成功率 ${rate === undefined ? '暂无' : roundedRate}，成功 ${count.succeeded} 次，失败 ${count.failed} 次`} title={`成功 ${count.succeeded.toLocaleString('zh-CN')} 次，失败 ${count.failed.toLocaleString('zh-CN')} 次（遵循渠道错误处理的状态码统计口径）`}>
    <span className={`m2-channel-success-pill is-${tone}`}>
      <span className={`m2-channel-success-dot is-${tone}`} aria-hidden="true" />
      <strong>{roundedRate}</strong>
    </span>
    {total === 0
      ? <span className="m2-channel-success-counts is-empty">暂无已完成调用</span>
      : <span className="m2-channel-success-counts"><span className={count.succeeded > 0 ? 'is-success' : ''}>{count.succeeded.toLocaleString('zh-CN')} 成功</span><span className="m2-channel-success-separator"> · </span><span className={count.failed > 0 ? 'is-failure' : ''}>{count.failed.toLocaleString('zh-CN')} 失败</span></span>}
  </div>
}

const clock = new Intl.DateTimeFormat('zh-CN', { timeZone: 'Asia/Shanghai', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', hourCycle: 'h23' })
const dateOnly = new Intl.DateTimeFormat('zh-CN', { timeZone: 'Asia/Shanghai', year: 'numeric', month: '2-digit', day: '2-digit' })
function period(bucket: Bucket) { return `${clock.format(new Date(bucket.from))} – ${clock.format(new Date(bucket.to))}` }
function bucketDescription(bucket: Bucket) {
  const total = bucket.succeeded + bucket.failed
  return `${period(bucket)} · ${total ? `成功 ${bucket.succeeded} 次，失败 ${bucket.failed} 次，成功率 ${(bucket.succeeded / total * 100).toFixed(1)}%` : '无已完成调用'}`
}
function ChannelOutcomes({ channel, bucket, runtime, label }: { channel: Channel; bucket?: Bucket; runtime?: ChannelRuntime; label: string }) {
  if (!bucket) return <p className="m2-channel-statistics-unavailable">统计正在读取，稍后再试。</p>
  const selectedBucket = bucket
  const total = selectedBucket.succeeded + selectedBucket.failed
  const rate = total ? (selectedBucket.succeeded / total) * 100 : undefined
  const tone = getSuccessTone(rate)
  function href(outcome: 'success' | 'failure') { return `/usage?${new URLSearchParams({ channel_id: channel.id, channel_outcome: outcome, from: selectedBucket.from, to: selectedBucket.to })}` }
  return <>
    <div className="m2-channel-stat-metrics" aria-label="调用结果摘要">
      <div title="实时并发，始终显示当前运行状态"><span>当前并发</span><strong>{runtime?.in_flight.toLocaleString('zh-CN') ?? '—'}<small className="m2-channel-stat-limit"> / {runtime ? runtime.limit || '不限' : '—'}</small></strong></div>
      <div className={`m2-channel-stat-rate is-${tone}`}><span>成功率</span><strong>{rate !== undefined ? `${rate.toFixed(1)}%` : '—'}</strong></div>
      <Link className="is-success" to={href('success')} aria-label={`${channel.name} ${label}成功 ${selectedBucket.succeeded} 次，查看使用日志`}><span>成功</span><strong>{selectedBucket.succeeded.toLocaleString('zh-CN')}</strong></Link>
      <Link className="is-failure" to={href('failure')} aria-label={`${channel.name} ${label}失败 ${selectedBucket.failed} 次，查看使用日志`}><span>失败</span><strong>{selectedBucket.failed.toLocaleString('zh-CN')}</strong></Link>
    </div>
  </>
}

function ChannelLatencySummary({ count }: { count?: Count }) {
  if (!count || count.latency_samples === 0) return <>
    <div><span>上游 P50</span><strong>—</strong></div>
    <div><span>上游 P95</span><strong>—</strong></div>
  </>
  return <>
    <div><span>上游 P50</span><strong>{formatLatency(count.latency_p50_ms)}</strong></div>
    <div><span>上游 P95</span><strong>{formatLatency(count.latency_p95_ms)}</strong></div>
  </>
}

function ChannelTimeline({ channel, count, runtime, range, setRange, open: controlledOpen, onOpenChange, failed, onRetry }: { channel: Channel; count?: Count; runtime?: ChannelRuntime; range: AppliedRange; setRange: (range: AppliedRange) => void; open?: boolean; onOpenChange?: (open: boolean) => void; failed: boolean; onRetry: () => void }) {
  const [localOpen, setLocalOpen] = useState(false)
  const open = controlledOpen ?? localOpen
  const setOpen = onOpenChange ?? setLocalOpen
  const daily = count ? Date.parse(count.to) - Date.parse(count.from) > 48 * 60 * 60 * 1000 : range.preset === '30d' || (range.preset === 'custom' && Date.parse(range.to) - Date.parse(range.from) > 48 * 60 * 60 * 1000)
  const option = useCallback((palette: ChartPalette) => {
    const buckets = count?.buckets ?? []
    return {
      color: [palette.positive, palette.danger, palette.accent],
      textStyle: { fontFamily: 'inherit', color: palette.muted },
      grid: { left: 44, right: 36, top: 40, bottom: 32, containLabel: false },
      legend: chartLegend(palette, { type: 'plain', top: 0, right: 8, itemWidth: 8, itemHeight: 6, itemGap: 12, textStyle: { color: palette.text, fontSize: 11 }, selectedMode: false }),
      tooltip: chartTooltip(palette, (value, name) => name === '成功率' ? `${value}%` : value.toLocaleString('zh-CN'), 'shadow', undefined, {
        compact: true,
        formatAxisValue: value => {
          const date = new Date(String(value))
          return Number.isNaN(date.valueOf()) ? String(value ?? '') : daily ? dateOnly.format(date) : clock.format(date)
        },
      }),
      xAxis: { type: 'category', data: buckets.map(item => item.from), axisTick: { show: false }, axisLine: { show: false }, axisLabel: { color: palette.muted, fontSize: 10, lineHeight: 14, margin: 10, interval: 'auto', hideOverlap: true, showMinLabel: true, showMaxLabel: true, formatter: (value: string) => daily ? dateOnly.format(new Date(value)).slice(5) : clock.format(new Date(value)).split(' ').at(-1) ?? value } },
      yAxis: [
        { type: 'value', minInterval: 1, axisLabel: { color: palette.muted, fontSize: 10 }, splitLine: { lineStyle: { color: palette.border, type: 'dashed' } } },
        { type: 'value', min: 0, max: 100, interval: 25, axisLabel: { color: palette.muted, fontSize: 10, formatter: (value: number) => `${value}%` }, splitLine: { show: false } },
      ],
      series: [
        { id: 'channel:succeeded', name: '成功', type: 'bar', stack: 'calls', barMaxWidth: 18, data: buckets.map(item => ({ id: item.from, value: item.succeeded })) },
        { id: 'channel:failed', name: '失败', type: 'bar', stack: 'calls', barMaxWidth: 18, data: buckets.map(item => ({ id: item.from, value: item.failed })) },
        { id: 'channel:success-rate', name: '成功率', type: 'line', yAxisIndex: 1, smooth: true, symbol: 'circle', symbolSize: 5, connectNulls: false, lineStyle: { width: 2 }, data: buckets.map(item => { const total = item.succeeded + item.failed; return { id: item.from, value: total ? Number((item.succeeded / total * 100).toFixed(1)) : null } }) },
      ],
    }
  }, [count, daily])
  return <>
    {failed ? <button className="m2-channel-stats-retry" onClick={onRetry} title="统计读取失败，点击重试">统计重试</button> : <button type="button" className={`m2-channel-timeline${!count ? ' is-loading' : ''}`} aria-label={`${channel.name} ${rangeLabel(range)}调用状态`} title={`点击查看${rangeLabel(range)}调用详情`} onClick={() => setOpen(true)}>
      {count ? (() => {
        return count.buckets.map((item, index) => {
          return <span key={index} className="m2-channel-timeline-track" data-state={bucketState(item)} title={bucketDescription(item)}>
            <span className="m2-channel-timeline-bar" />
          </span>
        })
      })() : Array.from({ length: 24 }, (_, index) => <span key={index} className="m2-channel-timeline-track" data-state="empty"><span className="m2-channel-timeline-bar" /></span>)}
    </button>}
    <Sheet open={open} title={`${channel.name} · 调用状态`} closeLabel="关闭调用状态" onClose={() => setOpen(false)} width={managementSheetWidth} className="m2-channel-statistics-modal">
      <div className="m2-channel-statistics-toolbar">
        <QueryRangeControl value={range} onChange={setRange} description="选择渠道调用状态的统计时间。48 小时以内按小时显示，更长范围按北京时间自然日显示，最多查询 31 天。" layer="above-sheet" />
      </div>
      {failed ? <ErrorState message="调用统计读取失败。" onRetry={onRetry} /> : <>
      <section className="m2-channel-time-summary" aria-label="所选时段统计" aria-live="polite" aria-atomic="true">
        <ChannelOutcomes channel={channel} bucket={count} runtime={runtime} label={rangeLabel(range)} />
      </section>
      <div className="m2-channel-latency-summary">
        <ChannelLatencySummary count={count} />
        {count && count.latency_samples > 0 && <p>仅统计成功调用，从上游派发到完成；共 {count.latency_samples.toLocaleString('zh-CN')} 个样本。</p>}
      </div>
      <div className="m2-channel-statistics-chart">
        <h3>调用趋势</h3>
        {open && <Suspense fallback={<div className="m2-chart-placeholder" role="status">正在加载图表…</div>}><EChart label={`${channel.name} 成功与失败调用趋势`} option={option} /></Suspense>}
        {count && !count.succeeded && !count.failed && <p className="m2-channel-chart-empty">无已完成调用</p>}
      </div>
      </>}
    </Sheet>
  </>
}

export function rangeLabel(range: AppliedRange): string {
  if (range.preset === '24h') return '近 24 小时'
  if (range.preset === '7d') return '近 7 天'
  if (range.preset === '30d') return '近 30 天'
  if (range.preset === 'today') return '今天'
  if (range.preset === 'yesterday') return '昨天'
  if (range.preset !== 'custom') return '选定时间范围'
  const format = new Intl.DateTimeFormat('zh-CN', { timeZone: 'Asia/Shanghai', year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', hourCycle: 'h23' })
  return `${format.format(new Date(range.from))} – ${format.format(new Date(range.to))}`
}
