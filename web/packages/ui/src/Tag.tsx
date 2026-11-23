import { clsx } from 'clsx'
import type { ReactNode } from 'react'

export function Tag({ tone = 'neutral', children }: { tone?: 'neutral' | 'deal' | 'accent' | 'success' | 'danger'; children: ReactNode }) {
  return <span className={clsx('vc-tag', tone !== 'neutral' && `vc-tag--${tone}`)}>{children}</span>
}
