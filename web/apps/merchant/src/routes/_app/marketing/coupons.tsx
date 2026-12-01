import { useInfiniteQuery, useQuery, useQueryClient } from '@tanstack/react-query'
import { createFileRoute } from '@tanstack/react-router'
import { formatCents, formatDate } from '@cartpilot/api-client'
import type { MerchantProductRow, PagedList, ShopCouponRow } from '@cartpilot/contracts'
import { Tag } from '@cartpilot/ui'
import { App, Button, DatePicker, Drawer, Form, Input, InputNumber, Modal, Radio, Select, Table } from 'antd'
import type { Dayjs } from 'dayjs'
import dayjs from 'dayjs'
import { Plus } from 'lucide-react'
import { useState } from 'react'
import { Chart } from '../../../components/Chart'
import { Empty, PanelSkeleton, QueryBlock, TableSkeleton, WriteNotice } from '../../../components/state'
import { api } from '../../../lib/api'
import { percent } from '../../../lib/labels'
import { useCan } from '../../../lib/me'
import { toCents } from '../../../lib/money'
import { useWrite } from '../../../lib/write'

type Coupon = ShopCouponRow
type Stats = { claimed: number; used: number; use_rate: number; discount_cents?: number; daily: { date: string; claimed: number; used: number }[] }

const STATUS: Record<ShopCouponRow['status'], [string, 'success' | 'neutral' | 'accent']> = { active: ['发放中', 'success'], scheduled: ['未开始', 'accent'], stopped: ['已停止', 'neutral'], expired: ['已过期', 'neutral'] }

export const Route = createFileRoute('/_app/marketing/coupons')({ component: Coupons })

function rule(c: ShopCouponRow) {
  const off = c.kind === 'full_reduction' ? `减 ${formatCents(c.value)}` : `${c.value / 10} 折`
  return c.threshold_cents > 0 ? `满 ${formatCents(c.threshold_cents)} ${off}` : `无门槛 ${off}`
}

function Coupons() {
  const can = useCan()
  const queryClient = useQueryClient()
  const { modal, message } = App.useApp()
  const [creating, setCreating] = useState(false)
  const [stats, setStats] = useState<Coupon>()
  const list = useQuery({ queryKey: ['coupons'], queryFn: () => api<PagedList<Coupon>>('/coupons/templates', { query: { page_size: 100 } }) })
  const stop = useWrite(
    (id: string, key) => api<Coupon>(`/coupons/templates/${id}/stop`, { method: 'POST', idempotencyKey: key }),
    () => {
      message.success('已停止发放')
      void queryClient.invalidateQueries({ queryKey: ['coupons'] })
    },
  )

  return (
    <>
      <div className="vc-page-head">
        <div>
          <h1>店铺券</h1>
          <p>店铺券由店铺承担优惠，买家在商品页与店铺页领取，结算时自动抵扣。</p>
        </div>
        <div className="vc-page-head__actions">
          {can('marketing.edit') && (
            <Button type="primary" icon={<Plus size={15} />} onClick={() => setCreating(true)}>
              创建优惠券
            </Button>
          )}
        </div>
      </div>
      <WriteNotice state={stop.state} onRetry={stop.retry} />
      <section className="vc-panel m-panel-flush" style={{ marginTop: stop.state.status === 'idle' ? 0 : 16 }}>
        <QueryBlock query={list} skeleton={<TableSkeleton media={false} />}>
          {(data) =>
            data.items.length === 0 ? (
              <Empty title="还没有店铺券" body="创建一张满减或折扣券，吸引买家下单。" action={can('marketing.edit') && <Button type="primary" onClick={() => setCreating(true)}>创建优惠券</Button>} />
            ) : (
              <Table<Coupon>
                rowKey="id"
                dataSource={data.items}
                pagination={false}
                columns={[
                  {
                    title: '优惠券',
                    render: (_, c) => (
                      <div className="m-coupon-cell">
                        <span className="m-coupon-chip">{c.kind === 'full_reduction' ? '满减' : '折扣'}</span>
                        <div>
                          <p className="vc-cell-title">{c.title}</p>
                          <p className="vc-cell-sub">
                            {rule(c)} · {c.product_ids.length ? `${c.product_ids.length} 件商品可用` : '全店通用'}
                          </p>
                        </div>
                      </div>
                    ),
                  },
                  {
                    title: '领取 / 发放',
                    width: 170,
                    render: (_, c) => (
                      <div className="m-progress">
                        <span className="vc-num">
                          {c.claimed.toLocaleString('zh-CN')} / {c.total.toLocaleString('zh-CN')}
                        </span>
                        <span className="m-progress__bar">
                          <span style={{ width: `${Math.min(100, (c.claimed / c.total) * 100)}%` }} />
                        </span>
                      </div>
                    ),
                  },
                  { title: '已使用', dataIndex: 'used', width: 90, align: 'right', render: (v: number) => <span className="vc-num">{v.toLocaleString('zh-CN')}</span> },
                  { title: '每人限领', dataIndex: 'per_user_limit', width: 90, align: 'right', render: (v: number) => <span className="vc-num">{v}</span> },
                  { title: '有效期', width: 200, render: (_, c) => <span className="m-muted vc-num">{formatDate(c.valid_from)} – {formatDate(c.valid_to)}</span> },
                  { title: '状态', dataIndex: 'status', width: 90, render: (v: ShopCouponRow['status']) => <Tag tone={STATUS[v][1]}>{STATUS[v][0]}</Tag> },
                  {
                    title: '',
                    width: 120,
                    align: 'right',
                    render: (_, c) => (
                      <span className="m-actions">
                        <button type="button" className="m-link-btn" onClick={() => setStats(c)}>
                          数据
                        </button>
                        {can('marketing.edit') && (c.status === 'active' || c.status === 'scheduled') && (
                          <button
                            type="button"
                            className="m-link-btn m-danger-text"
                            onClick={() =>
                              modal.confirm({
                                title: `停止发放「${c.title}」？`,
                                content: `停止后买家不能再领取（剩余 ${c.total - c.claimed} 张作废）；已领取的 ${c.claimed - c.used} 张在有效期内仍可使用。停止后不能恢复。`,
                                okText: '停止发放',
                                okButtonProps: { danger: true },
                                onOk: () => stop.run(c.id),
                              })
                            }
                          >
                            停止
                          </button>
                        )}
                      </span>
                    ),
                  },
                ]}
              />
            )
          }
        </QueryBlock>
      </section>
      {creating && <CreateCoupon onClose={() => setCreating(false)} />}
      <StatsDrawer coupon={stats} onClose={() => setStats(undefined)} />
    </>
  )
}

type FormValues = { title: string; kind: 'full_reduction' | 'discount'; threshold: number; reduce?: number; discount?: number; total: number; per_user_limit: number; period: [Dayjs, Dayjs]; scope: 'all' | 'some'; product_ids?: string[] }

function CreateCoupon({ onClose }: { onClose: () => void }) {
  const queryClient = useQueryClient()
  const { message } = App.useApp()
  const [form] = Form.useForm<FormValues>()
  const kind = Form.useWatch('kind', form)
  const scope = Form.useWatch('scope', form)
  const [productSearch, setProductSearch] = useState('')
  const products = useInfiniteQuery({
    queryKey: ['products', 'coupon-selection', productSearch],
    queryFn: ({ pageParam }) => api<PagedList<MerchantProductRow>>('/products', {
      query: { status: 'on_sale', q: productSearch.trim(), page: pageParam, page_size: 100 },
    }),
    initialPageParam: 1,
    getNextPageParam: (last) => last.page * last.page_size < last.total ? last.page + 1 : undefined,
    enabled: scope === 'some',
  })
  const create = useWrite(
    (input: object, key) => api<Coupon>('/coupons/templates', { method: 'POST', body: input, idempotencyKey: key }),
    () => {
      message.success('优惠券已创建')
      void queryClient.invalidateQueries({ queryKey: ['coupons'] })
      onClose()
    },
  )
  return (
    <Modal
      open
      width={560}
      title="创建优惠券"
      okText="创建"
      onCancel={onClose}
      confirmLoading={create.pending}
      destroyOnHidden
      onOk={() =>
        void form.validateFields().then((v) =>
          create.run({
            title: v.title.trim(),
            kind: v.kind,
            threshold_cents: toCents(v.threshold),
            value: v.kind === 'full_reduction' ? toCents(v.reduce!) : Math.round(v.discount! * 10),
            total: v.total,
            per_user_limit: v.per_user_limit,
            valid_from: v.period[0].startOf('day').toISOString(),
            valid_to: v.period[1].endOf('day').toISOString(),
            product_ids: v.scope === 'some' ? v.product_ids : [],
          }),
        )
      }
    >
      <Form form={form} layout="vertical" requiredMark={false} initialValues={{ kind: 'full_reduction', threshold: 0, per_user_limit: 1, scope: 'all', period: [dayjs(), dayjs().add(30, 'day')] }} disabled={create.pending}>
        <Form.Item name="title" label="名称" rules={[{ required: true, whitespace: true, message: '请填写名称' }]} extra="买家可见，例如：新客立减 20">
          <Input maxLength={20} showCount />
        </Form.Item>
        <Form.Item name="kind" label="类型">
          <Radio.Group optionType="button" options={[{ value: 'full_reduction', label: '满减券' }, { value: 'discount', label: '折扣券' }]} />
        </Form.Item>
        <div className="m-form-grid">
          <Form.Item name="threshold" label="使用门槛（元）" extra="0 表示无门槛" rules={[{ required: true, message: '请填写门槛' }]}>
            <InputNumber min={0} max={1000000} precision={2} style={{ width: '100%' }} />
          </Form.Item>
          {kind === 'discount' ? (
            <Form.Item name="discount" label="折扣" rules={[{ required: true, message: '请填写折扣' }]} extra="1.0–9.9 折">
              <InputNumber min={1} max={9.9} step={0.5} precision={1} style={{ width: '100%' }} addonAfter="折" />
            </Form.Item>
          ) : (
            <Form.Item
              name="reduce"
              label="减免（元）"
              dependencies={['threshold']}
              rules={[
                { required: true, message: '请填写减免金额' },
                ({ getFieldValue }) => ({ validator: (_, value: number) => (getFieldValue('threshold') > 0 && value >= getFieldValue('threshold') ? Promise.reject(new Error('减免金额要小于门槛')) : Promise.resolve()) }),
              ]}
            >
              <InputNumber min={0.01} max={1000000} precision={2} style={{ width: '100%' }} />
            </Form.Item>
          )}
          <Form.Item name="total" label="发放总量" rules={[{ required: true, message: '请填写发放总量' }]}>
            <InputNumber min={1} max={1000000} precision={0} style={{ width: '100%' }} addonAfter="张" />
          </Form.Item>
          <Form.Item name="per_user_limit" label="每人限领">
            <InputNumber min={1} max={10} precision={0} style={{ width: '100%' }} addonAfter="张" />
          </Form.Item>
        </div>
        <Form.Item name="period" label="有效期" rules={[{ required: true, message: '请选择有效期' }]}>
          <DatePicker.RangePicker style={{ width: '100%' }} disabledDate={(d) => d.isBefore(dayjs(), 'day')} />
        </Form.Item>
        <Form.Item name="scope" label="适用商品">
          <Radio.Group options={[{ value: 'all', label: '全店通用' }, { value: 'some', label: '指定商品' }]} />
        </Form.Item>
        {scope === 'some' && (
          <Form.Item name="product_ids" rules={[{ required: true, type: 'array', min: 1, message: '至少选择一件商品' }]}>
            <Select
              mode="multiple"
              maxCount={100}
              showSearch
              filterOption={false}
              onSearch={setProductSearch}
              autoClearSearchValue={false}
              loading={products.isFetching}
              placeholder="搜索商品名称，最多选择 100 件"
              notFoundContent={products.isError ? '商品加载失败，请重试搜索' : undefined}
              options={products.data?.pages.flatMap((page) => page.items.map((p) => ({ value: p.id, label: p.title })))}
              onPopupScroll={(e) => {
                const target = e.currentTarget
                if (target.scrollHeight - target.scrollTop - target.clientHeight < 48 && products.hasNextPage && !products.isFetchingNextPage) {
                  void products.fetchNextPage()
                }
              }}
            />
          </Form.Item>
        )}
      </Form>
      <WriteNotice state={create.state} onRetry={create.retry} />
    </Modal>
  )
}

function StatsDrawer({ coupon, onClose }: { coupon?: Coupon; onClose: () => void }) {
  const stats = useQuery({ queryKey: ['coupon-stats', coupon?.id], queryFn: () => api<Stats>(`/coupons/templates/${coupon!.id}/stats`), enabled: Boolean(coupon) })
  return (
    <Drawer open={Boolean(coupon)} onClose={onClose} size="large" title={coupon ? `数据 · ${coupon.title}` : ''} destroyOnHidden>
      <QueryBlock query={stats} skeleton={<PanelSkeleton height={320} />}>
        {(data) => (
          <div className="m-stack">
            <div className="m-mini-kpis">
              <div>
                <p>已领取</p>
                <b className="vc-num">{data.claimed.toLocaleString('zh-CN')}</b>
              </div>
              <div>
                <p>已使用</p>
                <b className="vc-num">{data.used.toLocaleString('zh-CN')}</b>
              </div>
              <div>
                <p>使用率</p>
                <b className="vc-num">{percent(data.use_rate)}</b>
              </div>
              {data.discount_cents !== undefined && (
                <div>
                  <p>优惠金额</p>
                  <b className="vc-num">{formatCents(data.discount_cents)}</b>
                </div>
              )}
            </div>
            <Chart
              height={260}
              data={data.daily}
              option={(daily, p) => ({
                grid: { left: 4, right: 4, top: 30, bottom: 4, containLabel: true },
                legend: { top: 0, right: 0, icon: 'roundRect', itemWidth: 10, itemHeight: 4, textStyle: { color: p.text, fontSize: 12 } },
                tooltip: { trigger: 'axis' },
                xAxis: { type: 'category', data: daily.map((d) => d.date.slice(5)), axisLine: { show: false }, axisTick: { show: false }, axisLabel: { color: p.text, fontSize: 11 } },
                yAxis: { type: 'value', splitLine: { lineStyle: { color: p.line } }, axisLabel: { color: p.text, fontSize: 11 } },
                series: [
                  { name: '领取', type: 'bar', barWidth: 8, barGap: '40%', data: daily.map((d) => d.claimed), itemStyle: { color: p.accent, borderRadius: [3, 3, 0, 0] } },
                  { name: '使用', type: 'bar', barWidth: 8, data: daily.map((d) => d.used), itemStyle: { color: p.fourth, borderRadius: [3, 3, 0, 0] } },
                ],
              })}
            />
          </div>
        )}
      </QueryBlock>
    </Drawer>
  )
}
