import { spawnSync } from 'node:child_process'
import { existsSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import ts from 'typescript'
import { describe, expect, it } from 'vitest'
import { renderNodeExample, renderPHPExample } from '../src/features/plugins/example-node-php'
import type { ExampleRequest } from '../src/features/plugins/example-request'

const jsonRequest: ExampleRequest = {
  endpoint: 'https://example.invalid/v1beta/models/image:generateContent',
  headers: { 'Content-Type': 'application/json', 'x-goog-api-key': 'YOUR_KEY' },
  body: {
    kind: 'json',
    payload: {
      contents: [{ role: 'user', parts: [{ text: '参考图片的颜色，保持主体。' }, { inlineData: { mimeType: 'image/png', data: '' } }, { inlineData: { mimeType: 'image/webp', data: '' } }] }],
      generationConfig: { imageConfig: { aspectRatio: '3:2', imageSize: '2K' }, responseModalities: ['TEXT', 'IMAGE'] },
    },
    inlineImages: [
      { file: 'reference.png', path: ['contents', 0, 'parts', 1, 'inlineData', 'data'] },
      { file: 'second.webp', path: ['contents', 0, 'parts', 2, 'inlineData', 'data'] },
    ],
  },
}
const multipartRequest: ExampleRequest = {
  endpoint: 'https://example.invalid/v1/images/edits',
  headers: { Authorization: 'Bearer YOUR_KEY', 'Content-Type': 'application/json' },
  body: {
    kind: 'multipart', fields: { model: 'image-pro', prompt: '换背景', n: 1, quality: 'high' },
    files: [
      { field: 'image[]', file: 'reference.png', mimeType: 'image/png' },
      { field: 'image[]', file: 'second.webp', mimeType: 'image/webp' },
      { field: 'mask', file: 'mask.png', mimeType: 'image/png' },
    ],
  },
}
const images = { 'reference.png': Buffer.from([0, 1, 255, 42]), 'second.webp': Buffer.from([2, 3, 254]), 'mask.png': Buffer.from([1, 0, 1, 0]) }

function execute(request: ExampleRequest, typescript: boolean, options: { status?: number; missingFile?: boolean; invalidJSON?: boolean; networkFailure?: boolean } = {}) {
  const directory = mkdtempSync(join(tmpdir(), 'plugin-node-example-'))
  try {
    for (const [name, bytes] of Object.entries(images)) if (!options.missingFile) writeFileSync(join(directory, name), bytes)
    let source = renderNodeExample(request, typescript)
    if (typescript) {
      const result = ts.transpileModule(source, { reportDiagnostics: true, compilerOptions: { target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.ESNext, strict: true } })
      expect(result.diagnostics).toEqual([])
      source = result.outputText
    }
    // Intercept every fetch. Generated programs cannot contact a paid upstream.
    const harness = `import { writeFile } from 'node:fs/promises';
globalThis.fetch = async (url, init) => {
  const body = typeof init.body === 'string' ? JSON.parse(init.body) : await Promise.all([...init.body.entries()].map(async ([field, value]) => [field, typeof value === 'string' ? value : { filename: value.name, mimeType: value.type, base64: Buffer.from(await value.arrayBuffer()).toString('base64') }]));
  await writeFile('captured.json', JSON.stringify({ url, method: init.method, headers: init.headers, hasAbortSignal: init.signal instanceof AbortSignal, body }));
  ${options.networkFailure ? "throw new Error('connection closed');" : `return new Response(${JSON.stringify(options.invalidJSON ? '<html>proxy error</html>' : '{"candidates":[],"ok":true}')}, { status: ${options.status ?? 200} });`}
};
`
    const result = spawnSync(process.execPath, ['--input-type=module', '-e', harness + source], { cwd: directory, encoding: 'utf8', timeout: 10_000 })
    return { ...result, captured: existsSync(join(directory, 'captured.json')) ? JSON.parse(readFileSync(join(directory, 'captured.json'), 'utf8')) : null }
  } finally {
    rmSync(directory, { recursive: true, force: true })
  }
}

describe.each([false, true])('Node renderer (TypeScript: %s)', typescript => {
  it('sends a plain generation request without filesystem dependencies', () => {
    const request: ExampleRequest = { endpoint: 'https://example.invalid/v1/images/generations', headers: { 'Content-Type': 'application/json', Authorization: 'Bearer YOUR_KEY' }, body: { kind: 'json', payload: { model: 'image-pro', prompt: '天空', n: 1, stream: false } } }
    const code = renderNodeExample(request, typescript)
    expect(code).not.toContain('readFile')
    const result = execute(request, typescript)
    expect(result.status, result.stderr).toBe(0)
    expect(result.captured.body).toEqual({ model: 'image-pro', prompt: '天空', n: 1, stream: false })
    expect(result.captured.headers).toEqual(request.headers)
  })

  it('sends the selected Gemini parameters and two real base64 inputs', () => {
    const result = execute(jsonRequest, typescript)
    expect(result.status, result.stderr).toBe(0)
    expect(result.captured).toMatchObject({ url: jsonRequest.endpoint, method: 'POST', headers: jsonRequest.headers, hasAbortSignal: true })
    expect(result.captured.body.contents[0].parts[1].inlineData).toEqual({ mimeType: 'image/png', data: images['reference.png'].toString('base64') })
    expect(result.captured.body.contents[0].parts[2].inlineData).toEqual({ mimeType: 'image/webp', data: images['second.webp'].toString('base64') })
    expect(result.captured.body.generationConfig.imageConfig).toEqual({ aspectRatio: '3:2', imageSize: '2K' })
    expect(JSON.parse(result.stdout)).toEqual({ candidates: [], ok: true })
  })

  it('retains duplicate multipart fields, ordered files, mask, MIME types and headers', () => {
    const result = execute(multipartRequest, typescript)
    expect(result.status, result.stderr).toBe(0)
    expect(result.captured.headers).toEqual({ Authorization: 'Bearer YOUR_KEY' })
    expect(result.captured.body).toEqual([
      ['model', 'image-pro'], ['prompt', '换背景'], ['n', '1'], ['quality', 'high'],
      ['image[]', { filename: 'reference.png', mimeType: 'image/png', base64: images['reference.png'].toString('base64') }],
      ['image[]', { filename: 'second.webp', mimeType: 'image/webp', base64: images['second.webp'].toString('base64') }],
      ['mask', { filename: 'mask.png', mimeType: 'image/png', base64: images['mask.png'].toString('base64') }],
    ])
  })

  it('reports unreadable inputs before issuing a request', () => {
    for (const request of [jsonRequest, multipartRequest]) {
      const result = execute(request, typescript, { missingFile: true })
      expect(result.status).toBe(1)
      expect(result.stderr).toContain('ENOENT')
      expect(result.captured).toBeNull()
    }
  })

  it('rejects unsuccessful HTTP responses, invalid JSON and failed connections', () => {
    const http = execute(jsonRequest, typescript, { status: 429 })
    expect(http.status).toBe(1)
    expect(http.stderr).toContain('HTTP 429:')
    expect(execute(jsonRequest, typescript, { invalidJSON: true }).status).toBe(1)
    const network = execute(jsonRequest, typescript, { networkFailure: true })
    expect(network.status).toBe(1)
    expect(network.stderr).toContain('connection closed')
  })
})

describe('PHP renderer', () => {
  it('preserves duplicate image[] fields with explicit multipart framing', () => {
    const code = renderPHPExample(multipartRequest)
    expect(code).toContain('name="image[]"; filename="reference.png"')
    expect(code).toContain('name="image[]"; filename="second.webp"')
    expect(code).toContain('name="mask"; filename="mask.png"')
    expect(code).toContain('Content-Type: image/webp')
    expect(code).toContain("$file2 = file_get_contents('second.webp')")
    expect(code).toContain('$body .= \'--\' . $boundary . "--\\r\\n";')
    expect(code).not.toContain('Content-Type: application/json')
    expect(code).toContain('CURLOPT_TIMEOUT => 300')
  })

  it('fills the precise JSON image paths and escapes quote/backslash content', () => {
    const code = renderPHPExample(jsonRequest)
    expect(code).toContain("$payload['contents'][0]['parts'][1]['inlineData']['data'] = base64_encode($image1)")
    expect(code).toContain("$payload['contents'][0]['parts'][2]['inlineData']['data'] = base64_encode($image2)")
    expect(code).toContain("'imageSize' => '2K'")
    const escaped = renderPHPExample({ endpoint: "https://example.invalid/a'b", headers: {}, body: { kind: 'json', payload: { prompt: "a'b\\c", disabled: false, empty: {} } } })
    expect(escaped).toContain("'prompt' => 'a\\'b\\\\c'")
    expect(escaped).toContain("'disabled' => false")
    expect(escaped).toContain("'empty' => (object) []")
  })
})

it('typechecks complete generated TypeScript programs with strict Node/fetch types', () => {
  const directory = mkdtempSync(join(tmpdir(), 'plugin-typescript-check-'))
  try {
    const plain: ExampleRequest = { endpoint: 'https://example.invalid/images', headers: { 'Content-Type': 'application/json' }, body: { kind: 'json', payload: { prompt: '天空', model: 'image-pro', n: 1 } } }
    const paths = [plain, jsonRequest, multipartRequest].map((request, index) => {
      const path = join(directory, `example-${index}.ts`)
      writeFileSync(path, renderNodeExample(request, true))
      return path
    })
    const program = ts.createProgram(paths, {
      noEmit: true, strict: true, skipLibCheck: true,
      target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.ESNext, moduleResolution: ts.ModuleResolutionKind.Bundler,
      types: ['node'], typeRoots: [resolve('node_modules/@types')],
    })
    const diagnostics = ts.getPreEmitDiagnostics(program)
    expect(diagnostics.map(item => ts.flattenDiagnosticMessageText(item.messageText, '\n'))).toEqual([])
  } finally {
    rmSync(directory, { recursive: true, force: true })
  }
})
