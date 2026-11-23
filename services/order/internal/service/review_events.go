package service

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/Zesadv7/voyacart-agent/pkg/mq"
	"github.com/Zesadv7/voyacart-agent/pkg/outbox"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
)

func (s *Service) applyReviewSubmitted(ctx context.Context, event mq.Envelope, replayTx *sql.Tx) error {
	var data struct {
		BuyerID      int64  `json:"buyer_id,string"`
		OrderNo      string `json:"order_no"`
		OrderItemID  int64  `json:"order_item_id,string"`
		SkuID        int64  `json:"sku_id,string"`
		SpuID        int64  `json:"spu_id,string"`
		ShopID       int64  `json:"shop_id,string"`
		AcceptedAtMS int64  `json:"accepted_at_ms"`
	}
	if err := json.Unmarshal(event.Data, &data); err != nil {
		return fmt.Errorf("%w: 评价事件载荷: %v", mq.ErrPermanent, err)
	}
	if event.Producer != "product" || data.BuyerID <= 0 || data.OrderItemID <= 0 || data.SkuID <= 0 ||
		data.SpuID <= 0 || data.ShopID <= 0 || data.AcceptedAtMS <= 0 {
		return fmt.Errorf("%w: 评价事件身份或受理时间不合法", mq.ErrPermanent)
	}
	shard := s.router.ByBuyer(data.BuyerID)
	byNo, err := s.shardByNo(data.OrderNo)
	if err != nil || byNo.Index != shard.Index {
		return fmt.Errorf("%w: 评价事件订单号与买家分片不符", mq.ErrPermanent)
	}
	fingerprint, err := event.ContentFingerprint()
	if err != nil {
		return fmt.Errorf("%w: 编码评价事件: %v", mq.ErrPermanent, err)
	}
	acceptedAt := time.UnixMilli(data.AcceptedAtMS).UTC()
	apply := func(tx *sql.Tx) error {
		duplicate, err := outbox.RegisterConsumption(ctx, tx, "cg_order", event.EventID)
		if err != nil {
			return err
		}
		if duplicate {
			var accepted []byte
			err = tx.QueryRowContext(ctx, `SELECT content_fingerprint FROM review_projection_receipt WHERE event_id=? FOR SHARE`, event.EventID).Scan(&accepted)
			if errors.Is(err, sql.ErrNoRows) {
				// 升级前没有凭据的旧投递保持正常去重，人工重放不可据此签发成功回执。
				if replayTx == nil {
					return nil
				}
				return fmt.Errorf("%w: 原评价消费缺少内容凭据", mq.ErrPermanent)
			}
			if err != nil {
				return err
			}
			if !bytes.Equal(accepted, fingerprint[:]) {
				return fmt.Errorf("%w: 评价事件与已消费内容不一致", mq.ErrPermanent)
			}
			return nil
		}
		var reviewedAt sql.NullTime
		var completedAt time.Time
		err = tx.QueryRowContext(ctx, shard.SQL(`SELECT i.reviewed_at,o.completed_at
FROM {order_item} i JOIN {shop_order} o ON o.order_no=i.order_no AND o.buyer_id=i.buyer_id
WHERE i.id=? AND i.buyer_id=? AND i.order_no=? AND i.sku_id=? AND i.spu_id=? AND o.shop_id=?
  AND o.status=? AND o.completed_at IS NOT NULL FOR UPDATE`, "order_item", "shop_order"),
			data.OrderItemID, data.BuyerID, data.OrderNo, data.SkuID, data.SpuID, data.ShopID, statusDone).
			Scan(&reviewedAt, &completedAt)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: 评价事件与订单行 %d 不符", mq.ErrPermanent, data.OrderItemID)
		}
		if err != nil {
			return err
		}
		if acceptedAt.Before(completedAt) || !acceptedAt.Before(completedAt.Add(reviewWindow)) {
			return fmt.Errorf("%w: 订单行 %d 的评价受理时间不在窗口内", mq.ErrPermanent, data.OrderItemID)
		}
		if !reviewedAt.Valid {
			if _, err := tx.ExecContext(ctx, shard.SQL(`UPDATE {order_item} SET reviewed_at=? WHERE id=? AND buyer_id=? AND order_no=?`, "order_item"),
				acceptedAt, data.OrderItemID, data.BuyerID, data.OrderNo); err != nil {
				return err
			}
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO review_projection_receipt (event_id, content_fingerprint) VALUES (?, ?)`,
			event.EventID, fingerprint[:])
		return err
	}
	if replayTx == nil {
		return store.Tx(ctx, shard.DB, apply)
	}
	if shard.DB != s.router.ByShard(0).DB {
		return fmt.Errorf("评价投影与原死信不在同一写库，无法原子重放")
	}
	return apply(replayTx)
}
