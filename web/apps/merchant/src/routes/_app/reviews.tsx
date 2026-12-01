import { keepPreviousData, useQuery, useQueryClient } from '@tanstack/react-query'
import { createFileRoute, useNavigate } from '@tanstack/react-router'
import { relativeTime } from '@cartpilot/api-client'
import type { MerchantReviewRow, PagedList } from '@cartpilot/contracts'
import { ProductImage, Stars, Tag } from '@cartpilot/ui'
import { App, Button, Input, Modal, Pagination, Segmented } from 'antd'
import { useState } from 'react'
import { Empty, QueryBlock, TableSkeleton, WriteNotice } from '../../components/state'
import { api } from '../../lib/api'
import { useCan } from '../../lib/me'
import { useWrite } from '../../lib/write'

type Row = MerchantReviewRow & { spec: string }
type Rating = 'good' | 'neutral' | 'bad'
type Search = { rating?: Rating; replied?: '0' | '1'; page?: number }

const APPEAL: Record<NonNullable<MerchantReviewRow['appeal_status']>, [string, 'accent' | 'success' | 'neutral']> = { pending: ['申诉审核中', 'accent'], accepted: ['申诉成功，已隐藏', 'success'], rejected: ['申诉未通过', 'neutral'] }

export const Route = createFileRoute('/_app/reviews')({
  validateSearch: (s: Record<string, unknown>): Search => ({
    rating: ['good', 'neutral', 'bad'].includes(s.rating as string) ? (s.rating as Rating) : undefined,
    replied: s.replied === '0' || s.replied === 0 ? '0' : s.replied === '1' || s.replied === 1 ? '1' : undefined,
    page: Number(s.page) > 1 ? Number(s.page) : undefined,
  }),
  component: Reviews,
})

function Reviews() {
  const search = Route.useSearch()
  const navigate = useNavigate({ from: Route.fullPath })
  const can = useCan()
  const [replying, setReplying] = useState<Row>()
  const [appealing, setAppealing] = useState<Row>()
  const list = useQuery({
    queryKey: ['reviews', search],
    queryFn: () => api<PagedList<Row> & { counts: { all: number; good: number; neutral: number; bad: number; unreplied: number } }>('/reviews', { query: { ...search, page_size: 10 } }),
    placeholderData: keepPreviousData,
  })
  const counts = list.data?.counts
  return (
    <>
      <div className="vc-page-head">
        <div>
          <h1>评价</h1>
          <p>每条评价可以回复一次，回复会公开展示。恶意或与商品无关的评价可以申诉。</p>
        </div>
      </div>
      <section className="vc-panel m-panel-flush">
        <div className="m-toolbar">
          <Segmented
            value={search.rating ?? 'all'}
            onChange={(v) => void navigate({ search: { replied: search.replied, rating: v === 'all' ? undefined : (v as Rating) } })}
            options={[
              { value: 'all', label: `全部${counts ? ` ${counts.all}` : ''}` },
              { value: 'good', label: `好评${counts ? ` ${counts.good}` : ''}` },
              { value: 'neutral', label: `中评${counts ? ` ${counts.neutral}` : ''}` },
              { value: 'bad', label: `差评${counts ? ` ${counts.bad}` : ''}` },
            ]}
          />
          <Segmented
            value={search.replied ?? 'all'}
            onChange={(v) => void navigate({ search: { rating: search.rating, replied: v === 'all' ? undefined : (v as '0' | '1') } })}
            options={[
              { value: 'all', label: '全部' },
              { value: '0', label: `未回复${counts ? ` ${counts.unreplied}` : ''}` },
              { value: '1', label: '已回复' },
            ]}
          />
        </div>
        <QueryBlock query={list} skeleton={<TableSkeleton rows={4} />}>
          {(data) =>
            data.items.length === 0 ? (
              <Empty title={search.rating || search.replied ? '没有符合条件的评价' : '还没有评价'} body={search.rating || search.replied ? undefined : '买家确认收货后可以评价。'} />
            ) : (
              <>
                <ul className="m-reviews">
                  {data.items.map((r) => (
                    <li key={r.id} className="m-review">
                      <div className="m-review__head">
                        <Stars rating={r.rating} />
                        <span className="m-review__author">{r.author}</span>
                        <span className="m-faint">{relativeTime(r.created_at)}</span>
                        <span className="m-gap" />
                        {r.appeal_status && <Tag tone={APPEAL[r.appeal_status][1]}>{APPEAL[r.appeal_status][0]}</Tag>}
                      </div>
                      <p className="m-review__content">{r.content}</p>
                      <div className="m-review__product">
                        <ProductImage image={r.image} alt="" />
                        <span>
                          {r.product_title} · {r.spec}
                        </span>
                      </div>
                      {r.reply && (
                        <div className="m-review__reply">
                          <b>商家回复：</b>
                          {r.reply}
                        </div>
                      )}
                      {(!r.reply && r.appeal_status !== 'accepted' && can('reviews.reply')) || (!r.appeal_status && r.rating <= 3 && can('reviews.appeal')) ? (
                        <div className="m-row">
                          {!r.reply && can('reviews.reply') && (
                            <Button size="small" onClick={() => setReplying(r)}>
                              回复
                            </Button>
                          )}
                          {!r.appeal_status && r.rating <= 3 && can('reviews.appeal') && (
                            <Button size="small" type="text" onClick={() => setAppealing(r)}>
                              申诉
                            </Button>
                          )}
                        </div>
                      ) : null}
                    </li>
                  ))}
                </ul>
                <div className="m-pager">
                  <Pagination current={data.page} pageSize={data.page_size} total={data.total} showSizeChanger={false} hideOnSinglePage onChange={(page) => void navigate({ search: { ...search, page } })} />
                </div>
              </>
            )
          }
        </QueryBlock>
      </section>
      {replying && <TextModal row={replying} kind="reply" onClose={() => setReplying(undefined)} />}
      {appealing && <TextModal row={appealing} kind="appeal" onClose={() => setAppealing(undefined)} />}
    </>
  )
}

function TextModal({ row, kind, onClose }: { row: Row; kind: 'reply' | 'appeal'; onClose: () => void }) {
  const queryClient = useQueryClient()
  const { message } = App.useApp()
  const [text, setText] = useState('')
  const send = useWrite(
    (input: string, key) => api<Row>(`/reviews/${row.id}/${kind}`, { method: 'POST', body: kind === 'reply' ? { content: input } : { reason: input }, idempotencyKey: key }),
    () => {
      message.success(kind === 'reply' ? '回复已发布' : '申诉已提交，平台会在 3 个工作日内处理')
      void queryClient.invalidateQueries({ queryKey: ['reviews'] })
      onClose()
    },
  )
  return (
    <Modal
      open
      title={kind === 'reply' ? '回复评价' : '申诉评价'}
      okText={kind === 'reply' ? '发布回复' : '提交申诉'}
      okButtonProps={{ disabled: !text.trim() }}
      onCancel={onClose}
      confirmLoading={send.pending}
      onOk={() => void send.run(text.trim())}
      destroyOnHidden
    >
      <blockquote className="m-quote">
        <Stars rating={row.rating} /> {row.content}
      </blockquote>
      <p className="m-muted" style={{ margin: '12px 0' }}>
        {kind === 'reply' ? '回复会公开展示在商品评价下，每条评价只能回复一次，发布后不能修改。' : '请说明评价违规的理由（如与商品无关、辱骂、恶意竞争）。申诉成功后评价将被隐藏。'}
      </p>
      <Input.TextArea value={text} onChange={(e) => setText(e.target.value)} rows={4} maxLength={300} showCount disabled={send.pending} />
      <WriteNotice state={send.state} onRetry={send.retry} />
    </Modal>
  )
}
