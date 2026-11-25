import { DEFAULT_PLUGIN_SOURCE_URL, type PluginSource } from './plugin-source-data'
import type { PluginFamily } from './plugin-families'

export type PluginVersionStatus = {
  current: string
  available?: string
  updateAvailable: boolean
}

type ParsedVersion = {
  core: bigint[]
  prerelease: string[]
}

function parseVersion(value: string): ParsedVersion | undefined {
  const match = value.match(/^(\d+)\.(\d+)\.(\d+)(?:-([0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*))?(?:\+[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?$/)
  if (!match) return undefined
  return { core: [BigInt(match[1]), BigInt(match[2]), BigInt(match[3])], prerelease: match[4]?.split('.') ?? [] }
}

function compareIdentifiers(left: string, right: string): number {
  const leftNumber = /^\d+$/.test(left)
  const rightNumber = /^\d+$/.test(right)
  if (leftNumber && rightNumber) {
    const a = BigInt(left), b = BigInt(right)
    return a < b ? -1 : a > b ? 1 : 0
  }
  if (leftNumber) return -1
  if (rightNumber) return 1
  return left < right ? -1 : left > right ? 1 : 0
}

export function comparePluginVersions(left: string, right: string): number {
  const a = parseVersion(left)
  const b = parseVersion(right)
  if (!a || !b) return left.localeCompare(right)
  for (let index = 0; index < a.core.length; index += 1) {
    if (a.core[index] !== b.core[index]) return a.core[index] < b.core[index] ? -1 : 1
  }
  if (!a.prerelease.length && !b.prerelease.length) return 0
  if (!a.prerelease.length) return 1
  if (!b.prerelease.length) return -1
  for (let index = 0; index < Math.max(a.prerelease.length, b.prerelease.length); index += 1) {
    const leftPart = a.prerelease[index]
    const rightPart = b.prerelease[index]
    if (leftPart === undefined) return -1
    if (rightPart === undefined) return 1
    const result = compareIdentifiers(leftPart, rightPart)
    if (result) return result
  }
  return 0
}

function highestVersion(values: string[]): string {
  return [...new Set(values)].sort(comparePluginVersions).at(-1) ?? ''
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
  if (!available || !parseVersion(current) || comparePluginVersions(available, current) <= 0) return { current, updateAvailable: false }
  return { current, available, updateAvailable: true }
}
