import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { clearPlaygroundDraft, emptyPlaygroundDraft, playgroundDraftKey, readPlaygroundDraft, readPlaygroundSelection, rememberPlaygroundSelection, writePlaygroundDraft } from '../src/features/playground/draft'

let storage: Map<string, string>
beforeEach(() => {
  storage = new Map()
  vi.stubGlobal('localStorage', { getItem: (key: string) => storage.get(key) ?? null, setItem: (key: string, value: string) => storage.set(key, value), removeItem: (key: string) => storage.delete(key) })
})
afterEach(() => vi.unstubAllGlobals())

describe('playground local drafts', () => {
  it('keeps tenant and Key drafts separate and clears only the chosen draft', () => {
    const first = playgroundDraftKey('tenant-a', 'key-a')
    const second = playgroundDraftKey('tenant-a', 'key-b')
    const otherTenant = playgroundDraftKey('tenant-b', 'key-a')
    for (const [key, prompt] of [[first, 'first prompt'], [second, 'second prompt'], [otherTenant, 'other tenant']]) {
      expect(writePlaygroundDraft(key, { ...emptyPlaygroundDraft(true), prompt })).toBe(true)
    }
    rememberPlaygroundSelection('tenant-a', 'key-b')
    rememberPlaygroundSelection('tenant-b', 'key-a')
    expect(readPlaygroundSelection('tenant-a')).toBe('key-b')
    clearPlaygroundDraft(first)
    expect(readPlaygroundDraft(first)).toBeNull()
    expect(readPlaygroundDraft(second)?.prompt).toBe('second prompt')
    expect(readPlaygroundDraft(otherTenant)?.prompt).toBe('other tenant')
    expect(readPlaygroundSelection('tenant-b')).toBe('key-a')
  })

  it('roundtrips incomplete inputs and protocol parameters without runtime secrets', () => {
    const key = playgroundDraftKey('tenant', 'key')
    const draft = { ...emptyPlaygroundDraft(true), protocol: 'OPENAI', model: 'model', prompt: 'unfinished prompt', count: '', fieldsByScope: { '["OPENAI","model"]': { size: '2048x', quality: 'high' } }, apiKey: 'secret-client-key', busy: true }
    expect(writePlaygroundDraft(key, draft)).toBe(true)
    expect(readPlaygroundDraft(key)).toMatchObject({ count: '', prompt: draft.prompt, fieldsByScope: draft.fieldsByScope })
    expect(storage.get(key)).not.toContain('secret-client-key')
    expect(readPlaygroundDraft(key)).not.toHaveProperty('busy')
  })

  it.each(['{', 'null', '{"version":2,"draft":{}}', '{"version":1,"draft":{"prompt":1}}'])('ignores corrupt or incompatible storage: %s', raw => {
    storage.set('draft', raw)
    expect(readPlaygroundDraft('draft')).toBeNull()
  })

  it('handles quota and blocked storage without throwing or losing the previous draft', () => {
    const draft = emptyPlaygroundDraft(true)
    expect(writePlaygroundDraft('draft', draft)).toBe(true)
    expect(writePlaygroundDraft('draft', { ...draft, prompt: 'x'.repeat(300 * 1024) })).toBe(false)
    expect(readPlaygroundDraft('draft')?.prompt).toBe('')
    vi.stubGlobal('localStorage', { getItem() { throw new Error('blocked') }, setItem() { throw new Error('quota') }, removeItem() { throw new Error('blocked') } })
    expect(readPlaygroundDraft('draft')).toBeNull()
    expect(writePlaygroundDraft('draft', draft)).toBe(false)
    expect(() => clearPlaygroundDraft('draft')).not.toThrow()
    expect(() => rememberPlaygroundSelection('tenant', 'key')).not.toThrow()
  })
})
