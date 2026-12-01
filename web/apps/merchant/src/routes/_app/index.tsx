import { useQuery } from '@tanstack/react-query'
import { createFileRoute, Link } from '@tanstack/react-router'
import { formatCents, relativeTime } from '@cartpilot/api-client'
import type { MerchantDashboard } from '@cartpilot/contracts'
import { Skeleton } from '@cartpilot/ui'
import { clsx } from 'clsx'
import { ArrowUpRight, ChevronRight } from 'lucide-react'
import { Chart } from '../../components/Chart'
import { MerchantInsights } from '../../components/MerchantInsights'
import { Empty, PanelSkeleton, QueryBlock } from '../../components/state'
import { api } from '../../lib/api'
import { percent } from '../../lib/labels'
import { useMe } from '../../lib/me'

export const Route = createFileRoute('/_app/')({ component: Dashboard })

type Today = Omit<MerchantDashboard, 'todos'>
const beijingTime = new Intl.DateTimeFormat('zh-CN', {
  timeZone: 'Asia/Shanghai', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', hourCycle: 'h23',
})

function greeting() {
  const hour = new Date().getHours()
  return hour < 6 ? '夜深了' : hour < 12 ? '早上好' : hour < 18 ? '下午好' : '晚上好'
}

function Delta({ value }: { value: number | null }) {
  if (value === null) return <p className="vc-kpi__delta">无法与昨日同时段比较</p>
  if (value === 0) return <p className="vc-kpi__delta">与昨日同时段持平</p>
  return (
    <p className={clsx('vc-kpi__delta', value > 0 ? 'vc-kpi__delta--up' : 'vc-kpi__delta--down')}>
      {value > 0 ? '↑' : '↓'} {percent(Math.abs(value))} <span className="m-faint">较昨日同时段</span>
    </p>
  )
}

function Dashboard() {
  const me = useMe().data!
  const today = useQuery({ queryKey: ['dashboard', me.shop.id], queryFn: () => api<Today>('/dashboard/today'), refetchInterval: 60_000 })
  const todos = useQuery({ queryKey: ['todos'], queryFn: () => api<{ todos: MerchantDashboard['todos'] }>('/dashboard/todos') })
  const canReadNotices = me.permissions.includes('messages.view')
  const notices = useQuery({
    queryKey: ['messages', 'dashboard-platform', me.shop.id],
    queryFn: () => api<{ items: { id: string; title: string; created_at: string }[] }>('/messages', { query: { type: 'platform' } }),
    enabled: canReadNotices,
  })

  return (
    <>
      <div className="vc-page-head">
        <div>
          <h1>
            {greeting()}，{me.staff.name}
          </h1>
          <p>{today.data ? `${me.shop.name} · 数据更新于 ${beijingTime.format(new Date(today.data.updated_at))}（北京时间）` : me.shop.name}</p>
        </div>
      </div>

      <QueryBlock
        query={today}
        skeleton={
          <div className="vc-kpis">
            {[0, 1, 2, 3].map((i) => (
              <div key={i} className="vc-kpi">
                <Skeleton width={72} height={13} />
                <Skeleton width={140} height={30} style={{ marginTop: 12 }} />
                <Skeleton width={110} height={12} style={{ marginTop: 10 }} />
              </div>
            ))}
          </div>
        }
      >
        {(data) => (
          <div className="vc-kpis">
            <div className="vc-kpi">
              <p className="vc-kpi__label">今日支付金额</p>
              <p className="vc-kpi__value">{formatCents(data.today.pay_cents)}</p>
              <Delta value={data.today.compare.pay_cents} />
            </div>
            <div className="vc-kpi">
              <p className="vc-kpi__label">支付订单</p>
              <p className="vc-kpi__value">{data.today.orders.toLocaleString('zh-CN')}</p>
              <Delta value={data.today.compare.orders} />
            </div>
            <div className="vc-kpi">
              <p className="vc-kpi__label">访客</p>
              <p className="vc-kpi__value">{data.today.visitors === null ? '不可用' : data.today.visitors.toLocaleString('zh-CN')}</p>
              {data.today.visitors === null ? <p className="vc-kpi__delta">访客统计未接入</p> : <Delta value={data.today.compare.visitors} />}
            </div>
            <div className="vc-kpi">
              <p className="vc-kpi__label">支付转化率</p>
              <p className="vc-kpi__value">{data.today.conversion === null ? '不可用' : percent(data.today.conversion, 2)}</p>
              {data.today.conversion === null ? <p className="vc-kpi__delta">缺少访客数据</p> : <Delta value={data.today.compare.conversion} />}
            </div>
          </div>
        )}
      </QueryBlock>

      <div className="m-grid-main" style={{ marginTop: 20 }}>
        <div className="m-col">
          <MerchantInsights page="dashboard" />
          <section className="vc-panel">
            <div className="vc-panel__head">
              <h2 className="vc-panel__title">近 14 天</h2>
              <span className="vc-panel__hint">支付金额与订单数，今日为截至当前</span>
            </div>
            <QueryBlock query={today} skeleton={<PanelSkeleton height={280} />}>
              {(data) => (
                <Chart
                  height={280}
                  data={data.trend}
                  option={(trend, p) => ({
                    grid: { left: 8, right: 8, top: 28, bottom: 4, containLabel: true },
                    legend: { top: 0, right: 0, icon: 'roundRect', itemWidth: 10, itemHeight: 4, textStyle: { color: p.text, fontSize: 12 } },
                    tooltip: {
                      trigger: 'axis',
                      formatter: (params: unknown) => {
                        const rows = params as { dataIndex: number }[]
                        const point = trend[rows[0].dataIndex]
                        return `${point.date}<br/>支付金额 <b>${formatCents(point.pay_cents)}</b><br/>订单 <b>${point.orders}</b>`
                      },
                    },
                    xAxis: { type: 'category', data: trend.map((t) => t.date.slice(5)), axisLine: { show: false }, axisTick: { show: false }, axisLabel: { color: p.text, fontSize: 11 } },
                    yAxis: [
                      { type: 'value', splitLine: { lineStyle: { color: p.line } }, axisLabel: { color: p.text, fontSize: 11, formatter: (v: number) => formatCents(v, { compact: true }) } },
                      { type: 'value', splitLine: { show: false }, axisLabel: { color: p.text, fontSize: 11 } },
                    ],
                    series: [
                      { name: '支付金额', type: 'line', smooth: 0.35, symbol: 'none', data: trend.map((t) => t.pay_cents), lineStyle: { width: 2, color: p.accent }, itemStyle: { color: p.accent }, areaStyle: { color: { type: 'linear', x: 0, y: 0, x2: 0, y2: 1, colorStops: [{ offset: 0, color: `${p.accent}33` }, { offset: 1, color: `${p.accent}00` }] } } },
                      { name: '订单数', type: 'bar', yAxisIndex: 1, barWidth: 10, data: trend.map((t) => t.orders), itemStyle: { color: p.muted, borderRadius: [4, 4, 0, 0] } },
                    ],
                  })}
                />
              )}
            </QueryBlock>
          </section>
        </div>
        <div className="m-col">
          <section className="vc-panel">
            <div className="vc-panel__head">
              <h2 className="vc-panel__title">待办</h2>
            </div>
            <QueryBlock query={todos} skeleton={<PanelSkeleton height={220} />}>
              {(data) =>
                data.todos.every((t) => t.count === 0) ? (
                  <Empty title="都处理完了" body="新的订单与售后会实时出现在这里。" />
                ) : (
                  <ul className="m-todos">
                    {data.todos.map((todo) => (
                      <li key={todo.key}>
                        <Link to={todo.link} className={clsx('m-todo', todo.count === 0 && 'is-zero')}>
                          <span className="m-todo__label">
                            {todo.urgent && todo.count > 0 && <span className="m-todo__urgent" aria-label="紧急" />}
                            {todo.label}
                          </span>
                          <span className="m-todo__count vc-num">{todo.count}</span>
                          <ChevronRight size={15} aria-hidden />
                        </Link>
                      </li>
                    ))}
                  </ul>
                )
              }
            </QueryBlock>
          </section>
          {canReadNotices && (notices.isError || !!notices.data?.items.length) && (
            <section className="vc-panel">
              <div className="vc-panel__head">
                <h2 className="vc-panel__title">平台公告</h2>
                <Link to="/messages" search={{ type: 'platform' }} className="vc-link m-small-link">
                  全部 <ArrowUpRight size={13} aria-hidden />
                </Link>
              </div>
              <QueryBlock query={notices} skeleton={null}>
                {({ items }) => (
                  <ul className="m-notices">
                    {items.slice(0, 3).map((n) => (
                      <li key={n.id}>
                        <p>{n.title}</p>
                        <time className="m-faint">{relativeTime(n.created_at)}</time>
                      </li>
                    ))}
                  </ul>
                )}
              </QueryBlock>
            </section>
          )}
        </div>
      </div>
    </>
  )
}
