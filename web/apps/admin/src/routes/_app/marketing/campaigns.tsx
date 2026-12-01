import { keepPreviousData, useMutation, useQuery } from '@tanstack/react-query'
import { createFileRoute } from '@tanstack/react-router'
import { ApiError, formatCents, formatTime } from '@cartpilot/api-client'
import type { Campaign } from '@cartpilot/contracts'
import { ProductImage, Tag } from '@cartpilot/ui'
import { Alert, Button, DatePicker, Drawer, Form, Input, InputNumber, Modal, Pagination, Radio, Segmented, Select, Space, Table } from 'antd'
import type { Dayjs } from 'dayjs'
import { useState } from 'react'
import { ActionButton } from '../../../components/ActionModal'
import { Block, PageHead } from '../../../components/Block'
import { Can } from '../../../lib/access'
import { api } from '../../../lib/api'

export const Route = createFileRoute('/_app/marketing/campaigns')({ component: CampaignsPage })

type Kind = Campaign['kind']
type Warmup = NonNullable<Campaign['warmup']>
type OperationKind = 'platform_coupon' | 'flash_session'
type OperationLookup = { kind: OperationKind; operation_id: string }
type TemplateStatus = 'draft' | 'active' | 'ended'
type OperationResult = { operation_id: string; id: string; title: string } & (
  { kind: 'platform_coupon'; status: TemplateStatus; can_activate: boolean; coupon_rule: CouponRule } | { kind: 'flash_session'; status: Campaign['status'] }
)
type CouponRule = { kind: 'full_reduction' | 'discount'; threshold_cents: number; value: number; max_discount_cents: number }
type MarketingCampaign = Campaign & { template_status?: TemplateStatus; coupon_rule?: CouponRule }
type CampaignPage = { items: MarketingCampaign[]; coupon_total?: number; flash_total?: number }

interface SessionDetail {
  id: string
  title: string
  starts_at: string
  ends_at: string
  register_deadline: string
  warmup: Warmup
  warmup_checked_at?: string
  next_after_id?: string
  items: { activity_sku_id: string; sku_id?: string; shop_id?: string; title?: string; status?: string; flash_price_cents: number; total: number; remaining: number; budget?: number }[]
  registration_total?: number
  registration_page_size?: number
  registrations?: { id: string; shop_name: string; title: string; image: string; spec_label: string; price_cents?: number | null; flash_price_cents: number; quantity: number; per_user_limit: number; status: 'pending' | 'approved' | 'rejected' | 'closed' | 'allocating'; reject_reason?: string }[]
}

type WarmupResult = { activity_sku_id: string; ok: true } | { activity_sku_id: string; ok: false; code: string; message: string }
type ReconcileResult = { activity_sku_id: string; status: string; remaining: number; pending: number }

const KIND: Record<Kind, string> = { flash_session: '秒杀场次', full_reduction: '跨店满减', platform_coupon: '平台券' }
const STATUS: Record<Campaign['status'], { label: string; tone: 'success' | 'accent' | 'neutral' }> = {
  live: { label: '进行中', tone: 'success' },
  scheduled: { label: '未开始', tone: 'accent' },
  ended: { label: '已结束', tone: 'neutral' },
  stopped: { label: '已停止', tone: 'neutral' },
}
const WARMUP: Record<Warmup, { label: string; tone: 'success' | 'danger' | 'neutral' }> = {
  ready: { label: '已预热', tone: 'success' },
  mismatch: { label: '库存核对异常', tone: 'danger' },
  not_started: { label: '未预热', tone: 'neutral' },
}
const REG_STATUS = { allocating: { label: '库存划拨中', tone: 'neutral' }, closed: { label: '历史场次已结束', tone: 'neutral' }, pending: { label: '待审核', tone: 'accent' }, approved: { label: '已通过', tone: 'success' }, rejected: { label: '已驳回', tone: 'danger' } } as const
const ACTIVITY_STATUS: Record<string, string> = { approved: '待预热', active: '已预热', frozen: '已冻结' }
const TEMPLATE_STATUS: Record<TemplateStatus, string> = { draft: '待发行', active: '已发行', ended: '已结束' }
const CAMPAIGN_PAGE_SIZE = 20

const iso = (d: Dayjs) => d.toDate().toISOString()

function describeCouponRule(rule: CouponRule) {
  const threshold = rule.threshold_cents > 0 ? `满 ${formatCents(rule.threshold_cents)}` : ''
  if (rule.kind === 'full_reduction') return `${threshold ? `${threshold} 减` : '立减'} ${formatCents(rule.value)}`
  const cap = rule.max_discount_cents > 0 ? `，最高减 ${formatCents(rule.max_discount_cents)}` : ''
  return `${threshold ? `${threshold} 享 ` : '无门槛 · '}${rule.value / 100} 折（实付 ${rule.value / 10}%）${cap}`
}

function CampaignsPage() {
  const [kind, setKind] = useState<Kind>('flash_session')
  const [page, setPage] = useState(1)
  const [sessionId, setSessionId] = useState<string>()
  const query = useQuery({
    queryKey: ['campaigns', page],
    queryFn: () => api<CampaignPage>('/campaigns', { query: { page, page_size: CAMPAIGN_PAGE_SIZE } }),
    placeholderData: keepPreviousData,
  })
  const total = kind === 'platform_coupon' ? query.data?.coupon_total : kind === 'flash_session' ? query.data?.flash_total : undefined

  return (
    <>
      <PageHead title="平台活动" description="平台券与跨店满减由平台承担成本；秒杀场次开始前需完成报名审核与库存预热。" actions={<CreateActions />} />
      <div className="adm-toolbar">
        <Segmented<Kind> value={kind} onChange={(value) => { setKind(value); setPage(1) }} options={(Object.keys(KIND) as Kind[]).map((k) => ({ value: k, label: KIND[k] }))} />
        <Can perm="marketing:view"><OperationSearch onOpenSession={setSessionId} /></Can>
      </div>
      <Block query={query} rows={4} height={120} empty={{ when: (d) => !d.items.some((c) => c.kind === kind), title: `还没有${KIND[kind]}`, body: '点击右上角新建。' }}>
        {(d) => (
          <div className="adm-campaigns" aria-busy={query.isPlaceholderData} inert={query.isPlaceholderData}>
            {d.items.filter((c) => c.kind === kind).map((c) => (
              <article key={c.id} className="adm-campaign" data-clickable={c.kind === 'flash_session' || undefined} onClick={c.kind === 'flash_session' ? () => setSessionId(c.id) : undefined}>
                <div className="adm-campaign__head">
                  <div>
                    <h3>{c.title}</h3>
                    <p className="adm-faint adm-num">{formatTime(c.period.from)} – {formatTime(c.period.to)}</p>
                  </div>
                  <Tag tone={STATUS[c.status].tone}>{c.template_status === 'draft' && c.status !== 'ended' ? TEMPLATE_STATUS.draft : STATUS[c.status].label}</Tag>
                </div>
                {c.coupon_rule && <p className="adm-campaign__foot">{describeCouponRule(c.coupon_rule)}</p>}
                <dl className="adm-campaign__metrics">
                  {c.metrics.map((m) => (
                    <div key={m.label}>
                      <dt>{m.label}</dt>
                      <dd>{m.value}</dd>
                    </div>
                  ))}
                </dl>
                {c.warmup && (
                  <p className="adm-campaign__foot">
                    库存预热 <Tag tone={WARMUP[c.warmup].tone}>{WARMUP[c.warmup].label}</Tag>
                  </p>
                )}
                {c.template_status === 'draft' && c.status !== 'ended' && (
                  <IssueCoupon id={c.id} title={c.title} rule={c.coupon_rule} />
                )}
              </article>
            ))}
          </div>
        )}
      </Block>
      {(page > 1 || (total ?? 0) > CAMPAIGN_PAGE_SIZE) && (
        <Pagination className="adm-toolbar" aria-label={`${KIND[kind]}分页`} current={page} pageSize={CAMPAIGN_PAGE_SIZE}
          total={Math.min(total ?? 0, 10000)} showSizeChanger={false} disabled={query.isPlaceholderData} onChange={setPage} />
      )}
      <Drawer open={!!sessionId} onClose={() => setSessionId(undefined)} size={760} title="秒杀场次" destroyOnHidden>
        {sessionId && <SessionView id={sessionId} />}
      </Drawer>
    </>
  )
}

function IssueCoupon({ id, title, rule, onDone }: { id: string; title: string; rule?: CouponRule; onDone?: () => void }) {
  return (
    <ActionButton
      perm="marketing:edit"
      label="发行草稿"
      buttonProps={{ size: 'small' }}
      title={`发行「${title}」`}
      consequence={<>发行后，在有效期内买家可领取此券。券的面额与门槛不可修改。{rule && <p>{describeCouponRule(rule)}</p>}</>}
      okText="确认发行"
      autoRetry={false}
      submit={(_: object, key) => api(`/campaigns/coupons/${id}/activate`, { method: 'POST', idempotencyKey: key })}
      successText="平台券已发行"
      onDone={onDone}
    />
  )
}

function OperationSearch({ onOpenSession }: { onOpenSession: (id: string) => void }) {
  const [open, setOpen] = useState(false)
  const lookup = useMutation({
    mutationFn: ({ kind, operation_id }: OperationLookup) =>
      api<OperationResult>(`/campaigns/operations/${kind}/${encodeURIComponent(operation_id)}`),
  })
  const result = lookup.data
  return (
    <>
      <Button onClick={() => setOpen(true)}>按请求号核对</Button>
      <Modal open={open} title="核对创建结果" footer={null} destroyOnHidden onCancel={() => { setOpen(false); lookup.reset() }}>
        <p>输入创建平台券或秒杀场次时返回的请求号。此查询不会重新创建活动。</p>
        <Form<OperationLookup> layout="vertical" initialValues={{ kind: 'platform_coupon' }} onFinish={(v) => lookup.mutate(v)}>
          <Form.Item name="kind" label="创建类型">
            <Select options={[{ value: 'platform_coupon', label: KIND.platform_coupon }, { value: 'flash_session', label: KIND.flash_session }]} />
          </Form.Item>
          <Form.Item name="operation_id" label="原审计请求号" rules={[{ required: true, pattern: /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/, message: '请输入完整的原审计请求号' }]}>
            <Input maxLength={36} />
          </Form.Item>
          <Button type="primary" htmlType="submit" loading={lookup.isPending}>查询</Button>
        </Form>
        {lookup.error && (
          <Alert type={lookup.error instanceof ApiError && lookup.error.status === 404 ? 'warning' : 'error'} showIcon
            title={lookup.error instanceof ApiError && lookup.error.status === 404 ? '暂未查到保存记录，不能据此判断原操作失败。请稍后复查。' : lookup.error.message} />
        )}
        {result && (
          <Alert type="success" showIcon title={`已保存：${result.title}`}
            description={`编号 ${result.id} · ${result.kind === 'platform_coupon' ? TEMPLATE_STATUS[result.status] : STATUS[result.status].label} · 请求号 ${result.operation_id}`}
            action={result.kind === 'flash_session'
              ? <Button size="small" onClick={() => { onOpenSession(result.id); setOpen(false); lookup.reset() }}>查看场次</Button>
              : result.can_activate && <IssueCoupon key={result.id} id={result.id} title={result.title} rule={result.coupon_rule}
                  onDone={() => lookup.mutate({ kind: result.kind, operation_id: result.operation_id })} />} />
        )}
      </Modal>
    </>
  )
}

function CreateActions() {
  return (
    <>
      <ActionButton<{ title: string; kind: 'full_reduction' | 'discount'; threshold: number; value: number; total: number; per_user_limit: number; period: [Dayjs, Dayjs] }, unknown>
        perm="marketing:edit"
        label="新建平台券"
        autoRetry={false}
        title="新建平台券"
        width={560}
        consequence="平台券由平台承担优惠成本。此处只保存草稿，确认发行后才可领取。"
        initialValues={{ kind: 'full_reduction', per_user_limit: 1 }}
        submit={(v, key) =>
          api('/campaigns/coupons', {
            method: 'POST',
            idempotencyKey: key,
            body: { title: v.title, kind: v.kind, threshold_cents: Math.round(v.threshold * 100), value: Math.round(v.value * (v.kind === 'discount' ? 10 : 100)), total: v.total, per_user_limit: v.per_user_limit, valid_from: iso(v.period[0]), valid_to: iso(v.period[1]) },
          })
        }
        okText="保存草稿"
        successText="平台券草稿已保存"
      >
        <Form.Item name="title" label="券名称" rules={[{ required: true, whitespace: true, message: '请输入券名称' }]}><Input maxLength={30} /></Form.Item>
        <Form.Item name="kind" label="类型"><Radio.Group options={[{ value: 'full_reduction', label: '满减券' }, { value: 'discount', label: '折扣券' }]} /></Form.Item>
        <Space size={12} align="start">
          <Form.Item name="threshold" label="使用门槛（元）" rules={[{ required: true, message: '请输入门槛' }]}><InputNumber min={0} precision={2} style={{ width: 150 }} /></Form.Item>
          <Form.Item noStyle dependencies={['kind']}>
            {({ getFieldValue }) =>
              getFieldValue('kind') === 'discount' ? (
                <Form.Item name="value" label="实付比例（85% 即 8.5 折）" rules={[{ required: true, type: 'number', min: 0.1, max: 99.9, message: '请输入 0.1–99.9 的实付百分比' }]}><InputNumber min={0.1} max={99.9} precision={1} suffix="%" style={{ width: 150 }} /></Form.Item>
              ) : (
                <Form.Item name="value" label="减免金额（元）" rules={[{ required: true, message: '请输入减免金额' }]}><InputNumber min={0.01} precision={2} style={{ width: 150 }} /></Form.Item>
              )
            }
          </Form.Item>
        </Space>
        <Space size={12}>
          <Form.Item name="total" label="发行量" rules={[{ required: true, message: '请输入发行量' }]}><InputNumber min={1} style={{ width: 150 }} /></Form.Item>
          <Form.Item name="per_user_limit" label="每人限领" rules={[{ required: true, message: '请输入每人限领' }]}><InputNumber min={1} max={10} style={{ width: 150 }} /></Form.Item>
        </Space>
        <Form.Item name="period" label="有效期" rules={[{ required: true, message: '请选择有效期' }]}><DatePicker.RangePicker showTime style={{ width: '100%' }} /></Form.Item>
      </ActionButton>
      <ActionButton<{ title: string; tiers: { threshold: number; off: number }[]; period: [Dayjs, Dayjs] }, unknown>
        perm="marketing:edit"
        label="新建满减"
        title="新建跨店满减"
        width={560}
        consequence="跨店满减对所有报名店铺生效，优惠由平台承担。"
        initialValues={{ tiers: [{ threshold: 300, off: 30 }] }}
        submit={(v, key) =>
          api('/campaigns/full-reduction', {
            method: 'POST',
            idempotencyKey: key,
            body: { title: v.title, tiers: v.tiers.map((t) => ({ threshold_cents: Math.round(t.threshold * 100), off_cents: Math.round(t.off * 100) })), from: iso(v.period[0]), to: iso(v.period[1]) },
          })
        }
        successText="满减活动已创建"
      >
        <Form.Item name="title" label="活动名称" rules={[{ required: true, whitespace: true, message: '请输入活动名称' }]}><Input maxLength={30} /></Form.Item>
        <Form.List name="tiers">
          {(fields, { add, remove }) => (
            <Form.Item label="档位">
              {fields.map((f) => (
                <Space key={f.key} align="baseline">
                  <span>满</span>
                  <Form.Item name={[f.name, 'threshold']} rules={[{ required: true, message: '必填' }]}><InputNumber min={1} precision={2} suffix="元" /></Form.Item>
                  <span>减</span>
                  <Form.Item name={[f.name, 'off']} rules={[{ required: true, message: '必填' }]}><InputNumber min={0.01} precision={2} suffix="元" /></Form.Item>
                  {fields.length > 1 && <a onClick={() => remove(f.name)}>删除</a>}
                </Space>
              ))}
              {fields.length < 3 && <a onClick={() => add()}>添加档位</a>}
            </Form.Item>
          )}
        </Form.List>
        <Form.Item name="period" label="活动时间" rules={[{ required: true, message: '请选择活动时间' }]}><DatePicker.RangePicker showTime style={{ width: '100%' }} /></Form.Item>
      </ActionButton>
      <ActionButton<{ title: string; period: [Dayjs, Dayjs]; register_deadline: Dayjs }, unknown>
        perm="flash:manage"
        label="新建秒杀场次"
        autoRetry={false}
        buttonProps={{ type: 'primary' }}
        title="新建秒杀场次"
        width={560}
        consequence="须满足：报名截止早于开始时间，开始时间晚于现在。场次开始后不能再审核报名。"
        submit={(v, key) => api('/flash-sales/sessions', { method: 'POST', idempotencyKey: key, body: { title: v.title, starts_at: iso(v.period[0]), ends_at: iso(v.period[1]), register_deadline: iso(v.register_deadline) } })}
        successText="秒杀场次已创建"
      >
        <Form.Item name="title" label="场次名称" rules={[{ required: true, whitespace: true, message: '请输入场次名称' }]}><Input maxLength={20} /></Form.Item>
        <Form.Item name="period" label="开始与结束" rules={[{ required: true, message: '请选择时间' }]}><DatePicker.RangePicker showTime style={{ width: '100%' }} /></Form.Item>
        <Form.Item name="register_deadline" label="报名截止" rules={[{ required: true, message: '请选择报名截止时间' }]}><DatePicker showTime style={{ width: '100%' }} /></Form.Item>
      </ActionButton>
    </>
  )
}

function SessionView({ id }: { id: string }) {
  const [cursors, setCursors] = useState<(string | undefined)[]>([undefined])
  const [registrationPage, setRegistrationPage] = useState(1)
  const afterId = cursors.at(-1)
  const query = useQuery({
    queryKey: ['flash-session', id, afterId, registrationPage],
    queryFn: () => api<SessionDetail>(`/flash-sales/sessions/${id}`, { query: { after_id: afterId, registration_page: registrationPage > 1 ? registrationPage : undefined } }),
  })
  const [results, setResults] = useState<WarmupResult[] | null>()
  const [check, setCheck] = useState<ReconcileResult>()
  const failed = results?.filter((result) => !result.ok).length ?? 0
  function changePage(next: (string | undefined)[]) {
    setCursors(next)
    setResults(undefined)
    setCheck(undefined)
  }
  return (
    <Block query={query} rows={8}>
      {(s) => (
        <>
          <dl className="adm-kv">
            <dt>场次</dt><dd>{s.title}</dd>
            <dt>时间</dt><dd className="adm-num">{formatTime(s.starts_at)} – {formatTime(s.ends_at)}</dd>
            <dt>报名截止</dt><dd className="adm-num">{formatTime(s.register_deadline)}</dd>
          </dl>
          <section className="adm-section">
            <div className="vc-panel__head">
              <div>
                <h3 className="adm-section__title" style={{ margin: 0 }}>本页库存预热 <Tag tone={WARMUP[s.warmup].tone}>{WARMUP[s.warmup].label}</Tag></h3>
                {s.warmup_checked_at && <p className="adm-faint">最近校验 {formatTime(s.warmup_checked_at)}</p>}
              </div>
              <ActionButton
                perm="flash:manage"
                label="预热本页"
                buttonProps={{ size: 'small', disabled: s.items.length === 0 }}
                title={`预热「${s.title}」`}
                consequence="为提交时这一页的活动写入库存缓存。已预热的活动不会重写库存。"
                okText="开始预热"
                autoRetry={false}
                submit={(_: object, key) => {
                  setResults(undefined)
                  return api<{ results?: WarmupResult[] }>(`/flash-sales/sessions/${s.id}/warmup`, { method: 'POST', idempotencyKey: key, query: { after_id: afterId } })
                }}
                onDone={(result) => setResults(result.results ?? null)}
                successText={false}
              />
            </div>
            {results === null && <Alert type="info" title="响应未提供逐项预热结果，请查看活动状态。" showIcon />}
            {results && (
              <Alert type={failed ? 'warning' : 'success'} title={`预热结果：${results.length - failed} 项成功，${failed} 项失败`} showIcon
                description={<ul>{results.map((result) => (
                  <li key={result.activity_sku_id}>活动 {result.activity_sku_id}：{result.ok ? '成功' : `失败 · ${result.message}（${result.code}）`}</li>
                ))}</ul>} />
            )}
            {check && (
              <Alert type={check.status === 'frozen' ? 'warning' : 'info'} showIcon
                title={`活动 ${check.activity_sku_id} 核对结果：${ACTIVITY_STATUS[check.status] ?? check.status}`}
                description={check.status === 'active' && `剩余名额 ${check.remaining}，待处理 ${check.pending}。`} />
            )}
            <Table
              size="small"
              rowKey="activity_sku_id"
              pagination={false}
              dataSource={s.items}
              locale={{ emptyText: '场次暂无可展示的活动商品' }}
              columns={[
                { title: '活动商品', render: (_, row) => <><p>{row.title ?? `活动 ${row.activity_sku_id}`}</p>{row.sku_id && <p className="vc-cell-sub">SKU {row.sku_id} {row.shop_id && ` · 店铺 ${row.shop_id}`}</p>}</> },
                { title: '秒杀价', align: 'right', render: (_, row) => formatCents(row.flash_price_cents) },
                { title: '剩余 / 名额', align: 'right', render: (_, row) => <span className="adm-num">{row.remaining} / {row.budget ?? row.total}</span> },
                { title: '活动状态', render: (_, row) => row.status ? ACTIVITY_STATUS[row.status] ?? row.status : '—' },
                { title: '', render: (_, row) => (row.status === 'active' || row.status === 'frozen') && (
                  <ActionButton
                    perm="flash:manage"
                    label="核对库存"
                    buttonProps={{ size: 'small' }}
                    title={`核对活动 ${row.activity_sku_id} 的库存`}
                    consequence="核对库存缓存与已落库的预约，发现异常时会冻结此活动。"
                    okText="开始核对"
                    autoRetry={false}
                    submit={(_: object, key) => {
                      setCheck(undefined)
                      return api<ReconcileResult>(`/flash-sales/activities/${row.activity_sku_id}/reconcile`, { method: 'POST', idempotencyKey: key })
                    }}
                    onDone={setCheck}
                    successText={false}
                  />
                ) },
              ]}
            />
            {(cursors.length > 1 || s.next_after_id) && (
              <Space className="adm-toolbar">
                <Button disabled={cursors.length === 1} onClick={() => changePage(cursors.slice(0, -1))}>上一页活动</Button>
                <span>第 {cursors.length} 页</span>
                <Button disabled={!s.next_after_id} onClick={() => changePage([...cursors, s.next_after_id])}>下一页活动</Button>
              </Space>
            )}
          </section>
          {s.registrations && (
            <section className="adm-section">
              <h3 className="adm-section__title">商家报名（{s.registration_total ?? s.registrations.length}）</h3>
              <Table
                size="small"
                rowKey="id"
                pagination={false}
                dataSource={s.registrations}
                locale={{ emptyText: '还没有商家报名' }}
                columns={[
                  {
                    title: '商品',
                    render: (_, r) => (
                      <div className="adm-row">
                        <ProductImage image={r.image} alt="" className="adm-thumb" />
                        <div>
                          <p className="vc-cell-title adm-ellipsis" style={{ maxWidth: 220 }}>{r.title}</p>
                          <p className="vc-cell-sub">{r.shop_name} · {r.spec_label}</p>
                        </div>
                      </div>
                    ),
                  },
                  { title: '秒杀价 / 原价', align: 'right', render: (_, r) => <><p className="adm-num">{formatCents(r.flash_price_cents)}</p><p className="vc-cell-sub adm-num">{r.price_cents == null ? '—' : formatCents(r.price_cents)}</p></> },
                  { title: '数量', align: 'right', render: (_, r) => <><p className="adm-num">{r.quantity}</p><p className="vc-cell-sub">每人 {r.per_user_limit}</p></> },
                  {
                    title: '',
                    align: 'right',
                    render: (_, r) =>
                      r.status === 'pending' ? (
                        <Space size={0}>
                          <ActionButton
                            perm="flash:manage"
                            label="通过"
                            buttonProps={{ type: 'link', size: 'small' }}
                            title="通过秒杀报名"
                            consequence={`通过后 ${r.quantity} 件活动库存加入场次，需重新预热后生效。`}
                            submit={(_: object, key) => api(`/flash-sales/registrations/${r.id}/decision`, { method: 'POST', body: { decision: 'approve' }, idempotencyKey: key })}
                            successText="已通过"
                          />
                          <ActionButton
                            perm="flash:manage"
                            label="驳回"
                            buttonProps={{ type: 'link', size: 'small', danger: true }}
                            danger
                            title="驳回秒杀报名"
                            consequence="驳回原因会通知商家。"
                            reason={{ label: '驳回原因', required: true, placeholder: '例如：秒杀价未低于近 30 天最低价' }}
                            submit={(v: { reason: string }, key) => api(`/flash-sales/registrations/${r.id}/decision`, { method: 'POST', body: { decision: 'reject', reason: v.reason }, idempotencyKey: key })}
                            successText="已驳回"
                          />
                        </Space>
                      ) : (
                        <span title={r.reject_reason}><Tag tone={REG_STATUS[r.status].tone}>{REG_STATUS[r.status].label}</Tag></span>
                      ),
                  },
                ]}
              />
              {s.registration_total !== undefined && <Pagination current={registrationPage} pageSize={s.registration_page_size} total={s.registration_total} onChange={setRegistrationPage} showSizeChanger={false} hideOnSinglePage />}
            </section>
          )}
        </>
      )}
    </Block>
  )
}
