import { describe, expect, it } from 'vitest'
import { chartTooltip, getModelChartColors, type ChartPalette } from '../src/shared/components/chart-theme'

const palette: ChartPalette = {
  text: '#202020',
  muted: '#707070',
  border: '#dedede',
  borderStrong: '#c0c0c0',
  surface: '#ffffff',
  positive: '#24845a',
  danger: '#c34444',
  accent: '#3468bd',
}

describe('model chart colors', () => {
  it('maps a sorted model domain to a stable categorical palette', () => {
    expect(getModelChartColors(['model-c', 'model-a', 'model-b'])).toEqual({
      'model-a': '#2563eb',
      'model-b': '#06b6d4',
      'model-c': '#f97316',
    })
    expect(getModelChartColors(['model-b', 'model-a'])).toEqual({
      'model-a': '#2563eb',
      'model-b': '#06b6d4',
    })
  })

  it('keeps a model color when a chart only renders a subset of the model catalog', () => {
    const catalog = ['model-c', 'model-a', 'model-b']
    const allColors = getModelChartColors(catalog, catalog)
    const latencyColors = getModelChartColors(['model-c', 'model-b'], catalog)

    expect(latencyColors).toEqual({ 'model-c': allColors['model-c'], 'model-b': allColors['model-b'] })
  })
})

describe('chart tooltip', () => {
  it('shows only the Beijing-local date, with readable labels and no timezone suffix', () => {
    const tooltip = chartTooltip(palette, value => `${value}`)
    const html = tooltip.formatter([
      { axisValue: '2026-12-31T16:00:00Z', seriesName: '成功', value: 3 },
      { axisValue: '2026-12-31T16:00:00Z', seriesName: '失败', value: 0 },
    ])
    expect(html).toContain('2027-01-01')
    expect(html).not.toMatch(/\d{2}:\d{2}/)
    expect(html).not.toContain('北京时间')
    expect(html).not.toContain(' — ')
    expect(html).toContain('color:#202020;font-size:11px')
    expect(html).not.toContain('失败')
  })

  it('uses a compact surface and only renders points that have values', () => {
    const tooltip = chartTooltip(palette, value => `${value} ms`, 'line', item => item.seriesIndex === 0 ? 'P50' : 'P95', { compact: true })
    const html = tooltip.formatter([
      { axisValue: '2026-10-22T10:00:00Z', seriesIndex: 0, seriesName: 'gpt-image', value: null, color: '#2563eb' },
      { axisValue: '2026-10-22T10:00:00Z', seriesIndex: 1, seriesName: 'gpt-image', value: 1200, color: '#2563eb' },
    ])

    expect(tooltip.transitionDuration).toBe(0)
    expect(tooltip.padding).toEqual([7, 9])
    expect(tooltip.extraCssText).toContain('min-width:104px')
    expect(tooltip.extraCssText).toContain('border-radius:var(--m2-radius-tooltip)')
    expect(tooltip.extraCssText).toContain('box-shadow:var(--m2-shadow-tooltip)')
    expect(html).not.toContain('P50')
    expect(html).toContain('P95')
    expect(html).toContain('1200 ms')
    expect(html).toContain('font-weight:400')
    expect(html).not.toContain('font-weight:600')
    expect(tooltip.formatter([
      { axisValue: '2026-10-22T10:00:00Z', seriesIndex: 0, seriesName: 'gpt-image', value: null, color: '#2563eb' },
      { axisValue: '2026-10-22T10:00:00Z', seriesIndex: 1, seriesName: 'gpt-image', value: null, color: '#2563eb' },
    ])).toBe('')
  })

  it('does not show an empty count bucket as a tooltip full of zeroes', () => {
    const tooltip = chartTooltip(palette, value => `${value}`)
    expect(tooltip.padding).toEqual([7, 10])
    expect(tooltip.textStyle.fontSize).toBe(11)
    expect(tooltip.extraCssText).toContain('min-width:120px')
    expect(tooltip.extraCssText).toContain('border-radius:var(--m2-radius-tooltip)')
    expect(tooltip.extraCssText).toContain('box-shadow:var(--m2-shadow-tooltip)')
    expect(tooltip.formatter([
      { axisValue: '2026-10-22T10:00:00Z', seriesName: '成功', value: 0, color: '#24845a' },
      { axisValue: '2026-10-22T10:00:00Z', seriesName: '失败', value: 0, color: '#c34444' },
    ])).toBe('')
  })

  it('hides zero rows beside a non-zero series', () => {
    const tooltip = chartTooltip(palette, value => `${value}`)
    const html = tooltip.formatter([
      { axisValue: '2026-10-22T10:00:00Z', seriesName: '成功', value: 8, color: '#24845a' },
      { axisValue: '2026-10-22T10:00:00Z', seriesName: '失败', value: 0, color: '#c34444' },
    ])
    expect(html).toContain('成功')
    expect(html).toContain('>8<')
    expect(html).not.toContain('失败')
    expect(html).not.toContain('>0<')
  })

  it('can retain zero rows when a chart explicitly opts out', () => {
    const tooltip = chartTooltip(palette, value => `${value}`, 'line', undefined, { hideZeroValues: false })
    const html = tooltip.formatter([
      { axisValue: '2026-10-22T10:00:00Z', seriesName: '成功', value: 8, color: '#24845a' },
      { axisValue: '2026-10-22T10:00:00Z', seriesName: '失败', value: 0, color: '#c34444' },
    ])
    expect(html).toContain('失败')
    expect(html).toContain('>0<')
  })

  it('flips tooltip to the left of rightmost bars so it never overflows the chart edge', () => {
    const tooltip = chartTooltip(palette, value => `${value}`, 'shadow', undefined, { compact: true })
    const leftSide = tooltip.position([80, 100], null, null, null, { contentSize: [200, 140], viewSize: [640, 260] })
    expect(leftSide[0]).toBe(94)
    const rightSide = tooltip.position([610, 100], null, null, null, { contentSize: [200, 140], viewSize: [640, 260] })
    expect(rightSide[0]).toBe(396)
    expect(rightSide[0] + 200).toBeLessThanOrEqual(632)
  })
})
