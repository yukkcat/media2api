import type { Delivery } from './protocols'

export type PlaygroundDraft = {
  protocol: string
  model: string
  channelID: string
  prompt: string
  negativePrompt: string
  count: string
  delivery: Delivery
  lookupID: string
  fieldsByScope: Record<string, Record<string, string>>
}

const maxDraftBytes = 256 * 1024
const textFields = ['protocol', 'model', 'channelID', 'prompt', 'negativePrompt', 'count', 'lookupID'] as const
const isRecord = (value: unknown): value is Record<string, unknown> => !!value && typeof value === 'object' && !Array.isArray(value)
const scope = (tenantID?: string) => encodeURIComponent(tenantID || 'local')
const selectionKey = (tenantID?: string) => `media2api.playground.selection.v1:${scope(tenantID)}`

export function playgroundDraftKey(tenantID: string | undefined, clientKeyID: string) {
  return `media2api.playground.draft.v1:${scope(tenantID)}:${encodeURIComponent(clientKeyID || 'manual')}`
}

export function emptyPlaygroundDraft(connected: boolean): PlaygroundDraft {
  return { protocol: connected ? '' : 'UNIFIED_ASYNC', model: '', channelID: '', prompt: '', negativePrompt: '', count: '1', delivery: 'url', lookupID: '', fieldsByScope: {} }
}

function decodeDraft(value: unknown): PlaygroundDraft | null {
  if (!isRecord(value) || value.version !== 1 || !isRecord(value.draft)) return null
  const draft = value.draft
  if (textFields.some(field => typeof draft[field] !== 'string') || !['url', 'base64', 'metadata'].includes(String(draft.delivery)) || !isRecord(draft.fieldsByScope)) return null
  const fieldsByScope: PlaygroundDraft['fieldsByScope'] = {}
  for (const [key, fields] of Object.entries(draft.fieldsByScope)) {
    if (!isRecord(fields) || Object.values(fields).some(field => typeof field !== 'string')) return null
    Object.defineProperty(fieldsByScope, key, { value: Object.fromEntries(Object.entries(fields)), enumerable: true })
  }
  // Persist only form fields. Credentials and execution state never belong here.
  return {
    protocol: draft.protocol as string, model: draft.model as string, channelID: draft.channelID as string,
    prompt: draft.prompt as string, negativePrompt: draft.negativePrompt as string, count: draft.count as string,
    delivery: draft.delivery as Delivery, lookupID: draft.lookupID as string, fieldsByScope,
  }
}

export function readPlaygroundDraft(key: string): PlaygroundDraft | null {
  try {
    const raw = localStorage.getItem(key)
    return raw && raw.length <= maxDraftBytes ? decodeDraft(JSON.parse(raw)) : null
  } catch { return null }
}

export function writePlaygroundDraft(key: string, draft: PlaygroundDraft): boolean {
  try {
    const safe = decodeDraft({ version: 1, draft })
    if (!safe) return false
    const raw = JSON.stringify({ version: 1, draft: safe })
    if (raw.length > maxDraftBytes) return false
    localStorage.setItem(key, raw)
    return true
  } catch { return false }
}

export function clearPlaygroundDraft(key: string) {
  try { localStorage.removeItem(key) } catch { /* The form remains usable without browser storage. */ }
}

export function readPlaygroundSelection(tenantID?: string): string {
  try {
    const value = localStorage.getItem(selectionKey(tenantID))
    return value && value.length <= 128 ? value : ''
  } catch { return '' }
}

export function rememberPlaygroundSelection(tenantID: string | undefined, clientKeyID: string) {
  try {
    if (clientKeyID) localStorage.setItem(selectionKey(tenantID), clientKeyID)
    else localStorage.removeItem(selectionKey(tenantID))
  } catch { /* A blocked storage API must not block testing. */ }
}
