import { useInfiniteQuery } from '@tanstack/react-query'
import { createFileRoute, Link, useNavigate } from '@tanstack/react-router'
import { relativeTime } from '@cartpilot/api-client'
import type { CursorPage, Message, MessageType } from '@cartpilot/contracts'
import { Button, EmptyState, ErrorState, Skeleton } from '@cartpilot/ui'
import { clsx } from 'clsx'
import { Bell } from 'lucide-react'
import { PageHeader, Tabs } from '../components/Page'
import { useAction } from '../lib/action'
import { client, queryClient } from '../lib/api'
import { requireLogin } from '../lib/guard'
import { MESSAGE_TYPE } from '../lib/labels'
import { useUi } from '../lib/ui'

type Filter = 'all' | MessageType
const FILTERS: Filter[] = ['all', 'trade', 'aftersale', 'promotion', 'assistant']

export const Route = createFileRoute('/messages')({
  validateSearch: (search: Record<string, unknown>): { type?: Filter } => ({ type: FILTERS.includes(search.type as Filter) && search.type !== 'all' ? (search.type as Filter) : undefined }),
  beforeLoad: requireLogin,
  component: Messages,
})

type MessagePage = CursorPage<Message> & { unread: number }

function Messages() {
  const { type = 'all' } = Route.useSearch()
  const navigate = useNavigate()
  const toast = useUi((s) => s.toast)
  const query = useInfiniteQuery({
    queryKey: ['messages', type],
    queryFn: ({ pageParam }) => client.request<MessagePage>('/messages', { query: { type, cursor: pageParam } }),
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (last) => (last.has_more ? last.next_cursor : undefined),
  })
  /** 已读是可回滚的轻操作：先更新缓存，失败时重新拉取。 */
  const read = useAction((body: { ids?: string[]; all?: boolean; type?: string }, key) => client.request<{ unread: number }>('/messages/read', { method: 'POST', body, idempotencyKey: key }), {
    onMutate: (body) => {
      queryClient.setQueryData<{ pages: MessagePage[]; pageParams: unknown[] }>(['messages', type], (prev) => prev && { ...prev, pages: prev.pages.map((p) => ({ ...p, items: p.items.map((m) => (body.all || body.ids?.includes(m.id) ? { ...m, read: true } : m)) })) })
    },
    onSettled: () => {
      void queryClient.invalidateQueries({ queryKey: ['messages'] })
      void queryClient.invalidateQueries({ queryKey: ['overview'] })
    },
    onError: (error) => toast(error.message, 'danger'),
  })
  const items = query.data?.pages.flatMap((p) => p.items) ?? []
  const unread = query.data?.pages[0].unread ?? 0
  return (
    <div className="b-wrap b-wrap--narrow">
      <PageHeader
        title="消息"
        subtitle={unread ? `${unread} 条未读` : '没有未读消息'}
        actions={
          <Button variant="secondary" size="sm" disabled={!items.some((m) => !m.read)} onClick={() => read.mutate({ all: true, type })}>
            全部已读
          </Button>
        }
      />
      <Tabs label="消息类型" value={type} items={FILTERS.map((f) => ({ value: f, label: f === 'all' ? '全部' : MESSAGE_TYPE[f] }))} onChange={(next) => void navigate({ to: '/messages', search: next === 'all' ? {} : { type: next } })} />
      <div className="b-messages" data-loaded-type={query.isSuccess ? type : undefined}>
        {query.isPending ? (
          Array.from({ length: 4 }, (_, i) => <Skeleton key={i} height={84} radius={18} />)
        ) : query.isError && !query.data ? (
          <ErrorState error={query.error} title="消息没能加载出来" onRetry={() => void query.refetch()} />
        ) : items.length === 0 ? (
          <EmptyState icon={<Bell className="vc-state__icon" aria-hidden />} title="这里还没有消息" body="订单进展、售后结果和助手提醒都会出现在这里。" action={<Link to="/" className="vc-btn vc-btn--secondary">去逛逛</Link>} />
        ) : (
          <ul className="b-card b-message-list">
            {items.map((m) => (
              <li key={m.id}>
                <button
                  type="button"
                  data-message-id={m.id}
                  data-message-type={m.type}
                  className={clsx('b-message', !m.read && 'is-unread')}
                  onClick={() => {
                    if (!m.read) read.mutate({ ids: [m.id] })
                    if (m.link) void navigate({ to: m.link })
                  }}
                >
                  <span className="b-message__type">{MESSAGE_TYPE[m.type]}</span>
                  <span className="b-message__body">
                    <strong>{m.title}</strong>
                    <span className="b-muted">{m.body}</span>
                  </span>
                  <span className="b-muted b-small vc-num">{relativeTime(m.created_at)}</span>
                </button>
              </li>
            ))}
          </ul>
        )}
        {query.hasNextPage && (
          <div className="b-load-more">
            <Button variant="secondary" loading={query.isFetchingNextPage} onClick={() => void query.fetchNextPage()}>
              加载更多
            </Button>
          </div>
        )}
      </div>
    </div>
  )
}
