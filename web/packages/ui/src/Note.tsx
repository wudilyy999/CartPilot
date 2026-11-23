import { clsx } from 'clsx'
import { CircleAlert, Info, TriangleAlert } from 'lucide-react'
import type { ReactNode } from 'react'

export function Note({ tone = 'neutral', children, className }: { tone?: 'neutral' | 'info' | 'warning' | 'danger'; children: ReactNode; className?: string }) {
  const Icon = tone === 'danger' ? CircleAlert : tone === 'warning' ? TriangleAlert : Info
  return (
    <div className={clsx('vc-note', tone !== 'neutral' && `vc-note--${tone}`, className)} role={tone === 'danger' ? 'alert' : 'status'}>
      <Icon aria-hidden />
      <div>{children}</div>
    </div>
  )
}
