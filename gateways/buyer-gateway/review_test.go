package main

import (
	"context"
	"strings"
	"testing"

	"github.com/cloudwego/hertz/pkg/common/ut"
	"github.com/cloudwego/kitex/client/callopt"

	"github.com/Zesadv7/voyacart-agent/api/gen/product"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
)

func (m *mockProducts) GetReviewSubmissionState(_ context.Context, ref *product.ReviewSubmissionRef, _ ...callopt.Option) (*product.ReviewSubmissionState, error) {
	if ref.BuyerId != 42 || ref.OrderItemId != 7 {
		return nil, errs.NotFound
	}
	return &product.ReviewSubmissionState{Submitted: m.reviewSubmitted}, nil
}

func (m *mockProducts) SubmitReview(_ context.Context, req *product.ReviewSubmissionReq, _ ...callopt.Option) (*product.ReviewSubmission, error) {
	m.reviewRequests = append(m.reviewRequests, req)
	if req.BuyerId != 42 {
		return nil, errs.NotFound
	}
	if req.Rating != 5 {
		return nil, errs.IdempotencyReused
	}
	return &product.ReviewSubmission{Id: 9007199254740993, Status: "pending"}, nil
}

func TestBuyerReviewPOSTUsesSessionAndPreservesReplay(t *testing.T) {
	h := newCartHarness(t)
	body := map[string]any{"order_item_id": "7", "rating": 5, "content": "测试评价文字", "anonymous": true, "buyer_id": "43"}
	if w := ut.PerformRequest(newTestApp(h.state).Engine, "POST", routePrefix+"/reviews", jsonBody(t, body)); w.Code != 401 {
		t.Fatalf("未登录不得提交：%d %s", w.Code, w.Body.String())
	}
	if w := h.do("POST", "/reviews", "", body); w.Code != 400 {
		t.Fatalf("缺少请求号应拒绝：%d %s", w.Code, w.Body.String())
	}
	const key = "same-key"
	for _, content := range []string{"测试评价文字", "  测试评价文字  "} {
		body["content"] = content
		w := h.do("POST", "/reviews", key, body)
		got := decodeMap(t, w.Body.Bytes())
		if w.Code != 201 || got["id"] != "9007199254740993" || got["status"] != "pending" {
			t.Fatalf("应受理待审并返回字符串 ID：%d %s", w.Code, w.Body.String())
		}
		reqs := h.products.reviewRequests
		gotReq := reqs[len(reqs)-1]
		if gotReq.BuyerId != 42 || gotReq.OrderItemId != 7 || gotReq.IdempotencyKey != key || !gotReq.Anonymous || gotReq.Content != content {
			t.Fatalf("买家必须来自会话，文本由商品服务规范化：%+v", gotReq)
		}
	}
	if n := len(h.products.reviewRequests); n != 2 {
		t.Fatalf("相同键的两个 JSON 请求都应由商品库裁决，共调用 %d 次", n)
	}
	body["rating"] = 4
	if w := h.do("POST", "/reviews", key, body); w.Code != 409 || !strings.Contains(w.Body.String(), "IDEMPOTENCY_KEY_REUSED") {
		t.Fatalf("不同规范化载荷的冲突应透传：%d %s", w.Code, w.Body.String())
	}
	h.as(43)
	body["buyer_id"] = "42"
	if w := h.do("POST", "/reviews", key, body); w.Code != 404 {
		t.Fatalf("切换会话后不能提交或读取别人的评价：%d %s", w.Code, w.Body.String())
	}
}
