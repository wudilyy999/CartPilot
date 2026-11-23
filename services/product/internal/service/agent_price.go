package service

import (
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/product"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
)

const maxAgentPriceItems = 100

func (s *Service) PreviewAgentPrice(ctx context.Context, req *product.PreviewAgentPriceReq) (*product.AgentPricePreview, error) {
	if req == nil {
		return nil, errs.Invalid("改价预览请求不合法")
	}
	items := req.GetItems()
	if req.GetShopId() <= 0 || len(items) == 0 || len(items) > maxAgentPriceItems {
		return nil, errs.Invalid("店铺或改价规格数量不合法")
	}
	prices := make(map[int64]int64, len(items))
	for _, item := range items {
		if item == nil {
			return nil, errs.Invalid("改价规格不合法")
		}
		if _, exists := prices[item.GetSkuId()]; exists || item.GetSkuId() <= 0 || item.GetPriceCents() < 1 || item.GetPriceCents() > maxPriceCents {
			return nil, errs.Invalid("改价规格或价格不合法，规格不能重复")
		}
		prices[item.GetSkuId()] = item.GetPriceCents()
	}
	if err := s.checkShopActive(ctx, req.GetShopId()); err != nil {
		return nil, err
	}
	lines, err := agentPriceLines(ctx, s.db, req.GetShopId(), prices)
	if err != nil {
		return nil, err
	}
	if len(lines) != len(items) {
		return nil, errs.NotFound
	}
	return &product.AgentPricePreview{Lines: lines}, nil
}

// 预览和持锁复核使用相同的线上商品事实；待审稿不参与改价。
func agentPriceLines(ctx context.Context, db store.Querier, shopID int64, prices map[int64]int64) ([]*product.AgentPriceLine, error) {
	ids := make([]int64, 0, len(prices))
	for id := range prices {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	rows, err := db.QueryContext(ctx, `SELECT k.id,p.id,p.version,k.price_cents,p.title,k.spec,COALESCE(d.spec_dims,JSON_ARRAY())
FROM sku k JOIN spu p ON p.id=k.spu_id JOIN shop sh ON sh.id=p.shop_id
LEFT JOIN spu_detail d ON d.spu_id=p.id
WHERE p.shop_id=? AND k.shop_id=? AND sh.status='active' AND k.status='active'
AND p.status IN ('on_sale','in_warehouse','auditing','rejected','taken_down','draft')
AND k.id IN (`+placeholders(len(ids))+`) ORDER BY k.id`,
		append([]any{shopID, shopID}, int64Args(ids)...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	lines := make([]*product.AgentPriceLine, 0, len(prices))
	for rows.Next() {
		line := &product.AgentPriceLine{}
		var spec string
		var dims []byte
		if err := rows.Scan(&line.SkuId, &line.SpuId, &line.Version, &line.BeforeCents, &line.Title, &spec, &dims); err != nil {
			return nil, err
		}
		line.PriceCents = prices[line.SkuId]
		line.SpecLabel, err = specLabel(spec, dims)
		if err != nil {
			return nil, err
		}
		lines = append(lines, line)
	}
	return lines, rows.Err()
}

const agentPriceReceiptSelect = `SELECT status,fingerprint,request_digest FROM product_agent_price_receipt
WHERE shop_id=? AND staff_id=? AND proposal_id=?`

func readAgentPriceReceipt(ctx context.Context, db store.Querier, ref *product.AgentPriceRef, lock string) (*product.AgentPriceReceipt, string, error) {
	out := &product.AgentPriceReceipt{}
	var digest string
	err := db.QueryRowContext(ctx, agentPriceReceiptSelect+lock, ref.GetShopId(), ref.GetStaffId(), ref.GetProposalId()).Scan(&out.Status, &out.Fingerprint, &digest)
	return out, digest, err
}

func (s *Service) ExecuteAgentPrice(ctx context.Context, req *product.AgentPriceReq) (*product.AgentPriceReceipt, error) {
	if req == nil || req.GetRef() == nil {
		return nil, errs.Invalid("改价提案不合法")
	}
	ref, lines := req.GetRef(), slices.Clone(req.GetLines())
	fingerprint := req.GetFingerprint()
	if ref.GetShopId() <= 0 || ref.GetStaffId() <= 0 || ref.GetProposalId() <= 0 || len(fingerprint) != 64 || len(lines) == 0 || len(lines) > maxAgentPriceItems {
		return nil, errs.Invalid("改价提案不合法")
	}
	if _, err := hex.DecodeString(fingerprint); err != nil {
		return nil, errs.Invalid("改价提案指纹不合法")
	}
	prices := make(map[int64]int64, len(lines))
	spuIDs := make([]int64, 0, len(lines))
	for _, line := range lines {
		if line == nil {
			return nil, errs.Invalid("改价快照不合法")
		}
		if _, exists := prices[line.GetSkuId()]; exists || line.GetSkuId() <= 0 || line.GetSpuId() <= 0 || line.GetVersion() <= 0 ||
			line.GetPriceCents() < 1 || line.GetPriceCents() > maxPriceCents {
			return nil, errs.Invalid("改价快照不合法，规格不能重复")
		}
		prices[line.GetSkuId()] = line.GetPriceCents()
		spuIDs = append(spuIDs, line.GetSpuId())
	}
	slices.SortFunc(lines, func(a, b *product.AgentPriceLine) int { return cmp.Compare(a.GetSkuId(), b.GetSkuId()) })
	slices.Sort(spuIDs)
	spuIDs = slices.Compact(spuIDs)
	raw, err := json.Marshal(lines)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(raw)
	digest := hex.EncodeToString(sum[:])
	var out *product.AgentPriceReceipt
	noCommit, err := s.writeTxWithRollback(ctx, func(tx *sql.Tx) error {
		// 回执唯一键串行化同一提案，pending 和改价一起提交为终态。
		if _, err := tx.ExecContext(ctx, `INSERT INTO product_agent_price_receipt(shop_id,staff_id,proposal_id,fingerprint,request_digest,status)
VALUES (?,?,?,?,?,'pending') ON DUPLICATE KEY UPDATE shop_id=shop_id`, ref.GetShopId(), ref.GetStaffId(), ref.GetProposalId(), fingerprint, digest); err != nil {
			return err
		}
		var savedDigest string
		out, savedDigest, err = readAgentPriceReceipt(ctx, tx, ref, " FOR UPDATE")
		if err != nil {
			return err
		}
		if out.GetFingerprint() != fingerprint || savedDigest != digest {
			return errs.IdempotencyReused
		}
		if out.GetStatus() != "pending" {
			return nil
		}
		status, err := s.applyAgentPrice(ctx, tx, ref, lines, spuIDs, prices)
		if err != nil {
			return err
		}
		out.Status = status
		_, err = tx.ExecContext(ctx, `UPDATE product_agent_price_receipt SET status=? WHERE shop_id=? AND staff_id=? AND proposal_id=?`,
			status, ref.GetShopId(), ref.GetStaffId(), ref.GetProposalId())
		return err
	})
	if err == nil {
		return out, nil
	}
	if errs.Is(err, errs.IdempotencyReused) {
		return nil, err
	}
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	if noCommit {
		slog.WarnContext(ctx, "助手改价事务已回滚", "proposal_id", ref.GetProposalId(), "err", err)
		// 仅确定没有提交时写 failed；若并发请求已提交，保留原回执。
		if _, saveErr := s.db.ExecContext(saveCtx, `INSERT INTO product_agent_price_receipt(shop_id,staff_id,proposal_id,fingerprint,request_digest,status)
VALUES (?,?,?,?,?,'failed') ON DUPLICATE KEY UPDATE shop_id=shop_id`, ref.GetShopId(), ref.GetStaffId(), ref.GetProposalId(), fingerprint, digest); saveErr != nil {
			return nil, errors.Join(err, saveErr)
		}
	}
	// 提交结果未知时只查回执；若还没有终态，返回原错误供调用方继续查单。
	saved, savedDigest, readErr := readAgentPriceReceipt(saveCtx, s.db, ref, "")
	if errors.Is(readErr, sql.ErrNoRows) {
		return nil, err
	}
	if readErr != nil {
		return nil, errors.Join(err, readErr)
	}
	if saved.GetFingerprint() != fingerprint || savedDigest != digest {
		return nil, errs.IdempotencyReused
	}
	return saved, nil
}

func (s *Service) applyAgentPrice(ctx context.Context, tx *sql.Tx, ref *product.AgentPriceRef, lines []*product.AgentPriceLine, spuIDs []int64, prices map[int64]int64) (string, error) {
	// 先锁店铺状态，再按 SPU ID 拿齐商品锁，最后锁 SKU；与保存商品及手动改价保持一致。
	var status string
	err := tx.QueryRowContext(ctx, `SELECT status FROM shop WHERE id=? FOR SHARE`, ref.GetShopId()).Scan(&status)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && status != "active") {
		return "stale", nil
	}
	if err != nil {
		return "", err
	}
	for _, id := range spuIDs {
		var lockedID int64
		err := tx.QueryRowContext(ctx, `SELECT id FROM spu WHERE id=? AND shop_id=? FOR UPDATE`, id, ref.GetShopId()).Scan(&lockedID)
		if errors.Is(err, sql.ErrNoRows) {
			return "stale", nil
		}
		if err != nil {
			return "", err
		}
	}
	for _, line := range lines {
		var lockedID int64
		err := tx.QueryRowContext(ctx, `SELECT id FROM sku WHERE id=? AND spu_id=? AND shop_id=? AND status='active' FOR UPDATE`,
			line.GetSkuId(), line.GetSpuId(), ref.GetShopId()).Scan(&lockedID)
		if errors.Is(err, sql.ErrNoRows) {
			return "stale", nil
		}
		if err != nil {
			return "", err
		}
	}
	current, err := agentPriceLines(ctx, tx, ref.GetShopId(), prices)
	if err != nil {
		return "", err
	}
	if len(current) != len(lines) {
		return "stale", nil
	}
	for i, line := range lines {
		if *current[i] != *line {
			return "stale", nil
		}
	}
	// 全部预览事实核对完成后再写。一个 SPU 有多个规格时只推进一次版本。
	changed := make(map[int64]bool)
	for _, line := range lines {
		if line.GetBeforeCents() == line.GetPriceCents() {
			continue
		}
		if _, err := tx.ExecContext(ctx, `UPDATE sku SET price_cents=? WHERE id=?`, line.GetPriceCents(), line.GetSkuId()); err != nil {
			return "", err
		}
		if err := s.logPrice(ctx, tx, line.GetSkuId(), line.GetSpuId(), line.GetBeforeCents(), line.GetPriceCents(), idStr(ref.GetStaffId())); err != nil {
			return "", err
		}
		changed[line.GetSpuId()] = true
	}
	for _, id := range spuIDs {
		if changed[id] {
			if _, err := tx.ExecContext(ctx, `UPDATE spu SET version=version+1, updated_at=UTC_TIMESTAMP(3) WHERE id=?`, id); err != nil {
				return "", err
			}
		}
	}
	return "executed", nil
}

func (s *Service) GetAgentPriceReceipt(ctx context.Context, ref *product.AgentPriceRef) (*product.AgentPriceReceipt, error) {
	if ref == nil || ref.GetShopId() <= 0 || ref.GetStaffId() <= 0 || ref.GetProposalId() <= 0 {
		return nil, errs.Invalid("店铺、员工或提案不合法")
	}
	out, _, err := readAgentPriceReceipt(ctx, s.db, ref, "")
	if errors.Is(err, sql.ErrNoRows) {
		return &product.AgentPriceReceipt{Status: "not_found"}, nil
	}
	if err != nil {
		return nil, err
	}
	return out, nil
}
