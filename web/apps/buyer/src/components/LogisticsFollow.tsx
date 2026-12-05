import { Link } from '@tanstack/react-router'
import type { Automation } from '@cartpilot/contracts'
import { Button } from '@cartpilot/ui'
import { ActionError } from './Page'
import { useAction } from '../lib/action'
import { client, queryClient } from '../lib/api'
import { useUi } from '../lib/ui'
import type { OrderView } from '../lib/types'

/** 点击即明确授权，独立于模型可用性；恢复和删除沿用“我的提醒”。 */
export function LogisticsFollow({ order }: { order: Pick<OrderView, 'order_no' | 'status' | 'shipment' | 'logistics_follow'> }) {
  const toast = useUi((s) => s.toast)
  const enable = useAction((_: null, key) => client.request<Automation>(`/orders/${order.order_no}/logistics-follow`, {
    method: 'POST', body: { enabled: true }, idempotencyKey: key,
  }), {
    onSuccess: () => {
      for (const key of [['order', order.order_no], ['automations']]) void queryClient.invalidateQueries({ queryKey: key })
      toast('已开启物流异常提醒，可在“我的提醒”中暂停或删除', 'success')
    },
  })
  if (order.status !== 'shipped' || order.shipment?.delivered_at) return null
  if (order.logistics_follow) return <p><Link to="/me/automations" className="vc-link">{order.logistics_follow.status === 'active' ? '物流异常提醒已开启' : order.logistics_follow.status === 'paused' ? '物流异常提醒已暂停' : '物流跟进已完成'} · 管理提醒</Link></p>
  return <div>
    <p className="b-muted b-small">开启后，物流异常会发送站内信，每天最多 20 条，可随时暂停或删除。</p>
    <Button variant="secondary" size="sm" loading={enable.isPending} onClick={() => enable.mutate(null)}>开启物流异常提醒</Button>
    <ActionError error={enable.error} />
  </div>
}
