// Shared by Key format choices and the conversion preview. Protocol IDs remain
// stable when a display name changes; registered plugin details come from the API.
export const imageProtocolLabels = {
  OPENAI: 'OpenAI Images',
  GEMINI: 'Gemini Images',
  MEDIA2API: 'M2A OpenAI Images',
  QWEN_IMAGES: '千问 · OpenAI 兼容',
  QWEN_NATIVE_IMAGES: '千问 · DashScope 原生',
  SEEDREAM_IMAGES: '火山方舟 · 豆包 Seedream',
  GROK_IMAGES: 'Grok Images',
  WAN_IMAGES: '万相 · DashScope',
  IMAGEN_IMAGES: 'Google Imagen',
  IDEOGRAM_V4_IMAGES: 'Ideogram 4.0',
  JIMENG_IMAGES: '即梦 API',
  FLUX_IMAGES: 'FLUX · BFL',
  STABILITY_IMAGES: 'Stability AI',
  HUNYUAN_IMAGES: '腾讯混元',
  ZHIPU_IMAGES: '智谱 Images',
  RECRAFT_IMAGES: 'Recraft',
  FIREFLY_IMAGES: 'Adobe Firefly',
  MINIMAX_IMAGES: 'MiniMax Images',
} as const

export type ImageProtocol = keyof typeof imageProtocolLabels
export const clientProtocolLabels: Record<string, string> = {
  UNIFIED_ASYNC: 'M2A Async Jobs',
  ...imageProtocolLabels,
  CUSTOM_CLIENT: '自定义协议',
}
