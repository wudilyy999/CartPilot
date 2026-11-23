package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/settlement"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
)

func cycleView(b CycleBatch) *settlement.SettlementCycle {
	out := &settlement.SettlementCycle{
		Id: b.ID, ShopId: b.ShopID, CutoffAtMs: b.Cutoff.UnixMilli(),
		Status: b.Status, AmountCents: b.AmountCents,
	}
	if b.ReviewRequestID.Valid {
		out.ReviewRequestId = &b.ReviewRequestID.String
		out.ReviewerId = &b.ReviewerID.Int64
		out.ReviewedAtMs = new(b.ReviewedAt.Time.UnixMilli())
	}
	return out
}

func (s *Service) settlementCutoff(ctx context.Context) (time.Time, error) {
	var now time.Time
	if err := s.db.QueryRowContext(ctx, `SELECT UTC_TIMESTAMP(3)`).Scan(&now); err != nil {
		return time.Time{}, err
	}
	return currentCycleCutoff(now), nil
}

func (s *Service) GenerateSettlementCycle(ctx context.Context, req *settlement.CycleShopReq) (*settlement.SettlementCycle, error) {
	shop := req.GetShopId()
	if shop <= 0 {
		return nil, errs.InvalidField("shop_id", "店铺 ID 不合法")
	}
	if s.cyclesPaused {
		return nil, cyclePaused
	}
	writer := s.cycleWriter(ctx, shop)
	if writer == nil {
		return nil, cycleUnavailable
	}
	cutoff, err := s.settlementCutoff(ctx)
	if err != nil {
		return nil, err
	}
	batch, err := s.generateCycle(ctx, writer, shop, cutoff)
	if err != nil {
		return nil, err
	}
	return cycleView(batch), nil
}

func (s *Service) ListSettlementCycles(ctx context.Context, req *settlement.SettlementCyclesReq) (*settlement.SettlementCycles, error) {
	page, size := req.GetPage(), req.GetPageSize()
	if page < 1 || page > 10000 || size < 1 || size > 100 {
		return nil, errs.Invalid("结算批次分页参数不合法")
	}
	where := " WHERE 1=1"
	var args []any
	switch status := req.GetStatus(); status {
	case cyclePending, cycleEmpty, cycleApproved, cycleRejected:
		where += " AND status=?"
		args = append(args, status)
	case "":
	default:
		return nil, errs.InvalidField("status", "结算批次状态不合法")
	}
	if req.IsSetShopId() {
		if req.GetShopId() <= 0 {
			return nil, errs.InvalidField("shop_id", "店铺 ID 不合法")
		}
		where += " AND shop_id=?"
		args = append(args, req.GetShopId())
	}

	out := &settlement.SettlementCycles{Items: []*settlement.SettlementCycle{}}
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM settlement_cycle"+where, args...).Scan(&out.Total); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, cycleSelect+where+" ORDER BY id DESC LIMIT ? OFFSET ?", append(args, size, (page-1)*size)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		b, err := scanCycle(rows)
		if err != nil {
			return nil, err
		}
		out.Items = append(out.Items, cycleView(b))
	}
	return out, rows.Err()
}

func (s *Service) GetSettlementCycle(ctx context.Context, req *settlement.CycleDetailReq) (*settlement.SettlementCycleDetail, error) {
	id, shop, size, after := req.GetId(), req.GetShopId(), int(req.GetPageSize()), req.GetAfterOrderNo()
	if id <= 0 || shop <= 0 || size < 1 || size > 100 || len(after) > 64 {
		return nil, errs.Invalid("结算批次明细参数不合法")
	}
	batch, err := scanCycle(s.db.QueryRowContext(ctx, cycleSelect+" WHERE id=? AND shop_id=?", id, shop))
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT order_no, amount_cents, hold_reason FROM settlement_cycle_item
WHERE cycle_id=? AND order_no>? ORDER BY order_no LIMIT ?`, id, after, size+1)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := &settlement.SettlementCycleDetail{Batch: cycleView(batch), Items: []*settlement.SettlementCycleItem{}}
	for rows.Next() {
		if len(out.Items) == size {
			out.NextOrderNo = &out.Items[size-1].OrderNo
			break
		}
		item := &settlement.SettlementCycleItem{}
		var reason string
		if err := rows.Scan(&item.OrderNo, &item.AmountCents, &reason); err != nil {
			return nil, err
		}
		if reason != "" {
			item.HoldReason = &reason
		}
		out.Items = append(out.Items, item)
	}
	return out, rows.Err()
}

func (s *Service) DecideSettlementCycle(ctx context.Context, req *settlement.CycleDecisionReq) (*settlement.SettlementCycle, error) {
	decision := req.GetDecision()
	if decision != "approve" && decision != "reject" {
		return nil, errs.InvalidField("decision", "需要 approve 或 reject")
	}
	batch, err := s.reviewCycle(ctx, s.cycleWriter(ctx, req.GetShopId()), CycleReview{
		ID: req.GetId(), ShopID: req.GetShopId(), ReviewerID: req.GetReviewerId(),
		RequestID: req.GetReviewRequestId(), Approve: decision == "approve",
	})
	if err != nil {
		return nil, err
	}
	return cycleView(batch), nil
}

func (s *Service) GetSettlementCycleByReview(ctx context.Context, req *settlement.CycleReviewReq) (*settlement.SettlementCycle, error) {
	if !validReviewRequestID(req.GetReviewRequestId()) {
		return nil, errs.InvalidField("review_request_id", "需要原审计请求号（UUIDv4）")
	}
	batch, err := scanCycle(s.db.QueryRowContext(ctx, cycleSelect+" WHERE review_request_id=?", req.GetReviewRequestId()))
	if err != nil {
		return nil, err
	}
	return cycleView(batch), nil
}

// RunSettlementCycles 处理最新已开启的窗口。成功固化的批次由唯一键保护，失败店铺在同窗续跑。
func (s *Service) RunSettlementCycles(ctx context.Context, log *slog.Logger) error {
	if s.cyclesPaused {
		return cyclePaused
	}
	if s.cycleSources == nil {
		return cycleUnavailable
	}
	cutoff, err := s.settlementCutoff(ctx)
	if err != nil {
		return err
	}
	const size = 100
	var after int64
	var generated, failed int
	for {
		rows, err := s.db.QueryContext(ctx, `SELECT l.shop_id FROM shop_status l
JOIN `+s.cycleSources.merchant+`.shop m ON m.id=l.shop_id AND m.status='active' AND m.state_version>0
LEFT JOIN settlement_cycle b ON b.shop_id=l.shop_id AND b.cutoff_at=?
WHERE l.shop_id>? AND l.status='active' AND l.state_version>0 AND b.id IS NULL
ORDER BY l.shop_id LIMIT ?`, cutoff, after, size)
		if err != nil {
			return err
		}
		shops := make([]int64, 0, size)
		for rows.Next() {
			var shop int64
			if err := rows.Scan(&shop); err != nil {
				rows.Close()
				return err
			}
			shops = append(shops, shop)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		for _, shop := range shops {
			if err := ctx.Err(); err != nil {
				return err
			}
			shopCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			_, err := s.generateCycle(shopCtx, s.cycleWriter(shopCtx, shop), shop, cutoff)
			cancel()
			if err == nil {
				generated++
			} else if !errors.Is(err, context.Canceled) {
				failed++
				log.WarnContext(ctx, "结算批次生成待重试", "shop_id", shop, "cutoff_at", cutoff, "err", err)
			}
			after = shop
		}
		if len(shops) < size {
			if ctx.Err() == nil && failed > 0 {
				return fmt.Errorf("结算窗口 %s：生成 %d 家，失败 %d 家", cutoff.Format(time.RFC3339), generated, failed)
			}
			return ctx.Err()
		}
	}
}
