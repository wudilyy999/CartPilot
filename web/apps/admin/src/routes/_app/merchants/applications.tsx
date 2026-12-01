import { useQueries, useQuery } from '@tanstack/react-query'
import { createFileRoute } from '@tanstack/react-router'
import { ApiError, formatDate, relativeTime } from '@cartpilot/api-client'
import { Tag } from '@cartpilot/ui'
import { Button, Checkbox, Drawer, Form, Input, Segmented, Space, Table } from 'antd'
import { useState } from 'react'
import { ActionButton } from '../../../components/ActionModal'
import { Block, PageHead, Panel } from '../../../components/Block'
import { api, type Paged } from '../../../lib/api'

export const Route = createFileRoute('/_app/merchants/applications')({ component: ApplicationsPage })

interface ApplicationRow {
  id: string
  version: number
  entity_type: 'company' | 'individual'
  entity_name: string
  shop_name: string
  status: 'pending_review' | 'approved' | 'rejected'
  categories: string[]
  submitted_at?: string
}
type Status = ApplicationRow['status'] | 'all'
type ApplicationDetail = ApplicationRow & {
  credit_code: string
  legal_person: string
  contact_name: string
  contact_phone: string
  license_images: string[]
  reject_reason?: string
}

const STATUS: Record<ApplicationRow['status'], { label: string; tone: 'accent' | 'success' | 'danger' }> = {
  pending_review: { label: '待审核', tone: 'accent' },
  approved: { label: '已通过', tone: 'success' },
  rejected: { label: '已驳回', tone: 'danger' },
}

type LicenseImage = { content_type: string; base64: string }

export function LicenseReview({ application: a, refreshing, onDone }: { application: ApplicationDetail; refreshing: boolean; onDone: () => void }) {
  const [decoded, setDecoded] = useState<Record<string, LicenseImage | null>>({})
  const previews = useQueries({
    queries: a.license_images.map((file) => ({
      queryKey: ['application-license', a.id, a.version, file],
      queryFn: () => api<LicenseImage>(`/merchants/applications/${a.id}/licenses/${encodeURIComponent(file)}`, { query: { version: a.version } }),
      gcTime: 0,
    })),
  })
  const reupload = previews.length === 0 || previews.some((p, i) =>
    (p.error instanceof ApiError && p.error.code === 'LICENSE_RESUBMIT_REQUIRED') ||
    (p.isSuccess && decoded[a.license_images[i]] === null),
  )
  const ready = !refreshing && previews.length > 0 &&
    previews.every((p, i) => p.isSuccess && !p.isFetching && decoded[a.license_images[i]] === p.data)
  const recovery = '当前版本的执照无法核验，请重新上传本账号可正常预览的原始执照图片，再提交审核。'
  return (
    <>
      <section className="adm-section">
        <h3 className="adm-section__title">资质文件</h3>
        <div className="adm-tags">
          {previews.map((p, i) => {
            const file = a.license_images[i]
            const data = p.data
            return (
              <div key={file} className="adm-license">
                <span>营业执照</span>
                {p.isError ? (
                  <><span>资质图片无法读取</span><Button size="small" onClick={() => void p.refetch()}>重试</Button></>
                ) : data ? (
                  <img width={320} src={`data:${data.content_type};base64,${data.base64}`} alt="营业执照"
                    onLoad={() => setDecoded((prev) => ({ ...prev, [file]: data }))}
                    onError={() => setDecoded((prev) => ({ ...prev, [file]: null }))} />
                ) : <span>正在载入资质图片…</span>}
              </div>
            )
          })}
        </div>
        {reupload ? <p role="alert">请驳回申请并告知商家重新上传执照。商家重新提交后将生成可供审核的新版本。</p>
          : !ready && <p>当前版本的全部执照预览可读取后，才能通过审核。</p>}
      </section>
      <Space className="adm-section" size={8}>
        <ActionButton<{ commission_plan_id: string; category_ids: string[] }, unknown>
          perm="merchant:application:decide"
          label="通过"
          buttonProps={{ type: 'primary', disabled: !ready }}
          title={`通过「${a.shop_name}」的入驻申请`}
          consequence="通过后将为商家开通店铺，商家可提交商品审核。佣金方案生效后修改需走变更流程。"
          okText="确认通过"
          initialValues={{ category_ids: a.categories }}
          submit={(v, key) => {
            if (!ready) return Promise.reject(new Error('请先确认当前版本的全部资质图片可读取。'))
            return api(`/merchants/applications/${a.id}/decision`, { method: 'POST', body: { decision: 'approve', version: a.version, ...v }, idempotencyKey: key })
          }}
          successText="已通过入驻申请"
          onDone={onDone}
        >
          <Form.Item name="commission_plan_id" label="佣金方案编号" rules={[{ required: true, pattern: /^[1-9][0-9]*$/, message: '请输入已确认的佣金方案编号' }]}>
            <Input inputMode="numeric" placeholder="填写已确认的方案编号" />
          </Form.Item>
          <Form.Item name="category_ids" label="开通经营类目" rules={[{ required: true, message: '请至少开通一个类目' }]}>
            <Checkbox.Group options={a.categories.map((c) => ({ value: c, label: c }))} />
          </Form.Item>
        </ActionButton>
        <ActionButton<{ reason: string }, unknown>
          perm="merchant:application:decide"
          label="驳回"
          buttonProps={{ danger: true }}
          danger
          title={`驳回「${a.shop_name}」的入驻申请`}
          consequence="驳回原因会发送给申请人，申请人修改资料后可重新提交。"
          reason={{ label: '驳回原因', required: true, placeholder: '请说明商家需要补充的资质' }}
          initialValues={reupload ? { reason: recovery } : undefined}
          okText="确认驳回"
          submit={(v: { reason: string }, key) => api(`/merchants/applications/${a.id}/decision`, { method: 'POST', body: { decision: 'reject', version: a.version, reason: v.reason }, idempotencyKey: key })}
          successText="已驳回"
          onDone={onDone}
        />
      </Space>
    </>
  )
}

function ApplicationsPage() {
  const [status, setStatus] = useState<Status>('pending_review')
  const [q, setQ] = useState('')
  const [page, setPage] = useState(1)
  const [openId, setOpenId] = useState<string>()
  const query = useQuery({ queryKey: ['applications', status, q, page], queryFn: () => api<Paged<ApplicationRow>>('/merchants/applications', { query: { status, q, page } }) })

  return (
    <>
      <PageHead title="入驻审核" description="核对主体资质与经营类目，通过时设置佣金方案。两名审核员同时处理时，后提交的一方会收到冲突提示。" />
      <div className="adm-toolbar">
        <Input.Search aria-label="搜索入驻申请" placeholder="店铺名称、主体名称或申请编号" allowClear style={{ width: 280 }} onSearch={(v) => { setQ(v); setPage(1) }} />
        <Segmented<Status>
          value={status}
          onChange={(v) => { setStatus(v); setPage(1) }}
          options={[{ value: 'pending_review', label: '待审核' }, { value: 'approved', label: '已通过' }, { value: 'rejected', label: '已驳回' }, { value: 'all', label: '全部' }]}
        />
      </div>
      <Panel flush>
        <Block query={query} empty={{ when: (d) => d.items.length === 0, title: status === 'pending_review' ? '没有待审核的申请' : '没有符合条件的申请', body: '新的入驻申请提交后会出现在这里。' }}>
          {(d) => (
            <Table
              rowKey="id"
              dataSource={d.items}
              onRow={(row) => ({ onClick: () => setOpenId(row.id), style: { cursor: 'pointer' } })}
              pagination={{ current: page, pageSize: d.page_size, total: d.total, onChange: setPage, hideOnSinglePage: true }}
              columns={[
                { title: '店铺 / 主体', render: (_, r) => <><p className="vc-cell-title">{r.shop_name || `申请 ${r.id}`}</p><p className="vc-cell-sub">{r.entity_name}</p></> },
                { title: '主体类型', dataIndex: 'entity_type', render: (v: string) => (v === 'company' ? '企业' : v === 'individual' ? '个体工商户' : '—') },
                { title: '申请类目', dataIndex: 'categories', render: (v: string[]) => <div className="adm-tags">{v.map((c) => <Tag key={c}>{c}</Tag>)}</div> },
                { title: '提交时间', dataIndex: 'submitted_at', render: (v?: string) => <span className="adm-num">{v ? relativeTime(v) : "—"}</span> },
                { title: '状态', dataIndex: 'status', align: 'right', render: (v: ApplicationRow['status']) => <Tag tone={STATUS[v].tone}>{STATUS[v].label}</Tag> },
              ]}
            />
          )}
        </Block>
      </Panel>
      <Drawer open={!!openId} onClose={() => setOpenId(undefined)} size={560} title="入驻申请" destroyOnHidden>
        {openId && <ApplicationDetailView id={openId} onDone={() => setOpenId(undefined)} />}
      </Drawer>
    </>
  )
}

function ApplicationDetailView({ id, onDone }: { id: string; onDone: () => void }) {
  const query = useQuery({ queryKey: ['application', id], queryFn: () => api<ApplicationDetail>(`/merchants/applications/${id}`) })
  return (
    <Block query={query} rows={8}>
      {(a) => a.status === 'rejected' ? (
        <section className="adm-section">
          <h3 className="adm-section__title">申请 {a.id} 已驳回</h3>
          <div className="adm-box">{a.reject_reason}</div>
        </section>
      ) : (
        <>
          <section className="adm-section">
            <h3 className="adm-section__title">店铺与主体</h3>
            <dl className="adm-kv">
              <dt>店铺名称</dt><dd>{a.shop_name}</dd>
              <dt>主体名称</dt><dd>{a.entity_name}</dd>
              <dt>主体类型</dt><dd>{a.entity_type === 'company' ? '企业' : '个体工商户'}</dd>
              <dt>统一社会信用代码</dt><dd className="vc-mono">{a.credit_code}</dd>
              <dt>法定代表人</dt><dd>{a.legal_person}</dd>
              <dt>联系人</dt><dd>{a.contact_name} · {a.contact_phone}</dd>
              <dt>申请类目编号</dt><dd>{a.categories.join('、')}</dd>
              <dt>提交时间</dt><dd>{a.submitted_at ? formatDate(a.submitted_at) : '—'}</dd>
            </dl>
          </section>
          {a.status === 'pending_review' && (
            <LicenseReview key={`${a.id}:${a.version}`} application={a} refreshing={query.isFetching} onDone={onDone} />
          )}
        </>
      )}
    </Block>
  )
}
