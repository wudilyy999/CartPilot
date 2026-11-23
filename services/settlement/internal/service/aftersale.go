package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math/bits"
	"strings"

	settlement "github.com/Zesadv7/voyacart-agent/api/gen/settlement"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
)

const (
	sourcePlatform = "platform"
	sourceMerchant = "merchant"
)

type orderLedger struct {
	settled  bool
	payload  string
	refunded int64
}

// lockOrder 锁住订单行（不存在则创建）：订单完成入账与售后退款冻结都先取这把锁，按订单串行。
// 是否已入账看该订单的 order_completed 批次（入账与之同事务写入），迁移 0004 之前入账的订单同样成立。
// 订单号与店铺对不上说明调用方数据错误，直接拒绝。
func (s *Service) lockOrder(ctx context.Context, tx *sql.Tx, orderNo string, shop int64) (orderLedger, error) {
	var o orderLedger
	if _, err := tx.ExecContext(ctx, `INSERT INTO order_ledger (order_no, shop_id, created_at, updated_at)
VALUES (?, ?, UTC_TIMESTAMP(3), UTC_TIMESTAMP(3)) ON DUPLICATE KEY UPDATE order_no=order_no`, orderNo, shop); err != nil {
		return o, err
	}
	var owner int64
	if err := tx.QueryRowContext(ctx, `SELECT shop_id, settle_payload, refunded_cents FROM order_ledger WHERE order_no=? FOR UPDATE`, orderNo).
		Scan(&owner, &o.payload, &o.refunded); err != nil {
		return o, err
	}
	if owner != shop {
		return o, errs.Business("ORDER_MISMATCH", "订单号与店铺不一致")
	}
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM journal_batch WHERE biz_type='order_completed' AND biz_no=?)`, orderNo).Scan(&o.settled)
	return o, err
}

// debit 是从商家资金扣出、转入 credit 的一笔。
type debit struct {
	amount int64
	credit accountRef
}

// lockMerchantBalances 按记账锁顺序固定待结算和可提现余额，直到事务结束。
func (s *Service) lockMerchantBalances(ctx context.Context, tx *sql.Tx, shop int64) (ids, balances [2]int64, err error) {
	for i, typ := range []string{accMerchantPending, accMerchantAvail} {
		id, err := s.ensureAccount(ctx, tx, accountRef{ownerMerchant, shop, typ})
		if err != nil {
			return ids, balances, err
		}
		ids[i] = id
		if err := tx.QueryRowContext(ctx, `SELECT balance_cents FROM account WHERE id=? FOR UPDATE`, id).Scan(&balances[i]); err != nil {
			return ids, balances, err
		}
	}
	return ids, balances, nil
}

// merchantDebit 通常先用待结算，再用可提现。已在结算批次中释放的订单退款先扣可提现，
// 不足再扣待结算，仍不足则记为待结算欠款。调用方持有两类余额的锁。
func merchantDebit(shop, pendingBal, availBal int64, availableFirst bool, debits ...debit) []entry {
	pending, avail := accountRef{ownerMerchant, shop, accMerchantPending}, accountRef{ownerMerchant, shop, accMerchantAvail}
	list := []entry{}
	for _, d := range debits {
		var fromPending, fromAvail int64
		if availableFirst {
			fromAvail = min(d.amount, max(availBal, 0))
			fromPending = min(d.amount-fromAvail, max(pendingBal, 0))
		} else {
			fromPending = min(d.amount, max(pendingBal, 0))
			fromAvail = min(d.amount-fromPending, max(availBal, 0))
		}
		owed := d.amount - fromPending - fromAvail
		pendingBal -= fromPending + owed
		availBal -= fromAvail
		if fromPending+owed > 0 {
			list = append(list, entry{debit: pending, credit: d.credit, amount: fromPending + owed, overdraft: owed > 0})
		}
		if fromAvail > 0 {
			list = append(list, entry{debit: avail, credit: d.credit, amount: fromAvail})
		}
	}
	return list
}

// subsidyShare 累计退款 refunded 对应应冲回的平台券补贴：subsidy × min(refunded, goods) / goods，向下取整。
// goods 为商品实付（实付 − 运费）：可退上限按订单行实付计算、不含运费，商品全部退款时冲回合计恰好等于补贴；
// 每笔退款冲回“累计后 − 累计前”，退到运费部分不再冲回。
func subsidyShare(subsidy, refunded, goods int64) int64 {
	hi, lo := bits.Mul64(uint64(subsidy), uint64(min(refunded, goods)))
	q, _ := bits.Div64(hi, lo, uint64(goods))
	return int64(q)
}

// parseSettledPayload 兼容运费字段引入前后的完成入账快照。
func parseSettledPayload(payload string) (pay, subsidy, commission, shipping int64, err error) {
	if strings.Count(payload, "/") == 2 {
		_, err = fmt.Sscanf(payload, "%d/%d/%d", &pay, &subsidy, &commission)
	} else {
		_, err = fmt.Sscanf(payload, "%d/%d/%d/%d", &pay, &subsidy, &commission, &shipping)
	}
	return
}

// settledAmounts 已入账订单的实付、平台补贴与运费：取入账请求内容。
// 运费字段之前入账的订单（内容为 实付/补贴/佣金）与迁移 0004 之前入账的订单（没有请求内容，按入账分录汇总实付与补贴，
// 当时没有入账前退款）运费记 0：它们入账时按实付比例少转补贴，入账后的退款沿用同一比例，补贴收回合计才与入账一致。
func settledAmounts(ctx context.Context, tx *sql.Tx, orderNo, payload string) (pay, subsidy, shipping int64, err error) {
	if payload != "" {
		pay, subsidy, _, shipping, err = parseSettledPayload(payload)
		if err != nil {
			return 0, 0, 0, fmt.Errorf("settlement: 订单 %s 的入账内容 %q: %w", orderNo, payload, err)
		}
		return pay, subsidy, shipping, nil
	}
	err = tx.QueryRowContext(ctx, `SELECT COALESCE(SUM(IF(a.type=?, e.amount_cents, 0)), 0), COALESCE(SUM(IF(a.type=?, e.amount_cents, 0)), 0)
FROM journal_entry e JOIN account a ON a.id=e.debit_account WHERE e.biz_type='order_completed' AND e.biz_no=?`,
		accPaidClearing, accPlatformSubsidy, orderNo).Scan(&pay, &subsidy)
	return pay, subsidy, 0, err
}

func validRefund(req *settlement.AftersaleRefundReq) error {
	if req.GetAsNo() == "" || req.GetOrderNo() == "" || req.GetShopId() <= 0 || req.GetAmountCents() <= 0 || req.GetAmountCents() > maxEntryAmount {
		return errs.Invalid("售后退款参数不合法")
	}
	return nil
}

// loadRefund 读取售后单已确定的资金来源；同一售后单的订单、店铺或金额不一致返回载荷冲突。
func loadRefund(ctx context.Context, tx *sql.Tx, req *settlement.AftersaleRefundReq) (string, bool, error) {
	var orderNo, source string
	var shop, amount int64
	err := tx.QueryRowContext(ctx, `SELECT order_no, shop_id, amount_cents, source FROM aftersale_refund WHERE as_no=? FOR UPDATE`, req.GetAsNo()).
		Scan(&orderNo, &shop, &amount, &source)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if orderNo != req.GetOrderNo() || shop != req.GetShopId() || amount != req.GetAmountCents() {
		return "", false, errs.Business("PAYLOAD_MISMATCH", "同一售后单的退款内容不一致")
	}
	return source, true, nil
}

// FreezeAftersaleRefund 退款 Saga 第一步：锁定退款资金（按 as_no 幂等）。在订单锁内判断订单是否已完成入账：
// 未入账时这笔钱还在平台收款清算，转入退款清算并累计到订单的入账前退款，入账时从商家部分扣除、少转对应补贴，不动商家账户；
// 已入账时冻结商家资金并按比例冲回补贴；批次已释放的订单优先扣可提现。
func (s *Service) FreezeAftersaleRefund(ctx context.Context, req *settlement.AftersaleRefundReq) (*settlement.PostEntriesResp, error) {
	if err := validRefund(req); err != nil {
		return nil, err
	}
	shop, amount := req.GetShopId(), req.GetAmountCents()
	var applied bool
	err := s.ledgerTx(ctx, func(tx *sql.Tx) error {
		applied = false
		o, err := s.lockOrder(ctx, tx, req.GetOrderNo(), shop)
		if err != nil {
			return err
		}
		if _, found, err := loadRefund(ctx, tx, req); err != nil || found {
			return err
		}
		source := sourcePlatform
		list := []entry{{debit: accountRef{ownerPlatform, platformOwnerID, accPaidClearing}, credit: accountRef{ownerPlatform, platformOwnerID, accRefundClearing}, amount: amount}}
		if o.settled {
			source = sourceMerchant
			pay, subsidy, shipping, err := settledAmounts(ctx, tx, req.GetOrderNo(), o.payload)
			if err != nil {
				return err
			}
			var before int64
			if err := tx.QueryRowContext(ctx, `SELECT COALESCE(SUM(amount_cents), 0) FROM aftersale_refund WHERE order_no=?`, req.GetOrderNo()).Scan(&before); err != nil {
				return err
			}
			if before+amount > pay {
				return errs.Business("REFUND_EXCEEDS_PAY", fmt.Sprintf("累计退款 %d 分超过实付 %d 分", before+amount, pay))
			}
			// 退款金额冻结待出账；按比例收回的平台券补贴直接退回平台补贴账户，不由商家承担。
			debits := []debit{{amount, accountRef{ownerMerchant, shop, accMerchantFrozen}}}
			if back := subsidyShare(subsidy, before+amount, pay-shipping) - subsidyShare(subsidy, before, pay-shipping); back > 0 {
				debits = append(debits, debit{back, accountRef{ownerPlatform, platformOwnerID, accPlatformSubsidy}})
			}
			_, balances, err := s.lockMerchantBalances(ctx, tx, shop)
			if err != nil {
				return err
			}
			// 批次审批以同一账户锁串行，账务与批准明细一起提交。取锁后用 READ COMMITTED 读明细，
			// 无须反向锁住审核行（审核先锁批次行，再锁账户）。
			var released bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS(
  SELECT 1 FROM settlement_cycle k JOIN settlement_cycle_item i ON i.cycle_id=k.id
  WHERE k.shop_id=? AND k.status=? AND i.order_no=? AND i.hold_reason=''
)`, shop, cycleApproved, req.GetOrderNo()).Scan(&released); err != nil {
				return err
			}
			list = merchantDebit(shop, balances[0], balances[1], released, debits...)
		} else if _, err := tx.ExecContext(ctx, `UPDATE order_ledger SET refunded_cents=refunded_cents+?, updated_at=UTC_TIMESTAMP(3) WHERE order_no=?`,
			amount, req.GetOrderNo()); err != nil {
			return err
		}
		if applied, err = s.applyInTx(ctx, tx, "aftersale_freeze", req.GetAsNo(), entriesFingerprint(list), list); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO aftersale_refund (as_no, order_no, shop_id, amount_cents, source, created_at)
VALUES (?, ?, ?, ?, ?, UTC_TIMESTAMP(3))`, req.GetAsNo(), req.GetOrderNo(), shop, amount, source)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("settlement: 冻结售后退款 %s: %w", req.GetAsNo(), err)
	}
	return &settlement.PostEntriesResp{Applied: applied}, nil
}

// PostAftersaleRefund 退款 Saga 第三步：支付退款成功后出账（按 as_no 幂等），按冻结时确定的来源记账：
// 平台收款清算来源：退款清算 → 通道清算；商家来源：商家冻结 → 退款清算 → 通道清算。
func (s *Service) PostAftersaleRefund(ctx context.Context, req *settlement.AftersaleRefundReq) (*settlement.PostEntriesResp, error) {
	if err := validRefund(req); err != nil {
		return nil, err
	}
	var applied bool
	err := s.ledgerTx(ctx, func(tx *sql.Tx) error {
		applied = false
		source, found, err := loadRefund(ctx, tx, req)
		if err != nil {
			return err
		}
		if !found {
			return errs.Business("REFUND_NOT_FROZEN", "售后退款资金尚未冻结")
		}
		refund := accountRef{ownerPlatform, platformOwnerID, accRefundClearing}
		list := []entry{{debit: refund, credit: accountRef{ownerPlatform, platformOwnerID, accChannelClearing}, amount: req.GetAmountCents()}}
		if source == sourceMerchant {
			list = append([]entry{{debit: accountRef{ownerMerchant, req.GetShopId(), accMerchantFrozen}, credit: refund, amount: req.GetAmountCents()}}, list...)
		}
		applied, err = s.applyInTx(ctx, tx, "aftersale_refund", req.GetAsNo(), entriesFingerprint(list), list)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("settlement: 售后退款出账 %s: %w", req.GetAsNo(), err)
	}
	return &settlement.PostEntriesResp{Applied: applied}, nil
}
