import type { PluginDescriptor } from '@/shared/api/types'

const categoryOrder = { official: 0, platform: 1, custom: 2 }

// One display order for the protocol catalog and channel protocol selectors.
const officialOrder = [
  'openai-images',
  'gemini-images',
  'grok-images',
  'seedream-images',
  'qwen-images',
  'qwen-native-images',
  'jimeng-images',
  'wan-images',
  'flux-images',
  'imagen-images',
  'ideogram-v4-images',
  'stability-images',
  'hunyuan-images',
  'zhipu-images',
  'minimax-images',
  'recraft-images',
  'firefly-images',
].map(id => `media2api/${id}`)

export function compareProtocolPlugins(left?: PluginDescriptor, right?: PluginDescriptor): number {
  const a = left?.manifest.protocol_family
  const b = right?.manifest.protocol_family
  const category = (a ? categoryOrder[a.category] : 3) - (b ? categoryOrder[b.category] : 3)
  if (category) return category
  const rank = (id?: string) => {
    const index = id ? officialOrder.indexOf(id) : -1
    return index < 0 ? officialOrder.length : index
  }
  return rank(a?.id) - rank(b?.id)
}

type ParsedSemver = {
  core: bigint[]
  prerelease: string[]
}

export function parsePluginSemver(value: string): ParsedSemver | undefined {
  const match = value.match(/^(\d+)\.(\d+)\.(\d+)(?:-([0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*))?(?:\+[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?$/)
  if (!match) return undefined
  return { core: [BigInt(match[1]), BigInt(match[2]), BigInt(match[3])], prerelease: match[4]?.split('.') ?? [] }
}

function compareSemverIdentifiers(left: string, right: string): number {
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
  const a = parsePluginSemver(left)
  const b = parsePluginSemver(right)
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
    const result = compareSemverIdentifiers(leftPart, rightPart)
    if (result) return result
  }
  return 0
}
