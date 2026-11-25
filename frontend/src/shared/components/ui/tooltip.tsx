import * as TooltipPrimitive from '@radix-ui/react-tooltip'
import { cn } from './utils'
import './motion.css'

export const TooltipProvider = TooltipPrimitive.Provider
export const Tooltip = TooltipPrimitive.Root
export const TooltipTrigger = TooltipPrimitive.Trigger

export function TooltipContent({ className, sideOffset = 6, ...props }: React.ComponentPropsWithoutRef<typeof TooltipPrimitive.Content>) {
  return <TooltipPrimitive.Portal>
    <TooltipPrimitive.Content
      sideOffset={sideOffset}
      className={cn('m2-ui-menu-content m2-ui-menu-surface m2-ui-tooltip-content z-[80]', className)}
      {...props}
    />
  </TooltipPrimitive.Portal>
}
