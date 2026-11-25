import { HOUR_MS } from '@/shared/statistics-window'

export type OverviewTimeScale = 'hour' | 'day'

const beijingParts = new Intl.DateTimeFormat('en-CA', {
  timeZone: 'Asia/Shanghai',
  year: 'numeric',
  month: '2-digit',
  day: '2-digit',
  hour: '2-digit',
  minute: '2-digit',
  hourCycle: 'h23',
})

function parts(value: string): Record<string, string> | null {
  const date = new Date(value)
  if (!Number.isFinite(date.valueOf())) return null
  return Object.fromEntries(beijingParts.formatToParts(date).map(part => [part.type, part.value]))
}

export function overviewTimeScale(from: string, to: string): OverviewTimeScale {
  const duration = Date.parse(to) - Date.parse(from)
  return Number.isFinite(duration) && duration > 48 * HOUR_MS ? 'day' : 'hour'
}

export function formatOverviewAxisLabel(value: string, scale: OverviewTimeScale, crossesYear = false): string {
  const valueParts = parts(value)
  if (!valueParts) return ''
  const date = crossesYear
    ? `${valueParts.year}-${valueParts.month}-${valueParts.day}`
    : `${valueParts.month}-${valueParts.day}`
  return scale === 'day' ? date : `${date}\n${valueParts.hour}:${valueParts.minute}`
}

