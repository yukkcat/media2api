import { LayoutGrid, List } from 'lucide-react'
import type { ReactNode } from 'react'
import './segmented.css'
import './view-toggle.css'

export type ViewToggleValue = 'list' | 'cards'

type ViewToggleOption<T extends string> = { value: T; label: string; icon?: ReactNode }

export function ViewToggle<T extends string = ViewToggleValue>({ value, onChange, ariaLabel = '视图', options }: {
  value: T; onChange: (value: T) => void; ariaLabel?: string; options?: readonly ViewToggleOption<T>[]
}) {
  const items: readonly ViewToggleOption<T>[] = options ?? [
    { value: 'list' as T, label: '列表视图', icon: <List size={16} aria-hidden="true" /> },
    { value: 'cards' as T, label: '卡片视图', icon: <LayoutGrid size={16} aria-hidden="true" /> },
  ]
  return <div className={`m2-segmented m2-view-toggle${options ? ' m2-view-toggle-labeled' : ''}`} role="group" aria-label={ariaLabel}>
    {items.map(option => <button key={option.value} type="button" className="m2-segmented-option" aria-label={option.label} title={option.label} aria-pressed={value === option.value} onClick={() => onChange(option.value)}>
      {option.icon ?? option.label}
    </button>)}
  </div>
}
