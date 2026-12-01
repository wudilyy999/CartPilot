import { readFileSync } from 'node:fs'
import type { Cents, ProductCard, ShopBrief, Sku, StockState } from '@cartpilot/contracts'

interface RawProduct {
  id: string
  title: string
  brand: string
  category_id: string
  shop_id: string
  subtitle: string
  description: string
  highlights: { label: string; detail: string }[]
  attributes: Record<string, string>
  spec_dims: string[]
  skus: { id: string; spec: Record<string, string>; price_cents: number; stock: number }[]
  rating: number
  review_count: number
  sales: number
  image: string
  kind?: string
}

interface RawShop { id: string; name: string; wordmark: string; intro: string }

const raw = JSON.parse(readFileSync(new URL('../../../../src/main/resources/catalog/catalog.json', import.meta.url), 'utf8')) as { notice: string; categories: { id: string; name: string; tagline: string }[]; shops: RawShop[]; products: RawProduct[] }
/** 扩充目录：译自外文数据集的导入商品，暂无实拍图（scripts/build_import.py 生成）。 */
const imported = JSON.parse(readFileSync(new URL('../../../../src/main/resources/catalog/catalog-import.json', import.meta.url), 'utf8')) as { notice: string; shops: RawShop[]; products: RawProduct[] }

const importedIds = new Set(imported.products.map((p) => p.id))

/** 商品详情页底部的数据来源说明：精选商品与导入商品来源不同。 */
export function dataNotice(id: string) {
  return importedIds.has(id) ? imported.notice : raw.notice
}

/** 商品形态（二级分类）：精选商品按图片键归类；导入商品自带。 */
const KIND: Record<string, string> = {
  'neck-pillow': '颈枕眼罩', 'eye-mask': '颈枕眼罩', 'silicone-earplugs': '颈枕眼罩', 'travel-set': '颈枕眼罩',
  suitcase: '行李箱', 'luggage-scale': '行李配件', 'luggage-strap': '行李配件', 'passport-pouch': '行李配件',
  backpack: '背包', 'lightweight-backpack': '背包', 'rolltop-backpack': '背包', 'waist-pack': '背包',
  headphones: '耳机', earbuds: '耳机', charger: '充电器', 'charger-multiport': '充电器', 'travel-adapter': '充电器',
  'power-bank': '移动电源', dock: '数据配件', 'usb-cable': '数据配件', 'card-reader': '数据配件', 'phone-tripod': '数据配件', 'neck-fan': '小电器',
  mug: '杯具茶具', 'tea-set': '杯具茶具', towel: '毛巾布艺', 'linen-cushion': '毛巾布艺', 'gauze-towel': '毛巾布艺',
  lantern: '照明', flashlight: '照明', 'sleeping-bag': '睡袋睡垫', 'sleeping-pad': '睡袋睡垫', 'silk-liner': '睡袋睡垫',
  'trekking-pole': '登山装备', 'climbing-rope': '登山装备', windbreaker: '登山装备', 'camping-stool': '露营家具', 'titanium-cookware': '炊具餐盒',
  curtain: '窗帘', 'packing-cube': '收纳整理', 'shoe-bags': '收纳整理', bottle: '水壶', 'collapsible-bottle': '水壶',
  umbrella: '雨具', slippers: '拖鞋', 'travel-bottles-glass': '分装瓶', 'stone-diffuser': '香薰', 'cork-trivet': '餐桌小物',
  'laptop-stand': '支架', 'hair-dryer': '吹风机', shaver: '剃须刀', cutlery: '餐具', 'metal-cutlery': '餐具',
  'pour-over': '咖啡器具', 'glass-pour-over': '咖啡器具', 'drying-rack': '晾晒熨烫', 'garment-steamer': '晾晒熨烫',
  'food-box': '炊具餐盒', 'storage-box': '收纳箱', 'food-bag': '保鲜', 'desk-lamp': '台灯', mouse: '鼠标', folder: '文件收纳',
  'pet-carrier': '宠物出行', 'steel-pet-fountain': '宠物喂水', 'pet-brush': '宠物清洁',
}

export type ProductStatus = 'on_sale' | 'in_warehouse' | 'auditing' | 'rejected' | 'taken_down' | 'draft'

export interface StockRow {
  available: number
  reserved: number
  sold: number
  alert_threshold: number
}

export interface SkuRow {
  id: string
  product_id: string
  spec: Record<string, string>
  price_cents: Cents
  original_price_cents?: Cents
  code: string
  stock: StockRow
}

export interface ProductRow {
  id: string
  title: string
  brand: string
  category_id: string
  shop_id: string
  subtitle: string
  description: string
  highlights: { label: string; detail: string }[]
  attributes: Record<string, string>
  spec_dims: string[]
  skus: SkuRow[]
  rating: number
  review_count: number
  sales: number
  image: string
  /** 二级分类（商品形态） */
  kind: string
  status: ProductStatus
  reject_reason?: string
  created_at: string
  updated_at: string
  version: number
}

export interface ShopRow {
  id: string
  name: string
  wordmark: string
  intro: string
  rating: number
  followers: number
  opened_at: string
  status: 'active' | 'frozen' | 'terminated'
}

const daysAgo = (days: number) => new Date(Date.now() - days * 86400_000).toISOString()

export const categories = raw.categories

export const shops: ShopRow[] = [...raw.shops, ...imported.shops].map((shop, index) => ({
  ...shop,
  rating: Number((4.9 - (index % 4) * 0.1).toFixed(1)),
  followers: 12000 + index * 7310,
  opened_at: daysAgo(400 + index * 37),
  status: 'active',
}))

export const products: ProductRow[] = [...raw.products, ...imported.products].map((product, index) => ({
  ...product,
  kind: product.kind ?? KIND[product.image],
  skus: product.skus.map((sku) => ({
    id: sku.id,
    product_id: product.id,
    spec: sku.spec,
    price_cents: sku.price_cents,
    original_price_cents: index % 5 === 0 ? Math.round(sku.price_cents * 1.25 / 1000) * 1000 - 100 : undefined,
    code: sku.id,
    stock: { available: sku.stock, reserved: 0, sold: Math.floor(product.sales / product.skus.length), alert_threshold: 10 },
  })),
  status: 'on_sale',
  created_at: daysAgo(30 + (index % 60)),
  updated_at: daysAgo(index % 20),
  version: 1,
}))

export function product(id: string) {
  return products.find((item) => item.id === id)
}

export function sku(id: string) {
  for (const item of products) {
    const found = item.skus.find((s) => s.id === id)
    if (found) return { product: item, sku: found }
  }
  return undefined
}

export function shop(id: string) {
  return shops.find((item) => item.id === id)!
}

export function shopBrief(id: string): ShopBrief {
  const row = shop(id)
  return { id: row.id, name: row.name, wordmark: row.wordmark, rating: row.rating, followers: row.followers }
}

export function stockState(stock: StockRow): StockState {
  if (stock.available <= 0) return 'out'
  return stock.available <= 10 ? 'low' : 'in_stock'
}

export function specLabel(spec: Record<string, string>) {
  return Object.values(spec).join(' · ')
}

export function salesLabel(sales: number) {
  if (sales >= 10000) return `已售 ${(sales / 10000).toFixed(1)}万+`
  if (sales >= 1000) return `已售 ${Math.floor(sales / 1000)}千+`
  return `已售 ${sales}`
}

export function minPrice(row: ProductRow) {
  return Math.min(...row.skus.map((s) => s.price_cents))
}

export function toSku(row: SkuRow): Sku {
  return {
    id: row.id,
    spec: row.spec,
    price_cents: row.price_cents,
    original_price_cents: row.original_price_cents,
    stock_state: stockState(row.stock),
    stock_hint: row.stock.available > 0 && row.stock.available <= 10 ? `仅剩 ${row.stock.available} 件` : undefined,
    purchase_limit: Math.min(10, Math.max(1, row.stock.available)),
  }
}

export function toCard(row: ProductRow): ProductCard {
  const cheapest = row.skus.reduce((a, b) => (a.price_cents <= b.price_cents ? a : b))
  const tags: string[] = []
  if (cheapest.original_price_cents) tags.push('限时直降')
  if (minPrice(row) >= 9900) tags.push('包邮')
  if (row.skus.every((s) => s.stock.available === 0)) tags.push('暂时缺货')
  return {
    id: row.id,
    title: row.title,
    brand: row.brand,
    subtitle: row.subtitle,
    image: row.image,
    price_cents: cheapest.price_cents,
    original_price_cents: cheapest.original_price_cents,
    rating: row.rating,
    review_count: row.review_count,
    sales_label: salesLabel(row.sales),
    shop_name: shop(row.shop_id).name,
    tags,
  }
}

/** 导入商品暂无实拍图，图片键为 placeholder/{类型}。 */
export function hasPhoto(row: ProductRow) {
  return !row.image.startsWith('placeholder/')
}

export function firstAvailable(p: ProductRow) {
  return p.skus.find((s) => s.stock.available > 0) ?? p.skus[0]
}

export function onSale() {
  return products.filter((item) => item.status === 'on_sale' && shop(item.shop_id).status === 'active')
}

/** 产地在目录里存国家代码，买家端显示中文名。 */
export const ORIGIN_NAME: Record<string, string> = { CN: '中国大陆', JP: '日本', KR: '韩国', DE: '德国', US: '美国', ES: '西班牙', VN: '越南', PT: '葡萄牙', SG: '新加坡', TW: '中国台湾' }

/** 商品对比表（B-PROD-06）：对比页与助手的对比卡共用。 */
export function compareRows(rows: ProductRow[]) {
  const line = (name: string, values: (string | null)[]) => ({ name, values, different: new Set(values).size > 1 })
  const attrNames = [...new Set(rows.flatMap((p) => Object.keys(p.attributes)))]
  const dimNames = [...new Set(rows.flatMap((p) => p.spec_dims))]
  return [
    line('品牌', rows.map((p) => p.brand)),
    line('分类', rows.map((p) => categories.find((x) => x.id === p.category_id)!.name)),
    line('评分', rows.map((p) => p.rating.toFixed(1))),
    line('评价数', rows.map((p) => String(p.review_count))),
    line('销量', rows.map((p) => toCard(p).sales_label)),
    line('店铺', rows.map((p) => shop(p.shop_id).name)),
    line('库存', rows.map((p) => (p.skus.some((s) => s.stock.available > 0) ? '有货' : '缺货'))),
    ...attrNames.map((name) => line(name, rows.map((p) => (name === '产地' ? ORIGIN_NAME[p.attributes[name]] : p.attributes[name]) ?? null))),
    ...dimNames.map((name) => line(`可选${name}`, rows.map((p) => (p.spec_dims.includes(name) ? [...new Set(p.skus.map((s) => s.spec[name]))].join('、') : null)))),
  ]
}
