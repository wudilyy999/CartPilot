import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { ApiError } from '@cartpilot/api-client'
import { App } from 'antd'
import { describe, expect, it, vi } from 'vitest'
import { ActionModal } from './ActionModal'

function renderModal(submit: (values: { reason: string }, key: string) => Promise<unknown>, onClose = () => {}, autoRetry?: boolean) {
  const client = new QueryClient()
  const view = (send: typeof submit, open: boolean) => (
    <QueryClientProvider client={client}>
      <App>
        <ActionModal<{ reason: string }, unknown> open={open} onClose={onClose} title="丢弃死信" danger consequence="丢弃后下游不会收到这条事件" reason={{ label: '丢弃原因', required: true }} okText="确认丢弃" submit={send} autoRetry={autoRetry} />
      </App>
    </QueryClientProvider>
  )
  const { rerender } = render(view(submit, true))
  return (send: typeof submit, open: boolean) => rerender(view(send, open))
}

const confirm = () => fireEvent.click(screen.getByRole('button', { name: '确认丢弃' }))
const typeReason = (text: string) => fireEvent.change(screen.getByRole('textbox'), { target: { value: text } })

describe('危险操作确认框', () => {
  it('写明后果', () => {
    renderModal(vi.fn())
    expect(screen.getByText('丢弃后下游不会收到这条事件')).toBeTruthy()
  })

  it('必填原因为空时不提交', async () => {
    const submit = vi.fn()
    renderModal(submit)
    confirm()
    expect(await screen.findByText('请填写丢弃原因')).toBeTruthy()
    expect(submit).not.toHaveBeenCalled()
  })

  it('只填空白也不提交', async () => {
    const submit = vi.fn()
    renderModal(submit)
    typeReason('   ')
    confirm()
    expect(await screen.findByText('请填写丢弃原因')).toBeTruthy()
    expect(submit).not.toHaveBeenCalled()
  })

  it('填写原因后提交，并带上幂等键', async () => {
    const submit = vi.fn().mockResolvedValue({})
    const onClose = vi.fn()
    renderModal(submit, onClose)
    typeReason('交易已关闭')
    confirm()
    await waitFor(() => expect(onClose).toHaveBeenCalled())
    expect(submit).toHaveBeenCalledWith({ reason: '交易已关闭' }, expect.any(String))
  })

  it('结果未知时自动重试并复用同一个幂等键', async () => {
    const unknown = new ApiError(504, { code: 'OUTCOME_UNKNOWN', message: '投递结果确认超时', request_id: 'req_1', retryable: true })
    const submit = vi.fn().mockRejectedValueOnce(unknown).mockResolvedValueOnce({})
    const onClose = vi.fn()
    renderModal(submit, onClose)
    typeReason('账户已解冻')
    confirm()
    await waitFor(() => expect(onClose).toHaveBeenCalled(), { timeout: 4000 })
    expect(submit).toHaveBeenCalledTimes(2)
    expect(submit.mock.calls[1][1]).toBe(submit.mock.calls[0][1])
  })

  it('业务错误显示原因与请求号，不自动重试', async () => {
    const conflict = new ApiError(409, { code: 'CONFLICT', message: '死信已处理', request_id: 'req_conflict', retryable: false })
    const submit = vi.fn().mockRejectedValue(conflict)
    renderModal(submit)
    typeReason('重复处理')
    confirm()
    expect(await screen.findByText('死信已处理')).toBeTruthy()
    expect(screen.getByText('请求号 req_conflict')).toBeTruthy()
    expect(submit).toHaveBeenCalledTimes(1)
  })

  it('网络断开后锁定原表单，核对沿用原目标、内容和幂等键', async () => {
    const pending = new ApiError(409, { code: 'IDEMPOTENCY_IN_PROGRESS', message: '仍在处理', request_id: 'req_original', retryable: true })
    const denied = new ApiError(403, { code: 'PERMISSION_DENIED', message: '无权限', request_id: 'req_denied', retryable: false })
    const submit = vi.fn().mockRejectedValueOnce(new TypeError('网络已断开')).mockRejectedValueOnce(pending).mockRejectedValueOnce(denied)
    const rerender = renderModal(submit, undefined, false)
    typeReason('原审核内容')
    confirm()
    expect(await screen.findByText('尚未收到原审计请求号。')).toBeTruthy()
    const input = screen.getByRole('textbox', { hidden: true }) as HTMLTextAreaElement
    expect(input.disabled).toBe(true)
    expect(input.value).toBe('原审核内容')
    const otherTarget = vi.fn()
    rerender(otherTarget, false)
    rerender(otherTarget, true)
    const retry = () => fireEvent.click(screen.getByRole('button', { name: '按原提交核对' }))
    retry()
    expect(await screen.findByText('原审计请求号 req_original')).toBeTruthy()
    retry()
    await waitFor(() => expect(submit).toHaveBeenCalledTimes(3))
    expect(await screen.findByText('原审计请求号 req_original')).toBeTruthy()
    expect(screen.queryByText(/req_denied/)).toBeNull()
    expect(submit.mock.calls).toEqual(Array.from({ length: 3 }, () => [{ reason: '原审核内容' }, submit.mock.calls[0][1]]))
    expect(otherTarget).not.toHaveBeenCalled()
  })
})
