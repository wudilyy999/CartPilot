import { consoleComponents, consoleToken, useTheme, type ThemePreference } from '@cartpilot/ui'
import { App, ConfigProvider, theme } from 'antd'
import zhCN from 'antd/locale/zh_CN'
import { createContext, useContext, useEffect, useState, type ReactNode } from 'react'

const ThemeContext = createContext<{ preference: ThemePreference; setPreference: (p: ThemePreference) => void; dark: boolean }>(null!)

export const useThemeMode = () => useContext(ThemeContext)

const media = () => window.matchMedia('(prefers-color-scheme: dark)')

/** 浅色 / 深色 / 跟随系统；antd 的算法与令牌随之切换。 */
export function ThemeProvider({ children }: { children: ReactNode }) {
  const [preference, setPreference] = useTheme()
  const [systemDark, setSystemDark] = useState(() => media().matches)
  useEffect(() => {
    const query = media()
    const listener = () => setSystemDark(query.matches)
    query.addEventListener('change', listener)
    return () => query.removeEventListener('change', listener)
  }, [])
  const dark = preference === 'dark' || (preference === 'system' && systemDark)
  return (
    <ThemeContext.Provider value={{ preference, setPreference, dark }}>
      <ConfigProvider
        locale={zhCN}
        button={{ autoInsertSpace: false }}
        theme={{ algorithm: dark ? theme.darkAlgorithm : theme.defaultAlgorithm, token: consoleToken(dark), components: consoleComponents(dark) }}
      >
        <App>{children}</App>
      </ConfigProvider>
    </ThemeContext.Provider>
  )
}
