import { useNavigate } from '@tanstack/react-router'
import type { OrderSummary } from '@cartpilot/contracts'
import { Button } from '@cartpilot/ui'
import { useState } from 'react'
import { useAction } from '../lib/action'
import { client, queryClient } from '../lib/api'
import { useUi } from '../lib/ui'
import { Confirm } from './Modal'
import { ActionError } from './Page'

const CANCEL_REASONS = ['不想买了', '地址填错了', '想换个规格', '找到更便宜的']

function refreshOrders() {
  void queryClient.invalidateQueries({ queryKey: ['orders'] })
  void queryClient.invalidateQueries({ queryKey: ['order'] })
  void queryClient.invalidateQueries({ queryKey: ['overview'] })
}

/**
 * 店铺单操作按钮：按服务端给出的 actions 渲染，不在前端推断状态。
 * 取消、确认收货、删除需要二次确认并写明后果；付款在合并卡片上统一处理（hidePay）。
 */
export function OrderActions({ order, hidePay, compact }: { order: OrderSummary; hidePay?: boolean; compact?: boolean }) {
  const navigate = useNavigate()
  const toast = useUi((s) => s.toast)
  const [confirm, setConfirm] = useState<'cancel' | 'confirm' | 'delete'>()
  const [reason, setReason] = useState(CANCEL_REASONS[0])
  const run = useAction(
    (vars: { action: 'cancel' | 'confirm' | 'delete' | 'remind' | 'rebuy'; reason?: string }, key) => {
      const path = `/orders/${order.order_no}`
      if (vars.action === 'cancel') return client.request(`${path}/cancel`, { method: 'POST', body: { reason: vars.reason }, idempotencyKey: key })
      if (vars.action === 'confirm') return client.request(`${path}/confirm-receipt`, { method: 'POST', idempotencyKey: key })
      if (vars.action === 'delete') return client.request(path, { method: 'DELETE', idempotencyKey: key })
      if (vars.action === 'remind') return client.request(`${path}/remind-ship`, { method: 'POST', idempotencyKey: key })
      return client.request<{ added: string[]; skipped: string[] }>(`${path}/rebuy`, { method: 'POST', idempotencyKey: key })
    },
    {
      onSuccess: (result, vars) => {
        setConfirm(undefined)
        refreshOrders()
        if (vars.action === 'cancel') toast('订单已取消，优惠券已退回', 'success')
        if (vars.action === 'confirm') toast('已确认收货，可以去评价了', 'success')
        if (vars.action === 'remind') toast('已提醒商家尽快发货', 'success')
        if (vars.action === 'delete') {
          toast('订单已删除')
          void navigate({ to: '/orders' })
        }
        if (vars.action === 'rebuy') {
          const { added, skipped } = result as { added: string[]; skipped: string[] }
          void queryClient.invalidateQueries({ queryKey: ['cart'] })
          void queryClient.invalidateQueries({ queryKey: ['cart-count'] })
          toast(skipped.length ? `已加入 ${added.length} 件，${skipped.length} 件已下架或缺货` : '已加入购物车', 'success')
          if (added.length) void navigate({ to: '/cart' })
        }
      },
      onError: (error, vars) => {
        if (!confirm || vars.action === 'remind' || vars.action === 'rebuy') toast(error.message, 'danger')
      },
    },
  )
  const has = (a: OrderSummary['actions'][number]) => order.actions.includes(a)
  const firstReviewable = order.lines.find((l) => !l.reviewed)
  const firstRefundable = order.lines.find((l) => l.refundable)
  const size = compact ? 'sm' : 'md'
  return (
    <>
      <div className="b-actions">
        {has('delete') && (
          <Button variant="ghost" size={size} onClick={() => setConfirm('delete')}>
            删除订单
          </Button>
        )}
        {has('cancel') && (
          <Button variant="secondary" size={size} onClick={() => setConfirm('cancel')}>
            取消订单
          </Button>
        )}
        {has('aftersale') && firstRefundable && (
          <Button variant="secondary" size={size} onClick={() => void navigate({ to: '/aftersale/apply', search: { item: firstRefundable.id } })}>
            申请售后
          </Button>
        )}
        {has('track') && (
          <Button variant="secondary" size={size} onClick={() => void navigate({ to: '/orders/$orderNo', params: { orderNo: order.order_no }, hash: 'tracking' })}>
            查看物流
          </Button>
        )}
        {has('remind') && (
          <Button variant="secondary" size={size} loading={run.isPending && run.variables?.action === 'remind'} onClick={() => run.mutate({ action: 'remind' })}>
            提醒发货
          </Button>
        )}
        {has('rebuy') && (
          <Button variant="secondary" size={size} loading={run.isPending && run.variables?.action === 'rebuy'} onClick={() => run.mutate({ action: 'rebuy' })}>
            再次购买
          </Button>
        )}
        {has('review') && firstReviewable && (
          <Button variant="secondary" size={size} onClick={() => void navigate({ to: '/review/new', search: { item: firstReviewable.id } })}>
            评价
          </Button>
        )}
        {has('confirm') && (
          <Button size={size} onClick={() => setConfirm('confirm')}>
            确认收货
          </Button>
        )}
        {has('pay') && !hidePay && (
          <Button size={size} onClick={() => void navigate({ to: '/pay/$tradeNo', params: { tradeNo: order.trade_no } })}>
            去付款
          </Button>
        )}
      </div>
      <Confirm
        open={confirm === 'cancel'}
        onOpenChange={(open) => !open && setConfirm(undefined)}
        title="取消这笔订单？"
        consequence="同一次下单的其他店铺订单会一起取消；库存释放，已用的优惠券会退回你的账户。"
        confirmLabel="取消订单"
        danger
        loading={run.isPending}
        onConfirm={() => run.mutate({ action: 'cancel', reason })}
      >
        <label className="b-field">
          <span>取消原因</span>
          <select className="b-select" value={reason} onChange={(e) => setReason(e.target.value)}>
            {CANCEL_REASONS.map((r) => (
              <option key={r}>{r}</option>
            ))}
          </select>
        </label>
        <ActionError error={run.error} />
      </Confirm>
      <Confirm
        open={confirm === 'confirm'}
        onOpenChange={(open) => !open && setConfirm(undefined)}
        title="确认已经收到货了？"
        consequence="确认后货款将结算给商家。还没收到或有问题，请先联系商家或申请售后。"
        confirmLabel="确认收货"
        loading={run.isPending}
        onConfirm={() => run.mutate({ action: 'confirm' })}
      >
        <ActionError error={run.error} />
      </Confirm>
      <Confirm
        open={confirm === 'delete'}
        onOpenChange={(open) => !open && setConfirm(undefined)}
        title="删除这笔订单？"
        consequence="删除后订单不再出现在列表中，且无法恢复；售后与评价记录不受影响。"
        confirmLabel="删除"
        danger
        loading={run.isPending}
        onConfirm={() => run.mutate({ action: 'delete' })}
      >
        <ActionError error={run.error} />
      </Confirm>
    </>
  )
}
