import type { AftersaleStatus, MessageType, OrderStatus } from '@cartpilot/contracts'

export const ORDER_STATUS: Record<OrderStatus, string> = {
  pending_payment: '待付款',
  paid: '待发货',
  shipped: '待收货',
  completed: '已完成',
  closed: '已关闭',
}

export const AFTERSALE_STATUS: Record<AftersaleStatus, string> = {
  requested: '等待商家处理',
  approved: '商家已同意',
  returning: '请寄回商品',
  returned: '等待商家收货',
  refunding: '退款中',
  refunded: '退款成功',
  rejected: '商家已拒绝',
  escalated: '平台介入中',
  closed: '售后关闭',
  cancelled: '已撤销',
}

export const AFTERSALE_TYPE = { refund_only: '仅退款', return_refund: '退货退款' } as const

export const MESSAGE_TYPE: Record<MessageType, string> = {
  trade: '交易',
  aftersale: '售后',
  promotion: '活动',
  assistant: '助手',
  system: '系统',
}

/** 券面额文案：满减显示金额，折扣显示折数。value 为服务端字段，这里只做展示换算。 */
export function couponFace(kind: 'full_reduction' | 'discount', value: number) {
  return kind === 'full_reduction' ? { big: String(value / 100), unit: '元' } : { big: String(Math.round(value * 10) / 100), unit: '折' }
}
