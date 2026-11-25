import { describe, expect, it } from 'vitest'
import { readClientKey } from '../src/shared/domain/client-keys'

const tenant = 'ten_01ARZ3NDEKTSV4RRFFQ69G5FAV'
const key = { id: 'ck_01ARZ3NDEKTSV4RRFFQ69G5FB0', tenant_id: tenant, key_prefix: 'm2a_test', status: 'ACTIVE', config_version: 1, allowed_models: ['image'], created_at: '2026-10-29T00:00:00Z', updated_at: '2026-10-29T00:00:00Z', protocol_mode: 'SELECTED' }

describe('API key permission projection', () => {
  it('accepts explicit asynchronous and versioned custom protocol grants', () => {
    expect(readClientKey({ ...key, allowed_protocols: ['UNIFIED_ASYNC', 'CUSTOM_CLIENT:release-v1'] }, tenant).allowed_protocols).toEqual(['UNIFIED_ASYNC', 'CUSTOM_CLIENT:release-v1'])
  })
  it.each(['CUSTOM_CLIENT', 'CUSTOM_CLIENT:', 'CUSTOM_CLIENT:../release', 'CUSTOM_CLIENT:release/one'])('rejects ambiguous custom permission %s', permission => {
    expect(() => readClientKey({ ...key, allowed_protocols: [permission] }, tenant)).toThrow()
  })
})
