package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/settlement"
	"github.com/Zesadv7/voyacart-agent/api/gen/settlement/settlementservice"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/rpc"
	"github.com/cloudwego/kitex/client/callopt"
	"github.com/cloudwego/kitex/server"
	"github.com/google/uuid"
)

const testWithdrawalID int64 = 9007199254740993
const testWithdrawalShop int64 = 9007199254740997

type withdrawalProbe struct {
	settlement.SettlementService
	saved atomic.Pointer[settlement.WithdrawalDecisionReq]
	calls atomic.Int32
}

func (*withdrawalProbe) ListOpsWithdrawals(_ context.Context, q *settlement.OpsWithdrawalsReq) (*settlement.OpsWithdrawals, error) {
	if q.Page != 2 || q.PageSize != 1 || q.GetStatus() != "frozen" || q.GetShopId() != testWithdrawalShop {
		return nil, errs.Invalid("分页、状态或店铺丢失")
	}
	return &settlement.OpsWithdrawals{Total: 4, Items: []*settlement.OpsWithdrawal{
		{Id: testWithdrawalID, ShopId: testWithdrawalShop, AmountCents: 2000, Status: "frozen", CreatedAtMs: 1730000000000},
	}}, nil
}

func (p *withdrawalProbe) DecideWithdrawal(_ context.Context, q *settlement.WithdrawalDecisionReq) (*settlement.OpsWithdrawal, error) {
	p.calls.Add(1)
	if q.Id != testWithdrawalID || q.ShopId != testWithdrawalShop || q.Decision != "reject" || q.GetRejectReason() != "收款资料需核对" {
		return nil, errs.Invalid("审核参数丢失")
	}
	p.saved.Store(q)
	return nil, errors.New("测试：审核已保存但响应丢失")
}

func (p *withdrawalProbe) GetWithdrawalByReview(_ context.Context, q *settlement.WithdrawalReviewReq) (*settlement.OpsWithdrawal, error) {
	saved := p.saved.Load()
	if saved == nil || q.ReviewRequestId != saved.ReviewRequestId {
		return nil, errs.NotFound
	}
	ms := int64(1730000100000)
	return &settlement.OpsWithdrawal{Id: saved.Id, ShopId: saved.ShopId, AmountCents: 2000, Status: "rejected",
		ReviewRequestId: &saved.ReviewRequestId, RejectReason: saved.RejectReason, ReviewerId: &saved.ReviewerId,
		CreatedAtMs: 1730000000000, ReviewedAtMs: &ms}, nil
}

func TestWithdrawalAuditAndRecoveryOverKitexMySQL(t *testing.T) {
	a := sqlApp(t)
	probe := &withdrawalProbe{}
	const operationsKey = "test-operations-key"
	addr := localKitex(t, func(ln net.Listener) server.Server {
		return settlementservice.NewServer(probe, append(rpc.ServerOptions(ln),
			rpc.RequireOperationsKey(operationsKey, "ListOpsWithdrawals", "DecideWithdrawal", "GetWithdrawalByReview"))...)
	})
	a.operationsKey = operationsKey
	a.settlement = settlementservice.MustNewClient("settlement", rpc.ClientOptions(addr, time.Second)...)
	c := webTest{t, a.handler()}
	root := c.session("/auth/sessions", makeEnrollment(t, a, "chief", true)).Access
	role := c.post("/system/roles", `{"name":"提现只读","permissions":["finance:withdraw:view"]}`, root, 200)["id"]
	c.post("/system/staff", fmt.Sprintf(`{"username":"operator","name":"只读","role_ids":[%q]}`, role), root, 200)
	viewer := c.session("/auth/sessions", makeEnrollment(t, a, "operator", false)).Access

	const path = "/finance/withdrawals"
	page := c.request("GET", fmt.Sprintf("%s?status=pending_review&page=2&page_size=1&shop_id=%d", path, testWithdrawalShop), "", viewer, "", 200)
	row := page["items"].([]any)[0].(map[string]any)
	if page["page"] != float64(2) || page["page_size"] != float64(1) || page["total"] != float64(4) ||
		row["id"] != sid(testWithdrawalID) || row["shop_id"] != sid(testWithdrawalShop) || row["status"] != "pending_review" {
		t.Fatalf("列表映射或 ID 精度丢失：%v", page)
	}
	c.request("GET", path+"?status=unknown", "", root, "", 400)
	decisionPath := fmt.Sprintf("%s/%d/decision", path, testWithdrawalID)
	body := fmt.Sprintf(`{"decision":"reject","shop_id":"%d","reason":" 收款资料需核对 "}`, testWithdrawalShop)
	c.post(decisionPath, body, viewer, 403)
	c.post(decisionPath, `{"decision":"reject","shop_id":"9007199254740997","reason":" "}`, root, 400)
	key := uuid.NewString()
	a.operationsKey = "test-mismatched-key"
	unavailable := c.request("POST", decisionPath, body, root, key, 503)
	if unavailable["code"] != rpc.ErrOperationsKey.Code || probe.calls.Load() != 0 {
		t.Fatalf("凭证不一致时不得执行审核：%v", unavailable)
	}
	a.operationsKey = operationsKey
	first := c.request("POST", decisionPath, body, root, key, 504)["request_id"].(string)
	if unavailable["request_id"] != first {
		t.Fatalf("修好凭证后应使用原请求号：%v / %s", unavailable, first)
	}
	replay := c.request("POST", decisionPath, body, root, key, 504)
	if replay["request_id"] != first || probe.calls.Load() != 1 {
		t.Fatalf("待核实的同键写入没有保留请求号或重复写入：%v；次数 %d", replay, probe.calls.Load())
	}
	var refs, reason, result string
	var reviewer int64
	if err := a.db.QueryRowContext(t.Context(), "SELECT target_refs, reason, result, actor_id FROM admin_audit_log WHERE request_id=?", first).
		Scan(&refs, &reason, &result, &reviewer); err != nil {
		t.Fatal(err)
	}
	if result != "unknown" || reason != "收款资料需核对" || refs != fmt.Sprintf(`["%d", "%d"]`, testWithdrawalID, testWithdrawalShop) ||
		probe.saved.Load().GetReviewerId() != reviewer {
		t.Fatalf("未保存原提现单、店铺、处理人或原因：%s %s %s %d", refs, reason, result, reviewer)
	}

	lookup := path + "/operations/"
	c.request("GET", lookup+first, "", "", "", 401)
	c.request("GET", lookup+uuid.NewString(), "", viewer, "", 404)
	found := c.request("GET", lookup+first, "", viewer, "", 200)
	if found["review_request_id"] != first || found["status"] != "rejected" || found["shop_id"] != sid(testWithdrawalShop) || found["reason"] != reason || probe.calls.Load() != 1 {
		t.Fatalf("核对未返回原请求落库结果，或重新触发了审核：%v", found)
	}
}

type payoutFilterClient struct{ settlementservice.Client }

func (payoutFilterClient) ListOpsWithdrawals(_ context.Context, req *settlement.OpsWithdrawalsReq, _ ...callopt.Option) (*settlement.OpsWithdrawals, error) {
	return &settlement.OpsWithdrawals{Total: 1, Items: []*settlement.OpsWithdrawal{{Id: testWithdrawalID, ShopId: testWithdrawalShop, Status: req.GetStatus()}}}, nil
}

func TestWithdrawalPayoutStatusFilters(t *testing.T) {
	a := app{settlement: payoutFilterClient{}}
	for _, status := range []string{"paying", "failed", "paid"} {
		req := &request{Request: httptest.NewRequest("GET", "/finance/withdrawals?status="+status, nil)}
		result, err := a.withdrawals(req)
		if err != nil {
			t.Fatal(err)
		}
		item := result.(object)["items"].([]object)[0]
		if item["status"] != status || item["id"] != sid(testWithdrawalID) {
			t.Fatalf("打款状态或单号未透传 %v", item)
		}
	}
}
