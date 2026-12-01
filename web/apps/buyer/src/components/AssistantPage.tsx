import { useQuery } from '@tanstack/react-query'
import { Link, useNavigate, useRouter } from '@tanstack/react-router'
import { relativeTime } from '@cartpilot/api-client'
import { SavedPreferences, AssistantThread, ProposalCard } from '@cartpilot/agent-ui'
import type { AgentMessage, Conversation, CursorPage } from '@cartpilot/contracts'
import { EmptyState, ErrorState, Price, ProductImage, Skeleton } from '@cartpilot/ui'
import { clsx } from 'clsx'
import { Plus, Sparkles } from 'lucide-react'
import { client, queryClient } from '../lib/api'
import { useAgentStatus } from '../lib/assistant'
import { useUi } from '../lib/ui'
import { CompareToggle } from './ProductCard'

type ConversationDetail = Conversation & { messages: AgentMessage[]; active_run_id?: string }

const SUGGESTIONS = ['600 元以内、适合长途飞行的降噪耳机', '帮我凑单省钱', '我的包裹到哪了？', '给爸妈挑个保温壶']

/**
 * 助手全页（P-B25）：左侧会话列表，中间对话，右侧“本次找到的商品 / 方案”工作区。
 * 工作区读取会话详情；每次回复结束或预览状态变化后刷新。
 */
export function AssistantPage({ conversationId }: { conversationId?: string }) {
  const navigate = useNavigate()
  const router = useRouter()
  const status = useAgentStatus()
  const list = useQuery({ queryKey: ['conversations'], queryFn: () => client.request<CursorPage<Conversation>>('/agent/conversations') })
  const detail = useQuery({
    queryKey: ['conversation', conversationId],
    queryFn: () => client.request<ConversationDetail>(`/agent/conversations/${conversationId}`),
    enabled: Boolean(conversationId),
  })
  const products = [...new Map((detail.data?.messages ?? []).flatMap((m) => m.products ?? []).map((p) => [p.id, p])).values()]
  const proposals = (detail.data?.messages ?? []).flatMap((m) => m.proposals ?? [])

  return (
    <div className="b-assistant">
      <aside className="b-assistant__list" aria-label="会话">
        <Link to="/assistant" className="b-assistant__new">
          <Plus aria-hidden /> 新对话
        </Link>
        {list.isPending ? (
          <Skeleton height={160} radius={12} />
        ) : list.isError ? (
          <ErrorState error={list.error} title="会话没能加载出来" onRetry={() => void list.refetch()} />
        ) : list.data.items.length === 0 ? (
          <p className="b-muted b-small">还没有历史会话。</p>
        ) : (
          <ul>
            {list.data.items.map((c) => (
              <li key={c.id}>
                <Link to="/assistant/$conversationId" params={{ conversationId: c.id }} className={clsx('b-assistant__conv', c.id === conversationId && 'is-active')}>
                  <strong>{c.title || '新对话'}</strong>
                  <span className="b-muted b-small">{c.preview || relativeTime(c.updated_at)}</span>
                </Link>
              </li>
            ))}
          </ul>
        )}
        <SavedPreferences client={client} />
      </aside>

      <section className="b-assistant__chat" aria-label="对话">
        <header className="b-assistant__head">
          <h1>
            <Sparkles aria-hidden /> {detail.data?.title || 'CartPilot 助手'}
          </h1>
          {status.data && <span className={clsx('b-pill', !status.data.available && 'is-warn')}>{status.data.available ? status.data.model_label : '暂不可用'}</span>}
        </header>
        {status.data && !status.data.available ? (
          <EmptyState title="助手暂时不可用" body={status.data.reason ?? '模型服务正在恢复。浏览、下单与售后都不受影响。'} action={<Link to="/" className="vc-btn vc-btn--secondary">继续逛逛</Link>} />
        ) : (
          <AssistantThread
            key={conversationId ?? 'new'}
            client={client}
            variant="page"
            approvableProposalKinds={status.data?.approvable_proposal_kinds ?? []}
            conversationId={conversationId}
            onCreated={(id) => {
              void queryClient.invalidateQueries({ queryKey: ['conversations'] })
              void navigate({ to: '/assistant/$conversationId', params: { conversationId: id }, replace: true })
            }}
            suggestions={SUGGESTIONS}
            greeting={
              <div className="b-ag-greeting">
                <p className="b-ag-greeting__title">想买点什么？</p>
                <p>告诉我预算和用途，我来比价、凑单、盯降价。加购、领券这类操作都会先请你确认。</p>
              </div>
            }
            onOpenProduct={(p) => void navigate({ to: '/p/$spuId', params: { spuId: p.id }, search: { source: 'assistant' } })}
            onOpenLink={(link) => router.history.push(link)}
            onProposalChange={() => void queryClient.invalidateQueries()}
            onRunFinished={() => {
              void detail.refetch()
              void queryClient.invalidateQueries({ queryKey: ['conversations'] })
            }}
            productAction={(p) => <CompareToggle product={p} label />}
          />
        )}
      </section>

      <aside className="b-assistant__work" aria-label="本次结果">
        <h2 className="b-assistant__work-title">本次找到的商品</h2>
        {products.length === 0 ? (
          <p className="b-muted b-small">助手推荐的商品会汇总在这里，可以加入对比。</p>
        ) : (
          <ul className="b-assistant__products">
            {products.map((p) => (
              <li key={p.id}>
                <Link to="/p/$spuId" params={{ spuId: p.id }} search={{ source: 'assistant' }} className="b-assistant__product">
                  <ProductImage image={p.image} alt={p.title} className="b-assistant__thumb" />
                  <span>
                    <strong>{p.title}</strong>
                    <Price cents={p.price_cents} from />
                  </span>
                </Link>
                <CompareToggle product={p} />
              </li>
            ))}
          </ul>
        )}
        <CompareShortcut />
        <h2 className="b-assistant__work-title">待我确认</h2>
        {proposals.length === 0 ? (
          <p className="b-muted b-small">助手提出可确认的提醒时，会显示在这里。</p>
        ) : (
          <div className="b-proposals">
            {proposals.map((p) => (
              <ProposalCard
                key={`${p.id}-${p.version}-${p.status}`}
                compact
                client={client}
                proposal={p}
                approveAvailable={status.data?.approvable_proposal_kinds?.includes(p.kind) ?? false}
                onChange={() => void queryClient.invalidateQueries()}
                onOpen={(link) => router.history.push(link)}
              />
            ))}
          </div>
        )}
      </aside>
    </div>
  )
}

function CompareShortcut() {
  const count = useUi((s) => s.compare.length)
  if (count < 2) return null
  return (
    <Link to="/compare" className="vc-btn vc-btn--secondary vc-btn--sm b-assistant__compare">
      对比已选的 {count} 件
    </Link>
  )
}
