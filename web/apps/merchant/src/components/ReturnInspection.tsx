import { formatCents } from '@cartpilot/api-client'
import { Modal, Radio } from 'antd'
import { useState } from 'react'
import type { WriteStatus } from '../lib/write'
import { WriteNotice } from './state'

export function ReturnInspection({ amount, state, onConfirm, onCancel, retry }: {
  amount: number
  state: WriteStatus
  onConfirm: (restock: boolean) => void
  onCancel: () => void
  retry: () => void
}) {
  const [restock, setRestock] = useState<boolean>()
  const locked = state.status === 'pending' || state.status === 'unknown'
  return (
    <Modal open title="确认收到退货" okText={`确认收货并退款 ${formatCents(amount)}`}
      okButtonProps={{ disabled: locked || restock === undefined }} confirmLoading={state.status === 'pending'}
      onCancel={onCancel} onOk={() => { if (!locked && restock !== undefined) onConfirm(restock) }}>
      <p>请按验货结果选择退回商品的库存处理方式。</p>
      <Radio.Group disabled={locked} value={restock} onChange={(e) => setRestock(e.target.value)}>
        <Radio value={true}>商品可再次销售，回补可售库存</Radio>
        <Radio value={false}>破损或不可再次销售，仅退款</Radio>
      </Radio.Group>
      <WriteNotice state={state} onRetry={retry} />
    </Modal>
  )
}
