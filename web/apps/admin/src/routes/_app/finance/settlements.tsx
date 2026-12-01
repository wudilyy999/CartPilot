import { useQuery } from '@tanstack/react-query'
import { createFileRoute } from '@tanstack/react-router'
import { formatCents, formatTime } from '@cartpilot/api-client'
import type { SettlementBatch } from '@cartpilot/contracts'
import { Tag } from '@cartpilot/ui'
import { Drawer, Table } from 'antd'
import { useState } from 'react'
import { ActionButton } from '../../../components/ActionModal'
import { Block, PageHead, Panel } from '../../../components/Block'
import { api, type Paged } from '../../../lib/api'

export const Route = createFileRoute('/_app/finance/settlements')({ component: SettlementsPage })

interface Statement {
  shop_id: string
  shop_name: string
  order_count: number
  gross_cents: number
  commission_cents: number
  refund_cents: number
  subsidy_cents: number
  net_cents: number
}
type BatchDetail = SettlementBatch & { approved_by?: string; statements: Statement[] }

function SettlementsPage() {
  const [page, setPage] = useState(1)
  const [openId, setOpenId] = useState<string>()
  const query = useQuery({ queryKey: ['settlements', page], queryFn: () => api<Paged<SettlementBatch>>('/finance/settlement-batches', { query: { page } }) })

  return (
    <>
      <PageHead title="结算" description="每日 03:00 按 T+7 生成结算批次。审核通过后，各商家待结算金额转入可提现余额。金额均为结算服务计算结果。" />
      <Panel flush>
        <Block query={query} empty={{ when: (d) => d.items.length === 0, title: '还没有结算批次', body: '结算批次由定时任务每日生成。' }}>
          {(d) => (
            <Table
              rowKey="id"
              dataSource={d.items}
              onRow={(r) => ({ onClick: () => setOpenId(r.id), style: { cursor: 'pointer' } })}
              pagination={{ current: page, pageSize: d.page_size, total: d.total, onChange: setPage, hideOnSinglePage: true }}
              columns={[
                { title: '批次', dataIndex: 'id', render: (v: string) => <span className="vc-mono">{v}</span> },
                { title: '结算范围', dataIndex: 'period' },
                { title: '商家数', dataIndex: 'shop_count', align: 'right', render: (v: number) => <span className="adm-num">{v}</span> },
                { title: '应结净额', dataIndex: 'net_cents', align: 'right', render: (v: number) => <span className="adm-num">{formatCents(v)}</span> },
                { title: '生成时间', dataIndex: 'created_at', render: (v: string) => <span className="adm-num adm-muted">{formatTime(v)}</span> },
                { title: '状态', dataIndex: 'status', align: 'right', render: (v: SettlementBatch['status']) => (v === 'settled' ? <Tag tone="success">已结算</Tag> : <Tag tone="accent">待审核</Tag>) },
              ]}
            />
          )}
        </Block>
      </Panel>
      <Drawer open={!!openId} onClose={() => setOpenId(undefined)} size={880} title="结算批次" destroyOnHidden>
        {openId && <BatchView id={openId} />}
      </Drawer>
    </>
  )
}

function BatchView({ id }: { id: string }) {
  const query = useQuery({ queryKey: ['settlement', id], queryFn: () => api<BatchDetail>(`/finance/settlement-batches/${id}`) })
  return (
    <Block query={query} rows={6}>
      {(b) => (
        <>
          <div className="adm-row" style={{ justifyContent: 'space-between', alignItems: 'flex-end' }}>
            <div>
              <p className="vc-mono">{b.id}</p>
              <p className="adm-big">{formatCents(b.net_cents)}</p>
              <p className="adm-faint">{b.period} · {b.shop_count} 家商家{b.approved_by && ` · ${b.approved_by} 审核`}</p>
            </div>
            {b.status === 'pending_review' ? (
              <ActionButton
                perm="finance:settlement:approve"
                label="审核通过"
                buttonProps={{ type: 'primary' }}
                danger
                title={`审核结算批次 ${b.id}`}
                consequence={<>通过后 {b.shop_count} 家商家合计 <strong>{formatCents(b.net_cents)}</strong> 由待结算转入可提现，商家可立即发起提现。此操作不可撤销。</>}
                okText="确认结算"
                submit={(_: object, key) => api(`/finance/settlement-batches/${b.id}/approve`, { method: 'POST', idempotencyKey: key })}
                successText="批次已结算"
              />
            ) : (
              <Tag tone="success">已结算</Tag>
            )}
          </div>
          <section className="adm-section">
            <h3 className="adm-section__title">商家结算单</h3>
            <Table
              size="small"
              rowKey="shop_id"
              pagination={false}
              dataSource={b.statements}
              columns={[
                { title: '商家', dataIndex: 'shop_name' },
                { title: '订单', dataIndex: 'order_count', align: 'right', render: (v: number) => <span className="adm-num">{v}</span> },
                { title: '货款', dataIndex: 'gross_cents', align: 'right', render: (v: number) => <span className="adm-num">{formatCents(v)}</span> },
                { title: '佣金', dataIndex: 'commission_cents', align: 'right', render: (v: number) => <span className="adm-num">{formatCents(-v)}</span> },
                { title: '退款', dataIndex: 'refund_cents', align: 'right', render: (v: number) => <span className="adm-num">{formatCents(-v)}</span> },
                { title: '平台补贴', dataIndex: 'subsidy_cents', align: 'right', render: (v: number) => <span className="adm-num">{formatCents(v)}</span> },
                { title: '应结净额', dataIndex: 'net_cents', align: 'right', render: (v: number) => <strong className="adm-num">{formatCents(v)}</strong> },
              ]}
            />
          </section>
        </>
      )}
    </Block>
  )
}
