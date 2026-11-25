import { describe, expect, it } from 'vitest'
import { DAY_MS, HOUR_MS, MAX_STATISTICS_RANGE_MS, formatStatisticsTimestamp, statisticsBucketBounds, statisticsBucketLayout, statisticsRangeLabel, validStatisticsWindow } from '../src/shared/statistics-window'

describe('statistics window layout', () => {
  it('formats timestamps and bucket ranges in the overview timezone', () => {
    expect(formatStatisticsTimestamp('2026-10-01T16:00:00Z')).toContain('10/02')
    expect(formatStatisticsTimestamp('2026-10-01T16:00:00Z')).toContain('00:00')
    expect(statisticsRangeLabel({ from: '2026-10-01T16:00:00Z', to: '2026-10-01T17:00:00Z' })).toContain('10/02 00:00')
  })

  it('keeps a seven-day range on daily buckets', () => {
    const midnight = Date.parse('2026-10-01T16:00:00Z')
    expect(statisticsBucketLayout(midnight, midnight + 7 * DAY_MS)).toMatchObject({ originMs: midnight, widthMs: DAY_MS, count: 7 })
  })

  it('keeps the final bucket short for a custom range below one full day', () => {
    const duration = 3 * HOUR_MS + 17 * 60 * 1000
    const layout = statisticsBucketLayout(0, duration)
    expect(layout).toMatchObject({ originMs: 0, widthMs: HOUR_MS, count: 4 })
    expect(duration - (layout!.count - 1) * layout!.widthMs).toBe(17 * 60 * 1000)
  })

  it('clips both edges without moving completed hour boundaries during refresh', () => {
    const from = Date.parse('2026-10-01T16:27:00Z')
    const first = statisticsBucketLayout(from, from + DAY_MS)!
    const next = statisticsBucketLayout(from + 5 * 60_000, from + DAY_MS + 5 * 60_000)!
    expect(first.count).toBe(25)
    expect(first.originMs).toBe(Date.parse('2026-10-01T16:00:00Z'))
    expect(statisticsBucketBounds(first, 0)).toEqual({ fromMs: from, toMs: Date.parse('2026-10-01T17:00:00Z') })
    expect(statisticsBucketBounds(first, 1)).toEqual(statisticsBucketBounds(next, 1))
    expect(statisticsBucketBounds(first, 24)).toEqual({ fromMs: Date.parse('2026-10-02T16:00:00Z'), toMs: from + DAY_MS })
  })

  it('uses Shanghai calendar midnights across years and retains exact daily edges', () => {
    const from = Date.parse('2026-12-30T19:15:00Z')
    const to = from + 7 * DAY_MS
    const layout = statisticsBucketLayout(from, to)!
    expect(layout).toMatchObject({ originMs: Date.parse('2026-12-30T16:00:00Z'), widthMs: DAY_MS, count: 8 })
    expect(statisticsBucketBounds(layout, 0)).toEqual({ fromMs: from, toMs: Date.parse('2026-12-31T16:00:00Z') })
    expect(statisticsBucketBounds(layout, 7).toMs).toBe(to)
  })

  it('accepts the 31-day limit and rejects anything longer or non-positive', () => {
    const atLimit = { from: new Date(0).toISOString(), to: new Date(MAX_STATISTICS_RANGE_MS).toISOString() }
    expect(validStatisticsWindow(atLimit)).toBe(true)
    expect(validStatisticsWindow({ from: atLimit.from, to: new Date(MAX_STATISTICS_RANGE_MS + 1).toISOString() })).toBe(false)
    expect(validStatisticsWindow({ from: atLimit.to, to: atLimit.from })).toBe(false)
  })
})
