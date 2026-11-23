package main

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/kitex/client/callopt"

	"github.com/Zesadv7/voyacart-agent/api/gen/merchant"
	"github.com/Zesadv7/voyacart-agent/api/gen/order"
	"github.com/Zesadv7/voyacart-agent/api/gen/order/orderservice"
)

type revealAccessRPC struct{ accountRPC }

func (m *revealAccessRPC) GetStaffAccess(ctx context.Context, req *merchant.StaffShopReq, opts ...callopt.Option) (*merchant.StaffAccess, error) {
	access, err := m.accountRPC.GetStaffAccess(ctx, req, opts...)
	if err == nil && req.GetShopId() == 101 {
		access.Permissions = append(access.Permissions, "orders.reveal")
	}
	return access, err
}

type revealOrderRPC struct {
	orderservice.Client
	calls int
	last  *order.RevealShopReceiverReq
	err   error
}

func (s *revealOrderRPC) RevealShopReceiver(_ context.Context, req *order.RevealShopReceiverReq, _ ...callopt.Option) (*order.RevealedReceiver, error) {
	s.calls++
	s.last = req
	return &order.RevealedReceiver{Name: "测试收件人", Phone: "13812345678", Address: "测试完整地址", RemainingToday: 49}, s.err
}

func TestMerchantRevealUsesCurrentPermissionAndReturnsOnlyAfterOrderAudit(t *testing.T) {
	rpc := &revealOrderRPC{}
	g := testGateway(t, &revealAccessRPC{})
	g.orders = rpc
	hz := server.New()
	g.register(hz)
	allowed := testToken(t, g, 70, 101)
	denied := testToken(t, g, 70, 102)
	const path = "/orders/O-example/receiver-reveal"
	out := request(t, hz, "POST", path, denied, "reveal-1", "", 403)
	if strings.Contains(out, "测试完整地址") || rpc.calls != 0 {
		t.Fatal("只有 orders.view 的店铺仍调用了可读完整地址的 RPC")
	}
	request(t, hz, "POST", path, allowed, "", "", 400)
	if rpc.calls != 0 {
		t.Fatal("缺请求号仍调用了订单服务")
	}
	rpc.err = errors.New("test: audit unavailable")
	out = request(t, hz, "POST", path, allowed, "reveal-1", `{"staff_id":"71","shop_id":"102"}`, 500)
	if strings.Contains(out, "测试完整地址") || rpc.calls != 1 {
		t.Fatal("审计失败仍返回了资料")
	}
	rpc.err = nil
	out = request(t, hz, "POST", path, allowed, "reveal-1", "", 200)
	if !strings.Contains(out, `"remaining_today":49`) || !strings.Contains(out, "测试完整地址") {
		t.Fatal("成功后未返回现有页面契约")
	}
	req := rpc.last
	if req.GetStaffId() != 70 || req.GetShopId() != 101 || req.GetOrderNo() != "O-example" || len(req.GetRequestKey()) != 64 || len(req.GetRequestId()) != 24 {
		t.Fatal("订单服务未收到会话身份、店铺、订单号及脱敏的审计请求身份")
	}
}
