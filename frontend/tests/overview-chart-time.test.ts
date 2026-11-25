import { describe, expect, it } from 'vitest'
import { formatOverviewAxisLabel, overviewTimeScale } from '../src/features/overview/chart-time'
import { DAY_MS, HOUR_MS } from '../src/shared/statistics-window'

describe('overview chart dates', () => {
  it('matches the API hour/day boundary including exactly 48 hours', () => {
    const from = '2026-10-01T02:15:00.000Z'
    const end = (duration: number) => new Date(Date.parse(from) + duration).toISOString()
    expect(overviewTimeScale(from, end(48 * HOUR_MS))).toBe('hour')
    expect(overviewTimeScale(from, end(48 * HOUR_MS + 1))).toBe('day')
    expect(overviewTimeScale(from, end(31 * DAY_MS))).toBe('day')
  })

  it('shows Beijing dates and 24-hour times, including midnight', () => {
    expect(formatOverviewAxisLabel('2026-10-01T16:00:00Z', 'hour')).toBe('10-02\n00:00')
    expect(formatOverviewAxisLabel('2026-10-01T07:05:00Z', 'hour')).toBe('10-01\n15:05')
    expect(formatOverviewAxisLabel('2026-10-01T16:00:00Z', 'day')).toBe('10-02')
  })

  it('keeps years explicit for charts spanning New Year', () => {
    expect(formatOverviewAxisLabel('2026-12-31T15:00:00Z', 'day', true)).toBe('2026-12-31')
    expect(formatOverviewAxisLabel('2026-12-31T16:00:00Z', 'hour', true)).toBe('2027-01-01\n00:00')
  })

  it('handles invalid axis dates without inventing labels', () => {
    expect(formatOverviewAxisLabel('invalid', 'hour')).toBe('')
  })
})
