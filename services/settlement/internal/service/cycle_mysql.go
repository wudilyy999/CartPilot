package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/idgen"
	"github.com/go-sql-driver/mysql"
)

type cycleSchemas struct {
	merchant, order, aftersale, payment string
}

// EnableSettlementCycles 仅支持四个权威库和结算库共享同一个 MySQL 写主库的部署。
func (s *Service) EnableSettlementCycles(ctx context.Context, paused bool) error {
	if err := s.enableSettlementCycles(ctx, cycleSchemas{"merchant_db", "order_db_0", "aftersale_db", "payment_db"}); err != nil {
		return err
	}
	s.cyclesPaused = paused
	return nil
}

func (s *Service) enableSettlementCycles(ctx context.Context, sources cycleSchemas) error {
	var tableCount int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM information_schema.tables
WHERE engine='InnoDB' AND (
 (table_schema=? AND table_name='shop') OR
 (table_schema=? AND table_name='aftersale') OR
 (table_schema=? AND table_name IN ('payment','refund')) OR
 (table_schema=? AND table_name REGEXP '^shop_order_(0[0-9]|[1-5][0-9]|6[0-3])$') OR
 (table_schema=DATABASE() AND table_name IN ('account','shop_status','journal_entry','journal_batch',
  'order_ledger','aftersale_refund','settlement_cycle','settlement_cycle_item'))
)`, sources.merchant, sources.aftersale, sources.payment, sources.order).Scan(&tableCount); err != nil {
		return err
	}
	var primary bool
	if err := s.db.QueryRowContext(ctx, `SELECT NOT (@@global.read_only OR @@global.super_read_only)`).Scan(&primary); err != nil {
		return err
	}
	if tableCount != idgen.Shards+12 || !primary {
		return fmt.Errorf("结算权威表、权限或主库配置不完整")
	}
	tx := s.mysqlCycleTx(ctx, sources, 0)
	if err := tx(func(tx *sql.Tx, _ CycleLookup) error {
		rows, err := tx.QueryContext(ctx, "SELECT as_no FROM "+sources.aftersale+`.aftersale
FORCE INDEX (idx_settlement_order) WHERE order_no='' FOR SHARE`)
		if err != nil {
			return err
		}
		return rows.Close()
	}); err != nil {
		return err
	}
	s.cycleSources = &sources
	return nil
}

func (s *Service) cycleWriter(ctx context.Context, shop int64) cycleTx {
	if s.cycleSources == nil || s.cyclesPaused {
		return nil
	}
	return s.mysqlCycleTx(ctx, *s.cycleSources, shop)
}

func (s *Service) mysqlCycleTx(ctx context.Context, sources cycleSchemas, shop int64) cycleTx {
	return func(run func(*sql.Tx, CycleLookup) error) error {
		tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead})
		if err != nil {
			return err
		}
		lookup := func(ctx context.Context, nos []string) (map[string]CycleOrderFacts, error) {
			return sources.lookup(ctx, tx, shop, nos)
		}
		if err := run(tx, lookup); err != nil {
			var me *mysql.MySQLError
			if errors.As(err, &me) && me.Number == 1213 && string(me.SQLState[:]) == "40001" {
				err = errors.Join(errs.AccountingBusy, err)
			}
			return errors.Join(err, tx.Rollback())
		}
		// 提交错误的结果可能未知。运营用原 UUID 查询或重试。
		return tx.Commit()
	}
}

// 审核和提现持有同一主库店铺锁，直到各自的资金事务提交。
func (s cycleSchemas) lockActiveShop(ctx context.Context, tx *sql.Tx, shop int64) error {
	var shopStatus string
	var version int64
	err := tx.QueryRowContext(ctx, "SELECT status, state_version FROM "+s.merchant+".shop WHERE id=? FOR SHARE", shop).Scan(&shopStatus, &version)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return errs.Degraded("shop_state")
	case err != nil:
		return err
	case shopStatus == "frozen":
		return errs.Business("SHOP_FROZEN", "店铺已被冻结，暂不能办理资金业务")
	case shopStatus != "active":
		return errs.Business("SHOP_NOT_ACTIVE", "店铺未处于营业状态，暂不能办理资金业务")
	case version <= 0:
		return errs.Degraded("shop_state")
	}
	return nil
}

func (s cycleSchemas) lookup(ctx context.Context, tx *sql.Tx, shop int64, nos []string) (map[string]CycleOrderFacts, error) {
	if err := s.lockActiveShop(ctx, tx, shop); err != nil {
		return nil, err
	}
	out := make(map[string]CycleOrderFacts, len(nos))
	trades := make(map[string]map[string]int64)
	for _, no := range nos {
		shard, err := idgen.ParseGene(no)
		if err != nil || no[0] != 'O' {
			continue
		}
		var stored, trade, status string
		var completed sql.NullTime
		var pay, subsidy, commission, shipping int64
		err = tx.QueryRowContext(ctx, fmt.Sprintf(`SELECT order_no, trade_no, status, completed_at, pay_cents,
platform_subsidy_cents, commission_cents, shipping_cents FROM %s.shop_order_%02d
WHERE order_no=? AND shop_id=? FOR SHARE`, s.order, shard), no, shop).
			Scan(&stored, &trade, &status, &completed, &pay, &subsidy, &commission, &shipping)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if stored != no || trade == "" || status != "completed" || !completed.Valid {
			continue
		}
		base := fmt.Sprintf("%d/%d/%d", pay, subsidy, commission)
		var matches bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM order_ledger
WHERE order_no=? AND shop_id=? AND settle_payload IN (?, ?))`, no, shop, base, fmt.Sprintf("%s/%d", base, shipping)).Scan(&matches); err != nil {
			return nil, err
		}
		if !matches {
			continue
		}

		state, refunded, err := s.lockAftersaleRange(ctx, tx, shop, no)
		if err != nil {
			return nil, err
		}
		if state == CycleAftersaleClear {
			proven, found := trades[trade]
			if !found {
				proven, err = s.lockTradeRefunds(ctx, tx, trade)
				if err != nil {
					return nil, err
				}
				trades[trade] = proven
			}
			if proven == nil {
				state = CycleAftersaleUnknown
			}
			for asNo, amount := range refunded {
				if proven[asNo] != amount {
					state = CycleAftersaleUnknown
				}
			}
		}
		out[no] = CycleOrderFacts{CompletedAt: completed.Time, Aftersale: state}
	}
	return out, nil
}

// 固定索引范围，即使未出现过售后也锁住插入位置。索引含状态，因此重新激活必须等待。
func (s cycleSchemas) lockAftersaleRange(ctx context.Context, tx *sql.Tx, shop int64, no string) (CycleAftersale, map[string]int64, error) {
	rows, err := tx.QueryContext(ctx, "SELECT as_no, shop_id, status, amount_cents FROM "+s.aftersale+`.aftersale
FORCE INDEX (idx_settlement_order) WHERE order_no=? FOR SHARE`, no)
	if err != nil {
		return CycleAftersaleUnknown, nil, err
	}
	defer rows.Close()
	refunded := make(map[string]int64)
	state := CycleAftersaleClear
	for rows.Next() {
		var asNo, status string
		var rowShop, amount int64
		if err := rows.Scan(&asNo, &rowShop, &status, &amount); err != nil {
			return CycleAftersaleUnknown, nil, err
		}
		if rowShop != shop {
			return CycleAftersaleUnknown, nil, rows.Close()
		}
		switch status {
		case "cancelled", "closed":
		case "rejected":
			// 买家仍可申请平台介入，当前没有介入截止时间。
			if state == CycleAftersaleClear {
				state = CycleAftersaleAppealable
			}
		case "refunded":
			if amount <= 0 {
				return CycleAftersaleUnknown, nil, nil
			}
			refunded[asNo] = amount
		default:
			state = CycleAftersaleActive
		}
	}
	return state, refunded, rows.Err()
}

// 同交易的退款均须能追溯到售后和结算分录。锁住支付行也会阻止支付服务在核对后受理新退款。
func (s cycleSchemas) lockTradeRefunds(ctx context.Context, tx *sql.Tx, trade string) (map[string]int64, error) {
	rows, err := tx.QueryContext(ctx, "SELECT payment_no, status FROM "+s.payment+".payment FORCE INDEX (idx_trade) WHERE trade_no=? FOR SHARE", trade)
	if err != nil {
		return nil, err
	}
	var payments []string
	var succeeded bool
	for rows.Next() {
		var no, status string
		if err := rows.Scan(&no, &status); err != nil {
			rows.Close()
			return nil, err
		}
		payments = append(payments, no)
		succeeded = succeeded || status == "succeeded"
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if !succeeded {
		return nil, nil
	}
	proven := make(map[string]int64)
	for _, no := range payments {
		rows, err := tx.QueryContext(ctx, "SELECT refund_no, aftersale_no, amount_cents, status, trade_no FROM "+s.payment+`.refund
FORCE INDEX (idx_payment) WHERE payment_no=? FOR SHARE`, no)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var refundNo, asNo, status, refundTrade string
			var amount int64
			if err := rows.Scan(&refundNo, &asNo, &amount, &status, &refundTrade); err != nil {
				rows.Close()
				return nil, err
			}
			if asNo == "" || refundNo != "RF"+asNo || status != "succeeded" || trade != refundTrade || amount <= 0 || proven[asNo] != 0 {
				return nil, rows.Close()
			}
			proven[asNo] = amount
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	for asNo, amount := range proven {
		var found bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM `+s.aftersale+`.aftersale a
JOIN aftersale_refund l ON l.as_no=a.as_no AND l.order_no=a.order_no AND l.shop_id=a.shop_id AND l.amount_cents=a.amount_cents
JOIN journal_batch f ON f.biz_type='aftersale_freeze' AND f.biz_no=l.as_no
JOIN journal_batch r ON r.biz_type='aftersale_refund' AND r.biz_no=l.as_no
WHERE a.as_no=? AND a.trade_no=? AND a.status='refunded' AND a.amount_cents=?)`, asNo, trade, amount).Scan(&found); err != nil {
			return nil, err
		}
		if !found {
			return nil, nil
		}
	}
	return proven, nil
}

func currentCycleCutoff(now time.Time) time.Time {
	local := now.In(shanghai)
	cutoff := time.Date(local.Year(), local.Month(), local.Day(), 3, 0, 0, 0, shanghai)
	if now.Before(cutoff) {
		cutoff = cutoff.AddDate(0, 0, -1)
	}
	return cutoff.UTC()
}
