import { describe, expect, it } from 'vitest'
import { appendChannelOrder, moveChannelOrder, readChannelOrder } from '../src/features/channels/channel-order'

const a = 'chn_01ARZ3NDEKTSV4RRFFQ69G5FAX'
const b = 'chn_01ARZ3NDEKTSV4RRFFQ69G5FAY'
const c = 'chn_01ARZ3NDEKTSV4RRFFQ69G5FAZ'

describe('channel display order', () => {
  it('ignores broken storage and keeps only unique channel identities', () => {
    expect(readChannelOrder('broken')).toEqual([])
    expect(readChannelOrder('{}')).toEqual([])
    expect(readChannelOrder(JSON.stringify([b, 7, a, b, 'secret']))).toEqual([b, a])
  })
  it('preserves unloaded positions and appends newly discovered channels', () => {
    expect(appendChannelOrder([b, a], [a])).toEqual([b, a])
    expect(appendChannelOrder([b, a], [c, a, b])).toEqual([b, a, c])
  })
  it('moves around a target while preserving every other relative position', () => {
    const order = [a, b, c]
    expect(moveChannelOrder(order, c, a, 'before')).toEqual([c, a, b])
    expect(moveChannelOrder(order, a, c, 'after')).toEqual([b, c, a])
    expect(order).toEqual([a, b, c])
  })
  it('ignores stale or unchanged drop targets', () => {
    const order = [a, b]
    expect(moveChannelOrder(order, c, a, 'before')).toBe(order)
    expect(moveChannelOrder(order, a, c, 'before')).toBe(order)
    expect(moveChannelOrder(order, a, a, 'after')).toBe(order)
    expect(moveChannelOrder(order, a, b, 'before')).toBe(order)
  })
})
