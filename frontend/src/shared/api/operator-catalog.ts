import { readRFC3339 as dateTime } from '@/shared/api/date-time'
import type { components } from '@/shared/api/generated'
import { OperatorError, operatorInt64 } from '@/shared/api/transport'
import { readDocumentation } from '@/shared/domain/plugin-documentation'
import { readProtocolFamily, type ProviderPlugin } from '@/shared/domain/plugins'
import { validExecutorIdentity, validPluginIdentity } from '@/shared/domain/plugin-identity'
import { protocolLabels } from '@/shared/domain/channel-protocols'
import type { Channel, Credential, ChannelRuntime, ChannelRuntimeMap } from '@/shared/domain/channels'
import type { PluginCatalogPage } from '@/shared/api/types'

export type { Channel, Credential, ChannelPage, ChannelRuntime, ChannelRuntimeMap, CreateChannel } from '@/shared/domain/channels'
export type { PluginSelection, ProviderPlugin } from '@/shared/domain/plugins'

function object(value: unknown): Record<string, unknown> {
  if (!value || typeof value !== 'object' || Array.isArray(value)) throw new Error('invalid object')
  return value as Record<string, unknown>
}
function text(value: unknown): string {
  if (typeof value !== 'string') throw new Error('invalid text')
  return value
}
function integer(value: unknown, minimum = 1): number {
  if (typeof value !== 'number' || !Number.isSafeInteger(value) || value < minimum) throw new Error('invalid integer')
  return value
}
function remoteOperations(value: unknown): number {
  const result = integer(value, 0)
  if (result > 1000000) throw new Error('invalid remote operation limit')
  return result
}
function status(value: unknown): Channel['status'] {
  if (value !== 'ACTIVE' && value !== 'DISABLED') throw new Error('invalid status')
  return value
}
function version(value: unknown): number | string {
  if (typeof value !== 'number' && typeof value !== 'string') throw new Error('invalid version')
  if (BigInt(operatorInt64(value).value) < 1n) throw new Error('invalid version')
  return value
}
function id(value: unknown, prefix: string): string {
  const result = text(value)
  if (!new RegExp(`^${prefix}_[0-9A-HJKMNP-TV-Z]{26}$`).test(result)) throw new Error('invalid id')
  return result
}
function nextCursor(page: Record<string, unknown>): string | undefined {
  if (!Object.hasOwn(page, 'next_after')) return undefined
  const value = text(page.next_after)
  return value || undefined
}
function guarded<T>(read: () => T, writing: boolean): T {
  try { return read() } catch {
    throw new OperatorError(200, 'invalid_response', writing ? '写入结果未知，请刷新列表核实后再操作。' : '管理服务返回的配置不完整，请检查服务版本。', null, null, writing)
  }
}

// Project only the public contract into the query cache, never opaque credential responses.
export function readChannel(value: unknown, tenant: string, writing = false): Channel {
  return guarded(() => {
    const item = object(value)
    if (item.tenant_id !== tenant || typeof item.protocol !== 'string' || !Object.hasOwn(protocolLabels, item.protocol)) throw new Error('invalid scope/protocol')
    const adapter = item.adapter_revision === undefined ? undefined : text(item.adapter_revision)
    if (adapter !== undefined && (!adapter.trim() || adapter.length > 256)) throw new Error('invalid adapter binding')
    const template = item.template_revision === undefined ? undefined : text(item.template_revision)
    const pluginID = item.plugin_id === undefined ? undefined : text(item.plugin_id)
    const pluginVersion = item.plugin_version === undefined ? undefined : text(item.plugin_version)
    if ((pluginID === undefined) !== (pluginVersion === undefined) || (pluginID !== undefined && !validPluginIdentity(pluginID, pluginVersion!))) throw new Error('invalid channel package identity')
    if (template !== undefined && (template.trim() !== template || template.length > 128 || (template && item.protocol !== 'CUSTOM'))) throw new Error('invalid template binding')
    const priority = item.priority === undefined ? 0 : integer(item.priority, 0)
    const weight = item.weight === undefined ? 1 : integer(item.weight, 1)
    return { id: id(item.id, 'chn'), tenant_id: tenant, name: text(item.name), protocol: item.protocol as Channel['protocol'],
      ...(adapter !== undefined ? { adapter_revision: adapter } : {}),
      ...(template !== undefined ? { template_revision: template } : {}),
      ...(pluginID !== undefined ? { plugin_id: pluginID, plugin_version: pluginVersion } : {}),
      ...(item.model_count !== undefined ? { model_count: integer(item.model_count, 0) } : {}),
      ...(item.base_url !== undefined ? { base_url: text(item.base_url) } : {}), status: status(item.status), config_version: version(item.config_version),
      max_remote_operations: remoteOperations(item.max_remote_operations),
      priority, weight,
      created_at: text(item.created_at), updated_at: text(item.updated_at) }
  }, writing)
}
export function readChannelRuntime(value: unknown, writing = false): ChannelRuntime {
  return guarded(() => {
    const item = object(value)
    const nonNegativeInteger = (key: string) => {
      const value = item[key]
      if (typeof value !== 'number' || !Number.isSafeInteger(value) || value < 0) throw new Error(`invalid ${key}`)
      return value
    }
    const limit = nonNegativeInteger('limit')
    const inFlight = nonNegativeInteger('in_flight')
    const available = nonNegativeInteger('available')
    if (available !== Math.max(0, limit - inFlight)) throw new Error('invalid available')
    return { in_flight: inFlight, limit, available, captured_at: dateTime(item.captured_at) }
  }, writing)
}
export function readChannelRuntimeBatch(value: unknown, channelIDs: readonly string[]): ChannelRuntimeMap {
  return guarded(() => {
    if (channelIDs.length < 1 || channelIDs.length > 100) throw new Error('invalid batch size')
    const expected = new Set(channelIDs.map(value => id(value, 'chn')))
    if (expected.size !== channelIDs.length) throw new Error('duplicate requested channel')
    const page = object(value)
    if (!Array.isArray(page.data) || page.data.length !== expected.size) throw new Error('invalid runtime batch')
    const snapshots: ChannelRuntimeMap = {}
    for (const raw of page.data) {
      const item = object(raw)
      const channelID = id(item.channel_id, 'chn')
      if (!expected.delete(channelID)) throw new Error('unexpected or duplicate channel')
      snapshots[channelID] = readChannelRuntime(item)
    }
    if (expected.size) throw new Error('missing channel')
    return snapshots
  }, false)
}
export function readCredential(value: unknown, tenant: string, channel: string, writing = false): Credential {
  return guarded(() => {
    const item = object(value)
    if (item.tenant_id !== tenant || item.channel_id !== channel || typeof item.secret_configured !== 'boolean') throw new Error('invalid scope/secret flag')
    return { id: id(item.id, 'cred'), tenant_id: tenant, channel_id: channel, name: text(item.name), secret_configured: item.secret_configured,
      ...(item.key_version !== undefined ? { key_version: text(item.key_version) } : {}), status: status(item.status), config_version: version(item.config_version),
      created_at: text(item.created_at), updated_at: text(item.updated_at) }
  }, writing)
}
export function readPage<T>(value: unknown, read: (item: unknown) => T): { object: 'list'; data: T[]; next_after?: string; total_count?: number } {
  return guarded(() => {
    const page = object(value)
    if (page.object !== 'list' || !Array.isArray(page.data)) throw new Error('invalid page')
    const after = nextCursor(page)
    const rawTotal = page.total_count
    const total = rawTotal === undefined ? undefined : typeof rawTotal === 'number' && Number.isSafeInteger(rawTotal) && rawTotal >= 0
      ? rawTotal
      : typeof rawTotal === 'string' && /^\d+$/.test(rawTotal) && Number.isSafeInteger(Number(rawTotal)) ? Number(rawTotal) : (() => { throw new Error('invalid total_count') })()
    return { object: 'list', data: page.data.map(read), ...(after ? { next_after: after } : {}), ...(total === undefined ? {} : { total_count: total }) }
  }, false)
}
/** Project the process plugin catalogue into a trusted, secret-free UI shape. */
export function readPluginPage(value: unknown, expectedKind?: components['schemas']['PluginKind']): PluginCatalogPage {
  return guarded(() => {
    const page = object(value)
    if (page.scope !== 'operator_process' || !Array.isArray(page.data)) throw new Error('invalid provider catalog')
    const snapshotID = text(page.snapshot_id)
    if (!snapshotID) throw new Error('missing snapshot')
    const after = nextCursor(page)
    const data = page.data.map((value): components['schemas']['PluginDescriptor'] => {
      const item = object(value)
      const manifest = object(item.manifest)
      const key = object(manifest.key)
      const binding = item.provider_binding === undefined ? undefined : object(item.provider_binding)
      if (key.kind !== 'client' && key.kind !== 'provider') throw new Error('invalid plugin kind')
      if (expectedKind && key.kind !== expectedKind) throw new Error('unexpected plugin kind')
      if (!['builtin', 'trusted', 'custom'].includes(String(item.origin)) || !Array.isArray(item.routes) || !Array.isArray(manifest.capabilities)) throw new Error('invalid plugin descriptor')
      if (manifest.lifecycle !== 'draft' && manifest.lifecycle !== 'published' && manifest.lifecycle !== 'retired') throw new Error('invalid lifecycle')
      const pluginID = text(key.id)
      const pluginVersion = text(key.version)
      const packageID = item.package_id === undefined ? undefined : text(item.package_id)
      if (packageID !== undefined && !validPluginIdentity(packageID, pluginVersion)) throw new Error('invalid package identity')
      const execution = item.execution_key === undefined ? undefined : object(item.execution_key)
      const executionKey = execution ? { kind: text(execution.kind), id: text(execution.id), version: text(execution.version) } : undefined
      if (executionKey && (executionKey.kind !== key.kind || !validExecutorIdentity(executionKey.id, executionKey.version))) throw new Error('invalid execution identity')
      const clientPermission = item.client_permission === undefined ? undefined : text(item.client_permission)
      const runtimeRevision = item.runtime_revision === undefined ? undefined : text(item.runtime_revision)
      const checksum = item.checksum === undefined ? undefined : text(item.checksum)
      if ((runtimeRevision === undefined) !== (checksum === undefined) || (runtimeRevision !== undefined && !/^[A-Za-z0-9][A-Za-z0-9._~-]{0,127}$/.test(runtimeRevision)) || (checksum !== undefined && !/^[a-f0-9]{64}$/.test(checksum))) throw new Error('invalid runtime identity')
      if (clientPermission !== undefined && (key.kind !== 'client' || !/^(?!CUSTOM_CLIENT$)([A-Z][A-Z0-9_]{0,63}|CUSTOM_CLIENT:[A-Za-z0-9][A-Za-z0-9._~-]{0,127})$/.test(clientPermission))) throw new Error('invalid client permission')
      const protocol = binding?.protocol === undefined ? undefined : text(binding.protocol)
      const adapterRevision = binding?.adapter_revision === undefined ? undefined : text(binding.adapter_revision)
      const templateRevision = binding?.template_revision === undefined ? undefined : text(binding.template_revision)
      if (templateRevision !== undefined && (templateRevision.length > 128 || templateRevision.trim() !== templateRevision || (templateRevision && protocol !== 'CUSTOM'))) throw new Error('invalid template binding')
      const documentation = readDocumentation(manifest.documentation)
      const protocolFamily = readProtocolFamily(manifest.protocol_family)
      if (!pluginID || !pluginVersion || (key.kind === 'provider' && (!protocol || !adapterRevision))) throw new Error('missing plugin identity')
      return { manifest: { key: { kind: key.kind as components['schemas']['PluginKind'], id: pluginID, version: pluginVersion }, api_version: text(manifest.api_version), schema_version: text(manifest.schema_version),
        name: text(manifest.name), ...(manifest.description !== undefined ? { description: text(manifest.description) } : {}), capabilities: manifest.capabilities.map(text), lifecycle: manifest.lifecycle, ...(documentation ? { documentation } : {}), ...(protocolFamily ? { protocol_family: protocolFamily } : {}) },
      origin: item.origin as ProviderPlugin['origin'], routes: item.routes.map(text), ...(packageID ? { package_id: packageID } : {}), ...(executionKey ? { execution_key: { ...executionKey, kind: executionKey.kind as components['schemas']['PluginKind'] } } : {}), ...(clientPermission ? { client_permission: clientPermission } : {}), ...(runtimeRevision ? { runtime_revision: runtimeRevision, checksum } : {}), ...(key.kind === 'provider' ? { provider_binding: { protocol: protocol!, adapter_revision: adapterRevision!, ...(templateRevision !== undefined ? { template_revision: templateRevision } : {}) } } : {}) }
    })
    return { data, snapshot_id: snapshotID, scope: 'operator_process', ...(after ? { next_after: after } : {}) }
  }, false)
}
export function readProviderPage(value: unknown): PluginCatalogPage {
  return readPluginPage(value, 'provider')
}
export function unique<T extends { id: string }>(items: T[]): T[] {
  return [...new Map(items.map(item => [item.id, item])).values()]
}
