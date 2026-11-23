package service

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"testing"

	settlement "github.com/Zesadv7/voyacart-agent/api/gen/settlement"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/mq"
)

func TestPaymentAndMerchantEventsAreIdempotent(t *testing.T) {
	fixture := newFixture(t)
	ctx := context.Background()
	for range 2 {
		if err := fixture.s.HandleEvent(ctx, mq.Envelope{EventType: "payment.succeeded", Data: json.RawMessage(`{"payment_no":"payment-event","amount_cents":10000}`)}); err != nil {
			t.Fatal(err)
		}
		if err := fixture.s.HandleEvent(ctx, mq.Envelope{EventType: "merchant.approved", Data: json.RawMessage(`{"shop_id":"7"}`)}); err != nil {
			t.Fatal(err)
		}
	}
	if got := balance(t, fixture, ownerPlatform, 0, accPaidClearing); got != 10000 {
		t.Fatalf("重复入账: %d", got)
	}
	var accounts int
	if err := fixture.s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM account WHERE owner_type='merchant' AND owner_id=7`).Scan(&accounts); err != nil {
		t.Fatal(err)
	}
	if accounts != 3 {
		t.Fatalf("商家账户=%d", accounts)
	}
}

// order.completed 按订单号幂等记账；字段缺失或格式不对转入死信。平台补贴账户不预充，补贴记为平台补贴负余额。
func TestOrderCompletedEvent(t *testing.T) {
	fixture := newFixture(t)
	ctx := context.Background()
	if _, err := fixture.s.RecordPaymentReceived(ctx, &settlement.PaidReq{BizNo: "pay-completed", AmountCents: 9000}); err != nil {
		t.Fatal(err)
	}
	// 实付 90、补贴 10、佣金 5、运费 8（元）→ 商家待结算 95。
	completed := mq.Envelope{EventType: "order.completed", Data: json.RawMessage(
		`{"order_no":"O-event","trade_no":"T-event","buyer_id":"9","shop_id":"7","pay_cents":9000,"platform_subsidy_cents":1000,"commission_cents":500,"shipping_cents":800}`)}
	for range 2 {
		if err := fixture.s.HandleEvent(ctx, completed); err != nil {
			t.Fatal(err)
		}
	}
	if got := balance(t, fixture, ownerMerchant, 7, accMerchantPending); got != 9500 {
		t.Fatalf("商家待结算 = %d, want 9500", got)
	}
	if got := balance(t, fixture, ownerPlatform, 0, accPlatformComm); got != 500 {
		t.Fatalf("平台佣金 = %d, want 500", got)
	}
	if got := balance(t, fixture, ownerPlatform, 0, accPlatformSubsidy); got != -1000 {
		t.Fatalf("平台补贴 = %d, want -1000", got)
	}
	var payload string
	if err := fixture.s.db.QueryRow(`SELECT settle_payload FROM order_ledger WHERE order_no='O-event'`).Scan(&payload); err != nil || payload != "9000/1000/500/800" {
		t.Fatalf("入账内容 = %q, %v", payload, err)
	}
	// 旧版订单服务的事件没有运费字段：仍入账，按旧口径记录。
	if _, err := fixture.s.RecordPaymentReceived(ctx, &settlement.PaidReq{BizNo: "pay-legacy-event", AmountCents: 100}); err != nil {
		t.Fatal(err)
	}
	if err := fixture.s.HandleEvent(ctx, mq.Envelope{EventType: "order.completed", Data: json.RawMessage(
		`{"order_no":"O-legacy-event","shop_id":"7","pay_cents":100,"platform_subsidy_cents":0,"commission_cents":0}`)}); err != nil {
		t.Fatal(err)
	}
	if err := fixture.s.db.QueryRow(`SELECT settle_payload FROM order_ledger WHERE order_no='O-legacy-event'`).Scan(&payload); err != nil || payload != "100/0/0" {
		t.Fatalf("旧版事件入账内容 = %q, %v", payload, err)
	}

	for name, data := range map[string]string{
		"格式":     `{`,
		"缺订单号":   `{"shop_id":"7","pay_cents":100,"platform_subsidy_cents":0,"commission_cents":0}`,
		"缺商家":    `{"order_no":"O-x","pay_cents":100,"platform_subsidy_cents":0,"commission_cents":0}`,
		"商家非字符串": `{"order_no":"O-x","shop_id":7,"pay_cents":100,"platform_subsidy_cents":0,"commission_cents":0}`,
		"商家非法":   `{"order_no":"O-x","shop_id":"0","pay_cents":100,"platform_subsidy_cents":0,"commission_cents":0}`,
		"缺实付":    `{"order_no":"O-x","shop_id":"7","platform_subsidy_cents":0,"commission_cents":0}`,
		"缺补贴":    `{"order_no":"O-x","shop_id":"7","pay_cents":100,"commission_cents":0}`,
		"缺佣金":    `{"order_no":"O-x","shop_id":"7","pay_cents":100,"platform_subsidy_cents":0}`,
		"金额非整数":  `{"order_no":"O-x","shop_id":"7","pay_cents":"100","platform_subsidy_cents":0,"commission_cents":0}`,
		"运费非整数":  `{"order_no":"O-x","shop_id":"7","pay_cents":100,"platform_subsidy_cents":0,"commission_cents":0,"shipping_cents":"8"}`,
	} {
		if err := fixture.s.HandleEvent(ctx, mq.Envelope{EventType: "order.completed", Data: json.RawMessage(data)}); !errors.Is(err, mq.ErrPermanent) {
			t.Fatalf("%s 应转入死信: %v", name, err)
		}
	}
	// 金额不合法（佣金超过实付 + 补贴）是不可重试的参数错误，由公共消费层转入死信（pkg/runtime 已测）。
	err := fixture.s.HandleEvent(ctx, mq.Envelope{EventType: "order.completed", Data: json.RawMessage(
		`{"order_no":"O-y","shop_id":"7","pay_cents":100,"platform_subsidy_cents":0,"commission_cents":101}`)})
	if e, ok := errs.As(err); !ok || e.Retryable || e.Status >= 500 {
		t.Fatalf("金额不合法 = %v", err)
	}
}

// 平台补贴账户余额为 0（平台券成本由平台承担，不从买家付款预充）时，经消息消费 order.completed 正常入账：
// 补贴转佣金、补贴转商家都从平台补贴账户转出，负余额即平台已承担的平台券成本，全部账户合计仍为 0；
// 通用记账入口不能让平台补贴透支。
func TestOrderCompletedWithoutSubsidyBalance(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	paid(t, f, "pay-zero-a", 200)
	paid(t, f, "pay-zero-b", 9000)
	if got := balance(t, f, ownerPlatform, 0, accPlatformSubsidy); got != 0 {
		t.Fatalf("平台补贴初始余额 = %d", got)
	}
	events := []mq.Envelope{
		// 实付 2 元、补贴 98 元、佣金 5 元：收款清算付佣金 2 元，补贴转佣金 3 元、转商家 95 元。
		{EventType: "order.completed", Data: json.RawMessage(
			`{"order_no":"O-zero-a","shop_id":"7","pay_cents":200,"platform_subsidy_cents":9800,"commission_cents":500,"shipping_cents":0}`)},
		// 实付 90 元、补贴 10 元、佣金 5 元、运费 8 元：补贴 10 元全部转商家。
		{EventType: "order.completed", Data: json.RawMessage(
			`{"order_no":"O-zero-b","shop_id":"7","pay_cents":9000,"platform_subsidy_cents":1000,"commission_cents":500,"shipping_cents":800}`)},
	}
	for range 2 {
		for _, event := range events {
			if err := f.s.HandleEvent(ctx, event); err != nil {
				t.Fatalf("补贴余额为 0 时消费订单完成 = %v", err)
			}
		}
	}
	want := map[string]int64{
		"merchant/7/merchant_pending": 9500 + 9500, "platform/0/platform_commission": 1000,
		"platform/0/platform_subsidy": -10800, "platform/0/channel_clearing": -9200,
	}
	if got := balances(t, f); !maps.Equal(got, want) {
		t.Fatalf("余额 = %v, want %v", got, want)
	}
	var entries int
	if err := f.s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM journal_entry e JOIN account a ON a.id=e.debit_account
WHERE e.biz_type='order_completed' AND a.type=?`, accPlatformSubsidy).Scan(&entries); err != nil {
		t.Fatal(err)
	}
	if entries != 3 {
		t.Fatalf("平台补贴转出分录 = %d 条, want 3", entries)
	}
	_, err := f.s.PostEntries(ctx, &settlement.PostEntriesReq{BizType: "manual", BizNo: "subsidy-overdraft", Entries: []*settlement.EntryInput{
		// 平台佣金是通用入口允许的贷方，才能实际校验借方余额约束。
		{DebitOwnerType: ownerPlatform, DebitType: accPlatformSubsidy, CreditOwnerType: ownerPlatform, CreditType: accPlatformComm, AmountCents: 1},
	}})
	if !errs.Is(err, errs.Business("INSUFFICIENT_BALANCE", "")) {
		t.Fatalf("通用入口让平台补贴透支 = %v", err)
	}
	if got := balances(t, f); !maps.Equal(got, want) {
		t.Fatalf("通用记账失败后余额 = %v, want %v", got, want)
	}
}

// 消费 merchant.frozen 后该店提现返回 SHOP_FROZEN、余额不动；同幂等键已有的提现照常返回；merchant.unfrozen 后恢复提现。
func TestShopStatusReplayCannotOverwriteNewerVersion(t *testing.T) {
	fixture := newFixture(t)
	ctx := context.Background()
	for _, event := range []mq.Envelope{
		{EventType: "merchant.frozen", Data: json.RawMessage(`{"shop_id":"93","state_version":5}`)},
		{EventType: "merchant.unfrozen", Data: json.RawMessage(`{"shop_id":"93","state_version":4}`)},
		{EventType: "merchant.approved", Data: json.RawMessage(`{"shop_id":"93","state_version":1}`)},
		{EventType: "merchant.unfrozen", Data: json.RawMessage(`{"shop_id":"93"}`)},
	} {
		if err := fixture.s.HandleEvent(ctx, event); err != nil {
			t.Fatal(err)
		}
	}
	var status string
	var version int64
	if err := fixture.s.db.QueryRowContext(ctx, "SELECT status,state_version FROM shop_status WHERE shop_id=93").Scan(&status, &version); err != nil || status != "frozen" || version != 5 {
		t.Fatalf("旧消息改写状态：status=%s version=%d err=%v", status, version, err)
	}
}

func TestFrozenShopCannotWithdraw(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if _, err := f.s.RecordPaymentReceived(ctx, &settlement.PaidReq{BizNo: "pay-frozen", AmountCents: 10000}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.SettleOrder(ctx, &settlement.SettleOrderReq{OrderNo: "O-frozen", ShopId: 8, PayCents: 10000}); err != nil {
		t.Fatal(err)
	}
	if _, err := seedLegacyRelease(ctx, f.s, settlement.MoveToAvailableReq{ShopId: 8, BizNo: "batch-frozen", AmountCents: 10000}); err != nil {
		t.Fatal(err)
	}
	applyWithdrawalShopEvent(t, f, 8, 1, "merchant.approved")
	if _, err := f.s.Withdraw(ctx, &settlement.WithdrawReq{BizNo: "wd-before", ShopId: 8, AmountCents: 1000}); err != nil {
		t.Fatal(err)
	}
	applyWithdrawalShopEvent(t, f, 8, 2, "merchant.frozen")
	applyWithdrawalShopEvent(t, f, 8, 2, "merchant.frozen")
	_, err := f.s.Withdraw(ctx, &settlement.WithdrawReq{BizNo: "wd-frozen", ShopId: 8, AmountCents: 3000})
	if e, ok := errs.As(err); !ok || e.Code != "SHOP_FROZEN" {
		t.Errorf("冻结店铺提现 = %v", err)
	}
	if resp, err := f.s.Withdraw(ctx, &settlement.WithdrawReq{BizNo: "wd-before", ShopId: 8, AmountCents: 1000}); err != nil || resp.GetApplied() {
		t.Errorf("冻结前的提现重放 = %+v, %v", resp, err)
	}
	if got := balance(t, f, ownerMerchant, 8, accMerchantAvail); got != 9000 {
		t.Errorf("冻结后可提现 = %d, want 9000", got)
	}
	applyWithdrawalShopEvent(t, f, 8, 3, "merchant.unfrozen")
	if _, err := f.s.Withdraw(ctx, &settlement.WithdrawReq{BizNo: "wd-unfrozen", ShopId: 8, AmountCents: 3000}); err != nil {
		t.Errorf("解冻后提现 = %v", err)
	}
	if got := balance(t, f, ownerMerchant, 8, accMerchantFrozen); got != 4000 {
		t.Errorf("提现冻结 = %d, want 4000", got)
	}
}

func TestCompletionBeforePaymentEventRetries(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	completed := mq.Envelope{EventType: "order.completed", Data: json.RawMessage(`{"order_no":"order-reordered","shop_id":"7","pay_cents":9000,"platform_subsidy_cents":0,"commission_cents":500}`)}
	if err := f.s.HandleEvent(ctx, completed); !errs.Is(err, errs.AccountingBusy) {
		t.Fatalf("未收到支付事件，完成事件须可重试: %v", err)
	}
	paid := mq.Envelope{EventType: "payment.succeeded", Data: json.RawMessage(`{"payment_no":"payment-reordered","amount_cents":9000}`)}
	if err := f.s.HandleEvent(ctx, paid); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := f.s.HandleEvent(ctx, completed); err != nil {
			t.Fatal(err)
		}
	}
	if got := balance(t, f, ownerMerchant, 7, accMerchantPending); got != 8500 {
		t.Fatalf("重复消费后的待结算=%d", got)
	}
}
