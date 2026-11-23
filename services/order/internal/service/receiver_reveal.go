package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/merchant"
	"github.com/Zesadv7/voyacart-agent/api/gen/order"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
)

const receiverDailyLimit = 50

var (
	receiverRequestKey = regexp.MustCompile(`^[a-f0-9]{64}$`)
	receiverRequestID  = regexp.MustCompile(`^[a-f0-9]{24}$`)
)

// RevealShopReceiver 仅在权限、归属与审计共同通过后返回收货快照。
func (s *Service) RevealShopReceiver(ctx context.Context, req *order.RevealShopReceiverReq) (*order.RevealedReceiver, error) {
	staff, shop, no := req.GetStaffId(), req.GetShopId(), req.GetOrderNo()
	if staff <= 0 || !receiverRequestKey.MatchString(req.GetRequestKey()) || !receiverRequestID.MatchString(req.GetRequestId()) {
		return nil, errs.Invalid("收货资料查看请求不合法")
	}
	shard, err := s.shopOrderShard(shop, no)
	if err != nil {
		return nil, err
	}
	if s.ReceiverStaffAccess == nil {
		return nil, errs.Degraded("receiver_permissions")
	}
	access, err := s.ReceiverStaffAccess(ctx, &merchant.StaffShopReq{AccountId: staff, ShopId: shop})
	if err != nil {
		return nil, err
	}
	if access.GetShop().GetShopId() != shop || !slices.Contains(access.GetPermissions(), "orders.reveal") {
		return nil, errs.PermissionDenied.With("permission", "orders.reveal")
	}
	if err := s.needCheckout(); err != nil {
		return nil, err
	}

	var buyer int64
	var cipher []byte
	err = shard.DB.QueryRowContext(ctx, shard.SQL(`SELECT buyer_id, receiver FROM {shop_order} WHERE order_no=? AND shop_id=?`, "shop_order"), no, shop).
		Scan(&buyer, &cipher)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errs.NotFound
	}
	if err != nil {
		return nil, fmt.Errorf("order: 读取收货快照: %w", err)
	}
	plain, err := s.Checkout.PII.Open(cipher, receiverAAD(buyer))
	if err != nil {
		return nil, fmt.Errorf("order: 解密收货快照: %w", err)
	}
	var address struct{ Receiver, Phone, Region, Detail string }
	if err := json.Unmarshal([]byte(plain), &address); err != nil {
		return nil, errors.New("order: 收货快照格式无效")
	}
	if address.Receiver == "" || address.Phone == "" || address.Detail == "" {
		return nil, errs.Degraded("receiver_snapshot")
	}

	// 每日上限按中国标准时间计算，员工跨店共享分片 00 上的一行配额。
	day := time.Now().UTC().Add(8 * time.Hour).Format(time.DateOnly)
	var used int32
	err = store.Tx(ctx, s.router.ByShard(0).DB, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO order_receiver_quota (staff_id, quota_day) VALUES (?, ?)
ON DUPLICATE KEY UPDATE staff_id=staff_id`, staff, day); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT used FROM order_receiver_quota WHERE staff_id=? AND quota_day=? FOR UPDATE`, staff, day).Scan(&used); err != nil {
			return err
		}
		var auditedShop int64
		var auditedOrder string
		err := tx.QueryRowContext(ctx, `SELECT shop_id, order_no FROM order_receiver_audit WHERE staff_id=? AND quota_day=? AND request_key=?`,
			staff, day, req.GetRequestKey()).Scan(&auditedShop, &auditedOrder)
		if err == nil {
			if auditedShop != shop || auditedOrder != no {
				return errs.IdempotencyReused
			}
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if used >= receiverDailyLimit {
			return errs.New(http.StatusTooManyRequests, "RECEIVER_REVEAL_DAILY_LIMIT", "今天的收货资料查看次数已用完")
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO order_receiver_audit
(staff_id, quota_day, request_key, request_id, shop_id, order_no, created_at)
VALUES (?, ?, ?, ?, ?, ?, UTC_TIMESTAMP(3))`, staff, day, req.GetRequestKey(), req.GetRequestId(), shop, no); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE order_receiver_quota SET used=used+1 WHERE staff_id=? AND quota_day=?`, staff, day)
		used++
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("order: 写收货资料查看审计: %w", err)
	}
	return &order.RevealedReceiver{
		Name: address.Receiver, Phone: address.Phone, Address: strings.TrimSpace(address.Region + " " + address.Detail),
		RemainingToday: receiverDailyLimit - used,
	}, nil
}
