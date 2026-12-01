import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { createFileRoute, useNavigate } from '@tanstack/react-router'
import type { StaffRole } from '@cartpilot/contracts'
import { Logo, Skeleton } from '@cartpilot/ui'
import { Button, Form, Input, Modal, App } from 'antd'
import { ChevronRight, RefreshCw, Store } from 'lucide-react'
import { useState } from 'react'
import { WriteNotice, fieldErrors } from '../components/state'
import { api, session } from '../lib/api'
import { ROLE_LABEL } from '../lib/permissions'
import { useWrite } from '../lib/write'

type ShopOption = { id: string; name: string; role: StaffRole }

export const Route = createFileRoute('/login')({
  validateSearch: (search: Record<string, unknown>): { redirect?: string } => (typeof search.redirect === 'string' ? { redirect: search.redirect } : {}),
  component: LoginPage,
})

function LoginPage() {
  const [activating, setActivating] = useState(false)
  const { message } = App.useApp()
  const { redirect } = Route.useSearch()
  const navigate = useNavigate()
  const queryClient = useQueryClient()
  const [form] = Form.useForm<{ account: string; password: string; captcha_code: string }>()
  const [shops, setShops] = useState<ShopOption[] | undefined>(undefined)

  const staff = useQuery({
    queryKey: ['me-staff'],
    queryFn: () => api<{ name: string; shops: ShopOption[] }>('/me/staff'),
    enabled: Boolean(session.token()) && shops === undefined,
    retry: false,
  })
  const captcha = useQuery({ queryKey: ['captcha'], queryFn: () => api<{ captcha_id: string; image: string }>('/auth/captcha'), staleTime: Infinity, gcTime: 0 })

  const chooseShop = useMutation({
    mutationFn: (shopId: string) => api<{ session: { access_token: string } }>('/auth/sessions/shop', { method: 'POST', body: { shop_id: shopId } }),
    onSuccess: async (result) => {
      session.set(result.session.access_token)
      queryClient.clear()
      await navigate({ to: redirect && redirect.startsWith('/') && !redirect.startsWith('/login') ? redirect : '/' })
    },
  })

  const login = useWrite(
    (input: { account: string; password: string; captcha_code: string; captcha_id: string }, key) =>
      api<{ session: { access_token: string }; shops: ShopOption[] }>('/auth/sessions', { method: 'POST', body: input, idempotencyKey: key }),
    (result) => {
      session.set(result.session.access_token)
      if (result.shops.length === 0) void navigate({ to: '/onboarding' })
      else if (result.shops.length === 1) chooseShop.mutate(result.shops[0].id)
      else setShops(result.shops)
    },
  )
  const errors = login.state.status === 'error' ? fieldErrors(login.state.error) : {}

  const choices = shops ?? (staff.data && staff.data.shops.length > 0 ? staff.data.shops : undefined)

  return (
    <div className="m-auth">
      <div className="m-auth__card">
        <Logo suffix="商家中心" size={26} />
        {choices ? (
          <>
            <h1 className="m-auth__title">选择要管理的店铺</h1>
            <p className="m-auth__sub">你在 {choices.length} 家店铺担任职务，之后可在左下角随时切换。</p>
            <div className="m-shop-list">
              {choices.map((s) => (
                <button key={s.id} type="button" className="m-shop-choice" disabled={chooseShop.isPending} onClick={() => chooseShop.mutate(s.id)}>
                  <span className="m-shop-choice__icon">
                    <Store size={18} aria-hidden />
                  </span>
                  <span className="m-shop-choice__name">{s.name}</span>
                  <span className="m-shop-choice__role">{ROLE_LABEL[s.role]}</span>
                  <ChevronRight size={16} aria-hidden />
                </button>
              ))}
            </div>
            {chooseShop.isError && <WriteNotice state={{ status: 'error', error: chooseShop.error }} onRetry={() => undefined} />}
            <Button
              type="link"
              onClick={() => {
                session.clear()
                setShops(undefined)
                queryClient.removeQueries({ queryKey: ['me-staff'] })
                void captcha.refetch()
              }}
            >
              使用其他账号登录
            </Button>
          </>
        ) : (
          <>
            <h1 className="m-auth__title">登录商家中心</h1>
            <p className="m-auth__sub">管理商品、订单、售后与资金。</p>
            <Form
              form={form}
              layout="vertical"
              requiredMark={false}
              size="large"
              onFinish={(values) => {
                if (!captcha.data) return
                void login.run({ ...values, captcha_id: captcha.data.captcha_id }).then(() => {
                  form.setFieldValue('captcha_code', '')
                  void captcha.refetch()
                })
              }}
            >
              <Form.Item name="account" label="账号" rules={[{ required: true, message: '请输入账号' }]}>
                <Input autoComplete="username" placeholder="账号或手机号" />
              </Form.Item>
              <Form.Item name="password" label="密码" rules={[{ required: true, message: '请输入密码' }]}>
                <Input.Password autoComplete="current-password" />
              </Form.Item>
              <Form.Item label="验证码" required validateStatus={errors.captcha_code ? 'error' : undefined}>
                <div className="m-captcha">
                  <Form.Item name="captcha_code" noStyle rules={[{ required: true, message: '请输入验证码' }]}>
                    <Input maxLength={6} autoComplete="off" placeholder="右侧验证码" />
                  </Form.Item>
                  <button type="button" className="m-captcha__img" onClick={() => void captcha.refetch()} aria-label="换一张验证码">
                    {captcha.data && !captcha.isFetching ? <img src={captcha.data.image} alt="验证码" /> : <Skeleton width={112} height={40} radius={9} />}
                    <RefreshCw size={14} aria-hidden />
                  </button>
                </div>
              </Form.Item>
              <WriteNotice state={login.state} onRetry={login.retry} />
              {captcha.isError && <WriteNotice state={{ status: 'error', error: captcha.error }} onRetry={() => undefined} />}
              <Button type="primary" htmlType="submit" block loading={login.pending || chooseShop.isPending} className="m-auth__submit">
                登录
              </Button>
              <Button type="link" block onClick={() => setActivating(true)}>受邀员工激活账号</Button>
            </Form>
            <p className="m-auth__foot">还没有店铺？登录后即可提交入驻申请。</p>
          </>
        )}
      </div>
      {import.meta.env.DEV && <p className="m-auth__legal">本地联调账号 roamix / voyacart（店主），roamix-ops、roamix-cs、roamix-fin 为运营、客服、财务。</p>}
      {activating && <Activation onClose={() => setActivating(false)} onSuccess={(phone) => { setActivating(false); form.setFieldValue('account', phone); void message.success('激活成功，请登录') }} />}
    </div>
  )
}

function Activation({ onClose, onSuccess }: { onClose: () => void; onSuccess: (phone: string) => void }) {
  type Fields = { phone: string; activation_code: string; password: string }
  const [form] = Form.useForm<Fields>()
  const activate = useMutation({ mutationFn: (body: Fields) => api<void>('/auth/activation', { method: 'POST', body }), onSuccess: (_, fields) => onSuccess(fields.phone) })
  return (
    <Modal open title="激活受邀账号" okText="激活" onOk={() => form.submit()} onCancel={onClose} confirmLoading={activate.isPending}>
      <Form name="staffActivation" form={form} layout="vertical" onFinish={(values) => activate.mutate(values)}>
        <Form.Item name="phone" label="受邀手机号" rules={[{ required: true, pattern: /^1\d{10}$/, message: '请输入 11 位手机号' }]}><Input maxLength={11} autoComplete="username" /></Form.Item>
        <Form.Item name="activation_code" label="店主提供的激活码" rules={[{ required: true }]}><Input autoComplete="off" maxLength={128} /></Form.Item>
        <Form.Item name="password" label="新密码" rules={[{ required: true, min: 8, max: 128 }]}><Input.Password autoComplete="new-password" /></Form.Item>
        {activate.isError && <p role="alert">{activate.error.message}</p>}
      </Form>
    </Modal>
  )
}
