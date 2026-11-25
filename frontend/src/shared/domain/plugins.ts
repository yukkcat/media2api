import type { components } from '@/shared/api/generated'
import { OperatorError } from '@/shared/api/transport'
import { compareProtocolPlugins } from './plugin-order'
import { protocolLabels } from './channel-protocols'
import { pluginDisplayName } from './protocol-display'

export type ProviderPlugin = components['schemas']['PluginDescriptor']
export type PluginProtocolFamily = components['schemas']['PluginProtocolFamily']
export type PluginFamilyCategory = PluginProtocolFamily['category']
export type PluginSelection = { id: string; version: string }

export const unifiedAsyncAdapterRevision = 'media2api-unified-async-v1'

function invalidCatalog(): never {
  throw new OperatorError(200, 'invalid_response', '管理服务返回的插件家族信息不一致，请检查服务版本。')
}

function familyText(value: unknown): string {
  if (typeof value !== 'string' || !value || value.trim() !== value || new TextEncoder().encode(value).length > 256 || /[\p{Cc}\p{Cs}]/u.test(value)) invalidCatalog()
  return value
}

/** Project explicit family metadata without repairing an invalid declaration. */
export function readProtocolFamily(value: unknown): PluginProtocolFamily | undefined {
  if (value === undefined) return undefined
  if (!value || typeof value !== 'object' || Array.isArray(value)) invalidCatalog()
  const family = value as Record<string, unknown>
  const id = familyText(family.id)
  if (!/^[a-z0-9][a-z0-9._-]*\/[a-z0-9][a-z0-9._-]*$/u.test(id)) invalidCatalog()
  const name = familyText(family.name)
  const author = familyText(family.author)
  if (family.category !== 'official' && family.category !== 'platform' && family.category !== 'custom') invalidCatalog()
  return { id, name, category: family.category, author }
}

export function pluginSelectionKey(plugin: PluginSelection): string { return JSON.stringify([plugin.id, plugin.version]) }

export function pluginOptionLabel(plugin: ProviderPlugin): string {
  const name = pluginDisplayName(plugin)
  const version = plugin.manifest.key.version
  return name.toLowerCase().includes(version.toLowerCase()) ? name : `${name} · ${version}`
}

export function providerBindingKey(binding: { protocol: string; adapter_revision?: string; template_revision?: string }): string {
  return JSON.stringify([binding.protocol, binding.adapter_revision ?? '', binding.template_revision ?? ''])
}

export function availableProviderPlugins(entries: ProviderPlugin[]): ProviderPlugin[] {
  return [...new Map(entries.filter(item => item.manifest.key.kind === 'provider'
    && item.manifest.lifecycle === 'published'
    && item.manifest.capabilities.some(capability => capability.startsWith('image.') || capability.startsWith('video.') || capability === 'job.async')
    && !!item.provider_binding
    && Object.hasOwn(protocolLabels, item.provider_binding.protocol))
    .map(item => [pluginSelectionKey(item.manifest.key), item])).values()].sort(compareProtocolPlugins)
}
