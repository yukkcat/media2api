import { useId } from 'react'
import { TextInput } from '@/shared/ui'

export function ChannelConcurrencyField({ value, onChange, error }: { value: string; onChange: (value: string) => void; error?: string }) {
  const id = useId()
  return <div className="m2-field m2-channel-field-wide">
    <label className="m2-field-label" htmlFor={id}>渠道并发上限</label>
    <TextInput id={id} type="number" min={0} max={1000000} step={1} value={value} onChange={event => onChange(event.target.value)} aria-invalid={!!error} aria-describedby={`${id}-hint${error ? ` ${id}-error` : ''}`} />
    <small id={`${id}-hint`}>所有模型共用，0 表示不限制。</small>
    {error && <small id={`${id}-error`} className="m2-field-error" role="alert">{error}</small>}
  </div>
}
