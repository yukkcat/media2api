import { afterEach, describe, expect, it, vi } from 'vitest'
import { createUUID } from '../src/shared/domain/uuid'

afterEach(() => vi.unstubAllGlobals())

describe('createUUID', () => {
  it('uses the native implementation when available', () => {
    const uuid = 'f47ac10b-58cc-4372-a567-0e02b2c3d479'
    vi.stubGlobal('crypto', { randomUUID: () => uuid })
    expect(createUUID()).toBe(uuid)
  })

  it('generates a UUID v4 when randomUUID is unavailable', () => {
    vi.stubGlobal('crypto', {
      getRandomValues: (bytes: Uint8Array) => {
        bytes.fill(0)
        return bytes
      },
    })
    expect(createUUID()).toBe('00000000-0000-4000-8000-000000000000')
  })

  it('preserves random bits while setting the version and variant', () => {
    vi.stubGlobal('crypto', {
      getRandomValues: (bytes: Uint8Array) => {
        bytes.fill(0xff)
        return bytes
      },
    })
    expect(createUUID()).toBe('ffffffff-ffff-4fff-bfff-ffffffffffff')
  })

  it('reports an unsupported browser when secure randomness is unavailable', () => {
    vi.stubGlobal('crypto', undefined)
    expect(() => createUUID()).toThrow('浏览器不支持安全随机数')
  })
})
