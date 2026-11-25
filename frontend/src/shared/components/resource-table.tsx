import type { ReactNode } from 'react'
import { DataTable } from './structure'
import './resource-table.css'

export type ResourceTableHeaderCell = {
  key: string
  label?: ReactNode
  className?: string
  ariaLabel?: string
}

/**
 * Shared resource table header. Keeping the row/cell structure here makes
 * every directory use the same header height, typography, and accessible
 * labels while still allowing a page to provide its own columns.
 */
export function ResourceTableHeader({ cells, className = '' }: { cells: ResourceTableHeaderCell[]; className?: string }) {
  return <thead className={`m2-resource-table-header${className ? ` ${className}` : ''}`}><tr>{cells.map(cell => <th key={cell.key} className={cell.className} aria-label={cell.ariaLabel}>{cell.label}</th>)}</tr></thead>
}

/** A named table surface used by every resource directory. */
export function ResourceTable({ children, empty, footer, className = '', label = '资源列表', surface = 'card' }: { children: ReactNode; empty?: ReactNode; footer?: ReactNode; className?: string; label?: string; surface?: 'card' | 'flat' }) {
  const surfaceClass = surface === 'flat' ? ' m2-resource-table--flat' : ' m2-card'
  const emptyClass = empty ? ' has-empty' : ''
  return <div className={`m2-resource-table m2-table-card${surfaceClass}${emptyClass}${className ? ` ${className}` : ''}`.trim()} aria-label={label}><DataTable label={label}>{children}</DataTable>{empty && <div className="m2-resource-table-empty">{empty}</div>}{footer && <div className="m2-resource-table-footer">{footer}</div>}</div>
}

export function ResourceTableEmpty({ children }: { children: ReactNode }) {
  return <div className="m2-resource-table-empty">{children}</div>
}
