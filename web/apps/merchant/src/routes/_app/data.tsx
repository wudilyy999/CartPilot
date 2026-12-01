import { keepPreviousData, useQuery } from '@tanstack/react-query'
import { createFileRoute, Link } from '@tanstack/react-router'
import { formatCents } from '@cartpilot/api-client'
import { ProductImage, Skeleton } from '@cartpilot/ui'
import { DatePicker, Segmented } from 'antd'
import dayjs, { type Dayjs } from 'dayjs'
import { useState } from 'react'
import { Chart } from '../../components/Chart'
import { Empty, PanelSkeleton, QueryBlock, TableSkeleton } from '../../components/state'
import { api } from '../../lib/api'
import { useCan } from '../../lib/me'
import { percent } from '../../lib/labels'

export const Route = createFileRoute('/_app/data')({ component: DataPage })

interface TrendPoint {
  date: string
  pay_cents: number
  orders: number
  visitors: number
  avg_order_cents: number
  refund_rate: number | null
}
interface Trends {
  items: TrendPoint[]
  summary: { pay_cents: number; orders: number; avg_order_cents: number; refund_rate: number | null; visitors: number; conversion: number | null }
  sources: { source: string; visitors: number }[]
}
interface RankRow {
  product_id: string
  title: string
  image: string
  sales: number
  pay_cents: number
}
type Metric = 'pay_cents' | 'orders' | 'avg_order_cents' | 'refund_rate'

const METRICS: { value: Metric; label: string; format: (v: number) => string }[] = [
  { value: 'pay_cents', label: '支付金额', format: (v) => formatCents(v) },
  { value: 'orders', label: '支付订单', format: (v) => v.toLocaleString('zh-CN') },
  { value: 'avg_order_cents', label: '客单价', format: (v) => formatCents(v) },
  { value: 'refund_rate', label: '退款率', format: (v) => percent(v, 2) },
]
const beijingDate = new Intl.DateTimeFormat('sv-SE', { timeZone: 'Asia/Shanghai', year: 'numeric', month: '2-digit', day: '2-digit' })

function DataPage() {
  const can = useCan()
  const today = dayjs(beijingDate.format(new Date()))
  const presets = [7, 30, 90].map((days) => ({ label: `近 ${days} 天`, value: [today.subtract(days - 1, 'day'), today] as [Dayjs, Dayjs] }))
  const [range, setRange] = useState<[Dayjs, Dayjs]>([today.subtract(29, 'day'), today])
  const [metric, setMetric] = useState<Metric>('pay_cents')
  const [by, setBy] = useState<'pay_cents' | 'sales'>('pay_cents')
  const query = { from: range[0].format('YYYY-MM-DD'), to: range[1].format('YYYY-MM-DD') }
  const trends = useQuery({ queryKey: ['data', 'trends', query], queryFn: () => api<Trends>('/data/trends', { query }), placeholderData: keepPreviousData })
  const ranking = useQuery({ queryKey: ['data', 'ranking', query, by], queryFn: () => api<{ items: RankRow[] }>('/data/product-ranking', { query: { ...query, by } }), placeholderData: keepPreviousData })
  const current = METRICS.find((m) => m.value === metric)!

  return (
    <>
      <div className="vc-page-head">
        <div>
          <h1>经营数据</h1>
          <p>按北京时间自然日统计，今日为截至当前。时间范围最长 92 天。访客按店铺每日去重，来源取当天首次商品访问；访客数据从埋点启用日起累计。</p>
        </div>
        <div className="vc-page-head__actions">
          <DatePicker.RangePicker
            aria-label="统计日期范围"
            allowClear={false}
            value={range}
            presets={presets}
            disabledDate={(day, { from }) => day.isAfter(today, 'day') || (from !== undefined && Math.abs(day.diff(from, 'day')) >= 92)}
            onChange={(value) => setRange(value as [Dayjs, Dayjs])}
          />
        </div>
      </div>

      <QueryBlock
        query={trends}
        skeleton={
          <div className="vc-kpis">
            {[0, 1, 2, 3, 4].map((i) => (
              <div key={i} className="vc-kpi">
                <Skeleton width={72} height={13} />
                <Skeleton width={130} height={30} style={{ marginTop: 12 }} />
              </div>
            ))}
          </div>
        }
      >
        {(data) => (
          <div className="vc-kpis m-data-kpis">
            <div className="vc-kpi">
              <p className="vc-kpi__label">支付金额</p>
              <p className="vc-kpi__value">{formatCents(data.summary.pay_cents)}</p>
            </div>
            <div className="vc-kpi">
              <p className="vc-kpi__label">支付订单</p>
              <p className="vc-kpi__value">{data.summary.orders.toLocaleString('zh-CN')}</p>
            </div>
            <div className="vc-kpi">
              <p className="vc-kpi__label">客单价</p>
              <p className="vc-kpi__value">{formatCents(data.summary.avg_order_cents)}</p>
            </div>
            <div className="vc-kpi">
              <p className="vc-kpi__label">访客 · 转化率</p>
              <p className="vc-kpi__value">{data.summary.visitors.toLocaleString('zh-CN')}</p>
              <p className="vc-kpi__delta">支付转化 {data.summary.conversion === null ? '暂无可计算数据' : percent(data.summary.conversion, 2)}</p>
            </div>
            <div className="vc-kpi">
              <p className="vc-kpi__label">退款率</p>
              <p className="vc-kpi__value">{data.summary.refund_rate === null ? '暂无可计算数据' : percent(data.summary.refund_rate, 2)}</p>
            </div>
          </div>
        )}
      </QueryBlock>

      <section className="vc-panel" style={{ marginTop: 20 }}>
        <div className="vc-panel__head">
          <h2 className="vc-panel__title">趋势</h2>
          <Segmented size="small" value={metric} onChange={setMetric} options={METRICS.map(({ value, label }) => ({ value, label }))} />
        </div>
        <QueryBlock query={trends} skeleton={<PanelSkeleton height={300} />}>
          {(data) => (
            <Chart
              height={300}
              data={{ items: data.items, metric: current }}
              option={({ items, metric: m }, p) => ({
                grid: { left: 8, right: 8, top: 16, bottom: 4, containLabel: true },
                tooltip: { trigger: 'axis', valueFormatter: (v) => v == null ? '暂无可计算数据' : m.format(v as number) },
                xAxis: { type: 'category', data: items.map((t) => t.date.slice(5)), axisLine: { show: false }, axisTick: { show: false }, axisLabel: { color: p.text, fontSize: 11 } },
                yAxis: { type: 'value', splitLine: { lineStyle: { color: p.line } }, axisLabel: { color: p.text, fontSize: 11, formatter: (v: number) => (m.value === 'refund_rate' ? percent(v, 0) : m.value === 'orders' ? String(v) : formatCents(v, { compact: true })) } },
                series: [
                  m.value === 'orders'
                    ? { name: m.label, type: 'bar', barMaxWidth: 14, data: items.map((t) => t.orders), itemStyle: { color: p.accent, borderRadius: [4, 4, 0, 0] } }
                    : { name: m.label, type: 'line', smooth: 0.35, symbol: 'none', data: items.map((t) => t[m.value]), lineStyle: { width: 2, color: p.accent }, itemStyle: { color: p.accent }, areaStyle: { color: { type: 'linear', x: 0, y: 0, x2: 0, y2: 1, colorStops: [{ offset: 0, color: `${p.accent}2e` }, { offset: 1, color: `${p.accent}00` }] } } },
                ],
              })}
            />
          )}
        </QueryBlock>
      </section>

      <div className="m-grid-main m-data-grid" style={{ marginTop: 20 }}>
        <section className="vc-panel">
          <div className="vc-panel__head">
            <h2 className="vc-panel__title">商品排行</h2>
            <Segmented
              size="small"
              value={by}
              onChange={setBy}
              options={[
                { value: 'pay_cents', label: '按支付金额' },
                { value: 'sales', label: '按销量' },
              ]}
            />
          </div>
          <QueryBlock query={ranking} skeleton={<TableSkeleton rows={5} />}>
            {(data) =>
              data.items.length === 0 ? (
                <Empty title="这段时间没有在售商品" body="商品上架并产生支付后会出现在排行中。" />
              ) : (
                <ol className="m-rank">
                  {data.items.map((row, index) => (
                    <li key={row.product_id}>
                      <span className="m-rank__no vc-num">{index + 1}</span>
                      <ProductImage image={row.image} alt="" />
                      {can('products.edit') ? (
                        <Link to="/products/$spuId/edit" params={{ spuId: row.product_id }} className="m-rank__title">
                          {row.title}
                        </Link>
                      ) : (
                        <span className="m-rank__title">{row.title}</span>
                      )}
                      <span className="m-rank__sales vc-num">{row.sales.toLocaleString('zh-CN')} 件</span>
                      <span className="m-money m-rank__pay">{formatCents(row.pay_cents)}</span>
                    </li>
                  ))}
                </ol>
              )
            }
          </QueryBlock>
        </section>
        <section className="vc-panel">
          <div className="vc-panel__head">
            <h2 className="vc-panel__title">流量来源</h2>
            <span className="vc-panel__hint">访客数</span>
          </div>
          <QueryBlock query={trends} skeleton={<PanelSkeleton height={300} />}>
            {(data) =>
              data.summary.visitors === 0 ? (
                <Empty title="这段时间没有访客" />
              ) : (
                <Chart
                  height={300}
                  data={data}
                  option={({ sources, summary }, p) => ({
                    color: [p.accent, p.second, p.third, p.fourth, p.fifth],
                    tooltip: { trigger: 'item', valueFormatter: (v) => `${(v as number).toLocaleString('zh-CN')} 人` },
                    legend: { bottom: 0, icon: 'circle', itemWidth: 8, itemHeight: 8, itemGap: 14, textStyle: { color: p.text, fontSize: 12 } },
                    title: { text: summary.visitors.toLocaleString('zh-CN'), subtext: '访客', left: 'center', top: '34%', textStyle: { color: p.tooltipText, fontSize: 22, fontWeight: 600 }, subtextStyle: { color: p.text, fontSize: 12 } },
                    series: [{ type: 'pie', radius: ['60%', '70%'], center: ['50%', '44%'], padAngle: 3, itemStyle: { borderRadius: 4 }, label: { show: false }, data: sources.map((s) => ({ name: s.source, value: s.visitors })) }],
                  })}
                />
              )
            }
          </QueryBlock>
        </section>
      </div>
    </>
  )
}
