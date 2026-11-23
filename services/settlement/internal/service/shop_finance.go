package service

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/settlement"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
)

// 一笔店内划转在两个账户各有一行。先按账户倒推余额，再筛类型和游标，避免筛选改变历史余额。
const shopLedgerSQL = `WITH shop_accounts AS (
 SELECT id,type,balance_cents FROM account WHERE owner_type='merchant' AND owner_id=?
 AND type IN ('merchant_pending','merchant_available','merchant_frozen')
), legs AS (
 SELECT j.id,j.created_at,j.biz_no,j.biz_type,a.id account_id,a.type,a.balance_cents,-j.amount_cents delta,0 side,c.type counter_type
 FROM shop_accounts a JOIN journal_entry j ON j.debit_account=a.id JOIN account c ON c.id=j.credit_account
 UNION ALL
 SELECT j.id,j.created_at,j.biz_no,j.biz_type,a.id,a.type,a.balance_cents,j.amount_cents,1,d.type
 FROM shop_accounts a JOIN journal_entry j ON j.credit_account=a.id JOIN account d ON d.id=j.debit_account
), history AS (
 SELECT legs.*,balance_cents-COALESCE(SUM(delta) OVER (PARTITION BY account_id ORDER BY created_at DESC,id DESC,side DESC
 ROWS BETWEEN UNBOUNDED PRECEDING AND 1 PRECEDING),0) AS balance_after,
 CASE WHEN biz_type IN ('withdrawal','payout') THEN 'withdraw'
      WHEN biz_type IN ('withdrawal_reject','payout_return') THEN 'withdraw_return'
      WHEN biz_type IN ('settlement','settlement_cycle') THEN 'settlement'
      WHEN counter_type='platform_subsidy' THEN 'subsidy'
      WHEN biz_type IN ('aftersale_freeze','aftersale_refund') THEN 'refund'
      WHEN counter_type='platform_commission' THEN 'commission'
      WHEN biz_type='order_completed' THEN 'order_settle'
      ELSE 'adjustment' END AS entry_type FROM legs
)
SELECT id,created_at,biz_no,entry_type,type,delta,balance_after,side FROM history WHERE 1=1`

func (s *Service) ListShopLedger(ctx context.Context, req *settlement.ShopLedgerReq) (*settlement.ShopLedger, error) {
	if req.ShopId <= 0 || req.PageSize < 1 || req.PageSize > 100 {
		return nil, errs.Invalid("店铺或流水分页无效")
	}
	query := shopLedgerSQL
	args := []any{req.ShopId}
	switch typ := req.GetEntryType(); typ {
	case "":
	case "withdraw", "withdraw_return", "settlement", "subsidy", "refund", "commission", "order_settle", "adjustment":
		query += " AND entry_type=?"
		args = append(args, typ)
	default:
		return nil, errs.InvalidField("type", "未知流水类型")
	}
	if cursor := req.GetCursor(); cursor != "" {
		var ms, id int64
		var side int
		_, err := fmt.Sscanf(cursor, "%d.%d.%d", &ms, &id, &side)
		if err != nil || ms <= 0 || id <= 0 || (side != 0 && side != 1) || cursor != fmt.Sprintf("%d.%d.%d", ms, id, side) {
			return nil, errs.InvalidField("cursor", "流水游标无效")
		}
		query += " AND (created_at,id,side)<(?,?,?)"
		args = append(args, time.UnixMilli(ms).UTC(), id, side)
	}
	rows, err := s.db.QueryContext(ctx, query+" ORDER BY created_at DESC,id DESC,side DESC LIMIT ?", append(args, req.PageSize+1)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := &settlement.ShopLedger{Items: []*settlement.ShopLedgerEntry{}}
	var cursor string
	for rows.Next() {
		if len(out.Items) == int(req.PageSize) {
			out.NextCursor = &cursor
			break
		}
		var row settlement.ShopLedgerEntry
		var at time.Time
		var id int64
		var side int
		if err := rows.Scan(&id, &at, &row.BizNo, &row.EntryType, &row.Account, &row.AmountCents, &row.BalanceAfterCents, &side); err != nil {
			return nil, err
		}
		row.TimeMs = at.UnixMilli()
		row.Id = fmt.Sprintf("%d.%d", id, side)
		row.Account = strings.TrimPrefix(row.Account, "merchant_")
		cursor = strconv.FormatInt(row.TimeMs, 10) + "." + row.Id
		out.Items = append(out.Items, &row)
	}
	return out, rows.Err()
}

// 已入选的周期条目具有不可变的订单入账载荷和周期净额。按原入账公式还原该窗口的
// 退款本金和剩余补贴，避免后续退款改写历史账单。退款每增加一分，净额至少减少一分，解唯一。
func statementLine(no, payload string, net int64) (*settlement.StatementLine, error) {
	pay, subsidy, commission, shipping, err := parseSettledPayload(payload)
	if err != nil {
		return nil, fmt.Errorf("订单 %s 入账快照: %w", no, err)
	}
	line := &settlement.StatementLine{OrderNo: no, SettleCents: net, PayCents: pay, CommissionCents: commission}
	goods := line.PayCents - shipping
	if goods <= 0 {
		return nil, fmt.Errorf("订单 %s 入账快照商品金额无效", no)
	}
	lo, hi := int64(0), line.PayCents
	for lo <= hi {
		refund := lo + (hi-lo)/2
		kept := subsidy - subsidyShare(subsidy, refund, goods)
		switch amount := line.PayCents - refund + kept - line.CommissionCents; {
		case amount == net:
			line.RefundCents = refund
			line.SubsidyCents = kept
			return line, nil
		case amount > net:
			lo = refund + 1
		default:
			hi = refund - 1
		}
	}
	return nil, fmt.Errorf("订单 %s 周期净额与入账快照不符", no)
}

const shopStatementRows = `SELECT i.cycle_id,i.order_no,l.settle_payload,i.amount_cents FROM settlement_cycle_item i
 JOIN settlement_cycle k ON k.id=i.cycle_id
 LEFT JOIN order_ledger l ON l.shop_id=k.shop_id AND l.order_no=i.order_no
 WHERE k.shop_id=? AND k.status IN ('pending_review','approved') AND i.hold_reason=''`

func scanStatementLine(rows *sql.Rows) (int64, *settlement.StatementLine, error) {
	var cycle, net int64
	var no, payload string
	if err := rows.Scan(&cycle, &no, &payload, &net); err != nil {
		return 0, nil, err
	}
	line, err := statementLine(no, payload, net)
	return cycle, line, err
}

func (s *Service) ListShopStatements(ctx context.Context, req *settlement.ShopStatementsReq) (*settlement.ShopStatements, error) {
	if req.ShopId <= 0 || req.Page < 1 || req.Page > 10000 || req.PageSize < 1 || req.PageSize > 100 || req.IsSetId() && req.GetId() <= 0 {
		return nil, errs.Invalid("店铺、结算单号或分页无效")
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	where := " FROM settlement_cycle WHERE shop_id=? AND status IN ('pending_review','approved')"
	args := []any{req.ShopId}
	if req.IsSetId() {
		where += " AND id=?"
		args = append(args, req.GetId())
	}
	out := &settlement.ShopStatements{Items: []*settlement.ShopStatement{}}
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*)"+where, args...).Scan(&out.Total); err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, "SELECT id,cutoff_at,status,amount_cents,reviewed_at"+where+" ORDER BY cutoff_at DESC,id DESC LIMIT ? OFFSET ?", append(args, req.PageSize, (req.Page-1)*req.PageSize)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	headers := make(map[int64]*settlement.ShopStatement)
	lineArgs := []any{req.ShopId}
	for rows.Next() {
		var item settlement.ShopStatement
		var cutoff time.Time
		var reviewed sql.NullTime
		if err := rows.Scan(&item.Id, &cutoff, &item.Status, &item.NetCents, &reviewed); err != nil {
			return nil, err
		}
		item.CutoffAtMs = cutoff.UnixMilli()
		if item.Status == cycleApproved {
			item.Status = "settled"
			item.SettledAtMs = new(reviewed.Time.UnixMilli())
		}
		headers[item.Id] = &item
		lineArgs = append(lineArgs, item.Id)
		out.Items = append(out.Items, &item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(headers) > 0 {
		placeholders := strings.TrimSuffix(strings.Repeat("?,", len(headers)), ",")
		lines, err := tx.QueryContext(ctx, shopStatementRows+" AND i.cycle_id IN ("+placeholders+")", lineArgs...)
		if err != nil {
			return nil, err
		}
		defer lines.Close()
		for lines.Next() {
			cycle, line, err := scanStatementLine(lines)
			if err != nil {
				return nil, err
			}
			h := headers[cycle]
			h.OrderCount++
			h.GrossCents += line.PayCents
			h.CommissionCents += line.CommissionCents
			h.RefundCents += line.RefundCents
			h.SubsidyCents += line.SubsidyCents
		}
		if err := lines.Err(); err != nil {
			return nil, err
		}
		for _, h := range out.Items {
			if h.GrossCents+h.SubsidyCents-h.CommissionCents-h.RefundCents != h.NetCents {
				return nil, fmt.Errorf("结算单 %d 金额与订单明细不符", h.Id)
			}
		}
	}
	return out, tx.Commit()
}

func (s *Service) ListShopStatementLines(ctx context.Context, req *settlement.CycleDetailReq) (*settlement.StatementLines, error) {
	if req.ShopId <= 0 || req.Id <= 0 || req.PageSize < 1 || req.PageSize > 100 || len(req.GetAfterOrderNo()) > 64 {
		return nil, errs.Invalid("店铺、结算单号或明细分页无效")
	}
	rows, err := s.db.QueryContext(ctx, shopStatementRows+" AND i.cycle_id=? AND i.order_no>? ORDER BY i.order_no LIMIT ?", req.ShopId, req.Id, req.GetAfterOrderNo(), req.PageSize+1)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := &settlement.StatementLines{Items: []*settlement.StatementLine{}}
	for rows.Next() {
		if len(out.Items) == int(req.PageSize) {
			out.NextOrderNo = &out.Items[len(out.Items)-1].OrderNo
			break
		}
		_, line, err := scanStatementLine(rows)
		if err != nil {
			return nil, err
		}
		out.Items = append(out.Items, line)
	}
	return out, rows.Err()
}
