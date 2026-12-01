import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link, Outlet, useLocation, useNavigate, useRouter } from '@tanstack/react-router'
import { AssistantPanel, useAssistantLaunch } from '@cartpilot/agent-ui'
import type { AgentStatus, MerchantDashboard, PageContext, StaffRole } from '@cartpilot/contracts'
import { Logo, type ThemePreference } from '@cartpilot/ui'
import { App, Badge, Dropdown, Segmented, Switch, Tooltip } from 'antd'
import { clsx } from 'clsx'
import { Bell, ChevronsUpDown, LogOut, Menu, Monitor, Moon, Sparkles, Store, Sun } from 'lucide-react'
import { useState } from 'react'
import { api, client, session } from '../lib/api'
import { AssistantContext } from '../lib/assistant'
import { useShopEvents, useSoundSetting } from '../lib/events'
import { useMe } from '../lib/me'
import { ROLE_LABEL, routePermission, visibleNav } from '../lib/permissions'
import { useThemeMode } from '../lib/theme'
import { Forbidden } from './state'

const THEME_ICON: Record<ThemePreference, typeof Sun> = { light: Sun, dark: Moon, system: Monitor }

function pageContext(pathname: string): PageContext {
  const order = /^\/orders\/([^/]+)$/.exec(pathname)
  if (order) return { page: 'order', order_no: order[1] }
  const as = /^\/aftersale\/([^/]+)$/.exec(pathname)
  if (as) return { page: 'aftersale', as_no: as[1] }
  const edit = /^\/products\/([^/]+)\/edit$/.exec(pathname)
  if (edit) return { page: 'product_edit', product_id: edit[1] }
  return { page: pathname === '/' ? 'dashboard' : 'other' }
}

export function Shell() {
  const me = useMe().data!
  const { pathname } = useLocation()
  const navigate = useNavigate()
  const router = useRouter()
  const queryClient = useQueryClient()
  const { modal } = App.useApp()
  const { preference, setPreference } = useThemeMode()
  const [sound, setSound] = useSoundSetting()
  const canAssistant = me.permissions.includes('assistant.use')

  const todos = useQuery({ queryKey: ['todos'], queryFn: () => api<{ todos: MerchantDashboard['todos'] }>('/dashboard/todos'), refetchInterval: 60_000 })
  const unread = useQuery({ queryKey: ['messages', 'unread'], queryFn: () => api<{ unread: number }>('/messages', { query: { type: undefined } }), refetchInterval: 60_000 })
  const status = useQuery({ queryKey: ['agent-status'], queryFn: () => api<AgentStatus>('/agent/status'), enabled: canAssistant, refetchInterval: 60_000 })
  const live = useShopEvents(true, sound, (link) => void navigate({ to: link }))

  const [panelOpen, setPanelOpen] = useState(false)
  const [navOpen, setNavOpen] = useState(false)
  const [launch, open] = useAssistantLaunch()
  const [launchContext, setLaunchContext] = useState<PageContext>()
  const [conversationId, setConversationId] = useState<string>()

  const switchShop = useMutation({
    mutationFn: (shopId: string) => api<{ session: { access_token: string } }>('/auth/sessions/shop', { method: 'POST', body: { shop_id: shopId } }),
    onSuccess: async (result) => {
      session.set(result.session.access_token)
      queryClient.clear()
      await navigate({ to: '/' })
      await router.invalidate()
    },
  })

  async function logout() {
    await api('/auth/sessions/current', { method: 'DELETE' })
    session.clear()
    queryClient.clear()
    await navigate({ to: '/login' })
  }

  const counts = Object.fromEntries((todos.data?.todos ?? []).map((t) => [t.key, t.count]))
  const required = routePermission(pathname)
  const allowed = !required || me.permissions.includes(required)

  return (
    <AssistantContext.Provider
      value={{
        available: canAssistant && status.data?.available === true,
        open: (prompt, context) => {
          setConversationId(undefined)
          setLaunchContext(context)
          open(prompt)
          setPanelOpen(true)
        },
      }}
    >
      <div className={clsx('vc-console', panelOpen && 'm-console--panel')} data-nav-open={navOpen || undefined}>
        <div className="vc-console__scrim" aria-hidden onClick={() => setNavOpen(false)} />
        <aside className="vc-console__side m-side">
          <div className="vc-console__brand">
            <Logo suffix="商家中心" size={22} />
          </div>
          <nav className="m-nav" aria-label="主菜单" onClick={() => setNavOpen(false)}>
            {visibleNav(me.permissions).map((group, gi) => (
              <div key={group.group ?? gi} className="m-nav__group">
                {group.group && <p className="m-nav__title">{group.group}</p>}
                {group.items.map((item) => {
                  const active = item.to === '/' ? pathname === '/' : pathname === item.to || pathname.startsWith(`${item.to}/`)
                  const badge = item.badge ? counts[item.badge] : 0
                  return (
                    <Link key={item.to} to={item.to} className={clsx('m-nav__item', active && 'is-active')} aria-current={active ? 'page' : undefined}>
                      <item.icon aria-hidden />
                      <span>{item.label}</span>
                      {badge > 0 && <span className="m-nav__badge vc-num">{badge > 99 ? '99+' : badge}</span>}
                    </Link>
                  )
                })}
              </div>
            ))}
          </nav>
          <div className="m-side__foot">
            <Dropdown
              trigger={['click']}
              placement="topLeft"
              menu={{
                items: [
                  ...me.shops.map((s) => ({
                    key: s.id,
                    icon: <Store size={15} />,
                    label: (
                      <span className="m-shop-option">
                        {s.name}
                        <small>{ROLE_LABEL[s.role as StaffRole]}</small>
                      </span>
                    ),
                    disabled: s.id === me.shop.id,
                  })),
                  { type: 'divider' as const },
                  { key: 'logout', icon: <LogOut size={15} />, label: '退出登录' },
                ],
                onClick: ({ key }) => (key === 'logout' ? void logout() : switchShop.mutate(key)),
              }}
            >
              <button type="button" className="m-account">
                <span className="m-account__avatar" aria-hidden>
                  {me.staff.name.slice(0, 1)}
                </span>
                <span className="m-account__text">
                  <span className="m-account__shop">{me.shop.name}</span>
                  <span className="m-account__role">
                    {me.staff.name} · {ROLE_LABEL[me.staff.role]}
                  </span>
                </span>
                <ChevronsUpDown aria-hidden className="m-account__chev" />
              </button>
            </Dropdown>
          </div>
        </aside>
        <div className="vc-console__main">
          <header className="vc-console__top">
            <button type="button" className="vc-console__menu" aria-label="菜单" aria-expanded={navOpen} onClick={() => setNavOpen(true)}>
              <Menu aria-hidden />
            </button>
            <span className={clsx('m-live', `is-${live}`)}>
              <span className="vc-dot">{live === 'open' ? '实时提醒已连接' : live === 'retrying' ? '提醒连接中断，正在重连' : '正在连接实时提醒'}</span>
            </span>
            <div className="vc-console__top-spacer" />
            <Tooltip title="新订单与新售后的提示音">
              <label className="m-top-sound">
                <span>提示音</span>
                <Switch size="small" checked={sound} onChange={setSound} aria-label="提示音" />
              </label>
            </Tooltip>
            <Segmented
              size="small"
              value={preference}
              onChange={(value) => setPreference(value as ThemePreference)}
              aria-label="外观"
              options={(['light', 'dark', 'system'] as const).map((value) => {
                const Icon = THEME_ICON[value]
                return { value, label: <Icon size={14} aria-label={{ light: '浅色', dark: '深色', system: '跟随系统' }[value]} className="m-seg-icon" /> }
              })}
            />
            <Link to="/messages" className="m-top-btn" aria-label={`消息，${unread.data?.unread ?? 0} 条未读`}>
              <Badge count={unread.data?.unread ?? 0} size="small" offset={[2, -2]}>
                <Bell size={18} aria-hidden />
              </Badge>
            </Link>
            {canAssistant && (
              <button
                type="button"
                className={clsx('m-top-assistant', panelOpen && 'is-on')}
                onClick={() => {
                  if (!panelOpen) setLaunchContext(undefined)
                  setPanelOpen(!panelOpen)
                }}
              >
                <Sparkles size={15} aria-hidden />
                经营助手
                <kbd>⌘J</kbd>
              </button>
            )}
          </header>
          <main className="vc-console__content">{allowed ? <Outlet /> : <Forbidden />}</main>
        </div>
        {canAssistant && (
          <AssistantPanel
            client={client}
            open={panelOpen}
            onOpenChange={setPanelOpen}
            status={status.data}
            approvableProposalKinds={status.data?.approvable_proposal_kinds ?? []}
            title="经营助手"
            threadKey={launch.nonce}
            initialPrompt={launch.prompt}
            conversationId={conversationId}
            onCreated={setConversationId}
            onNewConversation={() => {
              setConversationId(undefined)
              open()
            }}
            onExpand={() => {
              setPanelOpen(false)
              void navigate({ to: '/assistant', search: conversationId ? { c: conversationId } : {} })
            }}
            context={launchContext ?? pageContext(pathname)}
            suggestions={['今天的经营有什么异常？', '上周退款率为什么升高？', '哪些商品缺少属性？']}
            greeting={<p className="m-ag-greeting">我可以帮你解读经营数据、查找需要处理的订单与售后，或批量整理商品。涉及修改的操作都会先请你确认。</p>}
            onOpenLink={(link) => {
              if (link.startsWith('/')) void navigate({ to: link })
              else window.open(link, '_blank', 'noopener')
            }}
            onProposalChange={(proposal) => {
              if (proposal.status === 'executed') {
                void queryClient.invalidateQueries()
                modal.success({ title: '已执行', content: proposal.result?.message })
              }
            }}
          />
        )}
      </div>
    </AssistantContext.Provider>
  )
}
