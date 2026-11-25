import { Check, ChevronDown, CircleAlert, Info, X } from 'lucide-react'
import { createContext, useCallback, useContext, useEffect, useId, useLayoutEffect, useRef, useState, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import { IconButton } from './primitives'

type ToastNotice = { message: string; tone?: 'success' | 'error' | 'info' }
type ToastEntry = ToastNotice & { id: number }
const ToastContext = createContext<((notice: ToastNotice) => void) | null>(null)

export function useToast() {
  const notify = useContext(ToastContext)
  if (!notify) throw new Error('useToast must be used within ToastProvider')
  return notify
}

export function ToastProvider({ children }: { children: ReactNode }) {
  const [entries, setEntries] = useState<ToastEntry[]>([])
  const sequence = useRef(0)
  const notify = useCallback((notice: ToastNotice) => {
    if (!notice.message.trim()) return
    const entry = { ...notice, id: ++sequence.current }
    setEntries(current => [entry, ...current])
  }, [])
  const remove = useCallback((id: number) => setEntries(current => current.filter(entry => entry.id !== id)), [])
  return <ToastContext.Provider value={notify}>{children}<ToastViewport entries={entries} remove={remove} /></ToastContext.Provider>
}

function ToastViewport({ entries, remove }: { entries: ToastEntry[]; remove: (id: number) => void }) {
  const [expanded, setExpanded] = useState(false)
  const [hovered, setHovered] = useState(false)
  const [focused, setFocused] = useState(false)
  const [documentHidden, setDocumentHidden] = useState(document.hidden)
  const [heights, setHeights] = useState<Record<number, number>>({})
  const pinned = useRef(false)
  const toggle = useRef<HTMLButtonElement>(null)
  const region = useRef<HTMLElement>(null)
  const listId = useId()
  const measure = useCallback((id: number, height: number) => {
    setHeights(current => current[id] === height ? current : { ...current, [id]: height })
  }, [])
  const dismiss = useCallback((id: number) => {
    // Keep keyboard focus inside the notification group when its button disappears.
    if (region.current?.querySelector(`[data-toast-id="${id}"]`)?.contains(document.activeElement)) {
      const next = region.current.querySelector<HTMLButtonElement>(`[data-toast-id]:not([data-toast-id="${id}"]):not([inert]) button`)
      if (next) next.focus()
      else toggle.current?.focus()
    }
    remove(id)
    setHeights(current => { const next = { ...current }; delete next[id]; return next })
  }, [remove])
  useEffect(() => {
    const onVisibilityChange = () => setDocumentHidden(document.hidden)
    document.addEventListener('visibilitychange', onVisibilityChange)
    return () => document.removeEventListener('visibilitychange', onVisibilityChange)
  }, [])
  useEffect(() => {
    if (entries.length < 2) { setExpanded(false); pinned.current = false }
    if (!entries.length) { setHovered(false); setFocused(false) }
  }, [entries.length])
  if (!entries.length) return null
  const isExpanded = expanded && entries.length > 1
  const frontHeight = heights[entries[0].id] ?? 50
  let offset = 0
  const positions = entries.map(entry => {
    const top = offset
    offset += (heights[entry.id] ?? 50) + 10
    return top
  })
  const stackHeight = isExpanded ? offset - 10 : frontHeight + Math.min(entries.length - 1, 2) * 8
  return createPortal(<section ref={region} className="m2-toast-region" data-toast-viewport="" aria-label="操作提示" data-expanded={isExpanded}
    onPointerEnter={event => { if (event.pointerType === 'mouse') { setHovered(true); setExpanded(true) } }}
    onPointerLeave={event => { if (event.pointerType === 'mouse') { setHovered(false); if (!pinned.current && !event.currentTarget.contains(document.activeElement)) setExpanded(false) } }}
    onFocusCapture={event => { setFocused(true); if (event.target !== toggle.current) setExpanded(true) }}
    onBlurCapture={event => { if (!event.currentTarget.contains(event.relatedTarget)) { setFocused(false); if (!hovered && !pinned.current) setExpanded(false) } }}
    onKeyDown={event => { if (event.key === 'Escape' && isExpanded) { event.preventDefault(); event.stopPropagation(); pinned.current = false; setExpanded(false); toggle.current?.focus() } }}>
    <div className="m2-toast-scroll"><ol id={listId} className="m2-toast-stack" style={{ height: stackHeight }}>
      {entries.map((entry, index) => <li key={entry.id} className="m2-toast-item" data-toast-id={entry.id} inert={!isExpanded && index > 0} aria-hidden={!isExpanded && index > 0 ? true : undefined}
        style={{ zIndex: entries.length - index, transform: `translateY(${isExpanded ? positions[index] : Math.min(index, 2) * 8}px) scale(${isExpanded ? 1 : 1 - Math.min(index, 2) * .04})`, opacity: isExpanded || index < 3 ? 1 : 0 }}>
        <ToastCard entry={entry} active={index === 0} paused={isExpanded || hovered || focused || documentHidden} stacked={!isExpanded && index > 0} frontHeight={frontHeight} measure={measure} dismiss={dismiss} />
      </li>)}
    </ol></div>
    {entries.length > 1 && <button ref={toggle} type="button" className="m2-toast-toggle" aria-expanded={isExpanded} aria-controls={listId} aria-label={`${isExpanded ? '收起' : '展开'} ${entries.length} 条提示`}
      onClick={() => { pinned.current = !isExpanded; setExpanded(!isExpanded) }}><span>{entries.length} 条提示</span><ChevronDown size={13} aria-hidden="true" /></button>}
  </section>, document.body)
}

function ToastCard({ entry, active, paused, stacked, frontHeight, measure, dismiss }: {
  entry: ToastEntry; active: boolean; paused: boolean; stacked: boolean; frontHeight: number
  measure: (id: number, height: number) => void; dismiss: (id: number) => void
}) {
  const { id, message, tone = 'success' } = entry
  const [closing, setClosing] = useState(false)
  const content = useRef<HTMLDivElement>(null)
  const remaining = useRef(tone === 'error' ? 6500 : tone === 'info' ? 4500 : 3200)
  useLayoutEffect(() => {
    const element = content.current!
    const update = () => measure(id, element.offsetHeight)
    update()
    const observer = new ResizeObserver(update)
    observer.observe(element)
    return () => observer.disconnect()
  }, [id, measure])
  useEffect(() => {
    // Only time the readable front card. Queued cards retain their remaining time.
    if (!active || paused || closing) return
    const started = performance.now()
    const timer = window.setTimeout(() => setClosing(true), remaining.current)
    return () => { window.clearTimeout(timer); remaining.current = Math.max(0, remaining.current - (performance.now() - started)) }
  }, [active, paused, closing])
  useEffect(() => {
    if (!closing) return
    const timer = window.setTimeout(() => dismiss(id), 160)
    return () => window.clearTimeout(timer)
  }, [closing, dismiss, id])
  return <div className={`m2-toast m2-toast-${tone}`} data-state={closing ? 'closed' : 'open'} data-stacked={stacked} style={stacked ? { height: frontHeight } : undefined} role={tone === 'error' ? 'alert' : 'status'} aria-live={tone === 'error' ? 'assertive' : 'polite'} aria-atomic="true">
    <div ref={content} className="m2-toast-content"><span className="m2-toast-icon" aria-hidden="true">{tone === 'success' ? <Check size={16} strokeWidth={2.5} /> : tone === 'error' ? <CircleAlert size={18} /> : <Info size={18} />}</span><span className="m2-toast-message">{message}</span><IconButton label="关闭提示" onClick={() => setClosing(true)}><X size={15} /></IconButton></div>
  </div>
}
