import { RefreshCw } from 'lucide-react'
import { Button, type ButtonProps } from './ui/button'

type RefreshButtonProps = Omit<ButtonProps, 'children'> & { refreshing: boolean }

/** Shared refresh feedback; the feature owns requests and their combined busy state. */
export function RefreshButton({ refreshing, disabled, variant = 'secondary', size = 'sm', type = 'button', ...props }: RefreshButtonProps) {
  return <Button {...props} type={type} variant={variant} size={size} disabled={disabled || refreshing} aria-busy={refreshing}>
    <RefreshCw size={14} className={refreshing ? 'm2-spin' : undefined} aria-hidden="true" />
    刷新
  </Button>
}
