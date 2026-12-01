import { useQuery } from '@tanstack/react-query'
import { createFileRoute, Link, useNavigate } from '@tanstack/react-router'
import { ApiError, formatCents, newIdempotencyKey } from '@cartpilot/api-client'
import type { CheckoutSession } from '@cartpilot/contracts'
import { Button, EmptyState, ErrorState, Note, Price, ProductImage, Skeleton, UnknownOutcomeState } from '@cartpilot/ui'
import { clsx } from 'clsx'
import { MapPin, Plus } from 'lucide-react'
import { useCallback, useEffect, useRef, useState } from 'react'
import { AddressDialog } from '../components/AddressForm'
import { Modal } from '../components/Modal'
import { ActionError, Countdown, PageHeader } from '../components/Page'
import { client, queryClient } from '../lib/api'
import { requireLogin } from '../lib/guard'
import { placeOrder, type OrderLookup } from '../lib/placeOrder'
import { session as buyerSession } from '../lib/session'
import type { AddressList, Overview } from '../lib/types'
import { useUi } from '../lib/ui'

export const Route = createFileRoute('/checkout')({
  validateSearch: (search: Record<string, unknown>) => ({ session: typeof search.session === 'string' ? search.session : '' }),
  beforeLoad: requireLogin,
  component: CheckoutPage,
})

function CheckoutPage() {
  const { session: id } = Route.useSearch()
  const buyer = useQuery({ queryKey: ['overview'], queryFn: () => client.request<Overview>('/me/overview'), enabled: Boolean(id) })
  if (!id) {
    return (
      <div className="b-wrap b-wrap--narrow">
        <EmptyState title="没有要结算的商品" body="从购物车或商品页发起结算。" action={<Link to="/cart" className="vc-btn vc-btn--primary">去购物车</Link>} />
      </div>
    )
  }
  return (
    <div className="b-wrap b-wrap--narrow">
      <PageHeader title="结算" back={{ to: '/cart', label: '购物车' }} />
      {buyer.isPending ? <Skeleton height={110} radius={24} /> : buyer.isError ? (
        <ErrorState error={buyer.error} title="无法确认当前买家" onRetry={() => void buyer.refetch()} />
      ) : (
        <CheckoutBody key={JSON.stringify([buyer.data.profile.id, id])} buyerId={buyer.data.profile.id} id={id} />
      )}
    </div>
  )
}

type Patch = { address_id?: string; shop_coupons?: Record<string, string | null>; platform_coupon_id?: string | null; remarks?: Record<string, string> }

type Attempt = { key: string; version: string; state: 'pending' | 'busy' }

function CheckoutBody({ buyerId, id }: { buyerId: string; id: string }) {
  const storageKey = `vc.buyer.checkout.v1.${encodeURIComponent(buyerId)}:${encodeURIComponent(id)}`
  const [initial] = useState<Attempt | null>(() => JSON.parse(sessionStorage.getItem(storageKey) ?? 'null'))
  const attempt = useRef(initial)
  const lifetime = useRef<AbortController>(null)
  const navigate = useNavigate()
  const toast = useUi((s) => s.toast)
  const [updating, setUpdating] = useState(false)
  const [updateError, setUpdateError] = useState<unknown>()
  const [addressOpen, setAddressOpen] = useState(false)
  const [phase, setPhase] = useState<'idle' | 'busy' | 'submitting' | 'confirming' | 'unconfirmed' | 'restoring' | 'restoreFailed'>(initial ? 'restoring' : 'idle')
  const [submitError, setSubmitError] = useState<unknown>()
  const [priceChange, setPriceChange] = useState<{ before: number; after: number }>()
  const queryKey = ['checkout', buyerId, id]
  const query = useQuery({ queryKey, queryFn: () => client.request<CheckoutSession>(`/checkout/sessions/${id}`), enabled: phase === 'idle' || phase === 'busy', retry: false })

  const expired = query.error instanceof ApiError && (query.error.code === 'CHECKOUT_EXPIRED' || query.error.status === 404)
  useEffect(() => {
    if (phase === 'busy' && expired && attempt.current?.state === 'busy') {
      sessionStorage.removeItem(storageKey)
      attempt.current = null
      setPhase('idle')
    }
  }, [expired, phase, storageKey])

  const finish = useCallback(async (tradeNo: string) => {
    for (const key of ['cart', 'cart-count', 'overview', 'orders']) {
      void queryClient.invalidateQueries({ queryKey: [key] })
    }
    await navigate({ to: '/pay/$tradeNo', params: { tradeNo }, replace: true })
    sessionStorage.removeItem(storageKey)
  }, [navigate, storageKey])

  const restore = useCallback(async (saved: Attempt, signal: AbortSignal) => {
    setPhase('restoring')
    setSubmitError(undefined)
    try {
      const found = await client.request<OrderLookup>(`/orders/by-request/${encodeURIComponent(saved.key)}`, { signal })
      if (signal.aborted) return
      if (found.status === 'created') {
        await finish(found.trade.trade_no)
      } else if (found.status === 'not_found' && saved.state === 'busy') {
        setPhase('busy')
      } else {
        if (saved.state === 'busy') {
          attempt.current = { ...saved, state: 'pending' }
          sessionStorage.setItem(storageKey, JSON.stringify(attempt.current))
        }
        setPhase('unconfirmed')
      }
    } catch (error) {
      if (signal.aborted || buyerSession.signal.aborted) return
      setSubmitError(error)
      setPhase('restoreFailed')
    }
  }, [finish, storageKey])

  useEffect(() => {
    const controller = new AbortController()
    lifetime.current = controller
    if (initial) void restore(initial, controller.signal)
    return () => controller.abort()
  }, [initial, restore])

  async function submit(version: string, checkFirst = false) {
    const signal = lifetime.current!.signal
    const pending: Attempt = { key: attempt.current?.key ?? newIdempotencyKey(), version: attempt.current?.version ?? version, state: 'pending' }
    setPhase(checkFirst ? 'confirming' : 'submitting')
    setSubmitError(undefined)
    try {
      // 发出 POST 前先保存。即使回执到达前刷新，仍可脱离试算会话按原键查单。
      sessionStorage.setItem(storageKey, JSON.stringify(pending))
      attempt.current = pending
      const outcome = await placeOrder(client, { checkout_session_id: id, version: pending.version }, pending.key, { signal, checkFirst, onUncertain: () => setPhase('confirming') })
      if (signal.aborted) return
      if (outcome.status === 'busy') {
        attempt.current = { ...pending, state: 'busy' }
        sessionStorage.setItem(storageKey, JSON.stringify(attempt.current))
        setPhase('busy')
        return
      }
      if (outcome.status === 'unknown') {
        setSubmitError(outcome.lookupError)
        setPhase('unconfirmed')
        return
      }
      await finish(outcome.trade.trade_no)
    } catch (error) {
      if (signal.aborted || buyerSession.signal.aborted) return
      if (!(error instanceof ApiError) || error.status === 401 || error.status === 403) {
        setPhase(attempt.current ? 'unconfirmed' : 'idle')
        setSubmitError(error)
        return
      }
      sessionStorage.removeItem(storageKey)
      attempt.current = null
      setPhase('idle')
      if (error.code === 'PRICE_CHANGED') {
        setPriceChange({ before: Number(error.body.details?.before_cents), after: Number(error.body.details?.after_cents) })
        await queryClient.invalidateQueries({ queryKey })
        return
      }
      if (error.status === 412) {
        toast('结算信息已更新，请确认后再提交')
        await queryClient.invalidateQueries({ queryKey })
        return
      }
      setSubmitError(error)
    }
  }

  if (phase === 'restoreFailed') {
    return <ErrorState error={submitError} title="原下单请求暂时无法核对" onRetry={() => void restore(attempt.current!, lifetime.current!.signal)} />
  }
  if (phase === 'confirming' || phase === 'restoring') {
    return (
      <div className="b-card b-confirming">
        <UnknownOutcomeState title="正在确认下单结果" body="请求已经发出，但还没收到明确回复。我们正在用同一个请求号核对，刷新后也会继续核对。" />
      </div>
    )
  }

  if (phase === 'unconfirmed') {
    return (
      <div className="b-card b-confirming">
        <Note>暂未确认下单结果。继续核对时会查询原请求，查无订单时会用原请求重试。</Note>
        <ActionError error={submitError} />
        <Button onClick={() => void submit(attempt.current!.version, true)}>继续核对</Button>
      </div>
    )
  }
  if (query.isPending) return <Skeleton height={260} radius={24} />
  if (query.isError) {
    const error = query.error
    return expired ? (
      <EmptyState title={error.message} body="结算信息 15 分钟内有效，回到购物车重新结算即可，价格会重新计算。" action={<Link to="/cart" className="vc-btn vc-btn--primary">回到购物车</Link>} />
    ) : <ErrorState error={error} title="结算信息没能加载出来" onRetry={() => void query.refetch()} />
  }
  const session = query.data

  /** 修改地址/券/留言：携带当前版本，服务端重新试算并返回新版本。版本冲突时重新拉取并提示。 */
  async function update(patch: Patch) {
    setUpdating(true)
    setUpdateError(undefined)
    try {
      const next = await client.request<CheckoutSession>(`/checkout/sessions/${session.id}`, { method: 'PATCH', body: { ...patch, version: session.version } })
      if (attempt.current?.state === 'busy' && next.version !== attempt.current.version) {
        sessionStorage.removeItem(storageKey)
        attempt.current = null
        setPhase('idle')
      }
      queryClient.setQueryData(queryKey, next)
    } catch (error) {
      if (error instanceof ApiError && error.status === 412) {
        toast('结算信息已更新，请确认新的金额')
        await queryClient.invalidateQueries({ queryKey })
      } else {
        setUpdateError(error)
      }
    } finally {
      setUpdating(false)
    }
  }

  const busy = updating || phase === 'submitting'
  return (
    <div className="b-checkout" aria-busy={updating}>
      <p className="b-muted b-small">
        请在 <Countdown to={session.expires_at} /> 内提交，超时需重新结算。
      </p>
      {session.warnings.length > 0 && <Note tone="warning">{session.warnings.join('；')}</Note>}

      <section className="b-card b-co-section" aria-labelledby="co-address">
        <h2 id="co-address" className="b-co-section__title">
          收货地址
        </h2>
        <AddressPicker current={session.address?.id} disabled={busy} onPick={(id) => void update({ address_id: id })} onAdd={() => setAddressOpen(true)} />
      </section>

      {session.shops.map((shop) => (
        <section key={shop.shop.id} className="b-card b-co-section" aria-label={shop.shop.name}>
          <h2 className="b-co-section__title">{shop.shop.name}</h2>
          <ul className="b-co-lines">
            {shop.lines.map((line) => (
              <li key={line.sku_id} className="b-line">
                <ProductImage image={line.image} alt={line.title} className="b-line__media" />
                <div className="b-line__body">
                  <span className="b-line__title">{line.title}</span>
                  <span className="b-line__spec">{line.spec_label}</span>
                </div>
                <div className="b-line__side">
                  <Price cents={line.price_cents} />
                  <span className="b-line__qty vc-num">× {line.quantity}</span>
                  {line.discount_cents > 0 && <span className="b-co-discount vc-num">优惠 {formatCents(line.discount_cents)}</span>}
                </div>
              </li>
            ))}
          </ul>
          <dl className="b-co-rows">
            <div>
              <dt>店铺优惠</dt>
              <dd>
                <select
                  className="b-select b-select--inline"
                  value={shop.selected_coupon_id ?? ''}
                  disabled={busy || shop.coupons.length === 0}
                  aria-label={`${shop.shop.name} 店铺优惠券`}
                  onChange={(e) => void update({ shop_coupons: { [shop.shop.id]: e.target.value || null } })}
                >
                  <option value="">{shop.coupons.length ? '不使用优惠券' : '暂无可用券'}</option>
                  {shop.coupons.map((c) => (
                    <option key={c.id} value={c.id} disabled={!c.applicable}>
                      {c.title}
                      {c.applicable ? ` · 省 ${formatCents(c.discount_cents)}` : ` · ${c.reason ?? '不可用'}`}
                    </option>
                  ))}
                </select>
              </dd>
            </div>
            <div>
              <dt>运费</dt>
              <dd className="vc-num">{shop.shipping_cents ? formatCents(shop.shipping_cents) : '包邮'}</dd>
            </div>
            <div>
              <dt>小计</dt>
              <dd className="vc-num">{formatCents(shop.subtotal_cents)}</dd>
            </div>
          </dl>
          <Remark key={shop.remark ?? ''} initial={shop.remark ?? ''} disabled={busy} onSave={(text) => void update({ remarks: { [shop.shop.id]: text } })} />
        </section>
      ))}

      <section className="b-card b-co-section" aria-labelledby="co-price">
        <h2 id="co-price" className="b-co-section__title">
          价格明细
        </h2>
        <dl className="b-co-rows">
          <div>
            <dt>平台优惠</dt>
            <dd>
              <select
                className="b-select b-select--inline"
                value={session.selected_platform_coupon_id ?? ''}
                disabled={busy || session.platform_coupons.length === 0}
                aria-label="平台优惠券"
                onChange={(e) => void update({ platform_coupon_id: e.target.value || null })}
              >
                <option value="">{session.platform_coupons.length ? '不使用优惠券' : '暂无可用券'}</option>
                {session.platform_coupons.map((c) => (
                  <option key={c.id} value={c.id} disabled={!c.applicable}>
                    {c.title}
                    {c.applicable ? ` · 省 ${formatCents(c.discount_cents)}` : ` · ${c.reason ?? '不可用'}`}
                  </option>
                ))}
              </select>
            </dd>
          </div>
        </dl>
        <dl className="b-breakdown">
          <div>
            <dt>商品金额</dt>
            <dd>{formatCents(session.price.items_cents)}</dd>
          </div>
          <div className="is-discount">
            <dt>店铺优惠</dt>
            <dd>-{formatCents(session.price.shop_discount_cents)}</dd>
          </div>
          <div className="is-discount">
            <dt>平台优惠</dt>
            <dd>-{formatCents(session.price.platform_discount_cents)}</dd>
          </div>
          <div>
            <dt>运费</dt>
            <dd>{session.price.shipping_cents ? formatCents(session.price.shipping_cents) : '包邮'}</dd>
          </div>
        </dl>
        <ActionError error={updateError} />
      </section>

      <div className="b-co-submit">
        <div className="b-co-submit__total">
          <span className="b-muted">应付</span>
          <Price cents={session.price.payable_cents} className={clsx('b-co-submit__price', updating && 'is-stale')} />
        </div>
        <Button size="lg" disabled={!session.address || updating} loading={phase === 'submitting'} onClick={() => void submit(session.version)}>
          {phase === 'busy' ? '重试提交' : '提交订单'}
        </Button>
      </div>
      {phase === 'busy' && <Note tone="warning">下单繁忙，本次提交未受理。请稍后重试。</Note>}
      {!session.address && <p className="b-action-error">请先添加收货地址</p>}
      <ActionError error={submitError} />

      {addressOpen && <AddressDialog open onOpenChange={setAddressOpen} onSaved={(a) => void update({ address_id: a.id })} />}
      <Modal
        open={Boolean(priceChange)}
        onOpenChange={(open) => !open && setPriceChange(undefined)}
        title="价格有变化"
        description="商品价格或优惠在你结算期间发生了变化，已按最新价格重新计算。"
        footer={
          <Button block onClick={() => setPriceChange(undefined)}>
            知道了，确认新金额
          </Button>
        }
      >
        {priceChange && (
          <dl className="b-breakdown">
            <div>
              <dt>之前应付</dt>
              <dd className="b-strike">{formatCents(priceChange.before)}</dd>
            </div>
            <div className="is-total">
              <dt>现在应付</dt>
              <dd>{formatCents(priceChange.after)}</dd>
            </div>
          </dl>
        )}
      </Modal>
    </div>
  )
}

function AddressPicker({ current, disabled, onPick, onAdd }: { current?: string; disabled: boolean; onPick: (id: string) => void; onAdd: () => void }) {
  const query = useQuery({ queryKey: ['addresses'], queryFn: () => client.request<AddressList>('/me/addresses') })
  if (query.isPending) return <Skeleton height={72} radius={16} />
  if (query.isError) return <ErrorState error={query.error} title="地址没能加载出来" onRetry={() => void query.refetch()} />
  if (query.data.items.length === 0) {
    return (
      <button type="button" className="b-address-add" onClick={onAdd}>
        <Plus aria-hidden /> 添加收货地址
      </button>
    )
  }
  return (
    <div className="b-addresses" role="radiogroup" aria-label="收货地址">
      {query.data.items.map((a) => (
        <button key={a.id} type="button" role="radio" aria-checked={a.id === current} className={clsx('b-address', a.id === current && 'is-on')} disabled={disabled} onClick={() => a.id !== current && onPick(a.id)}>
          <MapPin aria-hidden />
          <span>
            <strong>
              {a.receiver} <span className="vc-num b-muted">{a.phone_masked}</span>
            </strong>
            <span className="b-muted b-small">
              {a.region} {a.detail}
            </span>
          </span>
        </button>
      ))}
      {query.data.items.length < query.data.limit && (
        <button type="button" className="b-address-add" onClick={onAdd}>
          <Plus aria-hidden /> 新增地址
        </button>
      )}
    </div>
  )
}

function Remark({ initial, disabled, onSave }: { initial: string; disabled: boolean; onSave: (text: string) => void }) {
  const [text, setText] = useState(initial)
  return (
    <label className="b-field b-co-remark">
      <span>给商家留言</span>
      <input className="b-input" value={text} maxLength={200} disabled={disabled} placeholder="选填，200 字以内" onChange={(e) => setText(e.target.value)} onBlur={() => text !== initial && onSave(text)} />
    </label>
  )
}
