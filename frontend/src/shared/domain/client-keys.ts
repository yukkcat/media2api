import type { components } from '@/shared/api/generated'
import { OperatorError, operatorInt64 } from '@/shared/api/transport'

export type ClientKey = components['schemas']['ClientKey']
export type CreatedClientKey = components['schemas']['CreatedClientKey']
export type CreateClientKeyRequest = components['schemas']['CreateClientKeyRequest']

function object(value: unknown): Record<string, unknown> {
  if (!value || typeof value !== 'object' || Array.isArray(value)) throw new Error('invalid object')
  return value as Record<string, unknown>
}
function text(value: unknown): string { if (typeof value !== 'string') throw new Error('invalid text'); return value }
function id(value: unknown, prefix: string): string { const result = text(value); if (!new RegExp(`^${prefix}_[0-9A-HJKMNP-TV-Z]{26}$`).test(result)) throw new Error('invalid id'); return result }
function int64(value: unknown): number | string { if (typeof value !== 'number' && typeof value !== 'string') throw new Error('invalid int64'); operatorInt64(value); return value }
function validPermission(value: unknown): value is string {
  if (typeof value !== 'string') return false
  if (value.startsWith('CUSTOM_CLIENT:')) return /^[A-Za-z0-9][A-Za-z0-9._~-]{0,127}$/.test(value.slice('CUSTOM_CLIENT:'.length))
  return value !== 'CUSTOM_CLIENT' && /^[A-Z][A-Z0-9_]{0,63}$/.test(value)
}
function guarded<T>(read: () => T, writing: boolean): T { try { return read() } catch { throw new OperatorError(200, 'invalid_response', writing ? '写入结果未知，请刷新列表核实。' : '管理服务返回的接入 Key 不完整。', null, null, writing) } }

export function readClientKey(value: unknown, tenant: string, writing = false): ClientKey {
  return guarded(() => {
    const item = object(value)
    if (item.tenant_id !== tenant) throw new Error('invalid scope')
    const status = item.status
    if (status !== 'ACTIVE' && status !== 'DISABLED') throw new Error('invalid status')
    if (!Array.isArray(item.allowed_models) || !item.allowed_models.every(model => typeof model === 'string')) throw new Error('invalid allowed models')
    const protocol_mode = item.protocol_mode ?? 'ALL'
    const allowed_protocols = item.allowed_protocols ?? []
    if ((protocol_mode !== 'ALL' && protocol_mode !== 'SELECTED') || !Array.isArray(allowed_protocols) || allowed_protocols.length > 64 || !allowed_protocols.every(validPermission) || (protocol_mode === 'SELECTED' ? allowed_protocols.length === 0 : allowed_protocols.length !== 0)) throw new Error('invalid protocol policy')
    return { protocol_mode, allowed_protocols, id: id(item.id, 'ck'), tenant_id: tenant, key_prefix: text(item.key_prefix), status,
      config_version: int64(item.config_version),
      allowed_models: item.allowed_models as string[], created_at: text(item.created_at), updated_at: text(item.updated_at), ...(item.last_used_at !== undefined ? { last_used_at: text(item.last_used_at) } : {}) }
  }, writing)
}

export function readList<T>(value: unknown, read: (item: unknown) => T): { object: 'list'; data: T[]; next_after?: string } {
  return guarded(() => { const page = object(value); if (page.object !== 'list' || !Array.isArray(page.data)) throw new Error('invalid page'); if (page.next_after !== undefined && typeof page.next_after !== 'string') throw new Error('invalid cursor'); return { object: 'list', data: page.data.map(read), ...(page.next_after ? { next_after: page.next_after } : {}) } }, false)
}

export function formatInteger(value: number | string): string { return new Intl.NumberFormat('zh-CN').format(Number(value)) }
export function formatDate(value?: string): string { if (!value) return '从未使用'; const date = new Date(value); return Number.isNaN(date.valueOf()) ? value : date.toLocaleString('zh-CN', { dateStyle: 'medium', timeStyle: 'short' }) }
