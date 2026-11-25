import type { components } from '@/shared/api/generated'
import { OperatorError } from '@/shared/api/transport'
import { readPluginDefinitions, readPluginDocumentationFields, validPluginIdentity } from './protocol-plugin-data'

export type PluginReleasePreview = components['schemas']['PluginReleasePreview']
export type PluginReleaseInput = PluginReleasePreview['plugin']

export function readPluginRelease(value: unknown): PluginReleasePreview {
  try {
    if (!value || typeof value !== 'object') throw new Error()
    const item = value as PluginReleasePreview
    if (typeof item.sha256 !== 'string' || !/^[a-f0-9]{64}$/.test(item.sha256)
      || typeof item.source_url !== 'string' || item.source_url.length > 2048) throw new Error()
    const source = new URL(item.source_url)
    if (source.href !== item.source_url || source.protocol !== 'https:' || source.hostname !== 'raw.githubusercontent.com' || source.port
      || source.username || source.password || source.search || source.hash || source.pathname.includes('%')
      || !source.pathname.startsWith('/') || !source.pathname.endsWith('.json')) throw new Error()
    const plugin = item.plugin
    if (!plugin || typeof plugin.id !== 'string' || typeof plugin.version !== 'string' || !validPluginIdentity(plugin.id, plugin.version)) throw new Error()
    if (typeof plugin.name !== 'string' || !plugin.name.trim() || plugin.name.length > 256
      || typeof plugin.author !== 'string' || !plugin.author.trim() || plugin.author.length > 256
      || typeof plugin.description !== 'string' || plugin.description.length > 4096) throw new Error()
    const { client, provider } = readPluginDefinitions(plugin.client_definition, plugin.provider_definition)
    const documentation = readPluginDocumentationFields(plugin)
    if (typeof client.revision !== 'string' || !/^plugin-[a-f0-9]{64}$/.test(client.revision)) throw new Error()
    return { source_url: item.source_url, sha256: item.sha256, plugin: {
      id: plugin.id, name: plugin.name, author: plugin.author, version: plugin.version, description: plugin.description, client_definition: client, provider_definition: provider,
      ...documentation,
    } }
  } catch { throw new OperatorError(200, 'invalid_response', '插件包校验结果不完整，请重新读取。') }
}
