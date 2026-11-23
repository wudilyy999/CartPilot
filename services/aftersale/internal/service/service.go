// Package service 实现 aftersale 服务（docs/platform/04 §10、05 §6、08 §5）：
// 售后单状态机、协商记录、本地消息与退款 Saga。买家与商家操作都按主体校验归属，状态迁移与步骤执行均幂等。
package service

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/sync/semaphore"

	aftersale "github.com/Zesadv7/voyacart-agent/api/gen/aftersale"
	"github.com/Zesadv7/voyacart-agent/api/gen/order"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/idgen"
	"github.com/Zesadv7/voyacart-agent/pkg/outbox"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
)

const (
	typeRefundOnly = "refund_only"
	typeReturn     = "return_refund"
	merchantHandle = 48 * time.Hour     // 商家处理申请的时限；仅退款到期自动同意
	returnWindow   = 7 * 24 * time.Hour // 买家寄回、商家确认收货各自的时限
	stepLease      = 30 * time.Second
	buyerPageSize  = 10
)

// 退款 Saga 自动续跑的退避与上限（docs/platform/08 §5.2）：第 n 次失败后等待 min(1 分钟 × 2^(n-1), 30 分钟)；
// 下游可重试的失败最多 16 次（约 5.5 小时），业务拒绝（4xx 且不可重试，如余额不足、超出可退、未支付）通常不会自行恢复，3 次即转人工。
const (
	sagaRetryBase           = time.Minute
	sagaRetryCap            = 30 * time.Minute
	sagaMaxAttempts         = 16
	sagaMaxBusinessAttempts = 3
	lastErrorLen            = 512
)

func retryDelay(attempts int) time.Duration {
	return min(sagaRetryBase<<(attempts-1), sagaRetryCap)
}

const (
	stRequested = "requested"
	stApproved  = "approved"
	stReturning = "returning"
	stReturned  = "returned"
	stRefunding = "refunding"
	stRefunded  = "refunded"
	stRejected  = "rejected"
	stEscalated = "escalated"
	stRuled     = "ruled"
	stClosed    = "closed"
	stCancelled = "cancelled"
)

// terminal 是已结束的状态；其余状态都占用订单行唯一的进行中名额。
var terminal = []any{stRefunded, stRejected, stClosed, stCancelled}

// refundSteps 是退款 Saga 的步骤（08 §5）：先由结算锁定退款资金（订单未入账从平台收款清算、已入账冻结商家），
// 再由支付原路退款，退款成功后结算出账。
var refundSteps = []string{"freeze_merchant", "refund_buyer", "post_refund_ledger"}

var waybillPattern = regexp.MustCompile(`^[A-Za-z0-9]{8,20}$`)

var errExists = errs.New(http.StatusConflict, "AFTERSALE_EXISTS", "这件商品已有进行中的售后")

func amountExceeded(limit int64) *errs.Error {
	return errs.Business("AMOUNT_EXCEEDED", fmt.Sprintf("退款金额最多 ¥%d.%02d", limit/100, limit%100))
}

// Refunder 执行 Saga 的资金步骤，均以售后单号幂等；由 settlement 与 payment 客户端适配实现。
// FreezeMerchant 对应 settlement.FreezeAftersaleRefund，出账账户由结算服务按订单是否已入账判断。
type Refunder interface {
	FreezeMerchant(ctx context.Context, a *aftersale.Aftersale) error
	RefundBuyer(ctx context.Context, a *aftersale.Aftersale) error
	PostRefund(ctx context.Context, a *aftersale.Aftersale) error
}

type Service struct {
	CarrierKey        ed25519.PublicKey
	orderSchemaPrefix string
	ReviewReadDB      *sql.DB
	crossService      *semaphore.Weighted
	db                *sql.DB
	ids               *idgen.Generator
	refunder          Refunder
	events            *outbox.Writer
	log               *slog.Logger
	ReadAgentOrder    func(context.Context, *order.OrderItemRef) (*order.OrderSummary, error)
}

func New(db *sql.DB, ids *idgen.Generator, refunder Refunder, log *slog.Logger) *Service {
	return &Service{orderSchemaPrefix: "order_db_0.", db: db, ReviewReadDB: db, ids: ids, refunder: refunder, events: outbox.NewWriter(ids, "aftersale"), log: log,
		crossService: semaphore.NewWeighted(int64(max(1, db.Stats().MaxOpenConnections/2)))}
}

const aftersaleCols = `as_no, order_no, trade_no, order_item_id, buyer_id, shop_id, shop_name, line_snapshot, type, status, reason, description,
quantity, amount_cents, deadline_at, created_at, return_address, return_carrier, return_waybill_no, shipping_refund_cents`

func scanAftersale(scan func(...any) error) (*aftersale.Aftersale, error) {
	a := &aftersale.Aftersale{Line: &aftersale.LineSnapshot{}, Logs: []*aftersale.AftersaleLog{}}
	var line []byte
	var deadline sql.NullTime
	var created time.Time
	var address, carrier, waybill sql.NullString
	if err := scan(&a.AsNo, &a.OrderNo, &a.TradeNo, &a.OrderItemId, &a.BuyerId, &a.ShopId, &a.ShopName, &line, &a.Type, &a.Status, &a.Reason,
		&a.Description, &a.Quantity, &a.AmountCents, &deadline, &created, &address, &carrier, &waybill, &a.ShippingRefundCents); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(line, a.Line); err != nil {
		return nil, fmt.Errorf("aftersale: 解析 %s 的订单行快照: %w", a.AsNo, err)
	}
	if deadline.Valid {
		a.DeadlineAtMs = deadline.Time.UnixMilli()
	}
	a.CreatedAtMs = created.UnixMilli()
	if address.Valid {
		a.ReturnAddress = &address.String
	}
	if carrier.Valid {
		a.ReturnCarrier = &carrier.String
	}
	if waybill.Valid {
		a.ReturnWaybillNo = &waybill.String
	}
	return a, nil
}

// load 读取售后单；owner 为 buyer_id 或 shop_id 时同时校验归属，不符与不存在一样返回 NOT_FOUND。
func load(ctx context.Context, q store.Querier, asNo, owner string, ownerID int64, lock bool) (*aftersale.Aftersale, error) {
	query, args := `SELECT `+aftersaleCols+` FROM aftersale WHERE as_no=?`, []any{asNo}
	if owner != "" {
		query += ` AND ` + owner + `=?`
		args = append(args, ownerID)
	}
	if lock {
		query += ` FOR UPDATE`
	}
	a, err := scanAftersale(q.QueryRowContext(ctx, query, args...).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errs.NotFound
	}
	if err != nil {
		return nil, fmt.Errorf("aftersale: 查询售后单 %s: %w", asNo, err)
	}
	return a, nil
}

// detail 读取售后单与协商记录（按时间正序）。
func (s *Service) detail(ctx context.Context, asNo, owner string, ownerID int64) (*aftersale.Aftersale, error) {
	a, err := load(ctx, s.db, asNo, owner, ownerID, false)
	if err != nil {
		return nil, err
	}
	if err := readAftersaleLogs(ctx, s.db, a); err != nil {
		return nil, err
	}
	return a, nil
}

func readAftersaleLogs(ctx context.Context, q store.Querier, a *aftersale.Aftersale) error {
	asNo := a.AsNo
	rows, err := q.QueryContext(ctx, `SELECT from_status, to_status, actor, action, reason, created_at FROM aftersale_log WHERE as_no=? ORDER BY id`, asNo)
	if err != nil {
		return fmt.Errorf("aftersale: 查询协商记录 %s: %w", asNo, err)
	}
	defer rows.Close()
	for rows.Next() {
		var l aftersale.AftersaleLog
		var at time.Time
		if err := rows.Scan(&l.FromStatus, &l.ToStatus, &l.Actor, &l.Action, &l.Note, &at); err != nil {
			return err
		}
		l.AtMs = at.UnixMilli()
		a.Logs = append(a.Logs, &l)
	}
	return rows.Err()
}

func (s *Service) list(ctx context.Context, query string, args ...any) ([]*aftersale.Aftersale, error) {
	return listAftersales(ctx, s.db, query, args...)
}

func listAftersales(ctx context.Context, db store.Querier, query string, args ...any) ([]*aftersale.Aftersale, error) {
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("aftersale: 查询售后列表: %w", err)
	}
	defer rows.Close()
	items := []*aftersale.Aftersale{}
	for rows.Next() {
		a, err := scanAftersale(rows.Scan)
		if err != nil {
			return nil, err
		}
		items = append(items, a)
	}
	return items, rows.Err()
}

// CheckLegacyData 在服务启动时执行：迁移 0003 之前（486a1ae 版本）创建的售后单没有 trade_no、订单行快照为空，
// 其 Saga 只有两步且 refund_buyer 语义不同，不能由当前代码续跑。仍可能推进的这类单据（进行中，或被拒后可申请介入）
// 存在时返回错误，进程拒绝启动；需先按改动记录“启用与回滚”回填 trade_no / line_snapshot 并重建 Saga 步骤。
func (s *Service) CheckLegacyData(ctx context.Context) error {
	rows, err := s.db.QueryContext(ctx, `SELECT as_no FROM aftersale WHERE trade_no='' AND status NOT IN (?,?) ORDER BY created_at`, stClosed, stCancelled)
	if err != nil {
		return fmt.Errorf("aftersale: 检查存量售后单: %w", err)
	}
	defer rows.Close()
	var legacy []string
	for rows.Next() {
		var asNo string
		if err := rows.Scan(&asNo); err != nil {
			return err
		}
		legacy = append(legacy, asNo)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(legacy) > 0 {
		return fmt.Errorf("aftersale: %d 张涉及退款或仍可推进的售后单缺 trade_no（迁移 0003 之前的数据，如 %s），已退款单请通过平台迁移 0013 核对原订单并回填累计，仍可推进的旧单请修复行快照与 Saga 后再启动",
			len(legacy), strings.Join(legacy[:min(len(legacy), 5)], ", "))
	}
	return nil
}

func (s *Service) GetForBuyer(ctx context.Context, req *aftersale.BuyerReq) (*aftersale.Aftersale, error) {
	return s.detail(ctx, req.GetAsNo(), "buyer_id", req.GetBuyerId())
}

func (s *Service) GetForShop(ctx context.Context, req *aftersale.ShopReq) (*aftersale.Aftersale, error) {
	return s.detail(ctx, req.GetAsNo(), "shop_id", req.GetShopId())
}

// Create 创建售后单：金额不超过网关按资格算出的上限；同一订单行同时只有一张进行中的售后单（active_slot 区分历史）。
func (s *Service) Create(ctx context.Context, req *aftersale.CreateReq) (*aftersale.Aftersale, error) {
	a, _, err := s.create(ctx, req, nil)
	return a, err
}

func (s *Service) create(ctx context.Context, req *aftersale.CreateReq, agent *aftersale.AgentApplyReq) (*aftersale.Aftersale, bool, error) {
	line := req.GetLine()
	if req.GetOrderNo() == "" || req.GetTradeNo() == "" || req.GetOrderItemId() <= 0 || req.GetBuyerId() <= 0 || req.GetShopId() <= 0 || line == nil {
		return nil, true, errs.Invalid("售后参数不合法")
	}
	deadline := req.GetApplyDeadlineAtMs()
	if deadline <= 0 {
		return nil, true, errs.InvalidField("apply_deadline_at_ms", "需要订单售后申请截止时间")
	}
	if req.GetType() != typeRefundOnly && req.GetType() != typeReturn {
		return nil, true, errs.InvalidField("type", "请选择售后类型")
	}
	if req.GetReason() == "" || utf8.RuneCountInString(req.GetReason()) > 100 {
		return nil, true, errs.InvalidField("reason", "请选择原因")
	}
	if utf8.RuneCountInString(req.GetDescription()) > 500 {
		return nil, true, errs.InvalidField("description", "说明不能超过 500 字")
	}
	if req.GetQuantity() <= 0 {
		return nil, true, errs.InvalidField("quantity", "数量不合法")
	}
	if req.GetQuantity() > line.GetQuantity() {
		return nil, true, errs.Business("QUANTITY_EXCEEDED", fmt.Sprintf("最多可退 %d 件", line.GetQuantity()))
	}
	if req.GetAmountCents() <= 0 || req.GetAmountCents() > req.GetMaxAmountCents() {
		return nil, true, amountExceeded(req.GetMaxAmountCents())
	}
	snapshot, err := json.Marshal(line)
	if err != nil {
		return nil, true, err
	}
	id, err := s.ids.Next()
	if err != nil {
		return nil, true, err
	}
	now := time.Now().UTC().Truncate(time.Millisecond)
	a := &aftersale.Aftersale{
		AsNo: idgen.BizNo('A', id, idgen.Gene(req.GetBuyerId())), OrderNo: req.GetOrderNo(), TradeNo: req.GetTradeNo(), OrderItemId: req.GetOrderItemId(),
		BuyerId: req.GetBuyerId(), ShopId: req.GetShopId(), Type: req.GetType(), Status: stRequested, Reason: req.GetReason(),
		Description: req.GetDescription(), Quantity: req.GetQuantity(), AmountCents: req.GetAmountCents(),
		DeadlineAtMs: now.Add(merchantHandle).UnixMilli(), CreatedAtMs: now.UnixMilli(), Line: line, ShopName: req.GetShopName(),
	}
	action, note := "申请仅退款", a.Reason
	if a.Type == typeReturn {
		action = "申请退货退款"
	}
	if a.Description != "" {
		note += "：" + a.Description
	}
	// 助手申请持本地事务再次查订单；保留一半连接供订单侧售后查询使用。
	if agent != nil {
		if err := s.crossService.Acquire(ctx, 1); err != nil {
			return nil, true, err
		}
		defer s.crossService.Release(1)
	}
	noCommit, err := store.TxWithRollback(ctx, s.db, func(tx *sql.Tx) error {
		slot, active, refunded, err := lockItem(ctx, tx, a.OrderItemId, "")
		if err != nil {
			return err
		}
		if active {
			return errExists
		}
		if a.Type == typeReturn {
			var received int32
			if err := tx.QueryRowContext(ctx, `SELECT COALESCE(SUM(quantity),0) FROM aftersale WHERE order_item_id=? AND return_restock IS NOT NULL`, a.OrderItemId).Scan(&received); err != nil {
				return err
			}
			if a.Quantity > line.Quantity-received {
				return errs.Business("QUANTITY_EXCEEDED", "申请数量超过剩余可退数量")
			}
		}
		if agent != nil {
			latest := ""
			if slot > 1 {
				if err := tx.QueryRowContext(ctx, `SELECT as_no FROM aftersale WHERE order_item_id=? AND active_slot=?`, a.OrderItemId, slot-1).Scan(&latest); err != nil {
					return err
				}
			}
			if refunded != agent.GetExpectedRefundedCents() || latest != agent.GetExpectedLatestNo() {
				return errs.VersionMismatch
			}
			// 取得本地售后锁以后重新读取订单权威事实，避免排队期间沿用失效预览。
			if err := s.verifyAgentOrder(ctx, req, agent.GetExpectedOrderStatus()); err != nil {
				return err
			}
		}
		// 订单侧的已退金额由事件异步累加，网关算出的上限可能还没扣掉刚退完的售后单，这里按本服务的退款记录再收紧一次。
		if limit := line.GetPayCents() - refunded; a.AmountCents > limit {
			return amountExceeded(max(limit, 0))
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO aftersale
(as_no, order_no, trade_no, order_item_id, buyer_id, shop_id, shop_name, line_snapshot, type, status, reason, description, quantity, amount_cents,
active_slot, deadline_at, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, UTC_TIMESTAMP(3))`,
			a.AsNo, a.OrderNo, a.TradeNo, a.OrderItemId, a.BuyerId, a.ShopId, req.GetShopName(), snapshot, a.Type, a.Status, a.Reason, a.Description,
			a.Quantity, a.AmountCents, slot, time.UnixMilli(a.DeadlineAtMs).UTC(), now); err != nil {
			return err
		}
		// INSERT 可能等待结算持有的索引范围锁，取得写锁后才判断是否仍在申请期。
		var checkedAt time.Time
		if err := tx.QueryRowContext(ctx, `SELECT UTC_TIMESTAMP(6)`).Scan(&checkedAt); err != nil {
			return err
		}
		if checkedAt.After(time.UnixMilli(deadline)) {
			return errs.Business("AFTERSALE_NOT_ALLOWED", "售后申请已超过截止时间")
		}
		if err := s.appendLog(ctx, tx, a.AsNo, "", stRequested, "buyer", action, note); err != nil {
			return err
		}
		if err := s.emit(ctx, tx, a, "opened"); err != nil {
			return err
		}
		if agent != nil {
			if _, err := tx.ExecContext(ctx, `INSERT INTO aftersale_agent_receipt(buyer_id,proposal_id,fingerprint,status,as_no) VALUES (?,?,?,'executed',?)`, a.BuyerId, agent.GetRef().GetProposalId(), agent.GetFingerprint(), a.AsNo); err != nil {
				return err
			}
		}
		return readAftersaleLogs(ctx, tx, a)
	})
	// 并发同订单行申请撞 uk_item_active：与顺序检查返回相同的业务错误。
	if store.IsDuplicate(err) {
		return nil, noCommit, errExists
	}
	if err != nil {
		return nil, noCommit, err
	}
	return a, false, nil
}

// lockItem 锁住订单行的全部售后单（FOR UPDATE），与同订单行的创建、申请介入串行；返回下一个 active_slot、
// except 之外是否还有进行中的售后单，以及本服务已退款的金额合计。调用方必须先调用它再锁单张售后单，保持加锁顺序一致。
func lockItem(ctx context.Context, tx *sql.Tx, item int64, except string) (slot int, active bool, refunded int64, err error) {
	rows, err := tx.QueryContext(ctx, `SELECT as_no, status, active_slot, amount_cents-shipping_refund_cents FROM aftersale WHERE order_item_id=? FOR UPDATE`, item)
	if err != nil {
		return 0, false, 0, err
	}
	slot = 1
	for rows.Next() {
		var asNo, status string
		var used int
		var amount int64
		if err := rows.Scan(&asNo, &status, &used, &amount); err != nil {
			return 0, false, 0, errors.Join(err, rows.Close())
		}
		slot = max(slot, used+1)
		active = active || (asNo != except && !slices.Contains(terminal, any(status)))
		if status == stRefunded {
			refunded += amount
		}
	}
	return slot, active, refunded, errors.Join(rows.Err(), rows.Close())
}

func (s *Service) appendLog(ctx context.Context, q store.Querier, asNo, from, to, actor, action, note string) error {
	id, err := s.ids.Next()
	if err != nil {
		return err
	}
	_, err = q.ExecContext(ctx, `INSERT INTO aftersale_log (id, as_no, from_status, to_status, actor, action, reason, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, UTC_TIMESTAMP(3))`, id, asNo, from, to, actor, action, note)
	return err
}

// emit 在状态迁移的事务内写 vc_aftersale 事件（分区键 order_no）。同一售后单的事件在其行锁内写入，按迁移顺序投递；
// 不同售后单的事件对订单侧是可交换的计数增减，不要求相互顺序。
func (s *Service) emit(ctx context.Context, tx *sql.Tx, a *aftersale.Aftersale, tag string) error {
	data := map[string]any{
		"as_no": a.AsNo, "order_no": a.OrderNo, "order_item_id": strconv.FormatInt(a.OrderItemId, 10),
		"shop_id": strconv.FormatInt(a.ShopId, 10), "buyer_id": strconv.FormatInt(a.BuyerId, 10),
		"type": a.Type, "status": a.Status, "amount_cents": a.AmountCents,
	}
	if tag == "refunded" {
		data["amount_cents"] = a.AmountCents - a.GetShippingRefundCents() // 订单按商品行累计
		data["shipping_refund_cents"] = a.GetShippingRefundCents()
		// 与单张售后完成同事务累加，交易行锁串行化不同店铺单的并发退款。
		if _, err := tx.ExecContext(ctx, `INSERT INTO trade_refund_total(trade_no,refunded_cents) VALUES (?,?) ON DUPLICATE KEY UPDATE refunded_cents=refunded_cents+?`, a.TradeNo, a.AmountCents, a.AmountCents); err != nil {
			return err
		}
		var total int64
		if err := tx.QueryRowContext(ctx, `SELECT refunded_cents FROM trade_refund_total WHERE trade_no=?`, a.TradeNo).Scan(&total); err != nil {
			return err
		}
		if _, err := s.events.Add(ctx, tx, outbox.Event{Topic: "vc_aftersale", Tag: "refund_total", Type: "aftersale.refund_total", ShardingKey: a.TradeNo, Data: map[string]any{"trade_no": a.TradeNo, "buyer_id": strconv.FormatInt(a.BuyerId, 10), "refunded_cents": total}}); err != nil {
			return err
		}
	}
	if tag == "return_received" {
		data["trade_no"] = a.TradeNo
		data["sku_id"] = strconv.FormatInt(a.Line.SkuId, 10)
		data["quantity"] = a.Quantity
	}
	if tag == "opened" {
		// 智能体的售后超时提醒按商家处理截止时间排期。
		data["merchant_deadline"] = time.UnixMilli(a.DeadlineAtMs).UTC()
	}
	_, err := s.events.Add(ctx, tx, outbox.Event{Topic: "vc_aftersale", Tag: tag, Type: "aftersale." + tag, ShardingKey: a.OrderNo, Data: data})
	return err
}

// change 描述一次状态迁移：set/args 是同时更新的列（以逗号开头），tag 非空时同事务写事件，
// also 在行锁内、迁移前执行附加校验或语句。
type change struct {
	from   []string
	to     string
	actor  string
	action string
	note   string
	set    string
	args   []any
	tag    string
	also   func(tx *sql.Tx, a *aftersale.Aftersale) error
}

// move 在一个事务内迁移售后单并返回最新详情。
func (s *Service) move(ctx context.Context, asNo, owner string, ownerID int64, c change) (*aftersale.Aftersale, error) {
	if err := store.Tx(ctx, s.db, func(tx *sql.Tx) error { return s.moveTx(ctx, tx, asNo, owner, ownerID, c) }); err != nil {
		return nil, err
	}
	return s.detail(ctx, asNo, "", 0)
}

// moveTx 锁住售后单、校验归属与状态后迁移：已处于目标状态幂等返回；不在允许的来源状态返回冲突。
func (s *Service) moveTx(ctx context.Context, tx *sql.Tx, asNo, owner string, ownerID int64, c change) error {
	a, err := load(ctx, tx, asNo, owner, ownerID, true)
	if err != nil {
		return err
	}
	if a.Status == c.to {
		return nil
	}
	if !slices.Contains(c.from, a.Status) {
		return errs.Conflict(a.Status)
	}
	if c.also != nil {
		if err := c.also(tx, a); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE aftersale SET status=?, updated_at=UTC_TIMESTAMP(3)`+c.set+` WHERE as_no=?`,
		slices.Concat([]any{c.to}, c.args, []any{asNo})...); err != nil {
		return err
	}
	if err := s.appendLog(ctx, tx, asNo, a.Status, c.to, c.actor, c.action, c.note); err != nil {
		return err
	}
	if c.tag == "" {
		return nil
	}
	a.Status = c.to
	return s.emit(ctx, tx, a, c.tag)
}

// Approve 商家同意：仅退款同意即进入退款 Saga；退货退款记录退货地址快照，买家 7 天内寄回。
func (s *Service) Approve(ctx context.Context, req *aftersale.ShopReq) (*aftersale.Aftersale, error) {
	a, err := load(ctx, s.db, req.GetAsNo(), "shop_id", req.GetShopId(), false)
	if err != nil {
		return nil, err
	}
	if a.Type == typeReturn {
		address := strings.TrimSpace(req.GetReturnAddress())
		if address == "" || utf8.RuneCountInString(address) > 255 {
			return nil, errs.InvalidField("return_address", "请选择退货地址")
		}
		return s.move(ctx, a.AsNo, "shop_id", req.GetShopId(), change{from: []string{stRequested}, to: stReturning, actor: "merchant",
			action: "商家同意退货", note: address, set: `, return_address=?, deadline_at=?`, args: []any{address, time.Now().UTC().Add(returnWindow)}, tag: "approved"})
	}
	return s.startRefund(ctx, a.AsNo, "shop_id", req.GetShopId(), change{from: []string{stRequested}, to: stApproved, actor: "merchant",
		action: "商家同意退款", note: req.GetReason(), tag: "approved"})
}

// Reject 商家拒绝申请或拒收退货，必填理由；售后结束，买家可申请平台介入。
func (s *Service) Reject(ctx context.Context, req *aftersale.ShopReq) (*aftersale.Aftersale, error) {
	reason := strings.TrimSpace(req.GetReason())
	if reason == "" || utf8.RuneCountInString(reason) > 300 {
		return nil, errs.InvalidField("reason", "拒绝必须填写理由")
	}
	return s.move(ctx, req.GetAsNo(), "shop_id", req.GetShopId(), change{from: []string{stRequested, stReturned}, to: stRejected, actor: "merchant",
		action: "商家拒绝", note: reason, tag: "closed"})
}

// ConfirmReturn 商家确认收到退货后进入退款 Saga。
func (s *Service) ConfirmReturn(ctx context.Context, req *aftersale.ShopReq) (*aftersale.Aftersale, error) {
	return s.confirmReturn(ctx, req.GetAsNo(), "shop_id", req.GetShopId(), "merchant", "确认收到退货", req.Restock == nil || *req.Restock)
}

// SubmitReturn 绑定退货运单，已有签收回执时才启动确认期限。
func (s *Service) SubmitReturn(ctx context.Context, req *aftersale.ReturnShipmentReq) (*aftersale.Aftersale, error) {
	carrier := strings.TrimSpace(req.GetCarrier())
	if carrier == "" || utf8.RuneCountInString(carrier) > 32 || !waybillPattern.MatchString(req.GetWaybillNo()) {
		return nil, errs.Invalid("请选择快递公司并填写 8–20 位运单号").With("fields", map[string]string{"waybill_no": "格式不正确"})
	}
	err := store.Tx(ctx, s.db, func(tx *sql.Tx) error {
		a, err := load(ctx, tx, req.AsNo, "buyer_id", req.BuyerId, true)
		if err != nil {
			return err
		}
		if a.ReturnWaybillNo != nil {
			if a.GetReturnCarrier() != carrier || a.GetReturnWaybillNo() != req.WaybillNo {
				return errs.IdempotencyReused
			}
			return nil
		}
		if a.Status != stReturning {
			return errs.Conflict(a.Status)
		}
		if time.Now().UnixMilli() > a.DeadlineAtMs {
			return errs.Conflict("寄回期限已过")
		}
		// 买家自报运单只绑定自己这张售后单，不能抢占承运商尚未签名的运单。
		var signedCarrier, signedBill string
		var at time.Time
		var deadline *time.Time
		err = tx.QueryRowContext(ctx, `SELECT carrier,waybill_no,delivered_at FROM return_delivery WHERE as_no=?`, a.AsNo).Scan(&signedCarrier, &signedBill, &at)
		if err == nil {
			if carrier != signedCarrier || req.WaybillNo != signedBill {
				return errs.IdempotencyReused
			}
			deadline = new(at.Add(returnWindow))
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		return s.moveTx(ctx, tx, a.AsNo, "buyer_id", req.BuyerId, change{from: []string{stReturning}, to: stReturned, actor: "buyer", action: "买家已寄回", note: carrier + " " + req.WaybillNo, set: `, return_carrier=?, return_waybill_no=?, deadline_at=?`, args: []any{carrier, req.WaybillNo, deadline}})
	})
	if err != nil {
		return nil, err
	}
	return s.detail(ctx, req.AsNo, "buyer_id", req.BuyerId)
}

// Cancel 买家在退款开始前撤销：仅退款同意即开始退款，因此只能在申请中撤销；退货退款寄回前都可撤销。
func (s *Service) Cancel(ctx context.Context, req *aftersale.BuyerReq) (*aftersale.Aftersale, error) {
	return s.move(ctx, req.GetAsNo(), "buyer_id", req.GetBuyerId(), change{from: []string{stRequested, stReturning}, to: stCancelled, actor: "buyer",
		action: "买家撤销申请", note: req.GetNote(), tag: "closed"})
}

// Escalate 商家拒绝后买家申请平台介入，售后重新进行中。与 Create 相同：先锁住该订单行的全部售后单，
// 已有另一张进行中的售后单时拒绝，并按“快照实付 − 本服务已退款合计”复核金额（拒绝后可能有别的售后单退款完成）。
func (s *Service) Escalate(ctx context.Context, req *aftersale.BuyerReq) (*aftersale.Aftersale, error) {
	note := strings.TrimSpace(req.GetNote())
	if note == "" || utf8.RuneCountInString(note) > 500 {
		return nil, errs.Invalid("请说明申请平台介入的理由（500 字以内）").With("fields", map[string]string{"note": "必填"})
	}
	// 订单行不可变：先不加锁读出用于锁定订单行，归属不符在这里返回 NotFound。
	cur, err := load(ctx, s.db, req.GetAsNo(), "buyer_id", req.GetBuyerId(), false)
	if err != nil {
		return nil, err
	}
	err = store.Tx(ctx, s.db, func(tx *sql.Tx) error {
		_, active, refunded, err := lockItem(ctx, tx, cur.OrderItemId, cur.AsNo)
		if err != nil {
			return err
		}
		return s.moveTx(ctx, tx, cur.AsNo, "buyer_id", req.GetBuyerId(), change{from: []string{stRejected}, to: stEscalated, actor: "buyer",
			action: "申请平台介入", note: note, tag: "opened", also: func(_ *sql.Tx, a *aftersale.Aftersale) error {
				if active {
					return errExists
				}
				if limit := a.Line.GetPayCents() - refunded; a.AmountCents > limit {
					return amountExceeded(max(limit, 0))
				}
				return nil
			}})
	})
	if err != nil {
		return nil, err
	}
	return s.detail(ctx, cur.AsNo, "", 0)
}

// Close 平台关闭申请中、介入中或已裁决的售后单。
func (s *Service) Close(ctx context.Context, req *aftersale.SystemReq) (*aftersale.Aftersale, error) {
	return s.move(ctx, req.GetAsNo(), "", 0, change{from: []string{stRequested, stEscalated, stRuled}, to: stClosed, actor: "platform",
		action: "平台关闭售后", note: req.GetReason(), tag: "closed"})
}

// ResumeRefund 人工重放未完成的退款 Saga（幂等，从断点续跑，不受退避时间限制；已转人工的 Saga 重新开始计数）；
// 只有退款中的单据会触发资金步骤。
func (s *Service) ResumeRefund(ctx context.Context, req *aftersale.SystemReq) (*aftersale.Empty, error) {
	a, err := load(ctx, s.db, req.GetAsNo(), "", 0, false)
	if err != nil {
		return nil, err
	}
	switch a.Status {
	case stRefunded:
		return &aftersale.Empty{}, nil
	case stApproved, stRefunding:
	default:
		return nil, errs.Conflict(a.Status)
	}
	if err := s.beginRefund(ctx, a.AsNo, true); err != nil {
		return nil, err
	}
	return &aftersale.Empty{}, nil
}

// startRefund 迁移售后单（同意或确认收货）并在同一事务进入退款中、创建 Saga，提交后执行 Saga。
// 状态已提交后 Saga 失败不再返回给调用方（商家看到的是已同意，网关幂等层也不会缓存失败）：错误记入错误日志，
// Saga 按退避由定时任务续跑；接口返回当前详情（refunding）。重复请求（Saga 已存在）只返回详情，不绕过退避或人工状态重跑。
func (s *Service) startRefund(ctx context.Context, asNo, owner string, ownerID int64, c change) (*aftersale.Aftersale, error) {
	var a *aftersale.Aftersale
	var sagaID int64
	var created bool
	err := store.Tx(ctx, s.db, func(tx *sql.Tx) error {
		if err := s.moveTx(ctx, tx, asNo, owner, ownerID, c); err != nil {
			return err
		}
		var err error
		if a, err = s.lockRefunding(ctx, tx, asNo); err != nil {
			return err
		}
		sagaID, _, created, err = s.ensureSaga(ctx, tx, a)
		return err
	})
	if err != nil {
		return nil, err
	}
	if !created {
		return s.detail(ctx, asNo, "", 0)
	}
	if err := s.runSaga(ctx, a, sagaID); err != nil {
		s.log.ErrorContext(ctx, "售后状态已提交，退款 Saga 未完成，交由定时任务续跑", "as_no", asNo, "err", err)
	}
	return s.detail(ctx, asNo, "", 0)
}

// beginRefund 续跑退款 Saga，失败原样返回。manual 为人工续跑（ResumeRefund）：已转人工（failed）的 Saga
// 重新置为 running 并清零失败次数；定时任务遇到 failed 返回冲突（扫描后被另一执行者转人工），不自动重启。
func (s *Service) beginRefund(ctx context.Context, asNo string, manual bool) error {
	var a *aftersale.Aftersale
	var sagaID int64
	err := store.Tx(ctx, s.db, func(tx *sql.Tx) error {
		var err error
		if a, err = s.lockRefunding(ctx, tx, asNo); err != nil {
			return err
		}
		var status string
		if sagaID, status, _, err = s.ensureSaga(ctx, tx, a); err != nil || status != "failed" {
			return err
		}
		if !manual {
			return errs.Conflict(status)
		}
		_, err = tx.ExecContext(ctx, `UPDATE refund_saga SET status='running', attempts=0, next_retry_at=DATE_ADD(UTC_TIMESTAMP(3), INTERVAL ? SECOND),
updated_at=UTC_TIMESTAMP(3) WHERE id=?`, int(sagaRetryBase/time.Second), sagaID)
		return err
	})
	if err != nil {
		return err
	}
	return s.runSaga(ctx, a, sagaID)
}

// lockRefunding 锁住售后单并确认处于退款阶段：approved 补做 → refunding。
func (s *Service) lockRefunding(ctx context.Context, tx *sql.Tx, asNo string) (*aftersale.Aftersale, error) {
	a, err := load(ctx, tx, asNo, "", 0, true)
	if err != nil {
		return nil, err
	}
	switch a.Status {
	case stApproved:
		if _, err := tx.ExecContext(ctx, `UPDATE aftersale SET status=?, updated_at=UTC_TIMESTAMP(3) WHERE as_no=?`, stRefunding, asNo); err != nil {
			return nil, err
		}
		if err := s.appendLog(ctx, tx, asNo, stApproved, stRefunding, "system", "开始退款", ""); err != nil {
			return nil, err
		}
	case stRefunding, stRefunded:
	default:
		return nil, errs.Conflict(a.Status)
	}
	return a, nil
}

// ensureSaga 返回售后单的退款 Saga 及其状态，不存在则创建（created）：进程在执行中崩溃时，定时任务 1 分钟后续跑。
func (s *Service) ensureSaga(ctx context.Context, tx *sql.Tx, a *aftersale.Aftersale) (sagaID int64, status string, created bool, err error) {
	asNo := a.AsNo
	err = tx.QueryRowContext(ctx, `SELECT id, status FROM refund_saga WHERE as_no=? FOR UPDATE`, asNo).Scan(&sagaID, &status)
	if !errors.Is(err, sql.ErrNoRows) {
		return sagaID, status, false, err
	}
	if err := s.allocateShipping(ctx, tx, a); err != nil {
		return 0, "", false, err
	}
	if sagaID, err = s.ids.Next(); err != nil {
		return 0, "", false, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO refund_saga (id, as_no, status, current_step, next_retry_at, created_at, updated_at)
VALUES (?, ?, 'running', 0, DATE_ADD(UTC_TIMESTAMP(3), INTERVAL ? SECOND), UTC_TIMESTAMP(3), UTC_TIMESTAMP(3))`, sagaID, asNo, int(sagaRetryBase/time.Second)); err != nil {
		return 0, "", false, err
	}
	for step, name := range refundSteps {
		id, err := s.ids.Next()
		if err != nil {
			return 0, "", false, err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO refund_saga_step (id, saga_id, step_no, name, status, updated_at)
VALUES (?, ?, ?, ?, 'pending', UTC_TIMESTAMP(3))`, id, sagaID, step, name); err != nil {
			return 0, "", false, err
		}
	}
	return sagaID, "running", true, nil
}

// recordFailure 落定执行失败的步骤：步骤置 failed；Saga 连续失败次数 +1，按次数指数退避排下一次续跑。
// 达到上限置 failed（不再自动续跑）并记错误日志告警，转人工处理；处理后用 ResumeRefund 重新续跑。
func (s *Service) recordFailure(ctx context.Context, asNo string, sagaID int64, step int, execErr error) error {
	limit := sagaMaxAttempts
	if e, ok := errs.As(execErr); ok && e.Status < http.StatusInternalServerError && !e.Retryable {
		limit = sagaMaxBusinessAttempts
	}
	// 下游错误文本长度不受控，截断到列宽。
	cause := []rune(execErr.Error())
	cause = cause[:min(len(cause), lastErrorLen)]
	var attempts int
	err := store.Tx(ctx, s.db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE refund_saga_step SET status='failed', attempts=attempts+1, updated_at=UTC_TIMESTAMP(3) WHERE saga_id=? AND step_no=?`,
			sagaID, step); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT attempts FROM refund_saga WHERE id=? FOR UPDATE`, sagaID).Scan(&attempts); err != nil {
			return err
		}
		attempts++
		if attempts >= limit {
			_, err := tx.ExecContext(ctx, `UPDATE refund_saga SET status='failed', attempts=?, next_retry_at=NULL, last_error=?, current_step=?, updated_at=UTC_TIMESTAMP(3) WHERE id=?`,
				attempts, string(cause), step, sagaID)
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE refund_saga SET attempts=?, next_retry_at=DATE_ADD(UTC_TIMESTAMP(3), INTERVAL ? SECOND), last_error=?, current_step=?,
updated_at=UTC_TIMESTAMP(3) WHERE id=?`, attempts, int(retryDelay(attempts)/time.Second), string(cause), step, sagaID)
		return err
	})
	if err != nil {
		return fmt.Errorf("aftersale: 记录 Saga 失败 %s: %w", asNo, err)
	}
	if attempts >= limit {
		s.log.ErrorContext(ctx, "退款 Saga 重试达到上限，已置 failed，需人工处理", "as_no", asNo, "step", refundSteps[step], "attempts", attempts, "err", execErr)
	}
	return nil
}

// runSaga 向前执行各步骤：一旦开始退款不再回滚，失败只重试（向前恢复），步骤互斥且可从断点续跑。
func (s *Service) runSaga(ctx context.Context, a *aftersale.Aftersale, sagaID int64) error {
	asNo := a.AsNo
	if a.GetShippingRefundCents() > 0 {
		// 最后一张已分配到运费的售后等待同店铺单前序退款成功，再调用资金服务。
		var pending bool
		if err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM aftersale a JOIN refund_saga r ON r.as_no=a.as_no WHERE a.order_no=? AND a.as_no<>? AND a.status<>'refunded')`, a.OrderNo, a.AsNo).Scan(&pending); err != nil {
			return err
		}
		if pending {
			_, err := s.db.ExecContext(ctx, `UPDATE refund_saga SET next_retry_at=UTC_TIMESTAMP(3)+INTERVAL 1 MINUTE WHERE id=? AND status='running'`, sagaID)
			return err
		}
	}
	for step, name := range refundSteps {
		// 事务内领取：pending → running；running/failed 且租约过期才重放（进程崩溃遗留的 intent）。
		// 活跃租约由另一执行者持有，等其落定而非重复调用。
		var claimed bool
		err := store.Tx(ctx, s.db, func(tx *sql.Tx) error {
			var status string
			var leaseUntil sql.NullTime
			if err := tx.QueryRowContext(ctx, `SELECT status, lease_until FROM refund_saga_step WHERE saga_id=? AND step_no=? FOR UPDATE`, sagaID, step).Scan(&status, &leaseUntil); err != nil {
				return err
			}
			if status == "done" {
				return nil
			}
			if status == "running" && leaseUntil.Valid && leaseUntil.Time.After(time.Now().UTC()) {
				return nil
			}
			if status != "pending" && status != "running" && status != "failed" {
				return fmt.Errorf("aftersale: 未知 Saga 步骤状态 %q", status)
			}
			claimed = true
			_, err := tx.ExecContext(ctx, `UPDATE refund_saga_step SET status='running', lease_until=DATE_ADD(UTC_TIMESTAMP(3), INTERVAL ? SECOND), updated_at=UTC_TIMESTAMP(3) WHERE saga_id=? AND step_no=?`, int(stepLease/time.Second), sagaID, step)
			return err
		})
		if err != nil {
			return err
		}
		if !claimed {
			// 步骤已完成或被另一执行者领取：等其落定后按结果返回，避免抢跑后续步骤。
			var status string
			deadline := time.Now().Add(stepLease + 5*time.Second)
			for {
				if err := s.db.QueryRowContext(ctx, `SELECT status FROM refund_saga_step WHERE saga_id=? AND step_no=?`, sagaID, step).Scan(&status); err != nil {
					return err
				}
				if status != "running" || time.Now().After(deadline) {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
			if status != "done" {
				return fmt.Errorf("aftersale: Saga 步骤 %s 由并发执行者处理后为 %s", name, status)
			}
			continue
		}
		var execErr error
		switch name {
		case "freeze_merchant":
			execErr = s.refunder.FreezeMerchant(ctx, a)
		case "refund_buyer":
			execErr = s.refunder.RefundBuyer(ctx, a)
		case "post_refund_ledger":
			execErr = s.refunder.PostRefund(ctx, a)
		}
		if execErr != nil {
			return errors.Join(fmt.Errorf("aftersale: Saga 步骤 %s 失败: %w", name, execErr), s.recordFailure(ctx, asNo, sagaID, step, execErr))
		}
		if err := store.Tx(ctx, s.db, func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(ctx, `UPDATE refund_saga_step SET status='done', attempts=attempts+1, updated_at=UTC_TIMESTAMP(3) WHERE saga_id=? AND step_no=?`,
				sagaID, step); err != nil {
				return err
			}
			// 有进展即清零连续失败次数；current_step 指向下一步，运营据此查看卡在哪一步。
			_, err := tx.ExecContext(ctx, `UPDATE refund_saga SET current_step=?, attempts=0, updated_at=UTC_TIMESTAMP(3) WHERE id=?`, step+1, sagaID)
			return err
		}); err != nil {
			return err
		}
	}
	// 全部完成：refunding → refunded，Saga 置 done，同事务发 aftersale.refunded（已 refunded 幂等）。
	_, err := s.move(ctx, asNo, "", 0, change{from: []string{stRefunding}, to: stRefunded, actor: "system", action: "退款成功",
		note: fmt.Sprintf("¥%d.%02d 已原路退回", a.AmountCents/100, a.AmountCents%100), tag: "refunded",
		also: func(tx *sql.Tx, _ *aftersale.Aftersale) error {
			_, err := tx.ExecContext(ctx, `UPDATE refund_saga SET status='done', current_step=?, next_retry_at=NULL, updated_at=UTC_TIMESTAMP(3) WHERE id=?`, len(refundSteps), sagaID)
			return err
		}})
	return err
}
