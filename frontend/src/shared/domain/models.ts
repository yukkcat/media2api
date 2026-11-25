import type { components } from '@/shared/api/generated'
import { OperatorError, operatorInt64 } from '@/shared/api/transport'

export type PublicModel = components['schemas']['PublicModel']
export type ModelRevision = components['schemas']['ModelRevision']
export type Route = components['schemas']['Route']
export type ModelRouting = components['schemas']['ModelRouting']
export type ModelRuntime = components['schemas']['ModelRuntime']
export type ModelRuntimeMap = Record<string, ModelRuntime>
export type Capabilities = components['schemas']['Capabilities']
export type CreatePublicModelRequest = components['schemas']['CreatePublicModelRequest']
export type CreateModelRevisionRequest = components['schemas']['CreateModelRevisionRequest']
export type CreateRouteRequest = components['schemas']['CreateRouteRequest']
export type RouteSimulation = components['schemas']['RouteSimulation']
export type RouteSimulationRequest = components['schemas']['RouteSimulationRequest']

export function readModelRuntimeBatch(value: unknown, modelIDs: readonly string[]): ModelRuntimeMap {
  return guarded(() => {
    if (modelIDs.length < 1 || modelIDs.length > 100) throw new Error('invalid batch size')
    const expected = new Set(modelIDs.map(value => id(value, 'pm')))
    if (expected.size !== modelIDs.length) throw new Error('duplicate requested model')
    const page = object(value)
    if (!Array.isArray(page.data) || page.data.length !== expected.size) throw new Error('invalid runtime batch')
    const snapshots: ModelRuntimeMap = {}
    for (const raw of page.data) {
      const item = object(raw)
      const modelID = id(item.model_id, 'pm')
      if (!expected.delete(modelID)) throw new Error('unexpected or duplicate model')
      const current = integer(item.current_concurrency)
      const captured = text(item.captured_at)
      if (!captured) throw new Error('invalid captured timestamp')
      snapshots[modelID] = { model_id: modelID, current_concurrency: current, captured_at: captured }
    }
    if (expected.size) throw new Error('missing model')
    return snapshots
  }, false)
}

export function modelRoutingStatus(
  entry: { model: PublicModel; revision?: ModelRevision | null; routes: Route[] },
  channels: ReadonlyMap<string, Pick<components['schemas']['Channel'], 'status'>>,
): { label: string; status: 'online' | 'offline' } {
  if (entry.model.status !== 'ACTIVE') return { label: '已停用', status: 'offline' }
  if (!entry.revision || entry.revision.status !== 'PUBLISHED') return { label: '未发布', status: 'offline' }
  if (!entry.routes.length) return { label: '未绑定渠道', status: 'offline' }
  const configured = entry.routes.some(route => route.status === 'ACTIVE' && channels.get(route.channel_id)?.status === 'ACTIVE')
  return configured ? { label: '已配置', status: 'online' } : { label: '无可用渠道', status: 'offline' }
}

function object(value: unknown): Record<string, unknown> {
  if (!value || typeof value !== 'object' || Array.isArray(value)) throw new Error('invalid object')
  return value as Record<string, unknown>
}
function text(value: unknown): string {
  if (typeof value !== 'string') throw new Error('invalid text')
  return value
}
function integer(value: unknown, minimum = 0): number {
  if (typeof value !== 'number' || !Number.isSafeInteger(value) || value < minimum) throw new Error('invalid integer')
  return value
}
function id(value: unknown, prefix: string): string {
  const result = text(value)
  if (!new RegExp(`^${prefix}_[0-9A-HJKMNP-TV-Z]{26}$`).test(result)) throw new Error('invalid id')
  return result
}
function int64(value: unknown, minimum = 0): number | string {
  if (typeof value !== 'number' && typeof value !== 'string') throw new Error('invalid version')
  if (BigInt(operatorInt64(value).value) < BigInt(minimum)) throw new Error('invalid integer')
  return value
}
function guarded<T>(read: () => T, writing: boolean): T {
  try { return read() } catch {
    throw new OperatorError(200, 'invalid_response', writing ? '写入结果未知，请刷新列表核实。' : '管理服务返回的模型配置不完整。', null, null, writing)
  }
}

export function readPublicModel(value: unknown, tenant: string, writing = false): PublicModel {
  return guarded(() => {
    const item = object(value)
    if (item.tenant_id !== tenant) throw new Error('invalid scope')
    const status = item.status
    if (status !== 'ACTIVE' && status !== 'DISABLED') throw new Error('invalid status')
    return { id: id(item.id, 'pm'), tenant_id: tenant, public_id: text(item.public_id), status,
      ...(item.active_revision_id !== undefined ? { active_revision_id: id(item.active_revision_id, 'mr') } : {}),
      created_at: text(item.created_at), updated_at: text(item.updated_at) }
  }, writing)
}

function readCapabilities(value: unknown): Capabilities {
  const item = object(value)
  const mediaKind = item.media_kind
  if (mediaKind !== 'image' && mediaKind !== 'video') throw new Error('invalid media kind')
  if (!Array.isArray(item.operations) || !item.operations.every(operation => operation === 'generate' || operation === 'edit' || operation === 'variation' || operation === 'upscale')) throw new Error('invalid operations')
  const operations = item.operations as Capabilities['operations']
  return { media_kind: mediaKind, operations, max_outputs: integer(item.max_outputs, 1), max_inputs: integer(item.max_inputs),
    max_width: integer(item.max_width), max_height: integer(item.max_height), max_duration_seconds: typeof item.max_duration_seconds === 'number' ? item.max_duration_seconds : 0,
    supports_mask: item.supports_mask === true, allowed_aspect_ratios: Array.isArray(item.allowed_aspect_ratios) ? item.allowed_aspect_ratios.map(text) : [],
    allowed_qualities: Array.isArray(item.allowed_qualities) ? item.allowed_qualities.map(text) : [], allowed_provider_options: Array.isArray(item.allowed_provider_options) ? item.allowed_provider_options.map(text) : [] }
}

export function readModelRevision(value: unknown, tenant: string, publicModelID: string, writing = false): ModelRevision {
  return guarded(() => {
    const item = object(value)
    if (item.tenant_id !== tenant || item.public_model_id !== publicModelID) throw new Error('invalid scope')
    const status = item.status
    if (status !== 'PUBLISHED' && status !== 'RETIRED') throw new Error('invalid status')
    return { id: id(item.id, 'mr'), tenant_id: tenant, public_model_id: publicModelID, revision: integer(item.revision, 1), status,
      scheduling_domain_id: text(item.scheduling_domain_id), capabilities: readCapabilities(item.capabilities), created_at: text(item.created_at) }
  }, writing)
}

export function readRoute(value: unknown, tenant: string, revisionID: string, writing = false): Route {
  return guarded(() => {
    const item = object(value)
    if (item.tenant_id !== tenant || item.model_revision_id !== revisionID) throw new Error('invalid scope')
    const status = item.status
    if (status !== 'ACTIVE' && status !== 'DISABLED') throw new Error('invalid status')
    return { tenant_id: tenant, model_revision_id: revisionID, channel_id: id(item.channel_id, 'chn'), priority: integer(item.priority), weight: integer(item.weight, 1),
      upstream_model_id: text(item.upstream_model_id), adapter_revision: text(item.adapter_revision), ...(item.template_revision !== undefined ? { template_revision: text(item.template_revision) } : {}),
      ...(item.current_concurrency !== undefined ? { current_concurrency: integer(item.current_concurrency) } : {}), status, created_at: text(item.created_at) }
  }, writing)
}

export function readList<T>(value: unknown, read: (item: unknown) => T): { object: 'list'; data: T[]; next_after?: string } {
  return guarded(() => {
    const page = object(value)
    if (page.object !== 'list' || !Array.isArray(page.data)) throw new Error('invalid page')
    if (page.next_after !== undefined && typeof page.next_after !== 'string') throw new Error('invalid cursor')
    return { object: 'list', data: page.data.map(read), ...(page.next_after ? { next_after: page.next_after } : {}) }
  }, false)
}

/** Read the bounded model-routing projection returned by the operator API. */
export function readModelRouting(value: unknown, tenant: string, writing = false): ModelRouting {
  return guarded(() => {
    const item = object(value)
    const model = readPublicModel(item.model, tenant, writing)
    const revision = item.revision == null ? undefined : readModelRevision(item.revision, tenant, model.id, writing)
    if (!Array.isArray(item.routes)) throw new Error('invalid routes')
    const routes = item.routes.map(route => readRoute(route, tenant, revision?.id ?? '', writing))
    if (revision === undefined && routes.length > 0) throw new Error('routes without revision')
    return { model, ...(revision ? { revision } : {}), routes,
      ...(item.current_concurrency !== undefined ? { current_concurrency: integer(item.current_concurrency) } : {}),
      ...(item.runtime_captured_at !== undefined ? { runtime_captured_at: text(item.runtime_captured_at) } : {}) }
  }, writing)
}

export function readRouteSimulation(value: unknown, writing = false): RouteSimulation {
  return guarded(() => {
    const item = object(value)
    const tenantID = id(item.tenant_id, 'ten')
    const revisionID = id(item.model_revision_id, 'mr')
    if (typeof item.policy_revision !== 'string' || typeof item.selection_seed !== 'string') throw new Error('invalid simulation identity')
    if (item.outcome !== 'SELECTED' && item.outcome !== 'REJECTED' && item.outcome !== 'UNAVAILABLE') throw new Error('invalid simulation outcome')
    if (!Array.isArray(item.evaluations) || !Array.isArray(item.exclusions) || typeof item.channel_candidates_truncated !== 'boolean' || typeof item.health_applied !== 'boolean') throw new Error('invalid simulation evidence')
    const optionalText = (key: string) => item[key] === undefined ? undefined : text(item[key])
    const route = item.route === undefined ? undefined : readRouteSnapshot(item.route)
    const rejectionIssue = item.rejection_issue === undefined ? undefined : readCapabilityIssue(item.rejection_issue)
    const evaluations = item.evaluations.map(readRouteEvaluation)
    const exclusions = item.exclusions.map(readRouteExclusion)
    return {
      tenant_id: tenantID,
      model_revision_id: revisionID,
      policy_revision: item.policy_revision,
      selection_seed: item.selection_seed,
      outcome: item.outcome,
      ...(route ? { route } : {}),
      ...(rejectionIssue ? { rejection_issue: rejectionIssue } : {}),
      evaluations,
      exclusions,
      channel_candidates_truncated: item.channel_candidates_truncated,
      ...(optionalText('unavailable_reason') ? { unavailable_reason: optionalText('unavailable_reason') } : {}),
      health_applied: item.health_applied,
      ...(optionalText('health_generation') ? { health_generation: optionalText('health_generation') } : {}),
      ...(optionalText('health_captured_at') ? { health_captured_at: optionalText('health_captured_at') } : {}),
      ...(optionalText('retry_at') ? { retry_at: optionalText('retry_at') } : {}),
    }
  }, writing)
}

function readRouteSnapshot(value: unknown): RouteSimulation['route'] {
  const item = object(value)
  const optionalTemplate = item.template_revision === undefined ? undefined : text(item.template_revision)
  return {
    protocol: text(item.protocol), channel_id: id(item.channel_id, 'chn'), credential_id: id(item.credential_id, 'cred'), upstream_model_id: text(item.upstream_model_id), adapter_revision: text(item.adapter_revision),
    ...(optionalTemplate ? { template_revision: optionalTemplate } : {}),
    max_channel_remote_operations: integer(item.max_channel_remote_operations), }
}

function readRouteChannelCandidate(value: unknown): RouteSimulation['evaluations'][number]['candidate'] {
  const item = object(value)
  const optionalTemplate = item.template_revision === undefined ? undefined : text(item.template_revision)
  return {
    protocol: text(item.protocol), channel_id: id(item.channel_id, 'chn'), upstream_model_id: text(item.upstream_model_id), adapter_revision: text(item.adapter_revision),
    ...(optionalTemplate ? { template_revision: optionalTemplate } : {}), priority: integer(item.priority), weight: integer(item.weight, 1),
    max_channel_remote_operations: integer(item.max_channel_remote_operations),
  }
}

function readRouteCredentialCandidate(value: unknown): RouteSimulation['evaluations'][number]['credential_candidates'][number] {
  const item = object(value)
  return { credential_id: id(item.credential_id, 'cred') }
}

function readCapabilityIssue(value: unknown): NonNullable<RouteSimulation['rejection_issue']> {
  const item = object(value)
  return { code: text(item.code), param: text(item.param), message: text(item.message) }
}

function readCapabilityDecision(value: unknown): NonNullable<RouteSimulation['evaluations'][number]['capability']> {
  const item = object(value)
  if (item.disposition !== 'LOSSLESS' && item.disposition !== 'UNSUPPORTED') throw new Error('invalid capability disposition')
  return { disposition: item.disposition, ...(item.issue === undefined ? {} : { issue: readCapabilityIssue(item.issue) }) }
}

function readCooldown(value: unknown): NonNullable<RouteSimulation['evaluations'][number]['channel_cooldown']> {
  const item = object(value)
  if (!['RATE_LIMITED', 'AUTHENTICATION', 'TRANSPORT', 'PROVIDER', 'INTERNAL'].includes(String(item.signal))) throw new Error('invalid cooldown signal')
  return { signal: item.signal as NonNullable<RouteSimulation['evaluations'][number]['channel_cooldown']>['signal'], until: text(item.until), last_sequence: int64(item.last_sequence, 1) }
}

function readRouteEvaluation(value: unknown): RouteSimulation['evaluations'][number] {
  const item = object(value)
  const outcomes = ['SELECTED', 'CAPABILITY_UNSUPPORTED', 'PROVIDER_TEMPLATE_UNAVAILABLE', 'CREDENTIAL_UNAVAILABLE', 'CAPACITY_EXHAUSTED', 'CHANNEL_COOLDOWN', 'CREDENTIAL_COOLDOWN'] as const
  if (!outcomes.includes(item.outcome as typeof outcomes[number]) || !Array.isArray(item.credential_candidates) || !Array.isArray(item.credential_cooldowns)) throw new Error('invalid route evaluation')
  return {
    candidate: readRouteChannelCandidate(item.candidate),
    ...(item.capability === undefined ? {} : { capability: readCapabilityDecision(item.capability) }),
    outcome: item.outcome as typeof outcomes[number],
    credential_candidates: item.credential_candidates.map(readRouteCredentialCandidate),
    ...(item.channel_cooldown === undefined ? {} : { channel_cooldown: readCooldown(item.channel_cooldown) }),
    credential_cooldowns: item.credential_cooldowns.map((entry: unknown) => {
      const cooldown = object(entry)
      return { candidate: readRouteCredentialCandidate(cooldown.candidate), cooldown: readCooldown(cooldown.cooldown) }
    }),
  }
}

function readRouteExclusion(value: unknown): RouteSimulation['exclusions'][number] {
  const item = object(value)
  return { candidate: readRouteChannelCandidate(item.candidate), issue: readCapabilityIssue(item.issue) }
}

export function formatInteger(value: number | string): string {
  return new Intl.NumberFormat('zh-CN').format(Number(value))
}

export function formatDate(value: string): string {
  const date = new Date(value)
  return Number.isNaN(date.valueOf()) ? value : date.toLocaleString('zh-CN', { dateStyle: 'medium', timeStyle: 'short' })
}
