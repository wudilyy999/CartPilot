import { formatCents } from '@cartpilot/api-client'
import type { OrderStatus, RunStatus } from '@cartpilot/contracts'

export const percent = (rate: number, digits = 1) => `${(rate * 100).toFixed(digits)}%`
export const count = (n: number) => n.toLocaleString('zh-CN')
export const ms = (n: number) => (n >= 1000 ? `${(n / 1000).toFixed(1)} 秒` : `${n} 毫秒`)

export const ORDER_STATUS: Record<OrderStatus, string> = { pending_payment: '待付款', paid: '待发货', shipped: '已发货', completed: '已完成', closed: '已关闭' }

export const RUN_STATUS: Record<RunStatus, { label: string; tone: 'success' | 'danger' | 'neutral' | 'accent' }> = {
  queued: { label: '排队中', tone: 'neutral' },
  running: { label: '运行中', tone: 'accent' },
  succeeded: { label: '成功', tone: 'success' },
  failed: { label: '失败', tone: 'danger' },
  cancelled: { label: '已取消', tone: 'neutral' },
  budget_exhausted: { label: '预算耗尽', tone: 'danger' },
  interrupted: { label: '已中断', tone: 'neutral' },
}

export function priceRange(min?: number, max?: number) {
  if (min === undefined) return '—'
  return max === undefined || max === min ? formatCents(min) : `${formatCents(min)} – ${formatCents(max)}`
}

const ORDER_SEARCH_DEGRADED = '订单检索库已降级：当前直查主库，只支持按完整订单号精确查询。'

export const DEGRADED_TEXT: Record<string, string> = {
  flash_registration_queue: '报名列表暂不可用，以下活动商品仍可查看。未显示的报名不代表没有报名。',
  product_ai_review: '没有可用的智能预审结果，请打开商品资料逐项人工核对。',
  product_audit: '商品智能预审已关闭或熔断：队列不显示预审结论，请逐项人工核对。',
  order_index: ORDER_SEARCH_DEGRADED,
  order_platform_search: ORDER_SEARCH_DEGRADED,
}
