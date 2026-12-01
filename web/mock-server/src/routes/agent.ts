import type { Context } from 'hono'
import { Hono } from 'hono'
import { streamSSE } from 'hono/streaming'
import type { AgentStatus, PageContext } from '@cartpilot/contracts'
import { requireAuth } from '../auth'
import { Fail, body, cursorPage } from '../http'
import { agentState, automations, conversation, conversations, createConversation, decideProposal, memories, proposals, runs, startRun } from '../store/agent'
import { product } from '../store/catalog'
import { cartInsight, orderInsight, productInsight } from '../store/insight'
import { order } from '../store/trade'

const subject = (c: Context) => c.get('subject' as never) as string

/**
 * 买家与商家共用的助手接口（B-AG-01..11、M-AG-01/02/05/06），挂载在各自网关的 /agent 下。
 * 运行事件流支持 Last-Event-ID 续传；运行结束后仍可从头回放。
 */
export function agentRoutes(side: 'buyer' | 'merchant') {
  const r = new Hono()
  r.use('*', requireAuth(side))

  r.get('/status', (c) => c.json({
    ...agentState,
    approvable_proposal_kinds: side === 'buyer' ? ['cart_changes', 'checkout', 'coupon_claims', 'aftersale', 'automation'] : ['price_changes', 'inventory_adjustments', 'product_patches'],
  } satisfies AgentStatus))

  /** 页面内提示（B-AG-12，仅买家）：平台规则直接计算，不启动运行；助手不可用时与对话一样返回 503。 */
  if (side === 'buyer')
    r.get('/insights', (c) => {
      if (!agentState.available) throw new Fail(503, 'DEGRADED', '助手暂时不可用，其他功能不受影响', { feature: 'agent' })
      const page = c.req.query('page')
      if (page === 'product') {
        const row = product(c.req.query('product_id') ?? '')
        if (!row || row.status !== 'on_sale') throw new Fail(404, 'NOT_FOUND', '商品不存在或已下架')
        return c.json({ insight: productInsight(row) })
      }
      if (page === 'cart') return c.json({ insight: cartInsight() })
      if (page === 'order') {
        const row = order(c.req.query('order_no') ?? '')
        if (row.buyer_id !== subject(c) || row.deleted) throw new Fail(404, 'NOT_FOUND', '订单不存在')
        return c.json({ insight: orderInsight(row) })
      }
      throw new Fail(400, 'INVALID_ARGUMENT', 'page 只能是 product、cart 或 order')
    })

  r.get('/conversations', (c) => {
    const mine = conversations.filter((v) => v.owner === subject(c)).map(({ id, title, updated_at, preview }) => ({ id, title, updated_at, preview }))
    return c.json(cursorPage(mine, c.req.query('cursor')))
  })

  r.post('/conversations', async (c) => {
    const input = await body<{ title?: string }>(c)
    const row = createConversation(subject(c), side, input.title)
    return c.json({ id: row.id, title: row.title, updated_at: row.updated_at, preview: row.preview }, 201)
  })

  r.get('/conversations/:id', (c) => {
    const row = conversation(c.req.param('id'), subject(c))
    const active = [...runs.values()].find((run) => run.conversation_id === row.id && run.status === 'running')
    const messages = row.messages.map((m) => ({ ...m, proposals: m.proposals?.map((p) => proposals.get(p.id) ?? p) }))
    return c.json({ id: row.id, title: row.title, updated_at: row.updated_at, preview: row.preview, messages, active_run_id: active?.id })
  })

  r.delete('/conversations/:id', (c) => {
    const row = conversation(c.req.param('id'), subject(c))
    conversations.splice(conversations.indexOf(row), 1)
    return c.body(null, 204)
  })

  r.post('/conversations/:id/runs', async (c) => {
    const row = conversation(c.req.param('id'), subject(c))
    const input = await body<{ text?: string; context?: PageContext }>(c)
    const text = input.text?.trim()
    if (!text) throw new Fail(422, 'INVALID_ARGUMENT', '请输入内容')
    if (text.length > 2000) throw new Fail(422, 'INVALID_ARGUMENT', '内容不能超过 2000 字')
    return c.json(startRun(subject(c), side, row, text, input.context), 202)
  })

  r.get('/runs/:id/events', (c) => {
    const run = runs.get(c.req.param('id'))
    if (!run) throw new Fail(404, 'NOT_FOUND', '运行不存在')
    conversation(run.conversation_id, subject(c))
    const after = Number(c.req.header('Last-Event-ID') ?? 0)
    return streamSSE(c, async (stream) => {
      let sent = after
      let wake: (() => void) | undefined
      const listener = () => wake?.()
      run.listeners.add(listener)
      stream.onAbort(() => {
        run.listeners.delete(listener)
      })
      for (;;) {
        while (sent < run.events.length) {
          const { id, event } = run.events[sent]
          await stream.writeSSE({ id, event: event.type, data: JSON.stringify(event) })
          sent++
        }
        if (run.status !== 'running' || stream.aborted) break
        await new Promise<void>((resolve) => (wake = resolve))
      }
      run.listeners.delete(listener)
    })
  })

  r.post('/runs/:id/cancel', (c) => {
    const run = runs.get(c.req.param('id'))
    if (!run) throw new Fail(404, 'NOT_FOUND', '运行不存在')
    conversation(run.conversation_id, subject(c))
    run.cancel = true
    return c.json({ run_id: run.id, status: 'cancelling' }, 202)
  })

  r.get('/proposals', (c) => {
    const status = c.req.query('status')
    const list = [...proposals.values()]
      .filter((p) => p.owner === subject(c) && (!status || p.status === status))
      .map(({ owner: _owner, payload: _payload, ...p }) => p)
      .reverse()
    return c.json({ items: list })
  })

  r.post('/proposals/:id/decision', async (c) => {
    const input = await body<{ decision?: 'approve' | 'reject'; proposal_version?: number }>(c)
    if (input.decision !== 'approve' && input.decision !== 'reject') throw new Fail(422, 'INVALID_ARGUMENT', 'decision 只能是 approve 或 reject')
    if (typeof input.proposal_version !== 'number') throw new Fail(422, 'INVALID_ARGUMENT', '缺少 proposal_version')
    const { owner: _owner, payload: _payload, ...row } = decideProposal(subject(c), c.req.param('id'), input.decision, input.proposal_version)
    return c.json(row)
  })

  r.get('/automations', (c) => c.json({ items: automations.filter((a) => a.owner === subject(c)).map(({ owner: _owner, ...a }) => a) }))

  const automation = (c: Context) => {
    const row = automations.find((a) => a.id === c.req.param('id') && a.owner === subject(c))
    if (!row) throw new Fail(404, 'NOT_FOUND', '提醒不存在')
    return row
  }

  r.patch('/automations/:id', async (c) => {
    const row = automation(c)
    const input = await body<{ status?: 'active' | 'paused' }>(c)
    if (input.status !== 'active' && input.status !== 'paused') throw new Fail(422, 'INVALID_ARGUMENT', 'status 只能是 active 或 paused')
    if (row.status === 'completed') throw new Fail(409, 'CONFLICT', '任务已完成，不能再修改')
    row.status = input.status
    const { owner: _owner, ...rest } = row
    return c.json(rest)
  })

  r.delete('/automations/:id', (c) => {
    automations.splice(automations.indexOf(automation(c)), 1)
    return c.body(null, 204)
  })

  r.get('/memories', (c) => c.json({ items: side === 'buyer' && subject(c) === 'u-1001' ? memories : [] }))

  r.delete('/memories/:id', (c) => {
    const index = memories.findIndex((m) => m.id === c.req.param('id'))
    if (index === -1 || subject(c) !== 'u-1001') throw new Fail(404, 'NOT_FOUND', '记忆不存在')
    memories.splice(index, 1)
    return c.body(null, 204)
  })

  r.post('/feedback', async (c) => {
    const input = await body<{ message_id?: string; rating?: 'up' | 'down'; reason?: string }>(c)
    if (!input.message_id || (input.rating !== 'up' && input.rating !== 'down')) throw new Fail(422, 'INVALID_ARGUMENT', '缺少 message_id 或 rating')
    return c.json({ accepted: true })
  })

  return r
}
