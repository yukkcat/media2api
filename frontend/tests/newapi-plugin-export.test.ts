import { describe, expect, it } from 'vitest'
import { buildNewApiPluginMeta, generateNewApiPlugin, parseNewApiModelIDs, type NewApiPluginOptions } from '../src/features/plugins/newapi-plugin-export'

const allProtocols: NewApiPluginOptions = {
  baseUrl: 'https://media.example.test/',
  protocols: ['openai-images', 'm2a-openai-images', 'gemini-images', 'm2a-async'],
  asyncModelIDs: 'media2api-async\nimage-pro',
}

describe('New API plugin export', () => {
  it('exports only selected routes and keeps shared OpenAI paths unique', () => {
    const meta = buildNewApiPluginMeta(allProtocols) as {
      baseUrl: string
      models: string[]
      relay: { incoming_path: string; upstream_path: string; auth?: unknown }[]
      routes: { path: string }[]
    }
    const paths = meta.relay.map(route => route.incoming_path)

    expect(meta.baseUrl).toBe('https://media.example.test')
    expect(meta.models).toEqual(['media2api-async', 'image-pro'])
    expect(new Set(paths).size).toBe(paths.length)
    expect(paths).toEqual([
      '/v1/models',
      '/v1/images/generations',
      '/v1/images/edits',
      '/v1beta/models/{model}:streamGenerateContent',
      '/v1beta/models/{model}:generateContent',
      '/v1/models/{model}:streamGenerateContent',
      '/v1/models/{model}:generateContent',
    ])
    expect(meta.routes.map(route => route.path)).toEqual([
      '/v1/jobs',
      '/v1/jobs/:job_id',
      '/v1/jobs/:job_id/artifacts',
      '/v1/jobs/:job_id/cancel',
    ])
  })

  it('omits unselected protocol routes and uses the async model alias', () => {
    const meta = buildNewApiPluginMeta({ baseUrl: 'http://media2api:8080', protocols: ['gemini-images'], asyncModelIDs: '' }) as {
      models: string[]
      relay: { incoming_path: string }[]
      routes?: unknown[]
    }
    expect(meta.models).toEqual(['media2api'])
    expect(meta.relay.map(route => route.incoming_path)).toEqual([
      '/v1/models',
      '/v1beta/models/{model}:streamGenerateContent',
      '/v1beta/models/{model}:generateContent',
      '/v1/models/{model}:streamGenerateContent',
      '/v1/models/{model}:generateContent',
    ])
    expect(meta.routes).toBeUndefined()
  })

  it('builds a standalone import file with the selected manifest and task handlers', () => {
    const source = generateNewApiPlugin(allProtocols)
    expect(source).toContain('export const meta = {')
    expect(source).toContain('"baseUrl": "https://media.example.test"')
    expect(source).toContain('"media2api-async"')
    expect(source).toContain('export const native = {')
    expect(source).toContain('export function buildSubmitRequest(ctx)')
    expect(source).not.toContain('gpt-image-2.6-1k')
    expect(() => new Function(source.replace(/^export /gm, ''))).not.toThrow()
  })

  it('rejects empty protocol sets, invalid addresses, and duplicate async model IDs', () => {
    expect(() => buildNewApiPluginMeta({ ...allProtocols, protocols: [] })).toThrow('至少选择一种协议')
    expect(() => buildNewApiPluginMeta({ ...allProtocols, baseUrl: 'ftp://media.example.test' })).toThrow('只支持 HTTP/HTTPS')
    expect(() => buildNewApiPluginMeta({ ...allProtocols, asyncModelIDs: 'media2api-async, MEDIA2API-ASYNC' })).toThrow('模型名重复')
    expect(parseNewApiModelIDs(' ,\n ')).toEqual([])
  })
})
