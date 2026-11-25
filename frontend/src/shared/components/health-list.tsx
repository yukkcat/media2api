import type { ReactNode } from 'react'

export type HealthTone = 'active' | 'warning' | 'disabled' | 'neutral'

export type HealthItem = {
  id: string
  label: string
  detail: string
  tone: HealthTone
  value?: ReactNode
}

/** Compact context rows; intentionally no fake latency or success metrics. */
export function HealthList({ title, description, items }: { title: string; description?: string; items: HealthItem[] }) {
  return <section className="m2-health-list-panel"><div className="m2-health-list-head"><div><h2>{title}</h2>{description && <p>{description}</p>}</div></div><div className="m2-health-list">{items.map(item => <div className="m2-health-item" key={item.id}><span className={`m2-health-dot is-${item.tone}`} aria-hidden="true" /><div><strong>{item.label}</strong><small>{item.detail}</small></div>{item.value !== undefined && <b>{item.value}</b>}</div>)}</div></section>
}
