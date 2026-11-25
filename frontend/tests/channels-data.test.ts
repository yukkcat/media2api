import { describe, expect, it } from 'vitest'
import { readChannel, readChannelRuntime, readChannelRuntimeBatch, readCredential, readPage, readProviderPage, unique } from '../src/shared/api/operator-catalog'
import { channelBoundToPlugin, channelPlugin, channelPluginName, channelPluginFilter, channelPluginPackage, channelPluginSelectionKey } from '../src/shared/domain/channels'
import { availableProviderPlugins, pluginSelectionKey } from '../src/shared/domain/plugins'
import { OperatorError, parseOperatorJSON } from '../src/shared/api/transport'

const tenant = 'ten_01ARZ3NDEKTSV4RRFFQ69G5FAV'
const otherTenant = 'ten_01ARZ3NDEKTSV4RRFFQ69G5FB1'
const channelID = 'chn_01ARZ3NDEKTSV4RRFFQ69G5FB0'
const otherChannel = 'chn_01ARZ3NDEKTSV4RRFFQ69G5FB1'
const credentialID = 'cred_01ARZ3NDEKTSV4RRFFQ69G5FB2'
const timestamp = '2026-09-11T01:00:00Z'
const channel = { id: channelID, tenant_id: tenant, name: '图片服务', protocol: 'OPENAI', status: 'ACTIVE',
  config_version: 1, base_url: 'https://example.com', priority: 0, weight: 1, max_remote_operations: 20, created_at: timestamp, updated_at: timestamp }

it('reads configured model totals without treating missing totals as zero', () => {
  for (const model_count of [0, 1, 47]) expect(readChannel({ ...channel, model_count }, tenant).model_count).toBe(model_count)
  expect(readChannel(channel, tenant)).not.toHaveProperty('model_count')
  for (const model_count of [-1, 1.5, null, '4', Number.MAX_SAFE_INTEGER + 1]) {
    expect(() => readChannel({ ...channel, model_count }, tenant)).toThrow(OperatorError)
  }
})
const credential = { id: credentialID, tenant_id: tenant, channel_id: channelID, name: '主账号', secret_configured: true,
  status: 'ACTIVE', config_version: 1, key_version: 'key-v1', created_at: timestamp, updated_at: timestamp }

function expectInvalid(read: () => unknown, writing = false) {
  let failure: unknown
  try { read() } catch (error) { failure = error }
  expect(failure).toBeInstanceOf(OperatorError)
  expect(failure).toMatchObject({ code: 'invalid_response', outcomeUnknown: writing })
  expect((failure as Error).message).not.toContain('SECRET_MARKER')
}

describe('Channel and Credential response boundaries', () => {
  it('accepts zero as unlimited at read and write boundaries', () => {
    for (const writing of [false, true]) {
      expect(readChannel({ ...channel, max_remote_operations: 0 }, tenant, writing).max_remote_operations).toBe(0)
      expect(readCredential(credential, tenant, channelID, writing)).toEqual(credential)
    }
    for (const in_flight of [0, 1000]) {
      const runtime = { in_flight, limit: 0, available: 0, captured_at: timestamp }
      expect(readChannelRuntime(runtime)).toEqual(runtime)
      expect(readChannelRuntimeBatch({ data: [{ channel_id: channelID, ...runtime }] }, [channelID])).toEqual({ [channelID]: runtime })
    }
  })

  it('projects a valid runtime snapshot and rejects inconsistent availability', () => {
    const runtime = { in_flight: 3, limit: 20, available: 17, captured_at: timestamp }
    expect(readChannelRuntime(runtime)).toEqual(runtime)
    expectInvalid(() => readChannelRuntime({ ...runtime, available: 18 }))
    expectInvalid(() => readChannelRuntime({ ...runtime, limit: 0 }))
    expectInvalid(() => readChannelRuntime({ ...runtime, in_flight: -1 }))
  })

  it.each(['', 'not-a-date', '2026-09-11', '2026-09-11T01:00:00', '2026-02-30T01:00:00Z', '2026-09-11T01:00:00+00:60', null, 0])('rejects a missing or malformed runtime capture timestamp: %j', (captured_at) => {
    expectInvalid(() => readChannelRuntime({ in_flight: 0, limit: 20, available: 20, captured_at }))
  })

  it('accepts RFC3339 offsets and fractional seconds for runtime captures', () => {
    expect(readChannelRuntime({ in_flight: 1, limit: 2, available: 1, captured_at: '2026-09-11T09:00:00.123+08:00' }).captured_at)
      .toBe('2026-09-11T09:00:00.123+08:00')
  })

  it('projects a runtime batch by channel identity regardless of response order', () => {
    const first = { in_flight: 3, limit: 20, available: 17, captured_at: timestamp }
    const second = { in_flight: 1, limit: 32, available: 31, captured_at: timestamp }
    const value = { data: [{ channel_id: otherChannel, ...second, secret: 'SECRET_MARKER' }, { channel_id: channelID, ...first }], token: 'SECRET_MARKER' }
    expect(readChannelRuntimeBatch(value, [channelID, otherChannel])).toEqual({ [channelID]: first, [otherChannel]: second })
    expect(JSON.stringify(readChannelRuntimeBatch(value, [channelID, otherChannel]))).not.toContain('SECRET_MARKER')
  })

  it('rejects duplicate, missing, unexpected, or malformed runtime records as one batch', () => {
    const record = { channel_id: channelID, in_flight: 3, limit: 20, available: 17, captured_at: timestamp }
    for (const data of [[], [record], [record, record], [record, { ...record, channel_id: credentialID }], [record, { ...record, channel_id: otherChannel, captured_at: 'not-a-date' }]]) {
      expectInvalid(() => readChannelRuntimeBatch({ data }, [channelID, otherChannel]))
    }
    expectInvalid(() => readChannelRuntimeBatch({ data: [{ ...record, channel_id: otherChannel }] }, [channelID]))
    for (const value of [null, [], {}, { data: {} }]) expectInvalid(() => readChannelRuntimeBatch(value, [channelID]))
  })

  it('requires one to one hundred distinct valid requested channel IDs', () => {
    const record = { channel_id: channelID, in_flight: 0, limit: 20, available: 20, captured_at: timestamp }
    for (const ids of [[], [channelID, channelID], [credentialID], Array.from({ length: 101 }, () => channelID)]) {
      expectInvalid(() => readChannelRuntimeBatch({ data: [record] }, ids))
    }
  })

  it('projects channel metadata without retaining unknown or secret response fields', () => {
    const raw = { ...channel, secret: 'SECRET_MARKER', credentials: [{ secret: 'SECRET_MARKER' }], envelope: 'SECRET_MARKER' }
    expect(readChannel(raw, tenant)).toEqual(channel)
    expect(JSON.stringify(readChannel(raw, tenant))).not.toContain('SECRET_MARKER')
  })

  it('projects channel scheduling defaults and validates overrides', () => {
    expect(readChannel({ ...channel, priority: 8, weight: 25, max_remote_operations: 64 }, tenant))
      .toEqual({ ...channel, priority: 8, weight: 25, max_remote_operations: 64 })
    for (const fields of [{ priority: -1 }, { weight: 0 }, { priority: 1.5 }, { weight: 1.5 }]) expectInvalid(() => readChannel({ ...channel, ...fields }, tenant))
  })

  it('retains an exact channel adapter binding while accepting older unbound channels', () => {
    expect(readChannel({ ...channel, adapter_revision: 'plugin/studio/v2' }, tenant)).toMatchObject({ adapter_revision: 'plugin/studio/v2' })
    expect(readChannel(channel, tenant)).not.toHaveProperty('adapter_revision')
    for (const adapter_revision of ['', ' ', null, 8, 'x'.repeat(257)]) expectInvalid(() => readChannel({ ...channel, adapter_revision }, tenant, true), true)
  })

  it('retains an exact installed package version and rejects incomplete or invalid identities', () => {
    const fields = { plugin_id: 'openai-images', plugin_version: '2.0.0' }
    expect(readChannel({ ...channel, ...fields }, tenant)).toMatchObject(fields)
    for (const invalid of [
      { plugin_id: fields.plugin_id }, { plugin_version: fields.plugin_version },
      { plugin_id: '', plugin_version: '' }, { plugin_id: 'Bad/ID', plugin_version: '2.0.0' },
      { plugin_id: fields.plugin_id, plugin_version: 'latest' }, { plugin_id: fields.plugin_id, plugin_version: '2.0.0-01' },
    ]) expectInvalid(() => readChannel({ ...channel, ...invalid }, tenant, true), true)
  })

  it('projects credential metadata without retaining its secret or envelope at either list or write boundary', () => {
    const raw = { ...credential, priority: 0, weight: 1, secret: 'SECRET_MARKER', ciphertext: 'SECRET_MARKER', key_material: { value: 'SECRET_MARKER' } }
    expect(readCredential(raw, tenant, channelID)).toEqual(credential)
    expect(readCredential(raw, tenant, channelID, true)).toEqual(credential)
    expect(JSON.stringify(readCredential(raw, tenant, channelID, true))).not.toContain('SECRET_MARKER')
  })

  it('retains exact int64 configuration versions from lossless JSON decoding', () => {
    const rawChannel = parseOperatorJSON<unknown>(JSON.stringify(channel).replace('"config_version":1', '"config_version":9007199254740993'))
    const rawCredential = parseOperatorJSON<unknown>(JSON.stringify(credential).replace('"config_version":1', '"config_version":9223372036854775807'))
    expect(readChannel(rawChannel, tenant).config_version).toBe('9007199254740993')
    expect(readCredential(rawCredential, tenant, channelID).config_version).toBe('9223372036854775807')
  })

  it.each([0, -1, 1.5, 9007199254740992, '9223372036854775808', '-1', '0', '1e3', '', null, undefined])('rejects an unusable configuration version: %s', (value) => {
    expectInvalid(() => readChannel({ ...channel, config_version: value }, tenant))
    expectInvalid(() => readCredential({ ...credential, config_version: value }, tenant, channelID, true), true)
  })

  it('allows the documented optional address and encryption-key version to be absent', () => {
    const withoutAddress = { ...channel, base_url: undefined }
    const withoutKeyVersion = { ...credential, key_version: undefined }
    expect(readChannel(withoutAddress, tenant)).not.toHaveProperty('base_url')
    expect(readCredential(withoutKeyVersion, tenant, channelID)).not.toHaveProperty('key_version')
  })

  it.each([
    { tenant_id: otherTenant }, { protocol: 'SECRET_MARKER' }, { id: credentialID }, { id: '../SECRET_MARKER' },
    { name: null }, { base_url: 4 }, { status: 'DELETED' }, { max_remote_operations: -1 }, { max_remote_operations: 1.5 }, { max_remote_operations: 1000001 }, { created_at: null },
  ])('rejects channel data with invalid identity, scope, or public fields: %j', (fields) => {
    expectInvalid(() => readChannel({ ...channel, ...fields }, tenant))
    expectInvalid(() => readChannel({ ...channel, ...fields }, tenant, true), true)
  })

  it.each([
    { tenant_id: otherTenant }, { channel_id: otherChannel }, { id: channelID }, { id: 'crd_01ARZ3NDEKTSV4RRFFQ69G5FB2' },
    { secret_configured: 'true' }, { key_version: null }, { updated_at: null },
  ])('rejects credential data with invalid identity, scope, or public fields: %j', (fields) => {
    expectInvalid(() => readCredential({ ...credential, ...fields }, tenant, channelID))
    expectInvalid(() => readCredential({ ...credential, ...fields }, tenant, channelID, true), true)
  })

  it('retains a legitimate disabled configuration so operators can re-enable it', () => {
    expect(readChannel({ ...channel, status: 'DISABLED' }, tenant).status).toBe('DISABLED')
    expect(readCredential({ ...credential, status: 'DISABLED' }, tenant, channelID).status).toBe('DISABLED')
  })
})

describe('Bounded configuration page projection', () => {
  it('projects each record and a cursor without copying unrelated response properties', () => {
    const page = readPage({ object: 'list', data: [{ ...channel, secret: 'SECRET_MARKER' }], next_after: channelID, token: 'SECRET_MARKER' }, item => readChannel(item, tenant))
    expect(page).toEqual({ object: 'list', data: [channel], next_after: channelID })
    expect(JSON.stringify(page)).not.toContain('SECRET_MARKER')
  })

  it('accepts an empty final page', () => {
    expect(readPage({ object: 'list', data: [] }, item => item)).toEqual({ object: 'list', data: [] })
    expect(readPage({ object: 'list', data: [], next_after: '' }, item => item)).toEqual({ object: 'list', data: [] })
  })

  it.each([0, false, null, [], {}])('rejects an invalid cursor instead of treating it as the final page: %j', (cursor) => {
    expectInvalid(() => readPage({ object: 'list', data: [channel], next_after: cursor }, item => readChannel(item, tenant)))
  })

  it.each([null, [], {}, { object: 'other', data: [] }, { object: 'list', data: {} }])('rejects a malformed page rather than fabricating an empty list: %j', (value) => {
    expectInvalid(() => readPage(value, item => item))
  })

  it('does not expose a partly accepted page when another record belongs to a different Tenant', () => {
    expectInvalid(() => readPage({ object: 'list', data: [channel, { ...channel, tenant_id: otherTenant }] }, item => readChannel(item, tenant)))
  })

  it('deduplicates page overlaps by identity and uses the newest projected row', () => {
    const original = readChannel(channel, tenant)
    const updated = readChannel({ ...channel, config_version: 2, status: 'DISABLED' }, tenant)
    const second = readChannel({ ...channel, id: otherChannel }, tenant)
    expect(unique([original, second, updated])).toEqual([updated, second])
  })
})

const provider = { manifest: { key: { kind: 'provider', id: 'openai-images', version: 'v1' }, api_version: 'v1', schema_version: 'v1',
  name: 'OpenAI Images', description: 'Native image provider', capabilities: ['image.generate', 'image.edit'], lifecycle: 'published' },
origin: 'builtin', routes: [], provider_binding: { protocol: 'OPENAI', adapter_revision: 'openai-images/v1' } }
const providerPage = { data: [provider], scope: 'operator_process', snapshot_id: 'snapshot-a' }

describe('Provider selector catalog boundary', () => {
  it('keeps different plugins and versions on the same protocol independently selectable', () => {
    const second = { ...provider, manifest: { ...provider.manifest, key: { ...provider.manifest.key, id: 'studio' }, name: 'Studio' }, origin: 'trusted', provider_binding: { protocol: 'OPENAI', adapter_revision: 'plugin/studio/v1' } }
    const nextVersion = { ...second, manifest: { ...second.manifest, key: { ...second.manifest.key, version: 'v2' } }, provider_binding: { protocol: 'OPENAI', adapter_revision: 'plugin/studio/v2' } }
    const entries = readProviderPage({ ...providerPage, data: [provider, second, nextVersion, second] }).data
    expect(availableProviderPlugins(entries).map(item => item.provider_binding?.adapter_revision)).toEqual(['openai-images/v1', 'plugin/studio/v1', 'plugin/studio/v2'])
    expect(pluginSelectionKey(nextVersion.manifest.key)).not.toBe(pluginSelectionKey(second.manifest.key))
  })
  it('projects exact provider identities without inferring adapter revisions from display names', () => {
    const raw = { ...providerPage, data: [{ ...provider, secret: 'SECRET_MARKER', provider_binding: { protocol: 'OPENAI', adapter_revision: 'exact-revision/v2', secret: 'SECRET_MARKER' } }], next_after: 'opaque-cursor' }
    const projected = readProviderPage(raw)
    expect(projected).toEqual({ ...providerPage, data: [{ ...provider, provider_binding: { protocol: 'OPENAI', adapter_revision: 'exact-revision/v2' } }], next_after: 'opaque-cursor' })
    expect(JSON.stringify(projected)).not.toContain('SECRET_MARKER')
  })

  it('retains lifecycle and unknown protocol metadata for the caller to filter', () => {
    const raw = { ...providerPage, data: [{ ...provider, origin: 'trusted', manifest: { ...provider.manifest, lifecycle: 'retired' }, provider_binding: { protocol: 'CUSTOM', adapter_revision: 'plugin/vendor/v2' } }] }
    expect(readProviderPage(raw)).toEqual(raw)
  })

  it.each([
    null, [], {}, { ...providerPage, scope: 'cluster' }, { ...providerPage, snapshot_id: '' },
    { ...providerPage, data: null }, { ...providerPage, next_after: false }, { ...providerPage, next_after: null },
  ])('rejects malformed catalog metadata without rendering a broken selector: %j', (value) => {
    expectInvalid(() => readProviderPage(value))
  })

  it.each([
    null, {}, { ...provider, manifest: null }, { ...provider, provider_binding: null },
    { ...provider, origin: 'untrusted' }, { ...provider, routes: 'route' }, { ...provider, routes: [3] },
    { ...provider, manifest: { ...provider.manifest, key: { ...provider.manifest.key, kind: 'client' } } },
    { ...provider, manifest: { ...provider.manifest, capabilities: ['image.generate', null] } },
    { ...provider, manifest: { ...provider.manifest, capabilities: 'image.generate' } },
    { ...provider, manifest: { ...provider.manifest, lifecycle: 'enabled' } },
    { ...provider, manifest: { ...provider.manifest, api_version: null } },
    { ...provider, provider_binding: { protocol: 'OPENAI' } },
    { ...provider, provider_binding: { protocol: '', adapter_revision: 'v1' } },
  ])('rejects malformed Provider descriptors before UI property access: %j', (value) => {
    expectInvalid(() => readProviderPage({ ...providerPage, data: [value] }))
  })
})

describe('Channel protocol package selection', () => {
  const native = readProviderPage(providerPage).data[0]
  function packageProvider(version: string) {
    return readProviderPage({ ...providerPage, data: [{ ...provider, package_id: 'openai-images', execution_key: provider.manifest.key, manifest: { ...provider.manifest, key: { ...provider.manifest.key, version } } }] }).data[0]
  }

  it('keeps package versions with one executor separately selectable and resolves the exact saved version', () => {
    const first = packageProvider('2.0.0')
    const second = packageProvider('2.1.0')
    const bound = readChannel({ ...channel, adapter_revision: 'openai-images/v1', plugin_id: 'openai-images', plugin_version: '2.1.0' }, tenant)
    expect(channelPluginSelectionKey(first)).not.toBe(channelPluginSelectionKey(second))
    expect(channelPlugin(bound, [first, native, second])).toBe(second)
    expect(channelPluginFilter(bound, [first, native, second])).toBe(channelPluginSelectionKey(second))
    expect(channelPluginPackage(second)).toEqual({ plugin_id: 'openai-images', plugin_version: '2.1.0' })
    expect(channelPlugin(bound, [first, native])).toBeUndefined()
    expect(channelPluginName(bound, [first, native])).toBe('OpenAI Images')
    expect(channelPlugin({ ...bound, adapter_revision: 'other-executor/v1' }, [second])).toBeUndefined()
  })

  it('keeps legacy native channels on their installed executor without guessing a package version', () => {
    const packaged = packageProvider('2.0.0')
    const legacy = readChannel({ ...channel, adapter_revision: 'openai-images/v1' }, tenant)
    expect(channelPlugin(legacy, [packaged, native])).toBe(native)
    expect(channelPlugin(legacy, [packaged])).toBeUndefined()
    expect(channelPluginPackage(native)).toEqual({ plugin_id: '', plugin_version: '' })
  })

  it('shows the unchanged seeded baseline for a legacy native channel without treating it as pinned', () => {
    const baseline = packageProvider('1.0.0')
    baseline.execution_key = { ...baseline.manifest.key }
    const upgraded = packageProvider('2.0.0')
    upgraded.execution_key = baseline.execution_key
    const legacy = readChannel({ ...channel, adapter_revision: 'openai-images/v1' }, tenant)
    expect(channelPlugin(legacy, [upgraded, baseline])).toBe(baseline)
    expect(channelBoundToPlugin(legacy, baseline)).toBe(false)
    expect(channelBoundToPlugin(legacy, native)).toBe(true)
    expect(channelPlugin(legacy, [upgraded])).toBeUndefined()
    const pinned = { ...legacy, plugin_id: 'openai-images', plugin_version: '2.0.0' }
    expect(channelBoundToPlugin(pinned, upgraded)).toBe(true)
    expect(channelBoundToPlugin(pinned, baseline)).toBe(false)
    expect(channelBoundToPlugin(pinned, native)).toBe(false)
  })

  it('resolves a legacy custom channel by its exact immutable JSON template revision', () => {
    const packaged = readProviderPage({ ...providerPage, data: [{ ...provider, package_id: 'studio', manifest: { ...provider.manifest, key: { ...provider.manifest.key, id: 'studio', version: '1.0.0' } }, provider_binding: { protocol: 'CUSTOM', adapter_revision: 'custom-json/v1', template_revision: 'plugin-studio-exact' } }] }).data[0]
    const legacy = readChannel({ ...channel, protocol: 'CUSTOM', adapter_revision: 'custom-json/v1', template_revision: 'plugin-studio-exact' }, tenant)
    expect(channelPlugin(legacy, [packaged])).toBe(packaged)
    expect(channelPluginFilter(legacy, [packaged])).toBe(channelPluginSelectionKey(packaged))
    expect(channelPlugin({ ...legacy, template_revision: 'plugin-another' }, [packaged])).toBeUndefined()
  })
})
