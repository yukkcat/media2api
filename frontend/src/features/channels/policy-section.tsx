import { useId, type ReactNode } from 'react'

/** A settings group: heading outside, related controls on one quiet surface. */
export function PolicySection({ title, description, action, children }: { title: string; description?: string; action?: ReactNode; children: ReactNode }) {
  const titleID = useId()
  return <section className="m2-policy-group" aria-labelledby={titleID}>
    <div className="m2-policy-section-header">
      <div className="m2-policy-section-intro">
        <h3 id={titleID} className="m2-policy-section-heading">{title}</h3>
        {description && <p className="m2-rules-help">{description}</p>}
      </div>
      {action}
    </div>
    <div className="m2-policy-group-body">{children}</div>
  </section>
}
