import { spawn, spawnSync } from 'node:child_process'
import { existsSync, mkdtempSync, readFileSync, readdirSync, rmSync, writeFileSync } from 'node:fs'
import { createServer } from 'node:http'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { describe, expect, it } from 'vitest'
import { renderCurlExample, renderPythonExample, type ResponseImages } from '../src/features/plugins/example-shell-python'
import { buildExample } from '../src/features/plugins/example-languages'
import type { ExampleRequest } from '../src/features/plugins/example-request'

const bashCandidates = process.platform === 'win32'
  ? [join(process.env.ProgramFiles || 'C:/Program Files', 'Git/bin/bash.exe'), 'bash'] : ['bash']
const bash = bashCandidates.find(command => spawnSync(command, ['--noprofile', '--norc', '-c', 'command -v base64 tr cat >/dev/null'], { timeout: 10_000 }).status === 0)
const python = ['python', 'python3'].find(command => spawnSync(command, ['--version'], { timeout: 10_000 }).status === 0)
const firstFile = "reference's $.png"
const bytes = { [firstFile]: Buffer.from([0, 255, 13, 10, 42]), 'second.webp': Buffer.from([3, 8, 200]), 'mask.png': Buffer.from([1, 0, 1]) }
const prompt = 'A "cup", \'quote\', C:\\temp, $HOME, $(printf expanded), `printf expanded` and 雪。'
const request: ExampleRequest = {
  endpoint: "https://example.invalid/models/test:generate?literal='$HOME",
  headers: { 'x-api-key': 'YOUR_KEY', 'x-literal': "'$HOME`printf expanded`" },
  body: {
    kind: 'json',
    payload: { prompt, enabled: true, disabled: false, empty: null, nested: [{ inlineData: { mimeType: 'image/png', data: '' } }, { inlineData: { mimeType: 'image/webp', data: '' } }] },
    inlineImages: [{ file: firstFile, path: ['nested', 0, 'inlineData', 'data'] }, { file: 'second.webp', path: ['nested', 1, 'inlineData', 'data'] }],
  },
}
const multipart: ExampleRequest = {
  endpoint: 'https://example.invalid/images/edits',
  headers: { Authorization: 'Bearer YOUR_KEY', 'Content-Type': 'application/json' },
  body: {
    kind: 'multipart', fields: { model: 'image-pro', prompt, n: 1, literal: '@this-is-not-a-file' },
    files: [
      { field: 'image[]', file: firstFile, mimeType: 'image/png' },
      { field: 'image[]', file: 'second.webp', mimeType: 'image/webp' },
      { field: 'mask', file: 'mask.png', mimeType: 'image/png' },
    ],
  },
}
const responseImages: ResponseImages = {
  path: ['candidates', '*', 'content', 'parts', '*'], data_field: 'inlineData.data', mime_field: 'inlineData.mimeType', skip_field: 'thought',
}
const responseBody = { candidates: [{ content: { parts: [
  { text: 'Generated images' },
  { thought: true, inlineData: { data: Buffer.from('private thought').toString('base64'), mimeType: 'image/png' } },
  { inlineData: { data: bytes[firstFile].toString('base64'), mimeType: 'image/png' } },
  { inlineData: { data: bytes['second.webp'].toString('base64'), mimeType: 'image/webp' } },
] } }] }

function runCurl(input: ExampleRequest, options: { missing?: boolean; encoderFailure?: boolean; large?: boolean } = {}) {
  const directory = mkdtempSync(join(tmpdir(), 'plugin-generic-curl-'))
  try {
    if (!options.missing) for (const [name, data] of Object.entries(bytes)) writeFileSync(join(directory, name), options.large ? Buffer.alloc(192 * 1024, 255) : data)
    const stub = `curl() {
  printf '%s\\0' "$@" > args.bin
  while [ "$#" -gt 0 ]; do
    if [ "$1" = '--data-binary' ]; then cat > body.json; break; fi
    shift
  done
}
${options.encoderFailure ? 'base64() { printf "encoder failed\\n" >&2; return 7; }' : ''}
`
    writeFileSync(join(directory, 'example.sh'), stub + renderCurlExample(input))
    const result = spawnSync(bash!, ['--noprofile', '--norc', 'example.sh'], { cwd: directory, encoding: 'utf8', timeout: 10_000 })
    return {
      ...result,
      args: existsSync(join(directory, 'args.bin')) ? readFileSync(join(directory, 'args.bin'), 'utf8').split('\0').slice(0, -1) : null,
      body: existsSync(join(directory, 'body.json')) ? JSON.parse(readFileSync(join(directory, 'body.json'), 'utf8')) : null,
    }
  } finally {
    rmSync(directory, { recursive: true, force: true })
  }
}

function runPython(input: ExampleRequest, images?: ResponseImages, options: { missing?: boolean; response?: unknown; status?: number } = {}) {
  const directory = mkdtempSync(join(tmpdir(), 'plugin-generic-python-'))
  try {
    if (!options.missing) for (const [name, data] of Object.entries(bytes)) writeFileSync(join(directory, name), data)
    writeFileSync(join(directory, 'fixture.json'), JSON.stringify(options.response ?? responseBody))
    // Importing this local module prevents any HTTP requests, including mistakes
    // in a generated endpoint. Capture uploaded bytes before ExitStack closes them.
    writeFileSync(join(directory, 'requests.py'), `import json, base64
from pathlib import Path
class Response:
    def raise_for_status(self):
        if ${options.status ?? 200} >= 400:
            raise RuntimeError("HTTP ${options.status ?? 200}")
    def json(self):
        return json.loads(Path("fixture.json").read_text(encoding="utf8"))
def post(url, **kwargs):
    if "files" in kwargs:
        kwargs["files"] = [[field, {"filename": entry[0], "base64": base64.b64encode(entry[1].read()).decode("ascii"), "mime": entry[2]}] for field, entry in kwargs["files"]]
    Path("captured.json").write_text(json.dumps({"url": url, **kwargs}), encoding="utf8")
    return Response()
`)
    writeFileSync(join(directory, 'example.py'), renderPythonExample(input, images))
    const result = spawnSync(python!, ['example.py'], { cwd: directory, encoding: 'utf8', timeout: 10_000, env: { ...process.env, PYTHONUTF8: '1' } })
    return {
      ...result,
      captured: existsSync(join(directory, 'captured.json')) ? JSON.parse(readFileSync(join(directory, 'captured.json'), 'utf8')) : null,
      files: Object.fromEntries(readdirSync(directory).filter(name => name.startsWith('output-')).map(name => [name, readFileSync(join(directory, name))])),
    }
  } finally {
    rmSync(directory, { recursive: true, force: true })
  }
}

describe.skipIf(!bash)('generic cURL examples executed by Bash', () => {
  it('keeps shell metacharacters literal while substituting actual inline image bytes', () => {
    const result = runCurl(request)
    expect(result.status, result.stderr).toBe(0)
    expect(result.args).toContain(request.endpoint)
    expect(result.args).toContain(`x-literal: ${request.headers['x-literal']}`)
    expect(result.body).toEqual({ prompt, enabled: true, disabled: false, empty: null, nested: [
      { inlineData: { mimeType: 'image/png', data: bytes[firstFile].toString('base64') } },
      { inlineData: { mimeType: 'image/webp', data: bytes['second.webp'].toString('base64') } },
    ] })
    expect(renderCurlExample(request)).not.toMatch(/python|requests\.|import /)
  })

  it('sends large inputs through stdin rather than expanding argv', () => {
    const result = runCurl(request, { large: true })
    expect(result.status, result.stderr).toBe(0)
    expect(result.body.nested[0].inlineData.data).toBe(Buffer.alloc(192 * 1024, 255).toString('base64'))
    expect(result.args!.join(' ').length).toBeLessThan(1024)
  })

  it('never calls curl if any input is unreadable or its encoder fails', () => {
    for (const options of [{ missing: true }, { encoderFailure: true }]) {
      const result = runCurl(request, options)
      expect(result.status).not.toBe(0)
      expect(result.args).toBeNull()
    }
  })

  it('keeps generation JSON literal without inline image expansions', () => {
    const input: ExampleRequest = { ...request, body: { kind: 'json', payload: { prompt, dollar: '${image_1_base64}', rows: [true, false, null] } } }
    const result = runCurl(input)
    expect(result.status, result.stderr).toBe(0)
    expect(result.body).toEqual(input.body.kind === 'json' ? input.body.payload : null)
  })

  it('preserves multipart field duplicates, literal @ values and file MIME', () => {
    const result = runCurl(multipart)
    expect(result.status, result.stderr).toBe(0)
    expect(result.args).toContain('prompt=' + prompt)
    expect(result.args).toContain('literal=@this-is-not-a-file')
    expect(result.args).toContain(`image[]=@"${firstFile}";type=image/png`)
    expect(result.args).toContain('image[]=@"second.webp";type=image/webp')
    expect(result.args).toContain('mask=@"mask.png";type=image/png')
    expect(result.args).not.toContain('Content-Type: application/json')
  })

  it('sends valid multipart framing and quoted filenames with real curl to localhost', async () => {
    const directory = mkdtempSync(join(tmpdir(), 'plugin-curl-localhost-'))
    let captured: Promise<FormData> | undefined
    const server = createServer((incoming, response) => {
      const chunks: Buffer[] = []
      incoming.on('data', chunk => chunks.push(chunk))
      incoming.on('end', () => {
        captured = new Response(new Uint8Array(Buffer.concat(chunks)), { headers: { 'Content-Type': incoming.headers['content-type']! } }).formData()
        response.writeHead(200, { 'Content-Type': 'application/json' })
        response.end('{"ok":true}')
      })
    })
    try {
      await new Promise<void>(resolve => server.listen(0, '127.0.0.1', resolve))
      const address = server.address()
      if (!address || typeof address === 'string') throw new Error('Expected localhost server address')
      for (const [name, data] of Object.entries(bytes)) writeFileSync(join(directory, name), data)
      // Native Windows curl can transcode argv through its process code page.
      // Keep the real framing check ASCII; the shell stub checks Unicode above.
      const localPrompt = prompt.replace('雪。', 'snow.')
      if (multipart.body.kind !== 'multipart') throw new Error('Expected multipart fixture')
      writeFileSync(join(directory, 'example.sh'), renderCurlExample({ ...multipart, endpoint: `http://127.0.0.1:${address.port}/images/edits`, body: { ...multipart.body, fields: { ...multipart.body.fields, prompt: localPrompt } } }))
      const result = await new Promise<{ code: number | null; stderr: string }>((resolve, reject) => {
        const child = spawn(bash!, ['--noprofile', '--norc', 'example.sh'], { cwd: directory, timeout: 10_000 })
        let stderr = ''
        child.stdout.resume()
        child.stderr.on('data', chunk => { stderr += chunk.toString() })
        child.on('error', reject)
        child.on('close', code => resolve({ code, stderr }))
      })
      expect(result.code, result.stderr).toBe(0)
      expect(captured).toBeDefined()
      const form = await captured!
      expect(form.get('prompt')).toBe(localPrompt)
      expect(form.get('literal')).toBe('@this-is-not-a-file')
      const uploads = form.getAll('image[]') as File[]
      expect(uploads).toHaveLength(2)
      expect(uploads[0].name).toBe(firstFile)
      expect(uploads[0].type).toBe('image/png')
      expect(Buffer.from(await uploads[0].arrayBuffer())).toEqual(bytes[firstFile])
      expect(uploads[1].type).toBe('image/webp')
      expect(Buffer.from(await (form.get('mask') as File).arrayBuffer())).toEqual(bytes['mask.png'])
    } finally {
      await new Promise<void>(resolve => server.close(() => resolve()))
      rmSync(directory, { recursive: true, force: true })
    }
  }, 15_000)
})

describe.skipIf(!python)('generic Python examples executed with a local requests stub', () => {
  it('uploads inline bytes, preserves JSON types and saves only final response images', () => {
    const result = runPython(request, responseImages)
    expect(result.status, result.stderr).toBe(0)
    expect(result.captured).toMatchObject({ url: request.endpoint, timeout: 300, headers: { ...request.headers, 'Content-Type': 'application/json' } })
    expect(result.captured.json).toMatchObject({ prompt, enabled: true, disabled: false, empty: null })
    expect(result.captured.json.nested[0].inlineData.data).toBe(bytes[firstFile].toString('base64'))
    expect(result.captured.json.nested[1].inlineData.data).toBe(bytes['second.webp'].toString('base64'))
    expect(result.files).toEqual({ 'output-1.png': bytes[firstFile], 'output-2.webp': bytes['second.webp'] })
  })

  it('preserves duplicate multipart files and mask with real binary content', () => {
    const result = runPython(multipart)
    expect(result.status, result.stderr).toBe(0)
    expect(result.captured.headers).toEqual({ Authorization: 'Bearer YOUR_KEY' })
    expect(result.captured.data).toEqual(multipart.body.kind === 'multipart' ? multipart.body.fields : null)
    expect(result.captured.files).toEqual([
      ['image[]', { filename: firstFile, base64: bytes[firstFile].toString('base64'), mime: 'image/png' }],
      ['image[]', { filename: 'second.webp', base64: bytes['second.webp'].toString('base64'), mime: 'image/webp' }],
      ['mask', { filename: 'mask.png', base64: bytes['mask.png'].toString('base64'), mime: 'image/png' }],
    ])
    expect(JSON.parse(result.stdout)).toEqual(responseBody)
  })

  it('saves flat response images using the plugin MIME fallback', () => {
    const result = runPython(request, { path: ['data', '*'], data_field: 'b64_json', mime_type: 'image/png' }, { response: { data: [{ b64_json: bytes[firstFile].toString('base64') }] } })
    expect(result.status, result.stderr).toBe(0)
    expect(result.files).toEqual({ 'output-1.png': bytes[firstFile] })
  })

  it('reports no-image and HTTP errors without claiming output files', () => {
    const empty = runPython(request, responseImages, { response: { candidates: [] } })
    expect(empty.status).not.toBe(0)
    expect(empty.stderr).toContain('No image returned')
    expect(empty.files).toEqual({})
    const failed = runPython(request, responseImages, { status: 429 })
    expect(failed.status).not.toBe(0)
    expect(failed.stderr).toContain('HTTP 429')
    expect(failed.files).toEqual({})
  })

  it('fails before HTTP when an input file is missing', () => {
    for (const input of [request, multipart]) {
      const result = runPython(input, undefined, { missing: true })
      expect(result.status).not.toBe(0)
      expect(result.captured).toBeNull()
    }
  })
})

it('routes all eight languages through the shared builder', () => {
  expect(buildExample('curl', request)).toBe(renderCurlExample(request))
  expect(buildExample('python', request, responseImages)).toBe(renderPythonExample(request, responseImages))
  for (const language of ['javascript', 'typescript', 'go', 'java', 'csharp', 'php'] as const) {
    const source = buildExample(language, multipart)
    expect(source).toContain('image[]')
    expect(source).toContain('mask.png')
  }
})
