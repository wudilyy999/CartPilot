import { useTheme, type ThemePreference } from '@cartpilot/ui'
import { createContext, useContext, type ReactNode } from 'react'

/** 主题偏好在根部只维护一份（含“跟随系统”的监听），各处切换器共享。 */
const ThemeContext = createContext<readonly [ThemePreference, (next: ThemePreference) => void] | undefined>(undefined)

export function ThemeProvider({ children }: { children: ReactNode }) {
  const value = useTheme()
  return <ThemeContext.Provider value={value}>{children}</ThemeContext.Provider>
}

export const useThemePreference = () => useContext(ThemeContext)!
