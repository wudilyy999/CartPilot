import { Link } from '@tanstack/react-router'
import { Logo, Note } from '@cartpilot/ui'
import type { ReactNode } from 'react'
import { sessionUnsupportedMessage, supportsSessionChanges } from '../lib/session'

export function AuthLayout({ title, subtitle, children, footer }: { title: string; subtitle?: string; children: ReactNode; footer?: ReactNode }) {
  return (
    <div className="b-auth">
      <div className="b-auth__card">
        <Link to="/" className="b-auth__logo" aria-label="CartPilot 首页">
          <Logo size={26} />
        </Link>
        <h1 className="b-auth__title">{title}</h1>
        {subtitle && <p className="b-muted">{subtitle}</p>}
        {supportsSessionChanges() ? children : <Note tone="danger">{sessionUnsupportedMessage}</Note>}
      </div>
      {footer && <div className="b-auth__footer">{footer}</div>}
    </div>
  )
}

export function Agreement({ checked, onChange, error }: { checked: boolean; onChange: (checked: boolean) => void; error?: boolean }) {
  return (
    <label className="b-check b-agreement">
      <input type="checkbox" checked={checked} aria-invalid={error} onChange={(e) => onChange(e.target.checked)} />
      <span>
        我已阅读并同意<a href="#terms">《用户协议》</a>和<a href="#privacy">《隐私政策》</a>
      </span>
    </label>
  )
}
