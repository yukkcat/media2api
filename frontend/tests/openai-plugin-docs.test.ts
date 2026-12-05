import { describe, expect, it } from 'vitest'
import fixture from './fixtures/plugin-documentation.json'
import { bindExample, controlError, defaultControls, examplesForModel, fieldsForModel, readDocumentation, sizeError, substitute } from '../src/shared/domain/plugin-documentation'
import { buildExample } from '../src/features/plugins/example-languages'
import type { DocModel } from '../src/shared/domain/plugin-documentation-types'

const provider = readDocumentation(fixture['provider/openai-images'].manifest.documentation)!
const client = readDocumentation(fixture['client/openai-images'].manifest.documentation)!
const sizeControl = (model: DocModel) => model.controls.find(control => control.id === 'size')!
const qualityControl = (model: DocModel) => model.controls.find(control => control.id === 'quality')!
const modern = provider.models[0]
function curlPayload(code: string) { return JSON.parse(code.split("<<'JSON'\n")[1].split('\nJSON')[0]) }
function pythonPayload(code: string) {
  const match = code.match(/^payload = (\{[\s\S]*?^\})/m)
  if (!match) throw new Error('Missing concrete Python payload')
  return JSON.parse(match[1])
}

describe('OpenAI model rules from the plugin catalog', () => {
  it('retains the five public GPT Image models and their model-specific quality choices', () => {
    expect(provider.models.map(model => model.id)).toEqual(['gpt-image-2.6-sunburst', 'gpt-image-2.6-flare', 'gpt-image-2.5-sunburst', 'gpt-image-2.5-flare', 'gpt-image-2'])
    expect(modern.facts!.model_ids).toContain('gpt-image-2.6-sunburst')
    expect(provider.models.find(model => model.id === 'gpt-image-2.5-sunburst')!.facts!.model_ids).toContain('gpt-image-2.5-sunburst-2026-09-08')
    expect(qualityControl(modern).options.map(option => option.value)).toEqual(['auto', 'low', 'medium', 'high', 'xhigh', 'max'])
    const previous = provider.models.find(model => model.id === 'gpt-image-2')!
    expect(qualityControl(previous).options.map(option => option.value)).toEqual(['auto', 'low', 'medium', 'high'])
    expect(() => bindExample(provider.examples[0], previous, { size: '1024x1024', quality: 'max' })).toThrow()
    const qualityField = provider.operations[0].fields.find(field => field.name === 'quality')!
    expect(substitute(qualityField.value, previous)).toBe('auto、low、medium、high')
  })

  it.each(['auto', '1024x640', '640x1024', '1536x512', '512x1536', '3840x2160', '2160x3840', '2048x1536', '1152x2048', '2560x1440'])('accepts inclusive custom dimensions: %s', size => {
    expect(sizeError(sizeControl(modern).size_rules!, size)).toBeNull()
  })

  it.each([
    ['1025x1024', '16 的倍数'], ['3856x1024', '3840 像素'], ['1024x624', '655,360'],
    ['3840x2176', '8,294,400'], ['1552x512', '3:1'], ['512x1552', '3:1'], ['9007199254740992x1024', '尺寸过大'],
  ])('rejects dimensions using the documented rule: %s', (size, message) => {
    expect(controlError(sizeControl(modern), size)).toContain(message)
    expect(() => bindExample(provider.examples[0], modern, { size, quality: 'medium' })).toThrow(message)
  })

  it.each(['', '0x1024', '-1024x1024', '1e3x1024', '1024.0x1024', '01024x1024', '1024 x 1024', '1024×1024', '1024x1024\n', "1024x1024'; echo injected", '$(echo 1024)x1024'])('rejects malformed custom dimensions: %s', size => {
    expect(() => bindExample(provider.examples[0], modern, { size, quality: 'medium' })).toThrow()
  })

  it('applies the documented dimension rules to every current model', () => {
    for (const model of provider.models) {
      expect(sizeControl(model).size_rules).toBeDefined()
      for (const option of sizeControl(model).options.filter(option => option.value !== 'custom')) expect(controlError(sizeControl(model), option.value)).toBeNull()
    }
    expect(sizeControl(modern).size_rules!.experimental_above_pixels).toBe(3_686_400)
    for (const value of ['2048x2048', '3840x2160']) expect(sizeControl(modern).options.find(option => option.value === value)!.label).toContain('实验性')
  })
})

describe('OpenAI recipes rendered by the shared example generator', () => {
  it.each(provider.models)('renders every declared size and quality for $id', model => {
    for (const size of sizeControl(model).options.filter(option => option.value !== 'custom')) {
      for (const quality of qualityControl(model).options) {
        const example = bindExample(provider.examples[0], model, { size: size.value, quality: quality.value })
        const curl = buildExample('curl', example.request, example.response_images)
        expect(curlPayload(curl)).toEqual({ model: model.id, prompt: expect.any(String), n: 1, size: size.value, quality: quality.value, output_format: 'png' })
        expect(curl).toContain('https://api.openai.com/v1/images/generations')
        expect(curl).toContain('Authorization: Bearer YOUR_OPENAI_API_KEY')
        expect(curl).not.toMatch(/response_format|style|Idempotency-Key|YOUR_CLIENT_KEY/)
      }
    }
  })

  it.each(['generate', 'edit', 'multi', 'mask'])('preserves custom sizes and response fields for %s', scenario => {
    const source = provider.examples.find(example => example.id === scenario)!
    const example = bindExample(source, modern, { size: '2048x1536', quality: 'max' })
    const curl = buildExample('curl', example.request, example.response_images)
    const python = buildExample('python', example.request, example.response_images)
    expect(pythonPayload(python)).toMatchObject({ model: modern.id, size: '2048x1536', quality: 'max', n: 1 })
    expect(example.response).toMatchObject({ size: '2048x1536', quality: 'max', output_format: 'png', data: [{ b64_json: '<BASE64_IMAGE_DATA>' }] })
    if (scenario === 'generate') expect(curlPayload(curl)).toMatchObject({ size: '2048x1536', quality: 'max' })
    else {
      expect(curl).toContain("--form-string 'size=2048x1536'")
      expect(curl.match(/--form 'image\[\]=@/g)).toHaveLength(scenario === 'multi' ? 2 : 1)
      expect(curl.includes('mask=@"mask.png"')).toBe(scenario === 'mask')
      expect(curl).not.toContain('Content-Type:')
      expect(python).toContain('data=payload, files=files')
      expect(python).toContain('stack.enter_context(open(')
    }
    const automatic = bindExample(source, modern, { size: 'auto', quality: 'auto' })
    expect(automatic.response).not.toHaveProperty('size')
    expect(automatic.response).not.toHaveProperty('quality')
    expect(source.response).toMatchObject({ size: '1024x1024', quality: 'medium' })
  })

  it('uses client credentials, public model IDs and platform delivery fields from client metadata', () => {
    const example = bindExample(client.examples[0], client.models[0], defaultControls(client.models[0]))
    const curl = buildExample('curl', example.request, example.response_images)
    expect(curl).toContain('https://your-media2api.example.com/v1/images/generations')
    expect(curl).toContain('Authorization: Bearer YOUR_CLIENT_KEY')
    expect(curl).not.toContain('Idempotency-Key')
    expect(curlPayload(curl)).toMatchObject({ model: 'image-pro', response_format: 'b64_json' })
  })

  it('renders response decoding from the declared image selector', () => {
    const example = bindExample(provider.examples[0], modern)
    const python = buildExample('python', example.request, example.response_images)
    expect(example.response_images).toEqual({ path: ['data', '*'], data_field: 'b64_json', mime_type: 'image/png' })
    expect(python).toContain('response.raise_for_status()')
    expect(python).toContain('for image in walk(body, ["data","*"]):')
    expect(python).toContain('data = lookup(image, ["b64_json"])')
    expect(python).toContain('base64.b64decode(data, validate=True)')
    expect(python).toContain('No image returned')
  })

  it('renders SVG vector and animated GIF generation recipes across languages', () => {
    const svgExample = bindExample(provider.examples.find(example => example.id === 'svg')!, modern)
    expect(curlPayload(buildExample('curl', svgExample.request))).toMatchObject({
      model: 'gpt-image-2.6-sunburst',
      output_format: 'svg',
      n: 1,
    })
    const svgPython = buildExample('python', svgExample.request, svgExample.response_images)
    expect(svgPython).toContain('"image/svg+xml"')

    const gifExample = bindExample(provider.examples.find(example => example.id === 'gif')!, modern, {
      gif_frame_count: '12',
      gif_frame_duration_ms: '150',
    })
    expect(curlPayload(buildExample('curl', gifExample.request))).toMatchObject({
      model: 'gpt-image-2.6-sunburst',
      output_format: 'gif',
      frame_count: 12,
      frame_duration_ms: 150,
    })
    for (const lang of ['curl', 'python', 'go', 'typescript', 'php'] as const) {
      const code = buildExample(lang, gifExample.request, gifExample.response_images)
      expect(code).toContain('frame_count')
      expect(code).toContain('frame_duration_ms')
    }

    const older25 = provider.models.find(model => model.id === 'gpt-image-2.5-sunburst')!
    expect(examplesForModel(provider, modern).map(item => item.id)).toEqual(['generate', 'svg', 'gif', 'edit', 'multi', 'mask'])
    expect(examplesForModel(provider, older25).map(item => item.id)).toEqual(['generate', 'edit', 'multi', 'mask'])
    expect(older25.controls.find(c => c.id === 'format')!.options.map(o => o.value)).toEqual(['png', 'jpeg', 'webp'])
    expect(fieldsForModel(provider.operations[0].fields, older25).some(f => f.name === 'frame_count / frame_duration_ms')).toBe(false)
    expect(fieldsForModel(provider.operations[0].fields, modern).some(f => f.name === 'frame_count / frame_duration_ms')).toBe(true)
    expect(() => bindExample(provider.examples.find(example => example.id === 'svg')!, older25)).toThrow()
    expect(provider.guide_markdown).toContain('gpt-image-2.6-sunburst')
  })
})
