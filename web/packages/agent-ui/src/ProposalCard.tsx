import { ApiError, newIdempotencyKey, type Client } from '@cartpilot/api-client'
import type { Proposal, ProposalStatus } from '@cartpilot/contracts'
import { Button, Price, ProductImage, useCountdown } from '@cartpilot/ui'
import { clsx } from 'clsx'
import { ArrowUpRight, Check, CircleSlash, Clock, LoaderCircle, Sparkles, TriangleAlert, X } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'

const STATUS: Record<ProposalStatus, { label: string; tone: 'neutral' | 'success' | 'warning' | 'danger' }> = {
  pending: { label: '待你确认', tone: 'neutral' },
  executing: { label: '正在执行', tone: 'neutral' },
  executed: { label: '已完成', tone: 'success' },
  rejected: { label: '已拒绝', tone: 'neutral' },
  expired: { label: '已过期', tone: 'warning' },
  stale: { label: '情况有变化', tone: 'warning' },
  failed: { label: '执行失败', tone: 'danger' },
}

const ICON: Record<ProposalStatus, typeof Check> = {
  pending: Sparkles,
  executing: LoaderCircle,
  executed: Check,
  rejected: CircleSlash,
  expired: Clock,
  stale: TriangleAlert,
  failed: TriangleAlert,
}

function Expiry({ at }: { at: string }) {
  const left = useCountdown(at)
  return <span className="vc-num">{left.total > 0 ? `${left.text} 后失效` : '已到期'}</span>
}

/**
 * 改动预览卡：内容全部来自服务端预览对象，模型文字只出现在“依据”行。
 * 确认与拒绝走平台接口；网络中断时保留同一个请求号，用户再次点击即核对同一笔，不会重复执行。
 */
export function ProposalCard({ client, proposal, onChange, onOpen, compact, approveAvailable = true }: { client: Client; proposal: Proposal; onChange: (next: Proposal) => void; onOpen?: (link: string) => void; compact?: boolean; approveAvailable?: boolean }) {
  const [pending, setPending] = useState<'approve' | 'reject'>()
  const [error, setError] = useState<unknown>()
  const [unknown, setUnknown] = useState(false)
  const attempt = useRef<{ decision: 'approve' | 'reject'; key: string } | undefined>(undefined)
  const status = STATUS[proposal.status]
  const Icon = ICON[proposal.status]

  useEffect(() => {
    if (proposal.status !== 'executing') return
    const controller = new AbortController()
    let timer: ReturnType<typeof setTimeout> | undefined
    async function poll() {
      try {
        const next = await client.request<Proposal>(`/agent/proposals/${proposal.id}`, { signal: controller.signal })
        if (controller.signal.aborted) return
        setError(undefined)
        if (next.status !== 'executing' && next.status !== 'pending') {
          setUnknown(false)
          onChange(next)
          return
        }
      } catch (caught) {
        if (controller.signal.aborted) return
        setError(caught)
        if (caught instanceof ApiError && [401, 403, 404].includes(caught.status)) return
      }
      timer = setTimeout(poll, 2000)
    }
    void poll()
    return () => {
      controller.abort()
      clearTimeout(timer)
    }
  }, [client, proposal.id, proposal.status, onChange])

  async function decide(decision: 'approve' | 'reject') {
    if (attempt.current?.decision !== decision) attempt.current = { decision, key: newIdempotencyKey() }
    setPending(decision)
    setError(undefined)
    try {
      const next = await client.request<Proposal>(`/agent/proposals/${proposal.id}/decision`, {
        method: 'POST',
        body: { decision, proposal_version: proposal.version },
        idempotencyKey: attempt.current.key,
      })
      attempt.current = undefined
      setUnknown(false)
      onChange(next)
    } catch (caught) {
      const lost = !(caught instanceof ApiError) || caught.outcomeUnknown || caught.code === 'IDEMPOTENCY_IN_PROGRESS' || caught.status >= 500
      setUnknown(lost)
      if (!lost) attempt.current = undefined
      setError(caught)
    } finally {
      setPending(undefined)
    }
  }

  return (
    <article className={clsx('vc-ag-proposal', `is-${proposal.status}`, compact && 'is-compact')} aria-label={`待确认操作：${proposal.title}`}>
      <header className="vc-ag-proposal__head">
        <span className={clsx('vc-ag-proposal__badge', `tone-${status.tone}`)}>
          <Icon aria-hidden className={proposal.status === 'executing' ? 'vc-ag-spin' : undefined} />
          {status.label}
        </span>
        <h4>{proposal.title}</h4>
      </header>
      <ul className="vc-ag-proposal__lines">
        {proposal.lines.map((line, index) => (
          <li key={index}>
            {line.image && <ProductImage image={line.image} alt="" className="vc-ag-proposal__thumb" />}
            <div className="vc-ag-proposal__line-body">
              <span className="vc-ag-proposal__label">{line.label}</span>
              {line.detail && <span className="vc-ag-proposal__detail">{line.detail}</span>}
              {(line.before || line.after) && (
                <span className="vc-ag-proposal__change">
                  {line.before && <s>{line.before}</s>}
                  {line.before && line.after && ' → '}
                  {line.after}
                </span>
              )}
            </div>
            {line.amount_cents !== undefined && <Price cents={line.amount_cents} className="vc-ag-proposal__amount" />}
          </li>
        ))}
      </ul>
      <p className="vc-ag-proposal__effect">{proposal.effect}</p>
      <p className="vc-ag-proposal__rationale">
        <span>助手说明</span>
        {proposal.rationale}
      </p>
      {proposal.diff && proposal.diff.length > 0 && (
        <ul className="vc-ag-proposal__diff" role="alert">
          {proposal.diff.map((item) => (
            <li key={item}>{item}</li>
          ))}
        </ul>
      )}
      {proposal.result && (
        <p className="vc-ag-proposal__result">
          {proposal.result.message}
          {proposal.result.link && onOpen && (
            <button type="button" className="vc-link" onClick={() => onOpen(proposal.result!.link!)}>
              查看 <ArrowUpRight aria-hidden />
            </button>
          )}
        </p>
      )}
      {proposal.status === 'executing' && <p className="vc-ag-proposal__expiry" role="status">正在核对本次操作结果，完成后会自动更新。</p>}
      {unknown && <p className="vc-ag-proposal__error" role="status">没收到明确结果。再点一次会用同一个请求号核对，不会重复执行。</p>}
      {Boolean(error) && !unknown && (
        <p className="vc-ag-proposal__error" role="alert">
          {(error as Error).message}
          {error instanceof ApiError && <span className="vc-num"> · 请求号 {error.body.request_id}</span>}
        </p>
      )}
      {proposal.status === 'pending' && (
        <footer className="vc-ag-proposal__foot">
          <span className="vc-ag-proposal__expiry">
            <Expiry at={proposal.expires_at} />{approveAvailable ? ' · 确认时会重新核对当前状态' : ' · 暂不支持在助手中确认'}
          </span>
          <div className="vc-ag-proposal__actions">
            <Button variant="secondary" size="sm" loading={pending === 'reject'} disabled={Boolean(pending) || (unknown && attempt.current?.decision === 'approve')} onClick={() => decide('reject')}>
              <X aria-hidden /> {unknown && attempt.current?.decision === 'reject' ? '核对结果' : '不用了'}
            </Button>
            {approveAvailable && (
              <Button size="sm" loading={pending === 'approve'} disabled={Boolean(pending) || (unknown && attempt.current?.decision === 'reject')} onClick={() => decide('approve')}>
                {unknown && attempt.current?.decision === 'approve' ? '核对结果' : '确认'}
              </Button>
            )}
          </div>
        </footer>
      )}
    </article>
  )
}
