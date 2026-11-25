import type { ReactNode } from 'react'

/**
 * The page-level layout primitives for the Media2API console.
 *
 * Features own data and actions; these components own the repeated directory
 * geometry so Channels, Models and Client Keys can share one visual rhythm.
 */
export function ResourceWorkspace({ children, className = '' }: { children: ReactNode; className?: string }) {
  return <div className={`m2-console-page m2-resource-workspace ${className}`.trim()}>{children}</div>
}

export function WorkspaceContext({ label, title, description, actions }: { label: string; title: string; description?: string; actions?: ReactNode }) {
  return <div className="m2-workspace-context"><div className="m2-workspace-context-copy"><span className="m2-context-label">{label}</span><strong>{title}</strong>{description && <p>{description}</p>}</div>{actions && <div className="m2-workspace-context-actions">{actions}</div>}</div>
}

export function SplitWorkspace({ aside, children, className = '' }: { aside: ReactNode; children: ReactNode; className?: string }) {
  return <div className={`m2-split-workspace ${className}`.trim()}><aside className="m2-split-workspace-aside">{aside}</aside><section className="m2-split-workspace-main">{children}</section></div>
}

export function WorkspaceListHead({ label, count, action }: { label: string; count?: ReactNode; action?: ReactNode }) {
  return <div className="m2-workspace-list-head"><div><span>{label}</span>{count !== undefined && <strong>{count}</strong>}</div>{action}</div>
}
