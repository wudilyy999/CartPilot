import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { createFileRoute } from '@tanstack/react-router'
import { ApiError, formatCents, formatTime } from '@cartpilot/api-client'
import { Tag } from '@cartpilot/ui'
import { Alert, Button, Form, Input, Modal, Segmented, Space, Table } from 'antd'
import { useState } from 'react'
import { ActionButton } from '../../../components/ActionModal'
import { Block, PageHead, Panel } from '../../../components/Block'
import { api, type Paged } from '../../../lib/api'

export const Route = createFileRoute('/_app/finance/withdrawals')({ component: WithdrawalsPage })

type Status = 'pending_review' | 'approved' | 'paying' | 'failed' | 'paid' | 'rejected'
type Row = {
  id: string
  shop_id: string
  amount_cents: number
  status: Status
  created_at: string
  review_request_id?: string
  reviewer_id?: string
  reviewed_at?: string
  reason?: string
}

const STATUS: Record<Status, { label: string; tone: 'accent' | 'success' | 'danger' | 'neutral' }> = {
  pending_review: { label: '待审核', tone: 'accent' },
  approved: { label: '已通过，待打款', tone: 'neutral' },
  paying: { label: '打款中', tone: 'accent' },
  failed: { label: '打款失败，已退回', tone: 'danger' },
  paid: { label: '已打款', tone: 'success' },
  rejected: { label: '已驳回', tone: 'danger' },
}

function ReviewLookup() {
  const [open, setOpen] = useState(false)
  const client = useQueryClient()
  const lookup = useMutation({
    mutationFn: (requestID: string) => api<Row>('/finance/withdrawals/operations/' + encodeURIComponent(requestID)),
    onSuccess: () => { void client.invalidateQueries({ queryKey: ['withdrawals'] }) },
  })
  return (
    <>
      <Button onClick={() => setOpen(true)}>按请求号核对审核</Button>
      <Modal open={open} title="核对提现审核结果" footer={null} destroyOnHidden
        onCancel={() => { setOpen(false); lookup.reset() }}>
        <p>输入审核返回的原请求号。查询不会重新审核或发起打款。</p>
        <Form<{ request_id: string }> layout="vertical" onFinish={(v) => lookup.mutate(v.request_id)}>
          <Form.Item name="request_id" label="原审计请求号"
            rules={[{ required: true, pattern: /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/, message: '请输入完整的原审计请求号' }]}>
            <Input maxLength={36} />
          </Form.Item>
          <Button type="primary" htmlType="submit" loading={lookup.isPending}>查询</Button>
        </Form>
        {lookup.error && (
          <Alert type="warning" showIcon title={lookup.error instanceof ApiError && lookup.error.status === 404
            ? '暂未查到此请求的审核结果，不能据此判断审核失败。请稍后复查。' : lookup.error.message} />
        )}
        {lookup.data && (
          <Alert type={lookup.data.status === 'failed' || lookup.data.status === 'rejected' ? 'warning' : 'success'} showIcon title={STATUS[lookup.data.status].label}
            description={<>提现单 {lookup.data.id} · 店铺 {lookup.data.shop_id} · {formatCents(lookup.data.amount_cents)}<br />
              请求号 {lookup.data.review_request_id}{lookup.data.reason && <><br />驳回原因：{lookup.data.reason}</>}</>} />
        )}
      </Modal>
    </>
  )
}

function WithdrawalsPage() {
  const [status, setStatus] = useState<Status | ''>('pending_review')
  const [shopID, setShopID] = useState('')
  const [page, setPage] = useState(1)
  const query = useQuery({
    queryKey: ['withdrawals', status, shopID, page],
    refetchInterval: (q) => q.state.data?.items.some((r) => r.status === 'approved' || r.status === 'paying') ? 10_000 : false,
    queryFn: () => api<Paged<Row>>('/finance/withdrawals', { query: { status, shop_id: shopID, page } }),
  })

  return (
    <>
      <PageHead title="提现审核" description="审核通过后由模拟通道打款。等待回执期间资金保持冻结，审核驳回或打款失败后退回原店铺可提现余额。" />
      <div className="adm-toolbar">
        <Segmented<Status | ''>
          value={status}
          onChange={(v) => { setStatus(v); setPage(1) }}
          options={[...Object.entries(STATUS).map(([value, { label }]) => ({ value: value as Status, label })), { value: '', label: '全部' }]}
        />
        <Input.Search aria-label="店铺 ID" placeholder="按店铺 ID 查询" allowClear
          style={{ width: 220 }} onSearch={(value) => { setShopID(value.trim()); setPage(1) }} />
        <ReviewLookup />
      </div>
      <Panel flush>
        <Block query={query} empty={{
          when: (d) => d.items.length === 0, title: '没有符合条件的提现单', body: '可切换状态或查询其他店铺。',
          action: page > 1 && <Button onClick={() => setPage(1)}>返回第一页</Button>,
        }}>
          {(d) => (
            <Table
              rowKey="id"
              dataSource={d.items}
              pagination={{ current: d.page, pageSize: d.page_size, total: d.total, onChange: setPage, hideOnSinglePage: true, showSizeChanger: false }}
              columns={[
                { title: '提现单', render: (_, r) => <><p className="vc-cell-title">店铺 {r.shop_id}</p><p className="vc-cell-sub vc-mono">{r.id}</p></> },
                { title: '金额', dataIndex: 'amount_cents', align: 'right', render: (v: number) => <strong className="adm-num">{formatCents(v)}</strong> },
                { title: '申请时间', dataIndex: 'created_at', render: (v: string) => <span className="adm-num adm-muted">{formatTime(v)}</span> },
                { title: '状态', render: (_, r) => <><Tag tone={STATUS[r.status].tone}>{STATUS[r.status].label}</Tag>{r.reason && <p className="vc-cell-sub">{r.reason}</p>}</> },
                { title: '审核记录', render: (_, r) => r.review_request_id && <><p className="vc-cell-title">审核员 {r.reviewer_id} · {formatTime(r.reviewed_at!)}</p><p className="vc-cell-sub vc-mono">{r.review_request_id}</p></> },
                {
                  title: '操作',
                  align: 'right',
                  render: (_, r) => r.status === 'pending_review' && (
                    <Space size={0}>
                      <ActionButton
                        perm="finance:withdraw:approve"
                        label="通过"
                        buttonProps={{ type: 'link', size: 'small' }}
                        title={`通过店铺 ${r.shop_id} 的提现`}
                        consequence={`通过后 ${formatCents(r.amount_cents)} 将保持冻结，交由模拟通道打款。`}
                        okText="确认通过"
                        autoRetry={false}
                        submit={(_: object, key) => api<Row>(`/finance/withdrawals/${r.id}/decision`, { method: 'POST', body: { shop_id: r.shop_id, decision: 'approve' }, idempotencyKey: key })}
                        successText="已通过，待打款"
                      />
                      <ActionButton
                        perm="finance:withdraw:approve"
                        label="驳回"
                        buttonProps={{ type: 'link', size: 'small', danger: true }}
                        danger
                        title={`驳回店铺 ${r.shop_id} 的提现`}
                        consequence={`驳回后 ${formatCents(r.amount_cents)} 将退回原店铺的可提现余额。`}
                        reason={{ label: '驳回原因', required: true }}
                        okText="确认驳回"
                        autoRetry={false}
                        submit={(v: { reason: string }, key) => api<Row>(`/finance/withdrawals/${r.id}/decision`, { method: 'POST', body: { shop_id: r.shop_id, decision: 'reject', reason: v.reason }, idempotencyKey: key })}
                        successText="已驳回，余额已退回"
                      />
                    </Space>
                  ),
                },
              ]}
            />
          )}
        </Block>
      </Panel>
    </>
  )
}
