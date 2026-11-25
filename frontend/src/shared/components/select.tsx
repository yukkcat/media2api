import { forwardRef, useRef, useState, type AriaAttributes, type ReactNode } from 'react'
import {
  Select as SelectPrimitive,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectLabel,
  SelectTrigger,
  SelectValue,
} from './ui/select'
import './select.css'

export type SelectOption = { value: string; label: string; icon?: ReactNode; disabled?: boolean }
export type SelectOptionGroup = { label: string; options: SelectOption[] }

export type SelectProps = Pick<AriaAttributes, 'aria-label' | 'aria-labelledby' | 'aria-describedby' | 'aria-invalid'> & {
  value: string
  onValueChange: (value: string) => void
  options: (SelectOption | SelectOptionGroup)[]
  placeholder?: string
  className?: string
  id?: string
  name?: string
  required?: boolean
  disabled?: boolean
}

// Radix reserves the empty string for its placeholder. Prefix every menu value
// so an explicitly empty option can still clear a controlled selection.
const menuValue = (value: string) => `option:${value}`

export const Select = forwardRef<HTMLButtonElement, SelectProps>(function Select({
  value, onValueChange, options, placeholder = '请选择', className = '', id, name, required, disabled,
  'aria-invalid': ariaInvalid, ...ariaProps
}, forwardedRef) {
  const triggerRef = useRef<HTMLButtonElement | null>(null)
  const [invalid, setInvalid] = useState(false)
  const flatOptions = options.flatMap(option => 'options' in option ? option.options : [option])
  const selected = flatOptions.find(option => option.value === value)

  function renderOption(option: SelectOption) {
    return <SelectItem key={option.value} value={menuValue(option.value)} disabled={option.disabled} className="m2-select-option" leading={option.icon && <span className="m2-select-option-icon" aria-hidden="true">{option.icon}</span>}>
      <span className="m2-select-option-text">{option.label}</span>
    </SelectItem>
  }

  return <span className="m2-select-wrap">
    <SelectPrimitive value={selected ? menuValue(value) : ''} onValueChange={next => onValueChange(next.slice('option:'.length))} disabled={disabled}>
      <SelectTrigger
        ref={node => {
          triggerRef.current = node
          if (typeof forwardedRef === 'function') forwardedRef(node)
          else if (forwardedRef) forwardedRef.current = node
        }}
        className={`m2-input m2-select ${className}`.trim()}
        id={id}
        aria-required={required || undefined}
        aria-invalid={ariaInvalid ?? (invalid && !value ? true : undefined)}
        {...ariaProps}
      >
        {selected?.icon && <span className="m2-select-option-icon" aria-hidden="true">{selected.icon}</span>}
        <span className="m2-select-value"><SelectValue placeholder={placeholder} /></span>
      </SelectTrigger>
      <SelectContent position="popper" align="start" sideOffset={4} collisionPadding={8} className="m2-select-menu">
        {options.map((option, index) => 'options' in option
          ? <SelectGroup key={`${option.label}-${index}`} className="m2-select-group"><SelectLabel className="m2-select-label">{option.label}</SelectLabel>{option.options.map(renderOption)}</SelectGroup>
          : renderOption(option))}
      </SelectContent>
    </SelectPrimitive>
    {/* Preserve the real empty value for FormData and native required validation,
        independently of Radix's prefixed menu values. This field is never the UI. */}
    {(name || required) && <select
      className="m2-select-form-field"
      aria-hidden="true"
      tabIndex={-1}
      name={name}
      value={value}
      required={required}
      disabled={disabled}
      onChange={event => onValueChange(event.target.value)}
      onInvalid={event => { event.preventDefault(); setInvalid(true); triggerRef.current?.focus() }}
    >
      {!flatOptions.some(option => option.value === '') && <option value="">{placeholder}</option>}
      {flatOptions.map(option => <option key={option.value} value={option.value} disabled={option.disabled}>{option.label}</option>)}
    </select>}
  </span>
})

Select.displayName = 'Select'
