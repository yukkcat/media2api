import { describe, expect, it, vi } from 'vitest'
import { OperatorClient, operatorInt64 } from '../src/shared/api/transport'
import { parseTemplate, readTemplate, readTemplatePage, templateJSON } from '../src/features/plugins/template-data'

describe('persisted template boundary', () => {
  it('retains numeric and string literals across a detail read and CAS update', async () => {
    const raw = '{"kind":"client","revision":"example","protocol":"CUSTOM_CLIENT","adapter_revision":"custom-client-json/v1","status":"DRAFT","draft_version":9007199254740993,"checksum_sha256":"' + 'a'.repeat(64) + '","created_at":"2026-09-26T00:00:00Z","definition":{"revision":"example","number":9007199254740993,"text":"9007199254740993","decimal":0.1234567890123456789}}'
    const fetcher = vi.fn().mockImplementation(() => Promise.resolve(new Response(raw, { headers: { 'Content-Type': 'application/json' } })))
    const api = new OperatorClient('mock-token', { fetch: fetcher })
    const record = readTemplate(await api.get('/operator/v1/protocol-templates/client/example'), 'client', 'example')
    expect(record.draft_version).toBe('9007199254740993')
    const definition = parseTemplate(templateJSON(record.definition))
    await api.put('/operator/v1/client-protocol-templates/example/draft', { definition, expected_version: operatorInt64(record.draft_version!) })
    const payload = String(fetcher.mock.calls[1][1].body)
    expect(payload).toContain('"number":9007199254740993')
    expect(payload).toContain('"text":"9007199254740993"')
    expect(payload).toContain('"decimal":0.1234567890123456789')
    expect(payload).toContain('"expected_version":9007199254740993')
  })
  it('rejects a wrong kind or missing version before enabling edits', () => {
    const item = { kind: 'client', revision: 'v1', protocol: 'CUSTOM_CLIENT', adapter_revision: 'custom-client-json/v1', status: 'DRAFT', checksum_sha256: 'a'.repeat(64), created_at: '2026-09-26T00:00:00Z', definition: { revision: 'v1' } }
    expect(() => readTemplate(item, 'client', 'v1')).toThrow()
    expect(() => readTemplate({ ...item, draft_version: 1 }, 'provider', 'v1')).toThrow()
    expect(() => readTemplatePage({ data: [{ ...item, kind: undefined, draft_version: 1 }] }, 'client')).toThrow()
    expect(() => readTemplate({ ...item, draft_version: 1 }, 'client', 'v2', true)).toThrow(expect.objectContaining({ outcomeUnknown: true }))
  })
})
