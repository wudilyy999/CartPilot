package service

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/services/payment/mockchannel"
	"github.com/Zesadv7/voyacart-agent/services/payment/mockpayout"
)

type Payouts struct {
	Settlement *Service
	Channel    *mockpayout.Client
	Log        *slog.Logger
}

// Run 按单号翻页，单笔失败留待下轮恢复，不阻塞其后的单据。
func (p *Payouts) Run(ctx context.Context) error {
	var after int64
	for {
		rows, err := p.Settlement.db.QueryContext(ctx, `SELECT id FROM withdrawal WHERE status IN ('approved','paying') AND id>? ORDER BY id LIMIT 100`, after)
		if err != nil {
			return err
		}
		var ids []int64
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				return errors.Join(err, rows.Close())
			}
			ids = append(ids, id)
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return err
		}
		for _, id := range ids {
			if err := p.dispatch(ctx, id); err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				p.Log.WarnContext(ctx, "打款待核对", "withdrawal_id", id, "err", err)
			}
		}
		if len(ids) < 100 {
			return nil
		}
		after = ids[len(ids)-1]
	}
}

func (p *Payouts) dispatch(ctx context.Context, id int64) error {
	// 先受理审核结果。已有 paying 单应先查通道，店铺后来冻结也可确认原流水。
	order, err := p.lockOrder(ctx, id, false)
	if err != nil || order == nil {
		return err
	}
	fact, err := p.Channel.Lookup(ctx, id)
	if err != nil {
		return err
	}
	if fact != nil {
		return p.Settlement.finishPayout(ctx, *fact)
	}
	// 空流水只反映查单时点。发送前复核一次，首次受理仍由 paymock 在写流水的事务内裁决。
	order, err = p.lockOrder(ctx, id, true)
	if err != nil || order == nil {
		return err
	}
	return p.Channel.Submit(ctx, *order)
}

func (p *Payouts) lockOrder(ctx context.Context, id int64, beforeSubmit bool) (*mockpayout.Order, error) {
	s := p.Settlement
	var order mockpayout.Order
	var status string
	err := s.ledgerTx(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `SELECT id,shop_id,amount_cents,review_request_id,status FROM withdrawal WHERE id=? FOR UPDATE`, id).
			Scan(&order.ID, &order.Shop, &order.Amount, &order.Review, &status); err != nil {
			return err
		}
		if status != "approved" && !(beforeSubmit && status == "paying") {
			return nil
		}
		if err := lockLocalActiveShop(ctx, tx, order.Shop); err != nil {
			return err
		}
		if s.cycleSources != nil {
			if err := s.cycleSources.lockActiveShop(ctx, tx, order.Shop); err != nil {
				return err
			}
		}
		if status == "approved" {
			_, err := tx.ExecContext(ctx, `UPDATE withdrawal SET status='paying' WHERE id=?`, id)
			return err
		}
		return nil
	})
	if err != nil || (status != "paying" && status != "approved") {
		return nil, err
	}
	return &order, nil
}

func (p *Payouts) Notify(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 2048))
	if err != nil {
		http.Error(w, "回执过大或不完整", 400)
		return
	}
	sig, err := hex.DecodeString(r.Header.Get(mockchannel.SignatureHeader))
	if err != nil || !ed25519.Verify(p.Channel.Public, mockpayout.NotifyMessage(body), sig) {
		http.Error(w, "回执验签失败", 403)
		return
	}
	var received mockpayout.Fact
	if json.Unmarshal(body, &received) != nil || !received.Valid() {
		http.Error(w, "回执无效", 400)
		return
	}
	trusted, err := p.Channel.Lookup(r.Context(), received.ID)
	if err != nil {
		p.Log.Warn("回执原单查询失败", "err", err)
		http.Error(w, "待核对通道原单", 503)
		return
	}
	if trusted == nil || *trusted != received {
		http.Error(w, "回执与通道原单不符", 409)
		return
	}
	if err := p.Settlement.finishPayout(r.Context(), received); err != nil {
		p.Log.Warn("打款回执未入账", "withdrawal_id", received.ID, "err", err)
		http.Error(w, "打款未入账", 409)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) finishPayout(ctx context.Context, f mockpayout.Fact) error {
	return s.ledgerTx(ctx, func(tx *sql.Tx) error {
		var original mockpayout.Order
		var status string
		var txn sql.NullString
		var finished sql.NullTime
		err := tx.QueryRowContext(ctx, `SELECT id,shop_id,amount_cents,review_request_id,status,payout_txn_no,payout_finished_at FROM withdrawal WHERE id=? FOR UPDATE`, f.ID).
			Scan(&original.ID, &original.Shop, &original.Amount, &original.Review, &status, &txn, &finished)
		if err != nil {
			return err
		}
		if original != f.Order {
			return fmt.Errorf("回执与已审核提现原单不符")
		}
		if status == f.Status && txn.String == f.Transaction && finished.Valid && finished.Time.UnixMilli() == f.FinishedMS {
			return nil
		}
		if status != "paying" {
			return errs.Conflict(status)
		}
		bizType := "payout"
		credit := accountRef{ownerPlatform, platformOwnerID, accPayoutClearing}
		if f.Status == "failed" {
			bizType = "payout_return"
			credit = accountRef{ownerMerchant, f.Shop, accMerchantAvail}
		}
		list := []entry{{debit: accountRef{ownerMerchant, f.Shop, accMerchantFrozen}, credit: credit, amount: f.Amount}}
		if _, err := s.applyInTx(ctx, tx, bizType, strconv.FormatInt(f.ID, 10), entriesFingerprint(list), list); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE withdrawal SET status=?,payout_txn_no=?,payout_finished_at=? WHERE id=?`, f.Status, f.Transaction, time.UnixMilli(f.FinishedMS).UTC(), f.ID)
		return err
	})
}
