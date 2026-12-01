import { useQueryClient } from '@tanstack/react-query'
import { createFileRoute, useNavigate } from '@tanstack/react-router'
import { ApiError } from '@cartpilot/api-client'
import type { AdminMe } from '@cartpilot/contracts'
import { Logo } from '@cartpilot/ui'
import { Button, Form, Input } from 'antd'
import { useState } from 'react'
import { visibleNav } from '../lib/access'
import { api, setToken } from '../lib/api'

export const Route = createFileRoute('/login')({
  validateSearch: (search: Record<string, unknown>) => ({ redirect: typeof search.redirect === 'string' ? search.redirect : undefined }),
  component: LoginPage,
})

interface Credentials {
  username: string
  password: string
  totp: string
}

function LoginPage() {
  const { redirect } = Route.useSearch()
  const navigate = useNavigate()
  const queryClient = useQueryClient()
  const [error, setError] = useState<ApiError>()
  const [pending, setPending] = useState(false)

  async function submit(values: Credentials) {
    setPending(true)
    setError(undefined)
    try {
      const session = await api<{ access_token: string }>('/auth/sessions', { method: 'POST', body: values })
      setToken(session.access_token)
      queryClient.clear()
      const me = await queryClient.fetchQuery({ queryKey: ['me'], queryFn: () => api<AdminMe>('/me') })
      const first = visibleNav(me.permissions)[0]?.items[0].to ?? '/'
      await navigate({ to: redirect && redirect !== '/' ? redirect : me.permissions.includes('dashboard:view') ? '/' : first })
    } catch (e) {
      if (!(e instanceof ApiError)) throw e
      setError(e)
    } finally {
      setPending(false)
    }
  }

  return (
    <div className="adm-login">
      <div className="adm-login__card">
        <Logo suffix="运营平台" size={28} />
        <h1>登录运营平台</h1>
        <p className="adm-login__lead">使用运营账号、密码与动态口令登录。连续失败 5 次将锁定 15 分钟。</p>
        <Form<Credentials> layout="vertical" requiredMark={false} onFinish={submit} disabled={pending} size="large">
          <Form.Item name="username" label="账号" rules={[{ required: true, message: '请输入账号' }]}>
            <Input autoComplete="username" autoFocus />
          </Form.Item>
          <Form.Item name="password" label="密码" rules={[{ required: true, message: '请输入密码' }]}>
            <Input.Password autoComplete="current-password" />
          </Form.Item>
          <Form.Item name="totp" label="动态口令" rules={[{ required: true, pattern: /^\d{6}$/, message: '请输入身份验证器上的 6 位数字' }]} extra="打开身份验证器查看 6 位动态口令">
            <Input.OTP length={6} />
          </Form.Item>
          {error && (
            <div className="adm-login__error" role="alert">
              <p>{error.message}</p>
              <p className="vc-mono">请求号 {error.body.request_id}</p>
            </div>
          )}
          <Button type="primary" htmlType="submit" block loading={pending}>
            登录
          </Button>
        </Form>
        {import.meta.env.DEV && (
          <p className="adm-login__demo">
            本地联调账号：admin（全部权限）、viewer（只读）、chenxi、lina、zhaolei、wutong；密码 voyacart-demo，动态口令任意 6 位数字。
          </p>
        )}
      </div>
    </div>
  )
}
