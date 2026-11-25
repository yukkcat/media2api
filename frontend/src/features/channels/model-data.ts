import { OperatorError } from '@/shared/api/transport'
import { readList, readModelRevision, readPublicModel, readRoute, type PublicModel, type ModelRevision, type Route } from '@/shared/domain/models'

export type ChannelModel = { model: PublicModel; revision: ModelRevision; route: Route }
export type ChannelModelMapping = { public_id: string; upstream_model_id: string; expected_revision_id?: string }
export type DiscoveredModel = { id: string; display_name?: string }
export type Discovery = { object: 'list'; data: DiscoveredModel[]; protocol: 'OPENAI' | 'GEMINI' | 'MEDIA2API'; credential_id: string; fetched_at: string; truncated: boolean }

export function readChannelModels(value: unknown, tenantID: string, channelID: string) {
  return readList(value, item => {
    if (!item || typeof item !== 'object') throw new Error('invalid mapping')
    const row = item as Record<string, unknown>
    const model = readPublicModel(row.model, tenantID)
    const revision = readModelRevision(row.revision, tenantID, model.id)
    const route = readRoute(row.route, tenantID, revision.id)
    if (route.channel_id !== channelID || model.active_revision_id !== revision.id || revision.status !== 'PUBLISHED') throw new Error('invalid mapping scope')
    return { model, revision, route }
  })
}

export function readDiscovery(value: unknown, protocol: string, credentialID: string): Discovery {
  try {
    if (!value || typeof value !== 'object') throw new Error()
    const result = value as Discovery
    if (result.object !== 'list' || result.protocol !== protocol || !['OPENAI', 'GEMINI', 'MEDIA2API'].includes(result.protocol) || result.credential_id !== credentialID || typeof result.truncated !== 'boolean' || typeof result.fetched_at !== 'string' || !Number.isFinite(Date.parse(result.fetched_at)) || !Array.isArray(result.data) || result.data.length > 500) throw new Error()
    const seen = new Set<string>()
    for (const item of result.data) {
      if (!item || typeof item.id !== 'string' || !item.id.trim() || item.id.length > 256 || seen.has(item.id) || (item.display_name !== undefined && typeof item.display_name !== 'string')) throw new Error()
      seen.add(item.id)
    }
    return result
  } catch { throw new OperatorError(200, 'invalid_response', '上游模型目录格式不正确，可手动填写模型 ID。') }
}

export function channelModelState(row: ChannelModel, channelActive: boolean) {
  return channelActive && row.model.status === 'ACTIVE' && row.route.status === 'ACTIVE' ? '已映射' : '已停用'
}

export function modelPageURL(base: string, cursor?: string) {
  const params = new URLSearchParams({ limit: '50' })
  if (cursor) params.set('after', cursor)
  return `${base}?${params}`
}
