import { afterEach, describe, expect, it, vi } from 'vitest'
import { artifactImageSource, cacheArtifactImages } from '../src/features/playground/artifact-cache'
import type { Artifact } from '../src/features/playground/protocols'

const png = Uint8Array.of(137, 80, 78, 71, 13, 10, 26, 10)
const pngBase64 = btoa(String.fromCharCode(...png))
const artifact = (index = 0): Artifact => ({ id: `image-${index}`, url: `https://images.example/${index}.png` })
const signal = () => new AbortController().signal
const imageResponse = (bytes: Uint8Array = png, headers: Record<string, string> = {}) => new Response(bytes as Uint8Array<ArrayBuffer>, { headers: { 'content-type': 'image/png', ...headers } })

afterEach(() => { vi.unstubAllGlobals(); vi.useRealTimers() })

describe('artifact image source', () => {
  it('prefers cached image bytes to expiring URLs, inferring a missing MIME', () => {
    expect(artifactImageSource({ ...artifact(), b64_json: pngBase64 })).toBe(`data:image/png;base64,${pngBase64}`)
  })

  it.each([
    { b64_json: 'not base64', media_type: 'image/png' },
    { b64_json: btoa('<svg/>'), media_type: 'image/png' },
    { b64_json: pngBase64, media_type: 'image/svg+xml' },
    { b64_json: pngBase64, media_type: 'image/jpeg' },
  ])('falls back to the original URL when inline bytes are invalid: %j', inline => {
    expect(artifactImageSource({ ...artifact(), ...inline })).toBe(artifact().url)
  })

  it.each(['javascript:alert(1)', 'data:image/png;base64,AAAA', 'file:///image.png', 'https://user:secret@images.example/image.png', '/relative.png'])('rejects unsafe URLs: %s', url => {
    expect(artifactImageSource({ url })).toBe('')
  })

  it.each([
    ['image/jpeg', Uint8Array.of(255, 216, 255, 224)],
    ['image/gif', new TextEncoder().encode('GIF89a')],
    ['image/webp', new TextEncoder().encode('RIFF0000WEBP')],
    ['image/avif', Uint8Array.of(0, 0, 0, 20, ...new TextEncoder().encode('ftypavif0000avif'))],
  ] as const)('recognizes %s signatures', (type, bytes) => {
    const base64 = btoa(String.fromCharCode(...bytes))
    expect(artifactImageSource({ b64_json: base64, media_type: type })).toBe(`data:${type};base64,${base64}`)
  })
})

describe('artifact image caching', () => {
  it('keeps original metadata and URL while caching valid streamed image bytes without credentials', async () => {
    const fetch = vi.fn().mockResolvedValue(imageResponse(png, { 'content-type': 'image/png; charset=binary' }))
    vi.stubGlobal('fetch', fetch)
    const input = { ...artifact(), width: 100, height: 200 }
    const result = await cacheArtifactImages([input], signal())
    expect(result).toEqual([{ ...input, b64_json: pngBase64, media_type: 'image/png' }])
    expect(input).not.toHaveProperty('b64_json')
    expect(fetch).toHaveBeenCalledWith(input.url, expect.objectContaining({ credentials: 'omit', referrerPolicy: 'no-referrer', signal: expect.any(AbortSignal) }))
  })

  it('keeps existing inline data and skips invalid URLs without fetching', async () => {
    const fetch = vi.fn()
    vi.stubGlobal('fetch', fetch)
    const inputs = [{ ...artifact(), b64_json: pngBase64 }, { url: 'https://user:password@images.example/x' }, { url: 'file:///x' }, {}]
    expect(await cacheArtifactImages(inputs, signal())).toEqual(inputs)
    expect(fetch).not.toHaveBeenCalled()
  })

  it('leaves failed, non-image, unsafe SVG and falsely labelled results intact while caching safe SVG and PNG', async () => {
    const fetch = vi.fn()
      .mockRejectedValueOnce(new TypeError('CORS failure'))
      .mockResolvedValueOnce(new Response('not found', { status: 404 }))
      .mockResolvedValueOnce(new Response('<svg><script>alert(1)</script></svg>', { headers: { 'content-type': 'image/svg+xml' } }))
      .mockResolvedValueOnce(new Response('<html/>', { headers: { 'content-type': 'image/png' } }))
      .mockResolvedValueOnce(new Response('<svg xmlns="http://www.w3.org/2000/svg"/>', { headers: { 'content-type': 'image/svg+xml' } }))
      .mockResolvedValueOnce(imageResponse())
    vi.stubGlobal('fetch', fetch)
    const inputs = Array.from({ length: 6 }, (_, index) => artifact(index))
    const result = await cacheArtifactImages(inputs, signal())
    result.slice(0, 4).forEach((item, index) => expect(item).toBe(inputs[index]))
    expect(result[4].media_type).toBe('image/svg+xml')
    expect(atob(result[4].b64_json!)).toBe('<svg xmlns="http://www.w3.org/2000/svg"/>')
    expect(result[5].b64_json).toBe(pngBase64)
  })

  it('rejects a declared image over 16 MiB before reading the body', async () => {
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(imageResponse(png, { 'content-length': String(16 * 1024 * 1024 + 1) })))
    const input = artifact()
    expect((await cacheArtifactImages([input], signal()))[0]).toBe(input)
  })

  it('enforces the streamed limit even when content-length is absent or inaccurate', async () => {
    const cancel = vi.fn()
    const response = new Response(new ReadableStream({
      start(controller) { controller.enqueue(new Uint8Array(16 * 1024 * 1024)); controller.enqueue(Uint8Array.of(1)) },
      cancel,
    }), { headers: { 'content-type': 'image/png', 'content-length': '8' } })
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(response))
    const input = artifact()
    expect((await cacheArtifactImages([input], signal()))[0]).toBe(input)
    expect(cancel).toHaveBeenCalled()
  })

  it('stops downloading after the 48 MiB total budget is exhausted', async () => {
    const bytes = new Uint8Array(16 * 1024 * 1024)
    bytes.set(png)
    const fetch = vi.fn().mockImplementation(() => Promise.resolve(imageResponse(bytes)))
    vi.stubGlobal('fetch', fetch)
    const inputs = Array.from({ length: 4 }, (_, index) => artifact(index))
    const result = await cacheArtifactImages(inputs, signal())
    expect(fetch).toHaveBeenCalledTimes(3)
    expect(result.slice(0, 3).every(item => item.b64_json?.startsWith(pngBase64.slice(0, 8)))).toBe(true)
    expect(result[3]).toBe(inputs[3])
  })

  it('attempts at most 16 images, preserving all remaining entries', async () => {
    const fetch = vi.fn().mockImplementation(() => Promise.resolve(imageResponse()))
    vi.stubGlobal('fetch', fetch)
    const inputs = Array.from({ length: 18 }, (_, index) => artifact(index))
    const result = await cacheArtifactImages(inputs, signal())
    expect(fetch).toHaveBeenCalledTimes(16)
    expect(result).toHaveLength(18)
    expect(result[16]).toBe(inputs[16])
    expect(result[17]).toBe(inputs[17])
  })

  it('times out a stalled response stream after ten seconds without losing the result', async () => {
    vi.useFakeTimers()
    const cancel = vi.fn()
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response(new ReadableStream({ cancel }), { headers: { 'content-type': 'image/png' } })))
    const input = artifact()
    const pending = cacheArtifactImages([input], signal())
    await vi.advanceTimersByTimeAsync(10_000)
    expect((await pending)[0]).toBe(input)
    expect(cancel).toHaveBeenCalled()
  })

  it('cancels an active fetch and skips subsequent images when the run is aborted', async () => {
    const controller = new AbortController()
    const fetch = vi.fn().mockImplementation((_url: string, init: RequestInit) => new Promise((_resolve, reject) => {
      init.signal!.addEventListener('abort', () => reject(new DOMException('Aborted', 'AbortError')), { once: true })
    }))
    vi.stubGlobal('fetch', fetch)
    const inputs = [artifact(), artifact(1)]
    const pending = cacheArtifactImages(inputs, controller.signal)
    controller.abort()
    expect(await pending).toEqual(inputs)
    expect(fetch).toHaveBeenCalledTimes(1)
    expect(await cacheArtifactImages(inputs, controller.signal)).toEqual(inputs)
    expect(fetch).toHaveBeenCalledTimes(1)
  })
})
