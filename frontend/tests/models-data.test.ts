import { describe, expect, it } from 'vitest'
import { modelRoutingStatus, readModelRuntimeBatch, readRouteSimulation, type ModelRouting } from '../src/shared/domain/models'
import { OperatorError } from '../src/shared/api/transport'

const tenant = 'ten_01ARZ3NDEKTSV4RRFFQ69G5FAV'
const revision = 'mr_01ARZ3NDEKTSV4RRFFQ69G5FB0'
const channel = 'chn_01ARZ3NDEKTSV4RRFFQ69G5FB1'
const credential = 'cred_01ARZ3NDEKTSV4RRFFQ69G5FB2'
const model = 'pm_01ARZ3NDEKTSV4RRFFQ69G5FB3'

const candidate = {
  protocol: 'OPENAI', channel_id: channel, upstream_model_id: 'gpt-image-1', adapter_revision: 'openai-images-v1',
  priority: 0, weight: 2, max_channel_remote_operations: 16,
}

describe('Model routing configuration status', () => {
  function entry(): ModelRouting {
    const modelID = 'pm_01ARZ3NDEKTSV4RRFFQ69G5FB3'
    const now = '2026-10-09T00:00:00Z'
    return {
      model: { id: modelID, tenant_id: tenant, public_id: 'test-image', status: 'ACTIVE', active_revision_id: revision, created_at: now, updated_at: now },
      revision: { id: revision, tenant_id: tenant, public_model_id: modelID, revision: 1, status: 'PUBLISHED', scheduling_domain_id: 'm2a:{img:000}', created_at: now, capabilities: { media_kind: 'image', operations: ['generate'], max_outputs: 1, max_inputs: 0, max_width: 0, max_height: 0, max_duration_seconds: 0, supports_mask: false, allowed_aspect_ratios: [], allowed_qualities: [], allowed_provider_options: [] } },
      routes: [{ ...candidate, tenant_id: tenant, model_revision_id: revision, status: 'ACTIVE', created_at: now }],
    }
  }
  const channels = new Map([[channel, { status: 'ACTIVE' as const }]])

  it('does not treat a published model without routes as callable', () => {
    expect(modelRoutingStatus({ ...entry(), routes: [] }, channels)).toEqual({ label: '未绑定渠道', status: 'offline' })
  })

  it('requires an enabled route and an enabled existing channel', () => {
    const model = entry()
    expect(modelRoutingStatus(model, new Map()).label).toBe('无可用渠道')
    expect(modelRoutingStatus(model, new Map([[channel, { status: 'DISABLED' }]])).label).toBe('无可用渠道')
    model.routes[0].status = 'DISABLED'
    expect(modelRoutingStatus(model, channels).label).toBe('无可用渠道')
  })

  it('distinguishes unpublished, disabled and configured models', () => {
    const model = entry()
    expect(modelRoutingStatus(model, channels)).toEqual({ label: '已配置', status: 'online' })
    expect(modelRoutingStatus({ ...model, revision: undefined }, channels).label).toBe('未发布')
    model.model.status = 'DISABLED'
    expect(modelRoutingStatus(model, channels).label).toBe('已停用')
  })
})

describe('Route simulation response boundary', () => {
  it('projects selected route and evaluation evidence without unknown fields', () => {
    const raw = {
      tenant_id: tenant, model_revision_id: revision, policy_revision: 'policy-7', selection_seed: 'test-seed', outcome: 'SELECTED',
      route: { ...candidate, credential_id: credential, max_credential_remote_operations: 8, secret: 'DO_NOT_RENDER' },
      evaluations: [{ candidate, outcome: 'SELECTED', capability: { disposition: 'LOSSLESS' }, credential_candidates: [{ credential_id: credential, }], credential_cooldowns: [], envelope: 'DO_NOT_RENDER' }],
      exclusions: [], channel_candidates_truncated: false, health_applied: true, hidden: 'DO_NOT_RENDER',
    }
    const result = readRouteSimulation(raw)
    expect(result.outcome).toBe('SELECTED')
    expect(result.route?.credential_id).toBe(credential)
    expect(JSON.stringify(result)).not.toContain('DO_NOT_RENDER')
  })

  it('rejects malformed nested evidence and marks write failures as uncertain', () => {
    const raw = { tenant_id: tenant, model_revision_id: revision, policy_revision: 'policy-7', selection_seed: 'seed', outcome: 'SELECTED', evaluations: [{ ...candidate, outcome: 'SELECTED' }], exclusions: [], channel_candidates_truncated: false, health_applied: true }
    expect(() => readRouteSimulation(raw)).toThrow(OperatorError)
    try { readRouteSimulation(raw, true) } catch (error) {
      expect(error).toMatchObject({ code: 'invalid_response', outcomeUnknown: true })
    }
  })
})

describe('Model runtime response boundary', () => {
  it('projects bounded snapshots in requested order', () => {
    const captured = '2026-10-09T01:02:03Z'
    const result = readModelRuntimeBatch({ data: [
      { model_id: model, current_concurrency: 7, captured_at: captured },
    ] }, [model])
    expect(result[model]).toEqual({ model_id: model, current_concurrency: 7, captured_at: captured })
  })

  it('rejects missing, duplicate or unexpected snapshots', () => {
    const second = 'pm_01ARZ3NDEKTSV4RRFFQ69G5FB4'
    expect(() => readModelRuntimeBatch({ data: [] }, [model])).toThrow(OperatorError)
    expect(() => readModelRuntimeBatch({ data: [{ model_id: second, current_concurrency: 1, captured_at: '2026-10-09T01:02:03Z' }] }, [model])).toThrow(OperatorError)
    expect(() => readModelRuntimeBatch({ data: [{ model_id: model, current_concurrency: -1, captured_at: '2026-10-09T01:02:03Z' }] }, [model])).toThrow(OperatorError)
  })
})
