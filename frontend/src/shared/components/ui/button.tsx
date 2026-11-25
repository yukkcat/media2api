import { cva, type VariantProps } from 'class-variance-authority'
import { forwardRef, type ButtonHTMLAttributes } from 'react'
import { cn } from './utils'

const buttonVariants = cva(
  'inline-flex items-center justify-center gap-2 whitespace-nowrap rounded-md text-[13px] font-medium transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2 focus-visible:ring-offset-background disabled:pointer-events-none disabled:opacity-50 [&>svg]:shrink-0',
  {
    variants: {
      variant: {
        primary: 'bg-primary text-primary-foreground shadow-sm hover:bg-primary/90',
        secondary: 'border border-input bg-background text-foreground shadow-sm hover:bg-accent hover:text-accent-foreground',
        ghost: 'text-muted-foreground hover:bg-accent hover:text-accent-foreground',
        quiet: 'text-muted-foreground hover:bg-accent hover:text-accent-foreground',
        danger: 'bg-[var(--m2-danger-bg)] text-[var(--m2-danger)] hover:bg-[color-mix(in_srgb,var(--m2-danger-bg)_78%,var(--m2-danger))]',
      },
      size: {
        sm: 'min-h-7 px-2.5 text-xs',
        md: 'min-h-8 px-3',
        lg: 'min-h-9 px-3.5',
        icon: 'h-8 w-8 p-0',
        'icon-sm': 'h-7 w-7 p-0',
      },
    },
    defaultVariants: { variant: 'secondary', size: 'md' },
  },
)

export type ButtonVariant = NonNullable<VariantProps<typeof buttonVariants>['variant']>
export type ButtonSize = NonNullable<VariantProps<typeof buttonVariants>['size']>

export type ButtonProps = ButtonHTMLAttributes<HTMLButtonElement> & VariantProps<typeof buttonVariants>

/**
 * Local shadcn-style Button. The m2 compatibility classes are deliberate:
 * existing feature CSS keeps the first migration visually stable while new
 * pages can use the variant contract directly.
 */
export const Button = forwardRef<HTMLButtonElement, ButtonProps>(function Button({ variant = 'secondary', size = 'md', className, ...props }, ref) {
  return <button ref={ref} className={cn(buttonVariants({ variant, size }), `m2-button m2-button-${variant} m2-button-${size}`, className)} {...props} />
})

Button.displayName = 'Button'

export { buttonVariants }
