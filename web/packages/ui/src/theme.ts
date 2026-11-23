import { useEffect, useState } from 'react'

export type ThemePreference = 'light' | 'dark' | 'system'
const KEY = 'vc.theme'
const media = () => window.matchMedia('(prefers-color-scheme: dark)')

export function applyTheme(preference: ThemePreference) {
  const dark = preference === 'dark' || (preference === 'system' && media().matches)
  document.documentElement.classList.toggle('dark', dark)
}

export function useTheme() {
  const [preference, setPreference] = useState<ThemePreference>(() => (localStorage.getItem(KEY) as ThemePreference | null) ?? 'system')
  useEffect(() => {
    localStorage.setItem(KEY, preference)
    applyTheme(preference)
    if (preference !== 'system') return
    const query = media()
    const listener = () => applyTheme('system')
    query.addEventListener('change', listener)
    return () => query.removeEventListener('change', listener)
  }, [preference])
  return [preference, setPreference] as const
}
