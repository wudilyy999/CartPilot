import { useQuery } from '@tanstack/react-query'
import { formatCents } from '@cartpilot/api-client'
import { App, Button, Drawer, InputNumber, Table } from 'antd'
import { useState } from 'react'
import { api } from '../lib/api'
import { toCents } from '../lib/money'
import { useWrite } from '../lib/write'
import { QueryBlock, TableSkeleton, WriteNotice } from './state'

type SkuRow = { sku_id: string; product_id: string; title: string; spec_label: string; price_cents: number }
type BatchResult = { id: string; ok: boolean; code?: string; message?: string }

/** 批量改价：逐个规格填写新价（元），只提交有变化的规格；结果按规格返回。 */
export function BatchPriceDrawer({ ids, onClose }: { ids: string[]; onClose: (done: boolean) => void }) {
  const { message, modal } = App.useApp()
  const skus = useQuery({ queryKey: ['product-skus', ids], queryFn: () => api<{ items: SkuRow[] }>('/products/skus', { query: { ids: ids.join(',') } }) })
  const [prices, setPrices] = useState<Record<string, number | null>>({})
  const changed = Object.entries(prices).filter(([id, yuan]) => yuan !== null && toCents(yuan) !== skus.data?.items.find((s) => s.sku_id === id)?.price_cents)

  const save = useWrite(
    (items: { sku_id: string; price_cents: number }[], key) => api<{ results: BatchResult[] }>('/products/batch/price', { method: 'POST', body: { items }, idempotencyKey: key }),
    ({ results }) => {
      const failed = results.filter((r) => !r.ok)
      if (failed.length === 0) {
        message.success(`已更新 ${results.length} 个规格的价格`)
        onClose(true)
        return
      }
      modal.warning({
        title: `${results.length - failed.length} 个成功，${failed.length} 个未更新`,
        content: (
          <ul className="m-confirm-list">
            {failed.map((f) => (
              <li key={f.id}>
                {f.id}：{f.message}
              </li>
            ))}
          </ul>
        ),
      })
    },
  )

  return (
    <Drawer
      open
      size="large"
      title={`批量改价 · ${ids.length} 件商品`}
      onClose={() => onClose(false)}
      destroyOnHidden
      footer={
        <div className="m-row">
          <span className="m-faint">改价立即生效，不影响已下单的订单。{changed.length > 0 && `将修改 ${changed.length} 个规格。`}</span>
          <span className="m-gap" />
          <Button onClick={() => onClose(false)}>取消</Button>
          <Button type="primary" disabled={changed.length === 0} loading={save.pending} onClick={() => void save.run(changed.map(([sku_id, yuan]) => ({ sku_id, price_cents: toCents(yuan!) })))}>
            保存
          </Button>
        </div>
      }
    >
      <WriteNotice state={save.state} onRetry={save.retry} />
      <QueryBlock query={skus} skeleton={<TableSkeleton media={false} />}>
        {(data) => (
          <Table<SkuRow>
            rowKey="sku_id"
            size="small"
            pagination={false}
            dataSource={data.items}
            columns={[
              {
                title: '规格',
                render: (_, row) => (
                  <>
                    <p className="vc-cell-title">{row.title}</p>
                    <p className="vc-cell-sub">{row.spec_label}</p>
                  </>
                ),
              },
              { title: '现价', dataIndex: 'price_cents', width: 110, align: 'right', render: (v: number) => <span className="m-money">{formatCents(v)}</span> },
              {
                title: '新价格（元）',
                width: 150,
                render: (_, row) => (
                  <InputNumber
                    min={0.01}
                    max={1000000}
                    precision={2}
                    style={{ width: '100%' }}
                    placeholder="不修改"
                    value={prices[row.sku_id] ?? null}
                    onChange={(value) => setPrices({ ...prices, [row.sku_id]: value })}
                  />
                ),
              },
            ]}
          />
        )}
      </QueryBlock>
    </Drawer>
  )
}
