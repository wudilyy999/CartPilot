import { createFileRoute, Link, useNavigate } from '@tanstack/react-router'
import { Button } from '@cartpilot/ui'
import { useState } from 'react'
import { AuthLayout } from '../components/AuthLayout'
import { ActionError, fieldError } from '../components/Page'
import { MockCaptcha, SmsField } from '../components/SmsField'
import { useAction } from '../lib/action'
import { client } from '../lib/api'
import { useUi } from '../lib/ui'

export const Route = createFileRoute('/forgot')({ component: Forgot })

function Forgot() {
  const navigate = useNavigate()
  const toast = useUi((s) => s.toast)
  const [phone, setPhone] = useState('')
  const [code, setCode] = useState('')
  const [password, setPassword] = useState('')
  const [captcha, setCaptcha] = useState<string>()
  const [needCaptcha, setNeedCaptcha] = useState(false)
  const reset = useAction((body: { phone: string; sms_code: string; new_password: string }, key) => client.request('/auth/password-resets', { method: 'POST', body, idempotencyKey: key }), {
    onSuccess: () => {
      toast('密码已重置，请用新密码登录', 'success')
      void navigate({ to: '/login' })
    },
  })
  return (
    <AuthLayout title="重置密码" subtitle="验证手机号后设置新密码。" footer={<Link to="/login">返回登录</Link>}>
      <form
        className="b-form"
        onSubmit={(e) => {
          e.preventDefault()
          reset.mutate({ phone, sms_code: code, new_password: password })
        }}
      >
        <label className="b-field">
          <span>手机号</span>
          <input className="b-input vc-num" inputMode="numeric" autoComplete="tel" maxLength={11} value={phone} aria-invalid={Boolean(fieldError(reset.error, 'phone'))} onChange={(e) => setPhone(e.target.value.replace(/\D/g, ''))} />
        </label>
        {needCaptcha && <MockCaptcha onPass={setCaptcha} />}
        <SmsField phone={phone} scene="reset" value={code} onChange={setCode} captchaToken={captcha} onCaptchaRequired={() => setNeedCaptcha(true)} error={fieldError(reset.error, 'sms_code')} />
        <label className="b-field">
          <span>新密码</span>
          <input className="b-input" type="password" autoComplete="new-password" maxLength={32} value={password} aria-invalid={Boolean(fieldError(reset.error, 'password'))} onChange={(e) => setPassword(e.target.value)} />
          <span className="b-field__hint">8–32 位，同时包含字母和数字</span>
        </label>
        <ActionError error={reset.error} />
        <Button type="submit" size="lg" block loading={reset.isPending}>
          重置密码
        </Button>
      </form>
    </AuthLayout>
  )
}
