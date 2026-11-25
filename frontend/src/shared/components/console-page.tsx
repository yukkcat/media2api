import type { ReactNode } from 'react'

/**
 * The stable page seam for the console.
 *
 * Feature modules own resource data and actions. This wrapper owns the
 * vertical rhythm between a page header, working surface and supporting
 * sections so every route reads as one product instead of a collection of
 * screens.
 */
export function ConsolePage({ children, className = '', layout = 'natural' }: { children: ReactNode; className?: string; layout?: 'natural' | 'viewport' }) {
  return <div className={`m2-console-page${layout === 'viewport' ? ' is-viewport-workspace' : ''} ${className}`.trim()}>{children}</div>
}

export function ConsoleSection({ children, className = '' }: { children: ReactNode; className?: string }) {
  return <section className={`m2-console-section ${className}`.trim()}>{children}</section>
}
