import { spawn, spawnSync } from 'node:child_process'
import { mkdtempSync, rmSync, writeFileSync } from 'node:fs'
import { createServer, type IncomingHttpHeaders } from 'node:http'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { afterAll, beforeAll, describe, expect, it } from 'vitest'
import { renderCSharpExample, renderGoExample, renderJavaExample } from '../src/features/plugins/example-compiled'
import type { ExampleRequest } from '../src/features/plugins/example-request'
import { exampleLanguages } from '../src/features/plugins/example-request'
import { buildExample } from '../src/features/plugins/example-languages'

const goAvailable = spawnSync('go', ['version'], { timeout: 10_000 }).status === 0
const renderers = [renderGoExample, renderJavaExample, renderCSharpExample]
const image1 = Buffer.from([137, 80, 78, 71, 13, 10, 0, 255])
const image2 = Buffer.from([0, 8, 13, 10, 250])
const mask = Buffer.from([1, 0, 2, 3])
const prompt = 'Draw `cards` and "labels".\n保持线条；__MEDIA2API_IMAGE_1_BASE64__'

function jsonRequest(endpoint: string, files = true): ExampleRequest {
  return {
    endpoint,
    headers: { 'x-goog-api-key': 'EXAMPLE_ONLY', 'Content-Type': 'application/json' },
    body: {
      kind: 'json',
      payload: {
        contents: [{ role: 'user', parts: [
          { text: prompt },
          ...(files ? [{ inlineData: { mimeType: 'image/png', data: '' } }, { inlineData: { mimeType: 'image/png', data: '' } }] : []),
        ] }],
        generationConfig: { responseModalities: ['TEXT', 'IMAGE'], imageConfig: { aspectRatio: '16:9', imageSize: '2K' } },
      },
      inlineImages: files ? [
        { file: 'reference-1.png', path: ['contents', 0, 'parts', 1, 'inlineData', 'data'] },
        { file: 'reference-2.png', path: ['contents', 0, 'parts', 2, 'inlineData', 'data'] },
      ] : [],
    },
  }
}

function multipartRequest(endpoint: string): ExampleRequest {
  return {
    endpoint,
    headers: { Authorization: 'Bearer EXAMPLE_ONLY', 'Content-Type': 'multipart/form-data' },
    body: {
      kind: 'multipart', fields: { model: 'image-pro', prompt, n: 2 },
      files: [
        { field: 'image[]', file: 'reference-1.png', mimeType: 'image/png' },
        { field: 'image[]', file: 'reference-2.png', mimeType: 'image/png' },
        { field: 'mask', file: 'mask.png', mimeType: 'image/png' },
      ],
    },
  }
}

describe('compiled language renderers', () => {
  it('renders bodyless lifecycle methods in every supported language', () => {
    for (const method of ['GET', 'POST'] as const) {
      const request: ExampleRequest = { method, endpoint: 'https://media.example/v1/images/jobs/JOB_ID', headers: { Authorization: 'Bearer EXAMPLE_ONLY' }, body: { kind: 'none' } }
      for (const { value } of exampleLanguages) {
        const code = buildExample(value, request)
        expect(code).toContain(request.endpoint)
        expect(code.toUpperCase()).toContain(method)
        expect(code).toContain('EXAMPLE_ONLY')
        expect(code).not.toMatch(/application\/json|multipart\/form-data|reference-1\.png/)
      }
    }
  })

  it('keeps the shared request immutable, including inline image paths', () => {
    const request = jsonRequest('http://127.0.0.1:1/unused')
    const original = structuredClone(request)
    for (const render of renderers) render(request)
    expect(request).toEqual(original)
  })

  it('generates complete standard-library programs with success and error response handling', () => {
    const request = jsonRequest('http://127.0.0.1:1/unused')
    expect(renderGoExample(request)).toContain('func main()')
    expect(renderJavaExample(request)).toContain('public static void main(String[] args) throws Exception')
    expect(renderJavaExample(request)).toContain('import java.io.IOException;')
    expect(renderCSharpExample(request)).toContain('using System.Net.Http;')
    for (const render of renderers) {
      const code = render(request)
      expect(code).toContain('300')
      expect(code).toContain('EXAMPLE_ONLY')
      expect(code).toContain('HTTP ')
      expect(code).not.toMatch(/import requests|curl --|python3|gemini-request\.json/)
    }
  })

  it('preserves repeated multipart image fields and a distinct mask in every language', () => {
    for (const render of renderers) {
      const code = render(multipartRequest('http://127.0.0.1:1/unused'))
      expect(code.match(/"image\[\]"/g)).toHaveLength(2)
      expect(code).toContain('"mask"')
      expect(code).toContain('reference-1.png')
      expect(code).toContain('reference-2.png')
      expect(code).toContain('image/png')
      expect(code).not.toContain('"Content-Type", "multipart/form-data"')
    }
  })
})

describe.skipIf(!goAvailable)('generated Go requests against a local HTTP stub', () => {
  const requests: { method: string; path: string; headers: IncomingHttpHeaders; body: Buffer }[] = []
  let endpoint: string
  const server = createServer(async (req, res) => {
    const chunks: Buffer[] = []
    for await (const chunk of req) chunks.push(Buffer.from(chunk))
    requests.push({ method: req.method!, path: req.url!, headers: req.headers, body: Buffer.concat(chunks) })
    res.writeHead(req.url === '/failure' ? 422 : 200, { 'Content-Type': 'application/json' })
    res.end(req.url === '/failure' ? '{"error":"invalid image"}' : '{"ok":true}')
  })

  beforeAll(async () => {
    await new Promise<void>(resolve => server.listen(0, '127.0.0.1', resolve))
    const address = server.address()
    if (!address || typeof address === 'string') throw new Error('Local stub did not listen')
    endpoint = `http://127.0.0.1:${address.port}`
  })

  afterAll(async () => {
    await new Promise<void>(resolve => server.close(() => resolve()))
  })

  async function execute(request: ExampleRequest, includeFiles = true) {
    const directory = mkdtempSync(join(tmpdir(), 'media2api-go-example-'))
    try {
      writeFileSync(join(directory, 'main.go'), renderGoExample(request))
      if (includeFiles) {
        writeFileSync(join(directory, 'reference-1.png'), image1)
        writeFileSync(join(directory, 'reference-2.png'), image2)
        writeFileSync(join(directory, 'mask.png'), mask)
      }
      return await new Promise<{ status: number | null; stdout: string; stderr: string }>((resolve, reject) => {
        const child = spawn('go', ['run', 'main.go'], { cwd: directory, windowsHide: true })
        let stdout = ''
        let stderr = ''
        child.stdout.on('data', chunk => { stdout += chunk.toString() })
        child.stderr.on('data', chunk => { stderr += chunk.toString() })
        child.on('error', reject)
        child.on('close', status => resolve({ status, stdout, stderr }))
      })
    } finally {
      rmSync(directory, { recursive: true, force: true })
    }
  }

  it('compiles generation JSON and preserves Unicode, escapes, headers, and numeric fields', async () => {
    const request = jsonRequest(`${endpoint}/generate`, false)
    const result = await execute(request)
    expect(result.stderr).toBe('')
    expect(result.status).toBe(0)
    expect(JSON.parse(result.stdout)).toEqual({ ok: true })
    const captured = requests.at(-1)!
    expect(captured.headers['content-type']).toBe('application/json')
    expect(captured.headers['x-goog-api-key']).toBe('EXAMPLE_ONLY')
    expect(captured.headers['idempotency-key']).toBeUndefined()
    expect(JSON.parse(captured.body.toString())).toEqual(request.body.kind === 'json' ? request.body.payload : null)
  }, 60_000)

  it.each(['GET', 'POST'] as const)('compiles bodyless %s lifecycle requests without a JSON envelope', async method => {
    const path = method === 'GET' ? '/v1/images/jobs/job-test' : '/v1/images/jobs/job-test/cancel'
    const result = await execute({ method, endpoint: endpoint + path, headers: { Authorization: 'Bearer EXAMPLE_ONLY' }, body: { kind: 'none' } }, false)
    expect(result.stderr).toBe('')
    expect(result.status).toBe(0)
    expect(JSON.parse(result.stdout)).toEqual({ ok: true })
    const captured = requests.at(-1)!
    expect(captured.method).toBe(method)
    expect(captured.path).toBe(path)
    expect(captured.headers.authorization).toBe('Bearer EXAMPLE_ONLY')
    expect(captured.headers['content-type']).toBeUndefined()
    expect(captured.body.length).toBe(0)
  }, 60_000)

  it('loads both images as Base64 without replacing a matching token in the prompt', async () => {
    const result = await execute(jsonRequest(`${endpoint}/edit`))
    expect(result.stderr).toBe('')
    expect(result.status).toBe(0)
    const payload = JSON.parse(requests.at(-1)!.body.toString())
    expect(payload.contents[0].parts[0].text).toBe(prompt)
    expect(payload.contents[0].parts[1].inlineData.data).toBe(image1.toString('base64'))
    expect(payload.contents[0].parts[2].inlineData.data).toBe(image2.toString('base64'))
  }, 60_000)

  it('sends correctly delimited multipart fields, repeated files, and mask bytes', async () => {
    const result = await execute(multipartRequest(`${endpoint}/multipart`))
    expect(result.stderr).toBe('')
    expect(result.status).toBe(0)
    const captured = requests.at(-1)!
    expect(captured.headers.authorization).toBe('Bearer EXAMPLE_ONLY')
    const parsed = await new Request(`${endpoint}/multipart`, {
      method: 'POST', headers: { 'Content-Type': captured.headers['content-type']! }, body: new Uint8Array(captured.body),
    }).formData()
    // Multipart fields normalize newlines to CRLF when parsed by Fetch.
    expect(String(parsed.get('prompt')).replaceAll('\r\n', '\n')).toBe(prompt)
    expect(parsed.get('n')).toBe('2')
    const images = parsed.getAll('image[]') as File[]
    expect(images).toHaveLength(2)
    expect(images.map(image => image.type)).toEqual(['image/png', 'image/png'])
    expect(Buffer.from(await images[0].arrayBuffer())).toEqual(image1)
    expect(Buffer.from(await images[1].arrayBuffer())).toEqual(image2)
    expect(Buffer.from(await (parsed.get('mask') as File).arrayBuffer())).toEqual(mask)
  }, 60_000)

  it('reports non-success HTTP responses including the upstream error body', async () => {
    const result = await execute(jsonRequest(`${endpoint}/failure`, false))
    expect(result.status).not.toBe(0)
    expect(result.stdout).toBe('')
    expect(result.stderr).toContain('HTTP 422: {"error":"invalid image"}')
  }, 60_000)

  it('fails before contacting HTTP when an image file is missing', async () => {
    const count = requests.length
    const result = await execute(jsonRequest(`${endpoint}/missing`), false)
    expect(result.status).not.toBe(0)
    expect(result.stderr).toContain('reference-1.png')
    expect(requests).toHaveLength(count)
  }, 60_000)
})
