import { useCallback, useEffect, useState } from 'react'
import { clearPlaygroundDraft, emptyPlaygroundDraft, readPlaygroundDraft, writePlaygroundDraft, type PlaygroundDraft } from './draft'

// The page is keyed by tenant and client Key, so each mount owns one draft.
export function usePlaygroundDraft(storageKey: string, params: URLSearchParams, connected: boolean) {
  const [draft, setDraft] = useState(() => {
    const saved = readPlaygroundDraft(storageKey) ?? emptyPlaygroundDraft(connected)
    return { ...saved, protocol: params.get('protocol') ?? saved.protocol, model: params.get('model') ?? saved.model, channelID: params.get('channel_id') ?? saved.channelID }
  })
  const [storageFailed, setStorageFailed] = useState(false)
  const [resetVersion, setResetVersion] = useState(0)
  useEffect(() => { setStorageFailed(!writePlaygroundDraft(storageKey, draft)) }, [draft, storageKey])
  const updateDraft = useCallback((patch: Partial<PlaygroundDraft>) => setDraft(previous => ({ ...previous, ...patch })), [])
  function updateProtocolField(field: string, value: string) {
    setDraft(previous => {
      const scope = JSON.stringify([previous.protocol, previous.model])
      return { ...previous, fieldsByScope: { ...previous.fieldsByScope, [scope]: { ...previous.fieldsByScope[scope], [field]: value } } }
    })
  }
  function clearDraft() {
    clearPlaygroundDraft(storageKey)
    setDraft(emptyPlaygroundDraft(connected))
    setResetVersion(value => value + 1)
  }
  return { draft, updateDraft, updateProtocolField, clearDraft, resetVersion, storageFailed }
}
