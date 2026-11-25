import type { PluginDescriptor } from '@/shared/api/types'
import { clientProtocolLabels } from '@/shared/image-protocols'

/** Protocol IDs describe wire formats; display names are shared by every page. */
export function protocolDisplayName(protocol: string): string {
  const normalized = protocol.trim().toUpperCase()
  if (!normalized) return '—'
  if (Object.hasOwn(clientProtocolLabels, normalized)) return clientProtocolLabels[normalized]
  if (normalized === 'CUSTOM' || normalized.startsWith('CUSTOM_CLIENT:')) return '自定义协议'
  if (normalized === 'FAKE') return 'Fake · 测试'
  if (normalized === 'ARTIFACT_INGRESS') return '素材上传'
  return '未知协议'
}

/** Preserve declared names, including custom names; never infer them from IDs. */
export function pluginDisplayName(plugin: PluginDescriptor): string {
  return plugin.manifest.protocol_family?.name ?? plugin.manifest.name
}
