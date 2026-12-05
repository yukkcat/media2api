import { comparePluginVersions, parsePluginSemver } from '@/shared/domain/plugin-order'
import { DEFAULT_PLUGIN_SOURCE_URL, type PluginSource } from './plugin-source-data'
import type { PluginFamily } from './plugin-families'
import type { ProtocolPluginRecord } from './protocol-plugin-data'

export { comparePluginVersions }

export type PluginVersionStatus = {
  current: string
  available?: string
  updateAvailable: boolean
}

export type PartitionedSourceEntry = {
  entry: PluginSource['entries'][number]
  local?: ProtocolPluginRecord
  imported?: PluginSource['imports'][number]
  activeLocalVersion?: string
  supersededBy?: string
}

function highestVersion(values: string[]): string {
  return [...new Set(values)].sort(comparePluginVersions).at(-1) ?? ''
}

export function partitionPluginSourceEntries(
  entries: PluginSource['entries'],
  imports: PluginSource['imports'],
  installed: ProtocolPluginRecord[],
  activeCatalogVersions?: ReadonlyMap<string, string>,
): {
  primary: PartitionedSourceEntry[]
  historical: PartitionedSourceEntry[]
  updatable: PartitionedSourceEntry[]
} {
  const sourceVersionsByID = new Map<string, string[]>()
  for (const entry of entries) {
    sourceVersionsByID.set(entry.id, [...(sourceVersionsByID.get(entry.id) ?? []), entry.version])
  }
  const latestSourceByID = new Map(
    [...sourceVersionsByID.entries()].map(([id, versions]) => [id, highestVersion(versions)]),
  )

  const activeVersionsByID = new Map<string, string[]>()
  for (const item of installed) {
    if (item.status === 'PUBLISHED' && item.executor_available !== false) {
      activeVersionsByID.set(item.id, [...(activeVersionsByID.get(item.id) ?? []), item.version])
    }
  }
  if (activeCatalogVersions) {
    for (const [id, version] of activeCatalogVersions.entries()) {
      if (version) activeVersionsByID.set(id, [...(activeVersionsByID.get(id) ?? []), version])
    }
  }
  const activeLocalByID = new Map(
    [...activeVersionsByID.entries()].map(([id, versions]) => [id, highestVersion(versions)]),
  )

  const primary: PartitionedSourceEntry[] = []
  const historical: PartitionedSourceEntry[] = []
  for (const entry of entries) {
    const local = installed.find(item => item.id === entry.id && item.version === entry.version)
    const imported = imports.find(item => item.plugin_id === entry.id && item.version === entry.version)
    const latestSource = latestSourceByID.get(entry.id) ?? entry.version
    const activeLocalVersion = activeLocalByID.get(entry.id)
    const supersededBy = activeLocalVersion && comparePluginVersions(entry.version, activeLocalVersion) < 0
      ? activeLocalVersion
      : undefined
    const isOlderSourceRelease = comparePluginVersions(entry.version, latestSource) < 0
    const isHistorical = isOlderSourceRelease && (
      !local
      || !!supersededBy
      || (local.status === 'PUBLISHED' && local.executor_available !== false)
    )
    const decorated: PartitionedSourceEntry = {
      entry,
      local,
      imported,
      activeLocalVersion,
      supersededBy,
    }
    if (isHistorical) historical.push(decorated)
    else primary.push(decorated)
  }

  const updatable = primary.filter(item => !item.local && (!item.activeLocalVersion || comparePluginVersions(item.entry.version, item.activeLocalVersion) > 0))
  return { primary, historical, updatable }
}

export function pluginVersionStatus(family: PluginFamily, sources: PluginSource[]): PluginVersionStatus | undefined {
  const released = family.entries.filter(entry => entry.manifest.lifecycle === 'published')
  const current = highestVersion((released.length ? released : family.entries).map(entry => entry.manifest.key.version))
  if (!current) return undefined

  const packageIDs = [...new Set(family.entries.map(entry => entry.package_id || entry.manifest.key.id))]
  if (packageIDs.length !== 1) return { current, updateAvailable: false }

  const packageID = packageIDs[0]
  const trustedOfficialFamily = (family.category === 'official' || family.category === 'platform') && family.author === 'Media2API'
  const trackedSources = sources.filter(source => source.imports.some(item => item.plugin_id === packageID && item.version === current)
    || (trustedOfficialFamily && source.url === DEFAULT_PLUGIN_SOURCE_URL))
  const available = highestVersion(trackedSources.flatMap(source => source.entries.filter(entry => entry.id === packageID).map(entry => entry.version)))
  if (!available || !parsePluginSemver(current) || comparePluginVersions(available, current) <= 0) return { current, updateAvailable: false }
  return { current, available, updateAvailable: true }
}
