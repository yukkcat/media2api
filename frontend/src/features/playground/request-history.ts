// Read-only migration of the previous request-only localStorage record.
// New records are kept together with image results in run-history.ts.
import type { RequestSnapshot, ResponseSnapshot } from './request'

export type SavedRequestPreview = {
  request: RequestSnapshot
  response: ResponseSnapshot | null
  protocol: string
  protocolLabel: string
}

const maxRecordBytes = 256 * 1024
const isRecord = (value: unknown): value is Record<string, unknown> => !!value && typeof value === 'object' && !Array.isArray(value)

export function requestHistoryKey(tenantID: string | undefined, clientKeyID: string) {
  return `media2api.playground.request.v1:${encodeURIComponent(tenantID || 'local')}:${encodeURIComponent(clientKeyID || 'manual')}`
}

function readRequestSnapshot(value: unknown): value is RequestSnapshot {
  if (!isRecord(value)) return false
  return (value.method === 'GET' || value.method === 'POST') &&
    typeof value.url === 'string' && typeof value.path === 'string' &&
    isRecord(value.headers) && Object.values(value.headers).every(item => typeof item === 'string') &&
    typeof value.body === 'string' && ['none', 'json', 'multipart'].includes(String(value.encoding))
}

function readResponseSnapshot(value: unknown): value is ResponseSnapshot | null {
  if (value === null) return true
  if (!isRecord(value)) return false
  return (value.method === 'GET' || value.method === 'POST') && typeof value.path === 'string' &&
    typeof value.status === 'number' && Number.isInteger(value.status) &&
    isRecord(value.headers) && Object.values(value.headers).every(item => typeof item === 'string') &&
    typeof value.body === 'string' && typeof value.truncated === 'boolean' && typeof value.mediaOmitted === 'boolean'
}

function isSavedPreview(value: unknown): value is SavedRequestPreview {
  if (!isRecord(value)) return false
  return readRequestSnapshot(value.request) && readResponseSnapshot(value.response) &&
    typeof value.protocol === 'string' && value.protocol.length <= 128 &&
    typeof value.protocolLabel === 'string' && value.protocolLabel.length <= 128
}

export function readRequestPreview(key: string): SavedRequestPreview | null {
  try {
    const value = localStorage.getItem(key)
    if (!value || value.length > maxRecordBytes) return null
    const parsed: unknown = JSON.parse(value)
    if (!isSavedPreview(parsed)) return null
    return parsed
  } catch {
    return null
  }
}

export function clearRequestPreview(key: string) {
  try { localStorage.removeItem(key) } catch { /* Browser storage is optional. */ }
}
