import { describe, expect, it } from 'vitest'
import { OperatorError } from '../src/shared/api/transport'
import { parsePluginDefinition, parsePluginDocumentation, readPluginDefinitions, pluginErrorMessage, pluginJSON, protocolPluginPath, readProtocolPlugin, readProtocolPlugins, validPluginIdentity } from '../src/features/plugins/protocol-plugin-data'

const revision = 'plugin-' + 'a'.repeat(64)
const createdAt = '2026-10-01T00:00:00.000Z'
const updatedAt = '2026-10-01T01:00:00.000Z'
const definition = { revision, mode: 'sync' }

function record(overrides: Record<string, unknown> = {}) {
  return {
    id: 'my-images', name: 'My Images', author: 'Media2API', description: 'A custom image protocol', version: '1.0.0',
    runtime_revision: revision, status: 'DRAFT', draft_version: '9007199254740993', client_definition: definition, provider_definition: definition,
    created_at: createdAt, updated_at: updatedAt, ...overrides,
  }
}

function invalid(read: () => unknown, outcomeUnknown = false) {
  expect(read).toThrow(OperatorError)
  try { read() } catch (error) {
    expect(error).toMatchObject({ code: 'invalid_response', outcomeUnknown })
    expect((error as Error).message).not.toContain('SECRET_MARKER')
  }
}

describe('protocol plugin identity and definitions', () => {
  it.each([
    ['my-images', '1.0.0'], ['a.b-c_1', '0.0.1-beta.2+build.4'],
  ])('accepts exact semver identity %s %s', (id, version) => expect(validPluginIdentity(id, version)).toBe(true))

  it.each([
    ['', '1.0.0'], ['Upper', '1.0.0'], ['my-images', 'v1.0.0'], ['my-images', '1.0'], ['my-images', '1.0.0-01'],
    ['my-images', '1.0.0+' + 'a'.repeat(65)], ['my/images', '1.0.0'],
  ])('rejects malformed identity %s %s', (id, version) => expect(validPluginIdentity(id, version)).toBe(false))

  it('accepts an object definition at the UTF-8 byte limit and rejects one byte over', () => {
    const exact = '{"x":"' + 'a'.repeat(65528) + '"}'
    expect(new TextEncoder().encode(exact).length).toBe(65536)
    expect(parsePluginDefinition(exact)).toMatchObject({ x: expect.any(String) })
    expect(() => parsePluginDefinition(exact.slice(0, -2) + 'a"}')).toThrow('64 KiB')
    expect(() => parsePluginDefinition('[]')).toThrow('JSON 对象')
    expect(() => parsePluginDefinition('{')).toThrow('JSON 无效')
  })

  it('serializes definitions without changing their JSON shape', () => {
    expect(JSON.parse(pluginJSON({ nested: true, list: [1, 2] }))).toEqual({ nested: true, list: [1, 2] })
  })

  it('validates plugin documentation as versioned package metadata', () => {
    const doc = { schema_version: 'v1', summary: 'Guide', audience: 'Callers', overview: [], models: [], operations: [], examples: [] }
    expect(parsePluginDocumentation(JSON.stringify(doc))).toEqual(doc)
    expect(() => parsePluginDocumentation('{')).toThrow('JSON 无效')
    expect(() => parsePluginDocumentation(JSON.stringify({ ...doc, schema_version: 'v2' }))).toThrow('需要包含')
  })

  it('validates paired executor references without requiring matching directional IDs', () => {
    const client = { revision, executor: { id: 'platform-images', version: '1.0.0' } }
    const provider = { revision, executor: { id: 'media2api-images', version: 'v1' } }
    expect(readPluginDefinitions(client, provider)).toEqual({ client, provider })
    expect(() => readPluginDefinitions(client, definition)).toThrow('同时使用')
    expect(() => readPluginDefinitions({ ...client, request: {} }, provider)).toThrow('不能混入')
    expect(() => readPluginDefinitions({ revision, executor: { id: 'openai-images', version: 'latest' } }, provider)).toThrow('精确')
  })

  it('explains executor compatibility failures consistently across package operations', () => {
    expect(pluginErrorMessage(new OperatorError(409, 'plugin_executor_unavailable', 'Executor unavailable'), 'Fallback')).toContain('请先升级 Media2API')
    expect(pluginErrorMessage(new Error('Known failure'), 'Fallback')).toBe('Known failure')
    expect(pluginErrorMessage(null, 'Fallback')).toBe('Fallback')
  })

  it('builds a safe exact-version operator path', () => {
    expect(protocolPluginPath({ id: 'my-images', version: '1.0.0+build.1' })).toBe('/operator/v1/protocol-plugins/my-images/versions/1.0.0%2Bbuild.1')
  })
})

describe('protocol plugin response validation', () => {
  it('accepts a draft and preserves an int64 draft version as text', () => {
    const parsed = readProtocolPlugin(record())
    expect(parsed.draft_version).toBe('9007199254740993')
    expect(parsed.client_definition.revision).toBe(revision)
  })

  it.each([true, false])('preserves optional executor availability %s without inferring legacy responses', executor_available => {
    expect(readProtocolPlugin(record({ executor_available })).executor_available).toBe(executor_available)
    expect(readProtocolPlugin(record()).executor_available).toBeUndefined()
  })

  it('preserves documentation from its exact plugin version', () => {
    const documentation = { schema_version: 'v1', summary: 'Guide', audience: 'Callers', overview: [], models: [], operations: [], examples: [] }
    const client_documentation = { ...documentation, summary: 'Platform guide' }
    const provider_documentation = { ...documentation, summary: 'Upstream guide' }
    expect(readProtocolPlugin(record({ documentation, client_documentation, provider_documentation }))).toMatchObject({ documentation, client_documentation, provider_documentation })
  })

  it('accepts valid published and retired lifecycle timestamps', () => {
    expect(readProtocolPlugin(record({ status: 'PUBLISHED', published_at: updatedAt })).status).toBe('PUBLISHED')
    expect(readProtocolPlugin(record({ status: 'RETIRED', published_at: updatedAt, retired_at: '2026-10-01T02:00:00.000Z' })).status).toBe('RETIRED')
  })

  it.each([
    ['bad identity', { id: 'my/images' }],
    ['invalid executor availability', { executor_available: 'false' }],
    ['bad runtime revision', { runtime_revision: 'plugin-deadbeef' }],
    ['zero draft CAS', { draft_version: '0' }],
    ['unsafe draft CAS', { draft_version: JSON.parse('9007199254740993') }],
    ['missing client revision', { client_definition: {} }],
    ['mismatched provider revision', { provider_definition: { revision: 'plugin-' + 'b'.repeat(64) } }],
    ['updated before created', { updated_at: '2026-09-30T23:00:00.000Z' }],
    ['draft with published timestamp', { published_at: updatedAt }],
    ['published without published timestamp', { status: 'PUBLISHED' }],
    ['retired without retired timestamp', { status: 'RETIRED', published_at: updatedAt }],
    ['retired before published', { status: 'RETIRED', published_at: updatedAt, retired_at: createdAt }],
  ])('rejects %s', (_label, overrides) => invalid(() => readProtocolPlugin(record(overrides))))

  it('marks a write response as uncertain when its shape cannot be trusted', () => {
    invalid(() => readProtocolPlugin(record({ runtime_revision: 'broken' }), undefined, true), true)
  })

  it('rejects duplicate exact identities in a catalog page', () => {
    invalid(() => readProtocolPlugins({ data: [record(), record()] }))
    expect(readProtocolPlugins({ data: [record(), record({ version: '1.1.0' })] })).toHaveLength(2)
  })
})
