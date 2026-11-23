package service

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/Zesadv7/voyacart-agent/api/gen/aftersale"
	"github.com/Zesadv7/voyacart-agent/api/gen/order"
	"github.com/Zesadv7/voyacart-agent/pkg/aftersalepolicy"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
)

func TestAgentApplyReceiptAtomicAndStale(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	req := &aftersale.AgentApplyReq{
		Ref:         &aftersale.AgentApplyRef{BuyerId: buyerID, ProposalId: 1001},
		Fingerprint: strings.Repeat("a", 64), Application: createReq(typeRefundOnly, 27),
	}
	req.ExpectedOrderStatus = new("paid")
	orderStatus, orderErr := "paid", error(nil)
	f.s.ReadAgentOrder = func(ctx context.Context, item *order.OrderItemRef) (*order.OrderSummary, error) {
		if orderErr != nil {
			return nil, orderErr
		}
		r := req.Application
		return &order.OrderSummary{OrderNo: r.OrderNo, TradeNo: r.TradeNo, ShopId: r.ShopId, Status: orderStatus,
			CreatedAtMs: r.GetApplyDeadlineAtMs() - aftersalepolicy.ApplicationWindow.Milliseconds(),
			Lines:       []*order.OrderLine{{Id: r.OrderItemId, PayCents: r.Line.PayCents, Quantity: r.Line.Quantity}}}, nil
	}
	first, err := f.s.ApplyFromAgent(ctx, req)
	if err != nil || first.GetStatus() != "executed" || first.GetAsNo() == "" {
		t.Fatalf("申请: %+v %v", first, err)
	}
	second, err := f.s.ApplyFromAgent(ctx, req)
	if err != nil || second.GetAsNo() != first.GetAsNo() {
		t.Fatalf("重放: %+v %v", second, err)
	}
	// 申请已取消后重放同一提案，仍返回最初售后单且不会再创建。
	if _, err := f.s.Cancel(ctx, &aftersale.BuyerReq{AsNo: first.GetAsNo(), BuyerId: buyerID}); err != nil {
		t.Fatal(err)
	}
	second, err = f.s.ApplyFromAgent(ctx, req)
	if err != nil || second.GetAsNo() != first.GetAsNo() {
		t.Fatalf("取消后的重放: %+v %v", second, err)
	}
	req.Fingerprint = strings.Repeat("b", 64)
	if _, err := f.s.ApplyFromAgent(ctx, req); !errs.Is(err, errs.IdempotencyReused) {
		t.Fatalf("改指纹 %v", err)
	}
	req.Ref.ProposalId++
	stale, err := f.s.ApplyFromAgent(ctx, req)
	if err != nil || stale.GetStatus() != "stale" {
		t.Fatalf("旧售后快照本应失效: %+v %v", stale, err)
	}
	req.ExpectedLatestNo = first.GetAsNo()
	again, err := f.s.ApplyFromAgent(ctx, req)
	if err != nil || again.GetStatus() != "stale" {
		t.Fatalf("失效回执重放: %+v %v", again, err)
	}
	req.Ref.BuyerId++
	foreign, err := f.s.GetAgentApplyReceipt(ctx, req.Ref)
	if err != nil || foreign.GetStatus() != "not_found" {
		t.Fatalf("跨买家查单: %+v %v", foreign, err)
	}
	req.Ref.BuyerId = buyerID
	req.Ref.ProposalId++
	orderStatus = "shipped"
	stale, err = f.s.ApplyFromAgent(ctx, req)
	if err != nil || stale.GetStatus() != "stale" {
		t.Fatalf("订单锁后状态变化: %v %v", stale, err)
	}
	req.Ref.ProposalId++
	orderStatus = "paid"
	orderErr = errors.New("order temporarily unavailable")
	failed, err := f.s.ApplyFromAgent(ctx, req)
	if err != nil || failed.GetStatus() != "failed" {
		t.Fatalf("已知无写入的复核失败: %v %v", failed, err)
	}
	orderErr = nil
	failed, err = f.s.ApplyFromAgent(ctx, req)
	if err != nil || failed.GetStatus() != "failed" {
		t.Fatalf("失败回执不能重执行: %v %v", failed, err)
	}
	var count int
	if err := f.s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM aftersale WHERE order_item_id=27`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("售后单数 %d %v", count, err)
	}
}
