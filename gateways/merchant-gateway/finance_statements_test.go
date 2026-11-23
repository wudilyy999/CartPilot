package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/Zesadv7/voyacart-agent/api/gen/settlement"
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/kitex/client/callopt"
)

type financeReadRPC struct{ dashboardRPC }

func (r *financeReadRPC) ListShopLedger(_ context.Context, req *settlement.ShopLedgerReq, _ ...callopt.Option) (*settlement.ShopLedger, error) {
	if req.ShopId != 101 || req.GetCursor() != "before" || req.GetEntryType() != "settlement" || req.PageSize != 1 {
		r.t.Fatalf("流水筛选、游标或店铺错误 %v", req)
	}
	return &settlement.ShopLedger{Items: []*settlement.ShopLedgerEntry{{Id: "9.0", TimeMs: 100, EntryType: "settlement", Account: "pending", AmountCents: -12, BalanceAfterCents: 50, BizNo: "ref"}}, NextCursor: new("after")}, nil
}
func (r *financeReadRPC) ListShopStatements(_ context.Context, req *settlement.ShopStatementsReq, _ ...callopt.Option) (*settlement.ShopStatements, error) {
	if req.ShopId != 101 {
		r.t.Fatalf("结算单跨店 %v", req)
	}
	if req.IsSetId() && req.GetId() != 333 {
		return &settlement.ShopStatements{Items: []*settlement.ShopStatement{}}, nil
	}
	if !req.IsSetId() && (req.Page != 2 || req.PageSize != 1) {
		r.t.Fatalf("分页未透传 %v", req)
	}
	return &settlement.ShopStatements{Total: 2, Items: []*settlement.ShopStatement{{Id: 333, CutoffAtMs: 1700000000000, OrderCount: 101, GrossCents: 10100, NetCents: 10100, Status: "settled", SettledAtMs: new(int64(1700000000000))}}}, nil
}
func (r *financeReadRPC) ListShopStatementLines(_ context.Context, req *settlement.CycleDetailReq, _ ...callopt.Option) (*settlement.StatementLines, error) {
	if req.ShopId != 101 || req.Id != 333 {
		r.t.Fatalf("明细跨店 %v", req)
	}
	out := &settlement.StatementLines{}
	start := 1
	if req.GetAfterOrderNo() != "" {
		if _, err := fmt.Sscanf(req.GetAfterOrderNo(), "O%d", &start); err != nil {
			return nil, err
		}
		start++
	}
	for i := start; i <= 101 && len(out.Items) < int(req.PageSize); i++ {
		out.Items = append(out.Items, &settlement.StatementLine{OrderNo: fmt.Sprintf("O%03d", i), PayCents: 100, SettleCents: 100})
		if i < 101 && len(out.Items) == int(req.PageSize) {
			out.NextOrderNo = &out.Items[len(out.Items)-1].OrderNo
		}
	}
	return out, nil
}
func TestMerchantFinanceHTTP(t *testing.T) {
	r := &financeReadRPC{dashboardRPC{t: t}}
	g := testGateway(t, r)
	g.settlement = r
	h := server.New()
	g.register(h)
	token := testToken(t, g, 70, 101)
	for _, path := range []string{"/finance/ledger", "/finance/statements", "/finance/statements/333", "/finance/statements/333/file"} {
		request(t, h, "GET", path, "", "", "", 401)
		request(t, h, "GET", path, token, "", "", 403)
	}
	r.perms = []string{"finance.view"}
	ledger := request(t, h, "GET", "/finance/ledger?type=settlement&cursor=before&page_size=1&shop_id=102", token, "", "", 200)
	for _, field := range []string{`"next_cursor":"after"`, `"has_more":true`, `"balance_after_cents":50`, `"amount_cents":-12`} {
		if !strings.Contains(ledger, field) {
			t.Fatalf("流水字段错误 %s", ledger)
		}
	}
	result := request(t, h, "GET", "/finance/statements?page=2&page_size=1&shop_id=102", token, "", "", 200)
	if !strings.Contains(result, `"id":"333"`) || !strings.Contains(result, `"total":2`) {
		t.Fatalf("结算单列表错误 %s", result)
	}
	for _, suffix := range []string{"", "/file"} {
		request(t, h, "GET", "/finance/statements/444"+suffix+"?shop_id=102", token, "", "", 404)
	}
	detail := request(t, h, "GET", "/finance/statements/333?page_size=1&cursor=O001&shop_id=102", token, "", "", 200)
	var data struct {
		Lines []*settlement.StatementLine `json:"lines"`
		URL   string                      `json:"download_url"`
		Next  string                      `json:"next_cursor"`
	}
	if err := json.Unmarshal([]byte(detail), &data); err != nil || len(data.Lines) != 1 || data.Lines[0].OrderNo != "O002" || data.URL != routePrefix+"/finance/statements/333/file" || data.Next != "O002" {
		t.Fatalf("详情 %s / %v", detail, err)
	}
	file := request(t, h, "GET", strings.TrimPrefix(data.URL, routePrefix)+"?shop_id=102", token, "", "", 200)
	if strings.Count(file, "\n") != 102 || !strings.HasPrefix(file, "\uFEFF订单号") || !strings.Contains(file, "O101,100,0,0,0,100") {
		t.Fatal("CSV 未完整跨页导出")
	}
}
