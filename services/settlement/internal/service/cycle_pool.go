package service

import (
	"context"
	"database/sql"
	"fmt"
	"math/big"

	"github.com/Zesadv7/voyacart-agent/pkg/errs"
)

const cycleJournalType = "settlement_cycle"

type cycleOrder struct {
	net      big.Int
	keyed    bool  // journal 能归属到已有完成入账载荷的 order_ledger
	claimID  int64 // 待审核批次保留订单，跨窗口不重复申报
	released bool
}

// 同时锁待结算和可提现，顺序与退款冻结相同。退款、入账与余额更新同事务，故账户锁同时固定了店铺资金流水。
func (s *Service) cyclePool(ctx context.Context, tx *sql.Tx, shop int64, ids, balances [2]int64) (map[string]*cycleOrder, error) {
	// 两侧分别按账户索引读取。一笔待结算 → 可提现只读取一次，校验后在两类余额中分别记借、贷。
	rows, err := tx.QueryContext(ctx, `WITH movements AS (
	SELECT biz_type, biz_no, debit_account, credit_account, amount_cents FROM journal_entry WHERE debit_account IN (?, ?)
	UNION ALL
	SELECT biz_type, biz_no, debit_account, credit_account, amount_cents FROM journal_entry WHERE credit_account IN (?, ?) AND debit_account NOT IN (?, ?)
)
SELECT e.biz_type, e.biz_no, e.debit_account, e.credit_account, e.amount_cents, b.id IS NOT NULL,
       d.owner_type, d.owner_id, d.type, c.owner_type, c.owner_id, c.type,
       COALESCE(o.shop_id, 0), COALESCE(o.settle_payload, ''),
       COALESCE(r.order_no, ''), COALESCE(r.shop_id, 0), COALESCE(r.source, ''),
       COALESCE(k.shop_id, 0), COALESCE(k.amount_cents, 0)
FROM movements e
LEFT JOIN journal_batch b ON b.biz_type=e.biz_type AND b.biz_no=e.biz_no
LEFT JOIN account d ON d.id=e.debit_account
LEFT JOIN account c ON c.id=e.credit_account
LEFT JOIN aftersale_refund r ON e.biz_type='aftersale_freeze' AND r.as_no=e.biz_no
LEFT JOIN order_ledger o ON o.order_no=CASE WHEN e.biz_type='order_completed' THEN e.biz_no ELSE r.order_no END
LEFT JOIN settlement_cycle k ON e.biz_type=? AND k.review_request_id=e.biz_no AND k.status='approved'`,
		ids[0], ids[1], ids[0], ids[1], ids[0], ids[1], cycleJournalType)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	orders := make(map[string]*cycleOrder)
	var reconstructed [2]big.Int
	frozen := accountRef{ownerMerchant, shop, accMerchantFrozen}
	clearing := accountRef{ownerPlatform, platformOwnerID, accPaidClearing}
	subsidy := accountRef{ownerPlatform, platformOwnerID, accPlatformSubsidy}
	commission := accountRef{ownerPlatform, platformOwnerID, accPlatformComm}
	for rows.Next() {
		var typ, no, payload, refundOrder, refundSource string
		var debitID, creditID, amount, ledgerShop, refundShop, cycleShop, cycleAmount int64
		var d, c accountRef
		var posted bool
		if err := rows.Scan(&typ, &no, &debitID, &creditID, &amount, &posted,
			&d.ownerType, &d.ownerID, &d.typ, &c.ownerType, &c.ownerID, &c.typ,
			&ledgerShop, &payload, &refundOrder, &refundShop, &refundSource, &cycleShop, &cycleAmount); err != nil {
			return nil, err
		}
		review := func() error {
			return errs.Business("CYCLE_LEDGER_REVIEW_REQUIRED", fmt.Sprintf("店铺 %d 的分录 %s/%s 无法归属，需人工核对", shop, typ, no))
		}
		if !posted || amount <= 0 {
			return nil, review()
		}
		var orderNo string
		var delta int64
		switch typ {
		case "order_completed":
			switch {
			case creditID == ids[0] && (d == clearing || d == subsidy):
				delta = amount
			case (debitID == ids[0] || debitID == ids[1]) && c == commission:
				delta = -amount
			default:
				return nil, review()
			}
			orderNo = no
		case "aftersale_freeze":
			if refundShop != shop || refundSource != sourceMerchant || refundOrder == "" ||
				(debitID != ids[0] && debitID != ids[1]) || (c != frozen && c != subsidy) {
				return nil, review()
			}
			// 平台来源的退款没有商家分录，已在完成入账时扣除。商家来源按实际冻结分录扣退款和收回的补贴，
			// 不再使用 refunded_cents 或退款出账重复扣减。
			orderNo, delta = refundOrder, -amount
		case "withdrawal":
			if debitID != ids[1] || c != frozen {
				return nil, review()
			}
		case "withdrawal_reject", "payout_return":
			if creditID != ids[1] || d != frozen {
				return nil, review()
			}
		case cycleJournalType:
			if debitID != ids[0] || creditID != ids[1] || cycleShop != shop || cycleAmount != amount {
				return nil, review()
			}
		default:
			// 包括历史 settlement 以及曾走通用记账的店铺调整，无法证明转出属于哪个订单。
			return nil, review()
		}
		if orderNo != "" {
			if ledgerShop != 0 && ledgerShop != shop {
				return nil, review()
			}
			o := orders[orderNo]
			if o == nil {
				o = &cycleOrder{keyed: ledgerShop == shop && payload != ""}
				orders[orderNo] = o
			}
			o.net.Add(&o.net, big.NewInt(delta))
		}
		for i, id := range ids {
			if debitID == id {
				reconstructed[i].Sub(&reconstructed[i], big.NewInt(amount))
			}
			if creditID == id {
				reconstructed[i].Add(&reconstructed[i], big.NewInt(amount))
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	for i, actual := range balances {
		if reconstructed[i].Cmp(big.NewInt(actual)) != 0 {
			return nil, errs.Business("CYCLE_LEDGER_REVIEW_REQUIRED", "余额与分录不一致，需人工核对")
		}
	}

	claims, err := tx.QueryContext(ctx, `SELECT i.order_no, k.id, k.status FROM settlement_cycle k JOIN settlement_cycle_item i ON i.cycle_id=k.id
WHERE k.shop_id=? AND k.status IN (?, ?) AND i.hold_reason=''`, shop, cyclePending, cycleApproved)
	if err != nil {
		return nil, err
	}
	defer claims.Close()
	for claims.Next() {
		var no, status string
		var id int64
		if err := claims.Scan(&no, &id, &status); err != nil {
			return nil, err
		}
		o := orders[no]
		if o == nil || o.released || o.claimID != 0 {
			return nil, errs.Business("CYCLE_LEDGER_REVIEW_REQUIRED", "结算批次的订单缺少原分录或被重复申报，需人工核对")
		}
		if status == cycleApproved {
			o.released = true
		} else {
			o.claimID = id
		}
	}
	if err := claims.Err(); err != nil {
		return nil, err
	}

	// 所有尚未释放的正净额都须有待结算资金覆盖，包括未成熟、售后中、旧单待核。
	// 退款可能从其他订单的待结算扣款甚至形成欠款。差额不强行分摊，等对账；也不用可提现补足。
	var reserved big.Int
	for _, o := range orders {
		if !o.released && o.net.Sign() > 0 {
			reserved.Add(&reserved, &o.net)
		}
	}
	if balances[0] < 0 || balances[1] < 0 || reserved.Cmp(big.NewInt(balances[0])) > 0 {
		return nil, errs.Business("CYCLE_POOL_SHORTFALL",
			fmt.Sprintf("资金池待核：待结算 %d 分，可提现 %d 分，未释放正净额 %s 分", balances[0], balances[1], &reserved))
	}
	return orders, nil
}
