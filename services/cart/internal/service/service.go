// Package service 实现 cart 服务（docs/platform/04 §5、09 §6）：
// 购物车行以 MySQL 为准（按 user_id%16 分表），Redis 仅作角标短时削峰缓存。
package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	cart "github.com/Zesadv7/voyacart-agent/api/gen/cart"
	"github.com/Zesadv7/voyacart-agent/api/gen/inventory"
	"github.com/Zesadv7/voyacart-agent/api/gen/product"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
	"github.com/redis/go-redis/v9"
)

const (
	cartShards = 16
	maxLines   = 120
	countTTL   = 5 * time.Second
	maxBatch   = 120
	// lockWaitSeconds 是 GET_LOCK 等待秒数，必须小于网关 RPC 超时（3 秒），等不到锁时返回可重试错误。
	lockWaitSeconds = 1
)

type Service struct {
	db  *sql.DB
	rdb redis.Cmdable
	pfx string
	log *slog.Logger

	GetSkus  func(context.Context, *product.GetSkusReq) (*product.SkuSnapshots, error)
	GetStock func(context.Context, *inventory.ListSkusReq) (*inventory.GetStockResp, error)
}

func New(db *sql.DB, rdb redis.Cmdable, prefix string, log *slog.Logger) *Service {
	return &Service{db: db, rdb: rdb, pfx: prefix, log: log}
}

func table(uid int64) string { return fmt.Sprintf("cart_item_%02d", uid%cartShards) }

func (s *Service) countKey(uid int64) string {
	return s.pfx + "cart:count:" + strconv.FormatInt(uid, 10)
}

// withUserLock 串行化同一用户的购物车写，保证 120 行上限不被并发突破。
// 用户锁与事务在同一个连接上：只占用一个池连接，连接池再小也不会因持锁等待第二个连接而死锁。
func (s *Service) withUserLock(ctx context.Context, uid int64, fn func(*sql.Tx) error) error {
	name := s.pfx + "cart:lock:" + strconv.FormatInt(uid, 10)
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	var locked int
	if err := conn.QueryRowContext(ctx, `SELECT GET_LOCK(?, ?)`, name, lockWaitSeconds).Scan(&locked); err != nil {
		return err
	}
	if locked != 1 {
		return errCartBusy
	}
	defer func() {
		// 释放失败时锁随连接关闭由 MySQL 回收；记录下来以便排查锁忙。
		if _, err := conn.ExecContext(context.WithoutCancel(ctx), `SELECT RELEASE_LOCK(?)`, name); err != nil {
			s.log.ErrorContext(ctx, "cart: 释放用户锁失败", "user_id", uid, "err", err)
		}
	}()
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("cart: 开启事务: %w", err)
	}
	if err := fn(tx); err != nil {
		if rbErr := tx.Rollback(); rbErr != nil {
			return errors.Join(err, fmt.Errorf("cart: 回滚: %w", rbErr))
		}
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("cart: 提交: %w", err)
	}
	return nil
}

// errCartBusy 同一用户的另一笔购物车写入仍持有锁；可用同一幂等键重试。
var errCartBusy = &errs.Error{Status: http.StatusConflict, Code: "CART_BUSY", Message: "购物车正在处理中，请稍后重试", Retryable: true}

func validUser(uid int64) error {
	if uid <= 0 {
		return errs.Invalid("用户不合法")
	}
	return nil
}

func validSkus(ids []int64) error {
	if len(ids) == 0 || len(ids) > maxBatch {
		return errs.Invalid("批量数量不合法")
	}
	for _, id := range ids {
		if id <= 0 {
			return errs.Invalid("商品不合法")
		}
	}
	return nil
}

// Add 加购：同 SKU 累加，超出该 SKU 权威限购时截断到上限并标记 capped；受单用户 120 行上限约束。
func (s *Service) Add(ctx context.Context, req *cart.AddReq) (*cart.AddResp, error) {
	it := req.GetItem()
	uid := req.GetUserId()
	if err := validUser(uid); err != nil {
		return nil, err
	}
	if it.GetSkuId() <= 0 || it.GetQuantity() <= 0 || it.GetPurchaseLimit() <= 0 {
		return nil, errs.Invalid("加购参数不合法")
	}
	cap := it.GetPurchaseLimit()
	resp := &cart.AddResp{}
	err := s.withUserLock(ctx, uid, func(tx *sql.Tx) error {
		tbl := table(uid)
		var n int
		if err := tx.QueryRowContext(ctx, fmt.Sprintf(`SELECT COUNT(*) FROM %s WHERE user_id=?`, tbl), uid).Scan(&n); err != nil {
			return err
		}
		var cur int32
		err := tx.QueryRowContext(ctx, fmt.Sprintf(`SELECT quantity FROM %s WHERE user_id=? AND sku_id=?`, tbl), uid, it.GetSkuId()).Scan(&cur)
		wanted := cur + it.GetQuantity()
		resp.Quantity = min(wanted, cap)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			if n >= maxLines {
				return errs.Business("CART_FULL", "购物车已满")
			}
			_, err = tx.ExecContext(ctx, fmt.Sprintf(`INSERT INTO %s
(user_id, sku_id, spu_id, shop_id, title, image, quantity, selected, price_at_add_cents, valid, added_at)
VALUES (?, ?, ?, ?, ?, ?, ?, 1, ?, 1, UTC_TIMESTAMP(3))`, tbl),
				uid, it.GetSkuId(), it.GetSpuId(), it.GetShopId(), it.GetTitle(), it.GetImage(), resp.Quantity, it.GetPriceCents())
		case err == nil:
			// 网关已确认该规格可售，失效行重新加购即恢复有效。
			_, err = tx.ExecContext(ctx, fmt.Sprintf(`UPDATE %s SET quantity=?, selected=1, valid=1 WHERE user_id=? AND sku_id=?`, tbl),
				resp.Quantity, uid, it.GetSkuId())
		}
		if err != nil {
			return err
		}
		resp.Capped = resp.Quantity < wanted
		return tx.QueryRowContext(ctx, fmt.Sprintf(`SELECT COALESCE(SUM(quantity),0) FROM %s WHERE user_id=? AND valid=1`, tbl), uid).Scan(&resp.Count)
	})
	if err != nil {
		return nil, fmt.Errorf("cart: 加购: %w", err)
	}
	s.invalidate(ctx, uid)
	return resp, nil
}

// SetQuantity 修改数量；数量必须 ≥1，删除只能走 Remove，避免缺省或 0 把行删掉。
func (s *Service) SetQuantity(ctx context.Context, req *cart.SetQtyReq) (*cart.Empty, error) {
	uid := req.GetUserId()
	if err := validUser(uid); err != nil {
		return nil, err
	}
	if req.GetSkuId() <= 0 {
		return nil, errs.Invalid("商品不合法")
	}
	if req.GetQuantity() <= 0 {
		return nil, errs.Invalid("数量至少为 1")
	}
	tbl := table(uid)
	res, err := s.db.ExecContext(ctx, fmt.Sprintf(`UPDATE %s SET quantity=? WHERE user_id=? AND sku_id=?`, tbl),
		req.GetQuantity(), uid, req.GetSkuId())
	if err != nil {
		return nil, fmt.Errorf("cart: 修改数量: %w", err)
	}
	n, err := store.Affected(res, nil)
	if err != nil {
		return nil, err
	}
	if n == 0 {
		// MySQL 对值未变化的行报告 0 行受影响，需再确认行是否存在。
		var exists int
		err := s.db.QueryRowContext(ctx, fmt.Sprintf(`SELECT 1 FROM %s WHERE user_id=? AND sku_id=?`, tbl), uid, req.GetSkuId()).Scan(&exists)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, errs.Business("CART_LINE_NOT_FOUND", "购物车中没有该商品")
		}
		if err != nil {
			return nil, fmt.Errorf("cart: 确认购物车行: %w", err)
		}
	}
	s.invalidate(ctx, uid)
	return &cart.Empty{}, nil
}

// ChangeSku 换规格（B-CART-03）：同一事务内删除旧行并合并到新规格行；新行沿用旧行勾选状态，数量受新规格限购约束。
func (s *Service) ChangeSku(ctx context.Context, req *cart.ChangeSkuReq) (*cart.ChangeSkuResp, error) {
	uid := req.GetUserId()
	if err := validUser(uid); err != nil {
		return nil, err
	}
	it := req.GetItem()
	if req.GetFromSkuId() <= 0 || it.GetSkuId() <= 0 || it.GetSkuId() == req.GetFromSkuId() || it.GetQuantity() <= 0 || it.GetPurchaseLimit() <= 0 {
		return nil, errs.Invalid("换规格参数不合法")
	}
	resp := &cart.ChangeSkuResp{}
	err := s.withUserLock(ctx, uid, func(tx *sql.Tx) error {
		tbl := table(uid)
		var selected int
		err := tx.QueryRowContext(ctx, fmt.Sprintf(`SELECT selected FROM %s WHERE user_id=? AND sku_id=? FOR UPDATE`, tbl), uid, req.GetFromSkuId()).Scan(&selected)
		if errors.Is(err, sql.ErrNoRows) {
			return errs.Business("CART_LINE_NOT_FOUND", "购物车中没有该商品")
		}
		if err != nil {
			return err
		}
		var cur int32
		err = tx.QueryRowContext(ctx, fmt.Sprintf(`SELECT quantity FROM %s WHERE user_id=? AND sku_id=? FOR UPDATE`, tbl), uid, it.GetSkuId()).Scan(&cur)
		if errors.Is(err, sql.ErrNoRows) {
			resp.Quantity = min(it.GetQuantity(), it.GetPurchaseLimit())
			_, err = tx.ExecContext(ctx, fmt.Sprintf(`INSERT INTO %s
(user_id, sku_id, spu_id, shop_id, title, image, quantity, selected, price_at_add_cents, valid, added_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 1, UTC_TIMESTAMP(3))`, tbl),
				uid, it.GetSkuId(), it.GetSpuId(), it.GetShopId(), it.GetTitle(), it.GetImage(), resp.Quantity, selected, it.GetPriceCents())
		} else if err == nil {
			resp.Merged = true
			resp.Quantity = min(cur+it.GetQuantity(), it.GetPurchaseLimit())
			_, err = tx.ExecContext(ctx, fmt.Sprintf(`UPDATE %s SET quantity=? WHERE user_id=? AND sku_id=?`, tbl), resp.Quantity, uid, it.GetSkuId())
		}
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, fmt.Sprintf(`DELETE FROM %s WHERE user_id=? AND sku_id=?`, tbl), uid, req.GetFromSkuId())
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("cart: 换规格: %w", err)
	}
	s.invalidate(ctx, uid)
	return resp, nil
}

func (s *Service) Remove(ctx context.Context, req *cart.RemoveReq) (*cart.Empty, error) {
	uid := req.GetUserId()
	if err := validUser(uid); err != nil {
		return nil, err
	}
	if err := validSkus(req.GetSkuIds()); err != nil {
		return nil, err
	}
	args := make([]any, 0, len(req.GetSkuIds())+1)
	args = append(args, uid)
	placeholders := ""
	for _, sku := range req.GetSkuIds() {
		placeholders += ",?"
		args = append(args, sku)
	}
	_, err := s.db.ExecContext(ctx, fmt.Sprintf(`DELETE FROM %s WHERE user_id=? AND sku_id IN (%s)`, table(uid), placeholders[1:]), args...)
	if err != nil {
		return nil, fmt.Errorf("cart: 批量删除: %w", err)
	}
	s.invalidate(ctx, uid)
	return &cart.Empty{}, nil
}

// Select 勾选/取消：可按显式 sku_ids、店铺 shop_id，或全部。
func (s *Service) Select(ctx context.Context, req *cart.SelectReq) (*cart.Empty, error) {
	uid := req.GetUserId()
	if err := validUser(uid); err != nil {
		return nil, err
	}
	if ids := req.GetSkuIds(); len(ids) > 0 {
		if err := validSkus(ids); err != nil {
			return nil, err
		}
	}
	selected := 0
	if req.GetSelected() {
		selected = 1
	}
	tbl := table(uid)
	query := fmt.Sprintf(`UPDATE %s SET selected=? WHERE user_id=?`, tbl)
	args := []any{selected, uid}
	if ids := req.GetSkuIds(); len(ids) > 0 {
		query += ` AND sku_id IN (`
		for i, sku := range ids {
			if i > 0 {
				query += ","
			}
			query += "?"
			args = append(args, sku)
		}
		query += ")"
	}
	if req.GetShopId() != 0 {
		if req.GetShopId() < 0 {
			return nil, errs.Invalid("店铺不合法")
		}
		query += ` AND shop_id=?`
		args = append(args, req.GetShopId())
	}
	_, err := s.db.ExecContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("cart: 勾选: %w", err)
	}
	s.invalidate(ctx, uid)
	return &cart.Empty{}, nil
}

// SetValidity 由网关聚合购物车时回写：下架或无库存置失效，恢复可售置有效；ClearInvalid 与角标据此生效。
func (s *Service) SetValidity(ctx context.Context, req *cart.ValidityReq) (*cart.Empty, error) {
	uid := req.GetUserId()
	if err := validUser(uid); err != nil {
		return nil, err
	}
	if err := validSkus(req.GetSkuIds()); err != nil {
		return nil, err
	}
	valid := 0
	if req.GetValid() {
		valid = 1
	}
	args := []any{valid, uid}
	placeholders := ""
	for _, sku := range req.GetSkuIds() {
		placeholders += ",?"
		args = append(args, sku)
	}
	if _, err := s.db.ExecContext(ctx, fmt.Sprintf(`UPDATE %s SET valid=? WHERE user_id=? AND sku_id IN (%s)`, table(uid), placeholders[1:]), args...); err != nil {
		return nil, fmt.Errorf("cart: 回写失效标记: %w", err)
	}
	s.invalidate(ctx, uid)
	return &cart.Empty{}, nil
}

func (s *Service) ClearInvalid(ctx context.Context, req *cart.ByUserReq) (*cart.Empty, error) {
	uid := req.GetUserId()
	if err := validUser(uid); err != nil {
		return nil, err
	}
	_, err := s.db.ExecContext(ctx, fmt.Sprintf(`DELETE FROM %s WHERE user_id=? AND valid=0`, table(uid)), uid)
	if err != nil {
		return nil, fmt.Errorf("cart: 清空失效: %w", err)
	}
	s.invalidate(ctx, uid)
	return &cart.Empty{}, nil
}

func (s *Service) GetCart(ctx context.Context, req *cart.ByUserReq) (*cart.CartResp, error) {
	uid := req.GetUserId()
	if err := validUser(uid); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, fmt.Sprintf(`SELECT sku_id, spu_id, shop_id, title, image, quantity, selected, price_at_add_cents, valid FROM %s WHERE user_id=? ORDER BY added_at DESC, sku_id`, table(uid)), uid)
	if err != nil {
		return nil, fmt.Errorf("cart: 查询购物车: %w", err)
	}
	defer rows.Close()
	items := []*cart.CartLine{}
	var count int32
	for rows.Next() {
		var line cart.CartLine
		var selected, valid int
		if err := rows.Scan(&line.SkuId, &line.SpuId, &line.ShopId, &line.Title, &line.Image, &line.Quantity, &selected, &line.PriceAtAddCents, &valid); err != nil {
			return nil, err
		}
		line.Selected = selected == 1
		line.Valid = valid == 1
		line.PriceCents = line.PriceAtAddCents
		if line.Valid {
			count += line.Quantity
		}
		items = append(items, &line)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return &cart.CartResp{Items: items, Count: count}, nil
}

// Count 角标：Redis 短时缓存，未命中回源；TTL 极短，写后 DEL，旧值最多存活 countTTL。
func (s *Service) Count(ctx context.Context, req *cart.ByUserReq) (*cart.CountResp, error) {
	uid := req.GetUserId()
	if err := validUser(uid); err != nil {
		return nil, err
	}
	n, err := s.rdb.Get(ctx, s.countKey(uid)).Int()
	if err == nil {
		return &cart.CountResp{Count: int32(n)}, nil
	}
	redisDown := !errors.Is(err, redis.Nil)
	if redisDown {
		// 缓存不可用时回源数据库，角标照常返回；记录故障供告警。
		s.log.WarnContext(ctx, "cart: 读取角标缓存失败，回源数据库", "user_id", uid, "err", err)
	}
	var count int32
	if err := s.db.QueryRowContext(ctx, fmt.Sprintf(`SELECT COALESCE(SUM(quantity),0) FROM %s WHERE user_id=? AND valid=1`, table(uid)), uid).Scan(&count); err != nil {
		return nil, fmt.Errorf("cart: 回源角标: %w", err)
	}
	if redisDown {
		return &cart.CountResp{Count: count}, nil
	}
	if err := s.rdb.Set(ctx, s.countKey(uid), count, countTTL).Err(); err != nil {
		s.log.WarnContext(ctx, "cart: 写入角标缓存失败", "user_id", uid, "err", err)
	}
	return &cart.CountResp{Count: count}, nil
}

// invalidate 删除角标缓存；失败时旧值最多存活 countTTL，数据库为准，记录日志不阻断已提交的写入。
func (s *Service) invalidate(ctx context.Context, uid int64) {
	if err := s.rdb.Del(ctx, s.countKey(uid)).Err(); err != nil {
		s.log.WarnContext(ctx, "cart: 删除角标缓存失败", "user_id", uid, "err", err)
	}
}
