import type { components } from '@/shared/api/generated'
import { OperatorError, operatorInt64 } from '@/shared/api/transport'
import { validPluginIdentity } from './protocol-plugin-data'

export type PluginSource = components['schemas']['PluginSource']
export const DEFAULT_PLUGIN_SOURCE_URL = 'https://raw.githubusercontent.com/yukkcat/media2api/main/plugins/index.json'
export const pluginSourcePath = (id: string) => '/operator/v1/plugin-sources/' + encodeURIComponent(id)
const digest = (value: unknown): value is string => typeof value === 'string' && /^[a-f0-9]{64}$/.test(value)
function githubFile(value: unknown): string {
  if (typeof value !== 'string') throw new Error()
  const url = new URL(value)
  if (url.href !== value || url.protocol !== 'https:' || url.hostname !== 'raw.githubusercontent.com' || url.port || url.search || url.hash || url.username || url.password
    || !/^\/[A-Za-z0-9._-]+\/[A-Za-z0-9._-]+\/[A-Za-z0-9._-]+\/(?:[A-Za-z0-9._-]+\/)*[A-Za-z0-9._-]+\.json$/.test(url.pathname)
    || url.pathname.split('/').some(part => part === '.' || part === '..')) throw new Error()
  return url.pathname.split('/').slice(1, 3).join('/')
}
export function readPluginSource(value: unknown, writing = false): PluginSource {
  try {
    if (!value || typeof value !== 'object') throw new Error()
    const source = value as PluginSource
    if (!digest(source.id) || !digest(source.sha256) || typeof source.name !== 'string' || !source.name.trim() || source.name.length > 256
      || typeof source.checked_at !== 'string' || !Number.isFinite(Date.parse(source.checked_at)) || BigInt(operatorInt64(source.version).value) < 1n
      || !Array.isArray(source.entries) || source.entries.length > 100 || !Array.isArray(source.imports) || source.imports.length > 100) throw new Error()
    const repo = githubFile(source.url)
    const identities = new Set<string>()
    for (const entry of source.entries) {
      if (!entry || !validPluginIdentity(entry.id, entry.version) || typeof entry.name !== 'string' || !entry.name.trim() || entry.name.length > 256
        || !digest(entry.sha256) || githubFile(entry.url) !== repo || (entry.description !== undefined && typeof entry.description !== 'string')) throw new Error()
      const identity = JSON.stringify([entry.id, entry.version])
      if (identities.has(identity)) throw new Error()
      identities.add(identity)
    }
    const imported = new Set<string>()
    for (const entry of source.imports) {
      if (!entry || !validPluginIdentity(entry.plugin_id, entry.version) || !digest(entry.sha256) || githubFile(entry.source_url) !== repo || typeof entry.imported_at !== 'string' || !Number.isFinite(Date.parse(entry.imported_at))) throw new Error()
      const identity = JSON.stringify([entry.plugin_id, entry.version])
      if (imported.has(identity)) throw new Error()
      imported.add(identity)
    }
    return source
  } catch { throw new OperatorError(200, 'invalid_response', writing ? '插件来源写入结果需要核实，请重新读取。' : '插件来源数据不完整，请重新读取。', null, null, writing) }
}
export function readPluginSources(value: unknown): PluginSource[] {
  const data = (value as { data?: unknown[] } | null)?.data
  if (!Array.isArray(data) || data.length > 32) throw new OperatorError(200, 'invalid_response', '插件来源列表不完整，请重新读取。')
  const sources = data.map(item => readPluginSource(item))
  if (new Set(sources.map(item => item.id)).size !== sources.length) throw new OperatorError(200, 'invalid_response', '插件来源列表包含重复记录。')
  return sources
}
