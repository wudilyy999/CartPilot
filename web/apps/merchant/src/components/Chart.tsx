import type { ComposeOption, ECharts } from 'echarts/core'
import type { BarSeriesOption, LineSeriesOption, PieSeriesOption } from 'echarts/charts'
import type { GridComponentOption, LegendComponentOption, TitleComponentOption, TooltipComponentOption } from 'echarts/components'
import { useEffect, useRef, useState } from 'react'
import { useThemeMode } from '../lib/theme'

export type ChartOption = ComposeOption<LineSeriesOption | BarSeriesOption | PieSeriesOption | GridComponentOption | TooltipComponentOption | LegendComponentOption | TitleComponentOption>

/** 图表颜色随主题切换，图形克制：细线、浅网格、无多余装饰。 */
export function chartPalette(dark: boolean) {
  return {
    accent: dark ? '#2997ff' : '#0071e3',
    second: dark ? '#bf5af2' : '#8e44c9',
    third: dark ? '#ff9f0a' : '#d97706',
    fourth: dark ? '#32d74b' : '#1d8a4e',
    fifth: dark ? '#64d2ff' : '#0891b2',
    text: dark ? '#a1a1a6' : '#6e6e73',
    muted: dark ? 'rgba(255,255,255,0.18)' : 'rgba(0,0,0,0.1)',
    line: dark ? 'rgba(255,255,255,0.08)' : 'rgba(0,0,0,0.06)',
    tooltipBg: dark ? 'rgba(36,36,38,0.74)' : 'rgba(255,255,255,0.78)',
    tooltipText: dark ? '#f5f5f7' : '#1d1d1f',
  }
}

/** 图表引擎按需异步加载，页面其余内容先显示；data 变化或主题切换时重绘。 */
export function Chart<T>({ data, option, height }: { data: T; option: (data: T, palette: ReturnType<typeof chartPalette>) => ChartOption; height: number }) {
  const ref = useRef<HTMLDivElement>(null)
  const [chart, setChart] = useState<ECharts>()
  const { dark } = useThemeMode()
  const build = useRef(option)
  build.current = option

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
    const palette = chartPalette(dark)
    chart.setOption(
      {
        textStyle: { fontFamily: 'Inter Variable, -apple-system, PingFang SC, sans-serif', color: palette.text },
        tooltip: { backgroundColor: palette.tooltipBg, borderWidth: 0, textStyle: { color: palette.tooltipText, fontSize: 12 }, extraCssText: 'border-radius:12px;box-shadow:0 12px 40px rgba(0,0,0,.14);backdrop-filter:saturate(180%) blur(24px);-webkit-backdrop-filter:saturate(180%) blur(24px);' },
        ...build.current(data, palette),
      },
      true,
    )
  }, [chart, data, dark])

  return <div ref={ref} style={{ height, width: '100%' }} />
}
