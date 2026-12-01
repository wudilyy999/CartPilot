import { useQuery } from '@tanstack/react-query'
import { createFileRoute, Link, useNavigate, useRouterState } from '@tanstack/react-router'
import { ApiError, formatTime } from '@cartpilot/api-client'
import type { FlashReservation } from '@cartpilot/contracts'
import { Button, EmptyState, Price, ProductImage, Skeleton, useCountdown } from '@cartpilot/ui'
import { clsx } from 'clsx'
import { useEffect, useState } from 'react'
import { Loadable } from '../components/Loadable'
import { ActionError, PageHeader } from '../components/Page'
import { client, queryClient } from '../lib/api'
import { useSession } from '../lib/session'
import type { FlashItemView, FlashSessionView } from '../lib/types'

export const Route = createFileRoute('/flash')({ component: FlashPage })

function FlashPage() {
  const query = useQuery({ queryKey: ['flash'], queryFn: () => client.request<{ sessions: FlashSessionView[]; server_time: string }>('/flash-sales'), refetchInterval: 15_000 })
  const [picked, setPicked] = useState<string>()
  return (
    <div className="b-wrap">
      <PageHeader title="限时秒杀" subtitle="每场限量，每人限购。倒计时以服务器时间为准。" />
      <Loadable
        query={query}
        errorTitle="秒杀场次没能加载出来"
        skeleton={<Skeleton height={420} radius={24} />}
        empty={(d) => d.sessions.filter((s) => s.status !== 'ended').length === 0 && <EmptyState title="今天的秒杀都结束了" body="明天 10 点、20 点准时开抢。" action={<Link to="/" className="vc-btn vc-btn--secondary">回首页逛逛</Link>} />}
      >
        {(data) => {
          const sessions = data.sessions.filter((s) => s.status !== 'ended')
          const current = sessions.find((s) => s.id === picked) ?? sessions[0]
          return (
            <>
              <div className="b-flash-tabs" role="tablist" aria-label="场次">
                {sessions.map((s) => (
                  <button key={s.id} type="button" role="tab" aria-selected={s.id === current.id} className={clsx('b-flash-tab', s.id === current.id && 'is-active')} onClick={() => setPicked(s.id)}>
                    <strong className="vc-num">{formatTime(s.starts_at).slice(-5)}</strong>
                    <span>{s.status === 'live' ? '抢购中' : '即将开始'}</span>
                  </button>
                ))}
              </div>
              <SessionView key={current.id} session={current} />
            </>
          )
        }}
      </Loadable>
    </div>
  )
}

function SessionView({ session }: { session: FlashSessionView }) {
  const live = session.status === 'live'
  const left = useCountdown(live ? session.ends_at : session.starts_at, session.server_time)
  useEffect(() => {
    if (left.total === 0) void queryClient.invalidateQueries({ queryKey: ['flash'] })
  }, [left.total])
  return (
    <section aria-label={session.title}>
      <p className="b-flash-clock">
        {session.title} · {live ? '距结束' : '距开始'} <span className="vc-num">{left.text}</span>
      </p>
      <ul className="b-flash-list">
        {session.items.map((item) => (
          <FlashRow key={item.activity_sku_id} item={item} live={live && left.total > 0} countdown={left.text} />
        ))}
      </ul>
    </section>
  )
}

/**
 * 抢购按钮状态机（docs/platform/02 §4.1）：未开始 → 抢购 → 排队中 → 抢到去付款 / 已抢光 / 失败。
 * 先取一次性令牌，再提交；返回排队中后轮询预约结果。正确性由服务端保证，前端只防重复点击。
 */
function FlashRow({ item, live, countdown }: { item: FlashItemView; live: boolean; countdown: string }) {
  const signedIn = Boolean(useSession())
  const navigate = useNavigate()
  const href = useRouterState({ select: (s) => s.location.href })
  const [reservationId, setReservationId] = useState(item.my_reservation?.status === 'queued' ? item.my_reservation.reservation_id : undefined)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>()
  const poll = useQuery({
    queryKey: ['flash-reservation', reservationId],
    queryFn: () => client.request<FlashReservation>(`/flash-sales/reservations/${reservationId}`),
    enabled: Boolean(reservationId),
    refetchInterval: (q) => (q.state.data?.status === 'queued' || !q.state.data ? 1000 : false),
  })
  const reservation = poll.data ?? item.my_reservation
  useEffect(() => {
    if (poll.data && poll.data.status !== 'queued') {
      void queryClient.invalidateQueries({ queryKey: ['flash'] })
      void queryClient.invalidateQueries({ queryKey: ['overview'] })
    }
  }, [poll.data])

  async function grab() {
    if (!signedIn) {
      void navigate({ to: '/login', search: { redirect: href } })
      return
    }
    setBusy(true)
    setError(undefined)
    try {
      const { token } = await client.request<{ token: string }>(`/flash-sales/${item.activity_sku_id}/tokens`, { method: 'POST' })
      const result = await client.request<FlashReservation>(`/flash-sales/${item.activity_sku_id}/orders`, { method: 'POST', body: { token } })
      setReservationId(result.reservation_id)
    } catch (caught) {
      setError(caught)
      if (caught instanceof ApiError && ['SOLD_OUT', 'FLASH_LIMIT_REACHED', 'FLASH_ENDED'].includes(caught.code)) void queryClient.invalidateQueries({ queryKey: ['flash'] })
    } finally {
      setBusy(false)
    }
  }

  let action
  if (reservation?.status === 'created') {
    action = (
      <Link to="/pay/$tradeNo" params={{ tradeNo: reservation.trade_no! }} className="vc-btn vc-btn--primary">
        已抢到，去付款
      </Link>
    )
  } else if (reservation?.status === 'queued') {
    action = (
      <Button variant="secondary" loading disabled>
        排队中
      </Button>
    )
  } else if (item.sold_out) {
    action = (
      <Button variant="secondary" disabled>
        已抢光
      </Button>
    )
  } else if (!live) {
    action = (
      <Button variant="secondary" disabled>
        <span className="vc-num">{countdown}</span> 后开抢
      </Button>
    )
  } else {
    action = (
      <Button loading={busy} onClick={() => void grab()}>
        立即抢购
      </Button>
    )
  }

  return (
    <li className="b-flash-row">
      <Link to="/p/$spuId" params={{ spuId: item.product_id }} search={{ source: 'flash' }} className="b-flash-row__media">
        <ProductImage image={item.image} alt={item.title} />
      </Link>
      <div className="b-flash-row__body">
        <Link to="/p/$spuId" params={{ spuId: item.product_id }} search={{ source: 'flash' }} className="b-flash-row__title">
          {item.title}
        </Link>
        <Price cents={item.flash_price_cents} original={item.price_cents} deal className="b-flash-row__price" />
        <div className="b-progressbar" role="progressbar" aria-valuemin={0} aria-valuemax={100} aria-valuenow={Math.round(item.sold_ratio * 100)} aria-label="已抢比例">
          <span style={{ width: `${item.sold_ratio * 100}%` }} />
        </div>
        <p className="b-muted b-small vc-num">
          已抢 {Math.round(item.sold_ratio * 100)}% · 限量 {item.total} 件 · 每人限购 {item.per_user_limit} 件
        </p>
        {reservation?.status === 'failed' && <p className="b-action-error">{reservation.reason}</p>}
        <ActionError error={error ?? poll.error} />
      </div>
      <div className="b-flash-row__action">{action}</div>
    </li>
  )
}
