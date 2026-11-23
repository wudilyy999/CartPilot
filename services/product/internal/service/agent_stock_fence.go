package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/inventory"
	"github.com/Zesadv7/voyacart-agent/api/gen/product"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
)

// ExecuteAgentStockFenced 先在商品事务中登记持久事实约束，原库存回执终态后释放。
// 确认期间其他商品写入通过数据库触发器拒绝改变已核对事实；进程中断仍保留约束。
func (s *Service) ExecuteAgentStockFenced(ctx context.Context, req *product.AgentStockFenceReq) (*inventory.AgentStockReceipt, error) {
	adjustment, facts := req.GetAdjustment(), req.GetFacts()
	ref := adjustment.GetRef()
	if ref == nil || ref.GetShopId() <= 0 || len(facts) == 0 || len(facts) > 100 || len(facts) != len(adjustment.GetLines()) || adjustment.GetPreconditionStatus() != "" || adjustment.GetLeaseUntilMs() != 0 {
		return nil, errs.Invalid("库存商品快照不合法")
	}
	byID := make(map[int64]*product.AgentStockCatalogFact, len(facts))
	spus := make([]int64, 0, len(facts))
	ids := make([]int64, 0, len(facts))
	for _, fact := range facts {
		if fact.GetSkuId() <= 0 || fact.GetSpuId() <= 0 || fact.GetVersion() <= 0 || byID[fact.GetSkuId()] != nil {
			return nil, errs.Invalid("商品规格快照不合法")
		}
		byID[fact.GetSkuId()] = fact
		spus = append(spus, fact.GetSpuId())
		ids = append(ids, fact.GetSkuId())
	}
	for _, line := range adjustment.GetLines() {
		if byID[line.GetSkuId()] == nil {
			return nil, errs.Invalid("商品与库存快照不一致")
		}
	}
	slices.Sort(spus)
	spus = slices.Compact(spus)
	slices.Sort(ids)
	work, cancel := context.WithTimeout(context.WithoutCancel(ctx), 8*time.Second)
	defer cancel()
	lockCtx, lockCancel := context.WithTimeout(work, 2*time.Second)
	defer lockCancel()
	var claimed, existing bool
	status := "stale"
	err := store.Tx(work, s.db, func(tx *sql.Tx) error {
		var state string
		err := tx.QueryRowContext(lockCtx, `SELECT status FROM shop WHERE id=? FOR SHARE`, ref.GetShopId()).Scan(&state)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && state != "active") {
			return nil
		}
		if err != nil {
			return err
		}
		for _, spu := range spus {
			var locked int64
			err := tx.QueryRowContext(lockCtx, `SELECT id FROM spu WHERE id=? AND shop_id=? FOR UPDATE`, spu, ref.GetShopId()).Scan(&locked)
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			if err != nil {
				return err
			}
		}
		for _, sku := range ids {
			var locked int64
			err := tx.QueryRowContext(lockCtx, `SELECT id FROM sku WHERE id=? AND spu_id=? AND shop_id=? AND status='active' FOR UPDATE`,
				sku, byID[sku].GetSpuId(), ref.GetShopId()).Scan(&locked)
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			if err != nil {
				return err
			}
		}
		rows, err := listMerchantSkus(lockCtx, tx, &product.MerchantSkusReq{ShopId: ref.GetShopId(), SkuIds: ids})
		if err != nil {
			return err
		}
		if len(rows.GetItems()) != len(facts) {
			return nil
		}
		for _, sku := range rows.GetItems() {
			f := byID[sku.GetSkuId()]
			if f.GetSpuId() != sku.GetSpuId() || f.GetVersion() != sku.GetVersion() || f.GetTitle() != sku.GetTitle() ||
				f.GetSpecLabel() != sku.GetSpecLabel() || f.GetStatus() != sku.GetStatus() {
				return nil
			}
		}
		if err := lockCtx.Err(); err != nil {
			return err
		}
		var saved string
		err = tx.QueryRowContext(lockCtx, `SELECT fingerprint FROM product_agent_stock_fence WHERE shop_id=? AND staff_id=? AND proposal_id=? FOR UPDATE`,
			ref.GetShopId(), ref.GetStaffId(), ref.GetProposalId()).Scan(&saved)
		if err == nil {
			if saved != adjustment.GetFingerprint() {
				return errs.IdempotencyReused
			}
			existing = true
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		raw, err := json.Marshal(adjustment)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(lockCtx, `INSERT INTO product_agent_stock_fence(shop_id,staff_id,proposal_id,fingerprint,adjustment,reconcile_at)
VALUES (?,?,?,?,?,UTC_TIMESTAMP(3)+INTERVAL 10 SECOND)`, ref.GetShopId(), ref.GetStaffId(), ref.GetProposalId(), adjustment.GetFingerprint(), raw); err != nil {
			return err
		}
		for _, spu := range spus {
			if _, err := tx.ExecContext(lockCtx, `INSERT INTO product_agent_stock_fence_item(spu_id,shop_id,staff_id,proposal_id) VALUES (?,?,?,?)`,
				spu, ref.GetShopId(), ref.GetStaffId(), ref.GetProposalId()); err != nil {
				return err
			}
		}
		claimed = true
		return nil
	})
	if errs.Is(err, errs.IdempotencyReused) {
		return nil, err
	}
	if existing && err == nil {
		return &inventory.AgentStockReceipt{Status: "processing", Fingerprint: adjustment.GetFingerprint()}, nil
	}
	if claimed && err == nil {
		attempt := *adjustment
		attempt.LeaseUntilMs = new(time.Now().Add(1800 * time.Millisecond).UnixMilli())
		outcome, effectErr := s.InventoryEffects(work, &attempt)
		if effectErr != nil {
			// 唯一回执键仲裁迟到请求，持久商品约束始终在。
			abort := *adjustment
			abort.PreconditionStatus = new("failed")
			outcome, err = s.InventoryEffects(work, &abort)
			if err != nil {
				return nil, errors.Join(effectErr, err)
			}
		}
		if err := s.releaseStockFence(work, adjustment, outcome); err != nil {
			return nil, err
		}
		return outcome, nil
	}
	if err != nil {
		slog.WarnContext(ctx, "助手库存商品复核失败", "proposal_id", ref.GetProposalId(), "err", err)
		status = "failed"
	}
	// 没有成功创建新商品约束，直接记录不执行的终态。
	stale := *adjustment
	stale.PreconditionStatus = &status
	saveCtx, saveCancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer saveCancel()
	return s.InventoryEffects(saveCtx, &stale)
}

func (s *Service) releaseStockFence(ctx context.Context, req *inventory.AgentStockReq, outcome *inventory.AgentStockReceipt) error {
	if outcome.GetStatus() != "executed" && outcome.GetStatus() != "stale" && outcome.GetStatus() != "failed" {
		return nil
	}
	if outcome.GetFingerprint() != req.GetFingerprint() {
		return errs.IdempotencyReused
	}
	ref := req.GetRef()
	_, err := s.db.ExecContext(ctx, `DELETE FROM product_agent_stock_fence WHERE shop_id=? AND staff_id=? AND proposal_id=? AND fingerprint=?`,
		ref.GetShopId(), ref.GetStaffId(), ref.GetProposalId(), req.GetFingerprint())
	return err
}

// ReconcileStockFences 仅仲裁原键为失败或读回既有库存终态，不重发原库存修改。
func (s *Service) ReconcileStockFences(ctx context.Context) error {
	rows, err := s.db.QueryContext(ctx, `SELECT adjustment FROM product_agent_stock_fence WHERE reconcile_at<=UTC_TIMESTAMP(3) ORDER BY reconcile_at LIMIT 20`)
	if err != nil {
		return err
	}
	var pending []*inventory.AgentStockReq
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return errors.Join(err, rows.Close())
		}
		req := new(inventory.AgentStockReq)
		if err := json.Unmarshal(raw, req); err != nil {
			return errors.Join(err, rows.Close())
		}
		pending = append(pending, req)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	var failures []error
	for _, req := range pending {
		ref := req.GetRef()
		if _, err := s.db.ExecContext(ctx, `UPDATE product_agent_stock_fence SET reconcile_at=UTC_TIMESTAMP(3)+INTERVAL 10 SECOND WHERE shop_id=? AND staff_id=? AND proposal_id=? AND fingerprint=?`,
			ref.GetShopId(), ref.GetStaffId(), ref.GetProposalId(), req.GetFingerprint()); err != nil {
			failures = append(failures, err)
			continue
		}
		req.PreconditionStatus = new("failed")
		out, err := s.InventoryEffects(ctx, req)
		if err == nil {
			err = s.releaseStockFence(ctx, req, out)
		}
		if err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}
