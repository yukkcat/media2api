import type { PluginRuntimeStatus } from '@/shared/api/types'
import { OperatorError } from '@/shared/api/transport'
import { readRFC3339 } from '@/shared/api/date-time'

function record(value: unknown): Record<string, unknown> {
  if (!value || typeof value !== 'object' || Array.isArray(value)) throw new Error()
  return value as Record<string, unknown>
}
function text(value: unknown, max: number) {
  if (typeof value !== 'string' || value.length > max) throw new Error()
  return value
}
function timestamp(value: unknown) {
  return readRFC3339(text(value, 64))
}
export function readPluginRuntime(value: unknown): PluginRuntimeStatus {
  try {
    const result = record(value)
    if (!Array.isArray(result.nodes) || result.nodes.length > 256) throw new Error()
    const seen = new Set<string>()
    const nodes = result.nodes.map(value => {
      const node = record(value)
      const id = text(node.id, 32)
      if (!/^[a-f0-9]{32}$/.test(id) || seen.has(id)) throw new Error()
      seen.add(id)
      const liveness = node.liveness as PluginRuntimeStatus['nodes'][number]['liveness']
      const state = node.state as PluginRuntimeStatus['nodes'][number]['state']
      if (!['online', 'stale', 'stopped'].includes(liveness) || !['loaded', 'missing', 'mismatch'].includes(state)) throw new Error()
      const revision = node.revision === undefined ? undefined : text(node.revision, 128)
      const checksum = node.checksum === undefined ? undefined : text(node.checksum, 64)
      if ((revision === undefined) !== (checksum === undefined) || (revision !== undefined && !/^[A-Za-z0-9][A-Za-z0-9._~-]{0,127}$/.test(revision)) || (checksum !== undefined && !/^[a-f0-9]{64}$/.test(checksum))) throw new Error()
      if (node.accepts_new !== undefined && typeof node.accepts_new !== 'boolean') throw new Error()
      const host = text(node.host, 256)
      if (!host.trim()) throw new Error()
      return { id, host, build: text(node.build, 512), started_at: timestamp(node.started_at), last_seen_at: timestamp(node.last_seen_at), liveness, state,
        ...(revision !== undefined ? { revision, checksum } : {}), ...(node.accepts_new !== undefined ? { accepts_new: node.accepts_new as boolean } : {}) }
    })
    return { observed_at: timestamp(result.observed_at), nodes }
  } catch { throw new OperatorError(200, 'invalid_response', '节点状态数据不完整，请重新读取。') }
}
