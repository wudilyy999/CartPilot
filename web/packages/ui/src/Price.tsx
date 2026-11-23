import { clsx } from 'clsx'

/** 只展示服务端给出的金额（分）。前端不做任何金额计算。 */
export function Price({ cents, original, deal, from, className }: { cents: number; original?: number; deal?: boolean; from?: boolean; className?: string }) {
  const yuan = Math.floor(Math.abs(cents) / 100)
  const fen = Math.abs(cents) % 100
  return (
    <span className={className}>
      <span className={clsx('vc-price', deal && 'vc-price--deal')}>
        {cents < 0 && '-'}
        <small>¥</small>
        {yuan.toLocaleString('zh-CN')}
        {fen > 0 && <small>.{String(fen).padStart(2, '0')}</small>}
        {from && <small style={{ fontWeight: 400 }}> 起</small>}
      </span>
      {original !== undefined && original > cents && <span className="vc-price-original">¥{(original / 100).toLocaleString('zh-CN')}</span>}
    </span>
  )
}
