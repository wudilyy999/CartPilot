import { useInfiniteQuery, useMutation, useQueryClient } from '@tanstack/react-query'
import { createFileRoute, useNavigate } from '@tanstack/react-router'
import { relativeTime } from '@cartpilot/api-client'
import type { CursorPage } from '@cartpilot/contracts'
import { ErrorState } from '@cartpilot/ui'
import { App, Button, Segmented } from 'antd'
import { clsx } from 'clsx'
import { BellRing, ClipboardCheck, Megaphone, PackageCheck, RotateCcw } from 'lucide-react'
import { Empty, TableSkeleton } from '../../components/state'
import { BASE, api, download } from '../../lib/api'

type MessageType = 'order' | 'aftersale' | 'audit' | 'platform'
type Message = { id: string; type: MessageType; title: string; body: string; link?: string; created_at: string; read: boolean }

const TYPES: { value: MessageType | 'all'; label: string }[] = [
  { value: 'all', label: '全部' },
  { value: 'order', label: '新订单' },
  { value: 'aftersale', label: '售后' },
  { value: 'audit', label: '审核结果' },
  { value: 'platform', label: '平台通知' },
]
const ICON = { order: PackageCheck, aftersale: RotateCcw, audit: ClipboardCheck, platform: Megaphone }

export const Route = createFileRoute('/_app/messages')({
  validateSearch: (search: Record<string, unknown>): { type?: MessageType } => (TYPES.some((t) => t.value === search.type && t.value !== 'all') ? { type: search.type as MessageType } : {}),
  component: Messages,
})

function Messages() {
  const { type } = Route.useSearch()
  const navigate = useNavigate({ from: Route.fullPath })
  const queryClient = useQueryClient()
  const { message } = App.useApp()
  const list = useInfiniteQuery({
    queryKey: ['messages', 'list', type],
    queryFn: ({ pageParam }) => api<CursorPage<Message> & { unread: number }>('/messages', { query: { type, cursor: pageParam } }),
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (last) => (last.has_more ? last.next_cursor : undefined),
  })
  const read = useMutation({
    mutationFn: (body: { ids?: string[]; all?: boolean }) => api<{ unread: number }>('/messages/read', { method: 'POST', body }),
    onSuccess: () => void queryClient.invalidateQueries({ queryKey: ['messages'] }),
    onError: (error) => message.error(error.message),
  })

  const items = list.data?.pages.flatMap((p) => p.items) ?? []
  const unread = list.data?.pages[0].unread ?? 0

  return (
    <>
      <div className="vc-page-head">
        <div>
          <h1>消息</h1>
          <p>新订单、售后、审核结果与平台通知。{unread > 0 && `${unread} 条未读。`}</p>
        </div>
        <div className="vc-page-head__actions">
          <Button disabled={unread === 0} loading={read.isPending && read.variables?.all} onClick={() => read.mutate({ all: true })}>
            全部标为已读
          </Button>
        </div>
      </div>
      <section className="vc-panel m-panel-flush">
        <div className="m-toolbar">
          <Segmented value={type ?? 'all'} options={TYPES} onChange={(value) => void navigate({ search: value === 'all' ? {} : { type: value as MessageType } })} />
        </div>
        {list.isPending ? (
          <TableSkeleton rows={6} />
        ) : list.isError && items.length === 0 ? (
          <ErrorState error={list.error} onRetry={() => void list.refetch()} />
        ) : items.length === 0 ? (
          <Empty title={type ? '这一类暂时没有消息' : '还没有消息'} body="新订单与售后会实时推送到这里，并在顶栏铃铛上提醒。" />
        ) : (
          <ul className="m-msgs">
            {items.map((m) => {
              const Icon = ICON[m.type] ?? BellRing
              return (
                <li key={m.id}>
                  <button
                    type="button"
                    className={clsx('m-msg', !m.read && 'is-unread')}
                    onClick={() => {
                      if (!m.read) read.mutate({ ids: [m.id] })
                      if (m.link?.startsWith('/exports/')) download(`${BASE}${m.link}/file`).catch((error: Error) => message.error(error.message))
                      else if (m.link) void navigate({ to: m.link })
                    }}
                  >
                    <span className={clsx('m-msg__icon', `is-${m.type}`)}>
                      <Icon size={16} aria-hidden />
                    </span>
                    <span className="m-msg__body">
                      <span className="m-msg__title">{m.title}</span>
                      <span className="m-msg__text">{m.body}</span>
                    </span>
                    <time className="m-faint">{relativeTime(m.created_at)}</time>
                  </button>
                </li>
              )
            })}
          </ul>
        )}
        {list.hasNextPage && (
          <div className="m-more">
            <Button type="text" loading={list.isFetchingNextPage} onClick={() => void list.fetchNextPage()}>
              加载更多
            </Button>
          </div>
        )}
      </section>
    </>
  )
}
