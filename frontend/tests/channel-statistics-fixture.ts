import { DAY_MS, statisticsBucketBounds, statisticsBucketLayout } from '../src/shared/statistics-window'

export function statisticsBuckets(from: string, succeeded = 0, failed = 0, to = new Date(Date.parse(from) + DAY_MS).toISOString()) {
  const layout = statisticsBucketLayout(Date.parse(from), Date.parse(to))!
  return Array.from({ length: layout.count }, (_, index) => ({
    from: new Date(statisticsBucketBounds(layout, index).fromMs).toISOString(),
    to: new Date(statisticsBucketBounds(layout, index).toMs).toISOString(),
    succeeded: index === layout.count - 1 ? succeeded : 0,
    failed: index === 0 ? failed : 0,
  }))
}
