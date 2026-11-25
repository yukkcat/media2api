import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { describe, expect, it, vi } from 'vitest'
import fixture from './fixtures/plugin-documentation.json'
import { readPluginPage } from '../src/shared/api/operator-catalog'
import { PluginIcon } from '../src/features/plugins/plugin-card'
import { bindExample, defaultControls, readDocumentation } from '../src/shared/domain/plugin-documentation'
import { buildExample } from '../src/features/plugins/example-languages'
import { exampleLanguages } from '../src/features/plugins/example-request'

const ids = ['qwen-images', 'seedream-images', 'grok-images'] as const

// Mock the exact glyph modules used by ProviderIcon so each assertion still
// distinguishes the selected brand and its Mono/Color variant.
vi.mock('@lobehub/icons/es/Recraft/components/Mono', () => ({ default: () => createElement('svg', { 'data-lobe-icon': 'Recraft' }) }))
vi.mock('@lobehub/icons/es/AdobeFirefly/components/Mono', () => ({ default: () => createElement('svg', { 'data-lobe-icon': 'AdobeFirefly' }) }))
vi.mock('@lobehub/icons/es/AdobeFirefly/components/Color', () => ({ default: () => createElement('svg', { 'data-lobe-icon': 'AdobeFirefly.Color' }) }))
vi.mock('@lobehub/icons/es/Flux/components/Mono', () => ({ default: () => createElement('svg', { 'data-lobe-icon': 'Flux' }) }))
vi.mock('@lobehub/icons/es/Stability/components/Mono', () => ({ default: () => createElement('svg', { 'data-lobe-icon': 'Stability' }) }))
vi.mock('@lobehub/icons/es/Stability/components/Color', () => ({ default: () => createElement('svg', { 'data-lobe-icon': 'Stability.Color' }) }))
vi.mock('@lobehub/icons/es/Hunyuan/components/Mono', () => ({ default: () => createElement('svg', { 'data-lobe-icon': 'Hunyuan' }) }))
vi.mock('@lobehub/icons/es/Hunyuan/components/Color', () => ({ default: () => createElement('svg', { 'data-lobe-icon': 'Hunyuan.Color' }) }))
vi.mock('@lobehub/icons/es/Zhipu/components/Mono', () => ({ default: () => createElement('svg', { 'data-lobe-icon': 'Zhipu' }) }))
vi.mock('@lobehub/icons/es/Zhipu/components/Color', () => ({ default: () => createElement('svg', { 'data-lobe-icon': 'Zhipu.Color' }) }))
vi.mock('@lobehub/icons/es/Minimax/components/Mono', () => ({ default: () => createElement('svg', { 'data-lobe-icon': 'Minimax' }) }))
vi.mock('@lobehub/icons/es/Minimax/components/Color', () => ({ default: () => createElement('svg', { 'data-lobe-icon': 'Minimax.Color' }) }))
vi.mock('@lobehub/icons/es/Qwen/components/Mono', () => ({ default: () => createElement('svg', { 'data-lobe-icon': 'Qwen' }) }))
vi.mock('@lobehub/icons/es/Jimeng/components/Mono', () => ({ default: () => createElement('svg', { 'data-lobe-icon': 'Jimeng' }) }))
vi.mock('@lobehub/icons/es/Bailian/components/Mono', () => ({ default: () => createElement('svg', { 'data-lobe-icon': 'Bailian' }) }))
vi.mock('@lobehub/icons/es/Google/components/Mono', () => ({ default: () => createElement('svg', { 'data-lobe-icon': 'Google' }) }))
vi.mock('@lobehub/icons/es/Doubao/components/Mono', () => ({ default: () => createElement('svg', { 'data-lobe-icon': 'Doubao' }) }))
vi.mock('@lobehub/icons/es/Qwen/components/Color', () => ({ default: () => createElement('svg', { 'data-lobe-icon': 'Qwen.Color' }) }))
vi.mock('@lobehub/icons/es/Jimeng/components/Color', () => ({ default: () => createElement('svg', { 'data-lobe-icon': 'Jimeng.Color' }) }))
vi.mock('@lobehub/icons/es/Bailian/components/Color', () => ({ default: () => createElement('svg', { 'data-lobe-icon': 'Bailian.Color' }) }))
vi.mock('@lobehub/icons/es/Google/components/Color', () => ({ default: () => createElement('svg', { 'data-lobe-icon': 'Google.Color' }) }))
vi.mock('@lobehub/icons/es/Ideogram/components/Mono', () => ({ default: () => createElement('svg', { 'data-lobe-icon': 'Ideogram' }) }))
vi.mock('@lobehub/icons/es/Doubao/components/Color', () => ({ default: () => createElement('svg', { 'data-lobe-icon': 'Doubao.Color' }) }))
vi.mock('@lobehub/icons/es/Grok/components/Mono', () => ({ default: () => createElement('svg', { 'data-lobe-icon': 'Grok' }) }))

describe.each([
  { id: 'recraft-images', brand: 'recraft', icon: 'Recraft', operations: ['generate', 'edit'], prefix: '/protocols/recraft/v1/', auth: 'Authorization' },
  { id: 'firefly-images', brand: 'firefly', icon: 'AdobeFirefly.Color', operations: ['generate', 'edit', 'upload', 'poll'], prefix: '/protocols/firefly/', auth: 'Authorization' },
  { id: 'flux-images', brand: 'flux', icon: 'Flux', operations: ['generate', 'edit', 'poll'], prefix: '/protocols/flux/v1/', auth: 'X-Key' },
  { id: 'stability-images', brand: 'stability', icon: 'Stability.Color', operations: ['generate', 'generate-ultra', 'generate-sd3', 'edit-inpaint', 'edit-erase', 'edit-outpaint', 'edit-search-and-replace', 'edit-search-and-recolor', 'edit-remove-background', 'edit-replace-background-and-relight', 'upscale-fast', 'upscale-conservative', 'upscale-creative', 'control-sketch', 'control-structure', 'control-style', 'control-style-transfer'], prefix: '/protocols/stability/v1/', auth: 'Authorization' },
  { id: 'hunyuan-images', brand: 'hunyuan', icon: 'Hunyuan.Color', operations: ['generate', 'edit', 'poll'], prefix: '/protocols/hunyuan/v1/', auth: 'Authorization' },
  { id: 'zhipu-images', brand: 'zhipu', icon: 'Zhipu.Color', operations: ['generate', 'async'], prefix: '/protocols/zhipu/v1/', auth: 'Authorization' },
  { id: 'minimax-images', brand: 'minimax', icon: 'Minimax.Color', operations: ['generate', 'edit'], prefix: '/protocols/minimax/v1/', auth: 'Authorization' },
  { id: 'qwen-native-images', brand: 'qwen', icon: 'Qwen.Color', operations: ['generate', 'edit', 'submit', 'poll'], prefix: '/protocols/qwen-native/v1/', auth: 'Authorization' },
  { id: 'jimeng-images', brand: 'jimeng', icon: 'Jimeng.Color', operations: ['submit', 'poll'], prefix: '/protocols/jimeng/v1/', auth: 'Authorization' },
  { id: 'wan-images', brand: 'wan', icon: 'Bailian.Color', operations: ['generate', 'edit', 'submit', 'poll'], prefix: '/protocols/wan/v1/', auth: 'Authorization' },
  { id: 'imagen-images', brand: 'imagen', icon: 'Google.Color', operations: ['generate'], prefix: '/protocols/imagen/v1/', auth: 'Authorization' },
  { id: 'ideogram-v4-images', brand: 'ideogram', icon: 'Ideogram', operations: ['generate', 'edit'], prefix: '/protocols/ideogram-v4/v1/', auth: 'Api-Key' },
] as const)('$id official wire contract', vendor => {
  it('documents supported operations, authentication, examples and the Lobe brand', () => {
    for (const kind of ['client', 'provider'] as const) {
      const entry = fixture[`${kind}/${vendor.id}`]
      const doc = readDocumentation(entry.manifest.documentation)!
      expect(doc.operations.map(op => op.id)).toEqual(vendor.operations)
      for (const model of doc.models) for (const source of doc.examples) {
        const example = bindExample(source, model, defaultControls(model))
        expect(example.request.headers[vendor.auth]).toContain(kind === 'client' ? 'YOUR_MEDIA2API_KEY' : 'YOUR_')
        if (kind === 'client') expect(example.request.endpoint).toContain(vendor.prefix)
        expect(example.request.body.kind).toBe((vendor.id === 'ideogram-v4-images' || vendor.id === 'stability-images') ? 'multipart' : 'json')
        for (const language of exampleLanguages) {
          const code = buildExample(language.value, example.request, example.response_images)
          expect(code).toContain(example.request.endpoint)
          expect(code).not.toContain('{{')
        }
      }
      const parsed = readPluginPage({ data: [entry], scope: 'operator_process', snapshot_id: 'test' }).data[0]
      const markup = renderToStaticMarkup(createElement(PluginIcon, { entry: parsed }))
      expect(markup).toContain(`data-provider="${vendor.brand}"`)
      expect(markup).toContain(`data-lobe-icon="${vendor.icon}"`)
      if (vendor.icon.endsWith('.Color')) expect(markup).toContain('is-brand')
      else expect(markup).not.toContain('is-brand')
    }
  })
})

describe.each(ids)('%s complete vendor documentation', id => {
  const entry = fixture[`provider/${id}`]
  it('provides platform examples with the public model and the same Lobe icon', () => {
    const clientEntry = fixture[`client/${id}`]
    const doc = readDocumentation(clientEntry.manifest.documentation)!
    for (const model of doc.models) {
      for (const source of doc.examples) {
        const example = bindExample(source, model, defaultControls(model))
        expect(example.request.endpoint).toContain(`/protocols/${id.replace('-images', '')}/v1/images/`)
        expect(example.request.headers.Authorization).toBe('Bearer YOUR_MEDIA2API_KEY')
        if (example.request.body.kind !== 'json') throw new Error('Expected JSON')
        expect(example.request.body.payload.model).toBe('your-public-image-model')
        for (const language of exampleLanguages) {
          const code = buildExample(language.value, example.request, example.response_images)
          expect(code).toContain('your-public-image-model')
          expect(code).toContain(example.request.endpoint)
        }
      }
    }
    const parsed = readPluginPage({ data: [clientEntry], scope: 'operator_process', snapshot_id: 'test' }).data[0]
    const markup = renderToStaticMarkup(createElement(PluginIcon, { entry: parsed }))
    expect(markup).toContain(`data-provider="${id.replace('-images', '')}"`)
    expect(markup).toContain('data-lobe-icon=')
  })
  it('renders every scenario for every reference model in all eight languages', () => {
    const doc = readDocumentation(entry.manifest.documentation)!
    expect(doc).toBeDefined()
    expect(doc.operations.map(op => op.id)).toEqual(['generate', 'edit'])
    expect(doc.operations.every(op => op.fields.length >= 10 && op.links?.length)).toBe(true)
    expect(doc.examples.map(example => example.id)).toEqual(['generate', 'edit', 'multi'])
    for (const model of doc.models) {
      for (const source of doc.examples) {
        const bound = bindExample(source, model, defaultControls(model))
        expect(bound.request.headers.Authorization).toMatch(/^Bearer YOUR_/)
        if (bound.request.body.kind !== 'json') throw new Error('Expected JSON')
        const payload = bound.request.body.payload
        expect(payload.model).toBe(model.id)
        expect(payload).not.toHaveProperty('seed')
        expect(payload).not.toHaveProperty('stream')
        if (id === 'seedream-images') {
          expect(payload).not.toHaveProperty('sequential_image_generation')
          expect(payload).not.toHaveProperty('sequential_image_generation_options')
          expect(payload).not.toHaveProperty('n')
          expect(payload).not.toHaveProperty('output_format')
        }
        if (id === 'grok-images' && source.id === 'edit') expect(payload).not.toHaveProperty('aspect_ratio')
        for (const language of exampleLanguages) {
          const code = buildExample(language.value, bound.request, bound.response_images)
          expect(code).toContain(model.id)
          expect(code).toContain(bound.request.endpoint)
          expect(code).not.toContain('{{')
        }
      }
    }
  })

  it('displays the shipped Lobe brand icon for the exact provider registration', () => {
    const parsed = readPluginPage({ data: [entry], scope: 'operator_process', snapshot_id: 'test' }).data[0]
    const markup = renderToStaticMarkup(createElement(PluginIcon, { entry: parsed }))
    expect(markup).toContain(`data-provider="${id.replace('-images', '')}"`)
    expect(markup).toContain('<svg')
    expect(markup).toContain(`data-lobe-icon="${id === 'qwen-images' ? 'Qwen.Color' : id === 'seedream-images' ? 'Doubao.Color' : 'Grok'}"`)
    if (id === 'grok-images') expect(markup).not.toContain('is-brand')
    else expect(markup).toContain('is-brand')
    expect(markup).not.toContain('lucide-puzzle')
    const extension = structuredClone(parsed)
    extension.manifest.protocol_family!.id = 'someone/image-plugin'
    expect(renderToStaticMarkup(createElement(PluginIcon, { entry: extension }))).not.toContain('data-provider=')
  })
})
