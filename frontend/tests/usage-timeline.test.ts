import { describe, expect, it } from 'vitest'
import { isTerminalAttempt, isTerminalUsage, timelinePlacement, timelineSpan } from '../src/features/usage/timeline'

const start = '2026-11-09T00:00:00Z'
const end = '2026-11-09T00:00:10Z'
const now = Date.parse(end)

describe('usage timeline evidence', () => {
  it('measures recorded durations independently of the current clock', () => {
    expect(timelineSpan(start, end, false, now + 100_000)).toMatchObject({ state: 'recorded', duration: 10_000 })
  })
  it('uses the current clock only for an active unfinished interval', () => {
    expect(timelineSpan(start, undefined, true, now)).toMatchObject({ state: 'running', duration: 10_000 })
    expect(timelineSpan(start, undefined, false, now)).toEqual({ state: 'missing' })
    expect(timelineSpan(undefined, end, true, now)).toEqual({ state: 'missing' })
  })
  it.each([
    ['invalid', end, now],
    [start, 'invalid', now],
    [end, start, now],
    [end, undefined, now - 1],
    [start, undefined, NaN],
  ])('rejects invalid or backwards timestamps without fabricating elapsed time', (from, to, clock) => {
    expect(timelineSpan(from, to, true, clock)).toEqual({ state: 'invalid' })
  })
  it('retains zero-duration evidence', () => {
    const span = timelineSpan(start, start, false, now)
    expect(span).toMatchObject({ state: 'recorded', duration: 0 })
    expect(timelinePlacement(span, span)).toEqual({ left: 0, width: 0 })
  })
  it('positions calls on the task time axis rather than completion percentage', () => {
    const total = timelineSpan(start, end, false, now)
    const call = timelineSpan('2026-11-09T00:00:02Z', '2026-11-09T00:00:06Z', false, now)
    expect(timelinePlacement(call, total)).toEqual({ left: 20, width: 40 })
  })
  it('rejects out-of-task call times instead of clipping them', () => {
    const total = timelineSpan(start, end, false, now)
    expect(timelinePlacement(timelineSpan('2026-11-08T23:59:59Z', end, false, now), total)).toBeNull()
    expect(timelinePlacement(timelineSpan(start, '2026-11-09T00:00:11Z', false, now), total)).toBeNull()
    expect(timelinePlacement({ state: 'missing' }, total)).toBeNull()
    expect(timelinePlacement(total, { state: 'missing' })).toBeNull()
  })
  it('stops task timers and terminal call timers independently', () => {
    expect(isTerminalUsage('SUCCEEDED')).toBe(true)
    expect(isTerminalUsage('PROVIDER_PENDING')).toBe(false)
    expect(isTerminalAttempt('RETRYABLE_FAILED')).toBe(true)
    expect(isTerminalAttempt('REJECTED')).toBe(true)
    expect(isTerminalAttempt('ACCEPTED')).toBe(false)
  })
})
