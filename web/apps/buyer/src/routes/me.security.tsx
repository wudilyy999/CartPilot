import { useQuery } from '@tanstack/react-query'
import { createFileRoute, useNavigate } from '@tanstack/react-router'
import { relativeTime } from '@cartpilot/api-client'
import type { BuyerProfile, DeviceSession } from '@cartpilot/contracts'
import { Button, Skeleton } from '@cartpilot/ui'
import { Laptop, Smartphone } from 'lucide-react'
import { useState } from 'react'
import { Loadable } from '../components/Loadable'
import { Confirm, Modal } from '../components/Modal'
import { ActionError, fieldError, PageHeader } from '../components/Page'
import { MockCaptcha, SmsField } from '../components/SmsField'
import { useAction } from '../lib/action'
import { client, queryClient } from '../lib/api'
import { requireLogin } from '../lib/guard'
import { session, useSession } from '../lib/session'
import { useUi } from '../lib/ui'

export const Route = createFileRoute('/me/security')({ beforeLoad: requireLogin, component: Security })

function Security() {
  const user = useSession()?.user
  const [dialog, setDialog] = useState<'password' | 'phone'>()
  return (
    <div className="b-wrap b-wrap--narrow">
      <PageHeader title="账号安全" back={{ to: '/me', label: '我的' }} />
      <section className="b-card b-list-menu" aria-label="登录方式">
        <div className="b-list-menu__row">
          <span className="b-list-menu__label">
            登录密码
            <span className="b-muted b-small">8–32 位，同时包含字母和数字</span>
          </span>
          <Button variant="secondary" size="sm" onClick={() => setDialog('password')}>
            修改
          </Button>
        </div>
        <div className="b-list-menu__row">
          <span className="b-list-menu__label">
            绑定手机
            <span className="b-muted b-small vc-num">{user?.phone_masked}</span>
          </span>
          <Button variant="secondary" size="sm" onClick={() => setDialog('phone')}>
            更换
          </Button>
        </div>
      </section>
      <Devices />
      {dialog === 'password' && <PasswordDialog onClose={() => setDialog(undefined)} />}
      {dialog === 'phone' && <PhoneDialog onClose={() => setDialog(undefined)} />}
    </div>
  )
}

function Devices() {
  const query = useQuery({ queryKey: ['devices'], queryFn: () => client.request<{ items: DeviceSession[] }>('/me/sessions') })
  const [target, setTarget] = useState<DeviceSession>()
  const kick = useAction((id: string, key) => client.request(`/me/sessions/${id}`, { method: 'DELETE', idempotencyKey: key }), {
    onSuccess: () => {
      setTarget(undefined)
      void queryClient.invalidateQueries({ queryKey: ['devices'] })
    },
  })
  return (
    <section className="b-section" aria-labelledby="devices-title">
      <h2 id="devices-title" className="b-panel__title">
        登录设备
      </h2>
      <Loadable query={query} skeleton={<Skeleton height={160} radius={24} />} errorTitle="设备列表没能加载出来">
        {({ items }) => (
          <ul className="b-card b-list-menu">
            {items.map((d) => (
              <li key={d.id} className="b-list-menu__row">
                {/手机|iPhone|Android/i.test(d.device) ? <Smartphone aria-hidden className="b-list-menu__icon" /> : <Laptop aria-hidden className="b-list-menu__icon" />}
                <span className="b-list-menu__label">
                  {d.device}
                  <span className="b-muted b-small">
                    {d.location} · {d.current ? '当前设备' : relativeTime(d.last_active_at)}
                  </span>
                </span>
                {!d.current && (
                  <Button variant="ghost" size="sm" onClick={() => setTarget(d)}>
                    下线
                  </Button>
                )}
              </li>
            ))}
          </ul>
        )}
      </Loadable>
      <Confirm open={Boolean(target)} onOpenChange={(o) => !o && setTarget(undefined)} title={`让「${target?.device}」下线？`} consequence="该设备需要重新登录。如果不是你本人登录，建议同时修改密码。" confirmLabel="下线" danger loading={kick.isPending} onConfirm={() => kick.mutate(target!.id)}>
        <ActionError error={kick.error} />
      </Confirm>
    </section>
  )
}

function PasswordDialog({ onClose }: { onClose: () => void }) {
  const toast = useUi((s) => s.toast)
  const [oldPassword, setOld] = useState('')
  const [newPassword, setNew] = useState('')
  const save = useAction((body: { old_password: string; new_password: string }, key) => client.request('/me/password', { method: 'PUT', body, idempotencyKey: key }), {
    onSuccess: () => {
      toast('密码已修改，其他设备已退出登录', 'success')
      void queryClient.invalidateQueries({ queryKey: ['devices'] })
      onClose()
    },
  })
  return (
    <Modal
      open
      onOpenChange={(o) => !o && onClose()}
      title="修改密码"
      description="修改后，其他设备上的登录会失效。"
      footer={
        <Button block loading={save.isPending} onClick={() => save.mutate({ old_password: oldPassword, new_password: newPassword })}>
          保存
        </Button>
      }
    >
      <label className="b-field">
        <span>原密码</span>
        <input className="b-input" type="password" autoComplete="current-password" value={oldPassword} aria-invalid={Boolean(fieldError(save.error, 'old_password'))} onChange={(e) => setOld(e.target.value)} />
      </label>
      <label className="b-field">
        <span>新密码</span>
        <input className="b-input" type="password" autoComplete="new-password" maxLength={32} value={newPassword} aria-invalid={Boolean(fieldError(save.error, 'password'))} onChange={(e) => setNew(e.target.value)} />
        <span className="b-field__hint">8–32 位，同时包含字母和数字</span>
      </label>
      <ActionError error={save.error} />
    </Modal>
  )
}

function PhoneDialog({ onClose }: { onClose: () => void }) {
  const toast = useUi((s) => s.toast)
  const navigate = useNavigate()
  const [phone, setPhone] = useState('')
  const [code, setCode] = useState('')
  const [captcha, setCaptcha] = useState<string>()
  const [needCaptcha, setNeedCaptcha] = useState(false)
  const save = useAction((body: { phone: string; sms_code: string }, key) => client.request<BuyerProfile>('/me/phone', { method: 'PUT', body, idempotencyKey: key }), {
    onSuccess: async (profile) => {
      await session.updateProfile(profile)
      void queryClient.invalidateQueries({ queryKey: ['overview'] })
      toast('手机号已更换，下次请用新手机号登录', 'success')
      onClose()
      void navigate({ to: '/me/security' })
    },
  })
  return (
    <Modal
      open
      onOpenChange={(o) => !o && onClose()}
      title="更换绑定手机"
      footer={
        <Button block loading={save.isPending} onClick={() => save.mutate({ phone, sms_code: code })}>
          确认更换
        </Button>
      }
    >
      <label className="b-field">
        <span>新手机号</span>
        <input className="b-input vc-num" inputMode="numeric" maxLength={11} autoComplete="tel" value={phone} aria-invalid={Boolean(fieldError(save.error, 'phone'))} onChange={(e) => setPhone(e.target.value.replace(/\D/g, ''))} />
      </label>
      {needCaptcha && <MockCaptcha onPass={setCaptcha} />}
      <SmsField phone={phone} scene="bind" value={code} onChange={setCode} captchaToken={captcha} onCaptchaRequired={() => setNeedCaptcha(true)} error={fieldError(save.error, 'sms_code')} />
      <ActionError error={save.error} />
    </Modal>
  )
}
