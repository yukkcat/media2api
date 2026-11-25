import { createContext, useCallback, useContext, useEffect, useId, useLayoutEffect, useRef, useState, type ReactNode } from 'react'
import { FormSheetFooter, managementSheetWidth, Sheet } from '@/shared/ui'
import { ChannelSaveVersions, type ChannelSettingsTab, type PreparedChannelSave } from './draft-save'

type Surface = {
  title: string
  description?: string
  onClose: () => void
  busy?: boolean
  dirty?: boolean
  footer?: ReactNode
}
type Registration = Surface & { token: symbol }
const WorkspaceContext = createContext<((surface: Registration) => () => void) | null>(null)
type Draft = { tab: ChannelSettingsTab; dirty: boolean; busy: boolean; blocked?: boolean; prepare: () => PreparedChannelSave | null }
const DraftContext = createContext<((token: symbol, draft: Draft) => () => void) | null>(null)
const BusyContext = createContext(false)
const SaveContext = createContext<(() => Promise<void>) | null>(null)
export function useChannelBusy() { return useContext(BusyContext) }
export function useChannelSave() {
  const save = useContext(SaveContext)
  if (!save) throw new Error('Channel settings must be inside ChannelWorkspace')
  return save
}
const saveOrder: ChannelSettingsTab[] = ['models', 'connection', 'media', 'rules', 'responses']
const tabLabels: Record<ChannelSettingsTab, string> = { connection: '基本设置', models: '渠道模型', media: '媒体处理', rules: '请求规则', responses: '错误处理' }

/** One dialog owns focus, dismissal and discard protection for the whole channel. */
export function ChannelWorkspace({ open, children, onSelectTab, ...base }: Surface & { open: boolean; children: ReactNode; onSelectTab?: (tab: ChannelSettingsTab) => void }) {
  const [active, setActive] = useState<Registration | null>(null)
  const [drafts, setDrafts] = useState<Map<symbol, Draft>>(() => new Map())
  const [saving, setSaving] = useState(false)
  const [failure, setFailure] = useState('')
  const running = useRef(false)
  const mounted = useRef(true)
  const versions = useRef(new ChannelSaveVersions())
  const formID = useId()
  useEffect(() => { mounted.current = true; return () => { mounted.current = false } }, [])
  const registerDraft = useCallback((token: symbol, next: Draft) => {
    setDrafts(current => new Map(current).set(token, next))
    return () => setDrafts(current => { const result = new Map(current); if (result.get(token) === next) result.delete(token); return result })
  }, [])
  const register = useCallback((surface: Registration) => {
    setActive(surface)
    return () => setActive(current => current?.token === surface.token ? null : current)
  }, [])
  const busy = saving || !!base.busy || !!active?.busy || [...drafts.values()].some(draft => draft.busy)
  const dirty = !!base.dirty || !!active?.dirty || [...drafts.values()].some(draft => draft.dirty || draft.blocked)
  const pending = [...drafts.values()].filter(draft => draft.dirty || draft.blocked).sort((a, b) => saveOrder.indexOf(a.tab) - saveOrder.indexOf(b.tab))
  async function save() {
    if (running.current || busy || active || !pending.length) return
    running.current = true
    setFailure('')
    let current: Draft | undefined
    try {
      // Validate every tab before the first write, including hidden drafts.
      const steps: { draft: Draft; execute: PreparedChannelSave }[] = []
      for (const draft of pending) {
        current = draft
        const execute = draft.blocked ? null : draft.prepare()
        if (!execute) {
          setFailure(`请检查${tabLabels[draft.tab]}，修改内容已保留。`)
          onSelectTab?.(draft.tab)
          return
        }
        steps.push({ draft, execute })
      }
      setSaving(true)
      // APIs use optimistic versions, so never run these writes concurrently.
      for (const step of steps) {
        current = step.draft
        const confirmed = await step.execute(versions.current)
        if (!mounted.current) return
        if (!confirmed) {
          setFailure(`${tabLabels[current.tab]}尚未完成保存，请核对后重试。`)
          onSelectTab?.(current.tab)
          return
        }
      }
      base.onClose()
    } catch {
      if (mounted.current) {
        setFailure('未能完成保存，请检查当前设置。')
        if (current) onSelectTab?.(current.tab)
      }
    } finally {
      running.current = false
      if (mounted.current) setSaving(false)
    }
  }
  const footer = <FormSheetFooter form={formID} onSubmit={event => { event.preventDefault(); void save() }} onCancel={base.onClose} submitLabel="保存设置" loading={busy} disabled={!pending.length || pending.some(draft => draft.blocked)} status={failure || (pending.length ? '有未保存的修改' : '')} />
  return <WorkspaceContext.Provider value={register}>
    <DraftContext.Provider value={registerDraft}>
      <BusyContext.Provider value={busy}>
        <SaveContext.Provider value={save}>
          <Sheet
            open={open}
            {...base}
            {...(active ?? {})}
            dirty={dirty}
            footer={active ? active.footer : footer}
            busy={busy}
            width={managementSheetWidth}
            className="m2-form-sheet m2-channel-sheet"
          >{children}</Sheet>
        </SaveContext.Provider>
      </BusyContext.Provider>
    </DraftContext.Provider>
  </WorkspaceContext.Provider>
}

/** Tabs register their draft actions; the workspace owns the only save footer. */
export function ChannelDraft(draft: Draft) {
  const register = useContext(DraftContext)
  const token = useRef(Symbol())
  const latest = useRef(draft)
  latest.current = draft
  const { tab, dirty, busy, blocked } = draft
  useLayoutEffect(() => register?.(token.current, { tab, dirty, busy, blocked, prepare: () => latest.current.prepare() }), [register, tab, dirty, busy, blocked])
  return null
}

/** Editors replace the content of the channel drawer; they never stack dialogs. */
export function ChannelSurface({ open = true, children, width = managementSheetWidth, ...surface }: Surface & { open?: boolean; children: ReactNode; width?: string }) {
  const register = useContext(WorkspaceContext)
  const closeRef = useRef(surface.onClose)
  closeRef.current = surface.onClose
  const element = useRef<HTMLElement | null>(null)
  useLayoutEffect(() => {
    if (!register || !open) return
    return register({ token: Symbol(), title: surface.title, description: surface.description, busy: surface.busy, dirty: surface.dirty, footer: surface.footer, onClose: () => closeRef.current() })
  }, [register, open, surface.title, surface.description, surface.busy, surface.dirty, surface.footer])
  useEffect(() => {
    if (!open || !register) return
    const trigger = document.activeElement instanceof HTMLElement ? document.activeElement : null
    const timer = window.setTimeout(() => element.current?.focus(), 0)
    return () => { window.clearTimeout(timer); if (trigger?.isConnected) trigger.focus() }
  }, [open, register, surface.title])
  if (!register) return <Sheet open={open} {...surface} width={width} className="m2-form-sheet m2-channel-sheet">{children}</Sheet>
  if (!open) return null
  return <section ref={element} tabIndex={-1} className="m2-channel-editor" aria-label={surface.title} aria-busy={surface.busy || undefined}>{children}</section>
}
