import { useMutation } from '@tanstack/react-query'
import { ApiError } from '@cartpilot/api-client'
import type { PaymentResult } from '@cartpilot/contracts'
import { Button } from '@cartpilot/ui'
import { client, queryClient } from '../lib/api'
import { ActionError } from './Page'

export function mockPaymentPath(result: PaymentResult, tradeNo: string, expectedPayment?: string) {
  const { payment_no: number, redirect_url: redirect } = result
  if (result.trade_no !== tradeNo || result.status !== 'paying' || !number || !redirect || (expectedPayment && expectedPayment !== number)) {
    throw new Error('未取得这笔模拟付款的有效凭证')
  }
  const url = new URL(redirect, window.location.origin)
  if (!redirect.startsWith('/') || url.origin !== window.location.origin) {
    throw new Error('模拟付款地址不在本站')
  }
  const id = encodeURIComponent(number)
  const signed = url.pathname === `/paymock/pay/${id}` && Boolean(url.searchParams.get('confirm'))
  const localDemo = !expectedPayment && url.pathname === `/api/buyer/v1/_mock/paychannel/${id}`
  if (!signed && !localDemo) throw new Error('模拟付款地址与支付单不匹配')
  return url.href
}

export function ResumePayment({ tradeNo, paymentNo }: { tradeNo: string; paymentNo: string }) {
  const resume = useMutation({
    mutationFn: async () => {
      // 每次点击领取当下可用的短效凭证。恢复操作只核对原支付单。
      const result = await client.request<PaymentResult>(`/trades/${tradeNo}/payments`, {
        method: 'POST',
        body: { resume_payment_no: paymentNo },
      })
      return mockPaymentPath(result, tradeNo, paymentNo)
    },
    onSuccess: (path) => window.location.assign(path),
    onError: (error) => {
      if (error instanceof ApiError && (error.code === 'PAYMENT_NOT_RESUMABLE' || error.code === 'TRADE_ALREADY_PAID' || error.code === 'TRADE_CLOSED')) {
        void queryClient.invalidateQueries({ queryKey: ['payment-status', tradeNo], exact: true })
      }
    },
  })
  return (
    <>
      <Button loading={resume.isPending} onClick={() => resume.mutate()}>继续模拟付款</Button>
      <ActionError error={resume.error} />
    </>
  )
}
