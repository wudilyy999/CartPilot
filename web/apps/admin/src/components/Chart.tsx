import type { ECharts, EChartsCoreOption } from 'echarts/core'
import { useEffect, useRef, useState } from 'react'
import { useDark } from '../providers'

export type ChartOption = EChartsCoreOption

/** ECharts 容器：引擎按需异步加载；配色随深浅色切换，字体与网格线采用与页面一致的克制样式。 */
export function Chart({ option, height = 260 }: { option: (palette: { text: string; line: string; accent: string; muted: string; success: string }) => ChartOption; height?: number }) {
  const ref = useRef<HTMLDivElement>(null)
  const [chart, setChart] = useState<ECharts>()
  const dark = useDark()

  useEffect(() => {
    let instance: ECharts | undefined
    let observer: ResizeObserver | undefined
    let disposed = false
    void import('./echarts').then(({ echarts }) => {
      if (disposed) return
      const created = echarts.init(ref.current!, undefined, { renderer: 'svg' })
      instance = created
      observer = new ResizeObserver(() => created.resize())
      observer.observe(ref.current!)
      setChart(created)
    })
    return () => {
      disposed = true
      observer?.disconnect()
      instance?.dispose()
    }
  }, [])

  useEffect(() => {
    if (!chart) return
    const palette = dark
      ? { text: '#a1a1a6', line: 'rgba(255,255,255,0.08)', accent: '#2997ff', muted: '#636366', success: '#32d74b' }
      : { text: '#86868b', line: 'rgba(0,0,0,0.06)', accent: '#0071e3', muted: '#c7c7cc', success: '#1d8a4e' }
    chart.setOption({
      textStyle: { fontFamily: 'Inter Variable, -apple-system, PingFang SC, sans-serif', color: palette.text },
      tooltip: { trigger: 'axis', backgroundColor: dark ? 'rgba(36,36,38,0.74)' : 'rgba(255,255,255,0.78)', borderWidth: 0, textStyle: { color: dark ? '#f5f5f7' : '#1d1d1f', fontSize: 12 }, extraCssText: 'border-radius:12px;box-shadow:0 12px 40px rgba(0,0,0,.12);backdrop-filter:saturate(180%) blur(24px);-webkit-backdrop-filter:saturate(180%) blur(24px);' },
      ...option(palette),
    })
  }, [chart, dark, option])

  return <div ref={ref} style={{ height }} />
}
