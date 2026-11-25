import { expect, test, type Page, type Route } from '@playwright/test'

const intervalMs = 1_000
const clockStart = new Date('2026-10-28T12:00:00.000Z')

// Use the real React Query observer and production visibility/polling policy.
// Only the response and clock are controlled; there is no harness polling loop.
const harness = `<!doctype html><html><body><div id="root"></div>
<script type="module">
  import React from '/node_modules/.vite/deps/react.js'
  import ReactDOMClient from '/node_modules/.vite/deps/react-dom_client.js'
  import { QueryClient, QueryClientProvider, useQuery } from '/node_modules/.vite/deps/@tanstack_react-query.js'
  import { useVisibleRefetchInterval } from '/src/shared/query-policy.ts'
  import { overviewLiveQueryPolicy } from '/src/features/overview/query-policy.ts'

  window.refreshProbe = { starts: [], ends: [], aborted: [], active: 0, maxConcurrent: 0 }
  const client = new QueryClient()
  function Harness() {
    const interval = useVisibleRefetchInterval(${intervalMs})
    const query = useQuery({
      ...overviewLiveQueryPolicy,
      queryKey: ['overview-refresh-fixture'],
      staleTime: 60 * 60_000,
      refetchInterval: interval,
      queryFn: async ({ signal }) => {
        const probe = window.refreshProbe
        const index = probe.starts.length
        probe.starts.push(Date.now())
        probe.active += 1
        probe.maxConcurrent = Math.max(probe.maxConcurrent, probe.active)
        signal.addEventListener('abort', () => probe.aborted.push(index), { once: true })
        try {
          const response = await fetch('/__tests__/overview-refresh.json', { signal })
          return await response.json()
        } finally {
          probe.active -= 1
          probe.ends.push(Date.now())
        }
      },
    })
    return React.createElement(React.Fragment, null,
      React.createElement('output', { 'aria-label': 'Latest snapshot' }, query.data ? String(query.data.value) : 'Loading'),
      React.createElement('output', { 'aria-label': 'Fetching' }, String(query.isFetching)),
      React.createElement('button', { onClick: () => {
        void query.refetch({ cancelRefetch: false })
        void query.refetch({ cancelRefetch: false })
      } }, 'Refresh twice'),
    )
  }
  ReactDOMClient.createRoot(document.getElementById('root')).render(
    React.createElement(QueryClientProvider, { client }, React.createElement(Harness)),
  )
</script></body></html>`

type Probe = { starts: number[]; ends: number[]; aborted: number[]; active: number; maxConcurrent: number }

function probe(page: Page) {
  return page.evaluate(() => (window as unknown as { refreshProbe: Probe }).refreshProbe)
}

async function mount(page: Page) {
  const requests: Route[] = []
  await page.clock.install({ time: clockStart })
  await page.clock.pauseAt(new Date(clockStart.getTime() + 1_000))
  await page.route('**/__tests__/overview-refresh.html', route => route.fulfill({ contentType: 'text/html', body: harness }))
  await page.route('**/__tests__/overview-refresh.json', route => { requests.push(route) })
  await page.goto('/__tests__/overview-refresh.html')
  await expect.poll(() => requests.length).toBe(1)
  return requests
}

async function complete(page: Page, requests: Route[], index: number, value: number) {
  await requests[index].fulfill({ json: { value } })
  await expect.poll(async () => (await probe(page)).active).toBe(0)
  // React Query batches observer notifications using a zero-delay timeout.
  await page.clock.runFor(1)
  await expect(page.getByLabel('Latest snapshot')).toHaveText(String(value))
  await expect(page.getByLabel('Fetching', { exact: true })).toHaveText('false')
}

test('a slow poll never overlaps and the next poll waits a full interval after completion', async ({ page }) => {
  const requests = await mount(page)
  await complete(page, requests, 0, 1)
  await page.clock.runFor(intervalMs)
  await expect.poll(() => requests.length).toBe(2)
  await expect(page.getByLabel('Latest snapshot')).toHaveText('1')
  await expect(page.getByLabel('Fetching', { exact: true })).toHaveText('true')

  await page.clock.runFor(3_500)
  expect(requests).toHaveLength(2)
  expect(await probe(page)).toMatchObject({ active: 1, maxConcurrent: 1, aborted: [] })
  await complete(page, requests, 1, 2)

  const completedAt = (await probe(page)).ends.at(-1)!
  const now = await page.evaluate(() => Date.now())
  await page.clock.runFor(intervalMs - (now - completedAt) - 1)
  expect(requests).toHaveLength(2)
  await page.clock.runFor(1)
  await expect.poll(() => requests.length).toBe(3)
  expect((await probe(page)).starts[2] - completedAt).toBe(intervalMs)
  await complete(page, requests, 2, 3)
})

test('repeated manual refreshes reuse the request and keep the last snapshot visible', async ({ page }) => {
  const requests = await mount(page)
  await complete(page, requests, 0, 4)
  await page.getByRole('button', { name: 'Refresh twice' }).click()
  await expect.poll(() => requests.length).toBe(2)
  await page.clock.runFor(1)
  await page.getByRole('button', { name: 'Refresh twice' }).click()
  await expect(page.getByLabel('Latest snapshot')).toHaveText('4')
  await expect(page.getByLabel('Fetching', { exact: true })).toHaveText('true')
  expect(requests).toHaveLength(2)
  expect(await probe(page)).toMatchObject({ active: 1, maxConcurrent: 1, aborted: [] })
  await complete(page, requests, 1, 5)
})

test('simulated Page Visibility API events pause polling and immediately refresh fresh data when visible', async ({ page }) => {
  const requests = await mount(page)
  await complete(page, requests, 0, 7)
  // Headless Chromium keeps documents visible when switching tabs or minimizing.
  // Explicitly simulate the platform API; production subscriptions, React hook,
  // QueryClient focus handling, and network requests remain real. This does not
  // claim to cover OS/browser background-tab lifecycle behavior.
  await page.evaluate(() => {
    Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => 'hidden' })
    document.dispatchEvent(new Event('visibilitychange', { bubbles: true }))
  })
  await page.clock.runFor(10 * intervalMs)
  expect(requests).toHaveLength(1)
  await expect(page.getByLabel('Latest snapshot')).toHaveText('7')

  const visibleAt = await page.evaluate(() => {
    Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => 'visible' })
    document.dispatchEvent(new Event('visibilitychange', { bubbles: true }))
    return Date.now()
  })
  await expect.poll(() => requests.length).toBe(2)
  expect((await probe(page)).starts[1]).toBe(visibleAt)
  await complete(page, requests, 1, 8)
})
