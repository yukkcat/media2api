import { describe, expect, it } from 'vitest'
import { readPluginSource, readPluginSources } from '../src/features/plugins/plugin-source-data'
import { operatorInt64 } from '../src/shared/api/transport'

const entry = { id: 'my-images', name: 'My Images', version: '1.0.0', url: 'https://raw.githubusercontent.com/o/r/main/plugin.json', sha256: 'c'.repeat(64) }
const source = () => ({ id: 'a'.repeat(64), name: 'My plugins', url: 'https://raw.githubusercontent.com/o/r/main/index.json', sha256: 'b'.repeat(64), version: '9007199254740993', checked_at: '2026-10-29T10:00:00Z', entries: [{ ...entry }], imports: [{ plugin_id: entry.id, version: entry.version, source_url: entry.url, sha256: entry.sha256, imported_at: '2026-10-29T10:00:00Z' }] })

describe('persistent plugin sources', () => {
  it('keeps exact source revision and validated provenance', () => {
    const result = readPluginSources({ data: [source()] })
    expect(result).toHaveLength(1)
    expect(operatorInt64(result[0].version).value).toBe('9007199254740993')
    expect(result[0].imports[0].sha256).toBe(entry.sha256)
  })
  it.each([
    null, {}, { ...source(), id: 'bad' }, { ...source(), version: 0 }, { ...source(), checked_at: 0 },
    { ...source(), entries: [entry, entry] }, { ...source(), entries: [{ ...entry, version: 'latest' }] },
    { ...source(), entries: [{ ...entry, url: 'https://raw.githubusercontent.com/o/other/main/plugin.json' }] },
    { ...source(), url: source().url + '?token=secret' }, { ...source(), url: 'https://user:pass@raw.githubusercontent.com/o/r/main/index.json' },
    { ...source(), imports: [{ ...source().imports[0], sha256: 'bad' }] }, { ...source(), imports: [{ ...source().imports[0], imported_at: null }] },
    { ...source(), imports: [source().imports[0], source().imports[0]] },
  ])('rejects an inconsistent response', value => { expect(() => readPluginSource(value)).toThrow('插件来源数据不完整') })
  it('flags uncertain write outcomes and duplicate sources', () => {
    expect(() => readPluginSource({}, true)).toThrow('插件来源写入结果需要核实')
    expect(() => readPluginSources({ data: [source(), source()] })).toThrow('重复记录')
    expect(() => readPluginSources({ data: Array(33).fill(source()) })).toThrow('列表不完整')
  })
})
