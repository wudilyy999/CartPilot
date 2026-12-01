import { useQuery, useQueryClient } from '@tanstack/react-query'
import { createFileRoute, redirect, useNavigate } from '@tanstack/react-router'
import type { OnboardingApplication } from '@cartpilot/contracts'
import { formatTime } from '@cartpilot/api-client'
import { EmptyState, ErrorState, Logo, Note, Skeleton } from '@cartpilot/ui'
import { Button, Checkbox, Form, Input, Radio, Steps, Upload } from 'antd'
import { CircleCheck, Clock3, ImagePlus, LogOut } from 'lucide-react'
import { useState } from 'react'
import { WriteNotice, fieldErrors } from '../components/state'
import { api, session, uploadLicense } from '../lib/api'
import { useWrite } from '../lib/write'

export const Route = createFileRoute('/onboarding')({
  beforeLoad: () => {
    if (!session.token()) throw redirect({ to: '/login', search: { redirect: '/onboarding' } })
  },
  component: OnboardingPage,
})

type Category = { id: string; name: string }
type Draft = Partial<OnboardingApplication>

const licenseKey = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/

function LicensePreview({ id }: { id: string }) {
  const query = useQuery({
    queryKey: ['license-preview', id],
    queryFn: () => api<{ content_type: string; base64: string }>(`/onboarding/licenses/${encodeURIComponent(id)}`),
    gcTime: 0,
  })
  if (query.isError) return <span>图片无法读取</span>
  if (!query.data) return <span>正在载入…</span>
  return <img src={`data:${query.data.content_type};base64,${query.data.base64}`} alt="营业执照" />
}

const STEPS = ['主体信息', '店铺信息', '经营类目', '资质图片', '确认提交']
const STEP_FIELDS: (keyof OnboardingApplication)[][] = [
  ['entity_type', 'entity_name', 'credit_code', 'legal_person', 'contact_name', 'contact_phone'],
  ['shop_name'],
  ['categories'],
  ['license_images'],
  [],
]

function OnboardingPage() {
  const navigate = useNavigate()
  const queryClient = useQueryClient()
  const current = useQuery({ queryKey: ['onboarding'], queryFn: () => api<{ application: OnboardingApplication | null }>('/onboarding/applications/current') })
  const staff = useQuery({ queryKey: ['me-staff'], queryFn: () => api<{ name: string; shops: unknown[] }>('/me/staff') })
  const categories = useQuery({ queryKey: ['categories'], queryFn: () => api<{ items: Category[] }>('/categories'), staleTime: Infinity })
  const [editing, setEditing] = useState(false)

  async function logout() {
    await api('/auth/sessions/current', { method: 'DELETE' })
    session.clear()
    queryClient.clear()
    await navigate({ to: '/login' })
  }

  const app = current.data?.application
  return (
    <div className="m-onb">
      <header className="m-onb__top">
        <Logo suffix="商家入驻" size={22} />
        <span className="vc-console__top-spacer" />
        {staff.data && <span className="m-onb__who">{staff.data.name}</span>}
        <Button type="text" icon={<LogOut size={15} />} onClick={() => void logout()}>
          退出
        </Button>
      </header>
      <main className="m-onb__main">
        {current.isPending || categories.isPending ? (
          <div className="vc-panel" style={{ display: 'grid', gap: 16 }}>
            <Skeleton width="40%" height={28} />
            <Skeleton height={36} />
            <Skeleton height={280} />
          </div>
        ) : current.isError || categories.isError ? (
          <ErrorState error={current.error ?? categories.error} onRetry={() => void (current.isError ? current.refetch() : categories.refetch())} />
        ) : app && !editing && app.status !== 'draft' ? (
          <Status app={app} categories={categories.data.items} onEdit={() => setEditing(true)} />
        ) : (
          <Wizard
            app={app ?? undefined}
            categories={categories.data.items}
            onSaved={(next) => queryClient.setQueryData(['onboarding'], { application: next })}
            onSubmitted={(next) => {
              queryClient.setQueryData(['onboarding'], { application: next })
              setEditing(false)
            }}
          />
        )}
      </main>
    </div>
  )
}

function Status({ app, categories, onEdit }: { app: OnboardingApplication; categories: Category[]; onEdit: () => void }) {
  if (app.status === 'approved') {
    return (
      <div className="vc-panel">
        <EmptyState
          icon={<CircleCheck className="vc-state__icon m-ok" aria-hidden />}
          title="入驻审核已通过"
          body={`店铺「${app.shop_name}」已开通，重新登录后即可进入商家中心。`}
          action={
            <a className="vc-btn vc-btn--primary" href="/login">
              重新登录
            </a>
          }
        />
      </div>
    )
  }
  const rejected = app.status === 'rejected'
  return (
    <div className="vc-panel m-onb__status">
      <div className="m-onb__status-head">
        {rejected ? <span className="m-onb__badge is-danger">未通过</span> : <Clock3 className="m-onb__clock" aria-hidden />}
        <div>
          <h1>{rejected ? '入驻申请未通过审核' : '入驻申请审核中'}</h1>
          <p>{rejected ? '根据下方原因修改后可以重新提交。' : `提交于 ${app.submitted_at ? formatTime(app.submitted_at) : '—'}，平台通常在 1–3 个工作日内完成审核，结果会通过短信通知你。`}</p>
        </div>
      </div>
      {rejected && app.reject_reason && <Note tone="danger">驳回原因：{app.reject_reason}</Note>}
      {!rejected && app.license_images.some((key) => !licenseKey.test(key)) && (
        <Note tone="danger">这份申请使用了已失效的历史执照链接。请联系审核员退回申请，再重新上传执照并提交。</Note>
      )}
      <dl className="m-dl">
        <dt>主体</dt>
        <dd>
          {app.entity_name}（{app.entity_type === 'company' ? '企业' : '个体工商户'}）
        </dd>
        <dt>统一社会信用代码</dt>
        <dd className="vc-mono">{app.credit_code}</dd>
        <dt>店铺名称</dt>
        <dd>{app.shop_name}</dd>
        <dt>经营类目</dt>
        <dd>{app.categories.map((id) => categories.find((c) => c.id === id)?.name ?? id).join('、')}</dd>
        <dt>联系人</dt>
        <dd>
          {app.contact_name} · {app.contact_phone}
        </dd>
      </dl>
      {rejected && (
        <div>
          <Button type="primary" onClick={onEdit}>
            修改并重新提交
          </Button>
        </div>
      )}
    </div>
  )
}

function Wizard({ app, categories, onSaved, onSubmitted }: { app?: OnboardingApplication; categories: Category[]; onSaved: (a: OnboardingApplication) => void; onSubmitted: (a: OnboardingApplication) => void }) {
  const [step, setStep] = useState(0)
  const [form] = Form.useForm<Draft>()
  const [uploading, setUploading] = useState(false)
  const [uploadError, setUploadError] = useState<string>()
  const savedImages = app?.license_images ?? []
  const ownedKeys = savedImages.filter((key) => licenseKey.test(key))
  const legacy = ownedKeys.length < savedImages.length
  const images = (Form.useWatch('license_images', form) as string[] | undefined) ?? ownedKeys

  const save = useWrite(
    (input: { values: Draft; next: number }, key) =>
      app
        ? api<OnboardingApplication>(`/onboarding/applications/${app.id}`, { method: 'PUT', body: { ...input.values, version: app.version }, idempotencyKey: key })
        : api<OnboardingApplication>('/onboarding/applications', { method: 'POST', body: input.values, idempotencyKey: key }),
    (result, input) => {
      onSaved(result)
      setStep(input.next)
    },
  )
  const submit = useWrite(
    (input: { id: string; version: number }, key) => api<OnboardingApplication>(`/onboarding/applications/${input.id}/submit`, { method: 'POST', body: { version: input.version }, idempotencyKey: key }),
    onSubmitted,
  )

  const serverErrors = fieldErrors(save.state.status === 'error' ? save.state.error : submit.state.status === 'error' ? submit.state.error : undefined)
  const pending = save.pending || submit.pending

  async function next() {
    const values = await form.validateFields(STEP_FIELDS[step])
    void save.run({ values: app ? values : { ...values }, next: step + 1 })
  }

  return (
    <div className="m-onb__wizard">
      <div className="m-onb__intro">
        <h1>开一家 CartPilot 店铺</h1>
        <p>填写主体与店铺信息，提交后平台会在 1–3 个工作日内审核。每一步都会自动保存草稿。</p>
      </div>
      {app?.reject_reason && <Note tone="danger">上次驳回原因：{app.reject_reason}</Note>}
      {step === 4 && serverErrors.license_images && (
        <Note tone="danger">{serverErrors.license_images} <Button type="link" onClick={() => setStep(3)}>返回资质图片</Button></Note>
      )}
      <div className="vc-panel m-onb__panel">
        <Steps current={step} size="small" items={STEPS.map((title) => ({ title }))} className="m-onb__steps" />
        <Form
          form={form}
          layout="vertical"
          requiredMark={false}
          initialValues={app ? { ...app, license_images: ownedKeys } : { entity_type: 'company', categories: [], license_images: [] }}
          className="m-onb__form"
          disabled={pending}
        >
          <div hidden={step !== 0} className="m-form-grid">
            <Form.Item name="entity_type" label="主体类型" className="m-span-2">
              <Radio.Group optionType="button" options={[{ value: 'company', label: '企业' }, { value: 'individual', label: '个体工商户' }]} />
            </Form.Item>
            <Form.Item name="entity_name" label="主体名称" rules={[{ required: true, message: '请填写营业执照上的名称' }]} className="m-span-2">
              <Input maxLength={60} placeholder="与营业执照一致" />
            </Form.Item>
            <Form.Item
              name="credit_code"
              label="统一社会信用代码"
              rules={[{ required: true, message: '请填写统一社会信用代码' }, { len: 18, message: '应为 18 位' }]}
              validateStatus={serverErrors.credit_code ? 'error' : undefined}
              help={serverErrors.credit_code}
            >
              <Input maxLength={18} className="vc-mono" />
            </Form.Item>
            <Form.Item name="legal_person" label="法定代表人" rules={[{ required: true, message: '请填写法定代表人' }]}>
              <Input maxLength={20} />
            </Form.Item>
            <Form.Item name="contact_name" label="联系人" rules={[{ required: true, message: '请填写联系人' }]}>
              <Input maxLength={20} />
            </Form.Item>
            <Form.Item name="contact_phone" label="联系电话" rules={[{ required: true, message: '请填写联系电话' }]}>
              <Input maxLength={20} />
            </Form.Item>
          </div>
          <div hidden={step !== 1}>
            <Form.Item
              name="shop_name"
              label="店铺名称"
              extra="买家在商品页与店铺页看到的名称，审核通过后修改需重新审核。"
              rules={[{ required: step === 1, message: '请填写店铺名称' }]}
              validateStatus={serverErrors.shop_name ? 'error' : undefined}
              help={serverErrors.shop_name}
            >
              <Input maxLength={30} showCount />
            </Form.Item>
          </div>
          <div hidden={step !== 2}>
            <Form.Item name="categories" label="经营类目" extra="至少选择一个。类目决定商品可以发布的范围与平台佣金。" rules={[{ required: step === 2, type: 'array', min: 1, message: '至少选择一个经营类目' }]}>
              <Checkbox.Group className="m-check-grid" options={categories.map((c) => ({ value: c.id, label: c.name }))} />
            </Form.Item>
          </div>
          <div hidden={step !== 3}>
            {legacy && <Note tone="danger">历史执照链接已失效。请重新上传本账号的原始执照图片，确认可预览后再提交。</Note>}
            <Form.Item name="license_images" label="营业执照" extra="JPG、PNG 或 WebP，不超过 5 MB 或 1600 万像素。请移除无法预览的图片并重新上传。" rules={[{ required: step === 3, type: 'array', min: 1, max: 9, message: '请上传 1 至 9 张营业执照' }]}
              validateStatus={serverErrors.license_images ? 'error' : undefined} help={serverErrors.license_images}>
              <div className="m-upload-row">
                {images.map((src) => (
                  <div key={src} className="m-thumb">
                    <LicensePreview id={src} />
                    <button type="button" aria-label="移除" onClick={() => form.setFieldValue('license_images', images.filter((x) => x !== src))}>
                      ×
                    </button>
                  </div>
                ))}
                {images.length < 9 && <Upload
                  accept="image/jpeg,image/png,image/webp"
                  showUploadList={false}
                  customRequest={({ file }) => {
                    setUploading(true)
                    setUploadError(undefined)
                    uploadLicense(file as File)
                      .then((url) => form.setFieldValue('license_images', [...images, url]))
                      .catch((error: Error) => setUploadError(error.message))
                      .finally(() => setUploading(false))
                  }}
                >
                  <button type="button" className="m-upload-tile" disabled={uploading}>
                    <ImagePlus size={20} aria-hidden />
                    <span>{uploading ? '上传中…' : '上传图片'}</span>
                  </button>
                </Upload>}
              </div>
            </Form.Item>
            {uploadError && <Note tone="danger">{uploadError}</Note>}
          </div>
          {step === 4 && app && (
            <dl className="m-dl">
              <dt>主体</dt>
              <dd>
                {app.entity_name}（{app.entity_type === 'company' ? '企业' : '个体工商户'}）
              </dd>
              <dt>统一社会信用代码</dt>
              <dd className="vc-mono">{app.credit_code}</dd>
              <dt>法定代表人</dt>
              <dd>{app.legal_person}</dd>
              <dt>联系人</dt>
              <dd>
                {app.contact_name} · {app.contact_phone}
              </dd>
              <dt>店铺名称</dt>
              <dd>{app.shop_name}</dd>
              <dt>经营类目</dt>
              <dd>{app.categories.map((id) => categories.find((c) => c.id === id)?.name ?? id).join('、')}</dd>
              <dt>资质图片</dt>
              <dd>{app.license_images.length} 张</dd>
            </dl>
          )}
        </Form>
        <WriteNotice state={save.state.status !== 'idle' ? save.state : submit.state} onRetry={save.state.status !== 'idle' ? save.retry : submit.retry} />
        <div className="m-onb__actions">
          {step > 0 && (
            <Button onClick={() => setStep(step - 1)} disabled={pending}>
              上一步
            </Button>
          )}
          <span className="vc-console__top-spacer" />
          {step < 4 ? (
            <Button type="primary" loading={save.pending} onClick={() => void next()}>
              保存并继续
            </Button>
          ) : (
            <Button type="primary" loading={submit.pending} onClick={() => app && void submit.run({ id: app.id, version: app.version })}>
              提交审核
            </Button>
          )}
        </div>
      </div>
    </div>
  )
}
