package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudwego/kitex/server"
	"github.com/google/uuid"

	"github.com/Zesadv7/voyacart-agent/api/gen/product"
	"github.com/Zesadv7/voyacart-agent/api/gen/product/productmanageservice"
	"github.com/Zesadv7/voyacart-agent/pkg/rpc"
)

type reviewProbe struct {
	product.ProductManageService
	record atomic.Pointer[product.ReviewDecisionReq]
}

func (*reviewProbe) ListPendingReviews(context.Context, *product.PendingReviewsReq) (*product.PendingReviews, error) {
	return &product.PendingReviews{Items: []*product.PendingReview{
		{Id: 9007199254740993, SpuId: 101, Rating: 4, Content: "测试待审内容", CreatedAtMs: 1730000000000},
	}}, nil
}

func (p *reviewProbe) DecideReview(_ context.Context, req *product.ReviewDecisionReq) (*product.ReviewSubmission, error) {
	if p.record.CompareAndSwap(nil, req) {
		return nil, errors.New("测试：商品库已保存，响应丢失")
	}
	if saved := p.record.Load(); saved.RequestId != req.RequestId || saved.ReviewerId != req.ReviewerId || saved.Reason != req.Reason {
		return nil, errors.New("重放没有保留原裁决身份")
	}
	return &product.ReviewSubmission{Id: req.Id, Status: "rejected"}, nil
}

func (*reviewProbe) ListPendingReviewAppeals(_ context.Context, req *product.PendingReviewsReq) (*product.PendingReviewAppeals, error) {
	if req.GetAfterId() != 3 || req.Limit != 2 {
		return nil, errors.New("申诉游标错误")
	}
	return &product.PendingReviewAppeals{Items: []*product.PendingReviewAppeal{{Id: 7, ShopId: 20, Reason: "申诉说明"}}}, nil
}
func (*reviewProbe) DecideReviewAppeal(_ context.Context, req *product.ReviewDecisionReq) (*product.ReviewSubmission, error) {
	if req.Id != 7 || req.Decision != "approve" || req.ReviewerId <= 0 || req.RequestId == "" {
		return nil, errors.New("申诉裁决信息不完整")
	}
	return &product.ReviewSubmission{Id: req.Id, Status: "accepted"}, nil
}

func TestReviewModerationPermissionAuditAndReplay(t *testing.T) {
	a := sqlApp(t)
	p := new(reviewProbe)
	const key = "test-only-operations-key"
	addr := localKitex(t, func(ln net.Listener) server.Server {
		return productmanageservice.NewServer(p, append(rpc.ServerOptions(ln),
			rpc.RequireOperationsKey(key, "ListPendingReviews", "DecideReview", "ListPendingReviewAppeals", "DecideReviewAppeal"))...)
	})
	a.product = productmanageservice.MustNewClient("product", rpc.ClientOptions(addr, time.Second)...)
	c := webTest{t, a.handler()}
	root := c.session("/auth/sessions", makeEnrollment(t, a, "chief", true)).Access
	role := c.post("/system/roles", `{"name":"评价只读","permissions":["review:view"]}`, root, 200)["id"]
	c.post("/system/staff", fmt.Sprintf(`{"username":"operator","name":"只读","role_ids":[%q]}`, role), root, 200)
	viewer := c.session("/auth/sessions", makeEnrollment(t, a, "operator", false)).Access
	const queue = "/reviews/pending"
	c.request("GET", queue, "", viewer, "", 503)
	a.reviewKey = key
	items := c.request("GET", queue, "", viewer, "", 200)["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["id"] != "9007199254740993" {
		t.Fatalf("待审评价或编号错误：%v", items)
	}
	appeals := c.request("GET", "/reviews/appeals?after_id=3&limit=2", "", viewer, "", 200)["items"].([]any)
	if len(appeals) != 1 || appeals[0].(map[string]any)["shop_id"] != "20" {
		t.Fatal(appeals)
	}
	const appealPath = "/reviews/appeals/7/decision"
	c.post(appealPath, `{"decision":"approve"}`, viewer, 403)
	if out := c.post(appealPath, `{"decision":"approve"}`, root, 200); out["status"] != "accepted" {
		t.Fatal(out)
	}
	const path = "/reviews/9007199254740993/decision"
	const body = `{"decision":"reject","reason":" 测试原因 "}`
	c.post(path, body, viewer, 403)
	if p.record.Load() != nil {
		t.Fatal("只有查看权限的用户不能触发裁决")
	}
	requestKey := uuid.NewString()
	first := c.request("POST", path, body, root, requestKey, 504)
	got := c.request("POST", path, body, root, requestKey, 200)
	saved := p.record.Load()
	if got["status"] != "rejected" || first["request_id"] != saved.RequestId || saved.ReviewerId <= 0 || saved.Reason != "测试原因" {
		t.Fatalf("应当用原请求号和审核身份重放：%v / %v", first, got)
	}
	var actor int64
	var result, reason, refs string
	if err := a.db.QueryRowContext(t.Context(), `SELECT actor_id,result,reason,target_refs FROM admin_audit_log WHERE request_id=?`, saved.RequestId).
		Scan(&actor, &result, &reason, &refs); err != nil || actor != saved.ReviewerId || result != "succeeded" ||
		reason != saved.Reason || refs != `["9007199254740993"]` {
		t.Fatalf("缺少成功审核审计：%d/%s/%s/%s，%v", actor, result, reason, refs, err)
	}
}
