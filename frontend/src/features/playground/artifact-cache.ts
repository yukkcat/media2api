import type { Artifact } from './protocols'

const MAX_IMAGE_BYTES = 16 * 1024 * 1024
const MAX_TOTAL_BYTES = 48 * 1024 * 1024
const MAX_IMAGES = 16
const FETCH_TIMEOUT_MS = 10_000
const IMAGE_TYPES = new Set(['image/png', 'image/jpeg', 'image/webp', 'image/gif', 'image/avif', 'image/svg+xml'])

function imageType(value: string | null | undefined): string {
  const type = value?.split(';', 1)[0].trim().toLowerCase() ?? ''
  return IMAGE_TYPES.has(type) ? type : ''
}

function safeURL(value: string | undefined): string {
  if (!value) return ''
  try {
    const url = new URL(value)
    return ['http:', 'https:'].includes(url.protocol) && !url.username && !url.password ? url.href : ''
  } catch { return '' }
}

function detectedType(bytes: Uint8Array): string {
  const ascii = (start: number, end: number) => String.fromCharCode(...bytes.subarray(start, end))
  if ([137, 80, 78, 71, 13, 10, 26, 10].every((value, index) => bytes[index] === value)) return 'image/png'
  if (bytes[0] === 255 && bytes[1] === 216 && bytes[2] === 255) return 'image/jpeg'
  if (['GIF87a', 'GIF89a'].includes(ascii(0, 6))) return 'image/gif'
  if (ascii(0, 4) === 'RIFF' && ascii(8, 12) === 'WEBP') return 'image/webp'
  if (ascii(4, 8) === 'ftyp') {
    const boxSize = ((bytes[0] * 0x1000000) + (bytes[1] << 16) + (bytes[2] << 8) + bytes[3])
    const end = Math.min(boxSize, bytes.length, 256)
    for (let index = 8; index + 4 <= end; index += 4) {
      if (index !== 12 && ['avif', 'avis'].includes(ascii(index, index + 4))) return 'image/avif'
    }
  }
  try {
    const text = new TextDecoder('utf-8', { fatal: false }).decode(bytes).replace(/^\uFEFF/, '')
    if (/^(?:\s*(?:<\?xml[\s\S]*?\?>|<!--[\s\S]*?-->))*\s*<svg(?:[\s>/]|$)/i.test(text) && !/<!(?:DOCTYPE|ENTITY)|<\s*(?:script|foreignobject|iframe|object|embed)\b|\bon[a-z0-9_-]+\s*=|javascript\s*:/i.test(text)) return 'image/svg+xml'
  } catch { /* Non-UTF8 bytes are not valid SVG. */ }
  return ''
}

/** Prefer retained bytes so an expired signed URL does not hide a saved result. */
export function artifactImageSource(artifact: Artifact): string {
  const base64 = artifact.b64_json
  if (base64 && base64.length % 4 !== 1 && /^[a-zA-Z0-9+/]+={0,2}$/.test(base64) && (!base64.includes('=') || base64.length % 4 === 0)) {
    try {
      const prefix = Uint8Array.from(atob(base64.slice(0, 344)), character => character.charCodeAt(0))
      const detected = detectedType(prefix)
      const declared = artifact.media_type ? imageType(artifact.media_type) : detected
      if (detected && declared === detected) return `data:${detected};base64,${base64}`
    } catch { /* Invalid inline bytes can still have a usable original URL. */ }
  }
  return safeURL(artifact.url)
}

function encodeBase64(bytes: Uint8Array): string {
  // Chunk boundaries are multiples of three so only the final chunk is padded.
  const chunks: string[] = []
  for (let offset = 0; offset < bytes.length; offset += 24_576) {
    chunks.push(btoa(String.fromCharCode(...bytes.subarray(offset, offset + 24_576))))
  }
  return chunks.join('')
}

async function readImage(response: Response, signal: AbortSignal, budget: { remaining: number }): Promise<Uint8Array> {
  if (!response.body) throw new Error('Image response has no body')
  const limit = Math.min(MAX_IMAGE_BYTES, budget.remaining)
  const declaredSize = Number(response.headers.get('content-length'))
  if (Number.isFinite(declaredSize) && declaredSize > limit) throw new Error('Image exceeds cache limit')
  const reader = response.body.getReader()
  const cancel = () => { void reader.cancel().catch(() => {}) }
  signal.addEventListener('abort', cancel, { once: true })
  const chunks: Uint8Array[] = []
  let size = 0
  try {
    while (true) {
      signal.throwIfAborted()
      const part = await reader.read()
      signal.throwIfAborted()
      if (part.done) break
      size += part.value.byteLength
      budget.remaining = Math.max(0, budget.remaining - part.value.byteLength)
      if (size > limit) throw new Error('Image exceeds cache limit')
      chunks.push(part.value)
    }
    const bytes = new Uint8Array(size)
    let offset = 0
    for (const chunk of chunks) { bytes.set(chunk, offset); offset += chunk.byteLength }
    return bytes
  } finally {
    signal.removeEventListener('abort', cancel)
    cancel()
    reader.releaseLock()
  }
}

/** Best-effort browser cache. A failed download never changes generation success. */
export async function cacheArtifactImages(artifacts: Artifact[], signal: AbortSignal): Promise<Artifact[]> {
  const result = [...artifacts]
  const budget = { remaining: MAX_TOTAL_BYTES }
  let attempts = 0
  for (let index = 0; index < artifacts.length; index += 1) {
    if (signal.aborted || attempts >= MAX_IMAGES || budget.remaining <= 0) break
    const artifact = artifacts[index]
    if (artifact.b64_json) continue
    const url = safeURL(artifact.url)
    if (!url) continue
    attempts += 1
    const controller = new AbortController()
    const abort = () => controller.abort()
    signal.addEventListener('abort', abort, { once: true })
    const timer = setTimeout(abort, FETCH_TIMEOUT_MS)
    try {
      const response = await fetch(url, { signal: controller.signal, credentials: 'omit', referrerPolicy: 'no-referrer' })
      controller.signal.throwIfAborted()
      const type = imageType(response.headers.get('content-type'))
      if (!response.ok || !type || (response.url && !safeURL(response.url))) continue
      const bytes = await readImage(response, controller.signal, budget)
      if (detectedType(bytes) !== type) continue
      result[index] = { ...artifact, b64_json: encodeBase64(bytes), media_type: type }
    } catch { /* CORS, expiry, cancellation and quota limits keep the URL result intact. */ } finally {
      clearTimeout(timer)
      signal.removeEventListener('abort', abort)
      controller.abort()
    }
  }
  return result
}
