import { ApiError } from '@cartpilot/api-client'
import { useEffect, useState } from 'react'
import { client } from '../lib/api'

/**
 * 验证码输入 + 发送按钮（B-AUTH-01），60 秒冷却。
 * 开发环境接口会返回 dev_code，这里直接显示，方便本地体验。
 * 需要图形验证时（CAPTCHA_REQUIRED）交给页面打开验证，再带上 captcha_token 重发。
 */
export function SmsField({
  phone,
  scene,
  value,
  onChange,
  captchaToken,
  onCaptchaRequired,
  error,
}: {
  phone: string
  scene: 'login' | 'register' | 'reset' | 'bind'
  value: string
  onChange: (value: string) => void
  captchaToken?: string
  onCaptchaRequired: () => void
  error?: string
}) {
  const [cooldown, setCooldown] = useState(0)
  const [sending, setSending] = useState(false)
  const [sendError, setSendError] = useState<string>()
  const [devCode, setDevCode] = useState<string>()
  useEffect(() => {
    if (cooldown <= 0) return
    const timer = setTimeout(() => setCooldown((c) => c - 1), 1000)
    return () => clearTimeout(timer)
  }, [cooldown])

  async function send() {
    if (!/^1\d{10}$/.test(phone)) {
      setSendError('请先填写正确的手机号')
      return
    }
    setSending(true)
    setSendError(undefined)
    try {
      const result = await client.request<{ resend_after: number; dev_code?: string }>('/auth/sms-codes', { method: 'POST', body: { phone, scene, captcha_token: captchaToken } })
      setCooldown(result.resend_after)
      setDevCode(result.dev_code)
    } catch (caught) {
      if (caught instanceof ApiError && caught.code === 'CAPTCHA_REQUIRED') onCaptchaRequired()
      else if (caught instanceof ApiError && caught.code === 'SMS_TOO_FREQUENT') setCooldown(Number(caught.body.details?.retry_after))
      setSendError((caught as Error).message)
    } finally {
      setSending(false)
    }
  }

  const shown = error ?? sendError
  return (
    <div className="b-field">
      <label htmlFor={`sms-${scene}`}>
        <span>验证码</span>
      </label>
      <div className="b-input-row">
        <input id={`sms-${scene}`} className="b-input vc-num" inputMode="numeric" autoComplete="one-time-code" maxLength={6} value={value} aria-invalid={Boolean(shown)} onChange={(e) => onChange(e.target.value.replace(/\D/g, ''))} />
        <button type="button" className="vc-btn vc-btn--secondary b-input-row__btn" disabled={sending || cooldown > 0} onClick={() => void send()}>
          {cooldown > 0 ? <span className="vc-num">{cooldown} 秒后重发</span> : sending ? '发送中' : '获取验证码'}
        </button>
      </div>
      {devCode && <span className="b-field__hint vc-num">模拟短信：验证码 {devCode}</span>}
      {shown && <span className="b-field__error">{shown}</span>}
    </div>
  )
}

/** 模拟图形验证：真实环境接入滑块验证，这里点击即通过并得到 captcha_token。 */
export function MockCaptcha({ onPass }: { onPass: (token: string) => void }) {
  const [passed, setPassed] = useState(false)
  return (
    <div className="b-captcha">
      <p className="b-small">为了账号安全，请先完成验证</p>
      <button
        type="button"
        className="b-captcha__btn"
        aria-pressed={passed}
        disabled={passed}
        onClick={() => {
          setPassed(true)
          onPass('mock-captcha-ok')
        }}
      >
        {passed ? '✓ 验证通过' : '点击完成安全验证'}
      </button>
    </div>
  )
}
