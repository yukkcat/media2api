import { useEffect, useState } from 'react'

const THEME_STORAGE_KEY = 'media2api.theme'
const THEME_PRESET_STORAGE_KEY = 'media2api.theme-preset'

export function useConsoleTheme() {
  const [dark, setDark] = useState(() => {
    try { return localStorage.getItem(THEME_STORAGE_KEY) === 'dark' } catch { return false }
  })

  useEffect(() => {
    document.documentElement.dataset.theme = dark ? 'dark' : 'light'
    // Remove the old preset attribute and preference so an earlier build
    // cannot keep applying a palette that is no longer supported.
    document.documentElement.removeAttribute('data-theme-preset')
    try {
      localStorage.setItem(THEME_STORAGE_KEY, dark ? 'dark' : 'light')
      localStorage.removeItem(THEME_PRESET_STORAGE_KEY)
    } catch { /* optional preference */ }
  }, [dark])

  return { dark, toggleTheme: () => setDark(value => !value) }
}
