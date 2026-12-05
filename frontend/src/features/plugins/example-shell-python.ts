import type { DocExample } from '@/shared/domain/plugin-documentation-types'
import type { ExampleRequest } from './example-request'

export type ResponseImages = NonNullable<DocExample['response_images']>

const shellQuote = (value: string) => `'${value.replaceAll("'", `'"'"'`)}'`
const heredocLiteral = (value: string) => value.replaceAll('\\', '\\\\').replaceAll('$', '\\$').replaceAll('`', '\\`')
const multipartQuote = (value: string) => `"${value.replaceAll('\\', '\\\\').replaceAll('"', '\\"')}"`

function requestHeaders(request: ExampleRequest): Record<string, string> {
  const headers = Object.fromEntries(Object.entries(request.headers).filter(([key]) => key.toLowerCase() !== 'content-type'))
  return request.body.kind === 'json' ? { ...headers, 'Content-Type': 'application/json' } : headers
}

// Only generated Base64 variables may expand in an unquoted heredoc. Every
// plugin-supplied key/value stays literal, including shell metacharacters.
function shellJSON(value: unknown, images: Map<string, string>, path: (string | number)[] = [], depth = 0): string {
  const variable = images.get(JSON.stringify(path))
  if (variable) return `"\${${variable}}"`
  if (value === null || typeof value !== 'object') return heredocLiteral(JSON.stringify(value))
  const array = Array.isArray(value)
  const entries = array ? value.map((item, index) => [index, item] as const) : Object.entries(value)
  if (!entries.length) return array ? '[]' : '{}'
  return `${array ? '[' : '{'}\n${entries.map(([key, item]) => `${'  '.repeat(depth + 1)}${array ? '' : `${heredocLiteral(JSON.stringify(String(key)))}: `}${shellJSON(item, images, [...path, key], depth + 1)}`).join(',\n')}\n${'  '.repeat(depth)}${array ? ']' : '}'}`
}

export function renderCurlExample(request: ExampleRequest): string {
  const curl = [
    `curl --fail-with-body --max-time 300 --request ${request.method ?? 'POST'} --url ${shellQuote(request.endpoint)}`,
    ...Object.entries(requestHeaders(request)).map(([key, value]) => `  --header ${shellQuote(`${key}: ${value}`)}`),
  ]
  const { body } = request
  if (body.kind === 'none') return curl.join(' \\\n')
  if (body.kind === 'multipart') {
    return [
      ...curl,
      ...Object.entries(body.fields).map(([key, value]) => `  --form-string ${shellQuote(`${key}=${String(value)}`)}`),
      ...body.files.map(file => `  --form ${shellQuote(`${file.field}=@${multipartQuote(file.file)};type=${file.mimeType}`)}`),
    ].join(' \\\n')
  }
  const images = body.inlineImages ?? []
  if (!images.length) return [
    [...curl, "  --data-binary @- <<'JSON'"].join(' \\\n'),
    JSON.stringify(body.payload, null, 2),
    'JSON',
  ].join('\n')
  const variables = images.map((_, index) => `image_${index + 1}_base64`)
  return [
    '(', '  set -eu', '  set -o pipefail',
    ...images.map((image, index) => `  ${variables[index]}=$(base64 < ${shellQuote(image.file)} | tr -d '\\r\\n')`),
    '',
    [...curl, '  --data-binary @- <<JSON'].join(' \\\n').split('\n').map(line => `  ${line}`).join('\n'),
    shellJSON(body.payload, new Map(images.map((image, index) => [JSON.stringify(image.path), variables[index]]))),
    'JSON', ')',
  ].join('\n')
}

function pythonValue(value: unknown, depth = 0): string {
  if (value === null) return 'None'
  if (value === true) return 'True'
  if (value === false) return 'False'
  if (typeof value !== 'object') return JSON.stringify(value)
  const array = Array.isArray(value)
  const entries = array ? value.map((item, index) => [index, item] as const) : Object.entries(value)
  if (!entries.length) return array ? '[]' : '{}'
  return `${array ? '[' : '{'}\n${entries.map(([key, item]) => `${'    '.repeat(depth + 1)}${array ? '' : `${JSON.stringify(String(key))}: `}${pythonValue(item, depth + 1)}`).join(',\n')}\n${'    '.repeat(depth)}${array ? ']' : '}'}`
}

function pythonImageOutput(images: ResponseImages): string[] {
  return [
    '',
    'def lookup(value, path):',
    '    for key in path:',
    '        if not isinstance(value, dict):',
    '            return None',
    '        value = value.get(key)',
    '    return value',
    '',
    'def walk(value, path):',
    '    if not path:',
    '        yield value',
    '    elif path[0] == "*":',
    '        if isinstance(value, list):',
    '            for item in value:',
    '                yield from walk(item, path[1:])',
    '    elif isinstance(value, dict) and path[0] in value:',
    '        yield from walk(value[path[0]], path[1:])',
    '',
    'saved = 0',
    `for image in walk(body, ${JSON.stringify(images.path)}):`,
    ...(images.skip_field ? [`    if lookup(image, ${JSON.stringify(images.skip_field.split('.'))}):`, '        continue'] : []),
    `    data = lookup(image, ${JSON.stringify(images.data_field.split('.'))})`,
    '    if not isinstance(data, str) or not data:',
    '        continue',
    `    mime = ${images.mime_field ? `lookup(image, ${JSON.stringify(images.mime_field.split('.'))}) or ` : ''}${JSON.stringify(images.mime_type ?? 'application/octet-stream')}`,
    '    extension = {"image/png": "png", "image/jpeg": "jpg", "image/webp": "webp", "image/gif": "gif", "image/svg+xml": "svg", "image/avif": "avif"}.get(mime, "bin")',
    '    saved += 1',
    '    output = Path(f"output-{saved}.{extension}")',
    '    output.write_bytes(base64.b64decode(data, validate=True))',
    '    print(f"Saved {output}")',
    'if not saved:',
    '    raise RuntimeError("No image returned; inspect the response body for finish reasons or errors.")',
  ]
}

export function renderPythonExample(request: ExampleRequest, responseImages?: ResponseImages): string {
  const { body } = request
  const needsBase64 = Boolean(responseImages || (body.kind === 'json' && body.inlineImages?.length))
  const needsPath = needsBase64 || body.kind === 'multipart'
  const lines = [
    '# Python 3.9+ · pip install requests',
    ...(needsBase64 ? ['import base64'] : []),
    ...(!responseImages ? ['import json'] : []),
    ...(needsPath ? ['from pathlib import Path'] : []),
    ...(body.kind === 'multipart' ? ['from contextlib import ExitStack'] : []),
    'import requests', '',
    `headers = ${pythonValue(requestHeaders(request))}`,
    ...(body.kind !== 'none' ? [`payload = ${pythonValue(body.kind === 'json' ? body.payload : body.fields)}`] : []),
  ]
  if (body.kind === 'json') {
    for (const image of body.inlineImages ?? []) {
      lines.push(`payload${image.path.map(key => `[${JSON.stringify(key)}]`).join('')} = base64.b64encode(Path(${JSON.stringify(image.file)}).read_bytes()).decode("ascii")`)
    }
    lines.push('', `response = requests.${(request.method ?? 'POST').toLowerCase()}(${JSON.stringify(request.endpoint)}, headers=headers, json=payload, timeout=300)`)
  } else if (body.kind === 'multipart') {
    lines.push('', 'with ExitStack() as stack:', '    files = [')
    for (const file of body.files) {
      const name = file.file.replaceAll('\\', '/').split('/').at(-1) || file.file
      lines.push(`        (${JSON.stringify(file.field)}, (${JSON.stringify(name)}, stack.enter_context(open(${JSON.stringify(file.file)}, "rb")), ${JSON.stringify(file.mimeType)})),`)
    }
    lines.push('    ]', `    response = requests.${(request.method ?? 'POST').toLowerCase()}(${JSON.stringify(request.endpoint)}, headers=headers, data=payload, files=files, timeout=300)`)
  } else {
    lines.push('', `response = requests.${(request.method ?? 'POST').toLowerCase()}(${JSON.stringify(request.endpoint)}, headers=headers, timeout=300)`)
  }
  lines.push('response.raise_for_status()', 'body = response.json()')
  lines.push(...(responseImages ? pythonImageOutput(responseImages) : ['print(json.dumps(body, ensure_ascii=False, indent=2))']))
  return lines.join('\n')
}
