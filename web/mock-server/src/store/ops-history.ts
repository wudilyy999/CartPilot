/**
 * 运营订单检索库中的历史订单（模拟 ES 订单索引里的存量数据）。
 * 买家端实时产生的订单仍在 trade.orders；这里只补足运营检索需要的历史体量，不影响买家与商家的数据。
 */
import { createHash } from 'node:crypto'
import type { OrderStatus } from '@cartpilot/contracts'
import { products, shop, specLabel } from './catalog'

export const phoneFingerprint = (phone: string) => createHash('sha256').update(`vc-phone:${phone}`).digest('hex')

export interface HistoryOrder {
  order_no: string
  trade_no: string
  shop_id: string
  shop_name: string
  buyer_masked: string
  buyer_phone_fp: string
  status: OrderStatus
  lines: { title: string; image: string; spec_label: string; price_cents: number; quantity: number; pay_cents: number; refunded_cents: number }[]
  items_cents: number
  discount_cents: number
  platform_subsidy_cents: number
  shipping_cents: number
  pay_cents: number
  commission_cents: number
  region: string
  created_at: string
  timeline: { status: OrderStatus; time: string }[]
  shipment?: { carrier: string; waybill_no: string }
}

const REGIONS = ['北京市 朝阳区', '广东省 深圳市 南山区', '四川省 成都市 武侯区', '浙江省 杭州市 余杭区', '江苏省 南京市 鼓楼区', '湖北省 武汉市 洪山区', '上海市 浦东新区']
const STATUS_CYCLE: OrderStatus[] = ['completed', 'completed', 'shipped', 'paid', 'completed', 'closed', 'shipped', 'completed', 'pending_payment']
const CARRIERS = ['顺丰速运', '中通快递', '京东物流', '圆通速递']

export const historyOrders: HistoryOrder[] = Array.from({ length: 64 }, (_, i) => {
  const p = products[(i * 7 + 3) % products.length]
  const sku = p.skus[i % p.skus.length]
  const quantity = 1 + (i % 3 === 0 ? 1 : 0)
  const items = sku.price_cents * quantity
  const discount = items >= 39900 ? 4000 : items >= 19900 ? 2000 : 0
  const subsidy = i % 4 === 0 ? Math.min(discount, 1500) : 0
  const shipping = items >= 9900 ? 0 : 800
  const pay = items - discount + shipping
  const status = STATUS_CYCLE[i % STATUS_CYCLE.length]
  const created = Date.now() - (i * 9.5 + 2) * 3600_000
  const date = new Date(created + 8 * 3600_000).toISOString().slice(0, 10).replaceAll('-', '')
  const phone = `1${[3, 5, 8, 7][i % 4]}${String(234567891 + i * 7_654_321).slice(-9)}`
  const timeline: HistoryOrder['timeline'] = [{ status: 'pending_payment', time: new Date(created).toISOString() }]
  if (status !== 'pending_payment' && status !== 'closed') timeline.push({ status: 'paid', time: new Date(created + 60_000).toISOString() })
  if (status === 'shipped' || status === 'completed') timeline.push({ status: 'shipped', time: new Date(created + 20 * 3600_000).toISOString() })
  if (status === 'completed') timeline.push({ status: 'completed', time: new Date(created + 80 * 3600_000).toISOString() })
  if (status === 'closed') timeline.push({ status: 'closed', time: new Date(created + 30 * 60_000).toISOString() })
  return {
    order_no: `O${date}${String(4100 + i * 37).padStart(8, '0')}`,
    trade_no: `T${date}${String(4100 + i * 37).padStart(8, '0')}`,
    shop_id: p.shop_id,
    shop_name: shop(p.shop_id).name,
    buyer_masked: `${phone.slice(0, 3)}****${phone.slice(-4)}`,
    buyer_phone_fp: phoneFingerprint(phone),
    status,
    lines: [{ title: p.title, image: p.image, spec_label: specLabel(sku.spec), price_cents: sku.price_cents, quantity, pay_cents: items - discount, refunded_cents: 0 }],
    items_cents: items,
    discount_cents: discount,
    platform_subsidy_cents: subsidy,
    shipping_cents: shipping,
    pay_cents: pay,
    commission_cents: Math.round((items - discount) * 0.05),
    region: REGIONS[i % REGIONS.length],
    created_at: new Date(created).toISOString(),
    timeline,
    shipment: status === 'shipped' || status === 'completed' ? { carrier: CARRIERS[i % 4], waybill_no: `SF${1300040000 + i * 131}` } : undefined,
  }
})
