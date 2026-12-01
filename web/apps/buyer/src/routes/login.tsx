import { createFileRoute, Link } from '@tanstack/react-router'
import { ApiError } from '@cartpilot/api-client'
import { Button, Note } from '@cartpilot/ui'
import { useState } from 'react'
import { Agreement, AuthLayout } from '../components/AuthLayout'
import { ActionError } from '../components/Page'
import { MockCaptcha, SmsField } from '../components/SmsField'
import { useAction } from '../lib/action'
import { signIn } from '../lib/login'

export const Route = createFileRoute('/login')({
  validateSearch: (search: Record<string, unknown>): { redirect?: string; expired?: boolean } => ({
    redirect: typeof search.redirect === 'string' ? search.redirect : undefined,
    expired: search.expired === true || search.expired === 'true' ? true : undefined,
  }),
  component: Login,
})

function Login() {
  const { redirect, expired } = Route.useSearch()
  const [mode, setMode] = useState<'sms' | 'password'>('password')
  const [phone, setPhone] = useState('')
  const [code, setCode] = useState('')
  const [password, setPassword] = useState('')
  const [agreed, setAgreed] = useState(false)
  const [agreeError, setAgreeError] = useState(false)
  const [captcha, setCaptcha] = useState<string>()
  const [needCaptcha, setNeedCaptcha] = useState(false)
  const login = useAction((body: Record<string, unknown>, key) => signIn(body, key, redirect), {
    onError: (error) => {
      if (error instanceof ApiError && (error.code === 'CAPTCHA_REQUIRED' || error.body.details?.captcha_required)) {
        setNeedCaptcha(true)
        setCaptcha(undefined)
      }
    },
  })
  function submit() {
    setAgreeError(!agreed)
    if (!agreed) return
    login.mutate(mode === 'sms' ? { phone, sms_code: code, scene: 'login' } : { phone, password, captcha_token: captcha })
  }
  return (
    <AuthLayout
      title="登录 CartPilot"
      subtitle="一个账号，买遍所有店铺。"
      footer={
        <>
          还没有账号？<Link to="/register" search={{ redirect }}>立即注册</Link>
        </>
      }
    >
      {expired && <Note tone="warning">登录已过期，请重新登录。</Note>}
      <div className="b-segment b-auth__mode" role="group" aria-label="登录方式">
        <button type="button" aria-pressed={mode === 'password'} onClick={() => setMode('password')}>
          密码登录
        </button>
        <button type="button" aria-pressed={mode === 'sms'} onClick={() => setMode('sms')}>
          验证码登录
        </button>
      </div>
      <form
        className="b-form"
        onSubmit={(e) => {
          e.preventDefault()
          submit()
        }}
      >
        <label className="b-field">
          <span>手机号</span>
          <input className="b-input vc-num" inputMode="numeric" autoComplete="tel" maxLength={11} value={phone} placeholder="11 位手机号" onChange={(e) => setPhone(e.target.value.replace(/\D/g, ''))} />
        </label>
        {mode === 'password' ? (
          <label className="b-field">
            <span className="b-field__label-row">
              密码
              <Link to="/forgot" className="vc-link b-small">
                忘记密码？
              </Link>
            </span>
            <input className="b-input" type="password" autoComplete="current-password" value={password} onChange={(e) => setPassword(e.target.value)} />
          </label>
        ) : (
          <SmsField phone={phone} scene="login" value={code} onChange={setCode} captchaToken={captcha} onCaptchaRequired={() => setNeedCaptcha(true)} />
        )}
        {needCaptcha && <MockCaptcha key={String(login.failureCount)} onPass={setCaptcha} />}
        <Agreement checked={agreed} onChange={setAgreed} error={agreeError} />
        {agreeError && <p className="b-action-error">请先阅读并同意用户协议和隐私政策</p>}
        <ActionError error={login.error} />
        <Button type="submit" size="lg" block loading={login.isPending}>
          登录
        </Button>
        {import.meta.env.DEV && <p className="b-muted b-small b-auth__hint">本地联调账号：13812345678 / voyacart123；验证码登录会显示模拟短信。</p>}
      </form>
    </AuthLayout>
  )
}
