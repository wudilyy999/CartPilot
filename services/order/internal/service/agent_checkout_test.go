package service

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/redis/go-redis/v9"

	"github.com/Zesadv7/voyacart-agent/api/gen/order"
	"github.com/Zesadv7/voyacart-agent/api/gen/user"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
)

func TestAgentCheckoutRejectsChangedVersion(t *testing.T) {
	f := newCheckout(t)
	ctx := context.Background()
	view := f.create(t)
	ref := &order.AgentCheckoutRef{BuyerId: buyer, ProposalId: 101}
	req := &order.AgentCheckoutReq{Ref: ref, SessionId: view.GetId(), Version: view.GetVersion(), Fingerprint: strings.Repeat("a", 64)}
	updated, err := f.s.UpdateCheckout(ctx, &order.UpdateCheckoutReq{
		BuyerId: buyer, SessionId: view.GetId(), Version: view.GetVersion(), AddressId: new(int64(2)),
	})
	if err != nil || updated.GetVersion() == view.GetVersion() {
		t.Fatalf("修改结算版本：%v, %v", updated, err)
	}
	for range 2 {
		out, err := f.s.ExecuteAgentCheckout(ctx, req)
		if err != nil || out.GetStatus() != "stale" || out.GetMessage() == "" || out.GetTradeNo() != "" {
			t.Fatalf("应返回原失效结论：%v, %v", out, err)
		}
	}
	if len(f.stock.reserved) != 0 {
		t.Fatal("快照失效不得预占")
	}
	got, err := f.s.GetAgentCheckoutReceipt(ctx, ref)
	if err != nil || got.GetStatus() != "stale" || got.GetMessage() == "" {
		t.Fatalf("查失效回执：%v, %v", got, err)
	}
}

type checkoutDeleteError struct{ redis.Cmdable }

func (r checkoutDeleteError) Del(ctx context.Context, keys ...string) *redis.IntCmd {
	return redis.NewIntResult(0, errors.New("test: checkout delete reply lost"))
}

func TestAgentCheckoutLooksUpCommittedOrder(t *testing.T) {
	f := newCheckout(t)
	ctx := context.Background()
	view := f.create(t)
	fp := strings.Repeat("a", 64)
	ref := &order.AgentCheckoutRef{BuyerId: buyer, ProposalId: 101}
	req := &order.AgentCheckoutReq{Ref: ref, SessionId: view.GetId(), Version: view.GetVersion(), Fingerprint: fp}
	if out, err := f.s.GetAgentCheckoutReceipt(ctx, ref); err != nil || out.GetStatus() != "not_found" {
		t.Fatalf("查未接到的请求：%v, %v", out, err)
	}
	if _, err := f.s.PlaceOrder(ctx, &order.PlaceOrderReq{
		BuyerId: buyer, IdempotencyKey: strings.ToUpper(agentCheckoutPrefix + "forged"), SessionId: view.GetId(), Version: view.GetVersion(),
	}); err == nil {
		t.Fatal("普通下单不得占用助手请求号")
	}

	f.s.Checkout.Redis = checkoutDeleteError{f.s.Checkout.Redis}
	if _, err := f.s.ExecuteAgentCheckout(ctx, req); !errs.Is(err, errs.OutcomeUnknown) {
		t.Fatalf("结算清理失败、订单已提交应报未知：%v", err)
	}
	got, err := f.s.GetAgentCheckoutReceipt(ctx, ref)
	if err != nil || got.GetStatus() != "executed" || got.GetTradeNo() == "" {
		t.Fatalf("应按主库交易恢复：%v, %v", got, err)
	}
	replayed, err := f.s.ExecuteAgentCheckout(ctx, req)
	if err != nil || replayed.GetTradeNo() != got.GetTradeNo() || len(f.stock.reserved) != 1 {
		t.Fatalf("重放不重复建单：%v, %v，预占 %v", replayed, err, f.stock.reserved)
	}
	req.Fingerprint = strings.Repeat("b", 64)
	if _, err := f.s.ExecuteAgentCheckout(ctx, req); !errs.Is(err, errs.IdempotencyReused) {
		t.Fatalf("不同指纹复用原键：%v", err)
	}
	foreign, err := f.s.GetAgentCheckoutReceipt(ctx, &order.AgentCheckoutRef{BuyerId: buyer + 1, ProposalId: ref.ProposalId})
	if err != nil || foreign.GetStatus() != "not_found" {
		t.Fatalf("跨买家回执：%v, %v", foreign, err)
	}
}

func TestAgentCheckoutUnknownReceiptDoesNotRetry(t *testing.T) {
	f := newCheckout(t)
	ctx := context.Background()
	view := f.create(t)
	ref := &order.AgentCheckoutRef{BuyerId: buyer, ProposalId: 101}
	req := &order.AgentCheckoutReq{Ref: ref, SessionId: view.GetId(), Version: view.GetVersion(), Fingerprint: strings.Repeat("a", 64)}
	f.stock.fail = true
	if _, err := f.s.ExecuteAgentCheckout(ctx, req); !errs.Is(err, errs.OutcomeUnknown) {
		t.Fatalf("预占超时应维持未知：%v", err)
	}
	f.stock.fail = false
	out, err := f.s.ExecuteAgentCheckout(ctx, req)
	if err != nil || out.GetStatus() != "processing" || len(f.stock.reserved) != 0 {
		t.Fatalf("原键只读处理中回执：%v, %v，预占 %v", out, err, f.stock.reserved)
	}
}

func TestCheckoutUpdateCannotPassClaim(t *testing.T) {
	f := newCheckout(t)
	ctx := context.Background()
	view := f.create(t)
	keys := f.s.checkoutKeys(view.GetId())
	if n, err := claimCheckoutScript.Run(ctx, f.s.Checkout.Redis, keys, view.GetVersion(), "placing", checkoutTTL.Milliseconds()).Int(); err != nil || n != 1 {
		t.Fatalf("认领结算：%d, %v", n, err)
	}
	if _, err := f.s.UpdateCheckout(ctx, &order.UpdateCheckoutReq{
		BuyerId: buyer, SessionId: view.GetId(), Version: view.GetVersion(), AddressId: new(int64(2)),
	}); !errs.Is(err, errs.IdempotencyInFlight) {
		t.Fatalf("已认领快照不允许覆盖：%v", err)
	}
	got, err := f.s.GetCheckout(ctx, &order.CheckoutRef{BuyerId: buyer, SessionId: view.GetId()})
	if err != nil || got.GetVersion() != view.GetVersion() || got.GetAddress().GetId() != view.GetAddress().GetId() {
		t.Fatalf("认领中的快照必须保留：%v, %v", got, err)
	}
}

type abandonedCheckoutAddress struct {
	Addresses
	cancel context.CancelFunc
}

func (a abandonedCheckoutAddress) GetAddressSnapshot(context.Context, *user.AddressRef) (*user.AddressSnapshot, error) {
	a.cancel()
	return nil, errs.NotFound
}

func TestAgentCheckoutPersistsStaleAfterCallerCancellation(t *testing.T) {
	f := newCheckout(t)
	view := f.create(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f.s.Checkout.Addresses = abandonedCheckoutAddress{Addresses: f.s.Checkout.Addresses, cancel: cancel}
	ref := &order.AgentCheckoutRef{BuyerId: buyer, ProposalId: 102}
	req := &order.AgentCheckoutReq{Ref: ref, SessionId: view.GetId(), Version: view.GetVersion(), Fingerprint: strings.Repeat("a", 64)}
	out, err := f.s.ExecuteAgentCheckout(ctx, req)
	if err != nil || out.GetStatus() != "stale" || ctx.Err() == nil {
		t.Fatalf("地址已失效，调用取消后仍须记录回执：%v %v", out, err)
	}
	got, err := f.s.GetAgentCheckoutReceipt(context.Background(), ref)
	if err != nil || got.GetStatus() != "stale" || got.GetMessage() == "" || len(f.stock.reserved) != 0 {
		t.Fatalf("应从主库读回失效回执且未预占：%v %v", got, err)
	}
}
