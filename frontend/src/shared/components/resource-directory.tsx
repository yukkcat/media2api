import type { ComponentProps, FormEvent, ReactNode, Ref } from 'react'
import { CursorPagination } from './feedback'
import { Select } from './primitives'
import { ConsolePage } from './console-page'
import { PageHeader } from './structure'
import './resource-directory.css'

/** The existing directory layout, with one results region for every data state. */
export function ResourceDirectoryPage({ title, label, className = '', actions, toolbar, footer, children, overlays, resultsRef }: {
  title: string
  label: string
  className?: string
  actions?: ReactNode
  toolbar?: ReactNode
  footer?: ReactNode
  children: ReactNode
  overlays?: ReactNode
  resultsRef?: Ref<HTMLDivElement>
}) {
  return <ConsolePage className={`m2-resource-viewport-page ${className}`.trim()} layout="viewport">
    <div className="m2-resource-list-workspace">
      <PageHeader title={title} actions={actions} />
      <div className="m2-resource-browser">
        <ResourceDirectory label={label} className="m2-resource-directory-viewport" footerClassName="m2-resource-footer" footer={footer}>
          {toolbar}
          <div className="m2-resource-results" ref={resultsRef}>{children}</div>
        </ResourceDirectory>
      </div>
    </div>
    {overlays}
  </ConsolePage>
}

/** Shared responsive card layout; switching views remains an explicit user action. */
export function ResourceCardGrid({ children, className = '', label }: { children: ReactNode; className?: string; label?: string }) {
  return <ul className={`m2-resource-card-grid ${className}`.trim()} aria-label={label}>{children}</ul>
}

/** Common card surface for every resource directory. */
export function ResourceCard({ children, className = '', ...props }: ComponentProps<'li'>) {
  return <li {...props} className={`m2-resource-card${className ? ` ${className}` : ''}`}>{children}</li>
}

/**
 * Shared content layout for a directory footer.  The directory owns the
 * separator and outer padding; this component owns the single alignment rule
 * for summaries and pagination/actions so pages do not invent nested footer
 * wrappers with different gaps.
 */
export function ResourceDirectoryFooter({ summary, children, className = '' }: { summary?: ReactNode; children?: ReactNode; className?: string }) {
  return <div className={`m2-resource-directory-footer-content${className ? ` ${className}` : ''}`}>
    {children && <div className="m2-resource-directory-footer-actions">{children}</div>}
    {summary && <span className="m2-resource-directory-footer-summary" aria-live="polite">{summary}</span>}
  </div>
}

/** Shared cursor pagination footer used by resource directories with bounded pages. */
export function ResourceDirectoryPaginationFooter({ pageSize, summary, totalPages, canGoPrevious, canGoNext, loading, jumpPageInput, jumpStatus, onPageSizeChange, onJumpPageInputChange, onJumpPage, onPrevious, onNext }: {
  pageSize: number; summary: string; totalPages?: number
  canGoPrevious: boolean; canGoNext: boolean; loading: boolean; jumpPageInput: string; jumpStatus: string
  onPageSizeChange: (size: number) => void; onJumpPageInputChange: (value: string) => void
  onJumpPage: (event: FormEvent<HTMLFormElement>) => void; onPrevious: () => void; onNext: () => void
}) {
  return <ResourceDirectoryFooter summary={summary}>
    <div className="m2-resource-pagination-controls">
      <Select aria-label="每页显示条数" disabled={loading} value={String(pageSize)} onValueChange={value => onPageSizeChange(Number(value))} options={[10, 20, 50, 100].map(size => ({ value: String(size), label: String(size) }))} />
      <CursorPagination canGoPrevious={canGoPrevious} canGoNext={canGoNext} loading={loading} onPrevious={onPrevious} onNext={onNext}>
        <form className="m2-resource-page-jump" onSubmit={onJumpPage} aria-label="页码跳转">
          <input className="m2-input" type="number" min={1} max={totalPages} step={1} value={jumpPageInput} onChange={event => onJumpPageInputChange(event.target.value)} onFocus={event => event.target.select()} disabled={loading} aria-label="跳转到第几页" title="输入页码，按 Enter 跳转" />
          {totalPages !== undefined && <span aria-label={`共 ${totalPages} 页`}>/ {totalPages}</span>}
        </form>
      </CursorPagination>
    </div>
    {jumpStatus && <span className="m2-resource-page-jump-status" role="status">{jumpStatus}</span>}
  </ResourceDirectoryFooter>
}

/** Shared surface for resource filters, results and their footer. */
export function ResourceDirectory({ label, children, footer, footerClassName = '', className = '' }: { label: string; children: ReactNode; footer?: ReactNode; footerClassName?: string; className?: string }) {
  return <section className={`m2-resource-directory ${className}`.trim()} aria-label={label}>
    {children}
    {footer && <footer className={`m2-resource-directory-footer ${footerClassName}`.trim()}>{footer}</footer>}
  </section>
}
