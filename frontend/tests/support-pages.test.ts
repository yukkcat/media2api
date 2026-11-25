import { describe, expect, it } from 'vitest'
import { buildImageRequest, buildSubmission, readArtifacts, retryDelay, supportsDocumentedNegativePrompt } from '../src/features/playground/protocols'
import type { ProtocolDocumentation } from '../src/shared/domain/plugin-documentation-types'
import fixture from './fixtures/plugin-documentation.json'
import { readDocumentation } from '../src/shared/domain/plugin-documentation'

describe('image playground request contract', () => {
  it('recognizes declared negative prompt fields without matching ordinary values', () => {
    expect(supportsDocumentedNegativePrompt({ negative_prompt: '' })).toBe(true)
    expect(supportsDocumentedNegativePrompt({ parameters: { negativePrompt: 'blurry' } })).toBe(true)
    expect(supportsDocumentedNegativePrompt({ input: [{ options: { negative_prompt: null } }] })).toBe(true)
    for (const payload of [undefined, null, {}, { prompt: 'negative_prompt' }, { options: ['negativePrompt'] }, { negative_prompt_enabled: true }]) {
      expect(supportsDocumentedNegativePrompt(payload)).toBe(false)
    }
  })

  it('respects server retry delays without busy polling', () => {
    const now = Date.parse('2026-10-29T10:00:00Z')
    expect(retryDelay('5', now)).toBe(5000)
    expect(retryDelay('Thu, 29 Oct 2026 10:00:08 GMT', now)).toBe(8000)
    for (const value of [null, '', '0', 'invalid', 'Thu, 29 Oct 2026 09:00:00 GMT']) expect(retryDelay(value, now)).toBe(1500)
  })
  const input = { model: 'image', prompt: 'cat', negativePrompt: '', count: 1, delivery: 'base64' as const }
  it.each([
    ['gemini-images', 'GEMINI', '/v1beta/models/public-image:generateContent'],
    ['flux-images', 'FLUX_IMAGES', '/protocols/flux/v1/public-image'],
    ['hunyuan-images', 'HUNYUAN_IMAGES', '/protocols/hunyuan/v1/models/public-image'],
    ['imagen-images', 'IMAGEN_IMAGES', '/protocols/imagen/v1/models/public-image:predict'],
    ['ideogram-v4-images', 'IDEOGRAM_V4_IMAGES', '/protocols/ideogram-v4/v1/public-image/generate'],
  ])('uses the selected public model with the published %s client definition', (id, protocol, path) => {
    const entry = fixture[`client/${id}` as keyof typeof fixture]
    const documentation = readDocumentation(entry.manifest.documentation)!
    expect(documentation).toBeDefined()
    const submission = buildSubmission(protocol, { ...input, model: 'public-image', protocolFields: { parameter_model: documentation.models[0].id }, protocolContext: { documentation } })
    expect(submission.path).toBe(path)
    expect(submission.path).not.toContain('https:')
  })
  it('uses the public model for Jimeng and the explicit Stability routing header', () => {
    const jimeng = readDocumentation(fixture['client/jimeng-images'].manifest.documentation)!
    expect(buildSubmission('JIMENG_IMAGES', { ...input, model: 'public-image', protocolContext: { documentation: jimeng } }).body).toMatchObject({ req_key: 'public-image' })
    const stability = readDocumentation(fixture['client/stability-images'].manifest.documentation)!
    expect(buildSubmission('STABILITY_IMAGES', { ...input, model: 'public-image', protocolContext: { documentation: stability } }).headers).toMatchObject({ 'X-Media2API-Model': 'public-image' })
  })
  it.each([
    ['STABILITY_IMAGES', { image: '/9j/AAAA', finish_reason: 'SUCCESS' }, { b64_json: '/9j/AAAA', media_type: 'image/jpeg' }],
    ['MINIMAX_IMAGES', { data: { image_urls: ['https://media2api.test/image'] }, base_resp: { status_code: 0 } }, { url: 'https://media2api.test/image' }],
    ['MINIMAX_IMAGES', { data: { image_base64: ['iVBORw0KGgo='] } }, { b64_json: 'iVBORw0KGgo=', media_type: 'image/png' }],
    ['HUNYUAN_IMAGES', { Response: { JobStatusCode: '5', ResultImage: ['https://media2api.test/image'] } }, { url: 'https://media2api.test/image' }],
    ['IMAGEN_IMAGES', { predictions: [{ bytesBase64Encoded: 'abcd', mimeType: 'image/webp' }] }, { b64_json: 'abcd', media_type: 'image/webp' }],
    ['QWEN_NATIVE_IMAGES', { output: { choices: [{ message: { content: [{ image: 'https://media2api.test/image' }] } }] } }, { url: 'https://media2api.test/image' }],
    ['WAN_IMAGES', { output: { choices: [{ message: { content: [{ image: 'data:image/webp;base64,abcd' }] } }] } }, { b64_json: 'abcd', media_type: 'image/webp' }],
    ['JIMENG_IMAGES', { code: 10000, data: { status: 'done', image_urls: ['https://media2api.test/image'] } }, { url: 'https://media2api.test/image' }],
    ['JIMENG_IMAGES', { code: 10000, data: { status: 'done', binary_data_base64: ['/9j/AAAA'] } }, { b64_json: '/9j/AAAA', media_type: 'image/jpeg' }],
  ])('reads the native %s result produced by Media2API', (protocol, response, artifact) => {
    expect(readArtifacts(response, String(protocol))).toEqual([artifact])
  })
  it('sends each supported protocol to its actual endpoint', () => {
    expect(buildSubmission('UNIFIED_ASYNC', input).path).toBe('/v1/jobs')
    expect(buildSubmission('OPENAI', input)).toMatchObject({ path: '/v1/images/generations', headers: { 'X-Media2API-Protocol': 'OPENAI' }, body: { response_format: 'b64_json' } })
    expect(buildSubmission('MEDIA2API', input).headers).toEqual({ 'X-Media2API-Protocol': 'MEDIA2API' })
    expect(buildSubmission('GEMINI', input)).toMatchObject({ path: '/v1beta/models/image:generateContent', body: { contents: [{ role: 'user', parts: [{ text: 'cat' }] }] } })
  })
  it('rejects unsupported fields instead of silently discarding them', () => {
    expect(() => buildSubmission('GEMINI', { ...input, count: 2 })).toThrow()
    expect(() => buildSubmission('OPENAI', { ...input, negativePrompt: 'noise' })).toThrow()
    expect(() => buildSubmission('MEDIA2API', { ...input, delivery: 'metadata' })).toThrow()
  })
  it('reads Gemini inline data and standard image artifacts', () => {
    expect(readArtifacts({ candidates: [{ content: { parts: [{ inlineData: { mimeType: 'image/webp', data: 'abcd' } }] } }] }, 'GEMINI')).toEqual([{ media_type: 'image/webp', b64_json: 'abcd' }])
    expect(readArtifacts({ data: [{ id: 'art_test', url: 'https://example.test/a.png' }] }, 'UNIFIED_ASYNC')).toEqual([{ id: 'art_test', url: 'https://example.test/a.png' }])
    expect(readArtifacts({ jobId: 'job_test', status: 'succeeded', result: { outputs: [{ image: { url: 'https://example.test/firefly.png' } }] } }, 'FIREFLY_IMAGES')).toEqual([{ url: 'https://example.test/firefly.png' }])
  })
  it('maps metadata projection to the backend artifact delivery option', () => {
    expect(buildImageRequest(' image ', ' cat ', '', 1, 'metadata')).toEqual({ model: 'image', media_kind: 'image', operation: 'generate', input: { prompt: 'cat' }, output: { count: 1, delivery: 'artifact' } })
  })
  it('reads the FLUX result returned by Media2API after OpenAI conversion', () => {
    expect(readArtifacts({ id: 'job_test', status: 'Ready', result: { sample: 'https://media2api.test/artifacts/image.png' } }, 'FLUX_IMAGES')).toEqual([{ url: 'https://media2api.test/artifacts/image.png' }])
  })
  it('preserves Base64 delivery and optional negative prompt', () => {
    expect(buildImageRequest('image', 'cat', ' blurry ', 2, 'base64')).toMatchObject({ input: { negative_prompt: 'blurry' }, output: { count: 2, delivery: 'base64' } })
  })
  it('preserves the platform optional negative prompt when the published example omits it', () => {
    const documentation = readDocumentation(fixture['client/platform-images'].manifest.documentation)!
    const request = { ...input, negativePrompt: ' blurry ', protocolFields: { parameter_model: documentation.models[0].id }, protocolContext: { documentation } }
    expect(buildSubmission('MEDIA2API', request).body).toMatchObject({ negative_prompt: 'blurry' })
    expect(buildSubmission('MEDIA2API', { ...request, negativePrompt: '' }).body).not.toHaveProperty('negative_prompt')
  })
  it('binds user inputs into documented protocol examples', () => {
    const documentation = {
      schema_version: 'v1', summary: 'Test protocol', audience: 'Test', overview: [], operations: [],
      models: [{ id: 'example', label: 'example', controls: [] }],
      examples: [{
        id: 'generate', label: 'Generate',
        request: { method: 'POST', endpoint: 'https://example.test/v1/models/{{model}}:generate', headers: { Authorization: 'Bearer example' }, body: { kind: 'json', payload: { model: 'example', prompt: 'example prompt', n: 1, response_format: 'url', negative_prompt: 'example negative' } } },
        response: {}, response_note: '',
      }],
    } as ProtocolDocumentation
    const result = buildSubmission('DOCUMENTED', { ...input, model: 'public-image', prompt: 'new prompt', negativePrompt: 'avoid blur', count: 3, delivery: 'base64', protocolContext: { documentation } })
    expect(result.path).toBe('/v1/models/public-image:generate')
    expect(result.body).toEqual({ model: 'public-image', prompt: 'new prompt', n: 3, response_format: 'b64_json', negative_prompt: 'avoid blur' })
    expect(buildSubmission('OPENAI', { ...input, model: 'public-image', prompt: 'new prompt', protocolContext: { documentation } }).path).toBe('/v1/models/public-image:generate')
  })
  it('builds a multipart text generation request without sending placeholder files', () => {
    const documentation = {
      schema_version: 'v1', summary: 'Multipart protocol', audience: 'Test', overview: [], operations: [],
      models: [{ id: 'example', label: 'example', controls: [] }],
      examples: [{
        id: 'generate', label: 'Generate',
        request: { method: 'POST', endpoint: 'https://example.test/v1/generate', headers: { 'Api-Key': 'placeholder' }, body: { kind: 'multipart', fields: { text_prompt: 'example prompt', resolution: '1024x1024' }, files: [] } },
        response: {}, response_note: '',
      }],
    } as ProtocolDocumentation
    expect(buildSubmission('IDEOGRAM_V4_IMAGES', { ...input, model: 'public-image', prompt: 'new prompt', protocolContext: { documentation } })).toEqual({
      path: '/v1/generate', headers: {}, body: { kind: 'multipart', fields: { text_prompt: 'new prompt', resolution: '1024x1024' }, files: [] },
    })
  })
  it('uses the selected public model in the Media2API FLUX path', () => {
    const documentation = {
      schema_version: 'v1', summary: 'FLUX client', audience: 'Media2API', overview: [], operations: [],
      models: [{ id: 'flux-2-pro', label: 'flux-2-pro', controls: [] }],
      examples: [{
        id: 'generate', label: 'Generate',
        request: { method: 'POST', endpoint: 'https://your-media2api.example.com/protocols/flux/v1/image-pro', headers: { 'X-Key': 'placeholder' }, body: { kind: 'json', payload: { prompt: 'example', width: 1024, height: 1024 } } },
        response: {}, response_note: '',
      }],
    } as ProtocolDocumentation
    expect(buildSubmission('FLUX_IMAGES', { ...input, model: 'public-flux-model', prompt: 'cat', protocolContext: { documentation } })).toEqual({
      path: '/protocols/flux/v1/public-flux-model', headers: {}, body: { prompt: 'cat', width: 1024, height: 1024 },
    })
  })
  it('builds a custom client template request from its declared paths', () => {
    const result = buildSubmission('CUSTOM_CLIENT:images-v1', {
      ...input, model: 'public-image', prompt: 'new prompt', count: 2, protocolFields: { size: '1536x1024', ratio: '3:2', quality: 'high' },
      protocolContext: {
        customTemplateRevision: 'images-v1',
        customTemplate: { request: { model_path: 'model', prompt_path: 'input.messages[0].text', count_path: 'n', width_path: 'size.width', height_path: 'size.height', aspect_ratio_path: 'ratio', quality_path: 'quality' } },
      },
    })
    expect(result).toEqual({ path: '/v1/custom/images-v1/jobs', headers: {}, body: { model: 'public-image', input: { messages: [{ text: 'new prompt' }] }, n: 2, size: { width: 1536, height: 1024 }, ratio: '3:2', quality: 'high' } })
  })
})
