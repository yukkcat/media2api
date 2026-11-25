import { describe, expect, it, vi } from 'vitest'
import fixture from './fixtures/plugin-documentation.json'
import { bindExample, defaultControls, readDocumentation } from '../src/shared/domain/plugin-documentation'
import { buildAdditionalExample } from '../src/features/plugins/example-languages'
import { exampleLanguages, type AdditionalExampleLanguage, type ExampleRequest } from '../src/features/plugins/example-request'

// Inspect the exact HTTP contract each shared renderer receives. Runtime suites
// separately execute generated programs against local stubs.
vi.mock('../src/features/plugins/example-node-php', () => ({ renderNodeExample: JSON.stringify, renderPHPExample: JSON.stringify }))
vi.mock('../src/features/plugins/example-compiled', () => ({ renderGoExample: JSON.stringify, renderJavaExample: JSON.stringify, renderCSharpExample: JSON.stringify }))
const languages = exampleLanguages.map(item => item.value).filter((value): value is AdditionalExampleLanguage => value !== 'curl' && value !== 'python')

describe.each(languages)('%s receives backend documentation recipes', language => {
  it.each(['generate', 'edit', 'multi', 'mask'])('preserves OpenAI %s fields and files', scenario => {
    const doc = readDocumentation(fixture['provider/openai-images'].manifest.documentation)!
    const model = doc.models[0]
    const example = bindExample(doc.examples.find(item => item.id === scenario)!, model, { ...defaultControls(model), size: '2048x1536', quality: 'max' })
    const request: ExampleRequest = JSON.parse(buildAdditionalExample(language, example.request))
    const fields = { model: model.id, prompt: expect.any(String), n: 1, size: '2048x1536', quality: 'max', output_format: 'png' }
    expect(request.endpoint).toBe(`https://api.openai.com/v1/images/${scenario === 'generate' ? 'generations' : 'edits'}`)
    expect(request.headers.Authorization).toBe('Bearer YOUR_OPENAI_API_KEY')
    if (scenario === 'generate') {
      expect(request.body).toEqual({ kind: 'json', payload: fields })
      expect(request.headers['Content-Type']).toBe('application/json')
    } else {
      const files = scenario === 'multi' ? ['reference-1.png', 'reference-2.png'] : ['reference.png']
      expect(request.body).toEqual({ kind: 'multipart', fields, files: [...files.map(file => ({ file, field: 'image[]', mimeType: 'image/png' })), ...(scenario === 'mask' ? [{ file: 'mask.png', field: 'mask', mimeType: 'image/png' }] : [])] })
      expect(request.headers).not.toHaveProperty('Content-Type')
    }
  })
  for (const direction of ['provider', 'client'] as const) {
    it.each(['generate', 'edit', 'multi'])(`preserves Gemini ${direction} %s payload`, scenario => {
      const doc = readDocumentation(fixture[`${direction}/gemini-images`].manifest.documentation)!
      const model = doc.models[0]
      const example = bindExample(doc.examples.find(item => item.id === scenario)!, model, { size: '2K', ratio: '3:2' })
      const request: ExampleRequest = JSON.parse(buildAdditionalExample(language, example.request))
      expect(request.endpoint).toBe(direction === 'provider' ? `https://generativelanguage.googleapis.com/v1beta/models/${model.id}:generateContent` : 'https://your-media2api.example.com/v1beta/models/image-pro:generateContent')
      expect(request.headers['x-goog-api-key']).toBe(direction === 'provider' ? 'YOUR_GEMINI_API_KEY' : 'YOUR_CLIENT_KEY')
      if (request.body.kind !== 'json') throw new Error('Expected JSON')
      expect(request.body.payload.generationConfig).toEqual({ responseModalities: ['TEXT', 'IMAGE'], imageConfig: { aspectRatio: '3:2', imageSize: '2K' } })
      const files = scenario === 'generate' ? [] : scenario === 'edit' ? ['reference.png'] : ['reference-1.png', 'reference-2.png']
      expect(request.body.inlineImages ?? []).toEqual(files.map((file, index) => ({ file, path: ['contents', 0, 'parts', index + 1, 'inlineData', 'data'] })))
    })
  }
  it.each(['generate', 'edit', 'multi', 'mask'])('preserves OpenAI client authentication and %s request fields', scenario => {
    const doc = readDocumentation(fixture['client/openai-images'].manifest.documentation)!
    const model = doc.models[0]
    const example = bindExample(doc.examples.find(item => item.id === scenario)!, model, { size: '2048x1536', quality: 'max' })
    const request: ExampleRequest = JSON.parse(buildAdditionalExample(language, example.request))
    expect(request.headers.Authorization).toBe('Bearer YOUR_CLIENT_KEY')
    expect(request.headers).not.toHaveProperty('Idempotency-Key')
    expect(request.endpoint).toBe(`https://your-media2api.example.com/v1/images/${scenario === 'generate' ? 'generations' : 'edits'}`)
    if (request.body.kind === 'none') throw new Error('Expected an image request body')
    const fields = request.body.kind === 'json' ? request.body.payload : request.body.fields
    expect(fields).toMatchObject({ model: 'image-pro', n: 1, size: '2048x1536', quality: 'max', response_format: 'b64_json' })
  })

  it('validates controls before rendering and omits optional legacy Gemini geometry', () => {
    const openai = readDocumentation(fixture['provider/openai-images'].manifest.documentation)!
    const fixed = openai.models.find(model => model.id === 'gpt-image-1.5')!
    expect(() => buildAdditionalExample(language, bindExample(openai.examples[0], fixed, { size: '2048x2048', quality: 'medium' }).request)).toThrow()
    const gemini = readDocumentation(fixture['client/gemini-images'].manifest.documentation)!
    const legacy = gemini.models.find(model => model.id === 'gemini-2.5-flash-image')!
    expect(() => buildAdditionalExample(language, bindExample(gemini.examples[0], legacy, { size: '4K', ratio: '1:1' }).request)).toThrow()
    const request = JSON.parse(buildAdditionalExample(language, bindExample(gemini.examples[0], legacy, defaultControls(legacy)).request))
    expect(request.body.payload.generationConfig).not.toHaveProperty('imageConfig')
  })
})
