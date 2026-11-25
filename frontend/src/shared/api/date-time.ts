export function readRFC3339(value: unknown): string {
  if (typeof value !== 'string') throw new Error('invalid date-time')
  const result = value
  // Runtime snapshots are persisted as RFC3339 timestamps. Keep this strict
  // so a human-readable or locale-dependent date cannot enter the cache.
  const match = /^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2}):(\d{2})(?:\.\d+)?(Z|[+-]\d{2}:\d{2})$/.exec(result)
  if (!match) throw new Error('invalid date-time')
  const year = Number(match[1])
  const month = Number(match[2])
  const day = Number(match[3])
  const hour = Number(match[4])
  const minute = Number(match[5])
  const second = Number(match[6])
  const zone = match[7]
  const offsetHours = zone === 'Z' ? 0 : Number(zone.slice(1, 3))
  const offsetRemainder = zone === 'Z' ? 0 : Number(zone.slice(4, 6))
  const calendar = new Date(0)
  calendar.setUTCFullYear(year, month - 1, day)
  calendar.setUTCHours(hour, minute, second, 0)
  const validCalendar = calendar.getUTCFullYear() === year
    && calendar.getUTCMonth() === month - 1
    && calendar.getUTCDate() === day
    && calendar.getUTCHours() === hour
    && calendar.getUTCMinutes() === minute
    && calendar.getUTCSeconds() === second
  if (month < 1 || month > 12 || day < 1 || hour > 23 || minute > 59 || second > 59 || offsetHours > 23 || offsetRemainder > 59 || !validCalendar || Number.isNaN(Date.parse(result))) throw new Error('invalid date-time')
  return result
}
