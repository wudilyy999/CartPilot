import { useQuery, useQueryClient } from '@tanstack/react-query'
import { createFileRoute } from '@tanstack/react-router'
import { formatCents, formatTime } from '@cartpilot/api-client'
import type { FlashRegistration, PagedList } from '@cartpilot/contracts'
import { Note, ProductImage, Skeleton, Tag } from '@cartpilot/ui'
import { App, Button, Form, Input, InputNumber, Modal, Pagination, Select, Table } from 'antd'
import { Zap } from 'lucide-react'
import { useState } from 'react'
import { Empty, QueryBlock, TableSkeleton, WriteNotice } from '../../../components/state'
import { api } from '../../../lib/api'
import { useCan } from '../../../lib/me'
import { toCents, toYuanInput } from '../../../lib/money'
import { useWrite } from '../../../lib/write'

type Session = { id: string; title: string; starts_at: string; ends_at: string; register_deadline: string; open: boolean; registered: number }
type SkuOption = { sku_id: string; title: string; spec_label: string; price_cents: number; available: number }

const REG_STATUS: Record<FlashRegistration['status'], [string, 'accent' | 'success' | 'danger' | 'neutral']> = { allocating: ['库存划拨中', 'neutral'], closed: ['历史场次已结束', 'neutral'], pending: ['审核中', 'accent'], approved: ['已通过', 'success'], rejected: ['未通过', 'danger'] }

export const Route = createFileRoute('/_app/marketing/flash')({ component: Flash })

function Flash() {
  const can = useCan()
  const [registering, setRegistering] = useState<Session>()
  const [sessionPage, setSessionPage] = useState(1)
  const [registrationPage, setRegistrationPage] = useState(1)
  const sessions = useQuery({ queryKey: ['flash-sessions', sessionPage], queryFn: () => api<{ server_time: string; items: Session[]; total?: number; page_size?: number }>('/flash-sales/sessions', { query: { page: sessionPage } }) })
  const registrations = useQuery({ queryKey: ['flash-registrations', registrationPage], queryFn: () => api<{ items: FlashRegistration[]; total?: number; page_size?: number }>('/flash-sales/registrations', { query: { page: registrationPage } }) })

  return (
    <>
      <div className="vc-page-head">
        <div>
          <h1>秒杀报名</h1>
          <p>平台统一排期，开场前 30 分钟截止报名。报名时活动库存从普通库存划拨，审核未通过会退回。</p>
        </div>
      </div>
      <section className="vc-panel">
        <div className="vc-panel__head">
          <h2 className="vc-panel__title">平台场次</h2>
          {sessions.data && <span className="vc-panel__hint">时间以服务器为准：{formatTime(sessions.data.server_time)}</span>}
        </div>
        <QueryBlock
          query={sessions}
          skeleton={
            <div className="m-sessions">
              {[0, 1, 2, 3].map((i) => (
                <Skeleton key={i} height={132} radius={14} />
              ))}
            </div>
          }
        >
          {(data) =>
            data.items.length === 0 ? (
              <Empty title="暂时没有可报名的场次" body="平台发布新场次后会在消息中通知。" />
            ) : (
              <div className="m-sessions">
                {data.items.map((s) => (
                  <div key={s.id} className={`m-session${s.open ? '' : ' is-closed'}`}>
                    <div className="m-row" style={{ gap: 8 }}>
                      <Zap size={15} aria-hidden className="m-session__icon" />
                      <span className="m-session__title">{s.title}</span>
                    </div>
                    <p className="m-session__time vc-num">
                      {formatTime(s.starts_at)} – {formatTime(s.ends_at).slice(-5)}
                    </p>
                    <p className="m-faint">{s.open ? `报名截止 ${formatTime(s.register_deadline)}` : '已截止报名'}</p>
                    <div className="m-row m-session__foot">
                      <span className="m-faint">{s.registered > 0 ? `已报名 ${s.registered} 个规格` : '未报名'}</span>
                      <span className="m-gap" />
                      {s.open && can('marketing.edit') && (
                        <Button size="small" type={s.registered ? 'default' : 'primary'} onClick={() => setRegistering(s)}>
                          报名
                        </Button>
                      )}
                    </div>
                  </div>
                ))}
              </div>
            )
          }
        </QueryBlock>
        <Pagination current={sessionPage} pageSize={sessions.data?.page_size} total={sessions.data?.total ?? 0} onChange={setSessionPage} showSizeChanger={false} hideOnSinglePage />
      </section>
      <section className="vc-panel m-panel-flush">
        <div className="vc-panel__head" style={{ padding: '18px 16px 4px' }}>
          <h2 className="vc-panel__title">我的报名</h2>
        </div>
        <QueryBlock query={registrations} skeleton={<TableSkeleton rows={3} />}>
          {(data) =>
            data.items.length === 0 ? (
              <Empty title="还没有报名记录" body="选择上方场次报名，审核通过后商品会出现在秒杀会场。" />
            ) : (
              <Table<FlashRegistration>
                rowKey="id"
                dataSource={data.items}
                pagination={false}
                columns={[
                  {
                    title: '商品规格',
                    render: (_, r) => (
                      <div className="m-thumb-cell">
                        <ProductImage image={r.image} alt="" />
                        <div>
                          <p className="vc-cell-title">{r.sku_label}</p>
                          <p className="vc-cell-sub">{r.session.title}</p>
                        </div>
                      </div>
                    ),
                  },
                  { title: '秒杀价', dataIndex: 'flash_price_cents', width: 110, align: 'right', render: (v: number) => <span className="m-money" style={{ color: 'var(--vc-deal)', fontWeight: 600 }}>{formatCents(v)}</span> },
                  { title: '活动库存', dataIndex: 'quantity', width: 100, align: 'right', render: (v: number) => <span className="vc-num">{v}</span> },
                  { title: '每人限购', dataIndex: 'per_user_limit', width: 90, align: 'right', render: (v: number) => <span className="vc-num">{v}</span> },
                  { title: '开场', width: 120, render: (_, r) => <span className="m-muted vc-num">{formatTime(r.session.starts_at)}</span> },
                  {
                    title: '状态',
                    width: 180,
                    render: (_, r) => (
                      <div className="m-status-cell">
                        <Tag tone={REG_STATUS[r.status][1]}>{REG_STATUS[r.status][0]}</Tag>
                        {r.reject_reason && <span className="vc-cell-sub">{r.reject_reason}</span>}
                      </div>
                    ),
                  },
                ]}
              />
            )
          }
        </QueryBlock>
        <Pagination current={registrationPage} pageSize={registrations.data?.page_size} total={registrations.data?.total ?? 0} onChange={setRegistrationPage} showSizeChanger={false} hideOnSinglePage />
      </section>
      {registering && <RegisterModal session={registering} onClose={() => setRegistering(undefined)} />}
    </>
  )
}

function RegisterModal({ session, onClose }: { session: Session; onClose: () => void }) {
  const queryClient = useQueryClient()
  const { message } = App.useApp()
  const [form] = Form.useForm<{ sku_id: string; price: number; quantity: number; per_user_limit: number }>()
  const skuId = Form.useWatch('sku_id', form)
  const [keyword, setKeyword] = useState('')
  const [page, setPage] = useState(1)
  const skus = useQuery({
    queryKey: ['flash-sku-options', keyword, page],
    queryFn: () => api<PagedList<SkuOption>>('/flash-sales/skus', { query: { q: keyword, page, page_size: 20 } }),
  })
  const sku = skus.data?.items.find((s) => s.sku_id === skuId)
  const register = useWrite(
    (input: object, key) => api<FlashRegistration>(`/flash-sales/sessions/${session.id}/registrations`, { method: 'POST', body: input, idempotencyKey: key }),
    () => {
      message.success('已提交报名，活动库存已从普通库存划拨')
      void queryClient.invalidateQueries({ queryKey: ['flash-sessions'] })
      void queryClient.invalidateQueries({ queryKey: ['flash-registrations'] })
      void queryClient.invalidateQueries({ queryKey: ['inventory'] })
      onClose()
    },
  )
  return (
    <Modal
      open
      width={560}
      title={`报名 · ${session.title}`}
      okText="提交报名"
      onCancel={onClose}
      confirmLoading={register.pending}
      destroyOnHidden
      onOk={() => void form.validateFields().then((v) => register.run({ sku_id: v.sku_id, flash_price_cents: toCents(v.price), quantity: v.quantity, per_user_limit: v.per_user_limit }))}
    >
      <Note>
        开场 {formatTime(session.starts_at)}，报名截止 {formatTime(session.register_deadline)}。提交后活动库存立即从普通库存划出，审核未通过会退回。
      </Note>
      <Form form={form} layout="vertical" requiredMark={false} initialValues={{ per_user_limit: 1 }} disabled={register.pending} style={{ marginTop: 16 }}>
        <Input.Search placeholder="搜索商品、规格或编码" aria-label="搜索报名规格" allowClear onSearch={(q) => { setKeyword(q.trim()); setPage(1); form.resetFields(['sku_id']) }} />
        <Form.Item name="sku_id" label="商品规格" rules={[{ required: true, message: '请选择商品规格' }]}>
          <Select
            loading={skus.isPending}
            placeholder="选择在售商品的规格"
            options={skus.data?.items.map((s) => ({ value: s.sku_id, label: `${s.title} · ${s.spec_label}`, disabled: s.available === 0 }))}
          />
        </Form.Item>
        <QueryBlock query={skus} skeleton={null}>{(data) => <Pagination current={page} total={data.total} pageSize={20} showSizeChanger={false} hideOnSinglePage onChange={(p) => { setPage(p); form.resetFields(['sku_id']) }} />}</QueryBlock>
        {sku && (
          <p className="m-faint" style={{ margin: '-12px 0 16px' }}>
            日常价 {formatCents(sku.price_cents)} · 可售库存 {sku.available}
          </p>
        )}
        <div className="m-form-grid" style={{ gridTemplateColumns: '1fr 1fr 1fr' }}>
          <Form.Item
            name="price"
            label="秒杀价（元）"
            extra="须低于日常价"
            rules={[{ required: true, message: '请填写秒杀价' }, { validator: (_, value: number) => (sku && toCents(value) >= sku.price_cents ? Promise.reject(new Error('须低于日常价')) : Promise.resolve()) }]}
          >
            <InputNumber min={0.01} max={sku ? toYuanInput(sku.price_cents) : 1000000} precision={2} style={{ width: '100%' }} />
          </Form.Item>
          <Form.Item name="quantity" label="活动库存" rules={[{ required: true, message: '请填写活动库存' }]}>
            <InputNumber min={1} max={sku ? Math.min(sku.available, 10000) : 10000} precision={0} style={{ width: '100%' }} />
          </Form.Item>
          <Form.Item name="per_user_limit" label="每人限购">
            <InputNumber min={1} max={5} precision={0} style={{ width: '100%' }} />
          </Form.Item>
        </div>
      </Form>
      <WriteNotice state={register.state} onRetry={register.retry} />
    </Modal>
  )
}
