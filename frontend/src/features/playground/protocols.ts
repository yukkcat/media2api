export * from '@/shared/domain/image-submission'
import type { Artifact, TestProtocol } from '@/shared/domain/image-submission'

export function responseObject(value: unknown): Record<string, unknown> {
  if (!value || typeof value !== 'object' || Array.isArray(value)) throw new Error('服务返回了无效的响应对象。')
  return value as Record<string, unknown>
}
function base64Artifact(data: unknown, mime?: unknown): Artifact {
  if (typeof data !== 'string' || !data) throw new Error('服务未返回有效的图片结果。')
  let mediaType = typeof mime === 'string' && mime ? mime : ''
  if (!mediaType) {
    let prefix = ''
    try { prefix = atob(data.slice(0, 344)) } catch { /* retain the legacy PNG fallback */ }
    const looksSvg = /^(?:\s*(?:<\?xml[\s\S]*?\?>|<!--[\s\S]*?-->))*\s*<svg(?:[\s>/]|$)/i.test(prefix.replace(/^\uFEFF/, ''))
    mediaType = data.startsWith('/9j/') ? 'image/jpeg' : data.startsWith('R0lGOD') ? 'image/gif' : looksSvg ? 'image/svg+xml' : prefix.startsWith('RIFF') && prefix.slice(8, 12) === 'WEBP' ? 'image/webp' : prefix.slice(4, 12) === 'ftypavif' ? 'image/avif' : 'image/png'
  }
  return { b64_json: data, media_type: mediaType }
}
function urlArtifact(value: unknown): Artifact {
  if (typeof value !== 'string' || !value) throw new Error('服务未返回有效的图片结果。')
  const inline = new RegExp('^data:(image/[a-z0-9.+-]+);base64,(.+)$', 'i').exec(value)
  return inline ? base64Artifact(inline[2], inline[1]) : { url: value }
}
export function readArtifacts(value: unknown, protocol: TestProtocol): Artifact[] {
  let result = responseObject(value)
  if (protocol === 'GEMINI') {
    if (!Array.isArray(result.candidates)) throw new Error('Gemini 未返回图片候选结果。')
    return result.candidates.flatMap(candidate => {
      const content = responseObject(responseObject(candidate).content)
      if (!Array.isArray(content.parts)) return []
      return content.parts.flatMap(part => {
        const inline = responseObject(part).inlineData
        if (!inline) return []
        const image = responseObject(inline)
        return typeof image.data === 'string' && typeof image.mimeType === 'string' ? [{ b64_json: image.data, media_type: image.mimeType }] : []
      })
    })
  }
  if (protocol === 'FLUX_IMAGES') {
    const image = responseObject(result.result)
    if (typeof image.sample !== 'string' || !image.sample) throw new Error('服务未返回有效的图片结果。')
    return [{ url: image.sample }]
  }
  if (protocol === 'STABILITY_IMAGES') return [base64Artifact(result.image)]
  if (protocol === 'MINIMAX_IMAGES' || protocol === 'JIMENG_IMAGES') {
    const data = responseObject(result.data)
    const encoded = protocol === 'MINIMAX_IMAGES' ? data.image_base64 : data.binary_data_base64
    if (Array.isArray(data.image_urls)) return data.image_urls.map(urlArtifact)
    if (Array.isArray(encoded)) return encoded.map(value => base64Artifact(value))
    throw new Error('服务未返回有效的图片结果。')
  }
  if (protocol === 'HUNYUAN_IMAGES') {
    const urls = responseObject(result.Response).ResultImage
    if (!Array.isArray(urls)) throw new Error('服务未返回有效的图片结果。')
    return urls.map(urlArtifact)
  }
  if (protocol === 'IMAGEN_IMAGES') {
    if (!Array.isArray(result.predictions)) throw new Error('服务未返回有效的图片结果。')
    return result.predictions.map(item => { const image = responseObject(item); return base64Artifact(image.bytesBase64Encoded, image.mimeType) })
  }
  if (protocol === 'QWEN_NATIVE_IMAGES' || protocol === 'WAN_IMAGES') {
    const choices = responseObject(result.output).choices
    if (!Array.isArray(choices)) throw new Error('服务未返回有效的图片结果。')
    return choices.flatMap(choice => {
      const content = responseObject(responseObject(choice).message).content
      if (!Array.isArray(content)) return []
      return content.flatMap(part => { const image = responseObject(part).image; return typeof image === 'string' ? [urlArtifact(image)] : [] })
    })
  }
  // Some native async protocols wrap their completed projection in `result`
  // (for example Firefly: `{ status, result: { outputs: [...] } }`).
  // Normalize that envelope before reading the common artifact arrays.
  const nested = result.result
  if (nested && typeof nested === 'object' && !Array.isArray(nested) && !['data', 'artifacts', 'images', 'outputs', 'image_result'].some(key => Array.isArray(result[key]))) {
    result = nested as Record<string, unknown>
  }
  const data = Array.isArray(result.data) ? result.data : Array.isArray(result.artifacts) ? result.artifacts : Array.isArray(result.images) ? result.images : Array.isArray(result.outputs) ? result.outputs : Array.isArray(result.image_result) ? result.image_result : undefined
  if (!data) throw new Error('服务未返回有效的图片结果。')
  const rawFormat = typeof result.output_format === 'string' ? result.output_format.trim().toLowerCase() : ''
  const envelopeMime = rawFormat === 'svg' ? 'image/svg+xml' : rawFormat === 'gif' ? 'image/gif' : rawFormat === 'jpeg' || rawFormat === 'jpg' ? 'image/jpeg' : rawFormat === 'webp' ? 'image/webp' : rawFormat === 'png' ? 'image/png' : undefined
  return data.map(item => {
    const entry = responseObject(item)
    const image = entry.image && typeof entry.image === 'object' && !Array.isArray(entry.image) ? entry.image as Record<string, unknown> : entry
    const width = typeof image.width === 'number' ? image.width : undefined
    const height = typeof image.height === 'number' ? image.height : undefined
    const base64 = typeof image.b64_json === 'string' ? image.b64_json : typeof image.base64 === 'string' ? image.base64 : typeof image.data === 'string' && typeof image.mime_type === 'string' ? image.data : undefined
    return { ...(typeof image.id === 'string' ? { id: image.id } : {}), ...(typeof image.url === 'string' ? { url: image.url } : {}), ...(width !== undefined ? { width } : {}), ...(height !== undefined ? { height } : {}), ...(base64 ? base64Artifact(base64, image.media_type ?? image.mime_type ?? envelopeMime) : {}) }
  })
}
