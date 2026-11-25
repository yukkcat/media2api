import { afterEach, describe, expect, it } from 'vitest'
import { keepPreviousDataWithinScope, visibleRefetchInterval } from '../src/shared/query-policy'

const originalDocument = globalThis.document

afterEach(() => {
  Object.defineProperty(globalThis, 'document', { configurable: true, value: originalDocument })
})

function setVisibility(state: 'visible' | 'hidden') {
  Object.defineProperty(globalThis, 'document', { configurable: true, value: { visibilityState: state } })
}

describe('visibleRefetchInterval', () => {
  it('disables the interval while the document is hidden', () => {
    setVisibility('hidden')
    expect(visibleRefetchInterval(5_000)(undefined as never)).toBe(false)
  })

  it('returns the interval for a visible document', () => {
    setVisibility('visible')
    expect(visibleRefetchInterval(5_000)({ state: { data: undefined, fetchStatus: 'idle' } } as never)).toBe(5_000)
  })

  it('waits for an in-flight or paused request before scheduling the next interval', () => {
    setVisibility('visible')
    const interval = visibleRefetchInterval(5_000)
    expect(interval({ state: { data: 'cached', fetchStatus: 'fetching' } } as never)).toBe(false)
    expect(interval({ state: { data: 'cached', fetchStatus: 'paused' } } as never)).toBe(false)
    expect(interval({ state: { data: 'cached', fetchStatus: 'idle' } } as never)).toBe(5_000)
  })

  it('leaves fixed historical queries without a polling interval', () => {
    setVisibility('visible')
    expect(visibleRefetchInterval(false)({ state: { data: undefined, fetchStatus: 'idle' } } as never)).toBe(false)
  })

  it('supports stopping polling when query data reaches a terminal state', () => {
    setVisibility('visible')
    const interval = visibleRefetchInterval(5_000, query => query.state.data === 'active')
    expect(interval({ state: { data: 'active', fetchStatus: 'idle' } } as never)).toBe(5_000)
    expect(interval({ state: { data: 'done', fetchStatus: 'idle' } } as never)).toBe(false)
  })
})

describe('keepPreviousDataWithinScope', () => {
  const oldData = { value: 'previous query result' }

  it('keeps data for filter or range changes within the same identity scope', () => {
    const keep = keepPreviousDataWithinScope(['overview-resources', 3, 'ten_abc'])
    expect(keep(oldData, { queryKey: ['overview-resources', 3, 'ten_abc', 'last-7-days'] })).toBe(oldData)
  })

  it('drops data when the session or tenant changes', () => {
    const keep = keepPreviousDataWithinScope(['overview-resources', 4, 'ten_xyz'])
    expect(keep(oldData, { queryKey: ['overview-resources', 3, 'ten_xyz', '24-hours'] })).toBeUndefined()
    expect(keep(oldData, { queryKey: ['overview-resources', 4, 'ten_abc', '24-hours'] })).toBeUndefined()
  })

  it('does not fabricate placeholder data without a prior query', () => {
    const keep = keepPreviousDataWithinScope(['usage-jobs', 2, 'ten_abc'])
    expect(keep(undefined, undefined)).toBeUndefined()
  })
})
