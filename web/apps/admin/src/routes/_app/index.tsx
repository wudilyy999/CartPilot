import { useQuery } from '@tanstack/react-query'
import { Link, createFileRoute } from '@tanstack/react-router'
import { formatCents, relativeTime } from '@cartpilot/api-client'
import type { AdminDashboard } from '@cartpilot/contracts'
import { Tag } from '@cartpilot/ui'
import { Table } from 'antd'
import { Block, PageHead, Panel } from '../../components/Block'
import { Chart } from '../../components/Chart'
import { usePermissions } from '../../lib/access'
import { api } from '../../lib/api'
import { count, percent } from '../../lib/format'

export const Route = createFileRoute('/_app/')({ component: DashboardPage })

const time = new Intl.DateTimeFormat('zh-CN', { hour: '2-digit', minute: '2-digit', hour12: false })

function DashboardPage() {
  const query = useQuery({ queryKey: ['dashboard'], queryFn: () => api<AdminDashboard>('/dashboard/realtime'), refetchInterval: 5000 })
  const permissions = usePermissions()
  return (
    <>
      <PageHead
        title="运营看板"
        description={query.data ? `每 5 秒刷新 · 最近更新 ${time.format(query.dataUpdatedAt)}` : '实时交易、秒杀与系统健康'}
      />
      <Block query={query} rows={6} height={96}>
        {(d) => (
          <div className="adm-stack">
            <div className="vc-kpis">
              <div className="vc-kpi">
                <p className="vc-kpi__label">今日 GMV</p>
                <p className="vc-kpi__value">{formatCents(d.gmv_today_cents, { compact: true })}</p>
                <p className="vc-kpi__delta">{formatCents(d.gmv_today_cents)}</p>
              </div>
              <div className="vc-kpi">
                <p className="vc-kpi__label">今日订单</p>
                <p className="vc-kpi__value">{count(d.orders_today)}</p>
                <p className="vc-kpi__delta">最近 1 分钟 {count(d.minute_series.at(-1)!.orders)} 单</p>
              </div>
              <div className="vc-kpi">
                <p className="vc-kpi__label">支付成功率</p>
                <p className="vc-kpi__value">{d.pay_success_rate === null ? '—' : percent(d.pay_success_rate)}</p>
                <p className="vc-kpi__delta">{d.pay_success_rate === null ? '今日暂无交易' : '今日创建交易中已确认支付'}</p>
              </div>
              <div className="vc-kpi">
                <p className="vc-kpi__label">售后率</p>
                <p className="vc-kpi__value">{d.aftersale_rate === null ? '—' : percent(d.aftersale_rate)}</p>
                <p className="vc-kpi__delta">{d.aftersale_rate === null ? '售后统计暂不可用' : '当日售后申请 / 完成订单'}</p>
              </div>
            </div>

            <div className="adm-grid adm-grid--main">
              <Panel title="实时交易" hint="最近 60 分钟，按分钟汇总">
                <Chart
                  height={280}
                  option={(p) => ({
                    grid: { left: 8, right: 8, top: 36, bottom: 4, containLabel: true },
                    legend: { top: 0, right: 0, itemWidth: 10, itemHeight: 10, icon: 'roundRect', textStyle: { color: p.text } },
                    xAxis: { type: 'category', data: d.minute_series.map((m) => time.format(new Date(m.minute))), axisLine: { lineStyle: { color: p.line } }, axisTick: { show: false }, axisLabel: { interval: 9 } },
                    yAxis: [
                      { type: 'value', splitLine: { lineStyle: { color: p.line } }, axisLabel: { formatter: (v: number) => `${v / 10_000}万` } },
                      { type: 'value', splitLine: { show: false } },
                    ],
                    series: [
                      { name: 'GMV（元）', type: 'line', smooth: true, showSymbol: false, data: d.minute_series.map((m) => m.gmv_cents / 100), lineStyle: { width: 2, color: p.accent }, itemStyle: { color: p.accent }, areaStyle: { color: { type: 'linear', x: 0, y: 0, x2: 0, y2: 1, colorStops: [{ offset: 0, color: p.accent + '33' }, { offset: 1, color: p.accent + '00' }] } } },
                      { name: '订单', type: 'bar', yAxisIndex: 1, data: d.minute_series.map((m) => m.orders), barWidth: '45%', itemStyle: { color: p.muted, opacity: 0.45, borderRadius: [2, 2, 0, 0] } },
                    ],
                  })}
                />
              </Panel>
              <Panel title="秒杀实时" hint={d.flash_live ? d.flash_live.session : '当前没有进行中的场次'} extra={permissions.includes('marketing:view') && <Link to="/marketing/campaigns" className="vc-link">查看场次</Link>}>
                {d.flash_live ? (
                  <>
                    <p className="adm-big">
                      {count(d.flash_live.sold)}
                      <span className="adm-faint"> / {count(d.flash_live.total)} 件已售</span>
                    </p>
                    <div className="adm-meter" style={{ margin: '12px 0 18px' }}>
                      <span style={{ width: `${(d.flash_live.sold / d.flash_live.total) * 100}%` }} />
                    </div>
                    <dl className="adm-stat-list">
                      <div className="adm-stat"><dt>令牌请求</dt><dd>{count(d.flash_live.requests)}</dd></div>
                      <div className="adm-stat"><dt>通过风控与限流</dt><dd>{count(d.flash_live.passed)}</dd></div>
                      <div className="adm-stat"><dt>拦截率</dt><dd>{percent(1 - d.flash_live.passed / d.flash_live.requests)}</dd></div>
                    </dl>
                  </>
                ) : (
                  <p className="adm-muted">暂无进行中的秒杀。</p>
                )}
              </Panel>
            </div>

            <div className="adm-grid adm-grid--main adm-grid--top">
              <Panel title="服务健康" hint={d.degraded?.includes('prometheus') ? '监控数据暂不可用' : '错误率与 P99 来自监控，5 分钟窗口'} flush>
                <Table
                  size="small"
                  rowKey="service"
                  pagination={false}
                  dataSource={d.health}
                  columns={[
                    { title: '服务', dataIndex: 'service', render: (v: string) => <span className="vc-mono">{v}</span> },
                    { title: '错误率', dataIndex: 'error_rate', align: 'right', render: (v: number) => <span className={v >= 0.01 ? 'adm-num adm-warn' : 'adm-num'}>{percent(v, 2)}</span> },
                    { title: 'P99', dataIndex: 'p99_ms', align: 'right', render: (v: number) => <span className="adm-num">{count(v)} ms</span> },
                    {
                      title: '状态',
                      dataIndex: 'status',
                      align: 'right',
                      render: (v: AdminDashboard['health'][number]['status']) => (
                        <span className={`vc-dot ${v === 'ok' ? 'adm-ok' : v === 'warn' ? 'adm-warn' : 'adm-bad'}`}>{{ ok: '正常', warn: '关注', down: '故障' }[v]}</span>
                      ),
                    },
                  ]}
                />
              </Panel>
              <div className="adm-stack">
                <Panel title="消息与死信" extra={permissions.includes('ops:mq:view') && <Link to="/ops/messages" className="vc-link">处理</Link>}>
                  {d.mq ? <dl className="adm-stat-list">
                    <div className="adm-stat"><dt>消费积压</dt><dd className={d.mq.backlog > 1000 ? 'adm-warn' : undefined}>{count(d.mq.backlog)} 条</dd></div>
                    <div className="adm-stat"><dt>待处理死信</dt><dd className={d.mq.dead_letters > 0 ? 'adm-bad' : undefined}>{d.mq.dead_letters} 条</dd></div>
                    <div className="adm-stat"><dt>本地消息表待投递</dt><dd>{count(d.mq.outbox_pending)} 条</dd></div>
                    <div className="adm-stat"><dt>最久未投递</dt><dd className={d.mq.outbox_oldest_s > 60 ? 'adm-warn' : undefined}>{d.mq.outbox_oldest_s} 秒</dd></div>
                  </dl> : <p className="adm-muted">消息监控暂不可用。</p>}
                </Panel>
                <Panel title="告警" hint={d.degraded?.includes('alerts') ? undefined : `${d.alerts.length} 条进行中`}>
                  {d.degraded?.includes('alerts') ? <p className="adm-muted">告警数据暂不可用。</p> : d.alerts.length === 0 ? (
                    <p className="adm-muted">没有进行中的告警。</p>
                  ) : (
                    <div className="adm-list">
                      {d.alerts.map((a) => (
                        <div key={a.id} className="adm-list__item">
                          <span className={`adm-level adm-level--${a.level}`} aria-hidden />
                          <div className="adm-list__main">
                            <p className="adm-list__title">{a.title}</p>
                            <p className="adm-list__meta">{relativeTime(a.time)}</p>
                          </div>
                          <Tag tone={a.level === 'critical' ? 'danger' : 'neutral'}>{{ info: '提示', warning: '警告', critical: '严重' }[a.level]}</Tag>
                        </div>
                      ))}
                    </div>
                  )}
                </Panel>
              </div>
            </div>
          </div>
        )}
      </Block>
    </>
  )
}
