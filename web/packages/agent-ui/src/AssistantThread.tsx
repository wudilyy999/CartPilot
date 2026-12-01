import { ApiError, type Client } from '@cartpilot/api-client'
import type { AgentMessage, PageContext, ProductCard, Proposal, ProposalKind } from '@cartpilot/contracts'
import { Button, ErrorState, Price, ProductImage, Skeleton, Stars } from '@cartpilot/ui'
import { clsx } from 'clsx'
import { ArrowUp, Square, ThumbsDown, ThumbsUp, WifiOff } from 'lucide-react'
import { useEffect, useRef, useState, type ReactNode } from 'react'
import { AgentCard } from './AgentCards'
import { Markdown } from './Markdown'
import { ProposalCard } from './ProposalCard'
import { ToolActivityList } from './ToolActivityList'
import { RUN_STATUS_LABEL, useConversation } from './useConversation'

export interface ThreadProps {
  client: Client
  conversationId?: string
  onCreated?: (id: string) => void
  /** 一次回复结束（成功、停止或失败）后调用，便于页面刷新相关数据。 */
  onRunFinished?: () => void
  context?: PageContext
  /** 预填问题：面板从页面入口打开时传入，组件挂载后自动发送一次。 */
  initialPrompt?: string
  suggestions?: string[]
  greeting?: ReactNode
  onOpenProduct?: (product: ProductCard) => void
  onOpenLink?: (link: string) => void
  onProposalChange?: (proposal: Proposal) => void
  approvableProposalKinds?: readonly ProposalKind[]
  productAction?: (product: ProductCard) => ReactNode
  variant?: 'panel' | 'page'
}

function Feedback({ client, messageId }: { client: Client; messageId: string }) {
  const [rating, setRating] = useState<'up' | 'down'>()
  async function rate(next: 'up' | 'down') {
    await client.request('/agent/feedback', { method: 'POST', body: { message_id: messageId, rating: next } })
    setRating(next)
  }
  return (
    <div className="vc-ag-feedback">
      <button type="button" aria-label="有帮助" aria-pressed={rating === 'up'} onClick={() => rate('up')}>
        <ThumbsUp aria-hidden />
      </button>
      <button type="button" aria-label="没帮助" aria-pressed={rating === 'down'} onClick={() => rate('down')}>
        <ThumbsDown aria-hidden />
      </button>
    </div>
  )
}

function Products({ products, onOpen, action }: { products: ProductCard[]; onOpen?: (p: ProductCard) => void; action?: (p: ProductCard) => ReactNode }) {
  return (
    <div className="vc-ag-products">
      {products.map((product) => (
        <div key={product.id} className="vc-ag-product">
          <button type="button" className="vc-ag-product__main" onClick={() => onOpen?.(product)}>
            <ProductImage image={product.image} alt="" />
            <span className="vc-ag-product__title">{product.title}</span>
            <span className="vc-ag-product__meta">
              <Price cents={product.price_cents} from />
              <Stars rating={product.rating} />
            </span>
          </button>
          {action?.(product)}
        </div>
      ))}
    </div>
  )
}

function Message({ message, props, replace }: { message: AgentMessage; props: ThreadProps; replace: (p: Proposal) => void }) {
  if (message.role === 'user') return <div className="vc-ag-msg is-user"><p>{message.content}</p></div>
  const running = message.run_status === 'running'
  const ended = message.run_status && message.run_status !== 'running' && message.run_status !== 'succeeded'
  return (
    <div className="vc-ag-msg is-assistant" aria-busy={running}>
      {message.tools && <ToolActivityList tools={message.tools} />}
      {message.products && message.products.length > 0 && <Products products={message.products} onOpen={props.onOpenProduct} action={props.productAction} />}
      {message.cards?.map((card, index) => <AgentCard key={index} card={card} onOpenProduct={props.onOpenProduct} onOpenLink={props.onOpenLink} />)}
      {message.content ? <Markdown text={message.content} /> : running && <span className="vc-ag-typing" aria-label="正在回复"><i /><i /><i /></span>}
      {message.proposals?.map((proposal) => (
        <ProposalCard
          key={proposal.id}
          client={props.client}
          proposal={proposal}
          approveAvailable={props.approvableProposalKinds?.includes(proposal.kind)}
          onOpen={props.onOpenLink}
          onChange={(next) => {
            replace(next)
            props.onProposalChange?.(next)
          }}
        />
      ))}
      {ended && <p className={clsx('vc-ag-run-note', message.run_status === 'cancelled' || 'is-warn')}>{RUN_STATUS_LABEL[message.run_status!]}</p>}
      {message.run_status === 'succeeded' && <Feedback client={props.client} messageId={message.id} />}
    </div>
  )
}

/** 对话线程：消息流 + 输入框。面板与全页共用。 */
export function AssistantThread(props: ThreadProps) {
  const conv = useConversation(props.client, props.conversationId, props.onCreated, props.onRunFinished)
  const [draft, setDraft] = useState('')
  const [sending, setSending] = useState(false)
  const scroller = useRef<HTMLDivElement>(null)
  const prompted = useRef(false)
  const stick = useRef(true)

  async function submit(text: string) {
    const value = text.trim()
    if (!value || sending || conv.running) return
    setSending(true)
    const sent = await conv.send(value, props.context)
    setSending(false)
    if (sent) setDraft('')
  }

  useEffect(() => {
    if (!props.initialPrompt || prompted.current || conv.loading) return
    prompted.current = true
    void submit(props.initialPrompt)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [props.initialPrompt, conv.loading])

  useEffect(() => {
    const el = scroller.current
    if (el && stick.current) el.scrollTop = el.scrollHeight
  }, [conv.messages])

  const sendError = conv.sendError
  return (
    <div className={clsx('vc-ag-thread', `is-${props.variant ?? 'panel'}`)}>
      <div
        className="vc-ag-thread__scroll"
        ref={scroller}
        onScroll={(event) => {
          const el = event.currentTarget
          stick.current = el.scrollHeight - el.scrollTop - el.clientHeight < 80
        }}
      >
        <div className="vc-ag-thread__inner">
          {conv.loading && (
            <div className="vc-ag-loading">
              <Skeleton style={{ height: 40, width: '60%', marginLeft: 'auto', borderRadius: 18 }} />
              <Skeleton style={{ height: 96 }} />
            </div>
          )}
          {Boolean(conv.loadError) && <ErrorState error={conv.loadError} onRetry={conv.reload} title="没能打开这段对话" />}
          {!conv.loading && !conv.loadError && conv.messages.length === 0 && (
            <div className="vc-ag-empty">
              {props.greeting}
              {props.suggestions && (
                <div className="vc-ag-suggestions">
                  {props.suggestions.map((s) => (
                    <button key={s} type="button" onClick={() => void submit(s)}>
                      {s}
                    </button>
                  ))}
                </div>
              )}
            </div>
          )}
          {conv.messages.map((message) => (
            <Message key={message.id} message={message} props={props} replace={conv.replaceProposal} />
          ))}
        </div>
      </div>
      <div className="vc-ag-composer-wrap">
        {conv.streamState === 'reconnecting' && (
          <p className="vc-ag-banner" role="status">
            <WifiOff aria-hidden /> 连接中断，正在从断点继续…
          </p>
        )}
        {conv.streamState === 'lost' && (
          <p className="vc-ag-banner is-error" role="alert">
            <WifiOff aria-hidden /> {sendError instanceof ApiError && sendError.status < 500 ? sendError.message : '暂时连不上，可以重新连接查看回复。'}
            <button type="button" className="vc-link" onClick={conv.resume}>重新连接</button>
          </p>
        )}
        {Boolean(sendError) && conv.streamState !== 'lost' && (
          <p className="vc-ag-banner is-error" role="alert">
            {(sendError as Error).message}
            {sendError instanceof ApiError && <span className="vc-num"> · 请求号 {sendError.body.request_id}</span>}
            <button type="button" className="vc-link" onClick={conv.clearSendError}>知道了</button>
          </p>
        )}
        <form
          className="vc-ag-composer"
          onSubmit={(event) => {
            event.preventDefault()
            void submit(draft)
          }}
        >
          <textarea
            value={draft}
            rows={1}
            maxLength={2000}
            placeholder={conv.running ? '正在回复…' : '说说你的需求'}
            aria-label="给助手发消息"
            onChange={(event) => setDraft(event.target.value)}
            onKeyDown={(event) => {
              if (event.key === 'Enter' && !event.shiftKey && !event.nativeEvent.isComposing) {
                event.preventDefault()
                void submit(draft)
              }
            }}
          />
          {conv.running ? (
            <Button variant="dark" className="vc-ag-composer__send" aria-label="停止生成" onClick={() => conv.cancel()}>
              <Square aria-hidden />
            </Button>
          ) : (
            <Button type="submit" className="vc-ag-composer__send" aria-label="发送" loading={sending} disabled={!draft.trim()}>
              {!sending && <ArrowUp aria-hidden />}
            </Button>
          )}
        </form>
        <p className="vc-ag-disclaimer">助手的操作都需要你确认；价格与库存以平台核对结果为准。</p>
      </div>
    </div>
  )
}
