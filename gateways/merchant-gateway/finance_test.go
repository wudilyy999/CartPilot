package main

import (
	"context"
	"io"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/kitex/client/callopt"

	"github.com/Zesadv7/voyacart-agent/api/gen/merchant"
	"github.com/Zesadv7/voyacart-agent/api/gen/merchant/merchantservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/settlement"
	"github.com/Zesadv7/voyacart-agent/api/gen/settlement/settlementservice"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/pii"
)

type withdrawalMerchantRPC struct {
	merchantservice.Client
	status string
	err    error
	calls  []string
}

func (m *withdrawalMerchantRPC) GetShop(_ context.Context, req *merchant.ByIdReq, _ ...callopt.Option) (*merchant.Shop, error) {
	m.calls = append(m.calls, "merchant shop "+id(req.GetId()))
	return &merchant.Shop{Status: m.status}, m.err
}

type withdrawalSettlementRPC struct {
	settlementservice.Client
	merchant *withdrawalMerchantRPC
	original settlement.WithdrawReq
}

func (s *withdrawalSettlementRPC) Withdraw(_ context.Context, req *settlement.WithdrawReq, _ ...callopt.Option) (*settlement.PostEntriesResp, error) {
	s.merchant.calls = append(s.merchant.calls, "withdraw "+id(req.GetShopId()))
	s.original = *req
	return &settlement.PostEntriesResp{Applied: true}, nil
}

func (s *withdrawalSettlementRPC) GetWithdrawalByRequest(_ context.Context, req *settlement.WithdrawReq, _ ...callopt.Option) (*settlement.Withdrawal, error) {
	s.merchant.calls = append(s.merchant.calls, "lookup "+id(req.GetShopId()))
	if s.original.BizNo != req.GetBizNo() || s.original.ShopId != req.GetShopId() || s.original.AmountCents != req.GetAmountCents() {
		return nil, errs.NotFound
	}
	return &settlement.Withdrawal{Id: 404, AmountCents: req.GetAmountCents(), Status: "frozen"}, nil
}

func TestWithdrawalChecksAuthoritativeShopAndKeepsOriginalLookup(t *testing.T) {
	m := &withdrawalMerchantRPC{status: "active"}
	box, err := pii.New(map[uint16][]byte{1: randBytes(32)}, 1, randBytes(32))
	if err != nil {
		t.Fatal(err)
	}
	g := &gateway{merchant: m, settlement: &withdrawalSettlementRPC{merchant: m}, box: box,
		log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	hz := server.New()
	const path = "/finance/withdrawals"
	// 直接测试幂等缓存未命中的处理器；模拟员工权限仍有效、快照未更新。
	hz.POST(routePrefix+path, func(ctx context.Context, c *app.RequestContext) {
		c.Set(identityKey, identity{staff: 70, shop: 101, access: &merchant.StaffAccess{
			Role: "owner", Shop: &merchant.StaffShop{Status: "active"}, Permissions: []string{"finance.view", "finance.withdraw"},
		}})
		g.withdraw(ctx, c)
	})
	wrong := request(t, hz, "POST", path, "", "other-shop", `{"amount_cents":1000,"shop_id":"102","staff_id":"70"}`, 409)
	if !strings.Contains(wrong, "SHOP_CONTEXT_CHANGED") || len(m.calls) != 0 {
		t.Fatalf("错误店铺必须在调用领域服务前被拒绝: %s, %v", wrong, m.calls)
	}
	const body = `{"amount_cents":1000,"shop_id":"101","staff_id":"70"}`
	original := request(t, hz, "POST", path, "", "first-withdrawal", body, 201)
	if !slices.Equal(m.calls, []string{"merchant shop 101", "withdraw 101", "lookup 101"}) || !strings.Contains(original, `"id":"404"`) {
		t.Fatalf("提现调用顺序或结果错误：%v，%s", m.calls, original)
	}

	for _, tc := range []struct {
		status   string
		stateErr error
		key      string
		want     int
		code     string
	}{
		{status: "frozen", key: "frozen-new", want: 422, code: "SHOP_FROZEN"},
		{status: "terminated", key: "terminated-new", want: 422, code: "SHOP_NOT_ACTIVE"},
		{stateErr: errs.NotFound, key: "absent-new", want: 404, code: "NOT_FOUND"},
		{stateErr: context.DeadlineExceeded, key: "unavailable-new", want: 503, code: "DEGRADED"},
	} {
		t.Run(tc.key, func(t *testing.T) {
			m.status, m.err, m.calls = tc.status, tc.stateErr, nil
			out := request(t, hz, "POST", path, "", tc.key, body, tc.want)
			if !strings.Contains(out, tc.code) || !slices.Equal(m.calls, []string{"merchant shop 101", "lookup 101"}) {
				t.Fatalf("不应创建新单：调用 %v，结果 %s", m.calls, out)
			}
		})
	}
	m.status, m.err, m.calls = "frozen", nil, nil
	if replay := request(t, hz, "POST", path, "", "first-withdrawal", body, 201); replay != original ||
		!slices.Equal(m.calls, []string{"merchant shop 101", "lookup 101"}) {
		t.Fatalf("冻结后必须只读核对原单：调用 %v，结果 %s", m.calls, replay)
	}
}

type balanceSettlementRPC struct {
	settlementservice.Client
	missing error
}

func (s balanceSettlementRPC) GetAccount(_ context.Context, req *settlement.GetAccountReq, _ ...callopt.Option) (*settlement.Account, error) {
	if req.OwnerId == 101 && req.Type == "merchant_pending" {
		return &settlement.Account{BalanceCents: 321}, nil
	}
	return nil, s.missing
}

func TestMerchantBalancesBeforeFirstEntry(t *testing.T) {
	for _, tc := range []struct {
		failure error
		status  int
	}{{errs.NotFound, 200}, {context.DeadlineExceeded, 503}} {
		g := &gateway{settlement: balanceSettlementRPC{missing: tc.failure}, log: slog.New(slog.NewTextHandler(io.Discard, nil))}
		hz := server.New()
		hz.GET(routePrefix+"/finance/account", func(ctx context.Context, c *app.RequestContext) {
			c.Set(identityKey, identity{staff: 70, shop: 101})
			g.financeAccount(ctx, c)
		})
		out := request(t, hz, "GET", "/finance/account", "", "", "", tc.status)
		if tc.status == 200 && (!strings.Contains(out, `"pending_cents":321`) || !strings.Contains(out, `"available_cents":0`) || !strings.Contains(out, `"frozen_cents":0`)) {
			t.Fatalf("分账户余额错误 %s", out)
		}
	}
}
