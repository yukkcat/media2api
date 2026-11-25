export type StatisticsWindow = {
  from: string
  to: string
}

export type StatisticsBucketLayout = {
  fromMs: number
  toMs: number
  originMs: number
  widthMs: number
  count: number
}

export const HOUR_MS = 60 * 60 * 1000
export const DAY_MS = 24 * HOUR_MS
export const MAX_STATISTICS_RANGE_MS = 31 * DAY_MS
const statisticsDateTimeFormatter = new Intl.DateTimeFormat('zh-CN', { timeZone: 'Asia/Shanghai', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', hourCycle: 'h23' })

export function formatStatisticsTimestamp(value: string | number): string {
  const date = new Date(value)
  return Number.isFinite(date.valueOf()) ? statisticsDateTimeFormatter.format(date) : ''
}

export function statisticsBucketLayout(fromMs: number, toMs: number): StatisticsBucketLayout | null {
  const duration = toMs - fromMs
  if (!Number.isFinite(fromMs) || !Number.isFinite(toMs) || duration <= 0 || duration > MAX_STATISTICS_RANGE_MS) return null
  const widthMs = duration > 48 * HOUR_MS ? DAY_MS : HOUR_MS
  const offsetMs = widthMs === DAY_MS ? 8 * HOUR_MS : 0
  const originMs = Math.floor((fromMs + offsetMs) / widthMs) * widthMs - offsetMs
  return { fromMs, toMs, originMs, widthMs, count: Math.ceil((toMs - originMs) / widthMs) }
}

// Calendar boundaries remain stable while the rolling query bounds advance.
// Only the first and last buckets are clipped; totals still cover [from, to).
export function statisticsBucketBounds(layout: StatisticsBucketLayout, index: number): { fromMs: number; toMs: number } {
  const start = layout.originMs + index * layout.widthMs
  return { fromMs: Math.max(layout.fromMs, start), toMs: Math.min(layout.toMs, start + layout.widthMs) }
}

export function rollingStatisticsWindow(durationMs: number, now = new Date()): StatisticsWindow {
  const to = new Date(now.getTime())
  return { from: new Date(to.getTime() - durationMs).toISOString(), to: to.toISOString() }
}

export function validStatisticsWindow(window: StatisticsWindow): boolean {
  return statisticsBucketLayout(Date.parse(window.from), Date.parse(window.to)) !== null
}

export function sameStatisticsWindow(left: StatisticsWindow, right: StatisticsWindow): boolean {
  return Date.parse(left.from) === Date.parse(right.from) && Date.parse(left.to) === Date.parse(right.to)
}

export function statisticsRangeLabel(window: StatisticsWindow | null | undefined): string {
  if (!window) return '选定时间范围'
  const duration = Date.parse(window.to) - Date.parse(window.from)
  if (duration === DAY_MS) return '近 24 小时'
  if (duration === 7 * DAY_MS) return '近 7 天'
  if (duration === 30 * DAY_MS) return '近 30 天'
  return `${formatStatisticsTimestamp(window.from)} – ${formatStatisticsTimestamp(window.to)}`
}

export function dateTimeInputValue(value: string): string {
  const date = new Date(value)
  const pad = (part: number) => String(part).padStart(2, '0')
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())}T${pad(date.getHours())}:${pad(date.getMinutes())}`
}
