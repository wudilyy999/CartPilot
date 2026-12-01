import { useQuery, useQueryClient } from '@tanstack/react-query'
import { createFileRoute, useNavigate } from '@tanstack/react-router'
import { formatCents, formatDate, formatTime } from '@cartpilot/api-client'
import type { ShippingTemplate, ShopStaff, StaffRole } from '@cartpilot/contracts'
import { Note, Tag } from '@cartpilot/ui'
import { App, Button, Checkbox, Form, Input, InputNumber, Modal, Radio, Select, Table, Tabs, Upload } from 'antd'
import { ImagePlus, Plus } from 'lucide-react'
import { useState } from 'react'
import { Empty, PanelSkeleton, QueryBlock, TableSkeleton, WriteNotice, fieldErrors } from '../../../components/state'
import { api, uploadImage } from '../../../lib/api'
import { useMe } from '../../../lib/me'
import { toCents, toYuanInput } from '../../../lib/money'
import { ROLE_LABEL } from '../../../lib/permissions'
import { useWrite } from '../../../lib/write'

type Tab = 'profile' | 'addresses' | 'shipping' | 'staff'
type Profile = { id: string; name: string; wordmark: string; intro: string; logo?: string; pending_name?: string; rating: number; followers: number; opened_at: string }
type Address = { id: string; receiver: string; phone: string; region: string; detail: string; is_default: boolean }
type InvitableRole = Exclude<StaffRole, 'owner'>

const TABS: { key: Tab; label: string }[] = [
  { key: 'profile', label: '店铺资料' },
  { key: 'addresses', label: '退货地址' },
  { key: 'shipping', label: '运费模板' },
  { key: 'staff', label: '员工与角色' },
]
const ROLE_HINT: Record<InvitableRole, string> = { operator: '商品、库存、营销、经营数据与助手', service: '订单、发货与售后，回复评价', finance: '资金、结算单与提现' }
const ROLE_OPTIONS = (Object.keys(ROLE_HINT) as InvitableRole[]).map((value) => ({ value, label: ROLE_LABEL[value] }))
const REGIONS = ['新疆', '西藏', '青海', '内蒙古', '宁夏', '甘肃', '海南', '港澳台']

export const Route = createFileRoute('/_app/shop/settings')({
  validateSearch: (s: Record<string, unknown>): { tab?: Tab } => (TABS.some((t) => t.key === s.tab && t.key !== 'profile') ? { tab: s.tab as Tab } : {}),
  component: Settings,
})

function Settings() {
  const { tab = 'profile' } = Route.useSearch()
  const navigate = useNavigate({ from: Route.fullPath })
  return (
    <>
      <div className="vc-page-head">
        <div>
          <h1>店铺设置</h1>
          <p>店铺资料对买家可见；退货地址用于售后退货，运费模板在编辑商品时选择。</p>
        </div>
      </div>
      <Tabs className="m-page-tabs" activeKey={tab} onChange={(key) => void navigate({ search: key === 'profile' ? {} : { tab: key as Tab } })} items={TABS} />
      {tab === 'profile' && <ProfileTab />}
      {tab === 'addresses' && <AddressesTab />}
      {tab === 'shipping' && <ShippingTab />}
      {tab === 'staff' && <StaffTab />}
    </>
  )
}

function ProfileTab() {
  const profile = useQuery({ queryKey: ['shop', 'profile'], queryFn: () => api<Profile>('/shop/profile') })
  return (
    <QueryBlock query={profile} skeleton={<PanelSkeleton height={360} />}>
      {(data) => <ProfileForm profile={data} />}
    </QueryBlock>
  )
}

function ProfileForm({ profile }: { profile: Profile }) {
  const queryClient = useQueryClient()
  const { message } = App.useApp()
  const [logo, setLogo] = useState(profile.logo)
  const [uploading, setUploading] = useState(false)
  const save = useWrite(
    (input: { name: string; intro: string; logo?: string }, key) => api<Profile>('/shop/profile', { method: 'PUT', body: input, idempotencyKey: key }),
    (result) => {
      queryClient.setQueryData(['shop', 'profile'], result)
      message.success(result.pending_name ? '已保存，新店铺名称已提交平台审核' : '已保存')
    },
  )
  const errors = fieldErrors(save.state.status === 'error' ? save.state.error : undefined)

  return (
    <section className="vc-panel m-settings-panel">
      <div className="m-profile-head">
        <div className="m-shop-logo">{logo ? <img src={logo} alt="" /> : <span>{profile.wordmark}</span>}</div>
        <div className="m-profile-head__main">
          <p className="m-profile-name">{profile.name}</p>
          <p className="m-faint vc-num">
            评分 {profile.rating.toFixed(1)} · {profile.followers.toLocaleString('zh-CN')} 人关注 · {profile.opened_at ? `${formatDate(profile.opened_at)} 开店` : '开店日期未记录'}
          </p>
        </div>
        <Upload
          accept="image/jpeg,image/png,image/webp"
          showUploadList={false}
          customRequest={({ file }) => {
            setUploading(true)
            uploadImage(file as File)
              .then(setLogo)
              .catch((error: Error) => message.error(error.message))
              .finally(() => setUploading(false))
          }}
        >
          <Button icon={<ImagePlus size={15} />} loading={uploading}>
            更换店铺标志
          </Button>
        </Upload>
      </div>
      {profile.pending_name && (
        <Note tone="info" className="m-write-note">
          新名称「{profile.pending_name}」正在平台审核，通过前买家看到的仍是「{profile.name}」。
        </Note>
      )}
      <Form
        layout="vertical"
        requiredMark={false}
        initialValues={{ name: profile.pending_name ?? profile.name, intro: profile.intro }}
        disabled={save.pending}
        onFinish={(v: { name: string; intro: string }) => void save.run({ name: v.name.trim(), intro: v.intro.trim(), logo })}
        className="m-settings-form"
      >
        <Form.Item name="name" label="店铺名称" extra="修改后需平台审核，审核期间沿用原名称。" rules={[{ required: true, whitespace: true, message: '请填写店铺名称' }]} validateStatus={errors.name ? 'error' : undefined} help={errors.name}>
          <Input maxLength={30} showCount />
        </Form.Item>
        <Form.Item name="intro" label="店铺简介" rules={[{ required: true, whitespace: true, message: '请填写店铺简介' }]}>
          <Input.TextArea maxLength={200} showCount autoSize={{ minRows: 3, maxRows: 6 }} />
        </Form.Item>
        <Button type="primary" htmlType="submit" loading={save.pending}>
          保存
        </Button>
      </Form>
      <WriteNotice state={save.state} onRetry={save.retry} />
    </section>
  )
}

function AddressesTab() {
  const queryClient = useQueryClient()
  const { modal, message } = App.useApp()
  const [editing, setEditing] = useState<Address | 'new'>()
  const list = useQuery({ queryKey: ['shop', 'addresses'], queryFn: () => api<{ items: Address[] }>('/shop/return-addresses') })
  const refresh = () => void queryClient.invalidateQueries({ queryKey: ['shop', 'addresses'] })
  const remove = useWrite(
    (id: string, key) => api<null>(`/shop/return-addresses/${id}`, { method: 'DELETE', idempotencyKey: key }),
    () => {
      message.success('已删除')
      refresh()
    },
  )
  const setDefault = useWrite(
    (a: Address, key) => api<Address>(`/shop/return-addresses/${a.id}`, { method: 'PUT', body: { receiver: a.receiver, phone: a.phone, region: a.region, detail: a.detail, is_default: true }, idempotencyKey: key }),
    () => {
      message.success('已设为默认')
      refresh()
    },
  )

  return (
    <section className="vc-panel m-settings-panel">
      <div className="vc-panel__head">
        <h2 className="vc-panel__title">退货地址</h2>
        <Button icon={<Plus size={15} />} onClick={() => setEditing('new')}>
          新增地址
        </Button>
      </div>
      <QueryBlock query={list} skeleton={<TableSkeleton media={false} rows={2} />}>
        {(data) =>
          data.items.length === 0 ? (
            <Empty title="还没有退货地址" body="同意退货时需要把退货地址告诉买家。" />
          ) : (
            <ul className="m-addresses">
              {data.items.map((a) => (
                <li key={a.id}>
                  <div className="m-address__main">
                    <p className="m-address__who">
                      <b>{a.receiver}</b>
                      <span className="vc-num m-muted">{a.phone}</span>
                      {a.is_default && <Tag tone="accent">默认</Tag>}
                    </p>
                    <p className="m-muted">
                      {a.region} {a.detail}
                    </p>
                  </div>
                  <div className="m-actions">
                    {!a.is_default && (
                      <button type="button" className="m-link-btn" disabled={setDefault.pending} onClick={() => void setDefault.run(a)}>
                        设为默认
                      </button>
                    )}
                    <button type="button" className="m-link-btn" onClick={() => setEditing(a)}>
                      编辑
                    </button>
                    {!a.is_default && (
                      <button
                        type="button"
                        className="m-link-btn m-danger-text"
                        onClick={() =>
                          modal.confirm({
                            title: `删除退货地址「${a.receiver}」？`,
                            content: '删除后同意退货时不能再选择这个地址；已经发给买家的退货地址不受影响。删除后不能恢复。',
                            okText: '删除',
                            okButtonProps: { danger: true },
                            onOk: () => remove.run(a.id),
                          })
                        }
                      >
                        删除
                      </button>
                    )}
                  </div>
                </li>
              ))}
            </ul>
          )
        }
      </QueryBlock>
      <WriteNotice state={remove.state} onRetry={remove.retry} />
      <WriteNotice state={setDefault.state} onRetry={setDefault.retry} />
      {editing && <AddressModal address={editing === 'new' ? undefined : editing} onClose={() => setEditing(undefined)} onSaved={refresh} />}
    </section>
  )
}

function AddressModal({ address, onClose, onSaved }: { address?: Address; onClose: () => void; onSaved: () => void }) {
  const [form] = Form.useForm<Omit<Address, 'id'>>()
  const save = useWrite(
    (input: Omit<Address, 'id'>, key) => api<Address>(address ? `/shop/return-addresses/${address.id}` : '/shop/return-addresses', { method: address ? 'PUT' : 'POST', body: input, idempotencyKey: key }),
    () => {
      onSaved()
      onClose()
    },
  )
  return (
    <Modal open title={address ? '编辑退货地址' : '新增退货地址'} okText="保存" onCancel={onClose} confirmLoading={save.pending} destroyOnHidden onOk={() => void form.validateFields().then((v) => save.run({ ...v, is_default: v.is_default === true }))}>
      <Form form={form} layout="vertical" requiredMark={false} initialValues={address ?? { is_default: false }} disabled={save.pending}>
        <div className="m-form-grid">
          <Form.Item name="receiver" label="收件人" rules={[{ required: true, whitespace: true, message: '请填写收件人' }]}>
            <Input maxLength={20} />
          </Form.Item>
          <Form.Item name="phone" label="联系电话" rules={[{ required: true, whitespace: true, message: '请填写联系电话' }]}>
            <Input maxLength={20} />
          </Form.Item>
        </div>
        <Form.Item name="region" label="所在地区" extra="例如：上海市 闵行区" rules={[{ required: true, whitespace: true, message: '请填写所在地区' }]}>
          <Input maxLength={40} />
        </Form.Item>
        <Form.Item name="detail" label="详细地址" rules={[{ required: true, whitespace: true, message: '请填写详细地址' }]}>
          <Input maxLength={80} />
        </Form.Item>
        {!address?.is_default && (
          <Form.Item name="is_default" valuePropName="checked" style={{ marginBottom: 0 }}>
            <Checkbox>设为默认退货地址</Checkbox>
          </Form.Item>
        )}
      </Form>
      <WriteNotice state={save.state} onRetry={save.retry} />
    </Modal>
  )
}

function chargeRule(t: ShippingTemplate) {
  if (t.first_cents === 0 && t.extra_cents === 0) return '包邮'
  const unit = t.charge_by === 'count' ? ' 件' : ' kg'
  return `首${t.first_unit}${unit} ${formatCents(t.first_cents)}，每续${t.extra_unit}${unit} ${formatCents(t.extra_cents)}`
}

function ShippingTab() {
  const queryClient = useQueryClient()
  const { modal, message } = App.useApp()
  const [editing, setEditing] = useState<ShippingTemplate | 'new'>()
  const list = useQuery({ queryKey: ['shop', 'shipping'], queryFn: () => api<{ items: ShippingTemplate[] }>('/shop/shipping-templates') })
  const remove = useWrite(
    (id: string, key) => api<null>(`/shop/shipping-templates/${id}`, { method: 'DELETE', idempotencyKey: key }),
    () => {
      message.success('已删除')
      void queryClient.invalidateQueries({ queryKey: ['shop', 'shipping'] })
    },
  )
  return (
    <section className="vc-panel m-panel-flush">
      <div className="vc-panel__head m-panel-head-pad">
        <h2 className="vc-panel__title">运费模板</h2>
        <Button icon={<Plus size={15} />} onClick={() => setEditing('new')}>
          新建模板
        </Button>
      </div>
      <QueryBlock query={list} skeleton={<TableSkeleton media={false} rows={3} />}>
        {(data) =>
          data.items.length === 0 ? (
            <Empty title="还没有运费模板" body="商品需要选择运费模板才能提交审核。" />
          ) : (
            <Table<ShippingTemplate>
              rowKey="id"
              dataSource={data.items}
              pagination={false}
              columns={[
                {
                  title: '模板',
                  dataIndex: 'name',
                  render: (v: string, t) => (
                    <>
                      <p className="vc-cell-title">{v}</p>
                      <p className="vc-cell-sub">{t.charge_by === 'count' ? '按件数计费' : '按重量计费'}</p>
                    </>
                  ),
                },
                { title: '运费规则', render: (_, t) => <span className="vc-num">{chargeRule(t)}</span> },
                { title: '包邮门槛', width: 130, render: (_, t) => (t.free_threshold_cents === undefined ? <span className="m-faint">无</span> : <span className="vc-num">满 {formatCents(t.free_threshold_cents)}</span>) },
                { title: '不配送地区', width: 180, render: (_, t) => (t.excluded_regions.length ? t.excluded_regions.join('、') : <span className="m-faint">无</span>) },
                { title: '使用中', dataIndex: 'used_by', width: 90, align: 'right', render: (v: number) => <span className="vc-num">{v} 件</span> },
                {
                  title: '',
                  width: 110,
                  align: 'right',
                  render: (_, t) => (
                    <span className="m-actions">
                      <button type="button" className="m-link-btn" onClick={() => setEditing(t)}>
                        编辑
                      </button>
                      <button
                        type="button"
                        className="m-link-btn m-danger-text"
                        onClick={() =>
                          modal.confirm({
                            title: `删除运费模板「${t.name}」？`,
                            content: t.used_by > 0 ? `有 ${t.used_by} 件商品正在使用这个模板，平台会拒绝删除。请先把这些商品改用其他模板。` : '删除后编辑商品时不能再选择这个模板。删除后不能恢复。',
                            okText: '删除',
                            okButtonProps: { danger: true },
                            onOk: () => remove.run(t.id),
                          })
                        }
                      >
                        删除
                      </button>
                    </span>
                  ),
                },
              ]}
            />
          )
        }
      </QueryBlock>
      <div className="m-pad-x">
        <WriteNotice state={remove.state} onRetry={remove.retry} />
      </div>
      {editing && <ShippingModal template={editing === 'new' ? undefined : editing} onClose={() => setEditing(undefined)} />}
    </section>
  )
}

type ShippingForm = { name: string; charge_by: 'count' | 'weight'; first_unit: number; first: number; extra_unit: number; extra: number; free?: number | null; excluded_regions: string[] }

function ShippingModal({ template, onClose }: { template?: ShippingTemplate; onClose: () => void }) {
  const queryClient = useQueryClient()
  const [form] = Form.useForm<ShippingForm>()
  const chargeBy = Form.useWatch('charge_by', form)
  const unit = chargeBy === 'weight' ? 'kg' : '件'
  const save = useWrite(
    (input: object, key) => api<ShippingTemplate>(template ? `/shop/shipping-templates/${template.id}` : '/shop/shipping-templates', { method: template ? 'PUT' : 'POST', body: input, idempotencyKey: key }),
    () => {
      void queryClient.invalidateQueries({ queryKey: ['shop', 'shipping'] })
      onClose()
    },
  )
  const initial: ShippingForm = template
    ? { name: template.name, charge_by: template.charge_by, first_unit: template.first_unit, first: toYuanInput(template.first_cents), extra_unit: template.extra_unit, extra: toYuanInput(template.extra_cents), free: template.free_threshold_cents === undefined ? null : toYuanInput(template.free_threshold_cents), excluded_regions: template.excluded_regions }
    : { name: '', charge_by: 'count', first_unit: 1, first: 0, extra_unit: 1, extra: 0, free: null, excluded_regions: [] }
  return (
    <Modal
      open
      width={560}
      title={template ? '编辑运费模板' : '新建运费模板'}
      okText="保存"
      onCancel={onClose}
      confirmLoading={save.pending}
      destroyOnHidden
      onOk={() =>
        void form.validateFields().then((v) =>
          save.run({
            name: v.name.trim(),
            charge_by: v.charge_by,
            first_unit: v.first_unit,
            first_cents: toCents(v.first),
            extra_unit: v.extra_unit,
            extra_cents: toCents(v.extra),
            free_threshold_cents: v.free === null || v.free === undefined ? null : toCents(v.free),
            excluded_regions: v.excluded_regions,
          }),
        )
      }
    >
      {template && template.used_by > 0 && <Note tone="info">有 {template.used_by} 件商品正在使用这个模板，保存后这些商品的新订单按新规则计算运费。</Note>}
      <Form form={form} layout="vertical" requiredMark={false} initialValues={initial} disabled={save.pending} style={{ marginTop: 12 }}>
        <Form.Item name="name" label="模板名称" rules={[{ required: true, whitespace: true, message: '请填写模板名称' }]}>
          <Input maxLength={30} showCount />
        </Form.Item>
        <Form.Item name="charge_by" label="计费方式" extra={template ? '如需改变计费方式，请另建模板并修改商品引用。' : undefined}>
          <Radio.Group disabled={!!template} optionType="button" options={[{ value: 'count', label: '按件数' }, { value: 'weight', label: '按重量' }]} />
        </Form.Item>
        <div className="m-form-grid">
          <Form.Item name="first_unit" label={`首${chargeBy === 'weight' ? '重' : '件'}`} rules={[{ required: true, message: '必填' }]}>
            <InputNumber min={1} max={100} precision={0} style={{ width: '100%' }} suffix={unit} />
          </Form.Item>
          <Form.Item name="first" label="首费（元）" rules={[{ required: true, message: '必填' }]}>
            <InputNumber min={0} max={10000} precision={2} style={{ width: '100%' }} />
          </Form.Item>
          <Form.Item name="extra_unit" label={`续${chargeBy === 'weight' ? '重' : '件'}`} rules={[{ required: true, message: '必填' }]}>
            <InputNumber min={1} max={100} precision={0} style={{ width: '100%' }} suffix={unit} />
          </Form.Item>
          <Form.Item name="extra" label="续费（元）" rules={[{ required: true, message: '必填' }]}>
            <InputNumber min={0} max={10000} precision={2} style={{ width: '100%' }} />
          </Form.Item>
        </div>
        <Form.Item name="free" label="满额包邮（元）" extra="留空表示不设包邮门槛">
          <InputNumber min={0.01} max={1000000} precision={2} style={{ width: '100%' }} />
        </Form.Item>
        <Form.Item name="excluded_regions" label="不配送地区" style={{ marginBottom: 0 }}>
          <Select mode="multiple" placeholder="全部地区可配送" options={REGIONS.map((r) => ({ value: r, label: r }))} />
        </Form.Item>
      </Form>
      <WriteNotice state={save.state} onRetry={save.retry} />
    </Modal>
  )
}

function StaffTab() {
  const me = useMe().data!
  const queryClient = useQueryClient()
  const { modal, message } = App.useApp()
  const [inviting, setInviting] = useState(false)
  const list = useQuery({ queryKey: ['shop', 'staff'], queryFn: () => api<{ items: ShopStaff[] }>('/shop/staff') })
  const refresh = () => void queryClient.invalidateQueries({ queryKey: ['shop', 'staff'] })
  const changeRole = useWrite(
    (input: { id: string; role: InvitableRole }, key) => api<ShopStaff>(`/shop/staff/${input.id}`, { method: 'PUT', body: { role: input.role }, idempotencyKey: key }),
    () => {
      message.success('角色已更新，对方下次操作时生效')
      refresh()
    },
  )
  const remove = useWrite(
    (id: string, key) => api<null>(`/shop/staff/${id}`, { method: 'DELETE', idempotencyKey: key }),
    () => {
      message.success('已移除')
      refresh()
    },
  )

  return (
    <section className="vc-panel m-panel-flush">
      <div className="vc-panel__head m-panel-head-pad">
        <div>
          <h2 className="vc-panel__title">员工与角色</h2>
          <p className="vc-panel__hint">店主拥有全部权限；运营负责{ROLE_HINT.operator}；客服负责{ROLE_HINT.service}；财务负责{ROLE_HINT.finance}。</p>
        </div>
        <Button icon={<Plus size={15} />} onClick={() => setInviting(true)}>
          添加员工
        </Button>
      </div>
      <QueryBlock query={list} skeleton={<TableSkeleton media={false} rows={4} />}>
        {(data) => (
          <Table<ShopStaff>
            rowKey="id"
            dataSource={data.items}
            pagination={false}
            columns={[
              {
                title: '员工',
                render: (_, s) => (
                  <>
                    <p className="vc-cell-title">
                      {s.name}
                      {s.id === me.staff.id && <span className="m-faint">（我）</span>}
                    </p>
                    <p className="vc-cell-sub vc-num">{s.phone_masked}</p>
                  </>
                ),
              },
              {
                title: '角色',
                width: 180,
                render: (_, s) =>
                  s.role === 'owner' || s.id === me.staff.id ? (
                    ROLE_LABEL[s.role]
                  ) : (
                    <Select
                      size="small"
                      value={s.role}
                      style={{ width: 120 }}
                      disabled={changeRole.pending}
                      options={ROLE_OPTIONS}
                      onChange={(role: InvitableRole) =>
                        modal.confirm({
                          title: `把「${s.name}」改为${ROLE_LABEL[role]}？`,
                          content: `改为${ROLE_LABEL[role]}后只能处理${ROLE_HINT[role]}，原${ROLE_LABEL[s.role]}权限立即失效。`,
                          okText: '确认修改',
                          onOk: () => changeRole.run({ id: s.id, role }),
                        })
                      }
                    />
                  ),
              },
              { title: '加入时间', dataIndex: 'joined_at', width: 140, render: (v: string) => <span className="m-muted vc-num">{v ? formatDate(v) : '—'}</span> },
              { title: '最近登录', dataIndex: 'last_login_at', width: 150, render: (v?: string) => (v ? <span className="m-muted vc-num">{formatTime(v)}</span> : <span className="m-faint">从未登录</span>) },
              {
                title: '',
                width: 90,
                align: 'right',
                render: (_, s) =>
                  s.role !== 'owner' &&
                  s.id !== me.staff.id && (
                    <button
                      type="button"
                      className="m-link-btn m-danger-text"
                      onClick={() =>
                        modal.confirm({
                          title: `移除员工「${s.name}」？`,
                          content: '移除后对方立即退出本店铺，不能再查看或处理本店的任何数据；之后可以重新添加。',
                          okText: '移除',
                          okButtonProps: { danger: true },
                          onOk: () => remove.run(s.id),
                        })
                      }
                    >
                      移除
                    </button>
                  ),
              },
            ]}
          />
        )}
      </QueryBlock>
      <div className="m-pad-x">
        <WriteNotice state={changeRole.state} onRetry={changeRole.retry} />
        <WriteNotice state={remove.state} onRetry={remove.retry} />
      </div>
      {inviting && <InviteModal onClose={() => setInviting(false)} onSaved={refresh} />}
    </section>
  )
}

function InviteModal({ onClose, onSaved }: { onClose: () => void; onSaved: () => void }) {
  const [form] = Form.useForm<{ phone: string; name: string; role: InvitableRole }>()
  const [activationCode, setActivationCode] = useState('')
  const role = Form.useWatch('role', form)
  const invite = useWrite(
    (input: { phone: string; name: string; role: InvitableRole }, key) => api<ShopStaff & { activation_code?: string }>('/shop/staff', { method: 'POST', body: input, idempotencyKey: key }),
    (staff) => {
      onSaved()
      if (staff.activation_code) setActivationCode(staff.activation_code)
      else onClose()
    },
  )
  const errors = fieldErrors(invite.state.status === 'error' ? invite.state.error : undefined)
  if (activationCode) return (
    <Modal open title="员工激活码" okText="已交给员工" cancelButtonProps={{ hidden: true }} onOk={onClose} onCancel={onClose}>
      <p>请将激活码私下交给员工。员工可以在商家登录页设置密码，激活码 24 小时内有效。</p>
      <Input.TextArea readOnly aria-label="员工激活码" value={activationCode} autoSize />
    </Modal>
  )
  return (
    <Modal open title="添加员工" okText="添加" onCancel={onClose} confirmLoading={invite.pending} destroyOnHidden onOk={() => void form.validateFields().then((v) => invite.run({ ...v, name: v.name.trim() }))}>
      <Form form={form} layout="vertical" requiredMark={false} initialValues={{ role: 'operator' }} disabled={invite.pending}>
        <Form.Item name="phone" label="手机号" extra="对方用这个手机号登录商家后台" rules={[{ required: true, pattern: /^1\d{10}$/, message: '请输入 11 位手机号' }]} validateStatus={errors.phone ? 'error' : undefined} help={errors.phone}>
          <Input maxLength={11} />
        </Form.Item>
        <Form.Item name="name" label="姓名" rules={[{ required: true, whitespace: true, message: '请填写姓名' }]}>
          <Input maxLength={20} />
        </Form.Item>
        <Form.Item name="role" label="角色" extra={role && `可以处理${ROLE_HINT[role]}`} style={{ marginBottom: 0 }}>
          <Radio.Group optionType="button" options={ROLE_OPTIONS} />
        </Form.Item>
      </Form>
      <WriteNotice state={invite.state} onRetry={invite.retry} />
    </Modal>
  )
}
