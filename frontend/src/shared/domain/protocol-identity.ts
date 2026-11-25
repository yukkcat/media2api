import type { ImageProtocol } from '@/shared/image-protocols'

// Explicit codec identities, shared by offline previews and registered plugins.
// Channel names and custom plugin names are never used to infer a vendor.
export const imageProtocolIdentities = {
  OPENAI: { pluginID: 'openai-images', brand: 'OpenAI' },
  GEMINI: { pluginID: 'gemini-images', brand: 'Gemini' },
  MEDIA2API: { pluginID: 'media2api-images', brand: 'OpenAI' },
  QWEN_IMAGES: { pluginID: 'qwen-images', brand: 'Qwen' },
  QWEN_NATIVE_IMAGES: { pluginID: 'qwen-native-images', brand: 'Qwen' },
  SEEDREAM_IMAGES: { pluginID: 'seedream-images', brand: 'Seedream' },
  GROK_IMAGES: { pluginID: 'grok-images', brand: 'Grok' },
  WAN_IMAGES: { pluginID: 'wan-images', brand: 'Wan' },
  IMAGEN_IMAGES: { pluginID: 'imagen-images', brand: 'Imagen' },
  IDEOGRAM_V4_IMAGES: { pluginID: 'ideogram-v4-images', brand: 'Ideogram' },
  JIMENG_IMAGES: { pluginID: 'jimeng-images', brand: 'Jimeng' },
  FLUX_IMAGES: { pluginID: 'flux-images', brand: 'Flux' },
  STABILITY_IMAGES: { pluginID: 'stability-images', brand: 'Stability' },
  HUNYUAN_IMAGES: { pluginID: 'hunyuan-images', brand: 'Hunyuan' },
  ZHIPU_IMAGES: { pluginID: 'zhipu-images', brand: 'Zhipu' },
  RECRAFT_IMAGES: { pluginID: 'recraft-images', brand: 'Recraft' },
  FIREFLY_IMAGES: { pluginID: 'firefly-images', brand: 'Firefly' },
  MINIMAX_IMAGES: { pluginID: 'minimax-images', brand: 'Minimax' },
} as const satisfies Record<ImageProtocol, { pluginID: string; brand: string }>

export function pluginProtocolIdentity(id: string) {
  return Object.values(imageProtocolIdentities).find(identity => identity.pluginID === id)
}
