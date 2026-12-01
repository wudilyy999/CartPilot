import type { AftersaleStatus, AftersaleType, MerchantProductStatus, OrderStatus } from '@cartpilot/contracts'

type Tone = 'neutral' | 'accent' | 'success' | 'danger' | 'deal'

export const PRODUCT_STATUS: Record<MerchantProductStatus, [string, Tone]> = {
  on_sale: ['在售', 'success'],
  in_warehouse: ['仓库中', 'neutral'],
  auditing: ['审核中', 'accent'],
  rejected: ['已驳回', 'danger'],
  taken_down: ['违规下架', 'danger'],
  draft: ['草稿', 'neutral'],
}

export const ORDER_STATUS: Record<OrderStatus, [string, Tone]> = {
  pending_payment: ['待付款', 'neutral'],
  paid: ['待发货', 'deal'],
  shipped: ['已发货', 'accent'],
  completed: ['已完成', 'success'],
  closed: ['已关闭', 'neutral'],
}

export const AFTERSALE_TYPE: Record<AftersaleType, string> = { refund_only: '仅退款', return_refund: '退货退款' }

export const AFTERSALE_STATUS: Record<AftersaleStatus, [string, Tone]> = {
  requested: ['待处理', 'deal'],
  approved: ['已同意', 'accent'],
  returning: ['买家退货中', 'accent'],
  returned: ['待确认收货', 'deal'],
  refunding: ['退款中', 'accent'],
  refunded: ['已退款', 'success'],
  rejected: ['已拒绝', 'neutral'],
  escalated: ['平台介入', 'danger'],
  closed: ['已关闭', 'neutral'],
  cancelled: ['买家已撤销', 'neutral'],
}

export const percent = (ratio: number, digits = 1) => `${(ratio * 100).toFixed(digits)}%`
