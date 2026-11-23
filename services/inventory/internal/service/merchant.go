package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	inventory "github.com/Zesadv7/voyacart-agent/api/gen/inventory"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/outbox"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
)

const (
	// shopSkuLimit 是一次按规格查询的上限：网关为批量上架汇总可售数时最多 200 个商品的全部规格。
	shopSkuLimit = 2000
	// defaultThreshold 与迁移 0006 中 alert_threshold 的默认值一致。
	defaultThreshold = 10
)

// stockSignals 在可售变化或阈值调整的同一事务内判断预警与到货，调用方已持有该库存行的行锁：
// 可售 <= 阈值且尚未提醒时发布 stock.low 并记下已提醒，回到阈值以上清除标记，下次跌破再提醒；
// 可售由 <= 0 变为正数时发布 stock.restocked。已删除的规格不再提醒。
func (s *Service) stockSignals(ctx context.Context, tx *sql.Tx, sku int64, delta int32) error {
	var shop int64
	var available, threshold int32
	var alerted, retired bool
	if err := tx.StmtContext(ctx, s.selectStockSignals).QueryRowContext(ctx, sku).
		Scan(&shop, &available, &threshold, &alerted, &retired); err != nil {
		return fmt.Errorf("inventory: 读取预警状态: %w", err)
	}
	if retired {
		return nil
	}
	low := available <= threshold
	if low != alerted {
		if _, err := tx.ExecContext(ctx, `UPDATE sku_stock SET low_alerted=? WHERE sku_id=?`, low, sku); err != nil {
			return fmt.Errorf("inventory: 更新预警标记: %w", err)
		}
	}
	skuID, shopID := strconv.FormatInt(sku, 10), strconv.FormatInt(shop, 10)
	// vc_stock 是普通主题（docs/platform/10 §1），不设顺序键。
	if low && !alerted {
		if _, err := s.events.Add(ctx, tx, outbox.Event{Topic: "vc_stock", Tag: "low", Type: "stock.low",
			Data: map[string]any{"sku_id": skuID, "shop_id": shopID, "available": available, "alert_threshold": threshold}}); err != nil {
			return err
		}
	}
	if available > 0 && available-delta <= 0 {
		if _, err := s.events.Add(ctx, tx, outbox.Event{Topic: "vc_stock", Tag: "restocked", Type: "stock.restocked",
			Data: map[string]any{"sku_id": skuID, "shop_id": shopID, "available": available}}); err != nil {
			return err
		}
	}
	return nil
}

// ownRow 锁住本店未删除的库存行，他店或已删除的规格一律 NOT_FOUND。
func ownRow(ctx context.Context, tx *sql.Tx, shop, sku int64) error {
	var owner int64
	var retired bool
	err := tx.QueryRowContext(ctx, `SELECT shop_id, retired FROM sku_stock WHERE sku_id=? FOR UPDATE`, sku).Scan(&owner, &retired)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && (owner != shop || retired)) {
		return errs.NotFound
	}
	return err
}

func readRow(ctx context.Context, q store.Querier, sku int64) (*inventory.ShopStockRow, error) {
	row := &inventory.ShopStockRow{SkuId: sku}
	if err := q.QueryRowContext(ctx, `SELECT available, reserved, sold, alert_threshold FROM sku_stock WHERE sku_id=?`, sku).
		Scan(&row.Available, &row.Reserved, &row.Sold, &row.AlertThreshold); err != nil {
		return nil, fmt.Errorf("inventory: 读取库存: %w", err)
	}
	return row, nil
}

// ListShopStock 店铺规格库存（M-INV-01）：按 sku_id 升序分页，low_count 为全店处于预警的规格数。
func (s *Service) ListShopStock(ctx context.Context, req *inventory.ShopStockReq) (*inventory.ShopStockResp, error) {
	page, size := int(req.GetPage()), int(req.GetPageSize())
	if page < 1 || size < 1 || size > shopSkuLimit {
		return nil, errs.Invalid(fmt.Sprintf("页码从 1 开始，每页 1–%d 条", shopSkuLimit))
	}
	where := ` WHERE shop_id=? AND NOT retired`
	args := []any{req.GetShopId()}
	if req.IsSetSkuIds() {
		ids := req.GetSkuIds()
		if len(ids) > shopSkuLimit {
			return nil, errs.Invalid(fmt.Sprintf("一次最多查询 %d 个规格", shopSkuLimit))
		}
		if len(ids) == 0 {
			where += ` AND FALSE`
		} else {
			where += ` AND sku_id IN (` + placeholders(len(ids)) + `)`
			for _, id := range ids {
				args = append(args, id)
			}
		}
	}
	if req.GetLowOnly() {
		where += ` AND available <= alert_threshold`
	}
	resp := &inventory.ShopStockResp{Items: []*inventory.ShopStockRow{}}
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sku_stock`+where, args...).Scan(&resp.Total); err != nil {
		return nil, fmt.Errorf("inventory: 统计店铺库存: %w", err)
	}
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sku_stock WHERE shop_id=? AND NOT retired AND available <= alert_threshold`, req.GetShopId()).
		Scan(&resp.LowCount); err != nil {
		return nil, fmt.Errorf("inventory: 统计预警规格: %w", err)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT sku_id, available, reserved, sold, alert_threshold FROM sku_stock`+where+` ORDER BY sku_id LIMIT ? OFFSET ?`,
		append(args, size, (page-1)*size)...)
	if err != nil {
		return nil, fmt.Errorf("inventory: 查询店铺库存: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var r inventory.ShopStockRow
		if err := rows.Scan(&r.SkuId, &r.Available, &r.Reserved, &r.Sold, &r.AlertThreshold); err != nil {
			return nil, err
		}
		resp.Items = append(resp.Items, &r)
	}
	return resp, rows.Err()
}

// AdjustStock 手工调整可售（M-INV-02）：行锁内先查同业务号流水，重复请求返回首次结果；
// 否则条件更新 available + delta >= 0 并写流水，唯一键 (adjust, biz_no, sku_id) 兜底。
func (s *Service) AdjustStock(ctx context.Context, req *inventory.AdjustStockReq) (*inventory.AdjustStockResp, error) {
	delta := req.GetDelta()
	if delta == 0 || delta < -999999 || delta > 999999 {
		return nil, errs.InvalidField("delta", "调整数量为 -999999–999999 且不能为 0")
	}
	reason := strings.TrimSpace(req.GetReason())
	if reason == "" || utf8.RuneCountInString(reason) > 100 {
		return nil, errs.InvalidField("reason", "请填写 1–100 字的调整原因")
	}
	if req.GetBizNo() == "" || len(req.GetBizNo()) > 80 {
		return nil, errs.Invalid("业务号为 1–80 个字符")
	}
	resp := &inventory.AdjustStockResp{}
	err := store.Tx(ctx, s.db, func(tx *sql.Tx) error {
		if err := ownRow(ctx, tx, req.GetShopId(), req.GetSkuId()); err != nil {
			return err
		}
		err := tx.QueryRowContext(ctx, `SELECT id FROM stock_ledger WHERE biz_type='adjust' AND biz_no=? AND sku_id=?`, req.GetBizNo(), req.GetSkuId()).Scan(&resp.LedgerId)
		if err == nil {
			resp.Duplicate = true
			resp.Row, err = readRow(ctx, tx, req.GetSkuId())
			return err
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("inventory: 查询调整流水: %w", err)
		}
		n, err := store.Affected(tx.ExecContext(ctx, `UPDATE sku_stock SET available=available+?, version=version+1 WHERE sku_id=? AND available+?>=0`,
			delta, req.GetSkuId(), delta))
		if err != nil {
			return fmt.Errorf("inventory: 调整可售: %w", err)
		}
		if n == 0 {
			var available int32
			if err := tx.QueryRowContext(ctx, `SELECT available FROM sku_stock WHERE sku_id=?`, req.GetSkuId()).Scan(&available); err != nil {
				return err
			}
			return errs.Business("INVENTORY_INSUFFICIENT", fmt.Sprintf("可售库存只有 %d 件，不能减少 %d 件", available, -delta)).With("available", available)
		}
		if resp.LedgerId, err = s.ids.Next(); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO stock_ledger (id, sku_id, biz_type, biz_no, delta_available, delta_reserved, delta_sold, operator, reason, created_at)
VALUES (?, ?, 'adjust', ?, ?, 0, 0, ?, ?, UTC_TIMESTAMP(3))`, resp.LedgerId, req.GetSkuId(), req.GetBizNo(), delta, req.GetOperator(), reason); err != nil {
			return fmt.Errorf("inventory: 写调整流水: %w", err)
		}
		if err := s.stockSignals(ctx, tx, req.GetSkuId(), delta); err != nil {
			return err
		}
		resp.Row, err = readRow(ctx, tx, req.GetSkuId())
		return err
	})
	if err != nil {
		return nil, err
	}
	if !resp.Duplicate {
		s.invalidateAvail(req.GetSkuId())
	}
	return resp, nil
}

// ListLedger 库存流水（M-INV-03）：按 id 倒序，cursor 为上一页最后一条的 id。
func (s *Service) ListLedger(ctx context.Context, req *inventory.LedgerReq) (*inventory.LedgerResp, error) {
	limit := int(req.GetLimit())
	if limit < 1 || limit > 100 {
		return nil, errs.Invalid("每页 1–100 条")
	}
	var owner int64
	var retired bool
	if err := s.db.QueryRowContext(ctx, `SELECT shop_id, retired FROM sku_stock WHERE sku_id=?`, req.GetSkuId()).Scan(&owner, &retired); errors.Is(err, sql.ErrNoRows) {
		return nil, errs.NotFound
	} else if err != nil {
		return nil, err
	}
	if owner != req.GetShopId() || retired {
		return nil, errs.NotFound
	}
	where := ` WHERE sku_id=?`
	args := []any{req.GetSkuId()}
	if req.IsSetCursor() {
		where += ` AND id<?`
		args = append(args, req.GetCursor())
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, created_at, biz_type, biz_no, delta_available, delta_reserved, operator, reason FROM stock_ledger`+
		where+` ORDER BY id DESC LIMIT ?`, append(args, limit+1)...)
	if err != nil {
		return nil, fmt.Errorf("inventory: 查询库存流水: %w", err)
	}
	defer rows.Close()
	resp := &inventory.LedgerResp{Items: []*inventory.LedgerEntry{}}
	for rows.Next() {
		var e inventory.LedgerEntry
		var created time.Time
		if err := rows.Scan(&e.Id, &created, &e.BizType, &e.BizNo, &e.DeltaAvailable, &e.DeltaReserved, &e.Operator, &e.Reason); err != nil {
			return nil, err
		}
		// 保持已有流水展示类型；助手独立业务类型只用于数据库幂等隔离。
		if e.BizType == "agent_adjust" {
			e.BizType = "adjust"
		}
		e.CreatedAtMs = created.UnixMilli()
		resp.Items = append(resp.Items, &e)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(resp.Items) > limit {
		resp.Items, resp.HasMore = resp.Items[:limit], true
	}
	return resp, nil
}

// SetAlertThreshold 设置预警阈值（M-INV-04），并按新阈值立即判断是否需要提醒。
func (s *Service) SetAlertThreshold(ctx context.Context, req *inventory.AlertThresholdReq) (*inventory.ShopStockRow, error) {
	if req.GetThreshold() < 0 || req.GetThreshold() > 99999 {
		return nil, errs.InvalidField("alert_threshold", "预警阈值为 0–99999 的整数")
	}
	var row *inventory.ShopStockRow
	err := store.Tx(ctx, s.db, func(tx *sql.Tx) error {
		if err := ownRow(ctx, tx, req.GetShopId(), req.GetSkuId()); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE sku_stock SET alert_threshold=? WHERE sku_id=?`, req.GetThreshold(), req.GetSkuId()); err != nil {
			return fmt.Errorf("inventory: 更新预警阈值: %w", err)
		}
		if err := s.stockSignals(ctx, tx, req.GetSkuId(), 0); err != nil {
			return err
		}
		var err error
		row, err = readRow(ctx, tx, req.GetSkuId())
		return err
	})
	return row, err
}

// SyncSkus 商品保存后同步规格（规则见 syncSkus）；商品服务保存时同事务发布的 product.skus_changed 走同一逻辑。
func (s *Service) SyncSkus(ctx context.Context, req *inventory.SyncSkusReq) (*inventory.Empty, error) {
	err := store.Tx(ctx, s.db, func(tx *sql.Tx) error {
		return syncSkus(ctx, tx, req.GetShopId(), req.GetItems(), req.GetRetiredSkuIds())
	})
	if err != nil {
		return nil, err
	}
	return &inventory.Empty{}, nil
}

// syncSkus 缺少库存行的规格按初始可售建行（已低于阈值的视为已提醒，不为新建发布预警），已有的行不变；
// 商品库删除的规格标记为已删除。重复执行结果相同。
func syncSkus(ctx context.Context, tx *sql.Tx, shopID int64, items []*inventory.StockInit, retired []int64) error {
	for _, it := range items {
		if _, err := tx.ExecContext(ctx, `INSERT IGNORE INTO sku_stock (sku_id, shop_id, available, low_alerted) VALUES (?, ?, ?, ?)`,
			it.GetSkuId(), shopID, it.GetAvailable(), it.GetAvailable() <= defaultThreshold); err != nil {
			return fmt.Errorf("inventory: 初始化规格库存: %w", err)
		}
	}
	if len(retired) == 0 {
		return nil
	}
	args := []any{shopID}
	for _, id := range retired {
		args = append(args, id)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE sku_stock SET retired=TRUE WHERE shop_id=? AND sku_id IN (`+placeholders(len(retired))+`)`, args...); err != nil {
		return fmt.Errorf("inventory: 标记已删除规格: %w", err)
	}
	return nil
}
