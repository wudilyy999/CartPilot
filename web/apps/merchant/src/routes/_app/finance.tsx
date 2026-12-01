import { keepPreviousData, useInfiniteQuery, useQuery, useQueryClient } from '@tanstack/react-query'
import { createFileRoute, useNavigate } from '@tanstack/react-router'
import { ApiError, formatCents, formatDate, formatTime } from '@cartpilot/api-client'
import type { CursorPage, LedgerEntry, MerchantAccount, PagedList, Statement, Withdrawal } from '@cartpilot/contracts'
import { ErrorState, Note, Skeleton, Tag } from '@cartpilot/ui'
import { App, Button, Drawer, InputNumber, Modal, Select, Table, Tabs } from 'antd'
import { clsx } from 'clsx'
import { Download } from 'lucide-react'
import { useState } from 'react'
import { Empty, QueryBlock, TableSkeleton, WriteNotice } from '../../components/state'
import { api, download } from '../../lib/api'
import { useCan } from '../../lib/me'
import { toCents, toYuanInput } from '../../lib/money'
import { outcomeUnknown, useWrite } from '../../lib/write'

type Account = Omit<MerchantAccount, 'next_settlement_at'> & { bank_masked?: string; next_settlement_at?: string; min_withdraw_cents: number; shop_id: string; staff_id: string }
type PendingWithdrawal = { amount: number; key: string }
const withdrawalKey = (account: Account) => `vc.merchant.withdrawal.${account.staff_id}.${account.shop_id}`
type Tab = 'ledger' | 'statements' | 'withdrawals'
type StatementDetail = Statement & { lines: { order_no: string; completed_at?: string; pay_cents: number; commission_cents: number; refund_cents: number; settle_cents: number }[]; lines_note: string; download_url: string; next_cursor?: string }

const LEDGER_TYPE: Record<LedgerEntry['type'], string> = { order_settle: '订单结算', commission: '平台佣金', refund: '售后退款', settlement: '结算划转', withdraw: '提现', withdraw_return: '提现退回', subsidy: '平台补贴', adjustment: '账户调整' }
const ACCOUNT_LABEL: Record<LedgerEntry['account'], string> = { pending: '待结算', available: '可提现', frozen: '冻结' }
const WITHDRAW_STATUS: Record<Withdrawal['status'], [string, 'accent' | 'success' | 'danger' | 'neutral']> = { pending_review: ['审核中', 'accent'], approved: ['已通过，待打款', 'accent'], paying: ['打款中', 'accent'], paid: ['已打款', 'success'], failed: ['打款失败，已退回', 'danger'], rejected: ['已驳回', 'danger'] }

export const Route = createFileRoute('/_app/finance')({
  validateSearch: (s: Record<string, unknown>): { tab?: Tab } => (['statements', 'withdrawals'].includes(s.tab as string) ? { tab: s.tab as Tab } : {}),
  component: Finance,
})

function Finance() {
  const { tab = 'ledger' } = Route.useSearch()
  const navigate = useNavigate({ from: Route.fullPath })
  const can = useCan()
  const queryClient = useQueryClient()
  const [withdrawing, setWithdrawing] = useState(false)
  const account = useQuery({ queryKey: ['finance', 'account'], queryFn: () => api<Account>('/finance/account') })
  const hasPending = !!account.data && sessionStorage.getItem(withdrawalKey(account.data)) !== null

  return (
    <>
      <div className="vc-page-head">
        <div>
          <h1>资金</h1>
          <p>订单完成后进入待结算。符合售后期限的订单按结算窗口归集，审核后转入可提现。</p>
        </div>
        <div className="vc-page-head__actions">
          {tab === 'withdrawals' && <Button onClick={() => void queryClient.invalidateQueries({ queryKey: ['finance'] })}>刷新余额与进度</Button>}
          {(can('finance.withdraw') || hasPending) && (
            <Button type="primary" disabled={!account.data || (!hasPending && account.data.available_cents < account.data.min_withdraw_cents)} onClick={() => setWithdrawing(true)}>
              {hasPending ? '核对提现' : '申请提现'}
            </Button>
          )}
        </div>
      </div>
      <QueryBlock
        query={account}
        skeleton={
          <div className="vc-kpis">
            {[0, 1, 2].map((i) => (
              <div key={i} className="vc-kpi">
                <Skeleton width={72} height={13} />
                <Skeleton width={160} height={30} style={{ marginTop: 12 }} />
              </div>
            ))}
          </div>
        }
      >
        {(data) => (
          <div className="vc-kpis m-balance">
            <div className="vc-kpi is-primary">
              <p className="vc-kpi__label">可提现</p>
              <p className="vc-kpi__value">{formatCents(data.available_cents)}</p>
              {data.bank_masked && <p className="vc-kpi__delta">到账账户 {data.bank_masked}</p>}
            </div>
            <div className="vc-kpi">
              <p className="vc-kpi__label">待结算</p>
              <p className="vc-kpi__value">{formatCents(data.pending_cents)}</p>
              {data.next_settlement_at && <p className="vc-kpi__delta">下次结算 {formatTime(data.next_settlement_at)}</p>}
            </div>
            <div className="vc-kpi">
              <p className="vc-kpi__label">冻结</p>
              <p className="vc-kpi__value">{formatCents(data.frozen_cents)}</p>
              <p className="vc-kpi__delta">提现审核、打款处理或售后争议中的资金</p>
            </div>
          </div>
        )}
      </QueryBlock>
      <section className="vc-panel m-panel-flush" style={{ marginTop: 20 }}>
        <Tabs
          className="m-tabs"
          activeKey={tab}
          onChange={(key) => void navigate({ search: key === 'ledger' ? {} : { tab: key as Tab } })}
          items={[
            { key: 'ledger', label: '账单流水' },
            { key: 'statements', label: '结算单' },
            { key: 'withdrawals', label: '提现记录' },
          ]}
        />
        <div style={{ height: 8 }} />
        {tab === 'ledger' && <Ledger />}
        {tab === 'statements' && <Statements />}
        {tab === 'withdrawals' && <Withdrawals />}
      </section>
      {withdrawing && account.data && <WithdrawModal key={`${account.data.staff_id}:${account.data.shop_id}`} account={account.data} canSubmit={can('finance.withdraw')} onClose={() => setWithdrawing(false)} />}
    </>
  )
}

function Ledger() {
  const [type, setType] = useState<LedgerEntry['type']>()
  const ledger = useInfiniteQuery({
    queryKey: ['finance', 'ledger', type],
    queryFn: ({ pageParam }) => api<CursorPage<LedgerEntry>>('/finance/ledger', { query: { type, cursor: pageParam } }),
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (last) => (last.has_more ? last.next_cursor : undefined),
  })
  const items = ledger.data?.pages.flatMap((p) => p.items) ?? []
  return (
    <>
      <div className="m-toolbar">
        <Select allowClear aria-label="流水类型" placeholder="全部类型" style={{ width: 160 }} value={type} onChange={setType} options={Object.entries(LEDGER_TYPE).map(([value, label]) => ({ value, label }))} />
      </div>
      {ledger.isPending ? (
        <TableSkeleton media={false} />
      ) : ledger.isError && items.length === 0 ? (
        <ErrorState error={ledger.error} onRetry={() => void ledger.refetch()} />
      ) : items.length === 0 ? (
        <Empty title="没有流水" body={type ? '换个类型试试。' : '订单结算、佣金、退款与提现都会记录在这里。'} />
      ) : (
        <>
          <Table<LedgerEntry>
            rowKey="id"
            dataSource={items}
            pagination={false}
            columns={[
              { title: '时间', dataIndex: 'time', width: 130, render: (v: string) => <span className="m-muted vc-num">{formatTime(v)}</span> },
              {
                title: '类型',
                width: 120,
                render: (_, e) => (
                  <>
                    <p>{LEDGER_TYPE[e.type]}</p>
                    <p className="vc-cell-sub">{ACCOUNT_LABEL[e.account]}账户</p>
                  </>
                ),
              },
              {
                title: '说明',
                render: (_, e) => (
                  <>
                    <p>{e.description}</p>
                    <p className="vc-cell-sub vc-mono">{e.biz_no}</p>
                  </>
                ),
              },
              { title: '金额', dataIndex: 'amount_cents', width: 130, align: 'right', render: (v: number) => <span className={clsx('m-money', v > 0 ? 'm-success-text' : '')}>{formatCents(v, { sign: true })}</span> },
              { title: '变动后余额', dataIndex: 'balance_after_cents', width: 140, align: 'right', render: (v: number) => <span className="m-money m-muted">{formatCents(v)}</span> },
            ]}
          />
          {ledger.hasNextPage && (
            <div className="m-more">
              <Button type="text" loading={ledger.isFetchingNextPage} onClick={() => void ledger.fetchNextPage()}>
                加载更多
              </Button>
            </div>
          )}
        </>
      )}
    </>
  )
}

function Statements() {
  const [page, setPage] = useState(1)
  const [open, setOpen] = useState<string>()
  const list = useQuery({ queryKey: ['finance', 'statements', page], queryFn: () => api<PagedList<Statement>>('/finance/statements', { query: { page, page_size: 10 } }), placeholderData: keepPreviousData })
  return (
    <>
      <QueryBlock query={list} skeleton={<TableSkeleton media={false} />}>
        {(data) =>
          data.items.length === 0 ? (
            <Empty title="还没有结算单" body="有符合结算条件的订单时，这里会列出待审核和已结算的账单。" />
          ) : (
            <Table<Statement>
              rowKey="id"
              dataSource={data.items}
              onRow={(row) => ({ onClick: () => setOpen(row.id), className: 'm-click-row' })}
              pagination={{ current: data.page, pageSize: data.page_size, total: data.total, showSizeChanger: false, hideOnSinglePage: true, onChange: setPage }}
              columns={[
                { title: '结算周期', dataIndex: 'period', render: (v: string) => <span className="vc-num">{v}</span> },
                { title: '订单数', dataIndex: 'order_count', width: 90, align: 'right', render: (v: number) => <span className="vc-num">{v}</span> },
                { title: '销售额', dataIndex: 'gross_cents', width: 130, align: 'right', render: (v: number) => <span className="m-money">{formatCents(v)}</span> },
                { title: '佣金', dataIndex: 'commission_cents', width: 110, align: 'right', render: (v: number) => <span className="m-money m-muted">{formatCents(-v)}</span> },
                { title: '退款', dataIndex: 'refund_cents', width: 110, align: 'right', render: (v: number) => <span className="m-money m-muted">{formatCents(-v)}</span> },
                { title: '应结', dataIndex: 'net_cents', width: 140, align: 'right', render: (v: number) => <span className="m-money" style={{ fontWeight: 600 }}>{formatCents(v)}</span> },
                { title: '状态', width: 120, render: (_, s) => (s.status === 'settled' ? <Tag tone="success">已结算</Tag> : s.status === 'rejected' ? <Tag tone="danger">已驳回</Tag> : <Tag tone="accent">待审核</Tag>) },
              ]}
            />
          )
        }
      </QueryBlock>
      <StatementDrawer key={open} id={open} onClose={() => setOpen(undefined)} />
    </>
  )
}

function StatementDrawer({ id, onClose }: { id?: string; onClose: () => void }) {
  const { message } = App.useApp()
  const [downloading, setDownloading] = useState(false)
  const [cursors, setCursors] = useState<string[]>([])
  const cursor = cursors.at(-1)
  const detail = useQuery({ queryKey: ['finance', 'statement', id, cursor], queryFn: () => api<StatementDetail>(`/finance/statements/${id}`, { query: { cursor } }), enabled: Boolean(id) })
  return (
    <Drawer
      open={Boolean(id)}
      onClose={onClose}
      size="large"
      title="结算单"
      destroyOnHidden
      extra={
        detail.data && (
          <Button
            icon={<Download size={14} />}
            loading={downloading}
            onClick={() => {
              setDownloading(true)
              download(detail.data.download_url)
                .catch((error: Error) => message.error(error.message))
                .finally(() => setDownloading(false))
            }}
          >
            下载明细
          </Button>
        )
      }
    >
      <QueryBlock query={detail} skeleton={<TableSkeleton media={false} rows={8} />}>
        {(s) => (
          <div className="m-stack">
            <div>
              <p className="m-faint">结算周期</p>
              <p className="m-statement-period vc-num">{s.period}</p>
            </div>
            <dl className="m-amounts">
              <dt>销售额（{s.order_count} 笔）</dt>
              <dd>{formatCents(s.gross_cents)}</dd>
              <dt>平台佣金</dt>
              <dd>{formatCents(-s.commission_cents)}</dd>
              <dt>售后退款</dt>
              <dd>{formatCents(-s.refund_cents)}</dd>
              <dt>平台补贴</dt>
              <dd>{formatCents(s.subsidy_cents, { sign: true })}</dd>
              <dt className="is-total">应结金额</dt>
              <dd className="is-total">{formatCents(s.net_cents)}</dd>
            </dl>
            <p className="m-faint">{s.status === 'settled' ? `已于 ${formatDate(s.settled_at!)} 转入可提现` : s.status === 'rejected' ? '此次批次已驳回。' : '平台审核通过后转入可提现。'}</p>
            <div>
              <p className="m-section-title">订单明细</p>
              <Table
                rowKey="order_no"
                size="small"
                pagination={false}
                dataSource={s.lines}
                columns={[
                  { title: '订单号', dataIndex: 'order_no', render: (v: string) => <span className="vc-mono">{v}</span> },
                  { title: '实付', dataIndex: 'pay_cents', align: 'right', render: (v: number) => <span className="m-money">{formatCents(v)}</span> },
                  { title: '佣金', dataIndex: 'commission_cents', align: 'right', render: (v: number) => <span className="m-money m-muted">{formatCents(-v)}</span> },
                  { title: '退款', dataIndex: 'refund_cents', align: 'right', render: (v: number) => <span className="m-money m-muted">{formatCents(-v)}</span> },
                  { title: '结算', dataIndex: 'settle_cents', align: 'right', render: (v: number) => <span className="m-money">{formatCents(v)}</span> },
                ]}
              />
              <p className="m-faint" style={{ marginTop: 10 }}>
                {s.lines_note}
              </p>
              {cursors.length > 0 && <Button onClick={() => setCursors(cursors.slice(0, -1))}>上一页明细</Button>}
              {s.next_cursor && <Button onClick={() => setCursors([...cursors, s.next_cursor!])}>下一页明细</Button>}
            </div>
          </div>
        )}
      </QueryBlock>
    </Drawer>
  )
}

function Withdrawals() {
  const [page, setPage] = useState(1)
  const list = useQuery({ queryKey: ['finance', 'withdrawals', page], queryFn: () => api<PagedList<Withdrawal>>('/finance/withdrawals', { query: { page, page_size: 10 } }), placeholderData: keepPreviousData })
  return (
    <QueryBlock query={list} skeleton={<TableSkeleton media={false} rows={4} />}>
      {(data) =>
        data.items.length === 0 ? (
          <Empty title="还没有提现记录" body="申请提现后，可以在这里查看处理进度。" />
        ) : (
          <Table<Withdrawal>
            rowKey="id"
            dataSource={data.items}
            pagination={{ current: data.page, pageSize: data.page_size, total: data.total, showSizeChanger: false, hideOnSinglePage: true, onChange: setPage }}
            columns={[
              { title: '申请时间', dataIndex: 'created_at', width: 140, render: (v: string) => <span className="m-muted vc-num">{formatTime(v)}</span> },
              { title: '提现单号', dataIndex: 'id', render: (v: string) => <span className="vc-mono">{v}</span> },
              { title: '到账账户', dataIndex: 'bank_masked', width: 200, render: (bank?: string) => bank || '店铺模拟账户' },
              { title: '金额', dataIndex: 'amount_cents', width: 140, align: 'right', render: (v: number) => <span className="m-money" style={{ fontWeight: 600 }}>{formatCents(v)}</span> },
              {
                title: '状态',
                width: 200,
                render: (_, w) => (
                  <div className="m-status-cell">
                    <Tag tone={WITHDRAW_STATUS[w.status][1]}>{WITHDRAW_STATUS[w.status][0]}</Tag>
                    {w.reason && <span className="vc-cell-sub">{w.reason}</span>}
                  </div>
                ),
              },
            ]}
          />
        )
      }
    </QueryBlock>
  )
}

/** 提现：二次确认写明后果；结果未知时用同一幂等键核对，不会重复提现。 */
function WithdrawModal({ account, canSubmit, onClose }: { account: Account; canSubmit: boolean; onClose: () => void }) {
  const queryClient = useQueryClient()
  const { modal } = App.useApp()
  const [yuan, setYuan] = useState<number | null>(null)
  const storageKey = withdrawalKey(account)
  const [pendingRequest, setPendingRequest] = useState<PendingWithdrawal | null>(() => JSON.parse(sessionStorage.getItem(storageKey) ?? 'null'))
  const [checking, setChecking] = useState(false)
  const [checkError, setCheckError] = useState<unknown>()
  function finish(result: Withdrawal) {
    sessionStorage.removeItem(storageKey)
    void queryClient.invalidateQueries({ queryKey: ['finance'] })
    void queryClient.invalidateQueries({ queryKey: ['todos'] })
    onClose()
    modal.success({ title: '已确认提现申请', content: `提现单 ${result.id}，申请金额 ${formatCents(result.amount_cents)}，请在提现记录查看处理进度。` })
  }
  async function check() {
    if (!pendingRequest) return
    setChecking(true)
    setCheckError(undefined)
    try {
      finish(await api<Withdrawal>(`/finance/withdrawals/by-request/${encodeURIComponent(pendingRequest.key)}`, {
        query: { shop_id: account.shop_id, staff_id: account.staff_id, amount_cents: pendingRequest.amount },
      }))
    } catch (error) {
      setCheckError(error)
    } finally {
      setChecking(false)
    }
  }
  const withdraw = useWrite(
    async (amount_cents: number, key) => {
      const saved = sessionStorage.getItem(storageKey)
      const request: PendingWithdrawal = saved ? JSON.parse(saved) : { amount: amount_cents, key }
      sessionStorage.setItem(storageKey, JSON.stringify(request))
      setPendingRequest(request)
      try {
        return await api<Withdrawal>('/finance/withdrawals', {
          method: 'POST',
          body: { amount_cents: request.amount, shop_id: account.shop_id, staff_id: account.staff_id },
          idempotencyKey: request.key,
        })
      } catch (error) {
        // 重试可能在到达结算前被拒绝。只有原申请的业务裁决能解除待核对状态。
        const refusedBySettlement = error instanceof ApiError && ['INSUFFICIENT_BALANCE', 'SHOP_FROZEN', 'SHOP_NOT_ACTIVE'].includes(error.code)
        if (refusedBySettlement || (!saved && !outcomeUnknown(error) && !(error instanceof ApiError && error.code === 'SHOP_CONTEXT_CHANGED'))) {
          sessionStorage.removeItem(storageKey)
          setPendingRequest(null)
        }
        throw error
      }
    },
    finish,
  )
  const cents = yuan === null ? 0 : toCents(yuan)
  const valid = canSubmit && !pendingRequest && cents >= account.min_withdraw_cents && cents <= account.available_cents
  return (
    <Modal
      open
      title="申请提现"
      okText="下一步"
      onCancel={onClose}
      okButtonProps={{ disabled: !valid }}
      confirmLoading={withdraw.pending}
      destroyOnHidden
      onOk={() =>
        modal.confirm({
          title: '确认提现？',
          content: (
            <ul className="m-confirm-list">
              <li>提现金额：{formatCents(cents)}</li>
              <li>{account.bank_masked ? '到账账户：' + account.bank_masked : '模拟通道按店铺入账'}</li>
              <li>提交后这笔资金进入冻结余额，处理进度可在提现记录中查看。</li>
              <li>提交后不能撤销。</li>
            </ul>
          ),
          okText: '确认提现',
          onOk: () => withdraw.run(cents),
        })
      }
    >
      <div className="m-withdraw">
        <p className="m-faint">可提现</p>
        <p className="m-money-lg">{formatCents(account.available_cents)}</p>
        <InputNumber
          size="large"
          prefix="¥"
          min={toYuanInput(account.min_withdraw_cents)}
          max={toYuanInput(account.available_cents)}
          precision={2}
          value={yuan}
          onChange={setYuan}
          placeholder={`不少于 ${formatCents(account.min_withdraw_cents)}`}
          style={{ width: '100%' }}
          disabled={withdraw.pending || !!pendingRequest}
        />
        <Button type="link" style={{ padding: 0 }} onClick={() => setYuan(toYuanInput(account.available_cents))} disabled={withdraw.pending || !!pendingRequest}>
          全部提现
        </Button>
        <Note>{account.bank_masked ? '到账账户 ' + account.bank_masked : '模拟通道按店铺入账'}。单次不少于 {formatCents(account.min_withdraw_cents)}。</Note>
      </div>
      {pendingRequest && !withdraw.pending && (
        <Button loading={checking} onClick={() => void check()}>核对原申请（{formatCents(pendingRequest.amount)}）</Button>
      )}
      {checkError instanceof ApiError && checkError.status === 404 && <Note tone="warning">暂未查到原申请，请稍后核对。</Note>}
      {pendingRequest && canSubmit && checkError instanceof ApiError && checkError.status === 404 && (
        <Button loading={withdraw.pending} onClick={() => void withdraw.run(pendingRequest.amount)}>按原申请重试</Button>
      )}
      {checkError && !(checkError instanceof ApiError && checkError.status === 404) ? <ErrorState error={checkError} /> : null}
      {withdraw.state.status !== 'unknown' && <WriteNotice state={withdraw.state} onRetry={() => void check()} />}
    </Modal>
  )
}
