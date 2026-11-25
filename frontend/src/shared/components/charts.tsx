import { useEffect, useId, useRef, useState, type CSSProperties, type ReactNode } from 'react'
import { EmptyState } from './feedback'

export type DistributionDatum = {
  label: string
  value: number
  detail?: string
  tone?: 'ink' | 'muted' | 'positive' | 'warning'
}

export function ChartFrame({
  title,
  description,
  meta,
  children,
  className = '',
}: {
  title: string
  description?: string
  meta?: string
  children: ReactNode
  className?: string
}) {
  return <section className={`m2-chart-frame ${className}`.trim()}>
    <div className="m2-chart-head">
      <div>
        <h2>{title}</h2>
        {description && <p>{description}</p>}
      </div>
      {meta && <span className="m2-chart-meta">{meta}</span>}
    </div>
    {children}
  </section>
}

export function DistributionChart({
  data,
  ariaLabel,
  emptyTitle = '暂无可观察数据',
  emptyDescription = '加载记录后，这里会显示分布。',
}: {
  data: DistributionDatum[]
  ariaLabel: string
  emptyTitle?: string
  emptyDescription?: string
}) {
  const [activeIndex, setActiveIndex] = useState<number | null>(null)
  const titleID = useId()
  const chartRef = useRef<HTMLDivElement>(null)
  const [containerWidth, setContainerWidth] = useState(560)
  const validData = data.filter(item => Number.isFinite(item.value) && item.value >= 0)
  const total = validData.reduce((sum, item) => sum + item.value, 0)

  useEffect(() => {
    const element = chartRef.current
    if (!element || typeof ResizeObserver === 'undefined') return
    const observer = new ResizeObserver(([entry]) => {
      if (entry) setContainerWidth(Math.max(280, Math.floor(entry.contentRect.width)))
    })
    observer.observe(element)
    return () => observer.disconnect()
  }, [])

  if (validData.length === 0 || total === 0) {
    return <EmptyState title={emptyTitle} description={emptyDescription} />
  }

  const max = Math.max(...validData.map(item => item.value), 1)
  // Keep distribution summaries compact. They support the table rather than
  // becoming a second dashboard; keyboard and screen-reader semantics remain
  // unchanged while the visual footprint is reduced.
  const rowHeight = 34
  const chartHeight = validData.length * rowHeight + 6
  const chartWidth = containerWidth
  const labelWidth = Math.min(132, Math.max(74, Math.floor(chartWidth * .26)))
  const shareX = chartWidth - 4
  const valueX = chartWidth - 52
  const barWidth = Math.max(90, valueX - labelWidth - 18)

  return <div className="m2-distribution-chart" ref={chartRef}>
    <svg className="m2-chart-svg" viewBox={`0 0 ${chartWidth} ${chartHeight}`} role="img" aria-labelledby={titleID}>
      <title id={titleID}>{ariaLabel}</title>
      {validData.map((item, index) => {
        const y = index * rowHeight + 6
        const width = Math.max(item.value > 0 ? (item.value / max) * barWidth : 0, item.value > 0 ? 2 : 0)
        const isActive = activeIndex === index
        const style = { '--m2-chart-bar-width': `${width}px` } as CSSProperties
        return <g
          className={`m2-chart-row ${isActive ? 'is-active' : ''}`}
          key={`${item.label}-${index}`}
          tabIndex={0}
          role="group"
          aria-label={`${item.label}：${item.value}${item.detail ? `，${item.detail}` : ''}`}
          onMouseEnter={() => setActiveIndex(index)}
          onMouseLeave={() => setActiveIndex(null)}
          onFocus={() => setActiveIndex(index)}
          onBlur={() => setActiveIndex(null)}
        >
          <text className="m2-chart-label" x="0" y={y + 15}>{item.label}</text>
          <rect className="m2-chart-track" x={labelWidth} y={y + 3} width={barWidth} height="12" rx="2" />
          <rect className={`m2-chart-bar m2-chart-bar-${item.tone ?? 'ink'}`} style={style} x={labelWidth} y={y + 3} width={width} height="12" rx="2" />
          <text className="m2-chart-value" textAnchor="end" x={valueX} y={y + 15}>{item.value}</text>
          <text className="m2-chart-share" textAnchor="end" x={shareX} y={y + 15}>{Math.round((item.value / total) * 100)}%</text>
        </g>
      })}
    </svg>
    {activeIndex !== null && <div className="m2-chart-foot" aria-live="polite"><strong>{validData[activeIndex].label}</strong><span>{validData[activeIndex].detail ?? `${Math.round((validData[activeIndex].value / total) * 100)}%`}</span></div>}
  </div>
}
