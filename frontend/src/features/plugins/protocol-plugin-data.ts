import { parse, stringify } from 'lossless-json'
import type { components } from '@/shared/api/generated'
import { OperatorError, operatorInt64 } from '@/shared/api/transport'
import { validExecutorIdentity, validPluginIdentity } from '@/shared/domain/plugin-identity'
export { validPluginIdentity } from '@/shared/domain/plugin-identity'

export type ProtocolPluginRecord = Omit<components['schemas']['ProtocolPlugin'], 'draft_version'> & { draft_version: number | string }
export type PluginIdentity = { id: string; version: string }
export type PluginDocumentation = components['schemas']['PluginDocumentation']
export const pluginDocumentationFields = ['documentation', 'client_documentation', 'provider_documentation'] as const
export type PluginDocumentationField = typeof pluginDocumentationFields[number]
export const pluginExecutorUnavailableMessage = '此协议包所需的执行器不可用，请先升级 Media2API 或部署所需版本，再重试。'
export const pluginJSON = (value: unknown) => stringify(value, null, 2) ?? ''
export const protocolPluginPath = ({ id, version }: PluginIdentity) => `/operator/v1/protocol-plugins/${encodeURIComponent(id)}/versions/${encodeURIComponent(version)}`

export function pluginErrorMessage(cause: unknown, fallback: string): string {
  if (cause instanceof OperatorError && cause.code === 'plugin_executor_unavailable') return pluginExecutorUnavailableMessage
  if (cause instanceof OperatorError && cause.code === 'plugin_state_conflict') return '该协议包版本已在本地存在或不可覆盖，请重新读取列表刷新状态。'
  if (cause instanceof OperatorError && cause.code === 'plugin_version_conflict') return '协议包索引或本地版本已变更，请重新检查后再试。'
  return cause instanceof Error ? cause.message : fallback
}

export function parsePluginDefinition(text: string): Record<string, unknown> {
  if (new TextEncoder().encode(text).length > 65536) throw new Error('每个接口定义不能超过 64 KiB。')
  let value: unknown
  try { value = parse(text) } catch { throw new Error('接口定义 JSON 无效，请检查括号、引号和逗号。') }
  if (!value || typeof value !== 'object' || Array.isArray(value)) throw new Error('接口定义必须是 JSON 对象。')
  return value as Record<string, unknown>
}

export function parsePluginDocumentation(text: string): PluginDocumentation {
  let value: unknown
  try { value = parse(text) } catch { throw new Error('插件资料 JSON 无效，请检查括号、引号和逗号。') }
  if (!value || typeof value !== 'object' || Array.isArray(value)) throw new Error('插件资料必须是 JSON 对象。')
  if (new TextEncoder().encode(stringify(value) ?? '').length > 128 * 1024) throw new Error('插件资料不能超过 128 KiB。')
  const documentation = value as Partial<PluginDocumentation>
  if (documentation.schema_version !== 'v1' || typeof documentation.summary !== 'string' || typeof documentation.audience !== 'string'
    || !Array.isArray(documentation.overview) || !Array.isArray(documentation.models) || !Array.isArray(documentation.operations) || !Array.isArray(documentation.examples)) {
    throw new Error('插件资料需要包含 v1 版本、简介、适用对象、概览、模型、接口和示例。')
  }
  return value as PluginDocumentation
}

/** Keep package definitions paired while allowing the installed executor's two exact keys to differ. */
export function readPluginDefinitions(clientValue: unknown, providerValue: unknown, revision?: string) {
  const client = parsePluginDefinition(pluginJSON(clientValue))
  const provider = parsePluginDefinition(pluginJSON(providerValue))
  if (typeof client.revision !== 'string' || provider.revision !== client.revision || (revision !== undefined && client.revision !== revision)) throw new Error('两个接口定义需要使用同一个运行修订号。')
  const references = [client, provider].map(definition => {
    if (!Object.hasOwn(definition, 'executor')) return false
    const executor = definition.executor as { id?: unknown; version?: unknown } | null
    if (!executor || typeof executor !== 'object' || Array.isArray(executor)
      || Object.keys(definition).some(key => key !== 'revision' && key !== 'executor')
      || Object.keys(executor).some(key => key !== 'id' && key !== 'version')
      || typeof executor.id !== 'string' || typeof executor.version !== 'string'
      || !validExecutorIdentity(executor.id, executor.version)) throw new Error('执行器引用需要精确的插件 ID 和版本，且不能混入 JSON 转换定义。')
    return true
  })
  if (references[0] !== references[1]) throw new Error('请求接口和渠道接口需要同时使用执行器引用，或同时使用 JSON 转换定义。')
  return { client, provider }
}

export function readPluginDocumentationFields(item: Partial<Record<PluginDocumentationField, unknown>>): Partial<Record<PluginDocumentationField, PluginDocumentation>> {
  return Object.fromEntries(pluginDocumentationFields.flatMap(field => item[field] === undefined ? [] : [[field, parsePluginDocumentation(pluginJSON(item[field]))]]))
}

export function readProtocolPlugin(value: unknown, identity?: PluginIdentity, writing = false): ProtocolPluginRecord {
  try {
    if (!value || typeof value !== 'object') throw new Error()
    const item = value as ProtocolPluginRecord
    if (!validPluginIdentity(item.id, item.version) || (identity && (item.id !== identity.id || item.version !== identity.version))) throw new Error()
    if (typeof item.name !== 'string' || !item.name.trim() || typeof item.author !== 'string' || !item.author.trim() || typeof item.description !== 'string') throw new Error()
    if (!['DRAFT', 'PUBLISHED', 'RETIRED'].includes(item.status) || !/^plugin-[a-f0-9]{64}$/.test(item.runtime_revision)) throw new Error()
    if (BigInt(operatorInt64(item.draft_version).value) < 1n) throw new Error()
    const parseDate = (value: unknown) => {
      if (typeof value !== 'string') throw new Error()
      const timestamp = Date.parse(value)
      if (!Number.isFinite(timestamp)) throw new Error()
      return timestamp
    }
    const createdAt = parseDate(item.created_at)
    const updatedAt = parseDate(item.updated_at)
    if (updatedAt < createdAt) throw new Error()
    const publishedAt = item.published_at === undefined ? undefined : parseDate(item.published_at)
    const retiredAt = item.retired_at === undefined ? undefined : parseDate(item.retired_at)
    if (publishedAt !== undefined && publishedAt < createdAt) throw new Error()
    if (retiredAt !== undefined && (publishedAt === undefined || retiredAt < publishedAt)) throw new Error()
    if (item.status === 'DRAFT' && (publishedAt !== undefined || retiredAt !== undefined)) throw new Error()
    if (item.status === 'PUBLISHED' && (publishedAt === undefined || retiredAt !== undefined)) throw new Error()
    if (item.status === 'RETIRED' && (publishedAt === undefined || retiredAt === undefined)) throw new Error()
    if (item.executor_available !== undefined && typeof item.executor_available !== 'boolean') throw new Error()
    readPluginDefinitions(item.client_definition, item.provider_definition, item.runtime_revision)
    readPluginDocumentationFields(item)
    return item
  } catch { throw new OperatorError(200, 'invalid_response', writing ? '写入结果需要核实，请重新读取此版本。' : '插件记录不完整，请刷新重试。', null, null, writing) }
}

export function readProtocolPlugins(value: unknown): ProtocolPluginRecord[] {
  const page = value as { data?: unknown[] }
  if (!page || !Array.isArray(page.data)) throw new OperatorError(200, 'invalid_response', '插件列表不完整，请刷新重试。')
  const records = page.data.map(item => readProtocolPlugin(item))
  if (new Set(records.map(item => JSON.stringify([item.id, item.version]))).size !== records.length) throw new OperatorError(200, 'invalid_response', '插件列表存在重复版本，请刷新重试。')
  return records
}

// Both adapters describe the same wire format. They are saved and published
// together; the server assigns their shared immutable runtime revision.
export const starterClient = {
  revision: 'plugin-draft', mode: 'sync',
  request: { kind: 'image', operation: 'generate', model_path: 'model', prompt_path: 'prompt', count_path: 'n' },
  response: {
    projection: 'base64',
    accepted: { id: { $ref: 'job.id' }, status: 'accepted' },
    pending: { id: { $ref: 'job.id' }, status: 'pending' },
    succeeded: { data: { $for_each: { path: 'job.artifacts', item: { b64_json: { $ref: 'artifact.base64' } } } } },
    failed: { status: 'failed' }, canceled: { status: 'canceled' },
  },
}
export const starterProvider = {
  revision: 'plugin-draft', protocol: 'CUSTOM', image_contract: 'image.request/0.1.0-draft.1',
  capability: { kinds: ['image'], operations: { generate: { minimum_inputs: 0, maximum_inputs: 0 } } },
  submit: {
    method: 'POST', path: '/v1/images/generations',
    body: { model: { $ref: 'route.model' }, prompt: { $ref: 'request.prompt' }, n: { $ref: 'request.output.count' } },
    response: { outputs: { items_path: 'data', data_path: 'b64_json', encoding: 'base64' } },
  },
}
