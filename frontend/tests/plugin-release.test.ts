import { readFileSync } from 'node:fs'
import { describe, expect, it } from 'vitest'
import { readPluginRelease } from '../src/features/plugins/plugin-release-data'
import { pluginJSON, starterClient, starterProvider } from '../src/features/plugins/protocol-plugin-data'

const revision = `plugin-${'a'.repeat(64)}`
const release = () => ({ source_url: 'https://raw.githubusercontent.com/o/r/main/plugin.json', sha256: 'b'.repeat(64), plugin: {
  id: 'my-images', name: 'My Images', author: 'test', version: '1.0.0', description: '',
  client_definition: { ...starterClient, revision }, provider_definition: { ...starterProvider, revision },
} })
const documentation = { schema_version: 'v1' as const, summary: 'Image guide', audience: 'Callers', overview: [], models: [], operations: [], examples: [] }
const officialPackages = (JSON.parse(readFileSync(new URL('../../plugins/index.json', import.meta.url), 'utf8')) as { plugins: { id: string; version: string; url: string; sha256: string }[] }).plugins
describe('GitHub plugin preview', () => {
  it.each(officialPackages)('accepts the actual bundled package $id@$version with its directional documentation', entry => {
    const plugin = JSON.parse(readFileSync(new URL('../../plugins/releases/' + entry.id + '-' + entry.version + '.json', import.meta.url), 'utf8'))
    const parsed = readPluginRelease({ source_url: entry.url, sha256: entry.sha256, plugin }).plugin
    expect(parsed).toMatchObject({ id: entry.id, version: entry.version })
    expect(pluginJSON(parsed.client_documentation)).toEqual(pluginJSON(plugin.client_documentation))
    expect(pluginJSON(parsed.provider_documentation)).toEqual(pluginJSON(plugin.provider_documentation))
  })
  it('projects only the validated exact release', () => {
    const input = { ...release(), arbitrary: 'discard', plugin: { ...release().plugin, unexpected: true } }
    expect(pluginJSON(readPluginRelease(input))).toEqual(pluginJSON(release()))
  })
  it('keeps package documentation with the imported plugin version', () => {
    const client_documentation = { ...documentation, summary: 'Platform guide' }
    const provider_documentation = { ...documentation, summary: 'Upstream guide' }
    const client_definition = { revision, executor: { id: 'openai-images', version: '1.0.0' } }
    const provider_definition = { revision, executor: { id: 'openai-images', version: '1.0.0' } }
    expect(readPluginRelease({ ...release(), plugin: { ...release().plugin, client_definition, provider_definition, documentation, client_documentation, provider_documentation } }).plugin).toMatchObject({ client_definition, provider_definition, documentation, client_documentation, provider_documentation })
  })
  it.each([
    null, {}, { ...release(), sha256: 'bad' }, { ...release(), source_url: 'https://github.com.evil.test/p.json' },
    { ...release(), source_url: 'https://raw.githubusercontent.com/o/r/main/p.json?token=secret' },
    { ...release(), source_url: 'https://user:pass@raw.githubusercontent.com/o/r/main/p.json' },
    { ...release(), source_url: 'https://raw.githubusercontent.com:443/o/r/main/p.json' },
    { ...release(), plugin: { ...release().plugin, version: 'latest' } },
    { ...release(), plugin: { ...release().plugin, client_definition: { revision, executor: { id: 'openai-images', version: '1.0.0' } } } },
    { ...release(), plugin: { ...release().plugin, client_documentation: { ...documentation, schema_version: 'unknown' } } },
    { ...release(), plugin: { ...release().plugin, provider_definition: { ...starterProvider, revision: 'different' } } },
  ])('rejects malformed or inconsistent previews', value => { expect(() => readPluginRelease(value)).toThrow('校验结果不完整') })
})
