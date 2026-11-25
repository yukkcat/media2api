import fixture from './fixtures/plugin-documentation.json'
import { readDocumentation } from '../src/shared/domain/plugin-documentation'
import { describe, expect, it } from 'vitest'
import { parsePreviewDocument, previewJSON, previewProtocols, previewRequest, previewResponse, previewTemplate, readImageConversionPreview } from '../src/features/plugins/image-conversion-preview-data'

describe('image conversion preview documents', () => {
  it('retains exact JSON numbers in request and custom mapping drafts', () => {
    const input = parsePreviewDocument('{"seed":9223372036854775807,"amount":1}', '请求')
    expect(previewJSON(input)).toContain('9223372036854775807')
    expect(previewJSON(input)).not.toContain('9223372036854776000')
  })
  it.each(['null', '[]', '"json"', '{bad', '1'])('rejects non-object and malformed documents (%s)', value => {
    expect(() => parsePreviewDocument(value, '请求 JSON')).toThrow('请求 JSON')
  })
  it('applies the backend byte bound before posting a document', () => {
    expect(() => parsePreviewDocument(JSON.stringify({ prompt: '图'.repeat(22000) }), '请求')).toThrow('64 KiB')
  })
  it('uses sample Base64 bytes or preview artifacts, never pretend remote URLs', () => {
    for (const { value } of previewProtocols) {
      const edit = previewRequest(value, 'edit', 'image-demo')
      expect(() => parsePreviewDocument(edit, '请求')).not.toThrow()
      expect(edit).not.toContain('https://')
      expect(edit).not.toContain('http://')
      const omitsReferenceImage = ['IMAGEN_IMAGES', 'ZHIPU_IMAGES'].includes(value)
      expect(edit).toContain(value === 'CUSTOM' ? 'preview-image-1' : omitsReferenceImage ? 'prompt' : 'iVBORw0KGgo')
      const entry = Object.values(fixture).find(item => 'client_permission' in item && item.client_permission === value)
      const doc = readDocumentation(entry?.manifest.documentation)
      expect(previewRequest(value, 'generate', 'image-demo', undefined, doc, { parameter_model: doc?.models[0]?.id ?? '' })).not.toContain('iVBORw0KGgo')
    }
  })
  it.each(previewProtocols.map(({ value }) => value))('provides editable, bounded response samples for %s', protocol => {
    const response = previewResponse(protocol)
    expect(() => parsePreviewDocument(response, '上游响应 JSON')).not.toThrow()
    const urls = response.match(/https?:\/\/[^"\s\\]+/g) ?? []
    for (const url of urls) expect(url).toBe('https://preview.invalid/artifacts/preview-image-1.png')
    expect(response.includes('iVBORw0KGgo') || urls.length > 0).toBe(true)
  })
  it('keeps editable template examples paired with the selected scenario', () => {
    for (const direction of ['client', 'provider'] as const) {
      expect(previewTemplate(direction, 'edit')).toContain('image-edit-v1')
      expect(previewTemplate(direction, 'generate')).toContain('image-text-v1')
    }
  })
})

describe('image conversion preview responses', () => {
  it('keeps the decoded intermediate request when upstream encoding fails', () => {
    const response = { compatible: false, codec_revision: 'image-v1', image_request: { operation: 'edit' }, issue: { stage: 'encode', message: 'unsupported capability' }, simulated_assets: true }
    expect(readImageConversionPreview(response)).toEqual(response)
  })
  it('preserves omission reasons instead of treating compatible as lossless', () => {
    const response = { compatible: true, codec_revision: 'image-v1', image_request: {}, provider_request: {}, omitted_fields: [{ path: 'generation.seed', reason: 'not supported' }] }
    expect(readImageConversionPreview(response).omitted_fields).toEqual(response.omitted_fields)
  })
  it('accepts result intermediate and downstream response for the response direction', () => {
    const response = { compatible: true, codec_revision: 'image-v1', image_result: { outcome: 'complete' }, client_response: { data: [] }, simulated_assets: true }
    expect(readImageConversionPreview(response, 'response')).toEqual(response)
    expect(() => readImageConversionPreview(response)).toThrow('无法识别')
  })
  it('keeps the decoded intermediate result when downstream response encoding fails', () => {
    const response = { compatible: false, codec_revision: 'image-v1', image_result: { outcome: 'complete' }, issue: { stage: 'response_encode', message: 'unsupported result' } }
    expect(readImageConversionPreview(response, 'response')).toEqual(response)
  })
  it('accepts upstream response parsing failures without inventing a result', () => {
    const response = { compatible: false, codec_revision: 'image-v1', issue: { stage: 'response_decode', message: 'no image output' } }
    expect(readImageConversionPreview(response, 'response')).toEqual(response)
  })
  it.each([
    { compatible: true, codec_revision: 'v1', image_result: {} },
    { compatible: true, codec_revision: 'v1', image_request: {}, provider_request: {} },
    { compatible: true, codec_revision: 'v1', image_result: {}, client_response: {}, image_request: {} },
    { compatible: false, codec_revision: 'v1', image_result: [], issue: { stage: 'response_encode', message: 'bad result' } },
    { compatible: false, codec_revision: 'v1', issue: { stage: 'unexpected_response', message: 'unknown stage' } },
  ])('rejects incomplete or mixed direction response conversion outputs', response => {
    expect(() => readImageConversionPreview(response, 'response')).toThrow('无法识别')
  })
  it.each([null, {}, { compatible: true, codec_revision: 'v1' }, { compatible: false, codec_revision: 'v1' }, { compatible: false, codec_revision: 'v1', issue: { stage: 'surprise', message: 'error' } }, { compatible: false, codec_revision: 'v1', issue: { stage: 'encode', message: 'error' }, image_request: [] }])('rejects incomplete or unknown response shapes', response => {
    expect(() => readImageConversionPreview(response)).toThrow('无法识别')
  })
})
