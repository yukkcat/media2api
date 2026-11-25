import { useId, useState } from 'react'
import { Select, TextInput, type SelectOption, type SelectOptionGroup } from './primitives'
import { controlError } from '@/shared/domain/plugin-documentation'
import type { DocControl } from '@/shared/domain/plugin-documentation-types'
import './protocol-parameter-control.css'

export function ProtocolParameterControl({ control, values, onChange, disabled = false }: {
  control: DocControl
  values: Record<string, string>
  onChange: (value: string) => void
  disabled?: boolean
}) {
  const id = useId()
  const value = values[control.id] ?? control.default
  const supportsDimensions = !!(control.dimensions || control.size_rules)
  const [custom, setCustom] = useState(() => supportsDimensions && !control.options.some(option => option.value === value))
  const [dimensions, setDimensions] = useState(() => value.includes('x') ? value.split('x') : ['1024', '1024'])
  const error = controlError(control, value)
  const isDisabled = disabled || control.disabled
  const options: (SelectOption | SelectOptionGroup)[] = []
  const groups = new Map<string, SelectOptionGroup>()
  for (const option of control.options) {
    const item = { value: option.value, label: control.depends_on ? control.option_labels?.[values[control.depends_on]]?.[option.value] ?? option.label : option.label }
    if (!option.group) options.push(item)
    else {
      let group = groups.get(option.group)
      if (!group) { group = { label: option.group, options: [] }; groups.set(option.group, group); options.push(group) }
      group.options.push(item)
    }
  }
  if (supportsDimensions && !control.options.some(option => option.value === 'custom')) options.push({ value: 'custom', label: '自定义宽高' })
  const sizeRules = control.size_rules
  const pixels = value.split('x').map(Number).reduce((a, b) => a * b, 1)
  const experimental = sizeRules?.experimental_above_pixels && pixels > sizeRules.experimental_above_pixels && !error
  function select(next: string) {
    const isCustomSize = supportsDimensions && next === 'custom'
    setCustom(isCustomSize)
    if (isCustomSize) onChange(dimensions.join('x'))
    else { if (next.includes('x')) setDimensions(next.split('x')); onChange(next) }
  }
  return <div className={'m2-plugin-control-group' + (custom ? ' m2-plugin-control-custom' : '')}>
    <label className="m2-plugin-control"><span>{control.label}</span><Select aria-label={control.label} value={custom ? 'custom' : value} onValueChange={select} disabled={isDisabled} options={options} /></label>
    {custom && <fieldset className="m2-plugin-custom-size" disabled={isDisabled}><legend className="sr-only">自定义尺寸</legend><div className="m2-plugin-dimensions">
      {['宽度（px）', '高度（px）'].map((label, index) => <label key={label} className="m2-plugin-control"><span>{label}</span><TextInput inputMode="numeric" autoComplete="off" value={dimensions[index]} disabled={isDisabled} aria-invalid={!!error} aria-describedby={id} onChange={event => { const next = [...dimensions]; next[index] = event.target.value; setDimensions(next); onChange(next.join('x')) }} /></label>)}
    </div><p id={id} className={error ? 'm2-plugin-size-error' : 'm2-plugin-control-note'} role="status">{error ?? `${value} · ${pixels.toLocaleString('en-US')} 像素`}</p></fieldset>}
    {experimental ? <p className="m2-plugin-control-note" role="status">当前尺寸 {value} 属于实验性大尺寸。</p> : null}
  </div>
}
