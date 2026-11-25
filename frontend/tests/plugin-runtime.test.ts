import { describe, expect, it } from 'vitest'
import { inspectPluginPages } from '../src/shared/domain/plugin-catalog-pages'
import { readPluginRuntime } from '../src/features/plugins/plugin-runtime-data'
import type { PluginCatalogPage, PluginDescriptor } from '../src/shared/api/types'
import { OperatorError } from '../src/shared/api/transport'

const timestamp = '2026-10-15T09:00:00.123+08:00'
const node = { id: 'a'.repeat(32), host: 'worker-1', build: 'test-build', started_at: timestamp, last_seen_at: timestamp, liveness: 'online', state: 'loaded' }
const descriptor: PluginDescriptor = { manifest: { key: { kind: 'client', id: 'images', version: '1.0.0' }, name: 'Images', api_version: 'v1', schema_version: 'v1', capabilities: ['image.generate'], lifecycle: 'published' }, origin: 'builtin', routes: [] }
function page(id: string, next_after?: string): PluginCatalogPage {
  return { scope: 'operator_process', snapshot_id: 'snapshot-a', data: [{ ...descriptor, manifest: { ...descriptor.manifest, key: { ...descriptor.manifest.key, id } } }], ...(next_after ? { next_after } : {}) }
}

describe('plugin catalog pagination used by Key permissions', () => {
  it('allows a complete coherent snapshot and preserves pending pagination', () => {
    expect(inspectPluginPages([page('one', 'cursor-1')], [undefined])).toEqual({ error: null, nextAfter: 'cursor-1' })
    expect(inspectPluginPages([page('one', 'cursor-1'), page('two')], [undefined, 'cursor-1'])).toEqual({ error: null, nextAfter: undefined })
    expect(inspectPluginPages([], [])).toEqual({ error: null, nextAfter: undefined })
  })
  it('fails closed for repeated cursors, mixed snapshots, duplicate identities and broken page chains', () => {
    const cases: [PluginCatalogPage[], unknown[]][] = [
      [[page('one', 'cursor-1'), page('two', 'cursor-1')], [undefined, 'cursor-1']],
      [[page('one', 'cursor-1'), { ...page('two'), snapshot_id: 'snapshot-b' }], [undefined, 'cursor-1']],
      [[page('one', 'cursor-1'), page('one')], [undefined, 'cursor-1']],
      [[page('one'), page('two')], [undefined, undefined]],
      [[page('one', 'cursor-1'), page('two')], [undefined, 'wrong-cursor']],
      [[{ ...page('one', 'cursor-1'), data: [] }], [undefined]],
      [[page('one')], []],
      [[page('one')], [42]],
    ]
    for (const [pages, params] of cases) {
      const result = inspectPluginPages(pages, params)
      expect(result.error).toBeInstanceOf(OperatorError)
      expect(result.nextAfter).toBeUndefined()
    }
  })
  it('bounds pagination before requesting another page', () => {
    const pages = Array.from({ length: 128 }, (_, index) => page(String(index), `cursor-${index}`))
    expect(inspectPluginPages(pages, pages.map((_, index) => index ? `cursor-${index - 1}` : undefined)).error).toBeInstanceOf(OperatorError)
  })
})

describe('actual plugin runtime snapshots', () => {
  it('projects only public node fields, including template lifecycle state', () => {
    const template = { ...node, revision: 'plugin-one', checksum: 'b'.repeat(64), accepts_new: false }
    expect(readPluginRuntime({ observed_at: timestamp, nodes: [{ ...template, secret: 'SECRET_MARKER' }], private: 'SECRET_MARKER' })).toEqual({ observed_at: timestamp, nodes: [template] })
    expect(readPluginRuntime({ observed_at: timestamp, nodes: [] }).nodes).toEqual([])
  })
  it.each(['2026-02-30T01:00:00Z', '2026-10-15T24:00:00Z', '2026-10-15T01:00:00+08:60', '2026-10-15', 'invalid'])('rejects invalid timestamps: %s', value => {
    expect(() => readPluginRuntime({ observed_at: value, nodes: [node] })).toThrow(OperatorError)
    expect(() => readPluginRuntime({ observed_at: timestamp, nodes: [{ ...node, last_seen_at: value }] })).toThrow(OperatorError)
  })
  it('rejects malformed, duplicate or oversized node catalogs', () => {
    for (const nodes of [[node, node], Array.from({ length: 257 }, () => node), [{ ...node, state: 'maybe' }], [{ ...node, liveness: 'unknown' }], [{ ...node, id: 'bad' }], [{ ...node, revision: 'plugin-one' }], [{ ...node, checksum: 'b'.repeat(64) }], [{ ...node, accepts_new: 'false' }], [{ ...node, host: '' }]]) {
      expect(() => readPluginRuntime({ observed_at: timestamp, nodes })).toThrow(OperatorError)
    }
  })
})
