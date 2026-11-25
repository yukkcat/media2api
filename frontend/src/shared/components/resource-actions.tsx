import { Fragment, useContext, useEffect, useState, type ReactNode } from 'react'
import { Check, LoaderCircle, MoreHorizontal, Power, PowerOff } from 'lucide-react'
import { Button, IconButton } from './primitives'
import { DialogMenuEscapeContext } from './dialog-menu-escape'
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuLabel, DropdownMenuSeparator, DropdownMenuTrigger } from './ui/dropdown-menu'
import './resource-actions.css'

export type ResourceAction = {
  key: string
  label: string
  icon?: ReactNode
  onSelect: () => void
  disabled?: boolean
  destructive?: boolean
}

/**
 * Shared compact enable/disable control for resource rows and cards. Keeping
 * the icon, hover treatment, and busy state here prevents each directory from
 * drifting into a different switch style.
 */
export function ResourceStatusAction({
  label,
  active,
  busy = false,
  disabled = false,
  onChange,
  className = '',
}: {
  label: string
  active: boolean
  busy?: boolean
  disabled?: boolean
  onChange: (active: boolean) => void
  className?: string
}) {
  const action = active ? '停用' : '启用'
  return <IconButton
    label={`${label} ${action}`}
    title={`${active ? '已启用，点击停用' : '已停用，点击启用'}${label}`}
    role="switch"
    aria-checked={active}
    aria-busy={busy || undefined}
    disabled={disabled || busy}
    className={`m2-resource-status-action${className ? ` ${className}` : ''}`}
    onClick={() => onChange(!active)}
  >
    {busy ? <LoaderCircle size={15} className="m2-spin" aria-hidden="true" /> : active ? <Power size={15} aria-hidden="true" /> : <PowerOff size={15} aria-hidden="true" />}
  </IconButton>
}

/**
 * One predictable overflow menu for resource rows and compact cards. The
 * trigger and menu behavior stay shared while callers decide which actions
 * belong to their resource.
 */
export function OverflowMenu({
  label,
  actions,
  disabled = false,
  modal = false,
}: {
  label: string
  actions: ResourceAction[]
  disabled?: boolean
  modal?: boolean
}) {
  const [open, setOpen] = useState(false)
  const registerEscapeMenu = useContext(DialogMenuEscapeContext)
  useEffect(() => {
    if (!open || !registerEscapeMenu) return
    return registerEscapeMenu(() => setOpen(false))
  }, [open, registerEscapeMenu])
  return <DropdownMenu modal={modal} open={open} onOpenChange={setOpen}>
    <DropdownMenuTrigger asChild>
      <IconButton label={`更多操作：${label}`} size="sm" disabled={disabled} className="m2-resource-more-action">
        <MoreHorizontal size={16} aria-hidden="true" />
      </IconButton>
    </DropdownMenuTrigger>
    <DropdownMenuContent align="end" sideOffset={6} collisionPadding={8}>
      <DropdownMenuLabel>更多操作</DropdownMenuLabel>
      {actions.map(action => <Fragment key={action.key}>
        {action.destructive && <DropdownMenuSeparator />}
        <DropdownMenuItem
          className={action.destructive ? 'is-danger' : undefined}
          disabled={action.disabled}
          onSelect={() => {
            if (action.disabled) return
            // Let Radix finish closing the menu before opening another surface.
            window.setTimeout(action.onSelect, 0)
          }}
        >
          <span className="m2-ui-menu-icon" aria-hidden="true">{action.icon}</span>
          <span>{action.label}</span>
        </DropdownMenuItem>
      </Fragment>)}
    </DropdownMenuContent>
  </DropdownMenu>
}

/**
 * Shared row controls for resource tables. The edit action stays visible and
 * low-frequency actions live behind one predictable menu across the console.
 */
export function ResourceRowActions({
  label,
  leadingAction,
  primaryAction,
  actions,
  disabled = false,
}: {
  label: string
  leadingAction?: ReactNode
  primaryAction: Omit<ResourceAction, 'key'>
  actions: ResourceAction[]
  disabled?: boolean
}) {
  return <div className="m2-resource-row-actions">
    {leadingAction}
    <IconButton label={primaryAction.label} onClick={primaryAction.onSelect} disabled={disabled || primaryAction.disabled} className="m2-resource-primary-action">
      {primaryAction.icon}
    </IconButton>
    <OverflowMenu label={label} actions={actions} disabled={disabled} />
  </div>
}

/** Shared selection summary, inline or floating above the viewport edge. */
export function BulkActionBar({
  count,
  children,
  onClear,
  hiddenCount = 0,
  busy = false,
  placement = 'inline',
  className,
}: {
  count: number
  children: ReactNode
  onClear: () => void
  hiddenCount?: number
  busy?: boolean
  placement?: 'inline' | 'floating'
  className?: string
}) {
  if (count < 1) return null
  return <div className={`m2-bulk-action-bar${placement === 'floating' ? ' is-floating' : ''} ${className ?? ''}`.trim()} role="region" aria-label="批量操作">
    <span className="m2-bulk-action-count">已选择 {count} 项{hiddenCount > 0 && <small>（含 {hiddenCount} 项筛选外）</small>}</span>
    <div className="m2-bulk-action-controls">{children}</div>
    <Button type="button" variant="quiet" size="sm" onClick={onClear} disabled={busy}>清除选择</Button>
  </div>
}

export function TableCheckbox({
  id,
  label,
  checked,
  indeterminate = false,
  onChange,
  disabled = false,
}: {
  id?: string
  label: string
  checked: boolean
  indeterminate?: boolean
  onChange: (checked: boolean) => void
  disabled?: boolean
}) {
  return <label className="m2-table-checkbox" title={label}>
    <input
      id={id}
      type="checkbox"
      aria-label={label}
      checked={checked}
      disabled={disabled}
      ref={element => { if (element) element.indeterminate = indeterminate }}
      onChange={event => onChange(event.target.checked)}
    />
    <span aria-hidden="true"><Check size={12} strokeWidth={3} /></span>
  </label>
}
