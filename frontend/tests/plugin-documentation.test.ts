import { describe, expect, it } from 'vitest'
import fixture from './fixtures/plugin-documentation.json'
import { readPluginPage } from '../src/shared/api/operator-catalog'
import { bindExample, controlError, defaultControls, exampleControls, readDocumentation, safeDocURL, sizeError, substitute } from '../src/shared/domain/plugin-documentation'
import type { DocExample, DocModel, ProtocolDocumentation } from '../src/shared/domain/plugin-documentation-types'

type FixtureKey = keyof typeof fixture
function document(key: FixtureKey = 'provider/openai-images'): ProtocolDocumentation {
  const result = readDocumentation(fixture[key].manifest.documentation)
  if (!result) throw new Error(`Fixture documentation rejected: ${key}`)
  return result
}
function page(data: unknown[]) { return readPluginPage({ data, scope: 'operator_process', snapshot_id: 'fixture-snapshot' }) }
function payload(example: DocExample): Record<string, unknown> {
  const body = example.request.body
  return body.kind === 'json' ? body.payload : body.kind === 'multipart' ? body.fields : {}
}
function model(doc: ProtocolDocumentation, id: string): DocModel { const found = doc.models.find(value => value.id === id); if (!found) throw new Error(id); return found }

describe('plugin documentation transport and isolation', () => {
  it('preserves every registered documentation package including its full language inputs', () => {
    const catalog = page(Object.values(fixture))
    expect(catalog.data).toHaveLength(Object.keys(fixture).length)
    expect(catalog.data.some(entry => entry.manifest.key.kind === 'provider' && entry.manifest.key.id === 'media2api-images')).toBe(true)
    for (const entry of catalog.data) {
      const key = `${entry.manifest.key.kind}/${entry.manifest.key.id}` as FixtureKey
      expect(entry.manifest.documentation).toEqual(fixture[key].manifest.documentation)
    }
  })

  it('uses trusted third-party metadata regardless of its plugin ID', () => {
    const entry = structuredClone(fixture['provider/openai-images'])
    entry.manifest.key.id = 'acme-photo-plugin'
    entry.manifest.name = 'Acme Photo'
    entry.origin = 'trusted'
    entry.provider_binding.protocol = 'CUSTOM'
    entry.provider_binding.adapter_revision = 'plugin/acme-photo-plugin/1'
    entry.manifest.documentation.summary = 'Acme supplied image guide'
    entry.manifest.documentation.examples[0].request.endpoint = 'https://photos.acme.example/v1/images'
    const doc = page([entry]).data[0].manifest.documentation!
    expect(doc.summary).toBe('Acme supplied image guide')
    expect(doc.examples[0].request.endpoint).toBe('https://photos.acme.example/v1/images')
    expect(doc.models).toEqual(entry.manifest.documentation.models)
    const without = { ...entry, manifest: { ...entry.manifest, key: { ...entry.manifest.key, id: 'openai-images' }, documentation: undefined } }
    expect(page([without]).data[0].manifest.documentation).toBeUndefined()
  })

  it('clones nested catalog data and bound examples without contaminating later selections', () => {
    const entry = structuredClone(fixture['provider/gemini-images'])
    const parsed = page([entry]).data[0].manifest.documentation!
    const before = structuredClone(parsed)
    entry.manifest.documentation.models[0].controls[0].options[0].label = 'mutated input'
    entry.manifest.documentation.examples[0].request.body.payload.contents[0].parts[0].text = 'mutated prompt'
    expect(parsed).toEqual(before)
    const selected = parsed.models[0]
    const bound = bindExample(parsed.examples[0], selected, { ratio: '3:2', size: '2K' })
    expect(bound.request.endpoint).toContain(selected.id)
    expect(payload(bound)).toHaveProperty('generationConfig.imageConfig', { aspectRatio: '3:2', imageSize: '2K' })
    bound.response.mutated = true
    expect(parsed).toEqual(before)
    expect(payload(bindExample(parsed.examples[0], selected))).not.toHaveProperty('generationConfig.imageConfig')
  })
})

describe('reject malformed documentation while retaining catalog metadata', () => {
  const invalid: [string, (doc: ProtocolDocumentation) => void][] = [
    ['unknown schema', doc => { (doc as { schema_version: string }).schema_version = 'v2' }],
    ['script URL', doc => { doc.links![0].url = 'javascript:alert(1)' }],
    ['insecure URL', doc => { doc.links![0].url = 'http://example.com' }],
    ['credential URL', doc => { doc.links![0].url = 'https://user:pass@example.com' }],
    ['templated destination host', doc => { doc.examples[0].request.endpoint = 'https://{{model}}/v1/images' }],
    ['unknown body encoding', doc => { Object.assign(doc.examples[0].request.body, { kind: 'script' }) }],
    ['mixed body encoding', doc => { Object.assign(doc.examples[0].request.body, { fields: { invalid: true } }) }],
    ['unknown HTTP method', doc => { Object.assign(doc.examples[0].request, { method: 'TRACE' }) }],
    ['GET with a request body', doc => { doc.examples[0].request.method = 'GET' }],
    ['HEAD with a request body', doc => { doc.examples[0].request.method = 'HEAD' }],
    ...(['payload', 'fields', 'files', 'inlineImages'] as const).map(key => [
      `bodyless request with ${key}`, (doc: ProtocolDocumentation) => {
        doc.examples[0].bindings = []
        doc.examples[0].request.body = { kind: 'none', [key]: key === 'payload' || key === 'fields' ? {} : [] }
      },
    ] as [string, (doc: ProtocolDocumentation) => void]),
    ['unsafe binding path', doc => { doc.examples[0].bindings![0].path = ['__proto__', 'polluted'] }],
    ['missing binding path', doc => { doc.examples[0].bindings![0].path = ['missing'] }],
    ['model binding without models', doc => { doc.models = []; doc.operations.forEach(op => { op.fields = [] }); doc.examples[0].bindings = [{ source: 'model', target: 'body', path: ['model'] }] }],
    ['container binding', doc => { const example = doc.examples[0]; payload(example).config = { model: 'demo' }; example.bindings!.push({ source: 'model', target: 'body', path: ['config'] }, { source: 'model', target: 'body', path: ['config', 'model'] }) }],
    ['duplicate binding', doc => { doc.examples[0].bindings!.push(structuredClone(doc.examples[0].bindings![0])) }],
    ['too long binding path', doc => { doc.examples[0].bindings![0].path = Array(33).fill('data') }],
    ['unsafe image selector', doc => { doc.examples[0].response_images!.data_field = 'nested.constructor.value' }],
    ['missing control', doc => { doc.models[0].controls = doc.models[0].controls.filter(control => control.id !== 'size') }],
    ['duplicate model', doc => { doc.models.push(structuredClone(doc.models[0])) }],
    ['header injection', doc => { doc.examples[0].request.headers.Authorization = 'Bearer key\r\nInjected: true' }],
    ['executable template', doc => { doc.summary = '{{process.exit()}}' }],
    ['unknown template fact', doc => { doc.summary = '{{missing_fact}}' }],
    ['too many fields', doc => { doc.overview = Array.from({ length: 65 }, () => ({ name: 'field', value: 'value' })) }],
    ['too many operations', doc => { doc.operations = Array.from({ length: 33 }, (_, i) => ({ ...doc.operations[0], id: `op-${i}` })) }],
    ['inverted size rules', doc => { const rules = doc.models[0].controls[0].size_rules!; rules.min_pixels = rules.max_pixels + 1 }],
  ]
  it.each(invalid)('%s falls back to the plugin metadata', (_name, mutate) => {
    const doc = document(); mutate(doc)
    const entry = { ...fixture['provider/openai-images'], manifest: { ...fixture['provider/openai-images'].manifest, documentation: doc } }
    const parsed = page([entry]).data[0]
    expect(parsed.manifest.documentation).toBeUndefined()
    expect(parsed.manifest.name).toBe(entry.manifest.name)
    expect(parsed.provider_binding).toEqual(entry.provider_binding)
  })

  it('rejects documents beyond the 128 KiB contract limit', () => {
    const doc = document()
    doc.overview = Array.from({ length: 10 }, () => ({ name: 'large field', value: 'x'.repeat(16_000) }))
    expect(readDocumentation(doc)).toBeUndefined()
  })

  it.each(['javascript:alert(1)', 'data:text/html,hello', 'http://example.com', 'https://user:pass@example.com', 'https://example.com\\@evil.example', '//example.com'])('rejects unsafe links: %s', url => {
    expect(safeDocURL(url)).toBe(false)
  })
})

describe('generic controls and example bindings', () => {
  it('updates GPT Image model and parameter selections in platform requests and responses', () => {
    const doc = document('client/platform-images')
    for (const selected of doc.models) {
      const source = doc.examples.find(example => example.id === 'generate')!
      const defaults = bindExample(source, selected)
      expect(payload(defaults).model).toBe(selected.id)
      expect(defaults.response.model).toBe(selected.id)
      for (const field of ['size', 'aspect_ratio', 'image_size', 'output_format', 'background']) {
        expect(payload(defaults)).not.toHaveProperty(field)
      }
      const changed = bindExample(source, selected, {
        ...defaultControls(selected), size: '1536x1024', aspect_ratio: '3:2', image_size: '2K', output_format: 'webp', background: 'opaque',
      })
      expect(payload(changed)).toMatchObject({
        model: selected.id, size: '1536x1024', aspect_ratio: '3:2', image_size: '2K', output_format: 'webp', background: 'opaque',
      })
      expect(payload(bindExample(source, selected))).toEqual(payload(defaults))
    }
  })

  it('keeps GPT Image reference inputs independent from URL and Base64 responses', () => {
    const doc = document('client/platform-images')
    for (const example of doc.examples.filter(item => item.request.body.kind !== 'none')) {
      const bound = bindExample(example, doc.models[0])
      const request = payload(bound)
      const outputs = bound.response.data as Record<string, unknown>[]
      expect(outputs[0]).toHaveProperty(String(request.response_format))
      if (example.id === 'edit') expect(request.image).toBe('https://your-image-host.example/reference.png')
      if (example.id === 'edit-base64') expect(request.image).toEqual({ b64_json: '<BASE64_IMAGE_DATA>' })
      expect(request).not.toHaveProperty('reference_images')
    }
  })

  it('preserves bodyless polling and cancellation methods without adding image parameters', () => {
    for (const key of ['client/platform-images', 'provider/media2api-images'] as const) {
      const doc = document(key)
      for (const [id, method] of [['poll', 'GET'], ['cancel', 'POST']] as const) {
        const source = doc.examples.find(example => example.id === id)!
        const bound = bindExample(source, doc.models[0], {
          size: 'invalid', aspect_ratio: 'invalid', image_size: 'invalid', output_format: 'invalid', background: 'invalid',
        })
        expect(exampleControls(source, doc.models[0])).toEqual([])
        expect(bound.request).toMatchObject({ method, body: { kind: 'none' } })
        expect(bound.request.body).toEqual({ kind: 'none' })
        expect(bound.request.endpoint).toContain('/v1/images/jobs/RETURNED_JOB_ID')
        expect(readDocumentation(doc)).toBeDefined()
      }
    }
  })

  it('includes control dependencies in model order without validating unrelated selections', () => {
    const doc = document('provider/gemini-images'); const selected = doc.models[0]
    selected.controls.push({ id: 'unrelated', label: 'Unrelated', default: 'default', options: [{ value: 'default', label: 'Default' }] })
    const source = structuredClone(doc.examples[0])
    source.bindings = source.bindings!.filter(binding => binding.source === 'size')
    expect(exampleControls(source, selected).map(control => control.id)).toEqual(['ratio', 'size'])
    const selections = { ...defaultControls(selected), ratio: '3:2', size: '2K', unrelated: 'invalid' }
    expect(payload(bindExample(source, selected, selections))).toHaveProperty('generationConfig.imageConfig.imageSize', '2K')
    expect(() => bindExample(source, selected, { ...selections, ratio: 'invalid' })).toThrow()
  })

  it('substitutes declared facts and model IDs without evaluating text', () => {
    const selected = document().models[0]
    expect(substitute('{{model}} · {{qualities}}', selected)).toBe(`${selected.id} · ${selected.facts!.qualities}`)
    expect(substitute('{{globalThis.alert(1)}}', selected)).toBe('{{globalThis.alert(1)}}')
  })

  it('binds custom dimensions to JSON, multipart and response samples, omitting automatic response values', () => {
    const doc = document(); const selected = doc.models[0]
    for (const example of doc.examples) {
      const bound = bindExample(example, selected, { ...defaultControls(selected), size: '2048x1536', quality: 'max' })
      expect(payload(bound)).toMatchObject({ model: selected.id, size: '2048x1536', quality: 'max', n: 1 })
      expect(bound.response).toMatchObject({ output_format: example.response.output_format, size: '2048x1536', quality: 'max' })
      const automatic = bindExample(example, selected, { ...defaultControls(selected), size: 'auto', quality: 'auto' })
      expect(payload(automatic)).toMatchObject({ output_format: example.response.output_format, size: 'auto', quality: 'auto' })
      expect(automatic.response).not.toHaveProperty('size')
      expect(automatic.response).not.toHaveProperty('quality')
    }
  })

  it('uses defaults for omitted controls while validating explicit selections', () => {
    const doc = document(); const selected = doc.models[0]
    expect(payload(bindExample(doc.examples[0], selected, { size: '2048x1536' }))).toMatchObject({ size: '2048x1536', quality: 'medium', output_format: 'png' })
    expect(payload(bindExample(doc.examples[0], selected, { format: 'webp' }))).toHaveProperty('output_format', 'webp')
    expect(() => bindExample(doc.examples[0], selected, { format: 'invalid' })).toThrow()
  })

  it('enforces documented size bounds and validates unrestricted pixel dimensions', () => {
    const doc = document(); const custom = doc.models[0].controls[0]
    for (const size of ['auto', '1024x640', '1536x512', '2048x1536', '3840x2160']) expect(sizeError(custom.size_rules!, size)).toBeNull()
    for (const size of ['1025x1024', '3856x1024', '1024x624', '3840x2176', '1552x512', '0x1024', '1e3x1024', '1024x1024\n']) expect(controlError(custom, size)).not.toBeNull()
    const fixedDoc = document('client/platform-images'); const fixed = fixedDoc.models[0]
    expect(() => bindExample(fixedDoc.examples[0], fixed, { size: '2048x2048' })).not.toThrow()
    expect(() => bindExample(fixedDoc.examples[0], fixed, { size: '2048x0' })).toThrow()
    expect(() => bindExample(fixedDoc.examples[0], fixed, defaultControls(fixed))).not.toThrow()
  })

  it('omits disabled Gemini imageSize while preserving the selected aspect ratio', () => {
    const doc = document('provider/gemini-images'); const fixed = model(doc, 'gemini-2.5-flash-image')
    const bound = bindExample(doc.examples[0], fixed, { size: 'default', ratio: '3:2' })
    expect(payload(bound)).toHaveProperty('generationConfig.imageConfig', { aspectRatio: '3:2' })
    expect(doc.examples[0].response_images).toMatchObject({ skip_field: 'thought', data_field: 'inlineData.data' })
  })

  it('keeps numeric values numeric and rejects incompatible plugin options before rendering', () => {
    const doc = document(); doc.models = [doc.models[0]]; doc.examples = [doc.examples[0]]; doc.operations = []
    doc.models[0].controls.push({ id: 'count', label: 'Count', default: '1', options: [{ value: '1', label: 'One' }, { value: '3', label: 'Three' }, { value: 'many', label: 'Invalid numeric option' }] })
    const source = doc.examples[0]; source.response.count = 1
    source.bindings!.push({ source: 'count', target: 'body', path: ['n'] }, { source: 'count', target: 'response', path: ['count'] })
    expect(readDocumentation(doc)).toBeUndefined()
    doc.models[0].controls.at(-1)!.options.pop()
    const parsed = readDocumentation(doc)!
    const selected = parsed.models[0]; const controls = { ...defaultControls(selected), count: '3' }
    const bound = bindExample(parsed.examples[0], selected, controls)
    expect(payload(bound).n).toBe(3); expect(bound.response.count).toBe(3)
    expect(() => bindExample(parsed.examples[0], selected, { ...controls, count: 'many' })).toThrow()
    expect(payload(source).n).toBe(1)
    doc.models[0].controls.at(-1)!.options.push({ value: 'auto', label: 'Automatic' })
    for (const binding of source.bindings!.filter(item => item.source === 'count')) binding.omit_values = ['auto']
    const automatic = readDocumentation(doc)!
    expect(payload(bindExample(automatic.examples[0], automatic.models[0], { ...controls, count: 'auto' }))).not.toHaveProperty('n')
  })
})
