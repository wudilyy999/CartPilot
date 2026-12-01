import { useTheme, consoleComponents, consoleToken, type ThemePreference } from '@cartpilot/ui'
import { App, ConfigProvider, theme } from 'antd'
import zhCN from 'antd/locale/zh_CN'
import dayjs from 'dayjs'
import 'dayjs/locale/zh-cn'
import { createContext, useContext, useSyncExternalStore, type ReactNode } from 'react'

dayjs.locale('zh-cn')

const ThemeContext = createContext<readonly [ThemePreference, (value: ThemePreference) => void]>(['system', () => {}])
export const useThemePreference = () => useContext(ThemeContext)

/** 读取 html.dark（由 useTheme 维护），用于切换 Ant Design 算法与图表配色。 */
export function useDark() {
  return useSyncExternalStore(
    (onChange) => {
      const observer = new MutationObserver(onChange)
      observer.observe(document.documentElement, { attributes: true, attributeFilter: ['class'] })
      return () => observer.disconnect()
    },
    () => document.documentElement.classList.contains('dark'),
  )
}

export function Providers({ children }: { children: ReactNode }) {
  const preference = useTheme()
  const dark = useDark()
  return (
    <ThemeContext.Provider value={preference}>
      <ConfigProvider
        locale={zhCN}
        theme={{ algorithm: dark ? theme.darkAlgorithm : theme.defaultAlgorithm, token: consoleToken(dark), components: consoleComponents(dark) }}
      >
        <App>{children}</App>
      </ConfigProvider>
    </ThemeContext.Provider>
  )
}
