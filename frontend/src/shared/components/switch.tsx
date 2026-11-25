import { LoaderCircle } from 'lucide-react'
import './switch.css'

export function Switch({ checked, label, onChange, disabled = false, busy = false, 'aria-describedby': describedBy }: { checked: boolean; label: string; onChange: (checked: boolean) => void; disabled?: boolean; busy?: boolean; 'aria-describedby'?: string }) {
  return <button type="button" role="switch" aria-checked={checked} aria-label={label} aria-describedby={describedBy} aria-busy={busy || undefined} disabled={disabled || busy} className={`m2-control-switch ${checked ? 'is-active' : ''}`} onClick={() => onChange(!checked)}>
    <span className="m2-control-switch-track"><span className="m2-control-switch-thumb">{busy && <LoaderCircle size={11} className="m2-spin" />}</span></span>
  </button>
}
