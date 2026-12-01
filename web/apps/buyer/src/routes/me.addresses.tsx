import { useQuery } from '@tanstack/react-query'
import { createFileRoute } from '@tanstack/react-router'
import type { Address } from '@cartpilot/contracts'
import { Button, EmptyState, Skeleton } from '@cartpilot/ui'
import { MapPin, Plus } from 'lucide-react'
import { useState } from 'react'
import { AddressDialog } from '../components/AddressForm'
import { Loadable } from '../components/Loadable'
import { Confirm } from '../components/Modal'
import { ActionError, PageHeader } from '../components/Page'
import { useAction } from '../lib/action'
import { client, queryClient } from '../lib/api'
import { requireLogin } from '../lib/guard'
import type { AddressList } from '../lib/types'
import { useUi } from '../lib/ui'

export const Route = createFileRoute('/me/addresses')({ beforeLoad: requireLogin, component: Addresses })

function Addresses() {
  const toast = useUi((s) => s.toast)
  const query = useQuery({ queryKey: ['addresses'], queryFn: () => client.request<AddressList>('/me/addresses') })
  const [editing, setEditing] = useState<Address | 'new'>()
  const [deleting, setDeleting] = useState<Address>()
  const remove = useAction((id: string, key) => client.request(`/me/addresses/${id}`, { method: 'DELETE', idempotencyKey: key }), {
    onSuccess: () => {
      setDeleting(undefined)
      void queryClient.invalidateQueries({ queryKey: ['addresses'] })
    },
  })
  const makeDefault = useAction(
    (a: Address, key) => client.request<Address>(`/me/addresses/${a.id}`, { method: 'PUT', body: { receiver: a.receiver, region: a.region, detail: a.detail, is_default: true }, idempotencyKey: key }),
    {
      onSuccess: () => void queryClient.invalidateQueries({ queryKey: ['addresses'] }),
      onError: (error) => toast(error.message, 'danger'),
    },
  )
  const full = query.data && query.data.items.length >= query.data.limit
  return (
    <div className="b-wrap b-wrap--narrow">
      <PageHeader
        title="收货地址"
        back={{ to: '/me', label: '我的' }}
        subtitle={query.data && `${query.data.items.length} / ${query.data.limit}`}
        actions={
          <Button disabled={!query.data || full} onClick={() => setEditing('new')}>
            <Plus aria-hidden /> 新增地址
          </Button>
        }
      />
      <Loadable
        query={query}
        errorTitle="地址没能加载出来"
        skeleton={<Skeleton height={200} radius={24} />}
        empty={(d) => d.items.length === 0 && <EmptyState icon={<MapPin className="vc-state__icon" aria-hidden />} title="还没有收货地址" body="添加一个地址，下单时就不用再填了。" action={<Button onClick={() => setEditing('new')}>新增地址</Button>} />}
      >
        {(d) => (
          <ul className="b-address-list">
            {d.items.map((a) => (
              <li key={a.id} className="b-card b-address-item">
                <div>
                  <p>
                    <strong>{a.receiver}</strong> <span className="b-muted vc-num">{a.phone_masked}</span>
                    {a.is_default && <span className="b-pill is-accent">默认</span>}
                  </p>
                  <p className="b-muted">
                    {a.region} {a.detail}
                  </p>
                </div>
                <div className="b-actions">
                  {!a.is_default && (
                    <Button variant="ghost" size="sm" loading={makeDefault.isPending && makeDefault.variables?.id === a.id} onClick={() => makeDefault.mutate(a)}>
                      设为默认
                    </Button>
                  )}
                  <Button variant="ghost" size="sm" onClick={() => setEditing(a)}>
                    编辑
                  </Button>
                  <Button variant="ghost" size="sm" onClick={() => setDeleting(a)}>
                    删除
                  </Button>
                </div>
              </li>
            ))}
          </ul>
        )}
      </Loadable>
      {full && <p className="b-muted b-small">最多保存 {query.data.limit} 个地址，删除旧地址后可以新增。</p>}
      {editing && <AddressDialog open onOpenChange={(open) => !open && setEditing(undefined)} address={editing === 'new' ? undefined : editing} />}
      <Confirm
        open={Boolean(deleting)}
        onOpenChange={(open) => !open && setDeleting(undefined)}
        title="删除这个地址？"
        consequence={deleting?.is_default ? '这是默认地址，删除后会把列表第一个地址设为默认。已下的订单不受影响。' : '已下的订单不受影响。'}
        confirmLabel="删除"
        danger
        loading={remove.isPending}
        onConfirm={() => remove.mutate(deleting!.id)}
      >
        <ActionError error={remove.error} />
      </Confirm>
    </div>
  )
}
