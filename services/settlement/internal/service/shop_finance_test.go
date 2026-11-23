package service

import (
	"fmt"
	"testing"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/settlement"
	"github.com/google/uuid"
)

func TestShopFinanceMySQL(t *testing.T) {
	ctx := t.Context()
	f := newFixture(t)
	const shop, other int64 = 21, 22
	facts := &cycleFactsFixture{}
	for _, owner := range []int64{shop, other} {
		applyWithdrawalShopEvent(t, f, owner, 1, "merchant.approved")
	}
	for _, order := range []struct {
		no    string
		owner int64
		state CycleAftersale
	}{{"one", shop, CycleAftersaleClear}, {"two", shop, CycleAftersaleClear}, {"held", shop, CycleAftersaleActive}, {"foreign", other, CycleAftersaleClear}} {
		// 1000 实付，其中运费 100，100 补贴，80 佣金。
		paid(t, f, order.no+"-pay", 1000)
		resp, err := f.s.SettleOrder(ctx, &settlement.SettleOrderReq{ShopId: order.owner, OrderNo: order.no, PayCents: 1000, CommissionCents: 80, PlatformSubsidyCents: 100, ShippingCents: new(int64(100))})
		mustApplied(t, resp, err, true, "订单入账")
		facts.set(order.owner, order.no, testCutoff.Add(-cycleWindow-time.Hour), order.state)
	}
	refund := func(no string, amount int64) {
		req := &settlement.AftersaleRefundReq{OrderNo: "one", AsNo: no, ShopId: shop, AmountCents: amount}
		resp, err := f.s.FreezeAftersaleRefund(ctx, req)
		mustApplied(t, resp, err, true, "售后冻结")
		resp, err = f.s.PostAftersaleRefund(ctx, req)
		mustApplied(t, resp, err, true, "售后入账")
	}
	refund("before-cycle", 450)
	b, err := f.s.GenerateCycle(ctx, facts.guard, shop, testCutoff)
	if err != nil {
		t.Fatal(err)
	}
	foreign, err := f.s.GenerateCycle(ctx, facts.guard, other, testCutoff)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.s.ReviewCycle(ctx, facts.guard, CycleReview{ShopID: shop, ID: b.ID, RequestID: uuid.NewString(), ReviewerID: 9, Approve: true})
	if err != nil {
		t.Fatal(err)
	}
	refund("after-cycle", 100)
	facts.set(shop, "held", testCutoff.Add(-cycleWindow-time.Hour), CycleAftersaleClear)
	next, err := f.s.GenerateCycle(ctx, facts.guard, shop, testCutoff.AddDate(0, 0, 1))
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.s.GenerateCycle(ctx, facts.guard, shop, testCutoff.AddDate(0, 0, 2))
	if err != nil {
		t.Fatal(err)
	}

	listReq := &settlement.ShopStatementsReq{ShopId: shop, Page: 1, PageSize: 1}
	list, err := f.s.ListShopStatements(ctx, listReq)
	if err != nil || list.Total != 2 || len(list.Items) != 1 || list.Items[0].Id != next.ID || list.Items[0].Status != cyclePending {
		t.Fatalf("首页 %v / %v", list, err)
	}
	listReq.Page = 2
	list, err = f.s.ListShopStatements(ctx, listReq)
	if err != nil || len(list.Items) != 1 {
		t.Fatalf("次页 %v / %v", list, err)
	}
	h := list.Items[0]
	if h.Id != b.ID || h.Status != "settled" || !h.IsSetSettledAtMs() || h.OrderCount != 2 || h.GrossCents != 2000 || h.CommissionCents != 160 || h.RefundCents != 450 || h.SubsidyCents != 150 || h.NetCents != 1540 {
		t.Fatalf("历史账单受后来退款或暂缓单污染：%v", h)
	}
	req := &settlement.CycleDetailReq{ShopId: shop, Id: b.ID, PageSize: 1}
	lines, err := f.s.ListShopStatementLines(ctx, req)
	if err != nil || len(lines.Items) != 1 || lines.GetNextOrderNo() != "one" || lines.Items[0].RefundCents != 450 || lines.Items[0].SettleCents != 520 {
		t.Fatalf("第一页明细 %v / %v", lines, err)
	}
	req.AfterOrderNo = lines.NextOrderNo
	lines, err = f.s.ListShopStatementLines(ctx, req)
	if err != nil || len(lines.Items) != 1 || lines.IsSetNextOrderNo() || lines.Items[0].OrderNo != "two" {
		t.Fatalf("第二页明细 %v / %v", lines, err)
	}
	req.Id = foreign.ID
	req.AfterOrderNo = nil
	lines, err = f.s.ListShopStatementLines(ctx, req)
	if err != nil || len(lines.Items) != 0 {
		t.Fatalf("跨店明细 %v / %v", lines, err)
	}
	listReq.Page = 1
	listReq.Id = &foreign.ID
	list, err = f.s.ListShopStatements(ctx, listReq)
	if err != nil || list.Total != 0 || len(list.Items) != 0 {
		t.Fatalf("跨店汇总 %v / %v", list, err)
	}

	// 逐行翻页，跨越同一分录在本店两个账户的两条流水，逆向复算到初始余额零。
	balances := map[string]int64{}
	for _, account := range []string{"pending", "available", "frozen"} {
		balances[account] = balance(t, f, ownerMerchant, shop, "merchant_"+account)
	}
	ledgerReq := &settlement.ShopLedgerReq{ShopId: shop, PageSize: 1}
	seen := map[string]bool{}
	total := 0
	for {
		result, err := f.s.ListShopLedger(ctx, ledgerReq)
		if err != nil || len(result.Items) != 1 {
			t.Fatalf("流水分页 %v / %v", result, err)
		}
		entry := result.Items[0]
		if seen[entry.Id] || entry.BizNo == "foreign" || entry.BalanceAfterCents != balances[entry.Account] {
			t.Fatalf("重行、串店或余额错误 %v / %v", entry, balances)
		}
		seen[entry.Id] = true
		total++
		balances[entry.Account] -= entry.AmountCents
		if !result.IsSetNextCursor() {
			break
		}
		ledgerReq.Cursor = result.NextCursor
	}
	for k, v := range balances {
		if v != 0 {
			t.Fatalf("%s 分录未闭合 %d", k, v)
		}
	}
	ledgerReq.EntryType = new("settlement")
	ledgerReq.PageSize = 20
	ledgerReq.Cursor = nil
	legs, err := f.s.ListShopLedger(ctx, ledgerReq)
	if err != nil || len(legs.Items) != 2 || legs.Items[0].AmountCents != 1540 || legs.Items[1].AmountCents != -1540 || legs.Items[0].BalanceAfterCents != 1540 {
		t.Fatalf("结算划转双边及筛选后余额 %v / %v", legs, err)
	}
	ledgerReq.Cursor = new("invalid")
	if _, err := f.s.ListShopLedger(ctx, ledgerReq); err == nil {
		t.Fatal("非法游标未拒绝")
	}
	t.Logf("实库逐行翻过 %d 条账户流水，三账户逆推均为零。已结算单销售额 2000、佣金 160、退款 450、净补贴 150、净额 1540 分；后续退款、暂缓单及他店订单未计入。", total)
}

func TestStatementLineUsesBookedRefundRounding(t *testing.T) {
	for _, shipping := range []int64{0, 20} {
		for _, subsidy := range []int64{0, 1, 200} {
			payload := fmt.Sprintf("101/%d/3", subsidy)
			if shipping != 0 {
				payload += fmt.Sprintf("/%d", shipping)
			}
			for r := int64(0); r <= 101; r++ {
				kept := subsidy - subsidyShare(subsidy, r, 101-shipping)
				line, err := statementLine("O", payload, 101-r+kept-3)
				if err != nil || line.RefundCents != r || line.SubsidyCents != kept {
					t.Fatalf("载荷 %s 退款 %d: %v / %v", payload, r, line, err)
				}
			}
		}
	}
}
