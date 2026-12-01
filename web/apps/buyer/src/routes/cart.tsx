import * as Popover from '@radix-ui/react-popover'
import { useQuery } from '@tanstack/react-query'
import { createFileRoute, Link, useNavigate } from '@tanstack/react-router'
import { formatCents } from '@cartpilot/api-client'
import type { Cart, CartLine, CartShopGroup, CheckoutSession } from '@cartpilot/contracts'
import { Button, EmptyState, Note, Price, ProductImage, Skeleton, Stepper } from '@cartpilot/ui'
import { clsx } from 'clsx'
import { ChevronDown, ShoppingBag, Sparkles, Trash2 } from 'lucide-react'
import { useState } from 'react'
import { AssistantInsight } from '../components/AssistantInsight'
import { Loadable } from '../components/Loadable'
import { Confirm, Modal } from '../components/Modal'
import { ActionError, PageHeader } from '../components/Page'
import { useAction } from '../lib/action'
import { client, queryClient } from '../lib/api'
import { useAgentStatus, useAsk } from '../lib/assistant'
import { requireLogin } from '../lib/guard'
import { useQuantityDraft } from '../lib/quantity'
import type { ProductView } from '../lib/types'
import { useUi } from '../lib/ui'

export const Route = createFileRoute('/cart')({ beforeLoad: requireLogin, component: CartPage })

type CartData = Cart & { notice?: string }

const INVALID_REASON: Record<NonNullable<CartLine['invalid_reason']>, string> = { off_shelf: '已下架', out_of_stock: '暂时缺货', spec_changed: '规格已变更' }

/** 购物车写操作都返回最新购物车：直接替换缓存，并展示服务端给出的调整说明。 */
function useCartWrite<V>(run: (vars: V, key: string) => Promise<CartData>) {
  const toast = useUi((s) => s.toast)
  return useAction(run, {
    onSuccess: (cart) => {
      queryClient.setQueryData(['cart'], cart)
      void queryClient.invalidateQueries({ queryKey: ['cart-count'] })
      if (cart.notice) toast(cart.notice)
    },
  })
}

function CartPage() {
  const cart = useQuery({ queryKey: ['cart'], queryFn: () => client.request<CartData>('/cart') })
  return (
    <div className="b-wrap">
      <Loadable
        query={cart}
        errorTitle="购物车没能加载出来"
        skeleton={
          <>
            <PageHeader title="购物车" />
            <div className="b-cart">
              <div className="b-cart__groups">
                <Skeleton height={260} radius={24} />
                <Skeleton height={180} radius={24} />
              </div>
              <Skeleton height={280} radius={24} />
            </div>
          </>
        }
        empty={(data) =>
          data.groups.length === 0 &&
          data.invalid.length === 0 && (
            <>
              <PageHeader title="购物车" />
              <EmptyState
                icon={<ShoppingBag className="vc-state__icon" aria-hidden />}
                title="购物车还是空的"
                body="看看为你挑的好物，或者把想买的告诉助手。"
                action={
                  <Link to="/" className="vc-btn vc-btn--primary">
                    去逛逛
                  </Link>
                }
              />
            </>
          )
        }
      >
        {(data) => <CartBody cart={data} />}
      </Loadable>
    </div>
  )
}

function CartBody({ cart }: { cart: CartData }) {
  const navigate = useNavigate()
  const ask = useAsk()
  const agent = useAgentStatus()
  const [confirmDelete, setConfirmDelete] = useState(false)
  const lines = cart.groups.flatMap((g) => g.lines)
  const selected = lines.filter((l) => l.selected)
  const allSelected = lines.length > 0 && selected.length === lines.length
  const selectAll = useCartWrite((next: boolean, key) => client.request<CartData>('/cart/select', { method: 'POST', body: { selected: next }, idempotencyKey: key }))
  const remove = useCartWrite((ids: string[], key) => client.request<CartData>('/cart/items', { method: 'DELETE', body: { sku_ids: ids }, idempotencyKey: key }))
  const clearInvalid = useCartWrite((_: null, key) => client.request<CartData>('/cart/invalid', { method: 'DELETE', idempotencyKey: key }))
  const checkout = useAction((_: null, key) => client.request<CheckoutSession>('/checkout/sessions', { method: 'POST', body: { source: 'cart' }, idempotencyKey: key }), {
    onSuccess: (session) => void navigate({ to: '/checkout', search: { session: session.id } }),
  })

  return (
    <>
      <PageHeader
        title="购物车"
        subtitle={lines.length ? `共 ${lines.length} 种商品` : undefined}
        actions={
          agent.data?.available !== false && (
            <button type="button" className="b-chip b-chip--ask" onClick={() => ask('帮我凑单省钱：看看购物车怎么搭配用券最划算', { page: 'cart' })}>
              <Sparkles aria-hidden /> 帮我凑单省钱
            </button>
          )
        }
      />
      <div className="b-cart">
        <div className="b-cart__groups">
          {selected.length > 0 && <AssistantInsight target={{ page: 'cart' }} defaultOpen />}
          {lines.length > 0 && (
            <div className="b-cart__toolbar">
              <label className="b-check">
                <input type="checkbox" checked={allSelected} disabled={selectAll.isPending} onChange={(e) => selectAll.mutate(e.target.checked)} />
                全选
              </label>
              <button type="button" className="vc-link b-small" disabled={!selected.length} onClick={() => setConfirmDelete(true)}>
                删除选中
              </button>
            </div>
          )}
          <ActionError error={selectAll.error} />
          {cart.groups.map((group) => (
            <ShopGroup key={group.shop.id} group={group} />
          ))}
          {cart.invalid.length > 0 && (
            <section className="b-card b-cart-group is-invalid" aria-labelledby="invalid-title">
              <header className="b-cart-group__head">
                <h2 id="invalid-title" className="b-cart-group__name">
                  失效商品 <span className="b-muted vc-num">{cart.invalid.length}</span>
                </h2>
                <Button variant="ghost" size="sm" loading={clearInvalid.isPending} onClick={() => clearInvalid.mutate(null)}>
                  清空失效商品
                </Button>
              </header>
              <ActionError error={clearInvalid.error} />
              <ul className="b-cart-lines">
                {cart.invalid.map((line) => (
                  <li key={line.sku_id} className="b-cart-line is-invalid">
                    <span className="b-cart-line__reason">{INVALID_REASON[line.invalid_reason!]}</span>
                    <ProductImage image={line.image} alt={line.title} className="b-line__media" />
                    <div className="b-line__body">
                      <Link to="/p/$spuId" params={{ spuId: line.product_id }} className="b-line__title">
                        {line.title}
                      </Link>
                      <span className="b-line__spec">{line.spec_label}</span>
                      <Link to="/search" search={{ q: line.title.slice(0, 12) }} className="vc-link b-small">
                        找相似
                      </Link>
                    </div>
                  </li>
                ))}
              </ul>
            </section>
          )}
        </div>

        <aside className="b-cart__summary" aria-label="结算">
          <div className="b-card b-summary">
            <h2 className="b-panel__title">合计</h2>
            <dl className="b-breakdown">
              <div>
                <dt>商品金额</dt>
                <dd>{formatCents(cart.summary.items_cents)}</dd>
              </div>
              {cart.summary.shop_discount_cents > 0 && (
                <div className="is-discount">
                  <dt>店铺优惠</dt>
                  <dd>-{formatCents(cart.summary.shop_discount_cents)}</dd>
                </div>
              )}
              {cart.summary.platform_discount_cents > 0 && (
                <div className="is-discount">
                  <dt>平台优惠</dt>
                  <dd>-{formatCents(cart.summary.platform_discount_cents)}</dd>
                </div>
              )}
              <div>
                <dt>运费</dt>
                <dd>{cart.summary.shipping_cents ? formatCents(cart.summary.shipping_cents) : '包邮'}</dd>
              </div>
              <div className="is-total">
                <dt>预计应付</dt>
                <dd>
                  <Price cents={cart.summary.payable_cents} />
                </dd>
              </div>
            </dl>
            <p className="b-muted b-small">已自动按最优方式使用你已领取的券，最终金额以结算页为准。</p>
            <Button size="lg" block disabled={!selected.length} loading={checkout.isPending} onClick={() => checkout.mutate(null)}>
              去结算{cart.summary.selected_count ? `（${cart.summary.selected_count}）` : ''}
            </Button>
            <ActionError error={checkout.error} />
          </div>
        </aside>
      </div>

      {lines.length > 0 && (
        <div className="b-cart-bar">
          <label className="b-check">
            <input type="checkbox" checked={allSelected} disabled={selectAll.isPending} onChange={(e) => selectAll.mutate(e.target.checked)} />
            全选
          </label>
          <Popover.Root>
            <Popover.Trigger className="b-cart-bar__total">
              <span className="b-muted b-small">合计</span>
              <Price cents={cart.summary.payable_cents} />
              <ChevronDown aria-label="优惠明细" />
            </Popover.Trigger>
            <Popover.Portal>
              <Popover.Content className="b-popover" side="top" align="center" sideOffset={12}>
                <p className="b-popover__title">优惠明细</p>
                <dl className="b-breakdown">
                  <div>
                    <dt>商品金额</dt>
                    <dd>{formatCents(cart.summary.items_cents)}</dd>
                  </div>
                  <div className="is-discount">
                    <dt>店铺优惠</dt>
                    <dd>-{formatCents(cart.summary.shop_discount_cents)}</dd>
                  </div>
                  <div className="is-discount">
                    <dt>平台优惠</dt>
                    <dd>-{formatCents(cart.summary.platform_discount_cents)}</dd>
                  </div>
                  <div>
                    <dt>运费</dt>
                    <dd>{cart.summary.shipping_cents ? formatCents(cart.summary.shipping_cents) : '包邮'}</dd>
                  </div>
                </dl>
              </Popover.Content>
            </Popover.Portal>
          </Popover.Root>
          <Button disabled={!selected.length} loading={checkout.isPending} onClick={() => checkout.mutate(null)}>
            结算{cart.summary.selected_count ? `(${cart.summary.selected_count})` : ''}
          </Button>
        </div>
      )}

      <Confirm
        open={confirmDelete}
        onOpenChange={setConfirmDelete}
        title={`删除选中的 ${selected.length} 种商品？`}
        consequence="删除后需要重新加入购物车。"
        confirmLabel="删除"
        danger
        loading={remove.isPending}
        onConfirm={() => remove.mutate(selected.map((l) => l.sku_id), { onSuccess: () => setConfirmDelete(false) })}
      >
        <ActionError error={remove.error} />
      </Confirm>
    </>
  )
}

function ShopGroup({ group }: { group: CartShopGroup }) {
  const all = group.lines.every((l) => l.selected)
  const select = useCartWrite((next: boolean, key) => client.request<CartData>('/cart/select', { method: 'POST', body: { selected: next, shop_id: group.shop.id }, idempotencyKey: key }))
  return (
    <section className="b-card b-cart-group" aria-label={group.shop.name}>
      <header className="b-cart-group__head">
        <label className="b-check">
          <input type="checkbox" checked={all} disabled={select.isPending} aria-label={`选择 ${group.shop.name} 的全部商品`} onChange={(e) => select.mutate(e.target.checked)} />
          <Link to="/shop/$shopId" params={{ shopId: group.shop.id }} className="b-cart-group__name">
            {group.shop.name}
          </Link>
        </label>
        {group.coupon_hint && <span className="b-cart-group__hint">{group.coupon_hint}</span>}
      </header>
      <ActionError error={select.error} />
      <ul className="b-cart-lines">
        {group.lines.map((line) => (
          <CartLineRow key={line.sku_id} line={line} />
        ))}
      </ul>
    </section>
  )
}

function CartLineRow({ line }: { line: CartLine }) {
  const [specOpen, setSpecOpen] = useState(false)
  const patch = useCartWrite((body: { quantity?: number; selected?: boolean; sku_id?: string }, key) => client.request<CartData>(`/cart/items/${line.sku_id}`, { method: 'PATCH', body, idempotencyKey: key }))
  const remove = useCartWrite((_: null, key) => client.request<CartData>('/cart/items', { method: 'DELETE', body: { sku_ids: [line.sku_id] }, idempotencyKey: key }))
  const [quantity, setQuantity] = useQuantityDraft(line.quantity, (next, settle) => patch.mutate({ quantity: next }, { onSettled: settle }))
  return (
    <li className="b-cart-line">
      <input type="checkbox" className="b-cart-line__check" checked={line.selected} disabled={patch.isPending} aria-label={`选择 ${line.title}`} onChange={(e) => patch.mutate({ selected: e.target.checked })} />
      <Link to="/p/$spuId" params={{ spuId: line.product_id }} tabIndex={-1}>
        <ProductImage image={line.image} alt={line.title} className="b-line__media" />
      </Link>
      <div className="b-line__body">
        <Link to="/p/$spuId" params={{ spuId: line.product_id }} className="b-line__title">
          {line.title}
        </Link>
        <button type="button" className="b-spec-btn" onClick={() => setSpecOpen(true)}>
          {line.spec_label}
          <ChevronDown aria-hidden />
        </button>
        {line.price_changed_cents !== undefined && (
          <span className={clsx('b-price-change', line.price_changed_cents < 0 && 'is-down')}>
            比加入时{line.price_changed_cents < 0 ? '降了' : '涨了'} {formatCents(Math.abs(line.price_changed_cents))}
          </span>
        )}
        {line.stock_state === 'low' && <span className="b-stock is-low">库存紧张</span>}
        <div className="b-cart-line__foot">
          <Price cents={line.price_cents} />
          <Stepper value={quantity} max={line.max_quantity} onChange={setQuantity} label={`${line.title} 数量`} />
          <button type="button" className="b-icon-btn" aria-label={`删除 ${line.title}`} disabled={remove.isPending} onClick={() => remove.mutate(null)}>
            <Trash2 aria-hidden />
          </button>
        </div>
        <ActionError error={patch.error ?? remove.error} />
      </div>
      {specOpen && <SpecChooser line={line} onClose={() => setSpecOpen(false)} onPick={(skuId) => patch.mutate({ sku_id: skuId }, { onSuccess: () => setSpecOpen(false) })} pending={patch.isPending} error={patch.error} />}
    </li>
  )
}

function SpecChooser({ line, onClose, onPick, pending, error }: { line: CartLine; onClose: () => void; onPick: (skuId: string) => void; pending: boolean; error: unknown }) {
  const product = useQuery({ queryKey: ['product', line.product_id], queryFn: () => client.request<ProductView>(`/products/${line.product_id}`) })
  return (
    <Modal open onOpenChange={(open) => !open && onClose()} title="更换规格" description={line.title}>
      <Loadable query={product} skeleton={<Skeleton height={120} radius={16} />}>
        {(data) => (
          <div className="b-spec__values">
            {data.skus.map((sku) => (
              <button key={sku.id} type="button" className={clsx('b-spec__value', sku.id === line.sku_id && 'is-on', sku.stock_state === 'out' && 'is-out')} disabled={sku.stock_state === 'out' || sku.id === line.sku_id || pending} onClick={() => onPick(sku.id)}>
                {Object.values(sku.spec).join(' / ')}
                <span className="b-spec__price vc-num">{formatCents(sku.price_cents)}</span>
              </button>
            ))}
          </div>
        )}
      </Loadable>
      <ActionError error={error} />
      <Note>同一商品的其他规格；若购物车已有该规格，会自动合并数量。</Note>
    </Modal>
  )
}
