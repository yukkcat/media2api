import type { ExampleRequest } from './example-request'

const quote = (value: string) => JSON.stringify(value)
const filename = (file: string) => file.replaceAll('\\', '/').split('/').at(-1) || file

function nodeValue(value: unknown, images: Map<string, string>, path: (string | number)[] = [], depth = 0): string {
  const file = images.get(JSON.stringify(path))
  if (file !== undefined) return `(await readFile(${quote(file)})).toString("base64")`
  if (value === null || typeof value !== 'object') return JSON.stringify(value)
  const array = Array.isArray(value)
  const entries = array ? value.map((item, index) => [index, item] as const) : Object.entries(value)
  if (!entries.length) return array ? '[]' : '{}'
  const indent = '  '.repeat(depth + 1)
  return `${array ? '[' : '{'}\n${entries.map(([key, item]) => `${indent}${array ? '' : `${quote(String(key))}: `}${nodeValue(item, images, [...path, key], depth + 1)}`).join(',\n')}\n${'  '.repeat(depth)}${array ? ']' : '}'}`
}

export function renderNodeExample(request: ExampleRequest, typescript: boolean): string {
  const { body } = request
  const hasFiles = body.kind === 'multipart' ? body.files.length > 0 : body.kind === 'json' && Boolean(body.inlineImages?.length)
  const headers = Object.fromEntries(Object.entries(request.headers).filter(([key]) => body.kind !== 'multipart' || key.toLowerCase() !== 'content-type'))
  const lines = [
    typescript ? '// Node.js 20+ · save as example.ts and run with npx tsx example.ts' : '// Node.js 20+ · save as example.mjs and run with node example.mjs',
    ...(hasFiles ? ['import { readFile } from "node:fs/promises";', ''] : []),
    ...(typescript && !hasFiles ? ['export {};', ''] : []),
    'try {',
    `  const headers${typescript ? ': Record<string, string>' : ''} = ${JSON.stringify(headers, null, 2).replaceAll('\n', '\n  ')};`,
  ]
  if (body.kind === 'json') {
    const images = new Map((body.inlineImages ?? []).map(image => [JSON.stringify(image.path), image.file]))
    lines.push(`  const payload = ${nodeValue(body.payload, images).replaceAll('\n', '\n  ')};`)
  } else if (body.kind === 'multipart') {
    lines.push('  const form = new FormData();')
    for (const [key, value] of Object.entries(body.fields)) lines.push(`  form.append(${quote(key)}, ${quote(String(value))});`)
    for (const file of body.files) {
      lines.push(`  form.append(${quote(file.field)}, new Blob([new Uint8Array(await readFile(${quote(file.file)}))], { type: ${quote(file.mimeType)} }), ${quote(filename(file.file))});`)
    }
  }
  lines.push(
    '',
    `  const response = await fetch(${quote(request.endpoint)}, {`,
    `    method: ${quote(request.method ?? 'POST')},`,
    '    headers,',
    ...(body.kind !== 'none' ? [`    body: ${body.kind === 'json' ? 'JSON.stringify(payload)' : 'form'},`] : []),
    '    signal: AbortSignal.timeout(300_000),',
    '  });',
    '  const text = await response.text();',
    '  if (!response.ok) throw new Error(`HTTP ${response.status}: ${text}`);',
    `  const result${typescript ? ': unknown' : ''} = JSON.parse(text);`,
    '  console.log(JSON.stringify(result, null, 2));',
    '} catch (error) {',
    '  console.error(error instanceof Error ? error.message : String(error));',
    '  process.exitCode = 1;',
    '}',
  )
  return lines.join('\n')
}

const phpQuote = (value: string) => `'${value.replaceAll('\\', '\\\\').replaceAll("'", "\\'")}'`

function phpValue(value: unknown, depth = 0): string {
  if (value === null) return 'null'
  if (typeof value === 'string') return phpQuote(value)
  if (typeof value !== 'object') return String(value)
  const array = Array.isArray(value)
  const entries = array ? value.map((item, index) => [index, item] as const) : Object.entries(value)
  if (!entries.length) return array ? '[]' : '(object) []'
  return `[\n${entries.map(([key, item]) => `${'    '.repeat(depth + 1)}${array ? '' : `${phpQuote(String(key))} => `}${phpValue(item, depth + 1)}`).join(',\n')}\n${'    '.repeat(depth)}]`
}

export function renderPHPExample(request: ExampleRequest): string {
  const { body } = request
  const headers = Object.entries(request.headers)
    .filter(([key]) => body.kind !== 'multipart' || key.toLowerCase() !== 'content-type')
    .map(([key, value]) => `${key}: ${value}`)
  const lines = [
    '<?php',
    '// PHP 8.1+ with the cURL extension · php example.php',
    '',
    'try {',
    "    if (!extension_loaded('curl')) throw new RuntimeException('Enable the PHP cURL extension.');",
    `    $headers = ${phpValue(headers).replaceAll('\n', '\n    ')};`,
  ]
  if (body.kind === 'json') {
    lines.push(`    $payload = ${phpValue(body.payload).replaceAll('\n', '\n    ')};`)
    for (const [index, image] of (body.inlineImages ?? []).entries()) {
      lines.push(
        `    if (!is_readable(${phpQuote(image.file)})) throw new RuntimeException(${phpQuote(`Cannot read ${image.file}`)});`,
        `    $image${index + 1} = file_get_contents(${phpQuote(image.file)});`,
        `    if ($image${index + 1} === false) throw new RuntimeException(${phpQuote(`Cannot read ${image.file}`)});`,
        `    $payload${image.path.map(key => `[${typeof key === 'number' ? key : phpQuote(key)}]`).join('')} = base64_encode($image${index + 1});`,
      )
    }
    lines.push('    $body = json_encode($payload, JSON_THROW_ON_ERROR | JSON_UNESCAPED_UNICODE | JSON_UNESCAPED_SLASHES);')
  } else if (body.kind === 'multipart') {
    // Build the multipart body explicitly: PHP associative arrays would drop
    // duplicate image[] keys, while indexed names change the API contract.
    lines.push(
      "    $boundary = 'media2api-' . bin2hex(random_bytes(16));",
      "    $headers[] = 'Content-Type: multipart/form-data; boundary=' . $boundary;",
      "    $body = '';",
    )
    const escapeHeader = (value: string) => value.replaceAll('\\', '\\\\').replaceAll('"', '\\"').replaceAll('\r', '').replaceAll('\n', '')
    for (const [key, value] of Object.entries(body.fields)) {
      const disposition = `Content-Disposition: form-data; name="${escapeHeader(key)}"`
      lines.push(`    $body .= '--' . $boundary . "\\r\\n" . ${phpQuote(disposition)} . "\\r\\n\\r\\n" . ${phpQuote(String(value))} . "\\r\\n";`)
    }
    for (const [index, file] of body.files.entries()) {
      const disposition = `Content-Disposition: form-data; name="${escapeHeader(file.field)}"; filename="${escapeHeader(filename(file.file))}"`
      lines.push(
        `    if (!is_readable(${phpQuote(file.file)})) throw new RuntimeException(${phpQuote(`Cannot read ${file.file}`)});`,
        `    $file${index + 1} = file_get_contents(${phpQuote(file.file)});`,
        `    if ($file${index + 1} === false) throw new RuntimeException(${phpQuote(`Cannot read ${file.file}`)});`,
        `    $body .= '--' . $boundary . "\\r\\n" . ${phpQuote(disposition)} . "\\r\\n" . ${phpQuote(`Content-Type: ${file.mimeType}`)} . "\\r\\n\\r\\n" . $file${index + 1} . "\\r\\n";`,
      )
    }
    lines.push('    $body .= \'--\' . $boundary . "--\\r\\n";')
  }
  lines.push(
    '',
    `    $curl = curl_init(${phpQuote(request.endpoint)});`,
    "    if ($curl === false) throw new RuntimeException('Unable to initialize cURL.');",
    '    curl_setopt_array($curl, [',
    `        CURLOPT_CUSTOMREQUEST => ${phpQuote(request.method ?? 'POST')},`,
    '        CURLOPT_HTTPHEADER => $headers,',
    ...(body.kind !== 'none' ? ['        CURLOPT_POSTFIELDS => $body,'] : []),
    '        CURLOPT_RETURNTRANSFER => true,',
    '        CURLOPT_TIMEOUT => 300,',
    '    ]);',
    '    $response = curl_exec($curl);',
    '    $status = curl_getinfo($curl, CURLINFO_HTTP_CODE);',
    '    $error = curl_error($curl);',
    '    curl_close($curl);',
    "    if ($response === false) throw new RuntimeException('Request failed: ' . $error);",
    "    if ($status < 200 || $status >= 300) throw new RuntimeException('HTTP ' . $status . ': ' . $response);",
    '    $result = json_decode($response, false, 512, JSON_THROW_ON_ERROR);',
    '    echo json_encode($result, JSON_PRETTY_PRINT | JSON_UNESCAPED_UNICODE | JSON_UNESCAPED_SLASHES | JSON_THROW_ON_ERROR) . PHP_EOL;',
    '} catch (Throwable $error) {',
    '    fwrite(STDERR, $error->getMessage() . PHP_EOL);',
    '    exit(1);',
    '}',
  )
  return lines.join('\n')
}
