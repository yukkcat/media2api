import './hover-summary.css'

/** Consistent compact title-and-metrics content for HoverDetails. */
export function HoverSummary({ title, rows, note }: { title: string; rows: [string, string][]; note?: string }) {
  return <>
    <p className="m2-hover-summary-title">{title}</p>
    <dl className="m2-hover-summary-rows">{rows.map(([label, value]) => <div key={label}><dt>{label}</dt><dd>{value}</dd></div>)}</dl>
    {note && <p className="m2-hover-summary-note">{note}</p>}
  </>
}
