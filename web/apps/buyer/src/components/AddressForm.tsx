import type { Address } from '@cartpilot/contracts'
import { Button } from '@cartpilot/ui'
import { useState } from 'react'
import { useAction } from '../lib/action'
import { client, queryClient } from '../lib/api'
import type { AddressList } from '../lib/types'
import { Modal } from './Modal'
import { ActionError, fieldError } from './Page'

interface Draft {
  receiver: string
  phone: string
  region: string
  detail: string
  is_default: boolean
}

/** 新增 / 编辑地址（B-ADDR-02..03）。编辑时手机号留空表示不修改（接口只返回脱敏号码）。 */
export function AddressDialog({ open, onOpenChange, address, onSaved }: { open: boolean; onOpenChange: (open: boolean) => void; address?: Address; onSaved?: (address: Address) => void }) {
  const [draft, setDraft] = useState<Draft>({ receiver: address?.receiver ?? '', phone: '', region: address?.region ?? '', detail: address?.detail ?? '', is_default: address?.is_default ?? false })
  const [local, setLocal] = useState<Record<string, string>>({})
  const save = useAction(
    (body: Draft, key) =>
      address
        ? client.request<Address>(`/me/addresses/${address.id}`, { method: 'PUT', body: { ...body, phone: body.phone || undefined }, idempotencyKey: key })
        : client.request<Address>('/me/addresses', { method: 'POST', body, idempotencyKey: key }),
    {
      onSuccess: (saved) => {
        void queryClient.invalidateQueries({ queryKey: ['addresses'] })
        queryClient.setQueryData<AddressList>(['addresses'], (prev) => prev && { ...prev, items: address ? prev.items.map((a) => (a.id === saved.id ? saved : a)) : [...prev.items, saved] })
        onSaved?.(saved)
        onOpenChange(false)
      },
    },
  )
  const set = (patch: Partial<Draft>) => setDraft((d) => ({ ...d, ...patch }))
  function submit() {
    const errors: Record<string, string> = {}
    if (!draft.receiver.trim()) errors.receiver = '请填写收货人'
    if ((!address || draft.phone) && !/^1\d{10}$/.test(draft.phone)) errors.phone = '请填写 11 位手机号'
    if (!draft.region.trim()) errors.region = '请填写所在地区'
    if (draft.detail.trim().length < 4) errors.detail = '详细地址至少 4 个字'
    setLocal(errors)
    if (Object.keys(errors).length === 0) save.mutate(draft)
  }
  const error = (field: string) => local[field] ?? fieldError(save.error, field)
  const field = (name: keyof Omit<Draft, 'is_default'>, label: string, props: React.InputHTMLAttributes<HTMLInputElement> = {}) => (
    <label className="b-field">
      <span>{label}</span>
      <input className="b-input" value={draft[name]} aria-invalid={Boolean(error(name))} aria-describedby={error(name) ? `addr-${name}-err` : undefined} onChange={(e) => set({ [name]: e.target.value })} {...props} />
      {error(name) && (
        <span id={`addr-${name}-err`} className="b-field__error">
          {error(name)}
        </span>
      )}
    </label>
  )
  return (
    <Modal
      open={open}
      onOpenChange={onOpenChange}
      title={address ? '编辑地址' : '新增地址'}
      footer={
        <>
          <Button variant="secondary" onClick={() => onOpenChange(false)}>
            取消
          </Button>
          <Button loading={save.isPending} onClick={submit}>
            保存
          </Button>
        </>
      }
    >
      <form
        className="b-form"
        onSubmit={(e) => {
          e.preventDefault()
          submit()
        }}
      >
        {field('receiver', '收货人', { maxLength: 20, autoComplete: 'name' })}
        {field('phone', address ? `手机号（当前 ${address.phone_masked}，不改可留空）` : '手机号', { inputMode: 'numeric', maxLength: 11, autoComplete: 'tel' })}
        {field('region', '所在地区', { maxLength: 40, placeholder: '例如：上海市 徐汇区' })}
        {field('detail', '详细地址', { maxLength: 120, placeholder: '街道、门牌号' })}
        <label className="b-check">
          <input type="checkbox" checked={draft.is_default} onChange={(e) => set({ is_default: e.target.checked })} />
          设为默认地址
        </label>
        <ActionError error={save.error} />
        <button type="submit" hidden />
      </form>
    </Modal>
  )
}
