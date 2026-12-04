export type ChartPalette = { text: string; muted: string; border: string; borderStrong: string; surface: string; positive: string; danger: string; accent: string }

const modelPalette = ['#2563eb', '#06b6d4', '#f97316', '#7c3aed', '#22c55e', '#eab308', '#ec4899', '#4f46e5', '#14b8a6', '#ef4444']
const tooltipDateFormatter = new Intl.DateTimeFormat('en-CA', { timeZone: 'Asia/Shanghai', year: 'numeric', month: '2-digit', day: '2-digit' })

export function getModelChartColors(names: string[], modelDomain: string[] = names): Record<string, string> {
  const domain = [...new Set(modelDomain)].sort()
  const indexes = new Map(domain.map((name, index) => [name, index]))
  for (const name of names) {
    if (!indexes.has(name)) indexes.set(name, indexes.size)
  }
  return Object.fromEntries([...new Set(names)].map(name => [name, modelPalette[indexes.get(name)! % modelPalette.length]]))
}

type ChartTooltipItem = { axisValue?: unknown; axisValueLabel?: unknown; name?: unknown; seriesId?: string; seriesIndex?: number; seriesName?: unknown; value?: unknown; color?: unknown }

function escapeTooltipText(value: unknown): string {
  return String(value ?? '').replace(/[&<>"']/g, character => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' })[character]!)
}

function tooltipColor(value: unknown, fallback: string): string {
  const color = String(value ?? '')
  return /^#[\da-f]{3,8}$/i.test(color) || /^rgba?\([\d\s.,%]+\)$/i.test(color) ? color : fallback
}

function formatTooltipLabel(value: unknown): string {
  if (typeof value !== 'string' || !/^\d{4}-\d{2}-\d{2}T/.test(value)) return String(value ?? '')
  const date = new Date(value)
  if (Number.isNaN(date.valueOf())) return value
  const parts = Object.fromEntries(tooltipDateFormatter.formatToParts(date).map(part => [part.type, part.value]))
  return `${parts.year}-${parts.month}-${parts.day}`
}

function tooltipSurface(palette: ChartPalette) {
  return {
    confine: true,
    // Keep HTML tooltips out of chart/scroll containers that clip overflow,
    // while flipping left near the right edge and disabling transform tweening
    // so document scrollbars and ResizeObserver jitter can never occur.
    appendTo: 'body',
    enterable: false,
    transitionDuration: 0,
    displayTransition: false,
    position: (
      point: number[],
      _params: unknown,
      _dom: unknown,
      _rect: unknown,
      size: { contentSize: number[]; viewSize: number[] },
    ) => {
      const [tipWidth, tipHeight] = size.contentSize
      const [viewWidth, viewHeight] = size.viewSize
      const gap = 14
      const margin = 8
      let x = point[0] + gap + tipWidth <= viewWidth - margin
        ? point[0] + gap
        : point[0] - gap - tipWidth
      x = Math.max(margin, Math.min(x, Math.max(margin, viewWidth - tipWidth - margin)))
      let y = point[1] - tipHeight / 2
      if (tipHeight + margin * 2 <= viewHeight) {
        y = Math.max(margin, Math.min(y, viewHeight - tipHeight - margin))
      } else {
        y = Math.max(4, (viewHeight - tipHeight) / 2)
      }
      return [Math.round(x), Math.round(y)]
    },
    backgroundColor: palette.surface,
    borderColor: palette.border,
    borderWidth: 1,
    padding: [7, 10],
    textStyle: { color: palette.text, fontFamily: 'inherit', fontSize: 11, fontWeight: 400 },
    extraCssText: 'box-sizing:border-box;pointer-events:none;min-width:120px;max-width:min(280px,calc(100vw - 24px));max-height:min(60vh,calc(100dvh - 32px));overflow:hidden;border-radius:var(--m2-radius-tooltip);white-space:normal;overflow-wrap:anywhere;box-shadow:var(--m2-shadow-tooltip);',
  }
}

export function chartLegend(palette: ChartPalette, overrides: Record<string, unknown> = {}) {
  return {
    type: 'scroll',
    top: 0,
    right: 8,
    padding: [4, 0, 8, 0],
    icon: 'roundRect',
    itemWidth: 10,
    itemHeight: 6,
    itemGap: 20,
    inactiveColor: palette.borderStrong,
    pageIconSize: 12,
    pageButtonItemGap: 6,
    pageButtonGap: 12,
    pageIconColor: palette.muted,
    pageIconInactiveColor: palette.border,
    pageTextStyle: { color: palette.muted, fontSize: 10 },
    textStyle: { color: palette.text, fontSize: 12, lineHeight: 20 },
    formatter: (name: string) => name.length > 26 ? `${name.slice(0, 17)}…${name.slice(-7)}` : name,
    tooltip: { show: false },
    ...overrides,
  }
}

export function chartTooltip(palette: ChartPalette, formatValue: (value: number, seriesName: string) => string, pointer: 'line' | 'shadow' = 'line', formatSeriesName?: (item: ChartTooltipItem) => string, options: { compact?: boolean; truncateSeriesName?: boolean; hideEmptyBucket?: boolean; hideZeroValues?: boolean; formatAxisValue?: (value: unknown) => string } = {}) {
  const compact = options.compact ?? false
  const seriesNameStyle = options.truncateSeriesName
    ? 'min-width:0;max-width:144px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap'
    : 'min-width:0;overflow-wrap:anywhere'
  const hideEmptyBucket = options.hideEmptyBucket ?? true
  const hideZeroValues = options.hideZeroValues ?? true
  return {
    ...tooltipSurface(palette),
    trigger: 'axis',
    className: 'm2-chart-tooltip',
    transitionDuration: 0,
    ...(compact ? {
      padding: [7, 9],
      extraCssText: 'box-sizing:border-box;pointer-events:none;min-width:104px;max-width:min(248px,calc(100vw - 20px));max-height:min(60vh,calc(100dvh - 32px));overflow:hidden;border-radius:var(--m2-radius-tooltip);white-space:normal;overflow-wrap:anywhere;box-shadow:var(--m2-shadow-tooltip);',
    } : {}),
    axisPointer: pointer === 'shadow'
      ? { type: 'shadow', shadowStyle: { color: palette.text, opacity: 0.035 } }
      : { type: 'line', lineStyle: { color: palette.borderStrong, width: 1, type: 'dashed' } },
    formatter: (raw: unknown) => {
      const items = (Array.isArray(raw) ? raw : [raw]) as ChartTooltipItem[]
      const first = items[0]
      const axisValue = first?.axisValue ?? first?.name ?? first?.axisValueLabel
      const label = options.formatAxisValue ? options.formatAxisValue(axisValue) : formatTooltipLabel(axisValue)
      const rows = items.flatMap(item => {
        const numeric = Number(item.value)
        if (item.value === null || item.value === undefined || !Number.isFinite(numeric) || hideZeroValues && numeric === 0) return []
        const seriesName = formatSeriesName ? formatSeriesName(item) : String(item.seriesName ?? '')
        const color = tooltipColor(item.color, palette.accent)
        return [{ numeric, html: `<div style="display:flex;align-items:baseline;justify-content:space-between;gap:${compact ? 10 : 12}px;min-height:${compact ? 16 : 18}px"><span style="display:inline-flex;align-items:baseline;gap:5px;min-width:0;color:${palette.text};font-size:${compact ? 10 : 11}px"><i style="width:6px;height:6px;flex:0 0 6px;border-radius:50%;background:${color}"></i><span class="m2-chart-tooltip-label" style="${seriesNameStyle}">${escapeTooltipText(seriesName)}</span></span><span class="m2-chart-tooltip-value" style="flex-shrink:0;color:${palette.text};font-size:11px;font-weight:400;font-variant-numeric:tabular-nums;white-space:nowrap">${escapeTooltipText(formatValue(numeric, seriesName))}</span></div>` }]
      })
      if (!rows.length || hideEmptyBucket && rows.every(row => row.numeric === 0)) return ''
      return `<div style="font-weight:400;line-height:${compact ? 15 : 17}px"><div style="margin-bottom:5px;color:${palette.text};font-size:${compact ? 10 : 11}px;font-weight:400;font-variant-numeric:tabular-nums">${escapeTooltipText(label)}</div><div style="display:grid;gap:${compact ? 4 : 5}px">${rows.map(row => row.html).join('')}</div></div>`
    },
  }
}
