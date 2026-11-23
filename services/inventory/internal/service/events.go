package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"github.com/Zesadv7/voyacart-agent/api/gen/inventory"
	"github.com/Zesadv7/voyacart-agent/pkg/mq"
	"github.com/Zesadv7/voyacart-agent/pkg/outbox"
)

// ProductConsumerGroup 订阅 vc_product 的 skus_changed（订单事件仍走 cg_inventory），也是 consumed_message 的去重分组。
const ProductConsumerGroup = "cg_inventory_product"

func (s *Service) HandleEvent(ctx context.Context, event mq.Envelope) error {
	if event.EventType == "aftersale.return_received" {
		return s.receiveReturn(ctx, event)
	}
	if event.EventType == "product.skus_changed" {
		return s.applySkusChanged(ctx, event)
	}
	if event.EventType != "order.paid" && event.EventType != "order.closed" {
		return fmt.Errorf("%w: 不支持的库存事件 %s", mq.ErrPermanent, event.EventType)
	}
	var data struct {
		TradeNo string `json:"trade_no"`
	}
	if err := json.Unmarshal(event.Data, &data); err != nil {
		return fmt.Errorf("%w: 库存事件载荷: %v", mq.ErrPermanent, err)
	}
	if data.TradeNo == "" {
		return fmt.Errorf("%w: 缺少交易单号", mq.ErrPermanent)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT sku_id, quantity FROM stock_reservation WHERE trade_no=? ORDER BY sku_id`, data.TradeNo)
	if err != nil {
		return err
	}
	items := []*inventory.ReserveItem{}
	for rows.Next() {
		item := &inventory.ReserveItem{}
		if err := rows.Scan(&item.SkuId, &item.Quantity); err != nil {
			rows.Close()
			return err
		}
		items = append(items, item)
	}
	readErr := rows.Err()
	closeErr := rows.Close()
	if readErr != nil {
		return readErr
	}
	if closeErr != nil {
		return closeErr
	}
	if len(items) == 0 {
		return fmt.Errorf("%w: 交易不存在预占", mq.ErrPermanent)
	}
	req := &inventory.ReserveReq{TradeNo: data.TradeNo, Items: items}
	if event.EventType == "order.paid" {
		_, err = s.Confirm(ctx, req)
	} else {
		_, err = s.Release(ctx, req)
	}
	return err
}

// applySkusChanged 消费 product.skus_changed（商品保存后的完整规格快照），按事件 ID 去重后复用 syncSkus。
// spu_sku_sync 记录每个商品已应用的最大版本：不比它新的快照直接确认，乱序到达的旧快照不会把已删除的规格复活。
func (s *Service) applySkusChanged(ctx context.Context, event mq.Envelope) error {
	var data struct {
		ShopID  string `json:"shop_id"`
		SpuID   string `json:"spu_id"`
		Version int64  `json:"version"`
		Items   []struct {
			SkuID     string `json:"sku_id"`
			Available int32  `json:"available"`
		} `json:"items"`
		RetiredSkuIDs []string `json:"retired_sku_ids"`
	}
	if err := json.Unmarshal(event.Data, &data); err != nil {
		return fmt.Errorf("%w: 规格同步事件载荷: %v", mq.ErrPermanent, err)
	}
	shopID, err := strconv.ParseInt(data.ShopID, 10, 64)
	spuID, spuErr := strconv.ParseInt(data.SpuID, 10, 64)
	bad := errors.Join(err, spuErr)
	if data.Version < 1 {
		bad = errors.Join(bad, fmt.Errorf("版本 %d", data.Version))
	}
	items := make([]*inventory.StockInit, len(data.Items))
	for i, it := range data.Items {
		id, err := strconv.ParseInt(it.SkuID, 10, 64)
		if it.Available < 0 {
			err = errors.Join(err, fmt.Errorf("规格 %s 初始库存 %d", it.SkuID, it.Available))
		}
		bad = errors.Join(bad, err)
		items[i] = &inventory.StockInit{SkuId: id, Available: it.Available}
	}
	retired := make([]int64, len(data.RetiredSkuIDs))
	for i, v := range data.RetiredSkuIDs {
		retired[i], err = strconv.ParseInt(v, 10, 64)
		bad = errors.Join(bad, err)
	}
	if bad != nil {
		return fmt.Errorf("%w: 规格同步事件 %s 载荷不合法: %v", mq.ErrPermanent, event.EventID, bad)
	}
	_, err = outbox.Consume(ctx, s.db, ProductConsumerGroup, event.EventID, func(tx *sql.Tx) error {
		// 先确保版本行存在并加锁：同一商品首次到达的并发事件在这里排队，后到者读到先到者提交的版本。
		if _, err := tx.ExecContext(ctx, `INSERT INTO spu_sku_sync (spu_id, version) VALUES (?, 0) ON DUPLICATE KEY UPDATE version=version`, spuID); err != nil {
			return err
		}
		var applied int64
		if err := tx.QueryRowContext(ctx, `SELECT version FROM spu_sku_sync WHERE spu_id=? FOR UPDATE`, spuID).Scan(&applied); err != nil {
			return err
		}
		if data.Version <= applied {
			return nil
		}
		if _, err := tx.ExecContext(ctx, `UPDATE spu_sku_sync SET version=? WHERE spu_id=?`, data.Version, spuID); err != nil {
			return err
		}
		return syncSkus(ctx, tx, shopID, items, retired)
	})
	if err != nil {
		return fmt.Errorf("inventory: 处理规格同步 %s: %w", event.EventID, err)
	}
	return nil
}
