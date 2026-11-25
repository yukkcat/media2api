import { DAY_MS, rollingStatisticsWindow, statisticsRangeLabel, validStatisticsWindow, type StatisticsWindow } from '@/shared/statistics-window'

export type RollingPreset = '24h' | '7d' | '30d'
export type CalendarPreset = 'today' | 'yesterday'
export type RangePreset = RollingPreset | CalendarPreset | 'custom'

export type AppliedRange = { preset: RollingPreset | CalendarPreset } | { preset: 'custom'; from: string; to: string }

const BEIJING_TIME_ZONE = 'Asia/Shanghai'
const dateTimeParts = new Intl.DateTimeFormat('en-CA', {
  timeZone: BEIJING_TIME_ZONE,
  year: 'numeric', month: '2-digit', day: '2-digit',
  hour: '2-digit', minute: '2-digit', hourCycle: 'h23',
})
const dateParts = new Intl.DateTimeFormat('en-CA', {
  timeZone: BEIJING_TIME_ZONE,
  year: 'numeric', month: '2-digit', day: '2-digit',
})

export function beijingDateTimeParts(value: string | Date): { date: string; time: string } {
  const date = value instanceof Date ? value : new Date(value)
  if (!Number.isFinite(date.valueOf())) throw new RangeError('Invalid date')
  const parts = Object.fromEntries(dateTimeParts.formatToParts(date).map(part => [part.type, part.value]))
  return { date: `${parts.year}-${parts.month}-${parts.day}`, time: `${parts.hour}:${parts.minute}` }
}

export function beijingDateKey(value: Date): string {
  const parts = Object.fromEntries(dateParts.formatToParts(value).map(part => [part.type, part.value]))
  return `${parts.year}-${parts.month}-${parts.day}`
}

export function isDateKey(value: string): boolean {
  const match = /^(\d{4})-(\d{2})-(\d{2})$/.exec(value)
  if (!match) return false
  const year = Number(match[1])
  const month = Number(match[2])
  const day = Number(match[3])
  const date = new Date(Date.UTC(year, month - 1, day))
  return date.getUTCFullYear() === year && date.getUTCMonth() === month - 1 && date.getUTCDate() === day
}

export function addCalendarDays(dateKey: string, days: number): string {
  if (!isDateKey(dateKey) || !Number.isInteger(days)) throw new RangeError('Invalid calendar date')
  const [year, month, day] = dateKey.split('-').map(Number)
  const date = new Date(Date.UTC(year, month - 1, day + days))
  return `${date.getUTCFullYear()}-${String(date.getUTCMonth() + 1).padStart(2, '0')}-${String(date.getUTCDate()).padStart(2, '0')}`
}

export function isTimeValue(value: string): boolean {
  return /^(?:[01]\d|2[0-3]):[0-5]\d$/.test(value)
}

/** Convert a wall-clock input in UTC+8 to an absolute instant without consulting the host timezone. */
export function beijingWallTimeToIso(dateKey: string, time: string): string | null {
  if (!isDateKey(dateKey) || !isTimeValue(time)) return null
  const [year, month, day] = dateKey.split('-').map(Number)
  const [hour, minute] = time.split(':').map(Number)
  return new Date(Date.UTC(year, month - 1, day, hour - 8, minute)).toISOString()
}

export function customRangeWindow(fromDate: string, fromTime: string, toDate: string, toTime: string): StatisticsWindow | null {
  const from = beijingWallTimeToIso(fromDate, fromTime)
  const to = beijingWallTimeToIso(toDate, toTime)
  if (!from || !to) return null
  const window = { from, to }
  return validStatisticsWindow(window) ? window : null
}

function beijingMidnight(dateKey: string): string {
  const value = beijingWallTimeToIso(dateKey, '00:00')
  if (!value) throw new RangeError('Invalid calendar date')
  return value
}

export function resolveStatisticsWindow(range: AppliedRange, now = new Date()): StatisticsWindow {
  if (range.preset === 'custom') return { from: range.from, to: range.to }
  if (range.preset === '24h') return rollingStatisticsWindow(DAY_MS, now)
  if (range.preset === '7d') return rollingStatisticsWindow(7 * DAY_MS, now)
  if (range.preset === '30d') return rollingStatisticsWindow(30 * DAY_MS, now)

  const today = beijingDateKey(now)
  const start = range.preset === 'today' ? today : addCalendarDays(today, -1)
  return { from: beijingMidnight(start), to: beijingMidnight(addCalendarDays(start, 1)) }
}

export function rangeQueryKey(range: AppliedRange): readonly string[] {
  return range.preset === 'custom' ? [range.preset, range.from, range.to] : [range.preset]
}

export function appliedRangeLabel(range: AppliedRange, now = new Date()): string {
  if (range.preset === 'today') return '今天'
  if (range.preset === 'yesterday') return '昨天'
  if (range.preset === 'custom') {
    const from = beijingDateTimeParts(range.from)
    const to = beijingDateTimeParts(range.to)
    return `${from.date} ${from.time} – ${to.date} ${to.time}`
  }
  return statisticsRangeLabel(resolveStatisticsWindow(range, now))
}

export function defaultCustomDates(now = new Date()): { fromDate: string; fromTime: string; toDate: string; toTime: string } {
  const window = rollingStatisticsWindow(DAY_MS, now)
  const from = beijingDateTimeParts(window.from)
  const to = beijingDateTimeParts(window.to)
  return { fromDate: from.date, fromTime: from.time, toDate: to.date, toTime: to.time }
}

