import { createFileRoute, Link } from '@tanstack/react-router'
import { Button } from '@cartpilot/ui'
import { useState } from 'react'
import { Agreement, AuthLayout } from '../components/AuthLayout'
import { ActionError, fieldError } from '../components/Page'
import { MockCaptcha, SmsField } from '../components/SmsField'
import { useAction } from '../lib/action'
import { signIn } from '../lib/login'

export const Route = createFileRoute('/register')({
  validateSearch: (search: Record<string, unknown>): { redirect?: string } => ({ redirect: typeof search.redirect === 'string' ? search.redirect : undefined }),
  component: Register,
})

function Register() {
  const { redirect } = Route.useSearch()
  const [phone, setPhone] = useState('')
  const [code, setCode] = useState('')
  const [password, setPassword] = useState('')
  const [agreed, setAgreed] = useState(false)
  const [agreeError, setAgreeError] = useState(false)
  const [captcha, setCaptcha] = useState<string>()
  const [needCaptcha, setNeedCaptcha] = useState(false)
  const register = useAction((body: Record<string, unknown>, key) => signIn(body, key, redirect))
  return (
    <AuthLayout
      title="创建账号"
      subtitle="用手机号注册，验证后即可登录。"
      footer={
        <>
          已有账号？<Link to="/login" search={{ redirect }}>去登录</Link>
        </>
      }
    >
      <form
        className="b-form"
        onSubmit={(e) => {
          e.preventDefault()
          setAgreeError(!agreed)
          if (agreed) register.mutate({ phone, sms_code: code, password, scene: 'register' })
        }}
      >
        <label className="b-field">
          <span>手机号</span>
          <input className="b-input vc-num" inputMode="numeric" autoComplete="tel" maxLength={11} value={phone} aria-invalid={Boolean(fieldError(register.error, 'phone'))} onChange={(e) => setPhone(e.target.value.replace(/\D/g, ''))} />
        </label>
        {needCaptcha && <MockCaptcha onPass={setCaptcha} />}
        <SmsField phone={phone} scene="register" value={code} onChange={setCode} captchaToken={captcha} onCaptchaRequired={() => setNeedCaptcha(true)} />
        <label className="b-field">
          <span>设置密码</span>
          <input className="b-input" type="password" autoComplete="new-password" maxLength={32} value={password} aria-invalid={Boolean(fieldError(register.error, 'password'))} onChange={(e) => setPassword(e.target.value)} />
          <span className="b-field__hint">8–32 位，同时包含字母和数字</span>
        </label>
        <Agreement checked={agreed} onChange={setAgreed} error={agreeError} />
        {agreeError && <p className="b-action-error">请先阅读并同意用户协议和隐私政策</p>}
        <ActionError error={register.error} />
        <Button type="submit" size="lg" block loading={register.isPending}>
          注册并登录
        </Button>
      </form>
    </AuthLayout>
  )
}
