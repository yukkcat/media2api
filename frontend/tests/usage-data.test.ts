import { describe, expect, it } from 'vitest'
import { readUsageDetail, readUsageFilterPage, readUsageJob, readUsagePage } from '../src/features/usage/data'
import { resolveUsageDelivery, usageDurationTone } from '../src/shared/domain/usage'

const tenant = 'ten_01ARZ3NDEKTSV4RRFFQ69G5FAV'
const job = { id: 'job_01ARZ3NDEKTSV4RRFFQ69G5FAW', tenant_id: tenant, request_id: 'req_01ARZ3NDEKTSV4RRFFQ69G5FAX', client_key_id: 'ck_01ARZ3NDEKTSV4RRFFQ69G5FAY', client_key_prefix: 'm2a_test', client_protocol: 'OPENAI', public_model_id: 'image-edit', media_kind: 'image', operation: 'edit', status: 'FAILED', created_at: '2026-09-01T00:00:00Z', updated_at: '2026-09-01T00:00:02Z', terminal_at: '2026-09-01T00:00:02Z', expected_outputs: 1, artifact_count: 0 }
const detail = { job, prompt: '实际提示词', prompt_truncated: false, attempts_truncated: false, artifacts_truncated: false, attempts: [{ id: 'att_01ARZ3NDEKTSV4RRFFQ69G5FAZ', sequence: 1, channel_id: 'chn_01ARZ3NDEKTSV4RRFFQ69G5FB0', channel_name: '测试渠道', protocol: 'GEMINI', upstream_model_id: 'upstream', status: 'FAILED', created_at: job.created_at, error_code: 'provider_error', error_message: 'rejected', upstream_status: 429, failure_class: 'rate_limited', retry_scope: 'new_attempt_any_route', provider_liability: 'none' }], artifacts: [{ id: 'art_01ARZ3NDEKTSV4RRFFQ69G5FB1', content_status: 'AVAILABLE', retention_status: 'RETAINED', media_type: 'image/png', size_bytes: '9223372036854775807', width: 1024, height: 1024, created_at: job.updated_at }] }

describe('usage log response boundary', () => {
  it('keeps actual operation and elapsed time without raw payload or prompt in the list', () => {
    const result = readUsageJob({ ...job, raw: { secret: 'PRIVATE' }, canonical_request: { prompt: 'PRIVATE', image: 'data:image/png;base64,PRIVATE' }, prompt: 'PRIVATE' }, tenant)
    expect(result.operation).toBe('edit')
    expect(result.duration_ms).toBe(2000)
    expect(JSON.stringify(result)).not.toContain('PRIVATE')
    expect(result).not.toHaveProperty('raw')
  })
  it('preserves reported zero tokens and leaves unreported token fields absent', () => {
    const reported = readUsageJob({ ...job, input_tokens: '0', output_tokens: '9223372036854775807' }, tenant)
    expect(reported.input_tokens).toBe('0')
    expect(reported.output_tokens).toBe('9223372036854775807')
    expect(readUsageJob({ ...job, is_stream: true }, tenant).is_stream).toBe(true)
    expect(readUsageJob({ ...job, is_stream: false }, tenant).is_stream).toBe(false)
    const unreported = readUsageJob(job, tenant)
    expect(unreported.is_stream).toBeUndefined()
    expect(unreported.input_tokens).toBeUndefined()
    expect(unreported.output_tokens).toBeUndefined()
  })
  it.each(['id', 'tenant_id', 'request_id', 'client_key_id', 'created_at', 'updated_at', 'operation', 'media_kind', 'artifact_count'])('rejects a missing required summary field: %s', field => {
    expect(() => readUsageJob({ ...job, [field]: undefined }, tenant)).toThrow('不完整')
  })
  it.each([{ tenant_id: 'ten_01ARZ3NDEKTSV4RRFFQ69G5FB2' }, { created_at: 'bad-date' }, { terminal_at: '2020-01-01T00:00:00Z' }, { artifact_count: -1 }])('rejects malformed or cross-tenant data: %j', fields => {
    expect(() => readUsageJob({ ...job, ...fields }, tenant)).toThrow('不完整')
  })
  it('retains only selected detail metadata', () => {
    const result = readUsageDetail({ ...detail, native_request: 'PRIVATE', attempts: [{ ...detail.attempts[0], failure: { raw: 'PRIVATE' }, completion: 'PRIVATE' }], artifacts: [{ ...detail.artifacts[0], object_key: 'PRIVATE', metadata: { secret: 'PRIVATE' } }] }, tenant, job.id)
    expect(result.prompt).toBe('实际提示词')
    expect(result.attempts[0].error_message).toBe('rejected')
    expect(result.attempts[0]).toMatchObject({ upstream_status: 429, failure_class: 'rate_limited', retry_scope: 'new_attempt_any_route', provider_liability: 'none' })
    expect(result.artifacts[0].size_bytes).toBe('9223372036854775807')
    expect(JSON.stringify(result)).not.toContain('PRIVATE')
  })
  it('rejects an invalid upstream HTTP status', () => {
    expect(() => readUsageDetail({ ...detail, attempts: [{ ...detail.attempts[0], upstream_status: 700 }] }, tenant, job.id)).toThrow('不完整')
  })
  it('reads shared result storage evidence from details and gallery summaries without private locations', () => {
    const artifact = { ...detail.artifacts[0], expires_at: '2026-11-15T00:00:00Z', endpoint: 'PRIVATE', object_key: 'PRIVATE', credentials: 'PRIVATE' }
    const parsed = readUsageDetail({ ...detail, artifacts: [artifact] }, tenant, job.id).artifacts[0].storage
    expect(parsed).toEqual({ expires_at: '2026-11-15T00:00:00Z' })
    expect(JSON.stringify(parsed)).not.toContain('PRIVATE')
    expect(readUsageJob({ ...job, artifacts: [artifact] }, tenant).artifacts?.[0].storage).toEqual(parsed)
    expect(readUsageDetail(detail, tenant, job.id).artifacts[0].storage).toBeUndefined()
  })
  it.each([
    { expires_at: 123 }, { expires_at: 'not-a-date' },
  ])('rejects malformed output storage evidence: %j', fields => {
    expect(() => readUsageDetail({ ...detail, artifacts: [{ ...detail.artifacts[0], ...fields }] }, tenant, job.id)).toThrow('不完整')
  })
  it('reads optional persisted image contracts and accepts old logs without them', () => {
    const document = { body: '{"kind":"image","prompt":"saved prompt"}', truncated: false }
    const result = readUsageDetail({ ...detail, image_request: { ...document, native: 'PRIVATE' }, image_result: { body: 'truncated…', truncated: true } }, tenant, job.id)
    expect(result.image_request).toEqual(document)
    expect(result.image_result).toEqual({ body: 'truncated…', truncated: true })
    expect(JSON.stringify(result)).not.toContain('PRIVATE')
    expect(readUsageDetail(detail, tenant, job.id).image_request).toBeUndefined()
  })
  it('reads bounded downstream HTTP exchange records and accepts older details', () => {
    const exchange = { request_id: 'req_01ARZ3NDEKTSV4RRFFQ69G5FA1', method: 'POST', path: '/v1/images/generations', status: 200, content_type: 'application/json', headers: { 'content-type': 'application/json', 'x-request-id': 'req_01ARZ3NDEKTSV4RRFFQ69G5FA1' }, body: '{\n  "data": [\n    {\n      "b64_json": "[IMAGE_DATA]"\n    }\n  ]\n}', body_state: 'complete', created_at: job.updated_at }
    const result = readUsageDetail({ ...detail, exchanges: [exchange] }, tenant, job.id)
    expect(result.exchanges?.[0]).toMatchObject(exchange)
    expect(result.exchanges?.[0].request_body_state).toBe('not_recorded')
    expect(readUsageDetail(detail, tenant, job.id).exchanges).toBeUndefined()
  })
  it('retains the captured downstream JSON request and safe headers', () => {
    const exchange = { request_id: 'req_01ARZ3NDEKTSV4RRFFQ69G5FA1', method: 'POST', path: '/v1/images/generations', request_content_type: 'application/json', request_headers: { 'content-type': 'application/json', accept: 'application/json' }, request_body: '{"model":"image-v1","prompt":"a boat"}', request_body_state: 'complete', status: 200, content_type: 'application/json', headers: {}, body: '{}', body_state: 'complete', created_at: job.updated_at }
    const result = readUsageDetail({ ...detail, exchanges: [exchange] }, tenant, job.id)
    expect(result.exchanges?.[0]).toMatchObject({ request_body: exchange.request_body, request_body_state: 'complete', request_headers: exchange.request_headers })
  })
  it('accepts a bounded set of captured downstream headers', () => {
    const request_headers = Object.fromEntries(Array.from({ length: 32 }, (_, index) => [`x-trace-${index}`, `value-${index}`]))
    const exchange = { request_id: 'req_01ARZ3NDEKTSV4RRFFQ69G5FA1', method: 'POST', path: '/v1/images/generations', request_content_type: 'application/json', request_headers, request_body: '', request_body_state: 'empty', status: 200, content_type: 'application/json', headers: {}, body: '{}', body_state: 'complete', created_at: job.updated_at }
    const result = readUsageDetail({ ...detail, exchanges: [exchange] }, tenant, job.id)
    expect(Object.keys(result.exchanges?.[0].request_headers ?? {})).toHaveLength(32)
  })
  it('reads bounded upstream request and response exchanges linked to channel attempts', () => {
    const exchange = {
      request_id: 'req_01ARZ3NDEKTSV4RRFFQ69G5FA1', attempt_id: detail.attempts[0].id,
      operation: 'submit', method: 'POST', path: '/v1/images/generations',
      request_content_type: 'application/json', request_headers: { 'content-type': 'application/json' },
      request_body: '{"model":"upstream","prompt":"a red boat"}', request_body_state: 'complete',
      response_status: 200, response_content_type: 'application/json', response_headers: { 'content-type': 'application/json' },
      response_body: '{"data":[]}', response_body_state: 'complete', created_at: job.updated_at,
    }
    const result = readUsageDetail({ ...detail, provider_exchanges: [exchange] }, tenant, job.id)
    expect(result.provider_exchanges).toEqual([exchange])
    expect(readUsageDetail(detail, tenant, job.id).provider_exchanges).toBeUndefined()
  })
  it('accepts an interrupted exchange without presenting a partial JSON body', () => {
    const exchange = { request_id: 'req_01ARZ3NDEKTSV4RRFFQ69G5FA1', method: 'POST', path: '/v1/images/generations', status: 200, content_type: 'application/json', headers: {}, body: '', body_state: 'interrupted', created_at: job.updated_at }
    expect(readUsageDetail({ ...detail, exchanges: [exchange] }, tenant, job.id).exchanges?.[0].body_state).toBe('interrupted')
  })
  it.each([
    { status: 700 },
    { method: 'POST', path: '/v1/images?secret=bad' },
    { body_state: 'raw' },
    { body: 'x'.repeat(16385) },
    { body_state: 'empty', body: '{}' },
  ])('rejects invalid HTTP exchange data: %j', fields => {
    const exchange = { request_id: 'req_01ARZ3NDEKTSV4RRFFQ69G5FA1', method: 'POST', path: '/v1/images/generations', status: 200, content_type: 'application/json', headers: {}, body: '', body_state: 'empty', created_at: job.updated_at, ...fields }
    expect(() => readUsageDetail({ ...detail, exchanges: [exchange] }, tenant, job.id)).toThrow('不完整')
  })
  it.each([{ body: 'x'.repeat(65537), truncated: true }, { body: '{}', truncated: 'false' }, { truncated: false }])('rejects invalid persisted contract display documents', image_request => {
    expect(() => readUsageDetail({ ...detail, image_request }, tenant, job.id)).toThrow('不完整')
  })
  it('rejects mismatched detail identity and oversize arrays', () => {
    expect(() => readUsageDetail(detail, tenant, 'job_01ARZ3NDEKTSV4RRFFQ69G5FB2')).toThrow('不完整')
    expect(() => readUsageDetail({ ...detail, attempts: Array.from({ length: 101 }, () => detail.attempts[0]) }, tenant, job.id)).toThrow('不完整')
  })
  it('validates pagination cursor and preserves server ordering', () => {
    const page = readUsagePage({ object: 'list', data: [job], next_after: job.id }, tenant)
    expect(page.next_after).toBe(job.id)
    expect(() => readUsagePage({ object: 'list', data: [job], next_after: 'bad' }, tenant)).toThrow('不完整')
  })
  it('filters catalog data by tenant and never retains key material', () => {
    expect(readUsageFilterPage({ object: 'list', data: [{ id: job.client_key_id, tenant_id: tenant, key_prefix: 'test', secret: 'PRIVATE' }] }, tenant, 'client-keys').data[0].label).toContain('test••••')
    expect(() => readUsageFilterPage({ object: 'list', data: [{ id: job.client_key_id, tenant_id: 'wrong', key_prefix: 'test' }] }, tenant, 'client-keys')).toThrow('不完整')
  })
  it('distinguishes passthrough, cross-format conversion, and storage profile delivery labels', () => {
    const succeeded = { ...job, status: 'SUCCEEDED', delivered_outputs: 1 }
    const upstreamURL = readUsageJob({ ...succeeded, delivery_mode: 'UPSTREAM_URL', upstream_delivery_format: 'URL', response_format: 'URL' }, tenant)
    expect(upstreamURL.delivered_outputs).toBe(1)
    expect(resolveUsageDelivery(upstreamURL)?.shortLabel).toBe('上游 URL')

    const localConverted = readUsageJob({ ...succeeded, delivery_mode: 'LOCAL_URL', upstream_delivery_format: 'BASE64', response_format: 'URL' }, tenant)
    expect(resolveUsageDelivery(localConverted)?.shortLabel).toBe('Base64 → 本地 URL')
    expect(resolveUsageDelivery(localConverted)?.converted).toBe(true)

    const r2Converted = readUsageJob({ ...succeeded, delivery_mode: 'OBJECT_URL', upstream_delivery_format: 'BASE64', storage_profile_name: 'R2', response_format: 'URL' }, tenant)
    expect(resolveUsageDelivery(r2Converted)?.shortLabel).toBe('Base64 → R2 URL')

    const base64Direct = readUsageJob({ ...succeeded, delivery_mode: 'BASE64_DIRECT', upstream_delivery_format: 'BASE64', response_format: 'BASE64' }, tenant)
    expect(resolveUsageDelivery(base64Direct)?.shortLabel).toBe('Base64 直通')

    const urlToBase64 = readUsageJob({ ...succeeded, delivery_mode: 'BASE64_STORED', upstream_delivery_format: 'URL', response_format: 'BASE64' }, tenant)
    expect(resolveUsageDelivery(urlToBase64)?.shortLabel).toBe('URL → Base64 (本地)')
    expect(resolveUsageDelivery(urlToBase64)?.converted).toBe(true)

    const base64StoredR2 = readUsageJob({ ...succeeded, delivery_mode: 'BASE64_STORED', upstream_delivery_format: 'BASE64', storage_profile_name: 'R2', response_format: 'BASE64' }, tenant)
    expect(resolveUsageDelivery(base64StoredR2)?.shortLabel).toBe('Base64 (已存R2)')

    expect(usageDurationTone(37_300)).toBe('fast')
    expect(usageDurationTone(37_300, 'SUCCEEDED')).toBe('fast')
    expect(usageDurationTone(19_400, 'FAILED')).toBe('slow')
    expect(usageDurationTone(22_200, 'CANCELED')).toBe('slow')
    expect(usageDurationTone(100_900)).toBe('fast')
    expect(usageDurationTone(101_000)).toBe('medium')
    expect(usageDurationTone(300_000)).toBe('slow')

    const withPreviewUrls = readUsageJob({ ...succeeded, delivery_mode: 'UPSTREAM_URL', preview_urls: ['https://cdn.example.com/out.png?token=[redacted]'] }, tenant)
    expect(withPreviewUrls.preview_urls).toEqual(['https://cdn.example.com/out.png?token=[redacted]'])

    const failedJob = readUsageJob(job, tenant)
    expect(resolveUsageDelivery(failedJob)).toBeNull()

    expect(() => readUsageJob({ ...succeeded, delivery_mode: 'INVALID_MODE' }, tenant)).toThrow('不完整')
  })
})
