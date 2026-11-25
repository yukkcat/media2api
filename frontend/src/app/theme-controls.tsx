import { Moon, Sun } from 'lucide-react'
import { useConsoleTheme } from './theme'
import { IconButton } from '@/shared/components/primitives'

export function ThemeControls() {
  const { dark, toggleTheme } = useConsoleTheme()

  return <IconButton className="m2-theme-toggle" label={dark ? '切换浅色主题' : '切换深色主题'} onClick={toggleTheme}>
    {dark ? <Sun size={16} strokeWidth={1.8} aria-hidden="true" /> : <Moon size={16} strokeWidth={1.8} aria-hidden="true" />}
  </IconButton>
}
