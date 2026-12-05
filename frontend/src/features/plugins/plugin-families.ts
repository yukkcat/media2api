import type { PluginDescriptor, PluginKind } from '@/shared/api/types'
import { OperatorError } from '@/shared/api/transport'
import { readProtocolFamily, type PluginFamilyCategory } from '@/shared/domain/plugins'
import { comparePluginVersions, compareProtocolPlugins } from '@/shared/domain/plugin-order'
import { pluginDisplayName } from '@/shared/domain/protocol-display'
import type { PluginIdentity } from './protocol-plugin-data'

export type { PluginFamilyCategory, PluginProtocolFamily } from '@/shared/domain/plugins'
export type PluginFamily = {
  key: string
  name: string
  category: PluginFamilyCategory | undefined
  author?: string
  entries: PluginDescriptor[]
}

function invalidCatalog(): never {
  throw new OperatorError(200, 'invalid_response', '管理服务返回的插件家族信息不一致，请检查服务版本。')
}

/** Order protocol families consistently while preserving their exact revision order. */
export function groupPluginFamilies(entries: readonly PluginDescriptor[]): PluginFamily[] {
  const groups = new Map<string, PluginFamily>()
  const identities = new Set<string>()
  for (const entry of entries) {
    const { manifest, origin } = entry
    const { kind, id, version } = manifest.key
    const identity = JSON.stringify([kind, id, version])
    // Even an identical duplicate means that the loaded pages are not one unique catalog snapshot.
    if (identities.has(identity)) invalidCatalog()
    identities.add(identity)
    const metadata = readProtocolFamily(manifest.protocol_family)
    const key = metadata ? JSON.stringify(['family', origin, metadata.id]) : JSON.stringify(['entry', origin, kind, id, version])
    const existing = groups.get(key)
    if (existing) {
      if (!metadata || existing.name !== metadata.name || existing.category !== metadata.category || existing.author !== metadata.author) invalidCatalog()
      existing.entries.push(entry)
    } else {
      groups.set(key, {
        key,
        name: pluginDisplayName(entry),
        category: metadata?.category,
        ...(metadata ? { author: metadata.author } : {}),
        entries: [entry],
      })
    }
  }
  return [...groups.values()].sort((a, b) => compareProtocolPlugins(a.entries[0], b.entries[0]))
}

export function familyEntries(family: PluginFamily, kind?: PluginKind): PluginDescriptor[] {
  return family.entries.filter(entry => kind === undefined || entry.manifest.key.kind === kind)
}

export function familyDirections(family: PluginFamily): PluginKind[] {
  return [...new Set(family.entries.map(entry => entry.manifest.key.kind))]
}

/** A shared version never borrows an implementation from another release; newest versions appear first. */
export function familyVersions(family: PluginFamily): { version: string; entries: PluginDescriptor[] }[] {
  const versions = new Map<string, PluginDescriptor[]>()
  for (const entry of family.entries) {
    const version = entry.manifest.key.version
    versions.set(version, [...(versions.get(version) ?? []), entry])
  }
  return [...versions].map(([version, entries]) => ({ version, entries }))
    .sort((a, b) => comparePluginVersions(b.version, a.version))
}

export function defaultFamilyVersion(versions: readonly { version: string; entries: PluginDescriptor[] }[]): { version: string; entries: PluginDescriptor[] } | undefined {
  return versions.find(item => item.entries.some(entry => entry.manifest.lifecycle === 'published')) ?? versions[0]
}

/** Management targets explicit package ownership and an exact shared version. */
export function customPluginIdentity(family: PluginFamily, version?: string): PluginIdentity | undefined {
  const versions = familyVersions(family)
  const release = version === undefined
    ? (versions.length === 1 ? versions[0] : undefined)
    : versions.find(item => item.version === version)
  // A managed package owns both halves for the same exact release. Do not
  // let the detail view pair a client from one release with a provider from
  // another release when a malformed/partial catalog is returned.
  if (release && release.entries.some(entry => entry.manifest.key.kind === 'client')
    && release.entries.some(entry => entry.manifest.key.kind === 'provider')) {
    const packageIDs = [...new Set(release.entries.map(entry => entry.package_id))]
    if (packageIDs.length === 1 && packageIDs[0]) return { id: packageIDs[0], version: release.version }
    if (packageIDs.some(Boolean)) return
    const metadata = release.entries[0].manifest.protocol_family
    if (family.category === 'custom' && metadata?.id.startsWith('custom/') && release.entries.every(entry => entry.origin === 'custom')) {
      return { id: metadata.id.slice('custom/'.length), version: release.version }
    }
  }
}
