export type TimelineSpan = {
  state: 'recorded' | 'running' | 'missing' | 'invalid'
  start?: number
  end?: number
  duration?: number
}

export function isTerminalUsage(status: string) {
  return ['SUCCEEDED', 'FAILED', 'CANCELED'].includes(status)
}

export function isTerminalAttempt(status: string) {
  return ['SUCCEEDED', 'REJECTED', 'RETRYABLE_FAILED', 'FAILED', 'CANCELED'].includes(status)
}

export function timelineSpan(startValue: string | undefined, endValue: string | undefined, running: boolean, now: number): TimelineSpan {
  if (!startValue || (!endValue && !running)) return { state: 'missing' }
  const start = Date.parse(startValue)
  const end = endValue ? Date.parse(endValue) : now
  if (!Number.isFinite(start) || !Number.isFinite(end) || end < start) return { state: 'invalid' }
  return { state: endValue ? 'recorded' : 'running', start, end, duration: end - start }
}

export function timelinePlacement(span: TimelineSpan, total: TimelineSpan): { left: number; width: number } | null {
  if (span.start === undefined || span.end === undefined || total.start === undefined || total.end === undefined || total.duration === undefined) return null
  if (span.start < total.start || span.end > total.end) return null
  if (total.duration === 0) return { left: 0, width: 0 }
  return { left: (span.start - total.start) / total.duration * 100, width: (span.end - span.start) / total.duration * 100 }
}
