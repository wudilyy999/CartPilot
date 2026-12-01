import { useNavigate, useRouterState } from '@tanstack/react-router'
import { ApiError, formatDate } from '@cartpilot/api-client'
import type { CouponTemplate } from '@cartpilot/contracts'
import { clsx } from 'clsx'
import { useState } from 'react'
import { useAction } from '../lib/action'
import { client, queryClient } from '../lib/api'
import { couponFace } from '../lib/labels'
import { useSession } from '../lib/session'
import { useUi } from '../lib/ui'

/** 需要登录的操作：未登录时去登录页并带回当前地址。 */
export function useLoginGate() {
  const signedIn = Boolean(useSession())
  const navigate = useNavigate()
  const href = useRouterState({ select: (s) => s.location.href })
  return () => {
    if (signedIn) return true
    void navigate({ to: '/login', search: { redirect: href } })
    return false
  }
}

/** 券（领券中心、商品详情、店铺）：领取走幂等写，已领/领完后禁用。 */
export function CouponTicket({ coupon, onClaimed }: { coupon: CouponTemplate; onClaimed?: () => void }) {
  const gate = useLoginGate()
  const toast = useUi((s) => s.toast)
  const [claimed, setClaimed] = useState(coupon.claimed >= coupon.per_user_limit)
  const claim = useAction((id: string, key) => client.request(`/coupons/${id}/claims`, { method: 'POST', idempotencyKey: key }), {
    onSuccess: () => {
      setClaimed(true)
      toast('领取成功，结算时自动使用最优券', 'success')
      void queryClient.invalidateQueries({ queryKey: ['my-coupons'] })
      void queryClient.invalidateQueries({ queryKey: ['overview'] })
      void queryClient.invalidateQueries({ queryKey: ['quote'] })
      onClaimed?.()
    },
    onError: (error) => toast(error.message, 'danger', error instanceof ApiError ? `请求号 ${error.body.request_id}` : undefined),
  })
  const face = couponFace(coupon.kind, coupon.value)
  const soldOut = coupon.remaining_ratio <= 0
  return (
    <div className={clsx('b-ticket', (claimed || soldOut) && 'is-done')}>
      <div className="b-ticket__face">
        <span className="b-ticket__big vc-num">{face.big}</span>
        <span>{face.unit}</span>
      </div>
      <div className="b-ticket__body">
        <strong>{coupon.title}</strong>
        <span className="b-muted b-small">
          {coupon.threshold_cents > 0 ? `满 ${coupon.threshold_cents / 100} 元可用` : '无门槛'} · {coupon.issuer === 'platform' ? '平台券' : coupon.shop_name} {Boolean(coupon.product_ids?.length) && '· 指定商品可用'} · {formatDate(coupon.valid_to)} 前
        </span>
      </div>
      <button type="button" className="b-ticket__btn" disabled={claimed || soldOut || claim.isPending} onClick={() => gate() && claim.mutate(coupon.id)}>
        {claimed ? '已领取' : soldOut ? '已领完' : claim.isPending ? '领取中' : '领取'}
      </button>
    </div>
  )
}
