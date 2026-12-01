import { useQuery } from '@tanstack/react-query'
import { createFileRoute, Link } from '@tanstack/react-router'
import { formatDate } from '@cartpilot/api-client'
import { Skeleton } from '@cartpilot/ui'
import { Bell, Bot, ChevronRight, ClipboardCheck, Heart, History, MapPin, PackageCheck, RotateCcw, Shield, Star, Ticket, Truck, Wallet } from 'lucide-react'
import { Loadable } from '../components/Loadable'
import { ThemeChoice } from '../components/Shell'
import { client } from '../lib/api'
import { requireLogin } from '../lib/guard'
import type { Overview } from '../lib/types'

export const Route = createFileRoute('/me/')({ beforeLoad: requireLogin, component: MePage })

function MePage() {
  const query = useQuery({ queryKey: ['overview'], queryFn: () => client.request<Overview>('/me/overview') })
  return (
    <div className="b-wrap b-wrap--narrow">
      <Loadable
        query={query}
        errorTitle="个人中心没能加载出来"
        skeleton={
          <div className="b-me">
            <Skeleton height={120} radius={24} />
            <Skeleton height={140} radius={24} />
            <Skeleton height={240} radius={24} />
          </div>
        }
      >
        {(o) => (
          <div className="b-me">
            <header className="b-me__head">
              <span className="b-avatar" aria-hidden>
                {o.profile.nickname.slice(0, 1)}
              </span>
              <div>
                <h1 className="b-page-title">{o.profile.nickname}</h1>
                <p className="b-muted vc-num">
                  {o.profile.phone_masked} · {formatDate(o.profile.member_since)} 加入
                </p>
              </div>
            </header>

            <section className="b-card b-me__orders" aria-labelledby="me-orders">
              <div className="b-co-section__head">
                <h2 id="me-orders" className="b-co-section__title">
                  我的订单
                </h2>
                <Link to="/orders" className="b-more">
                  全部订单 <ChevronRight aria-hidden />
                </Link>
              </div>
              <div className="b-me__counts">
                {[
                  { to: '/orders', search: { status: 'pending_payment' as const }, label: '待付款', icon: Wallet, count: o.order_counts.pending_payment },
                  { to: '/orders', search: { status: 'paid' as const }, label: '待发货', icon: PackageCheck, count: o.order_counts.paid },
                  { to: '/orders', search: { status: 'shipped' as const }, label: '待收货', icon: Truck, count: o.order_counts.shipped },
                  { to: '/orders', search: { status: 'to_review' as const }, label: '待评价', icon: Star, count: o.order_counts.to_review },
                  { to: '/aftersale', search: { status: 'active' as const }, label: '退款/售后', icon: RotateCcw, count: o.order_counts.aftersale },
                ].map(({ to, search, label, icon: Icon, count }) => (
                  <Link key={label} to={to} search={search} className="b-me__count">
                    <span className="b-me__count-icon">
                      <Icon aria-hidden />
                      {count > 0 && <span className="b-badge vc-num">{count}</span>}
                    </span>
                    {label}
                  </Link>
                ))}
              </div>
            </section>

            <div className="b-me__stats">
              <Link to="/me/coupons" className="b-card b-me__stat">
                <strong className="vc-num">{o.coupon_count}</strong>
                <span>优惠券</span>
              </Link>
              <Link to="/me/favorites" className="b-card b-me__stat">
                <strong className="vc-num">{o.favorite_count}</strong>
                <span>收藏</span>
              </Link>
              <Link to="/me/history" className="b-card b-me__stat">
                <strong className="vc-num">{o.history_count}</strong>
                <span>足迹</span>
              </Link>
            </div>

            <section className="b-card b-list-menu" aria-label="助手">
              <MenuRow to="/me/proposals" icon={ClipboardCheck} label="待我确认" hint="助手提出的操作，确认后才会执行" count={o.pending_proposals} />
              <MenuRow to="/me/automations" icon={Bot} label="我的提醒" hint="降价提醒、到货提醒、物流跟进" />
              <MenuRow to="/messages" icon={Bell} label="消息" count={o.unread_messages} />
            </section>

            <section className="b-card b-list-menu" aria-label="设置">
              <MenuRow to="/me/addresses" icon={MapPin} label="收货地址" />
              <MenuRow to="/me/security" icon={Shield} label="账号安全" hint="密码、手机号、登录设备" />
              <MenuRow to="/me/favorites" icon={Heart} label="收藏" />
              <MenuRow to="/me/history" icon={History} label="浏览足迹" />
              <MenuRow to="/me/coupons" icon={Ticket} label="我的优惠券" />
              <div className="b-list-menu__row">
                <span className="b-list-menu__label">外观</span>
                <ThemeChoice />
              </div>
            </section>
          </div>
        )}
      </Loadable>
    </div>
  )
}

function MenuRow({ to, icon: Icon, label, hint, count }: { to: string; icon: typeof Bell; label: string; hint?: string; count?: number }) {
  return (
    <Link to={to} className="b-list-menu__row">
      <Icon aria-hidden className="b-list-menu__icon" />
      <span className="b-list-menu__label">
        {label}
        {hint && <span className="b-muted b-small">{hint}</span>}
      </span>
      {count !== undefined && count > 0 && <span className="b-count vc-num">{count}</span>}
      <ChevronRight aria-hidden className="b-list-menu__chevron" />
    </Link>
  )
}
