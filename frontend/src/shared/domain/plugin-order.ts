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
