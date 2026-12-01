import { useQueryClient } from '@tanstack/react-query'
import { Link, Outlet, createFileRoute, redirect, useLocation, useNavigate } from '@tanstack/react-router'
import { ErrorState, Logo, Skeleton, type ThemePreference } from '@cartpilot/ui'
import { Dropdown, Segmented } from 'antd'
import { ChevronDown, LogOut, Menu, Monitor, Moon, Sun } from 'lucide-react'
import { useState } from 'react'
import { Forbidden } from '../components/Block'
import { NAV, navItemFor, useMe, visibleNav } from '../lib/access'
import { api, clearToken, getToken } from '../lib/api'
import { useThemePreference } from '../providers'

export const Route = createFileRoute('/_app')({
  beforeLoad: ({ location }) => {
    if (!getToken()) throw redirect({ to: '/login', search: { redirect: location.href } })
  },
  component: AppLayout,
})

function AppLayout() {
  const me = useMe()
  const { pathname } = useLocation()
  const navigate = useNavigate()
  const queryClient = useQueryClient()
  const [preference, setPreference] = useThemePreference()
  const [navOpen, setNavOpen] = useState(false)
  const current = navItemFor(pathname)
  const group = NAV.find((g) => g.items.includes(current!))

  if (me.isError) return <ErrorState error={me.error} onRetry={() => void me.refetch()} />

  const permissions = me.data?.permissions ?? []
  const allowed = !current || permissions.includes(current.perm)

  async function logout() {
    await api('/auth/sessions/current', { method: 'DELETE' })
    clearToken()
    queryClient.clear()
    await navigate({ to: '/login', search: { redirect: undefined } })
  }

  return (
    <div className="vc-console" data-nav-open={navOpen || undefined}>
      <div className="vc-console__scrim" aria-hidden onClick={() => setNavOpen(false)} />
      <aside className="vc-console__side">
        <div className="vc-console__brand">
          <Logo suffix="运营平台" size={22} />
        </div>
        <nav className="adm-nav" aria-label="主导航" onClick={() => setNavOpen(false)}>
          {me.isPending
            ? Array.from({ length: 9 }, (_, i) => <Skeleton key={i} height={30} radius={8} style={{ margin: '6px 10px' }} />)
            : visibleNav(permissions).map((g) => (
                <div key={g.group} className="adm-nav__group">
                  <p className="adm-nav__label">{g.group}</p>
                  {g.items.map((item) => (
                    <Link key={item.to} to={item.to} className="adm-nav__item" data-active={item === current || undefined}>
                      <item.icon aria-hidden />
                      <span>{item.label}</span>
                    </Link>
                  ))}
                </div>
              ))}
        </nav>
      </aside>
      <div className="vc-console__main">
        <header className="vc-console__top">
          <button type="button" className="vc-console__menu" aria-label="菜单" aria-expanded={navOpen} onClick={() => setNavOpen(true)}>
            <Menu aria-hidden />
          </button>
          <nav className="adm-crumb" aria-label="当前位置">
            {group && <span>{group.group}</span>}
            {current && <span aria-current="page">{current.label}</span>}
          </nav>
          <div className="vc-console__top-spacer" />
          <Segmented<ThemePreference>
            size="small"
            value={preference}
            onChange={setPreference}
            aria-label="外观"
            options={[
              { value: 'light', icon: <Sun size={14} aria-label="浅色" />, title: '浅色' },
              { value: 'dark', icon: <Moon size={14} aria-label="深色" />, title: '深色' },
              { value: 'system', icon: <Monitor size={14} aria-label="跟随系统" />, title: '跟随系统' },
            ]}
          />
          {me.data && (
            <Dropdown
              trigger={['click']}
              menu={{ items: [{ key: 'logout', icon: <LogOut size={14} />, label: '退出登录', onClick: () => void logout() }] }}
            >
              <button type="button" className="adm-user">
                <span className="adm-user__avatar" aria-hidden>
                  {me.data.staff.name.slice(-2)}
                </span>
                <span className="adm-user__text">
                  <span>{me.data.staff.name}</span>
                  <span>{me.data.staff.title}</span>
                </span>
                <ChevronDown size={14} aria-hidden />
              </button>
            </Dropdown>
          )}
        </header>
        <main className="vc-console__content">{me.isPending ? null : allowed ? <Outlet /> : <Forbidden />}</main>
      </div>
    </div>
  )
}
