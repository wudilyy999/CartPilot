import * as Dropdown from '@radix-ui/react-dropdown-menu'
import { useQuery } from '@tanstack/react-query'
import { Link, useNavigate, useRouter, useRouterState } from '@tanstack/react-router'
import { AssistantPanel } from '@cartpilot/agent-ui'
import { ApiError } from '@cartpilot/api-client'
import type { ProductCard } from '@cartpilot/contracts'
import { Logo, ProductImage } from '@cartpilot/ui'
import { clsx } from 'clsx'
import { Bell, House, LayoutGrid, LogOut, Monitor, Moon, Search, ShoppingBag, Sparkles, Sun, User, X } from 'lucide-react'
import { useEffect, type ReactNode } from 'react'
import { client, queryClient, signOut } from '../lib/api'
import { useAgentStatus, useAsk, usePageContext } from '../lib/assistant'
import { session, useSession } from '../lib/session'
import { useThemePreference } from '../lib/theme'
import type { Overview } from '../lib/types'
import { useUi } from '../lib/ui'
import { SearchBox } from './SearchBox'

function useCounts() {
  const signedIn = Boolean(useSession())
  const cart = useQuery({ queryKey: ['cart-count'], queryFn: () => client.request<{ count: number }>('/cart/count'), enabled: signedIn })
  const overview = useQuery({ queryKey: ['overview'], queryFn: () => client.request<Overview>('/me/overview'), enabled: signedIn })
  return { cart: signedIn ? cart.data?.count : undefined, unread: signedIn ? overview.data?.unread_messages : undefined, proposals: signedIn ? overview.data?.pending_proposals : undefined }
}

const NOTIFICATION_POLL_MS = 30_000

/** 用户通知流断开或长期静默时，定期重新读取已有的 HTTP 视图。 */
function useNotifications() {
  const signedIn = Boolean(useSession())
  useEffect(() => {
    if (!signedIn) return
    const controller = new AbortController()
    const { signal } = controller
    let lastId: string | undefined
    let lastRefresh = Date.now()
    let retryDelay = 5_000
    const refresh = () => {
      if (signal.aborted || session.signal.aborted) return
      lastRefresh = Date.now()
      for (const name of ['overview', 'messages', 'proposals', 'automations']) {
        void queryClient.invalidateQueries({ queryKey: [name] })
      }
    }
    const fallback = window.setInterval(() => {
      if (!document.hidden && Date.now() - lastRefresh >= NOTIFICATION_POLL_MS) refresh()
    }, NOTIFICATION_POLL_MS)
    void (async () => {
      while (!signal.aborted && !session.signal.aborted) {
        try {
          await client.stream(
            '/events',
            (_event, id) => {
              if (id) lastId = id
              retryDelay = 5_000
              refresh()
            },
            { lastEventId: lastId, signal },
          )
        } catch (error) {
          if (signal.aborted || session.signal.aborted) return
          if (error instanceof ApiError && error.status >= 400 && error.status < 500 && error.status !== 429) {
            console.warn('通知流不可用，改用 HTTP 查询', error)
            refresh()
            return
          }
          console.warn('通知流中断，稍后重连', error)
        }
        const delay = retryDelay
        retryDelay = Math.min(retryDelay * 2, NOTIFICATION_POLL_MS)
        await new Promise((resolve) => setTimeout(resolve, delay))
      }
    })()
    return () => {
      controller.abort()
      window.clearInterval(fallback)
    }
  }, [signedIn])
}

function Badge({ count }: { count?: number }) {
  if (!count) return null
  return <span className="b-badge vc-num">{count > 99 ? '99+' : count}</span>
}

export function ThemeChoice() {
  const [preference, setPreference] = useThemePreference()
  const options = [
    { value: 'light', label: '浅色', icon: Sun },
    { value: 'dark', label: '深色', icon: Moon },
    { value: 'system', label: '跟随系统', icon: Monitor },
  ] as const
  return (
    <div className="b-theme" role="radiogroup" aria-label="外观">
      {options.map(({ value, label, icon: Icon }) => (
        <button key={value} type="button" role="radio" aria-checked={preference === value} aria-label={label} title={label} className={clsx(preference === value && 'is-on')} onClick={() => setPreference(value)}>
          <Icon aria-hidden />
        </button>
      ))}
    </div>
  )
}

function AccountMenu() {
  const user = useSession()?.user
  const toast = useUi((s) => s.toast)
  const navigate = useNavigate()
  const href = useRouterState({ select: (s) => s.location.href })
  if (!user) {
    return (
      <Link to="/login" search={{ redirect: href }} className="b-nav__signin">
        登录
      </Link>
    )
  }
  return (
    <Dropdown.Root modal={false}>
      <Dropdown.Trigger className="b-icon-btn" aria-label="我的账户">
        <User aria-hidden />
      </Dropdown.Trigger>
      <Dropdown.Portal>
        <Dropdown.Content className="b-menu" align="end" sideOffset={10}>
          <div className="b-menu__head">
            <strong>{user.nickname}</strong>
            <span className="vc-num">{user.phone_masked}</span>
          </div>
          {[
            ['/me', '个人中心'],
            ['/orders', '我的订单'],
            ['/me/coupons', '我的优惠券'],
            ['/me/favorites', '收藏'],
            ['/me/proposals', '待我确认'],
            ['/me/addresses', '收货地址'],
            ['/me/security', '账号安全'],
          ].map(([to, label]) => (
            <Dropdown.Item key={to} className="b-menu__item" onSelect={() => void navigate({ to })}>
              {label}
            </Dropdown.Item>
          ))}
          <Dropdown.Separator className="b-menu__sep" />
          <div className="b-menu__row">
            <span>外观</span>
            <ThemeChoice />
          </div>
          <Dropdown.Separator className="b-menu__sep" />
          <Dropdown.Item
            className="b-menu__item"
            onSelect={() => {
              void signOut().catch((error: unknown) => {
                if (session.signal.aborted) return
                if (error instanceof ApiError && error.code === 'SESSION_UNSUPPORTED') {
                  toast(error.message, 'danger')
                } else {
                  console.warn('退出登录失败', error)
                  toast('退出登录失败，请重试。', 'danger')
                }
              })
            }}
          >
            <LogOut aria-hidden /> 退出登录
          </Dropdown.Item>
        </Dropdown.Content>
      </Dropdown.Portal>
    </Dropdown.Root>
  )
}

function Nav() {
  const counts = useCounts()
  const ask = useAsk()
  const open = useUi((s) => s.assistantOpen)
  const setOpen = useUi((s) => s.setAssistantOpen)
  const signedIn = Boolean(useSession())
  const q = useRouterState({ select: (s) => (s.location.pathname === '/search' ? String((s.location.search as { q?: string }).q ?? '') : '') })
  return (
    <header className="b-nav">
      <div className="b-nav__inner">
        <Link to="/" className="b-nav__logo" aria-label="CartPilot 首页">
          <Logo size={22} />
        </Link>
        <nav className="b-nav__links" aria-label="主导航">
          <Link to="/categories" activeProps={{ className: 'is-active' }}>
            分类
          </Link>
          <Link to="/flash" activeProps={{ className: 'is-active' }}>
            秒杀
          </Link>
          <Link to="/coupons" activeProps={{ className: 'is-active' }}>
            领券
          </Link>
          <Link to="/orders" activeProps={{ className: 'is-active' }}>
            订单
          </Link>
        </nav>
        <SearchBox initial={q} className="b-nav__search" />
        <div className="b-nav__tools">
          <Link to="/search" className="b-icon-btn b-only-mobile" aria-label="搜索">
            <Search aria-hidden />
          </Link>
          <button type="button" className={clsx('b-icon-btn b-only-desktop', open && 'is-on')} aria-label="助手（⌘J）" title="助手 ⌘J" onClick={() => (signedIn ? setOpen(!open) : ask())}>
            <Sparkles aria-hidden />
          </button>
          {signedIn && (
            <Link to="/messages" className="b-icon-btn" aria-label={`消息${counts.unread ? `，${counts.unread} 条未读` : ''}`}>
              <Bell aria-hidden />
              <Badge count={counts.unread} />
            </Link>
          )}
          <Link to="/cart" className="b-icon-btn b-only-desktop" aria-label={`购物车${counts.cart ? `，${counts.cart} 种商品` : ''}`}>
            <ShoppingBag aria-hidden />
            <Badge count={counts.cart} />
          </Link>
          <div className="b-only-desktop">
            <AccountMenu />
          </div>
        </div>
      </div>
    </header>
  )
}

function TabBar() {
  const counts = useCounts()
  const ask = useAsk()
  const open = useUi((s) => s.assistantOpen)
  const setOpen = useUi((s) => s.setAssistantOpen)
  const signedIn = Boolean(useSession())
  const pathname = useRouterState({ select: (s) => s.location.pathname })
  const tab = (to: string, label: string, Icon: typeof House, count?: number, exact = false) => (
    <Link to={to} className={clsx('b-tabbar__item', (exact ? pathname === to : pathname.startsWith(to)) && !open && 'is-active')} onClick={() => setOpen(false)}>
      <span className="b-tabbar__icon">
        <Icon aria-hidden />
        <Badge count={count} />
      </span>
      {label}
    </Link>
  )
  return (
    <nav className="b-tabbar" aria-label="底部导航">
      {tab('/', '首页', House, undefined, true)}
      {tab('/categories', '分类', LayoutGrid)}
      <button type="button" className={clsx('b-tabbar__item', (open || pathname.startsWith('/assistant')) && 'is-active')} onClick={() => (signedIn ? setOpen(!open) : ask())}>
        <span className="b-tabbar__icon">
          <Sparkles aria-hidden />
        </span>
        助手
      </button>
      {tab('/cart', '购物车', ShoppingBag, counts.cart)}
      {tab('/me', '我的', User, counts.proposals)}
    </nav>
  )
}

function Assistant() {
  const router = useRouter()
  const navigate = useNavigate()
  const open = useUi((s) => s.assistantOpen)
  const setOpen = useUi((s) => s.setAssistantOpen)
  const thread = useUi((s) => s.thread)
  const newThread = useUi((s) => s.newAssistantThread)
  const setConversation = useUi((s) => s.setPanelConversation)
  const status = useAgentStatus()
  const context = usePageContext()
  const signedIn = Boolean(useSession())
  const onAssistantPage = useRouterState({ select: (s) => s.location.pathname.startsWith('/assistant') })
  if (!signedIn || onAssistantPage) return null
  return (
    <AssistantPanel
      client={client}
      open={open}
      onOpenChange={setOpen}
      status={status.data}
      approvableProposalKinds={status.data?.approvable_proposal_kinds ?? []}
      title="CartPilot 助手"
      threadKey={thread.nonce}
      conversationId={thread.conversationId}
      onCreated={setConversation}
      onNewConversation={newThread}
      onExpand={() => {
        setOpen(false)
        void (thread.conversationId ? navigate({ to: '/assistant/$conversationId', params: { conversationId: thread.conversationId } }) : navigate({ to: '/assistant' }))
      }}
      context={thread.context ?? context}
      initialPrompt={thread.prompt}
      greeting={
        <div className="b-ag-greeting">
          <p className="b-ag-greeting__title">想买点什么？</p>
          <p>告诉我预算和用途，我可以查商品、比价、查订单，也可以帮你设置提醒。</p>
        </div>
      }
      suggestions={context.page === 'product' ? ['这件值得买吗？', '有更便宜的替代品吗？', '降价了提醒我'] : context.page === 'cart' ? ['帮我凑单省钱', '这些能用哪些券？'] : ['600 元以内的降噪耳机', '帮我凑单省钱', '我的包裹到哪了？']}
      onOpenProduct={(product) => void navigate({ to: '/p/$spuId', params: { spuId: product.id }, search: { source: 'assistant' } })}
      onOpenLink={(link) => router.history.push(link)}
      onProposalChange={() => void queryClient.invalidateQueries()}
      productAction={(product) => <CompareMini card={product} />}
    />
  )
}

function CompareMini({ card }: { card: ProductCard }) {
  const selected = useUi((s) => s.compare.some((p) => p.id === card.id))
  const toggle = useUi((s) => s.toggleCompare)
  const toast = useUi((s) => s.toast)
  return (
    <button type="button" className={clsx('b-chip', selected && 'is-on')} aria-pressed={selected} onClick={() => !toggle(card) && toast('最多同时对比 4 件商品')}>
      {selected ? '已加入对比' : '加入对比'}
    </button>
  )
}

function CompareBar() {
  const list = useUi((s) => s.compare)
  const remove = useUi((s) => s.removeCompare)
  const clear = useUi((s) => s.clearCompare)
  const hidden = useRouterState({ select: (s) => ['/compare', '/checkout'].includes(s.location.pathname) || s.location.pathname.startsWith('/pay') })
  if (!list.length || hidden) return null
  return (
    <aside className="b-comparebar" aria-label="对比栏">
      <ul>
        {list.map((p) => (
          <li key={p.id}>
            <ProductImage image={p.image} alt={p.title} className="b-comparebar__thumb" />
            <button type="button" aria-label={`移除 ${p.title}`} onClick={() => remove(p.id)}>
              <X aria-hidden />
            </button>
          </li>
        ))}
      </ul>
      <span className="b-comparebar__text vc-num">{list.length < 2 ? '再选 1 件即可对比' : `已选 ${list.length} / 4`}</span>
      <button type="button" className="b-comparebar__clear" onClick={clear}>
        清空
      </button>
      {list.length >= 2 ? (
        <Link to="/compare" className="vc-btn vc-btn--primary vc-btn--sm">
          开始对比
        </Link>
      ) : (
        <span className="vc-btn vc-btn--primary vc-btn--sm" aria-disabled="true" style={{ opacity: 0.4 }}>
          开始对比
        </span>
      )}
    </aside>
  )
}

function Toasts() {
  const toasts = useUi((s) => s.toasts)
  const dismiss = useUi((s) => s.dismissToast)
  return (
    <div className="b-toasts" aria-live="polite">
      {toasts.map((t) => (
        <div key={t.id} className={clsx('b-toast', `is-${t.tone}`)} role={t.tone === 'danger' ? 'alert' : 'status'}>
          <span>{t.text}</span>
          {t.meta && <span className="b-toast__meta vc-num">{t.meta}</span>}
          <button type="button" aria-label="关闭提示" onClick={() => dismiss(t.id)}>
            <X aria-hidden />
          </button>
        </div>
      ))}
    </div>
  )
}

function Footer() {
  return (
    <footer className="b-footer">
      <div className="b-wrap">
        <p>商品由入驻商家提供并经平台审核，价格以下单结算时为准。</p>
        <div className="b-footer__row">
          <span>Copyright © 2026 CartPilot 多商家平台</span>
          <ThemeChoice />
        </div>
      </div>
    </footer>
  )
}

/** 全局外壳：毛玻璃顶栏、手机底部标签栏、助手侧栏、对比栏与轻提示。 */
export function Shell({ children }: { children: ReactNode }) {
  const assistantOpen = useUi((s) => s.assistantOpen)
  const pathname = useRouterState({ select: (s) => s.location.pathname })
  const focused = /^\/(checkout|pay|login|register|forgot)/.test(pathname)
  const fullBleed = pathname.startsWith('/assistant')
  useNotifications()
  return (
    <div className={clsx('b-app', assistantOpen && !fullBleed && 'has-assistant', focused && 'is-focused', fullBleed && 'is-full')}>
      <a href="#main" className="b-skip">
        跳到正文
      </a>
      <Nav />
      <main id="main" className="b-main">
        {children}
      </main>
      {!fullBleed && <Footer />}
      {!focused && <TabBar />}
      <CompareBar />
      <Assistant />
      <Toasts />
    </div>
  )
}
