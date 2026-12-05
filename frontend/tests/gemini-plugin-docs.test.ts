import { spawnSync } from 'node:child_process'
import { existsSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { describe, expect, it } from 'vitest'
import fixture from './fixtures/plugin-documentation.json'
import { bindExample, examplesForModel, readDocumentation, substitute } from '../src/shared/domain/plugin-documentation'
import { buildExample } from '../src/features/plugins/example-languages'
import type { DocModel } from '../src/shared/domain/plugin-documentation-types'

type Direction = 'provider' | 'client'
type Scenario = 'generate' | 'edit' | 'multi'
const directions: Direction[] = ['provider', 'client']
const scenarios: Scenario[] = ['generate', 'edit', 'multi']
const documents = {
  provider: readDocumentation(fixture['provider/gemini-images'].manifest.documentation)!,
  client: readDocumentation(fixture['client/gemini-images'].manifest.documentation)!,
}
const control = (model: DocModel, id: string) => model.controls.find(control => control.id === id)!
function example(direction: Direction, scenario: Scenario, model = 'gemini-3.1-flash-image', ratio = '16:9', size = '2K') {
  const doc = documents[direction]
  const selected = doc.models.find(item => item.id === model)
  if (!selected) throw new Error(`Model not documented: ${model}`)
  return bindExample(doc.examples.find(item => item.id === scenario)!, selected, { ratio, size })
}
function code(direction: Direction, scenario: Scenario, language: 'curl' | 'python') {
  const bound = example(direction, scenario)
  return buildExample(language, bound.request, bound.response_images)
}
function inputFiles(scenario: Scenario) { return scenario === 'generate' ? [] : scenario === 'edit' ? ['reference.png'] : ['reference-1.png', 'reference-2.png'] }

describe('Gemini model rules from the plugin catalog', () => {
  it('preserves five official models and their distinct resolution choices', () => {
    expect(documents.provider.models.map(model => ({ id: model.id, sizes: control(model, 'size').options.map(option => option.value) }))).toEqual([
      { id: 'gemini-3.1-flash-image', sizes: ['default', '512', '1K', '2K', '4K'] },
      { id: 'gemini-nano-banana-2.1', sizes: ['default', '1K', '2K', '4K'] },
      { id: 'gemini-3-pro-image', sizes: ['default', '1K', '2K', '4K'] },
      { id: 'gemini-3.1-flash-lite-image', sizes: ['default', '1K'] },
      { id: 'gemini-2.5-flash-image', sizes: ['default'] },
    ])
    expect(control(documents.provider.models[0], 'ratio').default).toBe('default')
    expect(control(documents.provider.models[0], 'size').default).toBe('default')
    expect(control(documents.provider.models[0], 'ratio').options.map(option => option.value)).toEqual(expect.arrayContaining(['1:4', '4:1', '1:8', '8:1']))
    expect(control(documents.provider.models[1], 'ratio').options.map(option => option.value)).toEqual(expect.arrayContaining(['1:4', '4:1', '1:8', '8:1']))
    expect(control(documents.provider.models[4], 'size').disabled).toBe(true)
  })

  it('filters multimodal PDF/video and multi-reference examples strictly by official model support', () => {
    expect(documents.provider.guide_markdown).toContain('gemini-nano-banana-2.1')
    const byID = (id: string) => documents.provider.models.find(item => item.id === id)!
    expect(examplesForModel(documents.provider, byID('gemini-3.1-flash-image')).map(e => e.id)).toEqual(['generate', 'edit', 'multi', 'pdf', 'video', 'video-uri'])
    expect(examplesForModel(documents.provider, byID('gemini-nano-banana-2.1')).map(e => e.id)).toEqual(['generate', 'edit', 'multi', 'pdf', 'video', 'video-uri'])
    expect(examplesForModel(documents.provider, byID('gemini-3-pro-image')).map(e => e.id)).toEqual(['generate', 'edit', 'multi'])
    expect(examplesForModel(documents.provider, byID('gemini-2.5-flash-image')).map(e => e.id)).toEqual(['generate', 'edit', 'multi'])
    expect(examplesForModel(documents.provider, byID('gemini-3.1-flash-lite-image')).map(e => e.id)).toEqual(['generate', 'edit', 'pdf', 'video', 'video-uri'])
    const inlineField = documents.provider.operations.find(op => op.id === 'edit')!.fields.find(f => f.name === 'inlineData / fileData')!
    expect(substitute(inlineField.value, byID('gemini-3-pro-image'))).toContain('不支持 PDF 与视频输入')
    expect(substitute(inlineField.value, byID('gemini-3.1-flash-image'))).toContain('application/pdf')
  })

  it.each([
    ['gemini-3.1-flash-image', '1:1', '512', '512 × 512'],
    ['gemini-3.1-flash-image', '16:9', '2K', '2752 × 1536'],
    ['gemini-3.1-flash-image', '1:8', '4K', '1536 × 12288'],
    ['gemini-3-pro-image', '9:16', '4K', '3072 × 5504'],
    ['gemini-3.1-flash-lite-image', '4:3', '1K', '1200 × 896'],
  ])('preserves documented pixel labels for %s / %s / %s', (id, ratio, size, pixels) => {
    const selected = documents.provider.models.find(model => model.id === id)!
    expect(control(selected, 'size').depends_on).toBe('ratio')
    expect(control(selected, 'size').option_labels![ratio][size]).toContain(pixels)
  })

  it('labels omitted Gemini geometry as an upstream default', () => {
    for (const model of documents.provider.models) {
      expect(control(model, 'ratio').options.find(option => option.value === 'default')?.label).toBe('使用上游默认')
      expect(control(model, 'size').options.find(option => option.value === 'default')?.label).toBe('使用上游默认')
    }
  })

  it('does not display the mismatched pixel value for 21:9 / 512', () => {
    expect(control(documents.provider.models[0], 'size').option_labels!['21:9']['512']).toBe('0.5K')
  })

  it.each([
    ['gemini-3.1-flash-image', '7:5', '1K'], ['gemini-3.1-flash-image', '1:1', '8K'],
    ['gemini-3-pro-image', '1:8', '1K'], ['gemini-3-pro-image', '1:1', '512'],
    ['gemini-3.1-flash-lite-image', '1:1', '2K'], ['gemini-2.5-flash-image', '1:1', '1K'],
  ])('rejects unsupported controls for %s / %s / %s', (model, ratio, size) => {
    expect(() => example('provider', 'generate', model, ratio, size)).toThrow()
  })

  it('omits imageSize for the fixed legacy model without altering its selected ratio', () => {
    for (const direction of directions) {
      const bound = example(direction, 'generate', 'gemini-2.5-flash-image', '3:4', 'default')
      expect(bound.request.body).toHaveProperty('payload.generationConfig.imageConfig', { aspectRatio: '3:4' })
      expect(buildExample('curl', bound.request)).not.toContain('imageSize')
    }
  })

  it('omits empty Gemini imageConfig when both geometry controls use upstream defaults', () => {
    const bound = example('provider', 'generate', 'gemini-3.1-flash-image', 'default', 'default')
    expect(bound.request.body).not.toHaveProperty('payload.generationConfig.imageConfig')
  })
})

describe('Gemini recipes rendered by the shared example generator', () => {
  it.each(directions)('preserves endpoint, credentials and image input paths for %s', direction => {
    for (const scenario of scenarios) {
      const bound = example(direction, scenario)
      expect(bound.request.endpoint).toBe(direction === 'provider' ? 'https://generativelanguage.googleapis.com/v1beta/models/gemini-3.1-flash-image:generateContent' : 'https://your-media2api.example.com/v1beta/models/image-pro:generateContent')
      expect(bound.request.headers['x-goog-api-key']).toBe(direction === 'provider' ? 'YOUR_GEMINI_API_KEY' : 'YOUR_CLIENT_KEY')
      expect(bound.request.headers).not.toHaveProperty('Idempotency-Key')
      if (bound.request.body.kind !== 'json') throw new Error('Gemini requires JSON')
      expect(bound.request.body.payload.generationConfig).toEqual({ responseModalities: ['TEXT', 'IMAGE'], imageConfig: { aspectRatio: '16:9', imageSize: '2K' } })
      expect(bound.request.body.inlineImages ?? []).toEqual(inputFiles(scenario).map((file, index) => ({ file, path: ['contents', 0, 'parts', index + 1, 'inlineData', 'data'] })))
      for (const language of ['curl', 'python'] as const) {
        const rendered = buildExample(language, bound.request, bound.response_images)
        expect(rendered).toContain(bound.request.endpoint)
        for (const filename of inputFiles(scenario)) expect(rendered).toContain(filename)
        if (scenario === 'generate') expect(rendered).not.toContain('reference.png')
      }
    }
  })

  it('uses declarative response selectors to decode output images and skip thoughts', () => {
    const bound = example('provider', 'generate')
    expect(bound.response).toHaveProperty('candidates.0.content.parts.0.text')
    expect(bound.response_images).toEqual({ path: ['candidates', '*', 'content', 'parts', '*'], data_field: 'inlineData.data', mime_field: 'inlineData.mimeType', skip_field: 'thought' })
    const python = buildExample('python', bound.request, bound.response_images)
    expect(python).toContain('response.raise_for_status()')
    expect(python).toContain('for image in walk(body, ["candidates","*","content","parts","*"]):')
    expect(python).toContain('if lookup(image, ["thought"]):')
    expect(python).toContain('data = lookup(image, ["inlineData","data"])')
    expect(python).toContain('lookup(image, ["inlineData","mimeType"])')
    expect(python).toContain('base64.b64decode(data, validate=True)')
    expect(python).toContain('No image returned')
  })

  it.each(directions)('renders PDF and video multimodal recipes across languages for %s', direction => {
    const doc = documents[direction]
    const selected = doc.models[0]
    const pdfBound = bindExample(doc.examples.find(item => item.id === 'pdf')!, selected, { ratio: '16:9', size: '2K' })
    const videoBound = bindExample(doc.examples.find(item => item.id === 'video')!, selected, { ratio: '16:9', size: '2K' })
    const uriBound = bindExample(doc.examples.find(item => item.id === 'video-uri')!, selected, { ratio: '16:9', size: '2K' })
    for (const language of ['curl', 'python', 'go', 'typescript', 'php'] as const) {
      const pdfCode = buildExample(language, pdfBound.request, pdfBound.response_images)
      expect(pdfCode).toContain('document.pdf')
      expect(pdfCode).toContain('application/pdf')
      const videoCode = buildExample(language, videoBound.request, videoBound.response_images)
      expect(videoCode).toContain('clip.mp4')
      expect(videoCode).toContain('video/mp4')
      const uriCode = buildExample(language, uriBound.request, uriBound.response_images)
      expect(uriCode).toContain('fileData')
      expect(uriCode).toContain('SAMPLE_VIDEO_FILE')
    }
  })
})

// Git Bash covers Windows development; Unix CI uses its installed Bash.
const bashCandidates = process.platform === 'win32' ? [join(process.env.ProgramFiles || 'C:/Program Files', 'Git/bin/bash.exe'), 'bash'] : ['bash']
const bash = bashCandidates.find(command => spawnSync(command, ['--noprofile', '--norc', '-c', 'command -v base64 tr cat >/dev/null'], { timeout: 10_000 }).status === 0)
type Payload = { contents: { role: string; parts: ({ text: string } | { inlineData: { mimeType: string; data: string } })[] }[]; generationConfig: { imageConfig: { aspectRatio: string; imageSize: string }; responseModalities: string[] } }
function runCurl(rendered: string, images: Record<string, Buffer>, encoder: 'native' | 'wrapped' | 'failure' = 'native') {
  const directory = mkdtempSync(join(tmpdir(), 'gemini-doc-curl-'))
  try {
    for (const [name, bytes] of Object.entries(images)) writeFileSync(join(directory, name), bytes)
    const curlStub = `curl() {
  printf '%s\\0' "$@" > curl-args.bin
  while [ "$#" -gt 0 ]; do
    case "$1" in
      --data-binary) [ "$2" = '@-' ] || return 90; cat > captured-body.json; shift 2 ;;
      *) shift ;;
    esac
  done
}`
    const encoderStub = encoder === 'native' ? '' : encoder === 'failure' ? 'base64() { printf "encoder failed\\n" >&2; return 7; }' : `base64() {
  [ "$#" -eq 0 ] || return 91
  command base64 | while IFS= read -r line || [ -n "$line" ]; do printf '%s\\r\\n' "$line"; done
}`
    const result = spawnSync(bash!, ['--noprofile', '--norc', '-c', `${curlStub}\n${encoderStub}\n${rendered}`], { cwd: directory, encoding: 'utf8', timeout: 10_000 })
    return {
      status: result.status, error: result.error, stderr: result.stderr,
      args: existsSync(join(directory, 'curl-args.bin')) ? readFileSync(join(directory, 'curl-args.bin'), 'utf8').split('\0').slice(0, -1) : null,
      payload: existsSync(join(directory, 'captured-body.json')) ? JSON.parse(readFileSync(join(directory, 'captured-body.json'), 'utf8')) as Payload : null,
    }
  } finally { rmSync(directory, { recursive: true, force: true }) }
}

describe.skipIf(!bash)('Gemini generic cURL programs with a local curl stub', () => {
  it.each(directions)('submits large binary inputs through stdin for %s', direction => {
    const first = Buffer.alloc(192 * 1024)
    for (let index = 0; index < first.length; index++) first[index] = index % 256
    for (const scenario of scenarios) {
      const files = inputFiles(scenario)
      const images = Object.fromEntries(files.map((file, index) => [file, index ? Buffer.from(first).reverse() : first]))
      const result = runCurl(code(direction, scenario, 'curl'), images)
      expect(result.error).toBeUndefined()
      expect(result.status, result.stderr).toBe(0)
      expect(result.args).toContain(example(direction, scenario).request.endpoint)
      expect(result.args).toContain('Content-Type: application/json')
      expect(result.args!.some(argument => argument.toLowerCase().startsWith('idempotency-key:'))).toBe(false)
      expect(result.payload!.generationConfig).toEqual({ responseModalities: ['TEXT', 'IMAGE'], imageConfig: { aspectRatio: '16:9', imageSize: '2K' } })
      expect(result.payload!.contents[0].parts[0]).toHaveProperty('text', expect.any(String))
      expect(result.payload!.contents[0].parts.slice(1)).toEqual(files.map(file => ({ inlineData: { mimeType: 'image/png', data: images[file].toString('base64') } })))
      expect(Math.max(...result.args!.map(argument => argument.length))).toBeLessThan(4096)
    }
  })

  it('normalizes wrapped Base64 with the portable stdin interface', () => {
    const images = { 'reference-1.png': Buffer.alloc(1000, 0xff), 'reference-2.png': Buffer.from([0, 13, 10, 254, 255, 128]) }
    const result = runCurl(code('provider', 'multi', 'curl'), images, 'wrapped')
    expect(result.status, result.stderr).toBe(0)
    expect(result.payload!.contents[0].parts.slice(1)).toEqual(Object.values(images).map(bytes => ({ inlineData: { mimeType: 'image/png', data: bytes.toString('base64') } })))
  })

  it.each(['edit', 'multi'] as const)('stops before curl when %s files are missing', scenario => {
    const images: Record<string, Buffer> = scenario === 'multi' ? { 'reference-1.png': Buffer.from('first') } : {}
    const result = runCurl(code('provider', scenario, 'curl'), images)
    expect(result.status).not.toBe(0)
    expect(result.args).toBeNull()
    expect(result.payload).toBeNull()
  })

  it('stops before curl if Base64 encoding fails', () => {
    const result = runCurl(code('provider', 'edit', 'curl'), { 'reference.png': Buffer.from('image') }, 'failure')
    expect(result.status).not.toBe(0)
    expect(result.stderr).toContain('encoder failed')
    expect(result.args).toBeNull()
  })
})
