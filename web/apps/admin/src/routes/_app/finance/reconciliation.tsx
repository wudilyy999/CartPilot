import { useQuery } from '@tanstack/react-query'
import { createFileRoute } from '@tanstack/react-router'
import { formatCents, formatTime } from '@cartpilot/api-client'
import type { ReconciliationDay } from '@cartpilot/contracts'
import { EmptyState, Tag } from '@cartpilot/ui'
import { Form, Radio, Select, Table } from 'antd'
import { useState } from 'react'
import { ActionButton } from '../../../components/ActionModal'
import { Block, PageHead, Panel } from '../../../components/Block'
import { api } from '../../../lib/api'
import { count } from '../../../lib/format'

export const Route = createFileRoute('/_app/finance/reconciliation')({ component: ReconciliationPage })

type Discrepancy = ReconciliationDay['discrepancies'][number] & { resolved_by?: string; resolved_at?: string }

const TYPE: Record<Discrepancy['type'], { label: string; hint: string }> = {
  long: { label: '长款', hint: '通道有、平台无：可能是支付回调丢失' },
  short: { label: '短款', hint: '平台有、通道无：需与通道核实' },
  amount: { label: '金额不符', hint: '双方都有但金额不同' },
}

function ReconciliationPage() {
  const [date, setDate] = useState<string>()
  const query = useQuery({ queryKey: ['reconciliation', date], queryFn: () => api<{ dates: string[]; day: ReconciliationDay | null }>('/finance/reconciliation', { query: { date } }) })

  return (
    <>
      <PageHead
        title="资金对账"
        description="每日 02:30 拉取支付通道账单与平台支付流水逐笔核对。差异处理需写明原因，记入审计。"
        actions={query.data && <Select aria-label="对账日期" style={{ width: 160 }} value={date ?? query.data.dates[0]} onChange={setDate} options={query.data.dates.map((d) => ({ value: d, label: d }))} />}
      />
      <Block query={query} rows={4} height={96}>
        {({ day }) =>
          day === null ? (
            <Panel><EmptyState title="当日对账尚未完成" body="对账任务每日 02:30 运行，完成后显示结果。" /></Panel>
          ) : (
            <div className="adm-stack">
              <div className="vc-kpis">
                <div className="vc-kpi"><p className="vc-kpi__label">平台流水</p><p className="vc-kpi__value">{count(day.platform_count)}</p><p className="vc-kpi__delta">笔</p></div>
                <div className="vc-kpi"><p className="vc-kpi__label">通道账单</p><p className="vc-kpi__value">{count(day.channel_count)}</p><p className="vc-kpi__delta">笔</p></div>
                <div className="vc-kpi"><p className="vc-kpi__label">已匹配</p><p className="vc-kpi__value">{count(day.matched)}</p><p className="vc-kpi__delta">笔</p></div>
                <div className="vc-kpi">
                  <p className="vc-kpi__label">待处理差异</p>
                  <p className="vc-kpi__value">{day.discrepancies.filter((x) => x.status === 'open').length}</p>
                  <p className="vc-kpi__delta">共 {day.discrepancies.length} 笔差异</p>
                </div>
              </div>
              <Panel title="差异明细" hint={`${day.date} 对账结果`} flush>
                <Table<Discrepancy>
                  rowKey="id"
                  pagination={false}
                  dataSource={day.discrepancies}
                  locale={{ emptyText: '当日全部匹配，没有差异' }}
                  columns={[
                    { title: '类型', dataIndex: 'type', render: (v: Discrepancy['type']) => <><p className="vc-cell-title">{TYPE[v].label}</p><p className="vc-cell-sub">{TYPE[v].hint}</p></> },
                    { title: '支付单号', dataIndex: 'payment_no', render: (v: string) => <span className="vc-mono">{v}</span> },
                    { title: '平台金额', dataIndex: 'platform_cents', align: 'right', render: (v?: number) => (v === undefined ? <span className="adm-faint">无记录</span> : <span className="adm-num">{formatCents(v)}</span>) },
                    { title: '通道金额', dataIndex: 'channel_cents', align: 'right', render: (v?: number) => (v === undefined ? <span className="adm-faint">无记录</span> : <span className="adm-num">{formatCents(v)}</span>) },
                    {
                      title: '处理',
                      render: (_, r) =>
                        r.status === 'resolved' ? (
                          <><p>{r.resolution}</p>{r.resolved_by && <p className="vc-cell-sub">{r.resolved_by} · {formatTime(r.resolved_at!)}</p>}</>
                        ) : (
                          <Tag tone="danger">待处理</Tag>
                        ),
                    },
                    {
                      title: '',
                      align: 'right',
                      render: (_, r) =>
                        r.status === 'open' && (
                          <ActionButton<{ action: 'backfill' | 'refund' | 'verified'; reason: string }, unknown>
                            perm="finance:reconcile:resolve"
                            label="处理"
                            buttonProps={{ type: 'link', size: 'small' }}
                            danger
                            title={`处理差异 ${r.payment_no}`}
                            consequence={r.type === 'long' ? '补单会把通道收款记为对应订单支付成功；原路退款会把款项退回买家。两者都会产生资金流水，不可撤销。' : '短款与金额不符须先与通道核实，平台侧只能标记为已核实。'}
                            initialValues={{ action: r.type === 'long' ? 'backfill' : 'verified' }}
                            reason={{ label: '处理原因', required: true, placeholder: '核实过程与依据' }}
                            okText="确认处理"
                            submit={(v, key) => api(`/finance/reconciliation/discrepancies/${r.id}/resolve`, { method: 'POST', body: v, idempotencyKey: key })}
                            successText="差异已处理"
                          >
                            <Form.Item name="action" label="处理方式">
                              <Radio.Group
                                options={
                                  r.type === 'long'
                                    ? [{ value: 'backfill', label: '补单' }, { value: 'refund', label: '原路退款' }, { value: 'verified', label: '标记为已核实' }]
                                    : [{ value: 'verified', label: '标记为已核实' }]
                                }
                              />
                            </Form.Item>
                          </ActionButton>
                        ),
                    },
                  ]}
                />
              </Panel>
            </div>
          )
        }
      </Block>
    </>
  )
}
