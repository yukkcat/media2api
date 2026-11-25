import type { components } from '@/shared/api/generated'
import { providerBindingKey, unifiedAsyncAdapterRevision, type ProviderPlugin } from './plugins'
import { pluginDisplayName, protocolDisplayName } from './protocol-display'

export type Channel = components['schemas']['Channel']
export type Credential = components['schemas']['Credential']
export type ChannelPage = components['schemas']['ChannelPage']
export type ChannelRuntime = components['schemas']['ChannelRuntime']
export type ChannelRuntimeMap = Record<string, ChannelRuntime>
export type CreateChannel = components['schemas']['CreateChannelRequest']

export { protocolLabels } from './channel-protocols'

export function channelPlugin(channel: Channel, plugins: ProviderPlugin[]): ProviderPlugin | undefined {
  const binding = providerBindingKey(channel)
  const matchesBinding = (plugin: ProviderPlugin) => plugin.provider_binding && providerBindingKey(plugin.provider_binding) === binding
  if (channel.plugin_id && channel.plugin_version) {
    return plugins.find(plugin => channelBoundToPlugin(channel, plugin))
  }
  return plugins.find(plugin => !plugin.package_id && matchesBinding(plugin))
    // Seeded baseline packages replace the catalog entry at the same key. That
    // unchanged key can label an older native channel without pinning it.
    ?? plugins.find(plugin => plugin.execution_key && plugin.execution_key.kind === plugin.manifest.key.kind && plugin.execution_key.id === plugin.manifest.key.id && plugin.execution_key.version === plugin.manifest.key.version && matchesBinding(plugin))
    // A JSON template revision identifies one immutable package version. Native
    // executors can be shared by multiple packages, so never infer theirs.
    ?? (channel.template_revision ? plugins.find(matchesBinding) : undefined)
}

export function channelPluginName(channel: Channel, plugins: ProviderPlugin[]): string {
  const plugin = channelPlugin(channel, plugins)
  return plugin ? pluginDisplayName(plugin) : channelProtocolName(channel)
}

export function channelProtocolName(channel: Channel): string {
  // The two Media2API formats share a channel protocol ID but have exact adapters.
  return protocolDisplayName(channel.adapter_revision === unifiedAsyncAdapterRevision ? 'UNIFIED_ASYNC' : channel.protocol)
}

export function channelBoundToPlugin(channel: Channel, plugin: ProviderPlugin): boolean {
  if (!plugin.provider_binding || providerBindingKey(channel) !== providerBindingKey(plugin.provider_binding)) return false
  return plugin.package_id
    ? channel.plugin_id === plugin.package_id && channel.plugin_version === plugin.manifest.key.version
    : !channel.plugin_id
}

export function channelPluginSelectionKey(plugin: ProviderPlugin): string {
  return plugin.package_id ? JSON.stringify(['package', plugin.package_id, plugin.manifest.key.version]) : providerBindingKey(plugin.provider_binding!)
}

export function channelPluginPackage(plugin?: ProviderPlugin): { plugin_id: string; plugin_version: string } {
  return { plugin_id: plugin?.package_id ?? '', plugin_version: plugin?.package_id ? plugin.manifest.key.version : '' }
}

export function channelPluginFilter(channel: Channel, plugins: ProviderPlugin[] = []): string {
  if (channel.plugin_id && channel.plugin_version) return JSON.stringify(['package', channel.plugin_id, channel.plugin_version])
  const plugin = channelPlugin(channel, plugins)
  return plugin ? channelPluginSelectionKey(plugin) : providerBindingKey(channel)
}

export function pluginBaseURL(plugin?: ProviderPlugin): string {
  const field = plugin?.manifest.documentation?.overview.find(item => item.name === '渠道 Base URL' || item.name === 'Base URL')
  return field?.value.split(/[；\s]/)[0] ?? (plugin?.origin === 'builtin'
    ? ({ 'openai-images': 'https://api.openai.com/v1', 'gemini-images': 'https://generativelanguage.googleapis.com' }[plugin.manifest.key.id] ?? '')
    : '')
}

export function channelBaseURLHint(protocol?: string): string {
  if (protocol === 'OPENAI' || protocol === 'MEDIA2API') return '保留供应商要求的 API 前缀（如 /v1）；不要包含 /images/generations 等具体接口路径。'
  if (protocol === 'GEMINI') return '填写服务根地址，不包含 /v1beta 等版本路径；版本由插件配置添加。'
  return '填写供应商或代理提供的 API 基础地址，不包含具体生图接口路径。'
}
