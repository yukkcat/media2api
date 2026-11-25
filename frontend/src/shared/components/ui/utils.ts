import { clsx, type ClassValue } from 'clsx'
import { twMerge } from 'tailwind-merge'

/** Local shadcn utility: merge conditional classes without leaking page CSS. */
export function cn(...inputs: ClassValue[]) {
  return twMerge(clsx(inputs))
}
