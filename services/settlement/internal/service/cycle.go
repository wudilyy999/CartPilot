package service

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"sort"
	"time"

	"github.com/Zesadv7/voyacart-agent/pkg/aftersalepolicy"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
)

const (
	cyclePending  = "pending_review"
	cycleEmpty    = "empty"
	cycleApproved = "approved"
	cycleRejected = "rejected"

	cycleWindow = aftersalepolicy.ApplicationWindow
	cycleSelect = `SELECT id, shop_id, cutoff_at, status, amount_cents, review_request_id, reviewer_id, reviewed_at FROM settlement_cycle`
)

var (
	cycleUnavailable = errs.Degraded("settlement_cycle_authority")
	cyclePaused      = &errs.Error{Status: http.StatusServiceUnavailable, Code: "SETTLEMENT_CYCLES_PAUSED", Message: "结算批次写入已暂停", Retryable: true}
	shanghai         = time.FixedZone("Asia/Shanghai", 8*60*60)
)

// cycleTx 将权威锁与结算写入保持在同一个事务中。
type cycleTx func(run func(*sql.Tx, CycleLookup) error) error

// CycleLookup 用主库对给定店铺订单核对真实完成时间、所有订单行的售后以及退款入账。
// 没有条目表示该订单缺可靠证据，应待核；权威数据源失败则返回错误，整次尝试失效。
type CycleLookup func(ctx context.Context, orderNos []string) (map[string]CycleOrderFacts, error)

type CycleAftersale uint8

const (
	CycleAftersaleUnknown CycleAftersale = iota
	CycleAftersaleClear
	CycleAftersaleActive
	CycleAftersaleAppealable
)

type CycleOrderFacts struct {
	CompletedAt time.Time
	Aftersale   CycleAftersale
}

type CycleItem struct {
	OrderNo     string
	AmountCents int64
	HoldReason  string
}

type CycleBatch struct {
	ID, ShopID, AmountCents int64
	Cutoff                  time.Time
	Status                  string
	ReviewRequestID         sql.NullString
	ReviewerID              sql.NullInt64
	ReviewedAt              sql.NullTime
	Items                   []CycleItem
}

type CycleReview struct {
	ID, ShopID, ReviewerID int64
	RequestID              string
	Approve                bool
}

func scanCycle(row interface{ Scan(...any) error }) (CycleBatch, error) {
	var b CycleBatch
	err := row.Scan(&b.ID, &b.ShopID, &b.Cutoff, &b.Status, &b.AmountCents, &b.ReviewRequestID, &b.ReviewerID, &b.ReviewedAt)
	if errors.Is(err, sql.ErrNoRows) {
		err = errs.NotFound
	}
	return b, err
}

func cycleItems(ctx context.Context, tx *sql.Tx, b *CycleBatch) error {
	rows, err := tx.QueryContext(ctx, `SELECT order_no, amount_cents, hold_reason FROM settlement_cycle_item WHERE cycle_id=? ORDER BY order_no`, b.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var item CycleItem
		if err := rows.Scan(&item.OrderNo, &item.AmountCents, &item.HoldReason); err != nil {
			return err
		}
		b.Items = append(b.Items, item)
	}
	return rows.Err()
}

// 锁住结算投影，拒绝冻结、未营业或尚未可靠同步状态的店铺。
func lockLocalActiveShop(ctx context.Context, tx *sql.Tx, shop int64) error {
	var status string
	var version int64
	err := tx.QueryRowContext(ctx, `SELECT status, state_version FROM shop_status WHERE shop_id=? FOR UPDATE`, shop).Scan(&status, &version)
	if errors.Is(err, sql.ErrNoRows) {
		return errs.Degraded("shop_state")
	}
	if err != nil {
		return err
	}
	if status == "frozen" {
		return errs.Business("SHOP_FROZEN", "店铺已被冻结，暂不能办理资金业务")
	}
	if version <= 0 {
		return errs.Degraded("shop_state")
	}
	if status != "active" {
		return errs.Business("SHOP_NOT_ACTIVE", "店铺未处于营业状态，暂不能办理资金业务")
	}
	return nil
}

// generateCycle 按店铺和北京时间 03:00 窗口幂等固定金额。本期未入选的订单可在下一窗口继续核对。
func (s *Service) generateCycle(ctx context.Context, transact cycleTx, shop int64, cutoff time.Time) (CycleBatch, error) {
	local := cutoff.In(shanghai)
	if shop <= 0 || cutoff.IsZero() || local.Hour() != 3 || local.Minute() != 0 || local.Second() != 0 || local.Nanosecond() != 0 {
		return CycleBatch{}, errs.Invalid("需要店铺及北京时间 03:00 的结算窗口")
	}
	cutoff = cutoff.UTC()
	if transact == nil {
		return CycleBatch{}, cycleUnavailable
	}
	var out CycleBatch
	err := transact(func(tx *sql.Tx, lookup CycleLookup) error {
		if lookup == nil {
			return cycleUnavailable
		}
		if err := lockLocalActiveShop(ctx, tx, shop); err != nil {
			return err
		}
		// REPEATABLE READ 的首个快照读必须在资金锁之后。
		ids, balances, err := s.lockMerchantBalances(ctx, tx, shop)
		if err != nil {
			return err
		}
		latest, err := scanCycle(tx.QueryRowContext(ctx, cycleSelect+" WHERE shop_id=? ORDER BY cutoff_at DESC LIMIT 1", shop))
		if err != nil && !errors.Is(err, errs.NotFound) {
			return err
		}
		if latest.Cutoff.Equal(cutoff) {
			out = latest
			return cycleItems(ctx, tx, &out)
		}
		if latest.Cutoff.After(cutoff) {
			out, err = scanCycle(tx.QueryRowContext(ctx, cycleSelect+" WHERE shop_id=? AND cutoff_at=?", shop, cutoff))
			if errors.Is(err, errs.NotFound) {
				return errs.Business("CYCLE_WINDOW_PASSED", "已有更新的结算窗口")
			}
			if err != nil {
				return err
			}
			return cycleItems(ctx, tx, &out)
		}
		var now time.Time
		if err := tx.QueryRowContext(ctx, `SELECT UTC_TIMESTAMP(3)`).Scan(&now); err != nil {
			return err
		}
		if cutoff.After(now) {
			return errs.Invalid("结算窗口尚未开始")
		}

		orders, err := s.cyclePool(ctx, tx, shop, ids, balances)
		if err != nil {
			return err
		}
		var positive, keyed []string
		for no, o := range orders {
			if !o.released && o.claimID == 0 && o.net.Sign() > 0 {
				positive = append(positive, no)
				if o.keyed {
					keyed = append(keyed, no)
				}
			}
		}
		sort.Strings(positive)
		sort.Strings(keyed)
		facts, err := lookup(ctx, keyed)
		if err != nil {
			return err
		}
		out = CycleBatch{ShopID: shop, Cutoff: cutoff, Status: cycleEmpty}
		for _, no := range positive {
			o, fact := orders[no], facts[no]
			item := CycleItem{OrderNo: no, AmountCents: o.net.Int64()}
			switch {
			case !o.keyed:
				item.HoldReason = "unverified_order_ledger"
			case fact.CompletedAt.IsZero():
				item.HoldReason = "unverified_completion"
			case !cutoff.After(fact.CompletedAt.Add(cycleWindow)):
				continue
			case fact.Aftersale == CycleAftersaleActive:
				item.HoldReason = "active_aftersale"
			case fact.Aftersale == CycleAftersaleAppealable:
				item.HoldReason = "appealable_aftersale"
			case fact.Aftersale != CycleAftersaleClear:
				item.HoldReason = "unverified_aftersale"
			default:
				out.AmountCents += item.AmountCents
			}
			out.Items = append(out.Items, item)
		}
		if out.AmountCents > maxEntryAmount {
			return errs.Business("CYCLE_AMOUNT_LIMIT", "批次金额超过单笔分录上限，需人工核对")
		}
		if out.AmountCents > 0 {
			out.Status = cyclePending
		}
		out.ID, err = s.ids.Next()
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO settlement_cycle (id, shop_id, cutoff_at, status, amount_cents, created_at)
VALUES (?, ?, ?, ?, ?, UTC_TIMESTAMP(3))`, out.ID, shop, cutoff, out.Status, out.AmountCents); err != nil {
			return err
		}
		for _, item := range out.Items {
			if _, err := tx.ExecContext(ctx, `INSERT INTO settlement_cycle_item (cycle_id, order_no, amount_cents, hold_reason)
VALUES (?, ?, ?, ?)`, out.ID, item.OrderNo, item.AmountCents, item.HoldReason); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return CycleBatch{}, err
	}
	return out, nil
}

// reviewCycle 驳回不动账。审批重查每笔原订单和整个资金池；差异时保留待审核原单，运营可驳回后等待下一窗口。
func (s *Service) reviewCycle(ctx context.Context, transact cycleTx, req CycleReview) (CycleBatch, error) {
	if req.ID <= 0 || req.ShopID <= 0 || req.ReviewerID <= 0 || !validReviewRequestID(req.RequestID) {
		return CycleBatch{}, errs.Invalid("结算批次审核标识不合法")
	}
	next := cycleRejected
	if req.Approve {
		next = cycleApproved
	}

	var out CycleBatch
	decide := func(tx *sql.Tx, lookup CycleLookup) error {
		out = CycleBatch{}
		var err error
		out, err = scanCycle(tx.QueryRowContext(ctx, cycleSelect+" WHERE id=? AND shop_id=? FOR UPDATE", req.ID, req.ShopID))
		if err != nil {
			return err
		}
		if out.ReviewRequestID.Valid && out.ReviewRequestID.String == req.RequestID {
			if out.ReviewerID.Int64 != req.ReviewerID || out.Status != next {
				return errs.IdempotencyReused
			}
			return cycleItems(ctx, tx, &out)
		}
		if out.Status != cyclePending {
			return errs.Conflict(out.Status)
		}
		if req.Approve {
			if lookup == nil {
				if s.cyclesPaused {
					return cyclePaused
				}
				return cycleUnavailable
			}
			if err := lockLocalActiveShop(ctx, tx, req.ShopID); err != nil {
				return err
			}
			ids, balances, err := s.lockMerchantBalances(ctx, tx, req.ShopID)
			if err != nil {
				return err
			}
			orders, err := s.cyclePool(ctx, tx, req.ShopID, ids, balances)
			if err != nil {
				return err
			}
			if err := cycleItems(ctx, tx, &out); err != nil {
				return err
			}
			if err := checkCycleApproval(ctx, lookup, out, orders); err != nil {
				return err
			}
		} else if err := cycleItems(ctx, tx, &out); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE settlement_cycle SET status=?, review_request_id=?, reviewer_id=?, reviewed_at=UTC_TIMESTAMP(3) WHERE id=?`,
			next, req.RequestID, req.ReviewerID, req.ID)
		if store.IsDuplicate(err) {
			return errs.IdempotencyReused
		}
		if err != nil {
			return err
		}
		if req.Approve {
			list := []entry{{
				debit:  accountRef{ownerMerchant, req.ShopID, accMerchantPending},
				credit: accountRef{ownerMerchant, req.ShopID, accMerchantAvail},
				amount: out.AmountCents,
			}}
			applied, err := s.applyInTx(ctx, tx, cycleJournalType, req.RequestID, entriesFingerprint(list), list)
			if err != nil {
				return err
			}
			if !applied {
				return errs.Business("CYCLE_LEDGER_REVIEW_REQUIRED", "原审核号已有分录，需人工核对")
			}
		}
		updated, err := scanCycle(tx.QueryRowContext(ctx, cycleSelect+" WHERE id=?", req.ID))
		updated.Items = out.Items
		out = updated
		return err
	}

	var err error
	if req.Approve && transact != nil {
		err = transact(decide)
	} else {
		// 没有权威检查时只可查询已提交的原审核结果或驳回，不能新增审批分录。
		err = s.ledgerTx(ctx, func(tx *sql.Tx) error { return decide(tx, nil) })
	}
	if err != nil {
		return CycleBatch{}, err
	}
	return out, nil
}

func checkCycleApproval(ctx context.Context, lookup CycleLookup, batch CycleBatch, orders map[string]*cycleOrder) error {
	changed := errs.Business("CYCLE_SNAPSHOT_CHANGED", "批次订单的售后、完成状态或净额变化，需要重新审阅")
	var selected []string
	var selectedTotal int64
	for _, item := range batch.Items {
		if item.HoldReason != "" {
			continue
		}
		o := orders[item.OrderNo]
		if o == nil || !o.keyed || o.claimID != batch.ID || item.AmountCents <= 0 || !o.net.IsInt64() || o.net.Int64() != item.AmountCents {
			return changed
		}
		selectedTotal += item.AmountCents
		selected = append(selected, item.OrderNo)
	}
	if selectedTotal != batch.AmountCents || selectedTotal <= 0 || selectedTotal > maxEntryAmount {
		return changed
	}
	facts, err := lookup(ctx, selected)
	if err != nil {
		return err
	}
	for _, no := range selected {
		fact := facts[no]
		if fact.CompletedAt.IsZero() || fact.Aftersale != CycleAftersaleClear || !batch.Cutoff.After(fact.CompletedAt.Add(cycleWindow)) {
			return changed
		}
	}
	return nil
}
