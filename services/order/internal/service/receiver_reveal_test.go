package service

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/Zesadv7/voyacart-agent/api/gen/merchant"
	"github.com/Zesadv7/voyacart-agent/api/gen/order"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/pii"
)

func TestShopReceiverRevealAuditsBeforeResponseAndSharesDailyLimit(t *testing.T) {
	ctx := t.Context()
	s, db, _ := newService(t, &fakeStock{reserved: map[string]bool{}, released: map[string]bool{}})
	box, err := pii.New(map[uint16][]byte{1: []byte("0123456789abcdef0123456789abcdef")}, 1, []byte("fedcba9876543210fedcba9876543210"))
	if err != nil {
		t.Fatal(err)
	}
	s.Checkout = &Checkout{PII: box}
	create := createReq("receiver-reveal")
	create.Receiver = box.Seal(`{"receiver":"林雾","phone":"13812345678","region":"上海市 浦东新区","detail":"世纪大道 1 号"}`, receiverAAD(buyer))
	create.Shops = append(create.Shops, &order.ShopInput{ShopId: 20, Items: create.Shops[0].Items})
	placed, err := s.CreateTrade(ctx, create)
	if err != nil {
		t.Fatal(err)
	}
	trade := placed.GetTrade()
	first, second := trade.GetOrders()[0], trade.GetOrders()[1]
	const staff int64 = 75
	s.ReceiverStaffAccess = func(_ context.Context, req *merchant.StaffShopReq) (*merchant.StaffAccess, error) {
		permissions := []string{"orders.view"}
		if req.GetAccountId() == staff {
			permissions = append(permissions, "orders.reveal")
		}
		return &merchant.StaffAccess{Shop: &merchant.StaffShop{ShopId: req.GetShopId()}, Permissions: permissions}, nil
	}
	request := func(i int, shop, employee int64, no string) *order.RevealShopReceiverReq {
		return &order.RevealShopReceiverReq{StaffId: employee, ShopId: shop, OrderNo: no, RequestKey: fmt.Sprintf("%064x", i), RequestId: fmt.Sprintf("%024x", i)}
	}
	if result, err := s.RevealShopReceiver(ctx, request(1, first.ShopId, staff+1, first.OrderNo)); result != nil || !errs.Is(err, errs.PermissionDenied) {
		t.Fatalf("没有权限仍返回资料: %v", err)
	}
	if result, err := s.RevealShopReceiver(ctx, request(1, second.ShopId, staff, first.OrderNo)); result != nil || !errs.Is(err, errs.NotFound) {
		t.Fatalf("跨店仍返回资料: %v", err)
	}
	if _, err := db.ExecContext(ctx, `CREATE TRIGGER deny_receiver_audit BEFORE INSERT ON order_receiver_audit
FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='fixture audit write unavailable'`); err != nil {
		t.Fatal(err)
	}
	ref := request(1, first.ShopId, staff, first.OrderNo)
	if result, err := s.RevealShopReceiver(ctx, ref); result != nil || err == nil {
		t.Fatal("审计写入失败仍返回了收件资料")
	}
	var count int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM order_receiver_quota WHERE staff_id=?`, staff).Scan(&count); err != nil || count != 0 {
		t.Fatalf("审计失败未回滚限额记录: %d, %v", count, err)
	}
	if _, err := db.ExecContext(ctx, `DROP TRIGGER deny_receiver_audit`); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		result, err := s.RevealShopReceiver(ctx, ref)
		if err != nil || result.GetName() != "林雾" || result.GetPhone() != "13812345678" ||
			!strings.Contains(result.GetAddress(), "世纪大道 1 号") || result.GetRemainingToday() != 49 {
			t.Fatalf("完整资料或重放配额异常: %v", err)
		}
	}
	another := request(1, second.ShopId, staff, second.OrderNo)
	if result, err := s.RevealShopReceiver(ctx, another); result != nil || !errs.Is(err, errs.IdempotencyReused) {
		t.Fatalf("原请求号被复用到另一订单: %v", err)
	}
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM order_receiver_audit WHERE staff_id=? AND shop_id=? AND order_no=? AND request_id=?`,
		staff, first.ShopId, first.OrderNo, ref.GetRequestId()).Scan(&count); err != nil || count != 1 {
		t.Fatalf("审计未按原员工、店铺、订单和请求号保存，或重放重复记录: %d, %v", count, err)
	}
	// 该员工已用 49 次，另一店铺的并发查看仅允许最后一条，其余必须返回 429。
	if _, err := db.ExecContext(ctx, `UPDATE order_receiver_quota SET used=49 WHERE staff_id=?`, staff); err != nil {
		t.Fatal(err)
	}
	type outcome struct {
		value *order.RevealedReceiver
		err   error
	}
	start, results := make(chan struct{}), make(chan outcome, 2)
	for i := 2; i < 4; i++ {
		go func() {
			<-start
			result, err := s.RevealShopReceiver(ctx, request(i, second.ShopId, staff, second.OrderNo))
			results <- outcome{result, err}
		}()
	}
	close(start)
	success, limited := 0, 0
	for range 2 {
		res := <-results
		switch {
		case res.err == nil && res.value != nil && res.value.GetRemainingToday() == 0:
			success++
		case res.value == nil && errs.Is(res.err, errs.New(429, "RECEIVER_REVEAL_DAILY_LIMIT", "")):
			limited++
		default:
			t.Fatalf("最后一次配额并发返回异常: %v", res.err)
		}
	}
	if success != 1 || limited != 1 {
		t.Fatalf("应恰好一人获得最后一次配额: success=%d limited=%d", success, limited)
	}
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM order_receiver_audit WHERE staff_id=?`, staff).Scan(&count); err != nil || count != 2 {
		t.Fatalf("拒绝的请求不应多写一条成功审计: %d, %v", count, err)
	}
}
