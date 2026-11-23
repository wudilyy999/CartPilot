package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/cart"
	"github.com/Zesadv7/voyacart-agent/api/gen/inventory"
	"github.com/Zesadv7/voyacart-agent/api/gen/product"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
	"golang.org/x/sync/errgroup"
)

const cartWriteMode = "cart_write_v1"

// PreviewAgentCartWrite 从主库读取整车行，包含失效行及容量计算所需的全部 SKU。
func (s *Service) PreviewAgentCartWrite(ctx context.Context, req *cart.ByUserReq) (*cart.AgentRemoveSnapshot, error) {
	if err := validUser(req.GetUserId()); err != nil {
		return nil, err
	}
	lines, err := agentRemoveLines(ctx, s.db, req.GetUserId(), nil, "")
	if err != nil {
		return nil, err
	}
	return &cart.AgentRemoveSnapshot{Lines: lines}, nil
}

func (s *Service) ExecuteAgentCartWrite(ctx context.Context, req *cart.AgentCartWriteReq) (*cart.AgentRemoveReceipt, error) {
	uid, proposal := req.GetRef().GetUserId(), req.GetRef().GetProposalId()
	changes := req.GetChanges()
	if uid <= 0 || proposal <= 0 || len(req.GetFingerprint()) != 64 || len(changes) == 0 || len(changes) > maxBatch {
		return nil, errs.Invalid("购物车预览请求不正确")
	}
	status := req.GetPreconditionStatus()
	if status != "" && status != "stale" && status != "failed" {
		return nil, errs.Invalid("购物车复核状态不正确")
	}
	for i, c := range changes {
		id, before, item, facts := c.GetSkuId(), c.GetBefore(), c.GetItem(), c.GetProductFacts()
		if id <= 0 || (i > 0 && changes[i-1].GetSkuId() >= id) || (before != nil && before.GetSkuId() != id) {
			return nil, errs.Invalid("购物车快照规格应唯一且有序")
		}
		switch c.GetAction() {
		case "remove":
			if before == nil || item != nil || facts != nil {
				return nil, errs.Invalid("购物车移除快照不正确")
			}
		case "add", "set":
			if (c.GetAction() == "set" && before == nil) || item == nil || item.GetSkuId() != id ||
				facts == nil || item.GetPurchaseLimit() != min(facts.GetPurchaseLimit(), facts.GetAvailable()) ||
				item.GetQuantity() <= 0 || item.GetQuantity() > item.GetPurchaseLimit() {
				return nil, errs.Invalid("购物车数量快照不正确")
			}
		default:
			return nil, errs.Invalid("购物车操作不正确")
		}
	}
	out := cart.AgentRemoveReceipt{Mode: new(cartWriteMode), Fingerprint: new(req.GetFingerprint())}
	changed := false
	terminal := status
	err := s.withUserLock(ctx, uid, func(tx *sql.Tx) error {
		var fingerprint, mode string
		err := tx.QueryRowContext(ctx, `SELECT fingerprint,status,mode FROM cart_agent_remove_receipt WHERE user_id=? AND proposal_id=?`, uid, proposal).Scan(&fingerprint, &out.Status, &mode)
		if err == nil {
			if fingerprint != req.GetFingerprint() || mode != cartWriteMode {
				return errs.IdempotencyReused
			}
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		out.Status = status
		if out.Status == "" {
			// 锁定整车，普通更新/删除也必须等待相同行锁。加购/换规格与此处共用用户锁。
			current, err := agentRemoveLines(ctx, tx, uid, nil, " FOR UPDATE")
			if err != nil {
				return err
			}
			bySKU := make(map[int64]*cart.AgentRemoveLine, len(current))
			for _, line := range current {
				bySKU[line.GetSkuId()] = line
			}
			n := len(current)
			for _, c := range changes {
				line, before := bySKU[c.GetSkuId()], c.GetBefore()
				if (line == nil) != (before == nil) || (line != nil && *line != *before) {
					out.Status = "stale"
					break
				}
				if c.GetAction() == "remove" {
					n--
				} else if line == nil {
					n++
				}
			}
			if out.Status == "" && n > maxLines {
				out.Status = "failed"
			}
			if out.Status == "" {
				// 用户锁和主库行锁都已取得。购物车不预占库存，尽量缩短最后一次复核到写入的间隔。
				// 复核最多占用 1 秒，给 3 秒网关 RPC 留出回执提交时间。
				checkCtx, cancel := context.WithTimeout(ctx, time.Second)
				matches, checkErr := s.agentCartProductsMatch(checkCtx, changes)
				cancel()
				if checkErr != nil {
					s.log.WarnContext(ctx, "cart: 持锁商品库存复核失败", "proposal_id", proposal, "err", checkErr)
					out.Status = "failed"
				} else if !matches {
					out.Status = "stale"
				}
			}
			if out.Status == "" {
				for _, c := range changes {
					item := c.GetItem()
					switch {
					case c.GetAction() == "remove":
						_, err = tx.ExecContext(ctx, fmt.Sprintf(`DELETE FROM %s WHERE user_id=? AND sku_id=?`, table(uid)), uid, c.GetSkuId())
					case c.GetBefore() == nil:
						_, err = tx.ExecContext(ctx, fmt.Sprintf(`INSERT INTO %s (user_id,sku_id,spu_id,shop_id,title,image,quantity,selected,price_at_add_cents,valid,added_at) VALUES (?,?,?,?,?,?,?,1,?,1,UTC_TIMESTAMP(3))`, table(uid)), uid, c.GetSkuId(), item.GetSpuId(), item.GetShopId(), item.GetTitle(), item.GetImage(), item.GetQuantity(), item.GetPriceCents())
					case c.GetAction() == "add":
						_, err = tx.ExecContext(ctx, fmt.Sprintf(`UPDATE %s SET quantity=?,selected=1,valid=1 WHERE user_id=? AND sku_id=?`, table(uid)), item.GetQuantity(), uid, c.GetSkuId())
					case c.GetAction() == "set":
						_, err = tx.ExecContext(ctx, fmt.Sprintf(`UPDATE %s SET quantity=?,valid=1 WHERE user_id=? AND sku_id=?`, table(uid)), item.GetQuantity(), uid, c.GetSkuId())
					}
					if err != nil {
						return err
					}
				}
				out.Status, changed = "executed", true
			}
		}
		if !changed {
			terminal = out.Status
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO cart_agent_remove_receipt(user_id,proposal_id,fingerprint,status,mode) VALUES (?,?,?,?,?)`, uid, proposal, req.GetFingerprint(), out.Status, cartWriteMode)
		return err
	})
	// 锁忙或已确定终态但调用方取消时，没有购物车副作用；通过同一回执主键与在途执行裁决。
	// 若回执竞争导致事务回滚，只读胜者。
	persistTerminal := errs.Is(err, errCartBusy) || (err != nil && terminal != "" && ctx.Err() != nil)
	if persistTerminal || store.IsDuplicate(err) {
		saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		if persistTerminal {
			out.Status = terminal
			if out.Status == "" {
				out.Status = "failed"
			}
			_, err = s.db.ExecContext(saveCtx, `INSERT INTO cart_agent_remove_receipt(user_id,proposal_id,fingerprint,status,mode) VALUES (?,?,?,?,?)`, uid, proposal, req.GetFingerprint(), out.Status, cartWriteMode)
			if err == nil {
				return &out, nil
			}
		}
		if store.IsDuplicate(err) {
			receipt, lookupErr := s.GetAgentRemoveReceipt(saveCtx, req.GetRef())
			if lookupErr != nil {
				return nil, lookupErr
			}
			if receipt.GetStatus() == "not_found" {
				return nil, err
			}
			if receipt.GetFingerprint() != req.GetFingerprint() || receipt.GetMode() != cartWriteMode {
				return nil, errs.IdempotencyReused
			}
			return receipt, nil
		}
	}
	if err != nil {
		return nil, fmt.Errorf("cart: 执行助手购物车变更: %w", err)
	}
	if changed {
		s.invalidate(ctx, uid)
	}
	return &out, nil
}

// agentCartProductsMatch 按 product.GetSkus 的 100 个 SKU 上限分批，库存一次读取。
// product 仅返回可售规格，库存缺失或原始事实任一变化均使整批陈旧。
func (s *Service) agentCartProductsMatch(ctx context.Context, changes []*cart.AgentCartChange) (bool, error) {
	var ids []int64
	for _, c := range changes {
		if c.GetItem() != nil {
			ids = append(ids, c.GetSkuId())
		}
	}
	if len(ids) == 0 {
		return true, nil
	}
	const batchMax = 100
	batches := make([]*product.SkuSnapshots, (len(ids)+batchMax-1)/batchMax)
	var stock *inventory.GetStockResp
	group, groupCtx := errgroup.WithContext(ctx)
	group.Go(func() error {
		var err error
		stock, err = s.GetStock(groupCtx, &inventory.ListSkusReq{SkuIds: ids})
		return err
	})
	for i := range batches {
		group.Go(func() error {
			var err error
			batches[i], err = s.GetSkus(groupCtx, &product.GetSkusReq{SkuIds: ids[i*batchMax : min((i+1)*batchMax, len(ids))]})
			return err
		})
	}
	if err := group.Wait(); err != nil {
		return false, err
	}
	products := make(map[int64]*product.SkuSnapshot, len(ids))
	for _, batch := range batches {
		for _, sku := range batch.GetItems() {
			products[sku.GetSkuId()] = sku
		}
	}
	available := make(map[int64]int32, len(ids))
	for _, level := range stock.GetItems() {
		available[level.GetSkuId()] = level.GetAvailable()
	}
	for _, c := range changes {
		item, facts := c.GetItem(), c.GetProductFacts()
		if item == nil {
			continue
		}
		sku := products[c.GetSkuId()]
		if sku == nil || sku.GetSpuId() != item.GetSpuId() || sku.GetShopId() != item.GetShopId() ||
			sku.GetTitle() != item.GetTitle() || sku.GetImage() != item.GetImage() || sku.GetPriceCents() != item.GetPriceCents() ||
			sku.GetSpecLabel() != facts.GetSpecLabel() || sku.GetPurchaseLimit() != facts.GetPurchaseLimit() || available[c.GetSkuId()] != facts.GetAvailable() {
			return false, nil
		}
	}
	return true, nil
}
