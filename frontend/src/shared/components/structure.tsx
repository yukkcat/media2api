import { createContext, useCallback, useContext, useEffect, useRef, useState, type FormEvent, type FormEventHandler, type ReactNode } from 'react'
import * as Dialog from '@radix-ui/react-dialog'
import { CircleAlert, ChevronRight, X } from 'lucide-react'
import { Button, Card, IconButton } from './primitives'
import { Pagination } from './feedback'
import { DialogMenuEscapeContext, type RegisterDialogMenuEscape } from './dialog-menu-escape'
import './sheet.css'

export function PageHeader({ title, description, actions, children }: { eyebrow?: string; title: string; description?: string; actions?: ReactNode; children?: ReactNode }) {
  return <header className="m2-page-header">
    <div className="m2-page-heading"><h1>{title}</h1>{description && <p>{description}</p>}</div>
    {(actions || children) && <div className="m2-page-actions">{actions}{children}</div>}
  </header>
}

export function SectionHeading({ title, description, action }: { title: string; description?: string; action?: ReactNode }) {
  return <div className="m2-section-heading"><div><h2>{title}</h2>{description && <p>{description}</p>}</div>{action}</div>
}

export function FormSection({ title, description, action, children, className = '', bodyClassName = '' }: { title: ReactNode; description?: ReactNode; action?: ReactNode; children: ReactNode; className?: string; bodyClassName?: string }) {
  return <section className={`m2-form-section${className ? ` ${className}` : ''}`}>
    <div className="m2-form-section-header">
      <div className="m2-form-section-intro"><h3>{title}</h3>{description && <p>{description}</p>}</div>
      {action && <div className="m2-form-section-action">{action}</div>}
    </div>
    <div className={`m2-form-section-body${bodyClassName ? ` ${bodyClassName}` : ''}`}>{children}</div>
  </section>
}

export type MetricItem = { label: string; value: string | number; hint?: string; tone?: 'default' | 'positive' | 'accent' }

/**
 * A single, shared summary strip for resource pages. Keeping the metric
 * grammar here prevents each page from inventing a different dashboard card.
 */
export function MetricStrip({ items, className = '' }: { items: MetricItem[]; className?: string }) {
  return <div className={`m2-metric-strip ${className}`.trim()}>{items.map((item, index) => <div className={`m2-metric m2-metric-${item.tone ?? 'default'}`} key={`${item.label}-${index}`}><span>{item.label}</span><strong>{item.value}</strong>{item.hint && <small>{item.hint}</small>}</div>)}</div>
}

export function StatCard({ label, value, hint, accent = 'neutral', icon }: { label: string; value: string | number; hint?: string; accent?: 'neutral' | 'dark' | 'soft'; icon?: ReactNode }) {
  return <Card className={`m2-stat-card m2-stat-${accent}`}><div className="m2-stat-top"><span>{label}</span>{icon && <span className="m2-stat-icon">{icon}</span>}</div><strong>{value}</strong>{hint && <small>{hint}</small>}</Card>
}

export function Toolbar({ children, className = '' }: { children: ReactNode; className?: string }) { return <div className={`m2-toolbar${className ? ` ${className}` : ''}`}>{children}</div> }

export function DataTable({ children, className = '', label }: { children: ReactNode; className?: string; label?: string }) { return <div className={`m2-table-wrap ${className}`.trim()}><table className="m2-table" aria-label={label}>{children}</table></div> }

type DialogSurfaceProps = { open: boolean; title: string; description?: string; onClose: () => void; children: ReactNode; footer?: ReactNode; headerActions?: ReactNode; width?: string; busy?: boolean; dirty?: boolean; closeLabel?: string; placement?: 'center' | 'right'; layer?: 'default' | 'above-sheet'; className?: string; overlayClassName?: string }
export const managementSheetWidth = 'min(720px, 100vw)'
const DialogCloseContext = createContext<(() => void) | null>(null)
function DialogSurface({ open, title, description, onClose, children, footer, headerActions, width = '520px', busy = false, dirty = false, closeLabel, placement = 'center', layer = 'default', className = '', overlayClassName = '' }: DialogSurfaceProps) {
  const [discard, setDiscard] = useState(false)
  const trigger = useRef<HTMLElement | null>(null)
  const escapeMenu = useRef<(() => void) | null>(null)
  const registerEscapeMenu = useCallback<RegisterDialogMenuEscape>(closeMenu => {
    escapeMenu.current = closeMenu
    return () => { if (escapeMenu.current === closeMenu) escapeMenu.current = null }
  }, [])
  const layerClass = layer === 'above-sheet' ? ' m2-dialog-above-sheet' : ''
  useEffect(() => { if (!open || !dirty) setDiscard(false) }, [open, dirty])
  function close() { if (busy) return; if (dirty) setDiscard(true); else onClose() }
  return <Dialog.Root open={open} onOpenChange={value => { if (!value) close() }}>
    <Dialog.Portal>
      <Dialog.Overlay className={`m2-dialog-overlay${layerClass}${overlayClassName ? ` ${overlayClassName}` : ''}`} />
      <Dialog.Content className={`m2-modal${placement === 'right' ? ' m2-sheet' : ''}${layerClass}${className ? ` ${className}` : ''}`} style={{ '--drawer-width': width } as React.CSSProperties} aria-busy={busy || undefined} onOpenAutoFocus={() => { trigger.current = document.activeElement instanceof HTMLElement ? document.activeElement : null }} onCloseAutoFocus={event => { event.preventDefault(); if (trigger.current?.isConnected) trigger.current.focus() }} onPointerDownOutside={event => { if (busy) event.preventDefault() }}
        onEscapeKeyDown={event => {
          // A pointer-opened menu keeps focus on its trigger, while its content
          // is portalled outside this dialog. Let the menu consume Escape first.
          if (busy) event.preventDefault()
          else if (escapeMenu.current) { escapeMenu.current(); event.preventDefault() }
        }} onInteractOutside={event => {
          // Toasts are portalled outside the dialog; interacting with them must not dismiss it.
          const target = event.detail.originalEvent.target
          if (target instanceof Element && target.closest('[data-toast-viewport]')) event.preventDefault()
        }}>
        <div className="m2-modal-head"><div><Dialog.Title>{title}</Dialog.Title>{description ? <Dialog.Description>{description}</Dialog.Description> : <Dialog.Description className="sr-only">{title}</Dialog.Description>}</div><div className="m2-modal-head-actions">{headerActions}<IconButton label={closeLabel ?? '关闭'} onClick={close} disabled={busy}><X size={18} /></IconButton></div></div>
        <DialogMenuEscapeContext.Provider value={registerEscapeMenu}>
          <DialogCloseContext.Provider value={close}>
            <div className="m2-modal-body">{children}</div>
            {footer && <div className="m2-modal-foot">{footer}</div>}
          </DialogCloseContext.Provider>
        </DialogMenuEscapeContext.Provider>
        <ConfirmDialog open={open && dirty && discard} title="放弃未保存的内容？" description="关闭后，本次填写的内容不会保存。" cancelLabel="继续填写" confirmLabel="放弃更改" danger onClose={() => setDiscard(false)} onConfirm={() => { setDiscard(false); onClose() }} />
      </Dialog.Content>
    </Dialog.Portal>
  </Dialog.Root>
}

/** Shared form dialog; retained export name avoids duplicating feature form logic. */
export function Drawer(props: DialogSurfaceProps) { return <DialogSurface {...props} /> }
export function Modal(props: DialogSurfaceProps) { return <DialogSurface {...props} /> }
export function Sheet(props: Omit<DialogSurfaceProps, 'placement'>) { return <DialogSurface {...props} width={props.width ?? managementSheetWidth} placement="right" /> }

export function ConfirmDialog({ open, title, description, confirmLabel, cancelLabel = '取消', danger = false, onClose, onConfirm, children }: { open: boolean; title: string; description?: string; confirmLabel: string; cancelLabel?: string; danger?: boolean; onClose: () => void; onConfirm: () => void; children?: ReactNode }) {
  const cancel = useRef<HTMLButtonElement>(null)
  const trigger = useRef<HTMLElement | null>(null)
  return <Dialog.Root open={open} onOpenChange={value => { if (!value) onClose() }}>
    <Dialog.Portal>
      <Dialog.Overlay className="m2-dialog-overlay m2-confirm-overlay" />
      <Dialog.Content role="alertdialog" className="m2-modal m2-confirm-dialog" onOpenAutoFocus={event => { event.preventDefault(); trigger.current = document.activeElement instanceof HTMLElement ? document.activeElement : null; cancel.current?.focus() }} onCloseAutoFocus={event => { event.preventDefault(); if (trigger.current?.isConnected) trigger.current.focus() }} onPointerDownOutside={event => event.preventDefault()} onInteractOutside={event => event.preventDefault()}>
        <div className="m2-confirm-body">
          <span className={`m2-confirm-icon${danger ? ' is-warning' : ''}`} aria-hidden="true"><CircleAlert size={21} /></span>
          <div className="m2-confirm-copy"><Dialog.Title>{title}</Dialog.Title><Dialog.Description className={description ? undefined : 'sr-only'}>{description ?? title}</Dialog.Description>{children}</div>
        </div>
        <div className="m2-dialog-actions"><Button ref={cancel} variant="secondary" onClick={onClose}>{cancelLabel}</Button><Button variant={danger ? 'danger' : 'primary'} onClick={onConfirm}>{confirmLabel}</Button></div>
      </Dialog.Content>
    </Dialog.Portal>
  </Dialog.Root>
}

export function DetailRow({ label, value, mono = false }: { label: string; value: ReactNode; mono?: boolean }) { return <div className="m2-detail-row"><span>{label}</span><strong className={mono ? 'is-mono' : ''}>{value}</strong></div> }

export function FormActions({ onCancel, submitLabel, loading = false, disabled = false, closeMode = 'surface', form, size = 'md' }: { onCancel: () => void; submitLabel: string; loading?: boolean; disabled?: boolean; closeMode?: 'surface' | 'local'; form?: string; size?: 'sm' | 'md' }) {
  const requestClose = useContext(DialogCloseContext)
  return <div className="m2-form-actions"><Button size={size} variant="quiet" type="button" onClick={closeMode === 'local' ? onCancel : requestClose ?? onCancel} disabled={loading}>取消</Button><Button size={size} variant="primary" type="submit" form={form} disabled={disabled || loading}>{loading && <span className="m2-button-spinner" aria-hidden="true" />}{loading ? '保存中…' : submitLabel}</Button></div>
}

export function FormSheetFooter({ onCancel, submitLabel, loading = false, disabled = false, form, status, onSubmit }: { onCancel: () => void; submitLabel: string; loading?: boolean; disabled?: boolean; form?: string; status?: ReactNode; onSubmit?: FormEventHandler<HTMLFormElement> }) {
  const content = <>{status !== undefined && <span role="status">{status}</span>}<FormActions size="sm" form={form} onCancel={onCancel} submitLabel={submitLabel} loading={loading} disabled={disabled} /></>
  return onSubmit ? <form id={form} className="m2-form-sheet-footer" onSubmit={onSubmit}>{content}</form> : <div className="m2-form-sheet-footer">{content}</div>
}

export function preventSubmit(handler: () => void) { return (event: FormEvent<HTMLFormElement>) => { event.preventDefault(); handler() } }

export function Breadcrumbs({ items }: { items: { label: string; onClick?: () => void }[] }) { return <nav className="m2-breadcrumbs" aria-label="面包屑">{items.map((item, index) => <span key={`${item.label}-${index}`}>{index > 0 && <ChevronRight size={13} />}{item.onClick ? <button type="button" onClick={item.onClick}>{item.label}</button> : item.label}</span>)}</nav> }

export { Pagination }
