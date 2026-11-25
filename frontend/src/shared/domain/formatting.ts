/** Small presentation helpers shared by more than one feature page. */
export function formatDuration(value?: number): string {
  if (value === undefined) return '—'
  if (value < 1000) return `${value} ms`
  return `${(value / 1000).toFixed(value >= 10000 ? 1 : 2)} s`
}
