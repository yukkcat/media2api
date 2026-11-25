import { useEffect, useRef } from 'react'
import { init, use as registerCharts, type EChartsCoreOption } from 'echarts/core'
import { BarChart, LineChart } from 'echarts/charts'
import { AriaComponent, GridComponent, LegendComponent, TooltipComponent } from 'echarts/components'
import { SVGRenderer } from 'echarts/renderers'
import type { ChartPalette } from './chart-theme'

export type { ChartPalette } from './chart-theme'

registerCharts([BarChart, LineChart, AriaComponent, GridComponent, LegendComponent, TooltipComponent, SVGRenderer])

/** The wrapper owns size and theme; tooltips never change the document layout. */
export default function EChart({ label, option, height = 224 }: { label: string; option: (palette: ChartPalette) => EChartsCoreOption; height?: number }) {
  const container = useRef<HTMLDivElement>(null)
  const latest = useRef({ label, option })
  const applied = useRef({ label, option })
  const renderChart = useRef<(() => void) | null>(null)
  latest.current = { label, option }

  useEffect(() => {
    const element = container.current!
    let disposeChart = () => {}
    const mountChart = () => {
      const chart = init(element, undefined, { renderer: 'svg' })
      const reducedMotion = matchMedia('(prefers-reduced-motion: reduce)')
      const render = (animate: boolean) => {
        const style = getComputedStyle(element)
        const color = (name: string) => style.getPropertyValue(`--m2-${name}`).trim()
        const shouldAnimate = animate && !reducedMotion.matches
        const { label: currentLabel, option: currentOption } = latest.current
        // Match surviving series by their stable IDs so ECharts can interpolate
        // from their previous values. Replace-merge also removes absent series;
        // a normal merge would leave them behind after a model disappears. Keep
        // the legend model so user selections survive data and theme updates.
        chart.setOption({
          textStyle: { fontFamily: style.fontFamily, color: color('muted') },
          ...currentOption({ text: color('ink'), muted: color('muted'), border: color('border'), borderStrong: color('border-strong'), surface: color('surface-raised'), positive: color('positive'), danger: color('danger'), accent: color('accent') }),
          animation: shouldAnimate,
          animationDuration: shouldAnimate ? 320 : 0,
          animationDurationUpdate: shouldAnimate ? 240 : 0,
          animationEasing: 'cubicOut',
          animationEasingUpdate: 'cubicOut',
          aria: { enabled: true, label: { description: currentLabel } },
        }, { replaceMerge: ['series'] })
      }
      // Data/options changes should ease into the new values. Theme changes use
      // the explicit non-animated render below so recoloring never causes a
      // second visual transition.
      renderChart.current = () => render(true)
      render(true)
      let width = element.clientWidth
      let height = element.clientHeight
      const resize = new ResizeObserver(() => {
        const nextWidth = element.clientWidth
        const nextHeight = element.clientHeight
        if (nextWidth === width && nextHeight === height) return
        width = nextWidth
        height = nextHeight
        chart.resize()
      })
      resize.observe(element)
      const theme = new MutationObserver(() => render(false))
      theme.observe(document.documentElement, { attributes: true, attributeFilter: ['data-theme'] })
      const updateMotion = () => render(false)
      reducedMotion.addEventListener('change', updateMotion)
      disposeChart = () => {
        resize.disconnect()
        theme.disconnect()
        reducedMotion.removeEventListener('change', updateMotion)
        renderChart.current = null
        chart.dispose()
      }
    }
    if (!('IntersectionObserver' in window)) {
      mountChart()
      return () => disposeChart()
    }
    const observer = new IntersectionObserver(entries => {
      if (!entries.some(entry => entry.isIntersecting)) return
      observer.disconnect()
      mountChart()
    }, { rootMargin: '80px' })
    observer.observe(element)
    return () => {
      observer.disconnect()
      disposeChart()
    }
  }, [])

  useEffect(() => {
    if (applied.current.label === label && applied.current.option === option) return
    applied.current = { label, option }
    renderChart.current?.()
  }, [label, option])

  return <div ref={container} className="m2-echart" role="img" aria-label={label} style={{ height }} />
}
