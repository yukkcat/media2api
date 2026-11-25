import { describe, expect, it } from 'vitest'
import { readPluginPage } from '../src/shared/api/operator-catalog'
import { customPluginIdentity, familyDirections, familyEntries, groupPluginFamilies } from '../src/features/plugins/plugin-families'
import { readProtocolFamily, type PluginProtocolFamily } from '../src/shared/domain/plugins'
import type { PluginDescriptor, PluginKind } from '../src/shared/api/types'
import { OperatorError } from '../src/shared/api/transport'

const metadata: PluginProtocolFamily = { id: 'publisher/images', name: 'Image protocol', category: 'official', author: 'Protocol maintainers' }

function descriptor(kind: PluginKind = 'provider', version = '2026-09', family: PluginProtocolFamily | undefined = metadata): PluginDescriptor {
  return {
    manifest: {
      key: { kind, id: `${kind}-images`, version }, api_version: 'v1', schema_version: 'v1', name: `${kind} images`,
      capabilities: ['image.generate'], lifecycle: 'published', ...(family ? { protocol_family: { ...family } } : {}),
    },
    origin: 'builtin',
    routes: kind === 'client' ? ['POST /v1/images/generations'] : [],
    ...(kind === 'provider' ? { provider_binding: { protocol: 'CUSTOM', adapter_revision: `exact/${version}` } } : {}),
  }
}

function page(entries: unknown[]) {
  return readPluginPage({ scope: 'operator_process', snapshot_id: 'snapshot-a', data: entries })
}

function expectInvalid(read: () => unknown) {
  expect(read).toThrow(OperatorError)
  try { read() } catch (error) {
    expect(error).toMatchObject({ code: 'invalid_response' })
    expect((error as Error).message).not.toContain('SECRET_MARKER')
  }
}

describe('explicit protocol family grouping', () => {
  it('combines both directions across independently versioned descriptors without replacing their exact identities', () => {
    const provider = descriptor('provider', '1.1.0+image')
    const olderProvider = descriptor('provider', '2025-10-preview')
    const client = descriptor('client', 'v3')
    const entries = [provider, client, olderProvider]
    const before = structuredClone(entries)
    const families = groupPluginFamilies(entries)
    expect(families).toHaveLength(1)
    expect(families[0]).toMatchObject({ name: metadata.name, category: 'official', author: metadata.author, entries })
    expect(familyDirections(families[0])).toEqual(['provider', 'client'])
    expect(familyEntries(families[0], 'provider')).toEqual([provider, olderProvider])
    expect(familyEntries(families[0], 'client')).toEqual([client])
    expect(familyEntries(families[0])).toEqual(entries)
    expect(families[0].entries[0]).toBe(provider)
    expect(families[0].entries[2].provider_binding?.adapter_revision).toBe('exact/2025-10-preview')
    expect(entries).toEqual(before)
  })

  it('retains first-seen family order when later pages extend an earlier family', () => {
    const first = descriptor('client', 'client-v9')
    const another = descriptor('provider', 'v2', { ...metadata, id: 'another/family', name: 'Another family', category: 'custom' })
    const last = descriptor('provider', 'provider-v1')
    const families = groupPluginFamilies([first, another, last])
    expect(families.map(family => family.name)).toEqual([metadata.name, 'Another family'])
    expect(families[0].entries).toEqual([first, last])
    expect(groupPluginFamilies([first])[0].key).toBe(families[0].key)
    expect(familyDirections(families[0])).toEqual(['client', 'provider'])
  })

  it('scopes family IDs to their origin even when every declared display field matches', () => {
    const builtin = descriptor()
    const extension = { ...descriptor('client'), origin: 'trusted' as const }
    const families = groupPluginFamilies([builtin, extension])
    expect(families).toHaveLength(2)
    expect(families[0].key).not.toBe(families[1].key)
    expect(families[0].entries).toEqual([builtin])
    expect(families[1].entries).toEqual([extension])
  })

  it('does not infer family, category, or author from familiar plugin names and IDs', () => {
    const entries = [descriptor('provider'), descriptor('client'), descriptor('provider', 'v2')]
    for (const entry of entries) {
      delete entry.manifest.protocol_family
      entry.manifest.name = 'OpenAI Images'
      entry.manifest.key.id = 'openai-images'
    }
    const families = groupPluginFamilies(entries)
    expect(families).toHaveLength(3)
    expect(new Set(families.map(family => family.key)).size).toBe(3)
    families.forEach((family, index) => {
      expect(family.name).toBe('OpenAI Images')
      expect(family.category).toBeUndefined()
      expect(family.author).toBeUndefined()
      expect(family.entries).toEqual([entries[index]])
    })
  })

  it('does not merge different explicit families with the same display name', () => {
    const first = descriptor()
    const second = descriptor('client', 'v1', { ...metadata, id: 'publisher/other-images' })
    expect(groupPluginFamilies([first, second])).toHaveLength(2)
  })

  it.each([
    { name: 'Other protocol' }, { category: 'custom' as const }, { author: 'Other publisher' },
  ])('rejects contradictory declarations within one family: %j', fields => {
    const firstPage = page([descriptor()])
    const secondPage = page([descriptor('client', 'v2', { ...metadata, ...fields })])
    expectInvalid(() => groupPluginFamilies([...firstPage.data, ...secondPage.data]))
  })

  it('rejects duplicate descriptor identities across pages, including conflicting family declarations', () => {
    const original = descriptor()
    const duplicate = structuredClone(original)
    const conflict = descriptor('provider', original.manifest.key.version, { ...metadata, id: 'other/protocol' })
    expectInvalid(() => groupPluginFamilies([original, duplicate]))
    expectInvalid(() => groupPluginFamilies([original, conflict]))
    expectInvalid(() => groupPluginFamilies([original, { ...duplicate, origin: 'trusted' }]))
  })

  it('builds unambiguous keys when exact identities contain separators', () => {
    const first = descriptor('provider', 'part/v1')
    const second = descriptor('provider', 'v1')
    delete first.manifest.protocol_family
    delete second.manifest.protocol_family
    first.manifest.key.id = 'custom'
    second.manifest.key.id = 'custom/part'
    const families = groupPluginFamilies([first, second])
    expect(families).toHaveLength(2)
    expect(families[0].key).not.toBe(families[1].key)
  })

  it('accepts empty catalogs and single-direction families', () => {
    expect(groupPluginFamilies([])).toEqual([])
    const family = groupPluginFamilies([descriptor('client')])[0]
    expect(familyDirections(family)).toEqual(['client'])
    expect(familyEntries(family, 'provider')).toEqual([])
  })
})

describe('protocol family transport boundary', () => {
  it('projects and clones optional metadata without retaining undeclared fields', () => {
    const raw = descriptor()
    Object.assign(raw.manifest.protocol_family!, { credentials: 'SECRET_MARKER' })
    const parsed = page([raw]).data[0]
    expect(parsed.manifest.protocol_family).toEqual(metadata)
    expect(parsed.manifest.protocol_family).not.toBe(raw.manifest.protocol_family)
    expect(JSON.stringify(parsed)).not.toContain('SECRET_MARKER')
    raw.manifest.protocol_family!.name = 'Changed after decoding'
    expect(parsed.manifest.protocol_family?.name).toBe(metadata.name)
  })

  it('keeps legacy descriptors usable without fabricating family metadata', () => {
    const raw = descriptor()
    delete raw.manifest.protocol_family
    expect(page([raw]).data[0].manifest).not.toHaveProperty('protocol_family')
    expect(readProtocolFamily(undefined)).toBeUndefined()
  })

  it.each(['official', 'platform', 'custom'] as const)('accepts the declared %s category', category => {
    expect(readProtocolFamily({ ...metadata, category })?.category).toBe(category)
  })

  it('applies the 256 UTF-8 byte limit without rejecting valid non-ASCII display names', () => {
    const family = { ...metadata, id: `publisher/${'a'.repeat(246)}`, name: '图'.repeat(85), author: '🖼'.repeat(64) }
    expect(readProtocolFamily(family)).toEqual(family)
    expectInvalid(() => readProtocolFamily({ ...family, name: '图'.repeat(86) }))
    expectInvalid(() => readProtocolFamily({ ...family, author: '🖼'.repeat(65) }))
  })

  const malformed: [string, unknown][] = [
    ['null metadata', null], ['array metadata', []], ['string metadata', 'SECRET_MARKER'], ['empty metadata', {}],
    ['missing name', { ...metadata, name: undefined }], ['missing author', { ...metadata, author: undefined }],
    ['missing ID', { ...metadata, id: undefined }], ['missing category', { ...metadata, category: undefined }],
    ['unknown category', { ...metadata, category: 'builtin' }], ['non-string category', { ...metadata, category: 4 }],
    ['unqualified ID', { ...metadata, id: 'images' }], ['uppercase namespace', { ...metadata, id: 'Publisher/images' }],
    ['nested ID', { ...metadata, id: 'publisher/image/child' }], ['blank namespace', { ...metadata, id: '/images' }],
    ['empty family', { ...metadata, id: 'publisher/' }], ['oversized ID', { ...metadata, id: `publisher/${'x'.repeat(247)}` }],
    ['empty name', { ...metadata, name: '' }], ['blank author', { ...metadata, author: ' ' }],
    ['padded name', { ...metadata, name: ' Image protocol' }], ['padded author', { ...metadata, author: 'Publisher ' }],
    ['non-string name', { ...metadata, name: 3 }], ['non-string author', { ...metadata, author: {} }],
    ['control name', { ...metadata, name: 'Bad\u0000name' }], ['control author', { ...metadata, author: 'Bad\u0085author' }],
    ['line break', { ...metadata, name: 'Bad\nname' }], ['unpaired surrogate', { ...metadata, author: '\ud800' }],
    ['oversized name', { ...metadata, name: 'x'.repeat(257) }], ['oversized author', { ...metadata, author: 'x'.repeat(257) }],
  ]
  it.each(malformed)('rejects %s before grouping or catalog rendering', (_label, protocolFamily) => {
    const raw = descriptor()
    Object.assign(raw.manifest, { protocol_family: protocolFamily })
    expectInvalid(() => page([raw]))
    expectInvalid(() => groupPluginFamilies([raw]))
  })
})

describe('custom protocol package identity', () => {
  const customFamily = (versions: string[], kinds: PluginKind[] = ['client', 'provider']) => {
    const family: PluginProtocolFamily = { ...metadata, id: 'custom/my-images', name: 'My Images', category: 'custom', author: 'Me' }
    const entries = versions.flatMap(version => kinds.map(kind => ({ ...descriptor(kind, version, family), origin: 'custom' as const })))
    return groupPluginFamilies(entries)[0]
  }

  it('automatically targets the only complete release', () => {
    expect(customPluginIdentity(customFamily(['1.0.0']))).toEqual({ id: 'my-images', version: '1.0.0' })
  })

  it('requires an explicit release when a family has multiple versions', () => {
    const family = customFamily(['1.0.0', '1.1.0'])
    expect(customPluginIdentity(family)).toBeUndefined()
    expect(customPluginIdentity(family, '1.0.0')).toEqual({ id: 'my-images', version: '1.0.0' })
    expect(customPluginIdentity(family, '9.9.9')).toBeUndefined()
  })

  it('does not borrow the other direction from another release', () => {
    const family = customFamily(['1.0.0', '1.1.0'], ['client', 'provider'])
    const partial = groupPluginFamilies(family.entries.filter(entry => entry.manifest.key.version === '1.0.0' && entry.manifest.key.kind === 'client'
      || entry.manifest.key.version === '1.1.0' && entry.manifest.key.kind === 'provider'))[0]
    expect(customPluginIdentity(partial, '1.0.0')).toBeUndefined()
    expect(customPluginIdentity(partial, '1.1.0')).toBeUndefined()
  })

  it.each([
    { category: 'platform' as const, origin: 'custom' as const, id: 'custom/my-images' },
    { category: 'custom' as const, origin: 'trusted' as const, id: 'custom/my-images' },
    { category: 'custom' as const, origin: 'custom' as const, id: 'media2api/my-images' },
  ])('rejects package ownership that is not an exact custom package', fields => {
    const family = groupPluginFamilies([{
      ...descriptor('client', '1.0.0', { ...metadata, ...fields }),
      origin: fields.origin,
    }, {
      ...descriptor('provider', '1.0.0', { ...metadata, ...fields }),
      origin: fields.origin,
    }])[0]
    expect(customPluginIdentity(family)).toBeUndefined()
  })
})

describe('installed protocol package identity', () => {
  it('manages an official executor package by package ID while retaining its family', () => {
    const entries = (['client', 'provider'] as const).map(kind => ({ ...descriptor(kind, '1.2.0'), package_id: 'official-image-package' }))
    const family = groupPluginFamilies(entries)[0]
    expect(family.category).toBe('official')
    expect(customPluginIdentity(family)).toEqual({ id: 'official-image-package', version: '1.2.0' })
    const withBaseline = groupPluginFamilies([descriptor('client', '1.0.0'), descriptor('provider', '1.0.0'), ...entries])
    expect(withBaseline).toHaveLength(1)
    expect(customPluginIdentity(withBaseline[0])).toBeUndefined()
    expect(customPluginIdentity(withBaseline[0], '1.2.0')).toEqual({ id: 'official-image-package', version: '1.2.0' })
    expect(customPluginIdentity(family, '9.0.0')).toBeUndefined()
  })
  it('rejects mismatched package ownership within one release', () => {
    const entries = [{ ...descriptor('client', '1.2.0'), package_id: 'first' }, { ...descriptor('provider', '1.2.0'), package_id: 'second' }]
    expect(customPluginIdentity(groupPluginFamilies(entries)[0])).toBeUndefined()
  })
})

describe('installed package catalog projection', () => {
  it('preserves package ownership and exact execution identity without extra fields', () => {
    const entry = { ...descriptor('provider', '1.2.0'), package_id: 'official-images', execution_key: { kind: 'provider', id: 'provider-images', version: '1.0.0', secret: 'SECRET_MARKER' } }
    const parsed = page([entry]).data[0]
    expect(parsed.package_id).toBe('official-images')
    expect(parsed.execution_key).toEqual({ kind: 'provider', id: 'provider-images', version: '1.0.0' })
    expect(JSON.stringify(parsed)).not.toContain('SECRET_MARKER')
  })
  it.each([
    { package_id: '' }, { package_id: 'Bad/Package' },
    { execution_key: { kind: 'client', id: 'provider-images', version: '1.0.0' } },
    { execution_key: { kind: 'provider', id: '', version: '1.0.0' } },
    { execution_key: { kind: 'provider', id: 'provider-images', version: '' } },
    { execution_key: { kind: 'provider', id: 'provider-images', version: 'latest' } },
    { execution_key: { kind: 'provider', id: 'provider-images ', version: '1.0.0' } },
  ])('rejects malformed package execution metadata: %j', values => {
    expectInvalid(() => page([{ ...descriptor('provider', '1.2.0'), ...values }]))
  })
})
