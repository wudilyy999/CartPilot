import { ApiError, newIdempotencyKey, type Client } from '@cartpilot/api-client'
import type { AgentEvent, AgentMessage, Conversation, PageContext, Proposal, RunStatus } from '@cartpilot/contracts'
import { useCallback, useEffect, useRef, useState } from 'react'

interface ConversationDetail extends Conversation {
  messages: AgentMessage[]
  active_run_id?: string
}

export type StreamState = 'idle' | 'streaming' | 'reconnecting' | 'lost'

const RECONNECT_DELAYS = [600, 1500, 3000]

function apply(messages: AgentMessage[], event: AgentEvent): AgentMessage[] {
  if (event.type === 'run.started') return messages
  return messages.map((m) => {
    if (m.id !== event.message_id) return m
    switch (event.type) {
      case 'message.delta':
        return { ...m, content: m.content + event.delta }
      case 'tool.started':
        return { ...m, tools: [...(m.tools ?? []), event.tool] }
      case 'tool.finished':
        return { ...m, tools: (m.tools ?? []).map((t) => (t.id === event.tool.id ? event.tool : t)) }
      case 'products.presented':
        return { ...m, products: event.products }
      case 'card.presented':
        return { ...m, cards: [...(m.cards ?? []), event.card] }
      case 'proposal.created':
        return { ...m, proposals: [...(m.proposals ?? []), event.proposal] }
      case 'run.finished':
        return { ...m, run_status: event.status }
    }
  })
}

/**
 * 一个会话的完整状态：历史消息、发送、事件流（断线按 Last-Event-ID 续传）、停止、
 * 刷新后接回仍在进行的运行。conversationId 为空时，首次发送会先创建会话。
 */
export function useConversation(client: Client, conversationId: string | undefined, onCreated?: (id: string) => void, onRunFinished?: () => void) {
  const [messages, setMessages] = useState<AgentMessage[]>([])
  const [title, setTitle] = useState('')
  const [loading, setLoading] = useState(Boolean(conversationId))
  const [loadError, setLoadError] = useState<unknown>()
  const [sendError, setSendError] = useState<unknown>()
  const [streamState, setStreamState] = useState<StreamState>('idle')
  const [runId, setRunId] = useState<string>()
  const lastEventId = useRef('')
  const abort = useRef<AbortController | undefined>(undefined)
  const created = useRef<string | undefined>(undefined)
  const runConversation = useRef<string | undefined>(undefined)

  const follow = useCallback(
    async (id: string, conversation: string) => {
      abort.current?.abort()
      runConversation.current = conversation
      setRunId(id)
      setSendError(undefined)
      setStreamState('streaming')
      const controller = new AbortController()
      const { signal } = controller
      abort.current = controller
      let finished = false
      for (let attempt = 0; ; attempt++) {
        let failure: unknown = new Error('回复尚未完成，事件流已断开')
        try {
          await client.stream(
            `/agent/runs/${id}/events`,
            (event, eventId) => {
              lastEventId.current = eventId
              if (event.type === 'run.finished') finished = true
              setMessages((list) => apply(list, event))
            },
            { lastEventId: lastEventId.current || undefined, signal },
          )
        } catch (error) {
          failure = error
        }
        if (signal.aborted) return
        if (finished) break
        if (failure instanceof ApiError && failure.status === 410) {
          try {
            const detail = await client.request<ConversationDetail>(`/agent/conversations/${conversation}`, { signal })
            if (signal.aborted) return
            setTitle(detail.title)
            setMessages(detail.messages)
            if (detail.active_run_id !== id) break
          } catch (error) {
            if (signal.aborted) return
            failure = error
          }
        }
        if ((failure instanceof ApiError && failure.status < 500) || attempt >= RECONNECT_DELAYS.length) {
          setStreamState('lost')
          setSendError(failure)
          return
        }
        setStreamState('reconnecting')
        await new Promise((resolve) => setTimeout(resolve, RECONNECT_DELAYS[attempt]))
        if (signal.aborted) return
        setStreamState('streaming')
      }
      setStreamState('idle')
      setRunId(undefined)
      onRunFinished?.()
    },
    [client, onRunFinished],
  )

  const load = useCallback(async () => {
    if (!conversationId) return
    if (created.current === conversationId) return
    setLoading(true)
    setLoadError(undefined)
    abort.current?.abort()
    try {
      const detail = await client.request<ConversationDetail>(`/agent/conversations/${conversationId}`)
      setTitle(detail.title)
      lastEventId.current = ''
      if (detail.active_run_id) {
        setMessages(detail.messages.map((m) => (m.run_status === 'running' ? { ...m, content: '', tools: [], products: [], cards: [], proposals: [] } : m)))
        void follow(detail.active_run_id, conversationId)
      } else {
        setMessages(detail.messages)
      }
    } catch (error) {
      setLoadError(error)
    } finally {
      setLoading(false)
    }
  }, [client, conversationId, follow])

  useEffect(() => {
    if (!conversationId) {
      setMessages([])
      setTitle('')
      setLoading(false)
      return
    }
    void load()
  }, [conversationId, load])

  useEffect(() => () => abort.current?.abort(), [])

  const sendKey = useRef<{ text: string; key: string } | undefined>(undefined)

  const send = useCallback(
    async (text: string, context?: PageContext) => {
      setSendError(undefined)
      try {
      let id = conversationId ?? created.current
      if (!id) {
        const conversation = await client.request<Conversation>('/agent/conversations', { method: 'POST', body: { title: text.slice(0, 18) } })
        id = conversation.id
        created.current = id
        setTitle(conversation.title)
        onCreated?.(id)
      }
      if (sendKey.current?.text !== text) sendKey.current = { text, key: newIdempotencyKey() }
      const started = await client.request<{ run_id: string; message_id: string; user_message_id: string }>(`/agent/conversations/${id}/runs`, {
        method: 'POST',
        body: { text, context },
        idempotencyKey: sendKey.current.key,
      })
      sendKey.current = undefined
      const now = new Date().toISOString()
      setMessages((list) =>
        list.some((m) => m.id === started.message_id)
          ? list
          : [
              ...list,
              { id: started.user_message_id, role: 'user', content: text, created_at: now },
              { id: started.message_id, role: 'assistant', content: '', created_at: now, tools: [], products: [], cards: [], proposals: [], run_status: 'running' },
            ],
      )
      lastEventId.current = ''
      void follow(started.run_id, id)
      return true
      } catch (error) {
        setSendError(error)
        return false
      }
    },
    [client, conversationId, follow, onCreated],
  )

  const cancel = useCallback(async () => {
    if (!runId) return
    await client.request(`/agent/runs/${runId}/cancel`, { method: 'POST' })
  }, [client, runId])

  const resume = useCallback(() => {
    if (runId && runConversation.current) void follow(runId, runConversation.current)
  }, [follow, runId])

  const replaceProposal = useCallback((proposal: Proposal) => {
    setMessages((list) => list.map((m) => (m.proposals?.some((p) => p.id === proposal.id) ? { ...m, proposals: m.proposals.map((p) => (p.id === proposal.id ? proposal : p)) } : m)))
  }, [])

  const running = streamState !== 'idle'
  return { messages, title, loading, loadError, reload: load, send, sendError, clearSendError: () => setSendError(undefined), cancel, resume, streamState, running, replaceProposal }
}

export const RUN_STATUS_LABEL: Record<RunStatus, string> = {
  queued: '排队中',
  running: '正在回复',
  succeeded: '已完成',
  failed: '这次没能完成',
  cancelled: '已停止',
  budget_exhausted: '已达本轮上限，以下是已完成的部分',
  interrupted: '运行意外中断，可以重新发送',
}
