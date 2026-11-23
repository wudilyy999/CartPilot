package service

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"sync"
	"testing"

	settlement "github.com/Zesadv7/voyacart-agent/api/gen/settlement"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/mq"
	"github.com/google/uuid"
)

const refundShop int64 = 5

// balances 返回全部账户余额（owner_type/owner_id/type → 余额），用于比较不同先后顺序的最终结果。
func balances(t *testing.T, f *fixture) map[string]int64 {
	t.Helper()
	rows, err := f.s.db.Query(`SELECT owner_type, owner_id, type, balance_cents FROM account`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var owner, typ string
		var id, balance int64
		if err := rows.Scan(&owner, &id, &typ, &balance); err != nil {
			t.Fatal(err)
		}
		if balance != 0 {
			out[fmt.Sprintf("%s/%d/%s", owner, id, typ)] = balance
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// paid 模拟支付到账：通道清算 → 平台收款清算。
func paid(t *testing.T, f *fixture, bizNo string, amount int64) {
	t.Helper()
	if _, err := f.s.RecordPaymentReceived(context.Background(), &settlement.PaidReq{BizNo: bizNo, AmountCents: amount}); err != nil {
		t.Fatal(err)
	}
}

func refund(asNo, orderNo string, amount int64) *settlement.AftersaleRefundReq {
	return &settlement.AftersaleRefundReq{AsNo: asNo, OrderNo: orderNo, ShopId: refundShop, AmountCents: amount}
}

func mustApplied(t *testing.T, resp *settlement.PostEntriesResp, err error, want bool, what string) {
	t.Helper()
	if err != nil || resp.GetApplied() != want {
		t.Fatalf("%s = %+v, %v（want applied=%v）", what, resp, err, want)
	}
}

func refundSource(t *testing.T, f *fixture, asNo string) string {
	t.Helper()
	var source string
	if err := f.s.db.QueryRow(`SELECT source FROM aftersale_refund WHERE as_no=?`, asNo).Scan(&source); err != nil {
		t.Fatal(err)
	}
	return source
}

// runRefundCase 在新库中按给定顺序执行一张订单的入账与一笔售后退款（冻结 → 出账），每个调用都重复一次验证幂等，返回最终余额。
// 平台补贴账户不预充：入账转出的补贴记为平台补贴负余额，售后收回的补贴记回该账户。
func runRefundCase(t *testing.T, refundFirst bool, settle *settlement.SettleOrderReq, req *settlement.AftersaleRefundReq) (map[string]int64, string) {
	t.Helper()
	f := newFixture(t)
	ctx := context.Background()
	paid(t, f, "pay-"+settle.GetOrderNo(), settle.GetPayCents())
	doSettle := func() {
		resp, err := f.s.SettleOrder(ctx, settle)
		mustApplied(t, resp, err, true, "入账")
		resp, err = f.s.SettleOrder(ctx, settle)
		mustApplied(t, resp, err, false, "重复入账")
	}
	doRefund := func() {
		resp, err := f.s.FreezeAftersaleRefund(ctx, req)
		mustApplied(t, resp, err, true, "冻结")
		resp, err = f.s.FreezeAftersaleRefund(ctx, req)
		mustApplied(t, resp, err, false, "重复冻结")
		if refundFirst {
			// 订单未入账：钱在平台收款清算，商家账户不动。
			for _, typ := range []string{accMerchantPending, accMerchantAvail, accMerchantFrozen} {
				if got := balance(t, f, ownerMerchant, refundShop, typ); got != 0 {
					t.Fatalf("未入账退款不应动商家账户 %s = %d", typ, got)
				}
			}
		} else if got := balance(t, f, ownerMerchant, refundShop, accMerchantFrozen); got != req.GetAmountCents() {
			t.Fatalf("已入账退款应冻结商家资金 = %d", got)
		}
		resp, err = f.s.PostAftersaleRefund(ctx, req)
		mustApplied(t, resp, err, true, "出账")
		resp, err = f.s.PostAftersaleRefund(ctx, req)
		mustApplied(t, resp, err, false, "重复出账")
	}
	if refundFirst {
		doRefund()
		doSettle()
		// 入账之后再次投递冻结与出账（Saga 重放）仍幂等，不会改按商家来源再扣一次。
		resp, err := f.s.FreezeAftersaleRefund(ctx, req)
		mustApplied(t, resp, err, false, "入账后重复冻结")
		resp, err = f.s.PostAftersaleRefund(ctx, req)
		mustApplied(t, resp, err, false, "入账后重复出账")
	} else {
		doSettle()
		doRefund()
	}
	// 重复入账（MQ 重复投递）在退款之后也幂等。
	resp, err := f.s.SettleOrder(ctx, settle)
	mustApplied(t, resp, err, false, "最后重复入账")
	return balances(t, f), refundSource(t, f, req.GetAsNo())
}

// 部分退款与全额退款：先退款后完成、先完成后退款两种顺序的最终余额完全一致，订单资金只按“实付 − 已退”计一次。
// 余额为 0 的账户不出现在结果里：补贴全部收回时平台补贴回到 0。
func TestAftersaleRefundOrderIndependent(t *testing.T) {
	cases := []struct {
		name   string
		settle *settlement.SettleOrderReq
		refund int64
		want   map[string]int64
	}{
		{
			// 实付 100 元、佣金 10 元、退款 30 元：商家待结算 60 元，平台佣金 10 元。
			name:   "部分退款",
			settle: &settlement.SettleOrderReq{OrderNo: "O-part", ShopId: refundShop, PayCents: 10000, CommissionCents: 1000},
			refund: 3000,
			want: map[string]int64{
				"merchant/5/merchant_pending": 6000, "platform/0/platform_commission": 1000, "platform/0/channel_clearing": -7000,
			},
		},
		{
			// 实付 100 元、平台补贴 20 元、佣金 10 元、退款 30 元：按 30% 收回补贴 6 元，商家待结算 = 100 + 20 − 10 − 30 − 6 = 74 元，
			// 平台补贴 = −20 + 6 = −14 元。
			name:   "部分退款含补贴",
			settle: &settlement.SettleOrderReq{OrderNo: "O-part-sub", ShopId: refundShop, PayCents: 10000, PlatformSubsidyCents: 2000, CommissionCents: 1000},
			refund: 3000,
			want: map[string]int64{
				"merchant/5/merchant_pending": 7400, "platform/0/platform_commission": 1000, "platform/0/platform_subsidy": -1400,
				"platform/0/channel_clearing": -7000,
			},
		},
		{
			// 商品 50 元、平台券 10 元、运费 8 元，实付 48 元（商品实付 40 元）、佣金 5 元；商品全退 40 元：补贴按商品实付比例全部收回 10 元，
			// 商家待结算 = 48 + 10 − 5 − 40 − 10 = 3 元（只剩运费 8 元减去佣金 5 元），平台补贴回到 0。
			name:   "含运费商品全退",
			settle: &settlement.SettleOrderReq{OrderNo: "O-ship", ShopId: refundShop, PayCents: 4800, PlatformSubsidyCents: 1000, CommissionCents: 500, ShippingCents: ptr(int64(800))},
			refund: 4000,
			want: map[string]int64{
				"merchant/5/merchant_pending": 300, "platform/0/platform_commission": 500, "platform/0/channel_clearing": -800,
			},
		},
		{
			// 实付 100 元、平台补贴 20 元、佣金 10 元、全额退款 100 元：补贴全部退回平台（平台补贴回到 0），佣金不随退款退回，
			// 由商家承担，记为欠款 10 元；买家付款全部原路退回（通道清算回到 0）。
			name:   "全额退款",
			settle: &settlement.SettleOrderReq{OrderNo: "O-full", ShopId: refundShop, PayCents: 10000, PlatformSubsidyCents: 2000, CommissionCents: 1000},
			refund: 10000,
			want: map[string]int64{
				"merchant/5/merchant_pending": -1000, "platform/0/platform_commission": 1000,
			},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			req := refund("A-"+c.settle.GetOrderNo(), c.settle.GetOrderNo(), c.refund)
			refundFirst, source := runRefundCase(t, true, c.settle, req)
			if source != sourcePlatform {
				t.Fatalf("先退款后完成的资金来源 = %s", source)
			}
			settleFirst, source := runRefundCase(t, false, c.settle, req)
			if source != sourceMerchant {
				t.Fatalf("先完成后退款的资金来源 = %s", source)
			}
			if !maps.Equal(refundFirst, c.want) || !maps.Equal(settleFirst, c.want) {
				t.Fatalf("最终余额\n先退款后完成 = %v\n先完成后退款 = %v\nwant         = %v", refundFirst, settleFirst, c.want)
			}
		})
	}
}

// 同一订单多次部分退款（一次在入账前、一次在入账后）：入账只扣入账前的那笔，入账后的那笔冻结商家资金。
func TestAftersaleRefundMixedBeforeAndAfterSettle(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	paid(t, f, "pay-mixed", 10000)
	before := refund("A-before", "O-mixed", 2000)
	after := refund("A-after", "O-mixed", 3000)
	for _, call := range []func() (*settlement.PostEntriesResp, error){
		func() (*settlement.PostEntriesResp, error) { return f.s.FreezeAftersaleRefund(ctx, before) },
		func() (*settlement.PostEntriesResp, error) { return f.s.PostAftersaleRefund(ctx, before) },
		func() (*settlement.PostEntriesResp, error) {
			return f.s.SettleOrder(ctx, &settlement.SettleOrderReq{OrderNo: "O-mixed", ShopId: refundShop, PayCents: 10000, CommissionCents: 500})
		},
		func() (*settlement.PostEntriesResp, error) { return f.s.FreezeAftersaleRefund(ctx, after) },
		func() (*settlement.PostEntriesResp, error) { return f.s.PostAftersaleRefund(ctx, after) },
	} {
		resp, err := call()
		mustApplied(t, resp, err, true, "调用")
	}
	want := map[string]int64{"merchant/5/merchant_pending": 4500, "platform/0/platform_commission": 500, "platform/0/channel_clearing": -5000}
	if got := balances(t, f); !maps.Equal(got, want) {
		t.Fatalf("余额 = %v, want %v", got, want)
	}
	if refundSource(t, f, "A-before") != sourcePlatform || refundSource(t, f, "A-after") != sourceMerchant {
		t.Fatal("资金来源应分别为平台收款清算与商家")
	}
}

// 已入账订单退款时待结算不足（入账后已被结算批次转入可提现）：不足部分冻结可提现，不占用其他订单的待结算。
func TestAftersaleRefundFromAvailable(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	paid(t, f, "pay-a", 5000)
	paid(t, f, "pay-b", 3000)
	resp, err := f.s.SettleOrder(ctx, &settlement.SettleOrderReq{OrderNo: "O-a", ShopId: refundShop, PayCents: 5000})
	mustApplied(t, resp, err, true, "入账 A")
	resp, err = seedLegacyRelease(ctx, f.s, settlement.MoveToAvailableReq{ShopId: refundShop, BizNo: "batch-a", AmountCents: 5000})
	mustApplied(t, resp, err, true, "A 转可提现")
	resp, err = f.s.FreezeAftersaleRefund(ctx, refund("A-a", "O-a", 4000))
	mustApplied(t, resp, err, true, "冻结")
	if got := balance(t, f, ownerMerchant, refundShop, accMerchantAvail); got != 1000 {
		t.Fatalf("可提现 = %d, want 1000", got)
	}
	resp, err = f.s.SettleOrder(ctx, &settlement.SettleOrderReq{OrderNo: "O-b", ShopId: refundShop, PayCents: 3000})
	mustApplied(t, resp, err, true, "入账 B")
	resp, err = seedLegacyRelease(ctx, f.s, settlement.MoveToAvailableReq{ShopId: refundShop, BizNo: "batch-b", AmountCents: 3000})
	mustApplied(t, resp, err, true, "B 转可提现")
	resp, err = f.s.PostAftersaleRefund(ctx, refund("A-a", "O-a", 4000))
	mustApplied(t, resp, err, true, "出账")
	want := map[string]int64{"merchant/5/merchant_available": 4000, "platform/0/channel_clearing": -4000}
	if got := balances(t, f); !maps.Equal(got, want) {
		t.Fatalf("余额 = %v, want %v", got, want)
	}
}

// 入账前全额退款且佣金超过补贴：经消息消费入账（order.completed）不会因商家没有余额失败，佣金记为商家欠款（待结算负余额）；
// 欠款不能转可提现，后续订单入账先抵扣欠款。
func TestSettleAfterFullRefundCommissionFromMerchant(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	paid(t, f, "pay-full", 10000)
	for _, call := range []func() (*settlement.PostEntriesResp, error){
		func() (*settlement.PostEntriesResp, error) {
			return f.s.FreezeAftersaleRefund(ctx, refund("A-full", "O-full", 10000))
		},
		func() (*settlement.PostEntriesResp, error) {
			return f.s.PostAftersaleRefund(ctx, refund("A-full", "O-full", 10000))
		},
	} {
		resp, err := call()
		mustApplied(t, resp, err, true, "退款")
	}
	completed := mq.Envelope{EventType: "order.completed", Data: json.RawMessage(
		`{"order_no":"O-full","shop_id":"5","pay_cents":10000,"platform_subsidy_cents":0,"commission_cents":1000}`)}
	for range 2 {
		if err := f.s.HandleEvent(ctx, completed); err != nil {
			t.Fatalf("商家无余额时消费入账 = %v", err)
		}
	}
	if got := balance(t, f, ownerMerchant, refundShop, accMerchantPending); got != -1000 {
		t.Fatalf("商家欠款 = %d, want -1000", got)
	}
	if _, err := seedLegacyRelease(ctx, f.s, settlement.MoveToAvailableReq{ShopId: refundShop, BizNo: "batch-owed", AmountCents: 1}); !errs.Is(err, errs.Business("INSUFFICIENT_BALANCE", "")) {
		t.Fatalf("欠款不能转可提现 = %v", err)
	}
	paid(t, f, "pay-other", 5000)
	resp, err := f.s.SettleOrder(ctx, &settlement.SettleOrderReq{OrderNo: "O-other", ShopId: refundShop, PayCents: 5000})
	mustApplied(t, resp, err, true, "其他订单入账")
	want := map[string]int64{"merchant/5/merchant_pending": 4000, "platform/0/platform_commission": 1000, "platform/0/channel_clearing": -5000}
	if got := balances(t, f); !maps.Equal(got, want) {
		t.Fatalf("余额 = %v, want %v", got, want)
	}
}

// 已入账订单退款时商家已把钱提走（待结算、可提现都为 0）：冻结记为商家欠款，退款不卡住；后续订单入账抵扣欠款。
func TestAftersaleRefundAfterWithdrawal(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	paid(t, f, "pay-w", 5000)
	resp, err := f.s.SettleOrder(ctx, &settlement.SettleOrderReq{OrderNo: "O-w", ShopId: refundShop, PayCents: 5000})
	mustApplied(t, resp, err, true, "入账")
	resp, err = seedLegacyRelease(ctx, f.s, settlement.MoveToAvailableReq{ShopId: refundShop, BizNo: "batch-w", AmountCents: 5000})
	mustApplied(t, resp, err, true, "转可提现")
	applyWithdrawalShopEvent(t, f, refundShop, 1, "merchant.approved")
	resp, err = f.s.Withdraw(ctx, &settlement.WithdrawReq{BizNo: "wd-w", ShopId: refundShop, AmountCents: 5000})
	mustApplied(t, resp, err, true, "提现")
	req := refund("A-w", "O-w", 3000)
	for range 2 {
		if _, err := f.s.FreezeAftersaleRefund(ctx, req); err != nil {
			t.Fatalf("商家已提现时冻结 = %v", err)
		}
	}
	if got := balance(t, f, ownerMerchant, refundShop, accMerchantPending); got != -3000 {
		t.Fatalf("商家欠款 = %d, want -3000", got)
	}
	resp, err = f.s.PostAftersaleRefund(ctx, req)
	mustApplied(t, resp, err, true, "出账")
	var wid int64
	if err := f.s.db.QueryRow(`SELECT id FROM withdrawal WHERE shop_id=?`, refundShop).Scan(&wid); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.DecideWithdrawal(ctx, &settlement.WithdrawalDecisionReq{
		Id: wid, ShopId: refundShop, Decision: "approve", ReviewRequestId: uuid.NewString(), ReviewerId: 7,
	}); err != nil {
		t.Fatal(err)
	}
	seedHistoricalPayout(t, f, wid, refundShop, 5000)
	paid(t, f, "pay-w2", 4000)
	resp, err = f.s.SettleOrder(ctx, &settlement.SettleOrderReq{OrderNo: "O-w2", ShopId: refundShop, PayCents: 4000})
	mustApplied(t, resp, err, true, "新订单入账")
	resp, err = seedLegacyRelease(ctx, f.s, settlement.MoveToAvailableReq{ShopId: refundShop, BizNo: "batch-w2", AmountCents: 1000})
	mustApplied(t, resp, err, true, "抵扣后转可提现")
	want := map[string]int64{"merchant/5/merchant_available": 1000, "platform/0/payout_clearing": 5000, "platform/0/channel_clearing": -6000}
	if got := balances(t, f); !maps.Equal(got, want) {
		t.Fatalf("余额 = %v, want %v", got, want)
	}
}

// 两笔部分退款合计全额（30 + 70 元），入账在第一笔前、两笔之间、两笔之后：补贴按累计比例分两次收回（6 + 14 元），
// 合计恰好等于补贴（平台补贴回到 0），三种顺序最终余额一致。
func TestAftersaleRefundSubsidyAcrossPartialRefunds(t *testing.T) {
	settle := &settlement.SettleOrderReq{OrderNo: "O-sub", ShopId: refundShop, PayCents: 10000, PlatformSubsidyCents: 2000, CommissionCents: 1000}
	first, second := refund("A-sub1", "O-sub", 3000), refund("A-sub2", "O-sub", 7000)
	want := map[string]int64{"merchant/5/merchant_pending": -1000, "platform/0/platform_commission": 1000}
	for settledBefore := range 3 {
		f := newFixture(t)
		ctx := context.Background()
		paid(t, f, "pay-sub", 10000)
		for i, req := range []*settlement.AftersaleRefundReq{first, second} {
			if i == settledBefore {
				resp, err := f.s.SettleOrder(ctx, settle)
				mustApplied(t, resp, err, true, "入账")
			}
			resp, err := f.s.FreezeAftersaleRefund(ctx, req)
			mustApplied(t, resp, err, true, "冻结")
			resp, err = f.s.PostAftersaleRefund(ctx, req)
			mustApplied(t, resp, err, true, "出账")
		}
		if settledBefore == 2 {
			resp, err := f.s.SettleOrder(ctx, settle)
			mustApplied(t, resp, err, true, "入账")
		}
		if got := balances(t, f); !maps.Equal(got, want) {
			t.Fatalf("第 %d 笔退款前入账：余额 = %v, want %v", settledBefore+1, got, want)
		}
	}
}

// 参数与载荷校验：同一售后单内容不一致、订单与店铺不符、未冻结就出账、入账前退款超过实付、入账内容不一致。
func TestAftersaleRefundRejects(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	paid(t, f, "pay-x", 10000)
	if _, err := f.s.PostAftersaleRefund(ctx, refund("A-x", "O-x", 1000)); !errs.Is(err, errs.Business("REFUND_NOT_FROZEN", "")) {
		t.Fatalf("未冻结出账 = %v", err)
	}
	resp, err := f.s.FreezeAftersaleRefund(ctx, refund("A-x", "O-x", 6000))
	mustApplied(t, resp, err, true, "冻结")
	if _, err := f.s.FreezeAftersaleRefund(ctx, refund("A-x", "O-x", 5000)); !errs.Is(err, errs.Business("PAYLOAD_MISMATCH", "")) {
		t.Fatalf("同一售后单金额不一致 = %v", err)
	}
	if _, err := f.s.PostAftersaleRefund(ctx, refund("A-x", "O-y", 6000)); !errs.Is(err, errs.Business("PAYLOAD_MISMATCH", "")) {
		t.Fatalf("同一售后单订单不一致 = %v", err)
	}
	other := refund("A-shop", "O-x", 100)
	other.ShopId = 6
	if _, err := f.s.FreezeAftersaleRefund(ctx, other); !errs.Is(err, errs.Business("ORDER_MISMATCH", "")) {
		t.Fatalf("订单与店铺不符 = %v", err)
	}
	if _, err := f.s.FreezeAftersaleRefund(ctx, refund("", "O-x", 100)); !errs.Is(err, errs.Invalid("")) {
		t.Fatalf("缺售后单号 = %v", err)
	}
	resp, err = f.s.FreezeAftersaleRefund(ctx, refund("A-x2", "O-x", 4000))
	mustApplied(t, resp, err, true, "第二笔冻结")
	if _, err := f.s.SettleOrder(ctx, &settlement.SettleOrderReq{OrderNo: "O-x", ShopId: refundShop, PayCents: 9000}); !errs.Is(err, errs.Business("REFUND_EXCEEDS_PAY", "")) {
		t.Fatalf("入账前退款超过实付 = %v", err)
	}
	resp, err = f.s.SettleOrder(ctx, &settlement.SettleOrderReq{OrderNo: "O-x", ShopId: refundShop, PayCents: 10000})
	mustApplied(t, resp, err, true, "入账")
	if _, err := f.s.SettleOrder(ctx, &settlement.SettleOrderReq{OrderNo: "O-x", ShopId: refundShop, PayCents: 10000, CommissionCents: 1}); !errs.Is(err, errs.Business("PAYLOAD_MISMATCH", "")) {
		t.Fatalf("入账内容不一致 = %v", err)
	}
	if _, err := f.s.FreezeAftersaleRefund(ctx, refund("A-x3", "O-x", 1)); !errs.Is(err, errs.Business("REFUND_EXCEEDS_PAY", "")) {
		t.Fatalf("入账后累计退款超过实付 = %v", err)
	}
}

// 并发乱序：同一订单的入账、售后冻结（同号重复两次）同时到达，订单锁使它们串行；无论谁先，退款只计一次。
func TestAftersaleRefundConcurrentWithSettle(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	const rounds = 12
	for round := range rounds {
		orderNo := fmt.Sprintf("O-c%d", round)
		paid(t, f, "pay-"+orderNo, 10000)
		req := refund("A-"+orderNo, orderNo, 3000)
		start := make(chan struct{})
		var wg sync.WaitGroup
		var settleErr error
		freezeResp := make([]*settlement.PostEntriesResp, 2)
		freezeErr := make([]error, 2)
		wg.Add(3)
		go func() {
			defer wg.Done()
			<-start
			_, settleErr = f.s.SettleOrder(ctx, &settlement.SettleOrderReq{OrderNo: orderNo, ShopId: refundShop, PayCents: 10000, CommissionCents: 1000})
		}()
		for i := range 2 {
			go func(i int) {
				defer wg.Done()
				<-start
				freezeResp[i], freezeErr[i] = f.s.FreezeAftersaleRefund(ctx, req)
			}(i)
		}
		close(start)
		wg.Wait()
		if settleErr != nil || freezeErr[0] != nil || freezeErr[1] != nil {
			t.Fatalf("第 %d 轮: settle=%v freeze=%v", round, settleErr, freezeErr)
		}
		if freezeResp[0].GetApplied() == freezeResp[1].GetApplied() {
			t.Fatalf("第 %d 轮同号冻结应只生效一次: %v %v", round, freezeResp[0], freezeResp[1])
		}
		resp, err := f.s.PostAftersaleRefund(ctx, req)
		mustApplied(t, resp, err, true, "出账")
	}
	want := map[string]int64{
		"merchant/5/merchant_pending": 6000 * rounds, "platform/0/platform_commission": 1000 * rounds, "platform/0/channel_clearing": -7000 * rounds,
	}
	if got := balances(t, f); !maps.Equal(got, want) {
		t.Fatalf("余额 = %v, want %v", got, want)
	}
}

// 迁移 0004 之前入账的订单（有 order_completed 批次、没有 order_ledger 行）：退款按已入账冻结商家资金，
// 实付与补贴按入账分录汇总，按比例收回补贴；重复入账按分录内容指纹幂等、内容不一致仍为载荷冲突。
func TestAftersaleRefundLegacySettledOrder(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	paid(t, f, "pay-legacy", 10000)
	settle := &settlement.SettleOrderReq{OrderNo: "O-legacy", ShopId: refundShop, PayCents: 10000, PlatformSubsidyCents: 2000, CommissionCents: 1000}
	resp, err := f.s.SettleOrder(ctx, settle)
	mustApplied(t, resp, err, true, "入账")
	if _, err := f.s.db.ExecContext(ctx, `DELETE FROM order_ledger WHERE order_no='O-legacy'`); err != nil {
		t.Fatal(err)
	}
	req := refund("A-legacy", "O-legacy", 3000)
	resp, err = f.s.FreezeAftersaleRefund(ctx, req)
	mustApplied(t, resp, err, true, "冻结")
	if refundSource(t, f, "A-legacy") != sourceMerchant || balance(t, f, ownerMerchant, refundShop, accMerchantFrozen) != 3000 {
		t.Fatal("迁移前已入账的订单应冻结商家资金")
	}
	mismatch := *settle
	mismatch.CommissionCents = 900
	if _, err := f.s.SettleOrder(ctx, &mismatch); !errs.Is(err, errs.Business("PAYLOAD_MISMATCH", "")) {
		t.Fatalf("迁移前入账的订单内容不一致 = %v", err)
	}
	resp, err = f.s.SettleOrder(ctx, settle)
	mustApplied(t, resp, err, false, "迁移前入账的订单重复入账")
	resp, err = f.s.PostAftersaleRefund(ctx, req)
	mustApplied(t, resp, err, true, "出账")
	want := map[string]int64{
		"merchant/5/merchant_pending": 7400, "platform/0/platform_commission": 1000, "platform/0/platform_subsidy": -1400,
		"platform/0/channel_clearing": -7000,
	}
	if got := balances(t, f); !maps.Equal(got, want) {
		t.Fatalf("余额 = %v, want %v", got, want)
	}
}

func TestLegacyLedgerReplayKeepsRefundBasisMySQL(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	paid(t, f, "pay-no-ledger", 4800)
	req := &settlement.SettleOrderReq{
		OrderNo: "O-no-ledger", ShopId: refundShop, PayCents: 4800, PlatformSubsidyCents: 1000, CommissionCents: 500,
	}
	resp, err := f.s.SettleOrder(ctx, req)
	mustApplied(t, resp, err, true, "旧口径入账")
	if _, err := f.s.db.ExecContext(ctx, `DELETE FROM order_ledger WHERE order_no=?`, req.GetOrderNo()); err != nil {
		t.Fatal(err)
	}
	req.ShippingCents = ptr(int64(800))
	resp, err = f.s.SettleOrder(ctx, req)
	mustApplied(t, resp, err, false, "历史分录收到带运费的重放")
	var payload string
	if err := f.s.db.QueryRowContext(ctx, `SELECT settle_payload FROM order_ledger WHERE order_no=?`, req.GetOrderNo()).
		Scan(&payload); err != nil || payload != "4800/1000/500" {
		t.Fatalf("历史账本回填 = %q, %v", payload, err)
	}

	after := refund("A-no-ledger", req.GetOrderNo(), 4000)
	resp, err = f.s.FreezeAftersaleRefund(ctx, after)
	mustApplied(t, resp, err, true, "按旧口径冻结退款")
	var clawback int64
	if err := f.s.db.QueryRowContext(ctx, `SELECT SUM(e.amount_cents) FROM journal_entry e JOIN account a ON a.id=e.credit_account
WHERE e.biz_type='aftersale_freeze' AND e.biz_no=? AND a.owner_type=? AND a.type=?`,
		after.GetAsNo(), ownerPlatform, accPlatformSubsidy).Scan(&clawback); err != nil || clawback != 833 {
		t.Fatalf("历史补贴冲回 = %d 分, %v，预期 833 分", clawback, err)
	}
	resp, err = f.s.PostAftersaleRefund(ctx, after)
	mustApplied(t, resp, err, true, "历史订单退款出账")
	want := map[string]int64{
		"merchant/5/merchant_pending": 467, "platform/0/platform_commission": 500, "platform/0/platform_subsidy": -167,
		"platform/0/channel_clearing": -800,
	}
	if got := balances(t, f); !maps.Equal(got, want) {
		t.Fatalf("历史订单退款后余额 = %v, want %v", got, want)
	}
	t.Logf("实付 4800、运费 800、补贴 1000、退款 4000，保留旧账本 %s，补贴冲回 %d 分", payload, clawback)
}

func ptr[T any](v T) *T { return &v }

// 入账内容按版本兼容：运费字段之前入账的订单（实付/补贴/佣金）收到带运费的重放仍幂等，不报内容冲突；
// 之后的售后沿用入账时的旧口径（按实付比例）收回补贴，补贴收回合计与入账时少转的部分一致。
// 运费不同的重放仍报内容冲突。
func TestSettlePayloadAcrossVersions(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	paid(t, f, "pay-old", 4800)
	old := &settlement.SettleOrderReq{OrderNo: "O-old", ShopId: refundShop, PayCents: 4800, PlatformSubsidyCents: 1000, CommissionCents: 500}
	resp, err := f.s.SettleOrder(ctx, old)
	mustApplied(t, resp, err, true, "旧版入账")
	withShipping := *old
	withShipping.ShippingCents = ptr(int64(800))
	resp, err = f.s.SettleOrder(ctx, &withShipping)
	mustApplied(t, resp, err, false, "带运费的重放")
	other := withShipping
	other.ShippingCents = ptr(int64(600))
	resp, err = f.s.SettleOrder(ctx, &other)
	mustApplied(t, resp, err, false, "旧版入账后运费不同的重放（旧内容没有运费，无从比对）")

	paid(t, f, "pay-new", 4800)
	fresh := &settlement.SettleOrderReq{OrderNo: "O-new", ShopId: refundShop, PayCents: 4800, PlatformSubsidyCents: 1000, CommissionCents: 500, ShippingCents: ptr(int64(800))}
	resp, err = f.s.SettleOrder(ctx, fresh)
	mustApplied(t, resp, err, true, "新版入账")
	legacy := *fresh
	legacy.ShippingCents = nil
	resp, err = f.s.SettleOrder(ctx, &legacy)
	mustApplied(t, resp, err, false, "新版入账后旧版事件重放")
	mismatch := *fresh
	mismatch.ShippingCents = ptr(int64(600))
	if _, err := f.s.SettleOrder(ctx, &mismatch); !errs.Is(err, errs.Business("PAYLOAD_MISMATCH", "")) {
		t.Fatalf("运费不同的重放 = %v", err)
	}
	if _, err := f.s.SettleOrder(ctx, &settlement.SettleOrderReq{OrderNo: "O-bad", ShopId: refundShop, PayCents: 800, ShippingCents: ptr(int64(800))}); err == nil {
		t.Fatal("运费不小于实付应拒绝")
	}

	// 旧版入账的订单商品退 40 元：按实付比例收回 10 × 4000 / 4800 = 8.33 元（与旧口径一致）。
	before := balance(t, f, ownerPlatform, 0, accPlatformSubsidy)
	resp, err = f.s.FreezeAftersaleRefund(ctx, refund("A-old", "O-old", 4000))
	mustApplied(t, resp, err, true, "旧版订单冻结")
	if got := balance(t, f, ownerPlatform, 0, accPlatformSubsidy) - before; got != 833 {
		t.Fatalf("旧版订单收回补贴 = %d, want 833", got)
	}
	// 新版入账的订单商品退 40 元：按商品实付比例全部收回 10 元。
	before = balance(t, f, ownerPlatform, 0, accPlatformSubsidy)
	resp, err = f.s.FreezeAftersaleRefund(ctx, refund("A-new", "O-new", 4000))
	mustApplied(t, resp, err, true, "新版订单冻结")
	if got := balance(t, f, ownerPlatform, 0, accPlatformSubsidy) - before; got != 1000 {
		t.Fatalf("新版订单收回补贴 = %d, want 1000", got)
	}
	// 再退运费 8 元：不再收回补贴。
	before = balance(t, f, ownerPlatform, 0, accPlatformSubsidy)
	resp, err = f.s.FreezeAftersaleRefund(ctx, refund("A-new-ship", "O-new", 800))
	mustApplied(t, resp, err, true, "运费退款冻结")
	if got := balance(t, f, ownerPlatform, 0, accPlatformSubsidy) - before; got != 0 {
		t.Fatalf("退运费不应再收回补贴 = %d", got)
	}
}
