package service

import (
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/inventory"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
)

const maxAgentStockItems = 100

func validAgentStockRef(ref *inventory.AgentStockRef) bool {
	return ref != nil && ref.GetShopId() > 0 && ref.GetStaffId() > 0 && ref.GetProposalId() > 0
}

func validStockDelta(delta int32) bool {
	return delta != 0 && delta >= -999999 && delta <= 999999
}

func validStockAdjustment(available, delta int32) bool {
	next := int64(available) + int64(delta)
	return next >= 0 && next <= math.MaxInt32
}

// PreviewAgentStock 单次主库查询读取整批未删除的本店库存，返回按 SKU 升序排列的事实。
func (s *Service) PreviewAgentStock(ctx context.Context, req *inventory.PreviewAgentStockReq) (*inventory.AgentStockPreview, error) {
	items := req.GetItems()
	if req.GetShopId() <= 0 || len(items) == 0 || len(items) > maxAgentStockItems {
		return nil, errs.Invalid("店铺或调整规格数量不合法")
	}
	deltas := make(map[int64]int32, len(items))
	args := make([]any, 1, len(items)+1)
	args[0] = req.GetShopId()
	for _, item := range items {
		if item == nil || item.GetSkuId() <= 0 || !validStockDelta(item.GetDelta()) {
			return nil, errs.Invalid("规格或调整数量不合法")
		}
		if _, exists := deltas[item.GetSkuId()]; exists {
			return nil, errs.Invalid("调整规格不能重复")
		}
		deltas[item.GetSkuId()] = item.GetDelta()
		args = append(args, item.GetSkuId())
	}
	rows, err := s.db.QueryContext(ctx, `SELECT sku_id, version, available, reserved, sold
FROM sku_stock WHERE shop_id=? AND NOT retired AND sku_id IN (`+placeholders(len(items))+`) ORDER BY sku_id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := &inventory.AgentStockPreview{Lines: make([]*inventory.AgentStockLine, 0, len(items))}
	for rows.Next() {
		line := new(inventory.AgentStockLine)
		if err := rows.Scan(&line.SkuId, &line.Version, &line.Available, &line.Reserved, &line.Sold); err != nil {
			return nil, err
		}
		line.Delta = deltas[line.SkuId]
		out.Lines = append(out.Lines, line)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out.Lines) != len(items) {
		return nil, errs.NotFound
	}
	for _, line := range out.Lines {
		if !validStockAdjustment(line.Available, line.Delta) {
			return nil, errs.Invalid("调整后的可售库存超出有效范围")
		}
	}
	return out, nil
}

const agentStockReceiptQuery = `SELECT status,fingerprint,request_digest FROM inventory_agent_stock_receipt WHERE shop_id=? AND staff_id=? AND proposal_id=?`

func scanAgentStockReceipt(row *sql.Row) (*inventory.AgentStockReceipt, string, error) {
	out := new(inventory.AgentStockReceipt)
	var digest string
	if err := row.Scan(&out.Status, &out.Fingerprint, &digest); err != nil {
		return nil, "", err
	}
	return out, digest, nil
}

func (s *Service) ExecuteAgentStock(ctx context.Context, req *inventory.AgentStockReq) (*inventory.AgentStockReceipt, error) {
	ref, fingerprint := req.GetRef(), req.GetFingerprint()
	lines := slices.Clone(req.GetLines())
	precondition := req.GetPreconditionStatus()
	if precondition != "" && precondition != "stale" && precondition != "failed" {
		return nil, errs.Invalid("商品复核状态不合法")
	}
	if !validAgentStockRef(ref) || len(fingerprint) != 64 || len(lines) == 0 || len(lines) > maxAgentStockItems {
		return nil, errs.Invalid("库存预览参数不合法")
	}
	if _, err := hex.DecodeString(fingerprint); err != nil {
		return nil, errs.Invalid("库存预览指纹不合法")
	}
	// 商品锁授予的期限只用于本次尝试，不参与原请求指纹；超过期限禁止新增库存变更。
	if precondition == "" && req.GetLeaseUntilMs() > 0 {
		until := time.UnixMilli(req.GetLeaseUntilMs())
		if !time.Now().Before(until) {
			precondition = "failed"
		} else {
			var cancel context.CancelFunc
			ctx, cancel = context.WithDeadline(ctx, until)
			defer cancel()
		}
	}
	for _, line := range lines {
		if line == nil || line.SkuId <= 0 || line.Version <= 0 || line.Available < 0 || line.Reserved < 0 || line.Sold < 0 ||
			!validStockDelta(line.Delta) || !validStockAdjustment(line.Available, line.Delta) {
			return nil, errs.Invalid("库存预览事实或调整数量不合法")
		}
	}
	slices.SortFunc(lines, func(a, b *inventory.AgentStockLine) int { return cmp.Compare(a.SkuId, b.SkuId) })
	for i := 1; i < len(lines); i++ {
		if lines[i-1].SkuId == lines[i].SkuId {
			return nil, errs.Invalid("调整规格不能重复")
		}
	}

	raw, err := json.Marshal(lines)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(raw)
	digest := hex.EncodeToString(sum[:])
	shop, staff, proposal := ref.GetShopId(), ref.GetStaffId(), ref.GetProposalId()
	bizNo := fmt.Sprintf("agent:%d:%d:%d", shop, staff, proposal)
	var out *inventory.AgentStockReceipt
	noCommit, err := store.TxWithRollback(ctx, s.db, func(tx *sql.Tx) error {
		// 先争用回执主键，串行化同一店铺、员工、提案；pending 与库存写入一起提交。
		if _, err := tx.ExecContext(ctx, `INSERT INTO inventory_agent_stock_receipt(shop_id,staff_id,proposal_id,fingerprint,request_digest,status)
VALUES (?,?,?,?,?,'pending') ON DUPLICATE KEY UPDATE shop_id=shop_id`, shop, staff, proposal, fingerprint, digest); err != nil {
			return err
		}
		saved, savedDigest, err := scanAgentStockReceipt(tx.QueryRowContext(ctx, agentStockReceiptQuery+" FOR UPDATE", shop, staff, proposal))
		if err != nil {
			return err
		}
		out = saved
		if out.Fingerprint != fingerprint || savedDigest != digest {
			return errs.IdempotencyReused
		}
		if out.Status != "pending" {
			return nil
		}

		// 与预占/确认/释放共用 SKU 行锁，按主键升序加锁并核对所有事实。
		out.Status = "executed"
		if precondition != "" {
			out.Status = precondition
		}
		for _, want := range lines {
			if out.Status != "executed" {
				break
			}
			var current inventory.AgentStockLine
			var owner int64
			var retired bool
			current.SkuId, current.Delta = want.SkuId, want.Delta
			err := tx.QueryRowContext(ctx, `SELECT shop_id,retired,version,available,reserved,sold FROM sku_stock
WHERE sku_id=? FOR UPDATE`, want.SkuId).
				Scan(&owner, &retired, &current.Version, &current.Available, &current.Reserved, &current.Sold)
			if errors.Is(err, sql.ErrNoRows) || (err == nil && (owner != shop || retired || current != *want)) {
				out.Status = "stale"
				break
			}
			if err != nil {
				return err
			}
		}
		if out.Status == "executed" {
			for _, line := range lines {
				if _, err := tx.ExecContext(ctx, `UPDATE sku_stock SET available=available+?, version=version+1 WHERE sku_id=?`, line.Delta, line.SkuId); err != nil {
					return err
				}
				id, err := s.ids.Next()
				if err != nil {
					return err
				}
				// 独立流水业务类型使助手业务号与任意手工调整业务号互不冲突。
				if _, err := tx.ExecContext(ctx, `INSERT INTO stock_ledger (id, sku_id, biz_type, biz_no, delta_available, delta_reserved, delta_sold, operator, reason, created_at)
VALUES (?, ?, 'agent_adjust', ?, ?, 0, 0, ?, '商家助手确认调整', UTC_TIMESTAMP(3))`, id, line.SkuId, bizNo, line.Delta, strconv.FormatInt(staff, 10)); err != nil {
					return err
				}
				if err := s.stockSignals(ctx, tx, line.SkuId, line.Delta); err != nil {
					return err
				}
			}
		}
		_, err = tx.ExecContext(ctx, `UPDATE inventory_agent_stock_receipt SET status=? WHERE shop_id=? AND staff_id=? AND proposal_id=?`, out.Status, shop, staff, proposal)
		return err
	})
	if err != nil {
		if errs.Is(err, errs.IdempotencyReused) {
			return nil, err
		}
		saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		if noCommit {
			s.log.WarnContext(ctx, "助手库存调整事务已回滚", "proposal_id", proposal, "err", err)
			// 确定回滚才能写失败回执；同一主键与在途执行裁决，不覆盖原终态。
			if _, saveErr := s.db.ExecContext(saveCtx, `INSERT INTO inventory_agent_stock_receipt(shop_id,staff_id,proposal_id,fingerprint,request_digest,status)
VALUES (?,?,?,?,?,'failed') ON DUPLICATE KEY UPDATE shop_id=shop_id`, shop, staff, proposal, fingerprint, digest); saveErr != nil {
				return nil, errors.Join(err, saveErr)
			}
		}
		// 提交或回滚结果未知时仅查原回执，查不到仍返回原错误。
		saved, savedDigest, readErr := scanAgentStockReceipt(s.db.QueryRowContext(saveCtx, agentStockReceiptQuery, shop, staff, proposal))
		if readErr != nil {
			return nil, errors.Join(err, readErr)
		}
		if saved.Fingerprint != fingerprint || savedDigest != digest {
			return nil, errs.IdempotencyReused
		}
		out = saved
	}
	if out.Status == "executed" {
		for _, line := range lines {
			s.invalidateAvail(line.SkuId)
		}
	}
	return out, nil
}

func (s *Service) GetAgentStockReceipt(ctx context.Context, ref *inventory.AgentStockRef) (*inventory.AgentStockReceipt, error) {
	if !validAgentStockRef(ref) {
		return nil, errs.Invalid("店铺、员工或提案不合法")
	}
	out, _, err := scanAgentStockReceipt(s.db.QueryRowContext(ctx, agentStockReceiptQuery, ref.GetShopId(), ref.GetStaffId(), ref.GetProposalId()))
	if errors.Is(err, sql.ErrNoRows) {
		return &inventory.AgentStockReceipt{Status: "not_found"}, nil
	}
	return out, err
}
