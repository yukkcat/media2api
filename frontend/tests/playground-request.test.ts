import { describe, expect, it } from 'vitest'
import { buildSubmission, type MultipartSubmissionBody } from '../src/features/playground/protocols'
import { prepareRequest, prepareSubmission, prepareResponseSnapshot, type RequestSettings } from '../src/features/playground/request'
import { readDocumentation } from '../src/shared/domain/plugin-documentation'
import fixture from './fixtures/plugin-documentation.json'

const settings: RequestSettings = {
  endpoint: 'http://127.0.0.1:5173', key: 'm2a_live_test_secret', clientKeyID: 'ck_test', channelID: 'chn_test',
  protocol: 'OPENAI', model: 'public-image', prompt: 'A paper boat', negativePrompt: '', count: 2, delivery: 'url',
}

describe('playground request preparation', () => {
  it('uses one request definition for sending and previewing JSON', () => {
    const prepared = prepareSubmission(settings)
    const submission = buildSubmission(settings.protocol, settings)
    expect(prepared.url).toBe(settings.endpoint + submission.path)
    expect(prepared.init).toMatchObject({ method: 'POST', credentials: 'omit', redirect: 'error' })
    expect(JSON.parse(prepared.init.body as string)).toEqual(submission.body)
    expect(JSON.parse(prepared.snapshot.body)).toEqual(JSON.parse(prepared.init.body as string))
    expect(prepared.snapshot).toMatchObject({ method: 'POST', url: prepared.url, path: submission.path, encoding: 'json' })
    expect(prepared.snapshot.headers).toMatchObject({
      accept: 'application/json', authorization: 'Bearer <API_KEY>', 'content-type': 'application/json',
      'x-media2api-client-key-id': settings.clientKeyID, 'x-media2api-channel': settings.channelID, 'x-media2api-protocol': 'OPENAI',
    })
    expect(prepared.init.headers.has('idempotency-key')).toBe(false)
    expect(prepared.init.headers.get('Authorization')).toBe(`Bearer ${settings.key}`)
    expect(JSON.stringify(prepared.snapshot)).not.toContain(settings.key)
  })

  it.each([
    ['OPENAI', 'authorization', `Bearer ${settings.key}`, 'Bearer <API_KEY>'],
    ['GEMINI', 'x-goog-api-key', settings.key, '<API_KEY>'],
    ['FLUX_IMAGES', 'x-key', settings.key, '<API_KEY>'],
    ['IDEOGRAM_V4_IMAGES', 'api-key', settings.key, '<API_KEY>'],
  ])('protects and redacts the %s authentication header regardless of casing', (protocol, header, sent, redacted) => {
    const prepared = prepareRequest({ ...settings, protocol }, '/v1/test', { prompt: 'boat' }, {
      Authorization: 'Bearer placeholder', AUTHORIZATION: 'Bearer second-placeholder', 'X-Goog-Api-Key': 'placeholder', 'X-Key': 'placeholder', 'API-KEY': 'placeholder', 'Proxy-Authorization': 'placeholder',
    })
    expect(prepared.init.headers.get(header)).toBe(sent)
    expect(prepared.snapshot.headers[header]).toBe(redacted)
    const credentialHeaders = [...prepared.init.headers.keys()].filter(name => ['authorization', 'proxy-authorization', 'x-goog-api-key', 'x-key', 'api-key'].includes(name))
    expect(credentialHeaders).toEqual([header])
    expect(JSON.stringify(prepared.snapshot)).not.toMatch(/placeholder|m2a_live_test_secret/)
  })

  it('preserves selected routing and caller-supplied request headers', () => {
    const prepared = prepareRequest({ ...settings, protocol: 'MEDIA2API' }, '/v1/images/generations', {}, {
      'x-media2api-client-key-id': 'ck_wrong', 'X-MEDIA2API-CHANNEL': 'chn_wrong', 'x-media2api-protocol': 'OPENAI', 'idempotency-key': 'wrong', 'content-type': 'text/plain', accept: 'image/png',
    })
    expect(prepared.snapshot.headers).toMatchObject({
      accept: 'image/png', 'content-type': 'application/json',
      'x-media2api-client-key-id': settings.clientKeyID, 'x-media2api-channel': settings.channelID, 'x-media2api-protocol': 'MEDIA2API', 'idempotency-key': 'wrong',
    })
    expect(prepared.init.headers.get('idempotency-key')).toBe('wrong')
  })

  it('sends and previews the same encoded multipart fields without inventing a boundary', () => {
    const body: MultipartSubmissionBody = { kind: 'multipart', fields: { prompt: 'A boat', width: 1024, enabled: false, empty: '', absent: undefined, nil: null }, files: [] }
    const prepared = prepareRequest({ ...settings, protocol: 'IDEOGRAM_V4_IMAGES' }, '/protocols/ideogram-v4/v1/generate', body, { 'CONTENT-TYPE': 'multipart/form-data; boundary=placeholder' })
    expect(prepared.init.body).toBeInstanceOf(FormData)
    const encoded = Object.fromEntries((prepared.init.body as FormData).entries())
    expect(encoded).toEqual({ prompt: 'A boat', width: '1024', enabled: 'false', empty: '' })
    expect(JSON.parse(prepared.snapshot.body)).toEqual(encoded)
    expect(prepared.snapshot.encoding).toBe('multipart')
    expect(prepared.init.headers.has('Content-Type')).toBe(false)
    expect(prepared.snapshot.headers['content-type']).toBeUndefined()
    expect(prepared.snapshot.headers['idempotency-key']).toBeUndefined()
  })

  it('rejects documentation file placeholders in both preview and execution', () => {
    expect(() => prepareRequest(settings, '/v1/test', { kind: 'multipart', fields: {}, files: [{ field: 'image', file: 'reference.png', mimeType: 'image/png' }] })).toThrow('需要参考图上传')
  })

  it('prepares a GET without body or content type while preserving extra headers', () => {
    const prepared = prepareRequest({ ...settings, endpoint: settings.endpoint + '/', clientKeyID: undefined, channelID: '' }, '/v1/jobs/job_test', undefined, {
      'content-type': 'text/plain', 'idempotency-key': 'wrong', 'x-media2api-client-key-id': 'ck_wrong', 'x-media2api-channel': 'chn_wrong',
    })
    expect(prepared.url).toBe(settings.endpoint + '/v1/jobs/job_test')
    expect(prepared.init.method).toBe('GET')
    expect(prepared.init.body).toBeUndefined()
    expect(prepared.snapshot).toMatchObject({ method: 'GET', body: '', encoding: 'none' })
    for (const name of ['content-type', 'x-media2api-client-key-id', 'x-media2api-channel']) expect(prepared.init.headers.has(name)).toBe(false)
    expect(prepared.init.headers.get('idempotency-key')).toBe('wrong')
  })

  it('keeps a redacted snapshot independent of subsequent form edits and transport mutation', () => {
    const input = { ...settings }
    const prepared = prepareSubmission(input)
    const snapshot = structuredClone(prepared.snapshot)
    input.prompt = 'An edited prompt'
    input.key = 'new-secret'
    prepared.init.headers.set('Authorization', 'new-secret')
    expect(prepared.snapshot).toEqual(snapshot)
    expect(JSON.parse(prepared.snapshot.body).prompt).toBe(settings.prompt)
    expect(JSON.stringify(prepared.snapshot)).not.toContain('new-secret')
  })

  it('redacts sensitive extra headers and accidental Key values in displayed fields', () => {
    const prepared = prepareRequest(settings, `/v1/test?echo=${settings.key}`, { prompt: settings.key }, { 'X-Access-Token': 'other-secret', 'X-Debug': `echo ${settings.key}` })
    expect(prepared.init.headers.get('X-Debug')).toContain(settings.key)
    expect(prepared.snapshot.headers['x-access-token']).toBe('<API_KEY>')
    expect(prepared.snapshot.headers['x-debug']).toBe('echo <API_KEY>')
    expect(JSON.stringify(prepared.snapshot)).not.toMatch(/m2a_live_test_secret|other-secret/)
  })

  it('omits an invisible OpenAI example format when no explicit value is selected', () => {
    const documentation = readDocumentation(fixture['client/openai-images'].manifest.documentation)!
    const input = { ...settings, model: 'gpt-image-2', count: 1, protocolContext: { documentation }, modelCapabilities: { allowed_provider_options: [] }, protocolFields: { size: '1024x1024', quality: 'medium' } }
    const original = JSON.stringify(documentation)
    const prepared = prepareSubmission(input)
    const body = JSON.parse(prepared.init.body as string)
    expect(body).not.toHaveProperty('output_format')
    expect(body).toMatchObject({ model: 'gpt-image-2', n: 1, size: '1024x1024', quality: 'medium', response_format: 'url', prompt: settings.prompt })
    expect(JSON.parse(prepared.snapshot.body)).toEqual(body)
    expect(JSON.stringify(documentation)).toBe(original)
  })

  it('keeps an OpenAI example format when allowed or model capabilities are unavailable', () => {
    const documentation = readDocumentation(fixture['client/openai-images'].manifest.documentation)!
    const input = { ...settings, model: 'gpt-image-2', protocolContext: { documentation }, protocolFields: { output_format: 'png' } }
    for (const modelCapabilities of [undefined, { allowed_provider_options: ['output_format'] }]) {
      const prepared = prepareSubmission({ ...input, modelCapabilities })
      expect(JSON.parse(prepared.init.body as string).output_format).toBe('png')
      expect(JSON.parse(prepared.snapshot.body).output_format).toBe('png')
    }
  })

  it('preserves explicit option restrictions only when the Public Model has a non-empty allowlist', () => {
    const documentation = readDocumentation(fixture['client/openai-images'].manifest.documentation)!
    const input = { ...settings, model: 'gpt-image-2', protocolContext: { documentation }, modelCapabilities: { allowed_provider_options: ['seed'] }, protocolFields: { output_format: 'webp' } }
    expect(() => prepareSubmission(input)).toThrow('当前公共模型未允许 output_format 参数')
    const allowed = prepareSubmission({ ...input, modelCapabilities: { allowed_provider_options: ['output_format'] } })
    expect(JSON.parse(allowed.init.body as string).output_format).toBe('webp')
  })

  it('keeps OpenAI provider options when the Public Model allowlist is empty', () => {
    const documentation = readDocumentation(fixture['client/openai-images'].manifest.documentation)!
    const prepared = prepareSubmission({ ...settings, model: 'gpt-image-2', protocolContext: { documentation }, modelCapabilities: { allowed_provider_options: [] }, protocolFields: { output_format: 'webp' } })
    expect(JSON.parse(prepared.init.body as string).output_format).toBe('webp')
  })

  it('preserves the platform protocol output encoding even with no allowed provider extensions', () => {
    const documentation = readDocumentation(fixture['client/platform-images'].manifest.documentation)!
    const prepared = prepareSubmission({ ...settings, protocol: 'MEDIA2API', protocolContext: { documentation }, modelCapabilities: { allowed_provider_options: [] }, protocolFields: { parameter_model: documentation.models[0].id, output_format: 'png' } })
    expect(JSON.parse(prepared.init.body as string).output_format).toBe('png')
  })

  it('passes GIF frame controls only for gif output and enforces n=1 for svg output', () => {
    const documentation = readDocumentation(fixture['client/openai-images'].manifest.documentation)!
    const gifPrepared = prepareSubmission({
      ...settings,
      model: 'gpt-image-2.6-sunburst',
      count: 1,
      protocolContext: { documentation },
      modelCapabilities: { allowed_provider_options: [] },
      protocolFields: { format: 'gif', frame_count: '12', frame_duration_ms: '150' },
    })
    expect(JSON.parse(gifPrepared.init.body as string)).toMatchObject({
      output_format: 'gif',
      frame_count: 12,
      frame_duration_ms: 150,
    })

    const pngPrepared = prepareSubmission({
      ...settings,
      model: 'gpt-image-2.6-sunburst',
      count: 1,
      protocolContext: { documentation },
      modelCapabilities: { allowed_provider_options: [] },
      protocolFields: { format: 'png', frame_count: '12', frame_duration_ms: '150' },
    })
    const pngBody = JSON.parse(pngPrepared.init.body as string)
    expect(pngBody.output_format).toBe('png')
    expect(pngBody).not.toHaveProperty('frame_count')
    expect(pngBody).not.toHaveProperty('frame_duration_ms')

    expect(() => prepareSubmission({
      ...settings,
      model: 'gpt-image-2.6-sunburst',
      count: 2,
      protocolContext: { documentation },
      modelCapabilities: { allowed_provider_options: [] },
      protocolFields: { format: 'svg' },
    })).toThrow('SVG 矢量格式仅支持生成单张图片（n=1）')
  })

  it('keeps documented native parameters and multipart encoding in the prepared request', () => {
    const documentation = readDocumentation(fixture['client/stability-images'].manifest.documentation)!
    const prepared = prepareSubmission({ ...settings, protocol: 'STABILITY_IMAGES', protocolContext: { documentation }, protocolFields: { aspect_ratio: '16:9' } })
    expect(prepared.url).toContain('/protocols/stability/')
    expect(prepared.snapshot.encoding).toBe('multipart')
    expect(prepared.snapshot.headers['x-media2api-model']).toBe(settings.model)
    expect(prepared.snapshot.headers['content-type']).toBeUndefined()
    expect(JSON.parse(prepared.snapshot.body).prompt).toBe(settings.prompt)
  })
})


describe('playground response display snapshots', () => {
  const request = { method: 'POST' as const, path: '/v1/images/generations' }
  it('keeps response status and safe headers while redacting credentials and embedded image bytes', () => {
    const headers = new Headers({ 'Content-Type': 'application/json', 'X-Request-ID': 'req_fixture', 'Set-Cookie': 'session=private', 'X-Secret': 'private' })
    const body = {
      api_key: 'unknown_secret', nested: { authorization: 'Bearer private' },
      error: { message: `Echo ${settings.key}` },
      data: [{ b64_json: 'image_bytes', revised_prompt: 'A paper boat' }],
      inlineData: { mimeType: 'image/png', data: 'gemini_image_bytes' },
      pdfPart: { inlineData: { mimeType: 'application/pdf', data: 'JVBERi0xLjQK' } },
      videoPart: { inlineData: { mimeType: 'video/mp4', data: 'AAAAIGZ0eXBpc29t' } },
      url: 'https://example.test/image?token=private&size=1024',
    }
    const text = JSON.stringify(body)
    const snapshot = prepareResponseSnapshot({ status: 502, headers }, body, request, settings.key)
    expect(snapshot).toMatchObject({ method: 'POST', path: request.path, status: 502, mediaOmitted: true, truncated: false, headers: { 'content-type': 'application/json', 'x-request-id': 'req_fixture' } })
    expect(Object.keys(snapshot.headers)).toEqual(['content-type', 'x-request-id'])
    expect(snapshot.body).toContain('A paper boat')
    expect(snapshot.body).toContain('<IMAGE_DATA>')
    expect(snapshot.body).not.toMatch(/unknown_secret|private|image_bytes|gemini_image_bytes|m2a_live_test_secret/)
    expect(text).toBe(JSON.stringify(body))
    expect(headers.get('set-cookie')).toBe('session=private')
  })

  it('omits each supported native image encoding while retaining image URLs', () => {
    const body = {
      image: 'aW1hZ2U=',
      data: { image_base64: ['bWluaW1heA=='], binary_data_base64: ['amltaW5n'] },
      images: [{ image: { data: 'bmF0aXZl', mime_type: 'image/png' } }],
      output: { image: 'https://example.test/image.png' },
      [settings.key]: 'credential used as a field name',
    }
    const snapshot = prepareResponseSnapshot({ status: 200, headers: new Headers() }, body, request, settings.key)
    expect(snapshot.mediaOmitted).toBe(true)
    expect(snapshot.body).not.toMatch(/aW1hZ2U=|bWluaW1heA==|amltaW5n|bmF0aXZl|m2a_live_test_secret/)
    expect(snapshot.body).toContain('https://example.test/image.png')
    expect(snapshot.body).toContain('<API_KEY>')
    expect(JSON.parse(snapshot.body).data.image_base64).toEqual(['<IMAGE_DATA>'])
    expect(JSON.parse(snapshot.body).images[0].image.data).toBe('<IMAGE_DATA>')
  })

  it('bounds malformed and deeply nested responses without throwing', () => {
    const response = { status: 500, headers: new Headers() }
    const large = prepareResponseSnapshot(response, 'x'.repeat(100_000), request, '')
    expect(large.truncated).toBe(true)
    expect(large.body.length).toBeLessThan(65_540)
    let value: unknown = 'deep'
    for (let index = 0; index < 40; index++) value = { nested: value }
    const deep = prepareResponseSnapshot(response, value, request, '')
    expect(deep.truncated).toBe(true)
    expect(deep.body).toContain('<TRUNCATED>')
    const repeated = { first: 'x'.repeat(50_000), nested: { second: 'y'.repeat(50_000), third: 'z'.repeat(50_000) } }
    const bounded = prepareResponseSnapshot(response, repeated, request, '')
    expect(bounded.truncated).toBe(true)
    expect(bounded.body.length).toBeLessThan(65_540)
    expect(bounded.body).not.toContain('zzzz')
    const boundary = prepareResponseSnapshot(response, 'x'.repeat(65_530) + settings.key, request, settings.key)
    expect(boundary.body).not.toContain(settings.key.slice(0, 6))
    expect(boundary.truncated).toBe(true)
    const empty = prepareResponseSnapshot({ status: 204, headers: new Headers() }, '', request, '')
    expect(empty.body).toBe('')
  })
})
