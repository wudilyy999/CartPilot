import { expect, it } from 'vitest'
import { sku } from './catalog'
import { aftersaleOps, createAftersale, eligibility, orders } from './trade'

it('破损件验收后只保留剩余金额的仅退款资格', () => {
  const line = orders.find((o) => o.status === 'shipped')!.lines[0]
  const stock = sku(line.sku_id)!.sku.stock
  const available = stock.available
  const input = { order_item_id: line.id, quantity: line.quantity, reason: '破损', amount_cents: 1 }
  const sale = createAftersale({ ...input, type: 'return_refund' })
  aftersaleOps.approve(sale, '退货地址')
  aftersaleOps.shipReturn(sale, 'SF12345678')
  expect(sale.deadline_at).toBeUndefined()
  aftersaleOps.confirmReturn(sale, false)
  expect(stock.available).toBe(available)
  expect(eligibility(line.id)).toMatchObject({ max_quantity: 0, types: ['refund_only'], max_amount_cents: line.pay_cents - 1 })
  const rest = createAftersale({ ...input, type: 'refund_only', amount_cents: line.pay_cents - 1 })
  aftersaleOps.approve(rest)
  expect(line.refunded_cents).toBe(line.pay_cents)
})
