import { describe, expect, it } from 'vitest'
import type { PluginFamily } from '../src/features/plugins/plugin-families'
import { DEFAULT_PLUGIN_SOURCE_URL } from '../src/features/plugins/plugin-source-data'
import type { PluginSource } from '../src/features/plugins/plugin-source-data'
import { comparePluginVersions, partitionPluginSourceEntries, pluginVersionStatus } from '../src/features/plugins/plugin-version-status'
import type { ProtocolPluginRecord } from '../src/features/plugins/protocol-plugin-data'

function family(versions: string[]): PluginFamily {
  return {
    key: 'media2api/openai-images', name: 'OpenAI Images', category: 'official', author: 'Media2API',
    entries: versions.map(version => ({
      package_id: 'openai-images',
      manifest: { key: { kind: 'provider', id: 'openai-images', version }, lifecycle: 'published' },
    } as PluginFamily['entries'][number])),
  }
}

function source(versions: string[]): PluginSource[] {
  return [{ url: DEFAULT_PLUGIN_SOURCE_URL, entries: versions.map(version => ({ id: 'openai-images', version })), imports: [] } as unknown as PluginSource]
}

describe('protocol plugin version status', () => {
  it('compares semantic versions and prereleases correctly', () => {
    expect(comparePluginVersions('1.10.0', '1.9.9')).toBeGreaterThan(0)
    expect(comparePluginVersions('1.2.0', '1.2.0-rc.1')).toBeGreaterThan(0)
    expect(comparePluginVersions('1.2.0-rc.2', '1.2.0-rc.10')).toBeLessThan(0)
  })

  it('orders prerelease identifiers by ASCII rather than the current locale', () => {
    expect(comparePluginVersions('1.0.0-Z', '1.0.0-a')).toBeLessThan(0)
    expect(comparePluginVersions('1.0.0-a-b', '1.0.0-aB')).toBeLessThan(0)
    expect(comparePluginVersions('1.0.0-a', '1.0.0-Z')).toBeGreaterThan(0)
    expect(pluginVersionStatus(family(['1.0.0-Z']), source(['1.0.0-a']))).toEqual({
      current: '1.0.0-Z', available: '1.0.0-a', updateAvailable: true,
    })
    expect(pluginVersionStatus(family(['1.0.0-a']), source(['1.0.0-Z']))).toEqual({
      current: '1.0.0-a', updateAvailable: false,
    })
  })

  it('shows the latest published local version and flags a newer checked release', () => {
    expect(pluginVersionStatus(family(['1.0.0', '1.1.0']), source(['1.0.1', '1.2.0']))).toEqual({
      current: '1.1.0', available: '1.2.0', updateAvailable: true,
    })
  })

  it('does not mark equal, older, or non-semver releases as updates', () => {
    expect(pluginVersionStatus(family(['1.2.0']), source(['1.2.0']))).toEqual({ current: '1.2.0', updateAvailable: false })
    expect(pluginVersionStatus(family(['1.2.0']), source(['1.1.0']))).toEqual({ current: '1.2.0', updateAvailable: false })
    expect(pluginVersionStatus(family(['dev-build']), source(['2.0.0']))).toEqual({ current: 'dev-build', updateAvailable: false })
  })

  it('ignores an unrelated source that happens to reuse the same plugin ID', () => {
    const unrelated = [{ url: 'https://raw.githubusercontent.com/other/repo/main/index.json', entries: [{ id: 'openai-images', version: '9.0.0' }], imports: [] } as unknown as PluginSource]
    expect(pluginVersionStatus(family(['1.0.0']), unrelated)).toEqual({ current: '1.0.0', updateAvailable: false })
  })

  it('collapses superseded historical versions without flagging false executor errors', () => {
    const entries = [
      { id: 'gemini-images', name: 'Gemini Images', version: '1.0.0', url: 'https://raw.githubusercontent.com/yukkcat/media2api/main/plugins/releases/gemini-images-1.0.0.json', sha256: 'a'.repeat(64) },
      { id: 'gemini-images', name: 'Gemini Images', version: '1.0.1', url: 'https://raw.githubusercontent.com/yukkcat/media2api/main/plugins/releases/gemini-images-1.0.1.json', sha256: 'b'.repeat(64) },
      { id: 'gemini-images', name: 'Gemini Images', version: '1.1.0', url: 'https://raw.githubusercontent.com/yukkcat/media2api/main/plugins/releases/gemini-images-1.1.0.json', sha256: 'c'.repeat(64) },
      { id: 'openai-images', name: 'OpenAI Images', version: '1.1.0', url: 'https://raw.githubusercontent.com/yukkcat/media2api/main/plugins/releases/openai-images-1.1.0.json', sha256: 'd'.repeat(64) },
      { id: 'openai-images', name: 'OpenAI Images', version: '1.2.0', url: 'https://raw.githubusercontent.com/yukkcat/media2api/main/plugins/releases/openai-images-1.2.0.json', sha256: 'e'.repeat(64) },
    ]
    const installed = [
      { id: 'gemini-images', version: '1.0.0', status: 'PUBLISHED', executor_available: false },
      { id: 'gemini-images', version: '1.0.1', status: 'PUBLISHED', executor_available: false },
      { id: 'gemini-images', version: '1.1.0', status: 'PUBLISHED', executor_available: true },
      { id: 'openai-images', version: '1.1.0', status: 'PUBLISHED', executor_available: true },
    ] as unknown as ProtocolPluginRecord[]

    const result = partitionPluginSourceEntries(entries, [], installed)
    expect(result.primary.map(item => `${item.entry.id}@${item.entry.version}`)).toEqual([
      'gemini-images@1.1.0',
      'openai-images@1.2.0',
    ])
    expect(result.updatable.map(item => `${item.entry.id}@${item.entry.version}`)).toEqual([
      'openai-images@1.2.0',
    ])
    expect(result.historical.map(item => ({ key: `${item.entry.id}@${item.entry.version}`, supersededBy: item.supersededBy }))).toEqual([
      { key: 'gemini-images@1.0.0', supersededBy: '1.1.0' },
      { key: 'gemini-images@1.0.1', supersededBy: '1.1.0' },
      { key: 'openai-images@1.1.0', supersededBy: undefined },
    ])
  })
})
