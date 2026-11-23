package service

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/settlement"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
)

var withdrawalPayloadMismatch = errs.Business("PAYLOAD_MISMATCH", "同一提现请求的金额不一致")

func scanWithdrawal(row interface{ Scan(...any) error }) (*settlement.Withdrawal, error) {
	var out settlement.Withdrawal
	var created time.Time
	if err := row.Scan(&out.Id, &out.AmountCents, &out.Status, &created); err != nil {
		return nil, err
	}
	out.CreatedAtMs = created.UnixMilli()
	return &out, nil
}

// GetWithdrawalByRequest 仅按店铺和原始领域业务号核对；同键不同金额一律拒绝。
func (s *Service) GetWithdrawalByRequest(ctx context.Context, req *settlement.WithdrawReq) (*settlement.Withdrawal, error) {
	out, err := scanWithdrawal(s.db.QueryRowContext(ctx, `SELECT id, amount_cents, status, created_at
FROM withdrawal WHERE shop_id=? AND idempotency_key=?`, req.GetShopId(), req.GetBizNo()))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errs.NotFound
	}
	if err != nil {
		return nil, err
	}
	if out.GetAmountCents() != req.GetAmountCents() {
		return nil, withdrawalPayloadMismatch
	}
	return out, nil
}

func (s *Service) ListShopWithdrawals(ctx context.Context, req *settlement.ShopWithdrawalsReq) (*settlement.ShopWithdrawals, error) {
	page, size := int(req.GetPage()), int(req.GetPageSize())
	if req.GetShopId() <= 0 || page < 1 || page > 10000 || size < 1 || size > 100 {
		return nil, errs.Invalid("店铺或分页参数不合法")
	}
	out := &settlement.ShopWithdrawals{Items: []*settlement.Withdrawal{}}
	err := store.ReadSnapshot(ctx, s.db, func(tx *sql.Tx) error {
		var pending int64
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(status='frozen'), 0) FROM withdrawal WHERE shop_id=?`,
			req.GetShopId()).Scan(&out.Total, &pending); err != nil {
			return err
		}
		out.PendingReviewCount = &pending
		rows, err := tx.QueryContext(ctx, `SELECT id, amount_cents, status, created_at FROM withdrawal
WHERE shop_id=? ORDER BY id DESC LIMIT ? OFFSET ?`, req.GetShopId(), size, (page-1)*size)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			row, err := scanWithdrawal(rows)
			if err != nil {
				return err
			}
			out.Items = append(out.Items, row)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
