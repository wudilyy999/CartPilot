// Package service 实现 inventory 服务（docs/platform/08 §2.3）：
// 预占按 sku_id 升序加行锁、条件更新防超卖；确认/释放条件更新幂等；过期预占由扫描兜底。
package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"time"

	"github.com/redis/go-redis/v9"

	inventory "github.com/Zesadv7/voyacart-agent/api/gen/inventory"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/idgen"
	"github.com/Zesadv7/voyacart-agent/pkg/outbox"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
)

const (
	statusReserved  = 1
	statusConfirmed = 2
	statusReleased  = 3
)

var reservationStatus = map[int]string{statusReserved: "reserved", statusConfirmed: "confirmed", statusReleased: "released"}

// OrderState 是兜底扫描时订单service 的三态：已支付 / 已关闭或不存在 / 仍待支付。
type OrderState int

const (
	OrderPaid OrderState = iota
	OrderClosed
	OrderPending
)

// Service 持有库存服务依赖。
type Service struct {
	db         *sql.DB
	rdb        redis.Cmdable
	prefix     string
	ids        *idgen.Generator
	log        *slog.Logger
	orderState func(ctx context.Context, tradeNo string) (OrderState, error)
	events     *outbox.Writer // vc_stock 事件（docs/platform/10 §1）
	// 高频预占/流水 SQL 在连接池中复用已准备的语句。
	lookupReservation  *sql.Stmt
	insertReservation  *sql.Stmt
	reserveStock       *sql.Stmt
	reserveFlashStock  *sql.Stmt
	insertLedger       *sql.Stmt
	selectStockSignals *sql.Stmt
}

func New(ctx context.Context, db *sql.DB, rdb redis.Cmdable, prefix string, ids *idgen.Generator, log *slog.Logger, orderState func(context.Context, string) (OrderState, error)) (*Service, error) {
	s := &Service{db: db, rdb: rdb, prefix: prefix, ids: ids, log: log, orderState: orderState, events: outbox.NewWriter(ids, "inventory")}
	for _, q := range []struct {
		dst **sql.Stmt
		sql string
	}{
		{&s.lookupReservation, `SELECT sku_id, quantity, status, act_sku_id FROM stock_reservation WHERE trade_no=?`},
		{&s.insertReservation, `INSERT INTO stock_reservation (trade_no, sku_id, quantity, status, expires_at, created_at, act_sku_id)
VALUES (?, ?, ?, ?, ?, UTC_TIMESTAMP(3), ?)`},
		{&s.reserveStock, `UPDATE sku_stock SET available=available-?, reserved=reserved+?, version=version+1
WHERE sku_id=? AND available>=?`},
		{&s.reserveFlashStock, `UPDATE flash_stock SET reserved=reserved+? WHERE act_sku_id=? AND sku_id=? AND NOT closed AND reserved+sold+?<=total`},
		{&s.insertLedger, `INSERT INTO stock_ledger (id, sku_id, biz_type, biz_no, delta_available, delta_reserved, delta_sold, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, UTC_TIMESTAMP(3))`},
		{&s.selectStockSignals, `SELECT shop_id, available, alert_threshold, low_alerted, retired FROM sku_stock WHERE sku_id=?`},
	} {
		stmt, err := db.PrepareContext(ctx, q.sql)
		if err != nil {
			return nil, fmt.Errorf("inventory: 准备库存 SQL: %w", err)
		}
		*q.dst = stmt
	}
	return s, nil
}

func (s *Service) availKey(sku int64) string {
	return fmt.Sprintf("%sstock:avail:%d", s.prefix, sku)
}

func sortedItems(items []*inventory.ReserveItem) []*inventory.ReserveItem {
	out := append([]*inventory.ReserveItem{}, items...)
	for _, it := range out {
		if it.GetQuantity() <= 0 {
			return nil
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].GetSkuId() < out[j].GetSkuId() })
	return out
}

// Reserve 幂等预占：同一 trade_no 的 items 集合与数量必须与首次一致，否则返回幂等冲突，整单回滚。
func (s *Service) Reserve(ctx context.Context, req *inventory.ReserveReq) (*inventory.ReserveResult_, error) {
	items := sortedItems(req.GetItems())
	if len(items) == 0 {
		return nil, errs.Invalid("没有要预占的商品或数量非正")
	}
	expires := time.UnixMilli(req.GetExpiresAtMs()).UTC()
	var insufficient []int64
	err := store.Tx(ctx, s.db, func(tx *sql.Tx) error {
		insufficient = nil
		// 幂等核对：已有记录必须与请求 items 完全一致，且不能是已释放的。
		existing, err := s.existingReservations(ctx, tx, req.GetTradeNo())
		if err != nil {
			return err
		}
		if len(existing) > 0 {
			if !sameReservations(existing, items) {
				return errIdemConflict
			}
			for _, row := range existing {
				if row.status == statusReleased {
					return errIdemConflict
				}
			}
			return nil // 完全重复的预占请求，直接成功
		}
		for _, it := range items {
			_, err := tx.StmtContext(ctx, s.insertReservation).ExecContext(ctx, req.GetTradeNo(), it.GetSkuId(), it.GetQuantity(), statusReserved, expires, it.GetActSkuId())
			if err != nil {
				if store.IsDuplicate(err) {
					// 同一 trade 的并发请求已先提交：内容是否一致要等重试时按已有记录比对，返回可重试的处理中。
					// 秒杀重投沿用同一交易号，若误报幂等冲突，订单侧会当作预占已释放而判定失败。
					return errIdemInFlight
				}
				return fmt.Errorf("inventory: 登记预占: %w", err)
			}
			if it.GetActSkuId() != 0 {
				// 秒杀单只占活动池：已占 + 已售不超过划拨总数，是 Redis 预扣之外的数据库闸门。
				n, err := store.Affected(tx.StmtContext(ctx, s.reserveFlashStock).ExecContext(ctx,
					it.GetQuantity(), it.GetActSkuId(), it.GetSkuId(), it.GetQuantity()))
				if err != nil {
					return fmt.Errorf("inventory: 预占秒杀库存: %w", err)
				}
				if n == 0 {
					insufficient = []int64{it.GetSkuId()}
					return errRollback
				}
				continue
			}
			upd, err := tx.StmtContext(ctx, s.reserveStock).ExecContext(ctx, it.GetQuantity(), it.GetQuantity(), it.GetSkuId(), it.GetQuantity())
			if err != nil {
				return fmt.Errorf("inventory: 扣减可售: %w", err)
			}
			n, err := upd.RowsAffected()
			if err != nil {
				return err
			}
			if n == 0 {
				insufficient = []int64{it.GetSkuId()}
				return errRollback
			}
			if err := s.writeLedger(ctx, tx, "reserve", req.GetTradeNo(), it.GetSkuId(), -it.GetQuantity(), it.GetQuantity(), 0); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, errRollback) {
			return &inventory.ReserveResult_{Ok: false, Reason: ptr("库存不足"), InsufficientSkuIds: insufficient}, nil
		}
		if errors.Is(err, errIdemConflict) {
			return nil, errs.IdempotencyReused
		}
		if errors.Is(err, errIdemInFlight) {
			return nil, errs.IdempotencyInFlight
		}
		return nil, err
	}
	for _, it := range items {
		if it.GetActSkuId() == 0 {
			s.invalidateAvail(it.GetSkuId())
		}
	}
	return &inventory.ReserveResult_{Ok: true}, nil
}

type reservationRow struct {
	sku      int64
	quantity int32
	status   int
	act      int64
}

func (s *Service) existingReservations(ctx context.Context, tx *sql.Tx, trade string) ([]reservationRow, error) {
	rows, err := tx.StmtContext(ctx, s.lookupReservation).QueryContext(ctx, trade)
	if err != nil {
		return nil, fmt.Errorf("inventory: 查询已有预占: %w", err)
	}
	defer rows.Close()
	out := []reservationRow{}
	for rows.Next() {
		var row reservationRow
		if err := rows.Scan(&row.sku, &row.quantity, &row.status, &row.act); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func sameReservations(existing []reservationRow, items []*inventory.ReserveItem) bool {
	if len(existing) != len(items) {
		return false
	}
	bySku := map[int64]reservationRow{}
	for _, row := range existing {
		bySku[row.sku] = row
	}
	for _, it := range items {
		if row := bySku[it.GetSkuId()]; row.quantity != it.GetQuantity() || row.act != it.GetActSkuId() {
			return false
		}
	}
	return true
}

var (
	errRollback     = errors.New("inventory: 库存不足，回滚预占")
	errIdemConflict = errors.New("inventory: 同交易预占内容冲突")
	errIdemInFlight = errors.New("inventory: 同交易预占并发处理中")
)

func ptr(v string) *string { return &v }

func (s *Service) writeLedger(ctx context.Context, tx *sql.Tx, bizType, bizNo string, sku int64, da, dr, ds int32) error {
	id, err := s.ids.Next()
	if err != nil {
		return err
	}
	_, err = tx.StmtContext(ctx, s.insertLedger).ExecContext(ctx, id, sku, bizType, bizNo, da, dr, ds)
	if err != nil {
		return fmt.Errorf("inventory: 写库存流水: %w", err)
	}
	if da == 0 {
		return nil
	}
	return s.stockSignals(ctx, tx, sku, da)
}

// Confirm 消费 payment.succeeded：reserved -= q, sold += q，预占 1→2，幂等。
func (s *Service) Confirm(ctx context.Context, req *inventory.ReserveReq) (*inventory.ChangeResult_, error) {
	ok, err := s.change(ctx, req, statusReserved, statusConfirmed, 0, -1, 1, "confirm")
	if err != nil {
		return nil, err
	}
	return &inventory.ChangeResult_{Ok: ok}, nil
}

// Release 消费 order.closed：reserved -= q, available += q，预占 1→3，幂等。
func (s *Service) Release(ctx context.Context, req *inventory.ReserveReq) (*inventory.ChangeResult_, error) {
	ok, err := s.change(ctx, req, statusReserved, statusReleased, 1, -1, 0, "release")
	if err != nil {
		return nil, err
	}
	return &inventory.ChangeResult_{Ok: ok}, nil
}

// change 按 trade_no 处理该交易全部处于 from 状态的预占，数量一律取数据库记录，不信任入参数量。
func (s *Service) change(ctx context.Context, req *inventory.ReserveReq, from, to int, da, dr, ds int32, bizType string) (bool, error) {
	items := sortedItems(req.GetItems())
	if len(items) == 0 {
		return false, errs.Invalid("没有要处理的商品")
	}
	touched := []int64{}
	err := store.Tx(ctx, s.db, func(tx *sql.Tx) error {
		for _, it := range items {
			var qty int32
			var status int
			var act int64
			if err := tx.QueryRowContext(ctx, `SELECT quantity, status, act_sku_id FROM stock_reservation WHERE trade_no=? AND sku_id=? FOR UPDATE`,
				req.GetTradeNo(), it.GetSkuId()).Scan(&qty, &status, &act); errors.Is(err, sql.ErrNoRows) {
				continue // 不存在该 SKU 的预占，按记录处理
			} else if err != nil {
				return fmt.Errorf("inventory: 查询预占数量: %w", err)
			}
			if status == to {
				continue // 已处理过，幂等跳过
			}
			if status != from {
				// 已确认的预占不能再释放，已释放的不能再确认：支付与关单出现矛盾，交给人工核对。
				return errs.Conflict(reservationStatus[status])
			}
			upd, err := tx.ExecContext(ctx, `UPDATE stock_reservation SET status=? WHERE trade_no=? AND sku_id=? AND status=?`, to, req.GetTradeNo(), it.GetSkuId(), from)
			if err != nil {
				return fmt.Errorf("inventory: 更新预占状态: %w", err)
			}
			if n, err := upd.RowsAffected(); err != nil {
				return err
			} else if n == 0 {
				continue
			}
			if act != 0 {
				// 秒杀预占只在活动池内流转：确认 reserved→sold，释放只减 reserved（名额由营销回补 Redis）。
				n, err := store.Affected(tx.ExecContext(ctx, `UPDATE flash_stock SET reserved=reserved-?, sold=sold+? WHERE act_sku_id=? AND reserved>=?`,
					qty, ds*qty, act, qty))
				if err != nil {
					return fmt.Errorf("inventory: 调整秒杀库存: %w", err)
				}
				if n == 0 {
					return fmt.Errorf("inventory: 秒杀活动 %d 不存在或已预占不足", act)
				}
				continue
			}
			guard := ""
			args := []any{da * qty, dr * qty, ds * qty, it.GetSkuId()}
			if to == statusConfirmed {
				guard = " AND reserved>=?"
				args = append(args, qty)
			}
			stockUpd, err := tx.ExecContext(ctx, `UPDATE sku_stock SET available=available+?, reserved=reserved+?, sold=sold+?, version=version+1 WHERE sku_id=?`+guard, args...)
			if err != nil {
				return fmt.Errorf("inventory: 调整库存: %w", err)
			}
			if n, err := stockUpd.RowsAffected(); err != nil {
				return err
			} else if n == 0 {
				return fmt.Errorf("inventory: 库存行 %d 不存在或已预占不足", it.GetSkuId())
			}
			if err := s.writeLedger(ctx, tx, bizType, req.GetTradeNo(), it.GetSkuId(), da*qty, dr*qty, ds*qty); err != nil {
				return err
			}
			touched = append(touched, it.GetSkuId())
		}
		return nil
	})
	if err != nil {
		return false, err
	}
	for _, sku := range touched {
		s.invalidateAvail(sku)
	}
	return true, nil
}

// invalidateAvail 展示缓存只删不写：失败仅告警，不影响已提交的库存业务（读路径回源 + Canal 兜底）。
func (s *Service) invalidateAvail(sku int64) {
	if err := s.rdb.Del(context.Background(), s.availKey(sku)).Err(); err != nil {
		s.log.Warn("inventory: 删除可售缓存失败", "sku", sku, "err", err)
	}
}

func (s *Service) GetStock(ctx context.Context, req *inventory.ListSkusReq) (*inventory.GetStockResp, error) {
	ids := req.GetSkuIds()
	if len(ids) == 0 {
		return &inventory.GetStockResp{Items: []*inventory.StockView{}}, nil
	}
	if len(ids) > 200 {
		return nil, errs.Invalid("一次最多查询 200 个 SKU")
	}
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	rows, err := s.db.QueryContext(ctx, `SELECT sku_id, available FROM sku_stock WHERE sku_id IN (`+placeholders(len(ids))+`)`, args...)
	if err != nil {
		return nil, fmt.Errorf("inventory: 查询库存: %w", err)
	}
	defer rows.Close()
	items := []*inventory.StockView{}
	for rows.Next() {
		var v inventory.StockView
		if err := rows.Scan(&v.SkuId, &v.Available); err != nil {
			return nil, err
		}
		v.StockState = stockState(int(v.Available))
		items = append(items, &v)
	}
	return &inventory.GetStockResp{Items: items}, rows.Err()
}

func stockState(available int) string {
	switch {
	case available <= 0:
		return "out"
	case available <= 10:
		return "low"
	default:
		return "in_stock"
	}
}

func placeholders(n int) string {
	out := ""
	for i := 0; i < n; i++ {
		if i > 0 {
			out += ","
		}
		out += "?"
	}
	return out
}

func (s *Service) SubscribeRestock(ctx context.Context, req *inventory.SubscribeReq) (*inventory.Empty, error) {
	_, err := s.db.ExecContext(ctx, `INSERT IGNORE INTO restock_subscription (user_id, sku_id, created_at) VALUES (?, ?, UTC_TIMESTAMP(3))`, req.GetUserId(), req.GetSkuId())
	if err != nil {
		return nil, fmt.Errorf("inventory: 订阅补货: %w", err)
	}
	return &inventory.Empty{}, nil
}

func (s *Service) UnsubscribeRestock(ctx context.Context, req *inventory.SubscribeReq) (*inventory.Empty, error) {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM restock_subscription WHERE user_id=? AND sku_id=?`, req.GetUserId(), req.GetSkuId()); err != nil {
		return nil, fmt.Errorf("inventory: 取消补货订阅: %w", err)
	}
	return &inventory.Empty{}, nil
}

// ListRestock 返回该用户在这些 SKU 中已订阅到货提醒的那些。
func (s *Service) ListRestock(ctx context.Context, req *inventory.ListRestockReq) (*inventory.ListRestockResp, error) {
	ids := req.GetSkuIds()
	if len(ids) == 0 || len(ids) > 200 {
		return nil, errs.Invalid("SKU 数须在 1–200")
	}
	args := []any{req.GetUserId()}
	for _, id := range ids {
		args = append(args, id)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT sku_id FROM restock_subscription WHERE user_id=? AND sku_id IN (`+placeholders(len(ids))+`) ORDER BY sku_id`, args...)
	if err != nil {
		return nil, fmt.Errorf("inventory: 查询到货提醒: %w", err)
	}
	defer rows.Close()
	out := &inventory.ListRestockResp{SkuIds: []int64{}}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out.SkuIds = append(out.SkuIds, id)
	}
	return out, rows.Err()
}

// ScanExpired 兜底：处理超过 5 分钟的未决预占。已支付确认、已关闭/不存在释放、仍待支付留待下一轮。
func (s *Service) ScanExpired(ctx context.Context, limit int) (int, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT r.trade_no,r.sku_id,r.quantity FROM stock_reservation r JOIN
(SELECT DISTINCT trade_no FROM (SELECT trade_no FROM stock_reservation
WHERE status=? AND next_scan_at<=UTC_TIMESTAMP(3) ORDER BY next_scan_at LIMIT ?) first_rows) due
ON due.trade_no=r.trade_no WHERE r.status=?`, statusReserved, limit, statusReserved)
	if err != nil {
		return 0, fmt.Errorf("inventory: 扫描过期预占: %w", err)
	}
	byTrade := map[string][]*inventory.ReserveItem{}
	for rows.Next() {
		var trade string
		var sku int64
		var qty int32
		if err := rows.Scan(&trade, &sku, &qty); err != nil {
			rows.Close()
			return 0, err
		}
		byTrade[trade] = append(byTrade[trade], &inventory.ReserveItem{SkuId: sku, Quantity: qty})
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return 0, err
	}
	handled := 0
	var batchErr error
	for trade, items := range byTrade {
		state, err := s.orderState(ctx, trade)
		req := &inventory.ReserveReq{TradeNo: trade, Items: items}
		if err == nil {
			switch state {
			case OrderPaid:
				_, err = s.Confirm(ctx, req)
			case OrderClosed:
				_, err = s.Release(ctx, req)
			case OrderPending:
			}
			if state != OrderPending && err == nil {
				handled++
				continue
			}
		}
		// 暂无终态或查询失败的交易稍后重试，避免长时间占满首批扫描名额。
		if err != nil {
			batchErr = errors.Join(batchErr, fmt.Errorf("库存预占 %s 核对失败: %w", trade, err))
		}
		_, err = s.db.ExecContext(ctx, `UPDATE stock_reservation SET retry_at=TIMESTAMPADD(MINUTE,1,UTC_TIMESTAMP(3))
WHERE trade_no=? AND status=? AND next_scan_at<=UTC_TIMESTAMP(3)`, trade, statusReserved)
		if err != nil {
			return handled, errors.Join(batchErr, err)
		}
	}
	return handled, batchErr
}
