/**
 * Generate a UUID for client-side draft identity. `randomUUID()` is limited to
 * secure contexts, while `getRandomValues()` also works on HTTP deployments.
 */
export function createUUID(): string {
  const cryptoAPI = globalThis.crypto
  if (typeof cryptoAPI?.randomUUID === 'function') return cryptoAPI.randomUUID()

  const bytes = new Uint8Array(16)
  if (typeof cryptoAPI?.getRandomValues !== 'function') throw new Error('浏览器不支持安全随机数，无法创建唯一 ID。')
  cryptoAPI.getRandomValues(bytes)
  bytes[6] = (bytes[6] & 0x0f) | 0x40
  bytes[8] = (bytes[8] & 0x3f) | 0x80

  const hex = Array.from(bytes, byte => byte.toString(16).padStart(2, '0')).join('')
  return `${hex.slice(0, 8)}-${hex.slice(8, 12)}-${hex.slice(12, 16)}-${hex.slice(16, 20)}-${hex.slice(20)}`
}
