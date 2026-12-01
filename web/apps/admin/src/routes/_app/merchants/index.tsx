import { useQuery } from '@tanstack/react-query'
import { createFileRoute } from '@tanstack/react-router'
import { formatDate } from '@cartpilot/api-client'
import { Stars, Tag } from '@cartpilot/ui'
import { Drawer, Input, Segmented, Space, Table } from 'antd'
import { useState } from 'react'
import { ActionButton } from '../../../components/ActionModal'
import { Block, PageHead, Panel } from '../../../components/Block'
import { api, type Paged } from '../../../lib/api'

export const Route = createFileRoute('/_app/merchants/')({ component: MerchantsPage })

interface ShopRow {
  shop_id: string
  name: string
  status: 'active' | 'frozen' | 'terminated'
  rating: number
  application_id: string
  commission_plan_id: string
}
type MerchantDetail = ShopRow & { intro: string; opened_at: string }

const STATUS: Record<ShopRow['status'], { label: string; tone: 'success' | 'danger' | 'neutral' }> = {
  active: { label: '营业中', tone: 'success' },
  frozen: { label: '已冻结', tone: 'danger' },
  terminated: { label: '已清退', tone: 'neutral' },
}

function MerchantsPage() {
  const [q, setQ] = useState('')
  const [status, setStatus] = useState('')
  const [page, setPage] = useState(1)
  const [openId, setOpenId] = useState<string>()
  const query = useQuery({ queryKey: ['merchants', q, status, page], queryFn: () => api<Paged<ShopRow>>('/merchants', { query: { q, status, page } }) })

  return (
    <>
      <PageHead title="商家管理" description="查询平台店铺及营业状态，可按需冻结或解冻店铺。" />
      <div className="adm-toolbar">
        <Input.Search aria-label="搜索店铺" placeholder="店铺名称或编号" allowClear style={{ width: 260 }} onSearch={(v) => { setQ(v); setPage(1) }} />
        <Segmented
          value={status}
          onChange={(v) => { setStatus(v); setPage(1) }}
          options={[{ value: '', label: '全部' }, { value: 'active', label: '营业中' }, { value: 'frozen', label: '已冻结' }, { value: 'terminated', label: '已清退' }]}
        />
      </div>
      <Panel flush>
        <Block query={query} empty={{ when: (d) => d.items.length === 0, title: '没有找到商家', body: '换个关键词或清除状态筛选再试试。' }}>
          {(d) => (
            <Table
              rowKey="shop_id"
              dataSource={d.items}
              onRow={(row) => ({ onClick: () => setOpenId(row.shop_id), style: { cursor: 'pointer' } })}
              pagination={{ current: page, pageSize: d.page_size, total: d.total, onChange: setPage, hideOnSinglePage: true }}
              columns={[
                { title: '店铺', render: (_, r) => <><p className="vc-cell-title">{r.name}</p><p className="vc-cell-sub vc-mono">{r.shop_id}</p></> },
                { title: '评分', dataIndex: 'rating', align: 'right', render: (v: number) => <Stars rating={v} /> },
                { title: '状态', dataIndex: 'status', align: 'right', render: (v: ShopRow['status']) => <Tag tone={STATUS[v].tone}>{STATUS[v].label}</Tag> },
              ]}
            />
          )}
        </Block>
      </Panel>
      <Drawer open={!!openId} onClose={() => setOpenId(undefined)} size={640} title="商家详情" destroyOnHidden>
        {openId && <MerchantDetailView id={openId} />}
      </Drawer>
    </>
  )
}

function MerchantDetailView({ id }: { id: string }) {
  const query = useQuery({ queryKey: ['merchant', id], queryFn: () => api<MerchantDetail>(`/merchants/${id}`) })
  return (
    <Block query={query} rows={8}>
      {(m) => (
        <>
          <div className="adm-row" style={{ justifyContent: 'space-between', alignItems: 'flex-start' }}>
            <div>
              <p className="adm-big">{m.name}</p>
              <p className="adm-muted">{m.intro}</p>
              <p className="adm-faint">开店于 {formatDate(m.opened_at)}</p>
            </div>
            <Tag tone={STATUS[m.status].tone}>{STATUS[m.status].label}</Tag>
          </div>
          <section className="adm-section">
            <dl className="adm-kv">
              <dt>入驻申请编号</dt><dd className="vc-mono">{m.application_id}</dd>
              <dt>佣金方案编号</dt><dd className="vc-mono">{m.commission_plan_id}</dd>
            </dl>
          </section>
          <Space className="adm-section" size={8}>
            {m.status === 'active' && (
              <ActionButton
                perm="merchant:freeze"
                label="冻结店铺"
                buttonProps={{ danger: true }}
                danger
                title={`冻结「${m.name}」`}
                consequence={<>冻结后店铺商品全部下架展示、不能新建商品、<strong>不能发起提现</strong>；已有订单仍需商家履约。</>}
                reason={{ label: '冻结原因', required: true, placeholder: '例如：多次售后拖延，限期整改' }}
                okText="确认冻结"
                submit={(v: { reason: string }, key) => api(`/merchants/${m.shop_id}/freeze`, { method: 'POST', body: v, idempotencyKey: key })}
                successText="店铺已冻结"
              />
            )}
            {m.status === 'frozen' && (
              <ActionButton
                perm="merchant:freeze"
                label="解冻店铺"
                buttonProps={{ type: 'primary' }}
                title={`解冻「${m.name}」`}
                consequence="解冻后店铺恢复营业，商品重新展示，可正常提现。"
                reason={{ label: '解冻原因', required: true, placeholder: '例如：整改完成，复核通过' }}
                okText="确认解冻"
                submit={(v: { reason: string }, key) => api(`/merchants/${m.shop_id}/unfreeze`, { method: 'POST', body: v, idempotencyKey: key })}
                successText="店铺已解冻"
              />
            )}
          </Space>
        </>
      )}
    </Block>
  )
}
