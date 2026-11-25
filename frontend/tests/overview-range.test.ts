import { afterEach, describe, expect, it, vi } from 'vitest'
import { addCalendarDays, appliedRangeLabel, beijingDateTimeParts, beijingWallTimeToIso, customRangeWindow, defaultCustomDates, isDateKey, isTimeValue, rangeQueryKey, resolveStatisticsWindow } from '../src/features/overview/range'

afterEach(() => vi.unstubAllEnvs())

describe('overview date ranges in Beijing time', () => {
  const now = new Date('2026-12-31T16:30:45.000Z')

  it.each(['UTC', 'America/New_York', 'Pacific/Auckland'])('converts wall-clock inputs independently from host timezone %s', timezone => {
    vi.stubEnv('TZ', timezone)
    expect(beijingWallTimeToIso('2027-01-01', '00:15')).toBe('2026-12-31T16:15:00.000Z')
    expect(beijingDateTimeParts('2026-12-31T16:15:00.000Z')).toEqual({ date: '2027-01-01', time: '00:15' })
  })

  it('uses complete half-open Beijing natural days for today and yesterday across year boundaries', () => {
    expect(resolveStatisticsWindow({ preset: 'today' }, now)).toEqual({ from: '2026-12-31T16:00:00.000Z', to: '2027-01-01T16:00:00.000Z' })
    expect(resolveStatisticsWindow({ preset: 'yesterday' }, now)).toEqual({ from: '2026-12-30T16:00:00.000Z', to: '2026-12-31T16:00:00.000Z' })
  })

  it('keeps rolling ranges anchored to the requested instant', () => {
    expect(resolveStatisticsWindow({ preset: '24h' }, now)).toEqual({ from: '2026-12-30T16:30:45.000Z', to: now.toISOString() })
    expect(resolveStatisticsWindow({ preset: '7d' }, now).from).toBe('2026-12-24T16:30:45.000Z')
    expect(resolveStatisticsWindow({ preset: '30d' }, now).from).toBe('2026-12-01T16:30:45.000Z')
  })

  it('validates actual calendar dates including leap years', () => {
    expect(isDateKey('2028-02-29')).toBe(true)
    expect(isDateKey('2027-02-29')).toBe(false)
    expect(isDateKey('2026-04-31')).toBe(false)
    expect(isDateKey('2026-13-01')).toBe(false)
    expect(isDateKey('2026-1-01')).toBe(false)
    expect(addCalendarDays('2026-12-31', 1)).toBe('2027-01-01')
    expect(addCalendarDays('2028-03-01', -1)).toBe('2028-02-29')
  })

  it('validates strict 24-hour HH:mm values', () => {
    expect(isTimeValue('00:00')).toBe(true)
    expect(isTimeValue('23:59')).toBe(true)
    for (const invalid of ['24:00', '12:60', '9:00', '12:30 PM', '', '00:00:00']) {
      expect(isTimeValue(invalid)).toBe(false)
      expect(beijingWallTimeToIso('2026-01-01', invalid)).toBeNull()
    }
  })

  it('accepts up to 31 days and rejects empty, reversed, or overlong intervals', () => {
    expect(customRangeWindow('2026-12-01', '00:00', '2027-01-01', '00:00')).toEqual({ from: '2026-11-30T16:00:00.000Z', to: '2026-12-31T16:00:00.000Z' })
    expect(customRangeWindow('2026-12-01', '00:00', '2027-01-01', '00:01')).toBeNull()
    expect(customRangeWindow('2026-12-01', '00:00', '2026-12-01', '00:00')).toBeNull()
    expect(customRangeWindow('2026-12-02', '00:00', '2026-12-01', '00:00')).toBeNull()
    expect(customRangeWindow('2026-02-30', '00:00', '2026-03-01', '00:00')).toBeNull()
  })

  it('preserves exact custom instants in keys and does not label a historic 24-hour interval as a rolling one', () => {
    const range = { preset: 'custom' as const, from: '2026-12-30T16:00:00.000Z', to: '2026-12-31T16:00:00.000Z' }
    expect(resolveStatisticsWindow(range, now)).toEqual({ from: range.from, to: range.to })
    expect(rangeQueryKey(range)).toEqual(['custom', range.from, range.to])
    expect(appliedRangeLabel(range)).toBe('2026-12-31 00:00 – 2027-01-01 00:00')
    expect(appliedRangeLabel({ preset: 'today' })).toBe('今天')
  })

  it('uses 24-hour Beijing values for reset drafts', () => {
    expect(defaultCustomDates(now)).toEqual({ fromDate: '2026-12-31', fromTime: '00:30', toDate: '2027-01-01', toTime: '00:30' })
  })
})
