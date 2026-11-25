import { forwardRef, useId, type ButtonHTMLAttributes, type ReactNode } from 'react'
import { Search } from 'lucide-react'
import { Button, type ButtonVariant } from './ui/button'
import { Input as UiInput, Textarea as UiTextarea } from './ui/input'
import './primitives.css'
import './segmented.css'

export type { ButtonVariant }
export { Button }

export const IconButton = forwardRef<HTMLButtonElement, ButtonHTMLAttributes<HTMLButtonElement> & { label: string; size?: 'sm' | 'md' }>(function IconButton({ label, children, size = 'md', className = '', ...props }, ref) {
  return <Button ref={ref} title={label} {...props} variant="quiet" size={size === 'sm' ? 'icon-sm' : 'icon'} aria-label={label} className={`m2-icon-button ${className}`.trim()}>{children}</Button>
})
IconButton.displayName = 'IconButton'

export type StatusValue = 'ACTIVE' | 'DISABLED' | 'PUBLISHED' | 'RETIRED' | 'DRAFT' | 'online' | 'offline' | 'warning' | 'error'

export function StatusBadge({ status, children }: { status: StatusValue; children?: ReactNode }) {
  const tone = status === 'ACTIVE' || status === 'PUBLISHED' || status === 'online' ? 'positive' : status === 'DISABLED' || status === 'RETIRED' || status === 'offline' ? 'muted' : status === 'error' ? 'danger' : 'warning'
  const label = children ?? ({ ACTIVE: '已启用', DISABLED: '已停用', PUBLISHED: '已发布', RETIRED: '已退役', DRAFT: '草稿', online: '在线', offline: '离线', warning: '注意', error: '失败' } as Record<string, string>)[status]
  const state = tone === 'positive' ? 'active' : tone === 'muted' ? 'disabled' : tone === 'danger' ? 'error' : 'warning'
  return <span className={`m2-status m2-status-${tone}`} data-status={state}><span className="m2-status-dot" />{label}</span>
}

export function ProtocolMark({ protocol, compact = false }: { protocol: string; compact?: boolean }) {
  const normalized = protocol.toUpperCase()
  const label = normalized === 'OPENAI' ? 'O' : normalized === 'GEMINI' ? 'G' : normalized === 'CUSTOM' ? 'C' : normalized === 'FAKE' ? 'F' : normalized === 'ASYNC' ? 'A' : 'M'
  return <span className={`m2-protocol m2-protocol-${normalized.toLowerCase()} ${compact ? 'is-compact' : ''}`} aria-label={protocol}>{label}</span>
}

export function Card({ children, className = '', as: Element = 'section', ...props }: { children: ReactNode; className?: string; as?: 'section' | 'div' | 'article' } & React.HTMLAttributes<HTMLElement>) {
  return <Element className={`m2-card ${className}`.trim()} {...props}>{children}</Element>
}

export const TextInput = forwardRef<HTMLInputElement, React.InputHTMLAttributes<HTMLInputElement>>(function TextInput({ className = '', ...props }, ref) {
  return <UiInput ref={ref} className={className} {...props} />
})
TextInput.displayName = 'TextInput'

export const Input = TextInput

export const TextArea = forwardRef<HTMLTextAreaElement, React.TextareaHTMLAttributes<HTMLTextAreaElement>>(function TextArea({ className = '', ...props }, ref) {
  return <UiTextarea ref={ref} className={`m2-textarea ${className}`.trim()} {...props} />
})
TextArea.displayName = 'TextArea'

export { Select, type SelectOption, type SelectOptionGroup, type SelectProps } from './select'

export function Field({ label, hint, required, children, error }: { label: string; hint?: string; required?: boolean; children: ReactNode; error?: string }) {
  const id = useId()
  return <label className="m2-field" htmlFor={id}><span className="m2-field-label">{label}{required && <em>*</em>}</span>{children}<span className="m2-field-control-id" data-field-id={id} />{hint && !error && <small>{hint}</small>}{error && <small className="m2-field-error">{error}</small>}</label>
}

export function Segmented({ value, onChange, options, ariaLabel, disabled = false, size = 'md' }: { value: string; onChange: (value: string) => void; options: { value: string; label: string; count?: number }[]; ariaLabel?: string; disabled?: boolean; size?: 'sm' | 'md' }) {
  return <div className={`m2-segmented${size === 'sm' ? ' m2-segmented-sm' : ''}`} role="group" aria-label={ariaLabel}>{options.map(option => <button key={option.value} type="button" disabled={disabled} aria-pressed={value === option.value} className={`m2-segmented-option${value === option.value ? ' is-active' : ''}`} onClick={() => onChange(option.value)}>{option.label}{option.count !== undefined && <span>{option.count}</span>}</button>)}</div>
}

export function SearchInput({ value, onChange, placeholder = '搜索…', label = '搜索' }: { value: string; onChange: (value: string) => void; placeholder?: string; label?: string }) {
  return <label className="m2-search"><span className="sr-only">{label}</span><Search aria-hidden="true" /><input value={value} onChange={event => onChange(event.target.value)} placeholder={placeholder} aria-label={label} /></label>
}

export function Kbd({ children }: { children: ReactNode }) { return <kbd className="m2-kbd">{children}</kbd> }
