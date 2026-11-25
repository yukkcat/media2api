import { expect, test, type Page } from '@playwright/test'

const initialColor = '#3366cc'
const alternateColor = '#a34a31'
const clockStart = new Date('2026-10-25T12:00:00Z')

// Exercise the real wrapper without authentication, polling or dashboard data.
// The harness is served by this route only; application code still comes from
// Vite. Its standard optimized dependency URLs share React with the TSX module.
const harness = `<!doctype html>
<html data-theme="light"><head><meta name="viewport" content="width=device-width, initial-scale=1">
<style>
  :root { --m2-ink: #202020; --m2-muted: #666666; --m2-border: #dddddd; --m2-border-strong: #bbbbbb; --m2-surface-raised: #ffffff; --m2-positive: #008844; --m2-danger: #cc3333; --m2-accent: ${initialColor}; }
  :root[data-theme="dark"] { --m2-accent: ${alternateColor}; }
  body { margin: 16px; font-family: sans-serif; }
  #root { max-width: 480px; }
</style></head><body><div id="root"></div>
<script type="module">
  import React from '/node_modules/.vite/deps/react.js'
  import ReactDOMClient from '/node_modules/.vite/deps/react-dom_client.js'
  import RefreshRuntime from '/@react-refresh'

  RefreshRuntime.injectIntoGlobalHook(window)
  window.$RefreshReg$ = () => {}
  window.$RefreshSig$ = () => type => type
  window.__vite_plugin_react_preamble_installed__ = true
  const { default: EChart } = await import('/src/shared/components/echart.tsx')
  const { getInstanceByDom } = await import('/node_modules/.vite/deps/echarts_core.js')

  function Harness() {
    const [value, setValue] = React.useState(2)
    const option = React.useCallback(palette => ({
      grid: { left: 20, right: 20, top: 20, bottom: 20 },
      xAxis: { type: 'category', data: ['Sample'], show: false },
      yAxis: { type: 'value', min: 0, max: 10, show: false },
      series: [{ id: 'sample', name: 'Sample', type: 'bar', barWidth: 40, data: [{ name: 'sample-bucket', value }], itemStyle: { color: palette.accent } }],
    }), [value])
    // Child effects have applied the option before this observable marker.
    React.useEffect(() => { document.body.dataset.renderedValue = String(value) }, [value])
    return React.createElement(React.Fragment, null,
      React.createElement(EChart, { label: 'Animation fixture', option, height: 240 }),
      React.createElement('button', { onClick: () => setValue(8) }, 'Update value'),
      React.createElement('button', { onClick: () => { document.documentElement.dataset.theme = 'dark' } }, 'Change theme'),
    )
  }
  const initialSeries = [
    { id: 'alpha', name: 'Alpha', value: 2, color: '#338844' },
    { id: 'beta', name: 'Beta', value: 4, color: '#cc7744' },
  ]
  function MergeHarness() {
    const [series, setSeries] = React.useState(initialSeries)
    const option = React.useCallback(() => ({
      legend: { data: series.map(item => item.name), top: 0 },
      grid: { left: 20, right: 20, top: 40, bottom: 20 },
      xAxis: { type: 'category', data: ['Sample'], show: false },
      yAxis: { type: 'value', min: 0, max: 10, show: false },
      series: series.map(item => ({
        id: item.id, name: item.name, type: 'bar', barWidth: 40,
        data: [{ name: 'sample-bucket', value: item.value }], itemStyle: { color: item.color },
      })),
    }), [series])
    const chart = () => getInstanceByDom(document.querySelector('[aria-label="Merge fixture"]'))
    // Only inspect the documented public API, never ECharts internals.
    window.readMergeState = () => {
      const current = chart().getOption()
      return {
        series: current.series.filter(Boolean).map(item => ({ id: item.id, name: item.name, value: item.data[0].value })),
        selected: current.legend[0].selected,
      }
    }
    React.useEffect(() => { document.body.dataset.renderedSeries = series.map(item => item.id + ':' + item.value).join(',') }, [series])
    return React.createElement(React.Fragment, null,
      React.createElement(EChart, { label: 'Merge fixture', option, height: 240 }),
      React.createElement('button', { onClick: () => chart().dispatchAction({ type: 'legendToggleSelect', name: 'Alpha' }) }, 'Hide Alpha'),
      React.createElement('button', { onClick: () => setSeries([{ ...initialSeries[1], value: 6 }, { ...initialSeries[0], value: 3 }]) }, 'Reorder and update'),
      React.createElement('button', { onClick: () => setSeries([{ ...initialSeries[0], value: 5 }]) }, 'Remove Beta'),
      React.createElement('button', { onClick: () => setSeries([]) }, 'Remove all'),
      React.createElement('button', { onClick: () => { document.documentElement.dataset.theme = 'dark' } }, 'Change theme'),
    )
  }
  ReactDOMClient.createRoot(document.getElementById('root')).render(React.createElement(location.search === '?merge' ? MergeHarness : Harness))
</script></body></html>`

function bar(page: Page) {
  // Select the fixture's visible series color, never ECharts private IDs/state.
  return page.getByRole('img', { name: 'Animation fixture', exact: true })
    .locator(`svg path[fill="${initialColor}"], svg path[fill="${alternateColor}"]`)
}

async function barHeight(page: Page) {
  return bar(page).evaluate(element => (element as SVGGraphicsElement).getBBox().height)
}

async function mountChart(page: Page, reducedMotion: 'reduce' | 'no-preference' = 'no-preference', settle = true) {
  await page.emulateMedia({ reducedMotion })
  await page.clock.install({ time: clockStart })
  await page.clock.pauseAt(new Date(clockStart.getTime() + 1_000))
  await page.route('**/__tests__/echart.html', route => route.fulfill({ contentType: 'text/html', body: harness }))
  await page.goto('/__tests__/echart.html')
  await expect(page.locator('body')).toHaveAttribute('data-rendered-value', '2')
  await expect(bar(page)).toHaveCount(1)
  if (settle) {
    await page.clock.runFor(400)
    // A 200px plot with a fixed 0..10 axis renders value 2 at 40px.
    expect(await barHeight(page)).toBeCloseTo(40, 0)
  }
}

async function updateValue(page: Page) {
  // dispatchEvent avoids actionability's animation-frame waits on a paused clock.
  await page.getByRole('button', { name: 'Update value', exact: true }).dispatchEvent('click')
  await expect(page.locator('body')).toHaveAttribute('data-rendered-value', '8')
}

test('SVG 首绘经过中间帧而不被初次尺寸通知中断', async ({ page }) => {
  await mountChart(page, 'no-preference', false)
  await page.clock.runFor(64)
  const firstFrame = await barHeight(page)
  await page.clock.runFor(64)
  const secondFrame = await barHeight(page)
  await page.clock.runFor(400)

  expect(firstFrame).toBeGreaterThan(0)
  expect(firstFrame).toBeLessThan(40)
  expect(secondFrame).toBeGreaterThan(firstFrame)
  expect(secondFrame).toBeLessThan(40)
  expect(await barHeight(page)).toBeCloseTo(40, 0)
})

test('SVG 数据更新经过中间帧并稳定在新值', async ({ page }) => {
  await mountChart(page)
  await updateValue(page)

  await page.clock.runFor(64)
  const firstFrame = await barHeight(page)
  await page.clock.runFor(64)
  const secondFrame = await barHeight(page)
  await page.clock.runFor(400)
  const finalHeight = await barHeight(page)

  expect(firstFrame).toBeGreaterThan(40)
  expect(firstFrame).toBeLessThan(finalHeight)
  expect(secondFrame).toBeGreaterThan(firstFrame)
  expect(secondFrame).toBeLessThan(finalHeight)
  expect(finalHeight).toBeCloseTo(160, 0)
  await page.clock.runFor(320)
  expect(await barHeight(page)).toBeCloseTo(finalHeight, 2)
})

test('减少动态效果时 SVG 数据更新立即达到终值', async ({ page }) => {
  await mountChart(page, 'reduce')
  await updateValue(page)

  // Read before advancing a single animation frame: the bar must already be final.
  expect(await barHeight(page)).toBeCloseTo(160, 0)
  await page.clock.runFor(400)
  expect(await barHeight(page)).toBeCloseTo(160, 0)
})

test('主题换色时 SVG 柱高保持稳定而不重播数据动画', async ({ page }) => {
  await mountChart(page)
  await updateValue(page)
  await page.clock.runFor(400)
  const finalHeight = await barHeight(page)
  expect(finalHeight).toBeCloseTo(160, 0)

  await page.getByRole('button', { name: 'Change theme', exact: true }).dispatchEvent('click')
  await expect(bar(page)).toHaveAttribute('fill', alternateColor)
  expect(await barHeight(page)).toBeCloseTo(finalHeight, 2)
  for (const elapsed of [32, 64, 240]) {
    await page.clock.runFor(elapsed)
    expect(await barHeight(page)).toBeCloseTo(finalHeight, 2)
  }
})

type MergeState = { series: { id: string; name: string; value: number }[]; selected: Record<string, boolean> }

async function mergeState(page: Page) {
  return page.evaluate(() => (window as unknown as { readMergeState: () => MergeState }).readMergeState())
}

async function mountMergeChart(page: Page) {
  await page.emulateMedia({ reducedMotion: 'no-preference' })
  await page.clock.install({ time: clockStart })
  await page.clock.pauseAt(new Date(clockStart.getTime() + 1_000))
  await page.route('**/__tests__/echart.html?merge', route => route.fulfill({ contentType: 'text/html', body: harness }))
  await page.goto('/__tests__/echart.html?merge')
  await expect(page.locator('body')).toHaveAttribute('data-rendered-series', 'alpha:2,beta:4')
  await page.clock.runFor(400)
}

async function mergeBarHeight(page: Page, color: string) {
  return page.getByRole('img', { name: 'Merge fixture', exact: true }).locator(`svg path[fill="${color}"]`).evaluateAll(elements =>
    Math.max(0, ...elements.map(element => (element as SVGGraphicsElement).getBBox().height)))
}

test('系列重排按稳定 ID 延续数值动画', async ({ page }) => {
  await mountMergeChart(page)
  expect(await mergeBarHeight(page, '#cc7744')).toBeCloseTo(72, 0)
  await page.getByRole('button', { name: 'Reorder and update', exact: true }).dispatchEvent('click')
  await expect(page.locator('body')).toHaveAttribute('data-rendered-series', 'beta:6,alpha:3')

  await page.clock.runFor(64)
  const intermediateHeight = await mergeBarHeight(page, '#cc7744')
  expect(intermediateHeight).toBeGreaterThan(72)
  expect(intermediateHeight).toBeLessThan(108)
  await page.clock.runFor(400)
  expect(await mergeBarHeight(page, '#cc7744')).toBeCloseTo(108, 0)
  expect((await mergeState(page)).series).toEqual(expect.arrayContaining([
    { id: 'alpha', name: 'Alpha', value: 3 },
    { id: 'beta', name: 'Beta', value: 6 },
  ]))
})

test('数据和主题更新保留图例选择并清理消失系列', async ({ page }) => {
  await mountMergeChart(page)
  await page.getByRole('button', { name: 'Hide Alpha', exact: true }).dispatchEvent('click')
  expect((await mergeState(page)).selected.Alpha).toBe(false)
  await page.getByRole('button', { name: 'Reorder and update', exact: true }).dispatchEvent('click')
  await expect(page.locator('body')).toHaveAttribute('data-rendered-series', 'beta:6,alpha:3')
  expect((await mergeState(page)).selected.Alpha).toBe(false)

  await page.getByRole('button', { name: 'Change theme', exact: true }).dispatchEvent('click')
  await expect(page.locator('html')).toHaveAttribute('data-theme', 'dark')
  expect((await mergeState(page)).selected.Alpha).toBe(false)

  await page.getByRole('button', { name: 'Remove Beta', exact: true }).dispatchEvent('click')
  await expect(page.locator('body')).toHaveAttribute('data-rendered-series', 'alpha:5')
  await page.clock.runFor(400)
  expect((await mergeState(page)).series).toEqual([{ id: 'alpha', name: 'Alpha', value: 5 }])
  expect((await mergeState(page)).selected.Alpha).toBe(false)
  expect(await mergeBarHeight(page, '#cc7744')).toBe(0)

  await page.getByRole('button', { name: 'Remove all', exact: true }).dispatchEvent('click')
  await expect(page.locator('body')).toHaveAttribute('data-rendered-series', '')
  await page.clock.runFor(400)
  expect((await mergeState(page)).series).toEqual([])
})
