package service

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/order"
	"github.com/Zesadv7/voyacart-agent/api/gen/product"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/idgen"
	"github.com/Zesadv7/voyacart-agent/pkg/mq"
	"github.com/Zesadv7/voyacart-agent/pkg/testkit"
)

func TestReviewSubmissionValidation(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*product.ReviewSubmissionReq)
	}{
		{"missing item", func(q *product.ReviewSubmissionReq) { q.OrderItemId = 0 }},
		{"bad rating", func(q *product.ReviewSubmissionReq) { q.Rating = 6 }},
		{"empty after trim", func(q *product.ReviewSubmissionReq) { q.Content = " \t " }},
		{"too long", func(q *product.ReviewSubmissionReq) { q.Content = strings.Repeat("测", 501) }},
		{"missing key", func(q *product.ReviewSubmissionReq) { q.IdempotencyKey = "" }},
		{"oversize key", func(q *product.ReviewSubmissionReq) { q.IdempotencyKey = strings.Repeat("k", 65) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := &product.ReviewSubmissionReq{BuyerId: 7, OrderItemId: 30, Rating: 4, Content: "测试评价内容", IdempotencyKey: "review-key"}
			tc.edit(req)
			if _, err := (&Service{}).SubmitReview(t.Context(), req); !errs.Is(err, errs.Invalid("")) {
				t.Fatalf("提交应在访问数据库前被拒绝：%v", err)
			}
		})
	}
}

func TestBuyerReviewMigrationWithHistory(t *testing.T) {
	db := testkit.MySQL(t)
	ctx := t.Context()
	run := func(path string) {
		t.Helper()
		data, err := os.ReadFile("../../migrations/" + path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(ctx, string(data)); err != nil {
			t.Fatal(err)
		}
	}
	run("0001_init.up.sql")
	if _, err := db.ExecContext(ctx, `INSERT INTO review(id,spu_id,sku_id,buyer_id,rating,content,images,status,created_at)
VALUES (1,100,1000,7,5,'历史文本','[]','visible',UTC_TIMESTAMP(3)),(2,100,1000,7,1,'历史驳回','[]','rejected',UTC_TIMESTAMP(3))`); err != nil {
		t.Fatal(err)
	}
	run("0009_buyer_review.up.sql")
	s := New(db, nil, "", nil)
	if got, err := s.ListReviews(ctx, &product.ListReviewsReq{Id: 100}); err != nil || got.GetCount() != 1 || len(got.GetItems()) != 1 || got.GetItems()[0].GetId() != 1 {
		t.Fatalf("历史评价应保留已有可见与驳回状态：%+v, %v", got, err)
	}
	var count int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM review WHERE order_item_id IS NULL AND submission_key IS NULL
AND ((id=1 AND status='visible' AND content='历史文本') OR (id=2 AND status='rejected' AND content='历史驳回'))`).Scan(&count); err != nil || count != 2 {
		t.Fatalf("旧行和内容必须原样保留：count=%d, %v", count, err)
	}
	run("0009_buyer_review.down.sql")
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM review WHERE status='visible'`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("结构回退应保留原公开状态：count=%d, %v", count, err)
	}
}

func TestBuyerReviewSubmissionAndModerationMySQL(t *testing.T) {
	ctx := t.Context()
	db := testkit.MySQL(t, "../../migrations")
	if _, err := db.ExecContext(ctx, `INSERT INTO spu(id,shop_id,category_id,title,created_at,updated_at)
VALUES (100,10,1,'测试商品',UTC_TIMESTAMP(3),UTC_TIMESTAMP(3))`); err != nil {
		t.Fatal(err)
	}
	ids, err := idgen.New(1)
	if err != nil {
		t.Fatal(err)
	}
	s := New(db, nil, "", ids)
	completedAt := time.Now().Add(-time.Hour).UnixMilli()
	summary := &order.OrderSummary{OrderNo: "test-order", Status: "completed", ShopId: 10, CompletedAtMs: &completedAt}
	for i := int64(30); i < 35; i++ {
		summary.Lines = append(summary.Lines, &order.OrderLine{Id: i, SpuId: 100, SkuId: 1000})
	}
	s.ReviewOrder = func(_ context.Context, q *order.OrderItemRef) (*order.OrderSummary, error) {
		if q.BuyerId == 7 {
			for _, line := range summary.Lines {
				if q.OrderItemId == line.Id {
					got := *summary
					got.Lines = []*order.OrderLine{line}
					return &got, nil
				}
			}
		}
		return nil, errs.NotFound
	}
	req := product.ReviewSubmissionReq{BuyerId: 7, OrderItemId: 30, Rating: 4, Content: "  测试评价\r\n两行  ", Anonymous: true, IdempotencyKey: "CaseSensitive"}
	foreign := req
	foreign.BuyerId++
	if _, err := s.SubmitReview(ctx, &foreign); !errs.Is(err, errs.NotFound) {
		t.Fatalf("其它买家不得提交：%v", err)
	}
	summary.Status = "shipped"
	if _, err := s.SubmitReview(ctx, &req); !errs.Is(err, errs.Business("REVIEW_NOT_ALLOWED", "")) {
		t.Fatalf("未完成订单不得评价：%v", err)
	}
	summary.Status = "completed"
	completedAt = time.Now().Add(-reviewWindow).UnixMilli()
	if _, err := s.SubmitReview(ctx, &req); !errs.Is(err, errs.Business("REVIEW_NOT_ALLOWED", "")) {
		t.Fatalf("超过期限不得评价：%v", err)
	}
	completedAt = time.Now().Add(-time.Hour).UnixMilli()
	summary.Lines[0].Reviewed = true
	if _, err := s.SubmitReview(ctx, &req); !errs.Is(err, reviewExists) {
		t.Fatalf("旧投影已评价的订单行不得再提交：%v", err)
	}
	summary.Lines[0].Reviewed = false

	const callers = 8
	results := make(chan *product.ReviewSubmission, callers)
	var group sync.WaitGroup
	for range callers {
		group.Go(func() {
			got, err := s.SubmitReview(ctx, &req)
			if err != nil || got.GetStatus() != "pending" {
				t.Errorf("并发同键应得到相同回执：%+v, %v", got, err)
				return
			}
			results <- got
		})
	}
	group.Wait()
	close(results)
	var id int64
	for got := range results {
		if id != 0 && id != got.Id {
			t.Fatalf("同键返回了不同评价：%d 和 %d", id, got.Id)
		}
		id = got.Id
	}
	var eventBytes []byte
	var count int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM outbox`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("并发只应写入一个事件：count=%d, %v", count, err)
	}
	if err := db.QueryRowContext(ctx, `SELECT payload FROM outbox WHERE topic='vc_review' AND tag='submitted'`).Scan(&eventBytes); err != nil {
		t.Fatal(err)
	}
	var event mq.Envelope
	if err := json.Unmarshal(eventBytes, &event); err != nil || event.EventType != "review.submitted" || event.Producer != "product" ||
		!strings.Contains(string(event.Data), `"order_item_id": "30"`) || strings.Contains(string(event.Data), "content") {
		t.Fatalf("订单同步事件合同不正确：%s, %v", eventBytes, err)
	}
	if state, err := s.GetReviewSubmissionState(ctx, &product.ReviewSubmissionRef{BuyerId: req.BuyerId, OrderItemId: req.OrderItemId}); err != nil || !state.GetSubmitted() {
		t.Fatalf("订单尚未同步也应标记提交：%+v, %v", state, err)
	}
	if public, err := s.ListReviews(ctx, &product.ListReviewsReq{Id: 100}); err != nil || public.GetCount() != 0 || len(public.GetItems()) != 0 {
		t.Fatalf("待审评价不能公开：%+v, %v", public, err)
	}
	pending, err := s.ListPendingReviews(ctx, &product.PendingReviewsReq{Limit: 20})
	if err != nil || len(pending.GetItems()) != 1 || pending.Items[0].Id != id || pending.Items[0].Content != "测试评价\n两行" {
		t.Fatalf("待审队列需要显示规范化文本：%+v, %v", pending, err)
	}
	approve := product.ReviewDecisionReq{Id: id, ReviewerId: 99, Decision: "approve", RequestId: "approve-once"}
	for range 2 {
		if got, err := s.DecideReview(ctx, &approve); err != nil || got.GetStatus() != "visible" {
			t.Fatalf("审批与重放：%+v, %v", got, err)
		}
	}
	if public, err := s.ListReviews(ctx, &product.ListReviewsReq{Id: 100}); err != nil || len(public.GetItems()) != 1 ||
		public.GetCount() != 1 || public.GetAverage() != 4 || public.Items[0].GetAuthor() != "匿名用户" {
		t.Fatalf("仅审核通过的内容公开且尊重匿名：%+v, %v", public, err)
	}
	var rating float64
	var ratingCount int
	if err := db.QueryRowContext(ctx, "SELECT rating_avg,rating_count FROM spu WHERE id=100").Scan(&rating, &ratingCount); err != nil || rating != 4 || ratingCount != 1 {
		t.Fatalf("零基线商品的汇总应与公开样本一致，实际 %v/%d，%v", rating, ratingCount, err)
	}
	next := req
	next.OrderItemId = 31
	if _, err := s.SubmitReview(ctx, &next); !errs.Is(err, errs.IdempotencyReused) {
		t.Fatalf("同键改订单行应冲突：%v", err)
	}
	next = req
	next.IdempotencyKey = strings.ToLower(req.IdempotencyKey)
	if _, err := s.SubmitReview(ctx, &next); !errs.Is(err, reviewExists) {
		t.Fatalf("不同键不允许重评：%v", err)
	}
	next = req
	next.Content = "测试评价\n两行"
	summary.Lines[0].Reviewed = true
	completedAt = time.Now().Add(-16 * 24 * time.Hour).UnixMilli()
	if got, err := s.SubmitReview(ctx, &next); err != nil || got.GetId() != id || got.GetStatus() != "pending" {
		t.Fatalf("超过期限、已同步及审核通过后仍应返回原受理回执：%+v, %v", got, err)
	}
	next.Anonymous = false
	if _, err := s.SubmitReview(ctx, &next); !errs.Is(err, errs.IdempotencyReused) {
		t.Fatalf("同键改匿名应冲突：%v", err)
	}

	completedAt = time.Now().Add(-time.Hour).UnixMilli()
	winner := make(chan int64, callers)
	for i := range callers {
		group.Go(func() {
			q := req
			q.OrderItemId, q.IdempotencyKey = 31, fmt.Sprintf("different-%d", i)
			got, err := s.SubmitReview(ctx, &q)
			if err == nil {
				winner <- got.Id
			} else if !errs.Is(err, reviewExists) {
				t.Errorf("不同键并发应收到重复评价错误：%v", err)
			}
		})
	}
	group.Wait()
	if len(winner) != 1 {
		t.Fatalf("同一订单行只应受理一次，成功 %d 次", len(winner))
	}
	reject := &product.ReviewDecisionReq{Id: <-winner, ReviewerId: 99, Decision: "reject", Reason: "测试驳回原因", RequestId: "reject-once"}
	if got, err := s.DecideReview(ctx, reject); err != nil || got.GetStatus() != "rejected" {
		t.Fatalf("驳回：%+v, %v", got, err)
	}
	var reason string
	if err := db.QueryRowContext(ctx, `SELECT decision_reason FROM review WHERE id=? AND reviewer_id=99 AND reviewed_at IS NOT NULL`, reject.Id).Scan(&reason); err != nil || reason != reject.Reason {
		t.Fatalf("审计原因未落库：%q, %v", reason, err)
	}
	if public, err := s.ListReviews(ctx, &product.ListReviewsReq{Id: 100}); err != nil || public.GetCount() != 1 || len(public.GetItems()) != 1 {
		t.Fatalf("驳回内容不能公开：%+v, %v", public, err)
	}
	if _, err := db.ExecContext(ctx, `RENAME TABLE outbox TO disabled_outbox`); err != nil {
		t.Fatal(err)
	}
	next.OrderItemId, next.IdempotencyKey = 32, "failed-outbox"
	if _, err := s.SubmitReview(ctx, &next); err == nil {
		t.Fatal("事件无法持久化时不得成功")
	}
	if state, err := s.GetReviewSubmissionState(ctx, &product.ReviewSubmissionRef{BuyerId: next.BuyerId, OrderItemId: next.OrderItemId}); err != nil || state.GetSubmitted() {
		t.Fatalf("写事件失败后评价也必须回滚：%+v, %v", state, err)
	}
}

func TestReviewApprovalPreservesCatalogRatingMySQL(t *testing.T) {
	ctx := t.Context()
	db := testkit.MySQL(t, "../../migrations")
	seed(t, ctx, db)
	exec := func(q string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	exec(`UPDATE review SET reviewer_id=NULL WHERE id IN (1,2)`)
	exec(`INSERT INTO review (id,spu_id,sku_id,buyer_id,rating,content,images,status,created_at,order_item_id,submission_key)
VALUES (3,100,1000,41,1,'测试一星','[]','pending',UTC_TIMESTAMP(3),301,'submit-3'),
       (4,100,1000,42,3,'测试三星','[]','pending',UTC_TIMESTAMP(3),302,'submit-4'),
       (5,100,1000,43,5,'汇总写入失败','[]','pending',UTC_TIMESTAMP(3),303,'submit-5'),
       (6,100,1000,44,5,'测试驳回','[]','pending',UTC_TIMESTAMP(3),304,'submit-6'),
       (7,100,1000,45,5,'没有审核凭据','[]','visible',UTC_TIMESTAMP(3),305,'submit-7'),
       (8,100,1000,46,1,'旧服务裁决','[]','pending',UTC_TIMESTAMP(3),306,'submit-8')`)
	s := New(db, nil, "", nil)
	exec(`CREATE TRIGGER fail_review_rating BEFORE UPDATE ON spu FOR EACH ROW
SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='test rating update error'`)
	failed := &product.ReviewDecisionReq{Id: 5, ReviewerId: 99, RequestId: "approve-5", Decision: "approve"}
	if _, err := s.DecideReview(ctx, failed); err == nil || !strings.Contains(err.Error(), "test rating update error") {
		t.Fatalf("评分写入失败应返回数据库错误，实际 %v", err)
	}
	var rolledBack bool
	if err := db.QueryRowContext(ctx, `SELECT status='pending' AND reviewer_id IS NULL AND decision_request_id IS NULL AND reviewed_at IS NULL FROM review WHERE id=5`).Scan(&rolledBack); err != nil || !rolledBack {
		t.Fatalf("汇总失败时应一起回滚裁决与审计，实际 %v，%v", rolledBack, err)
	}
	exec(`DROP TRIGGER fail_review_rating`)

	first := &product.ReviewDecisionReq{Id: 3, ReviewerId: 99, RequestId: "approve-3", Decision: "approve"}
	second := &product.ReviewDecisionReq{Id: 4, ReviewerId: 100, RequestId: "approve-4", Decision: "approve"}
	start := make(chan struct{})
	var group sync.WaitGroup
	for _, req := range []*product.ReviewDecisionReq{first, second} {
		group.Go(func() {
			<-start
			if got, err := s.DecideReview(ctx, req); err != nil || got.GetStatus() != "visible" {
				t.Errorf("并发通过 %d 失败，%+v，%v", req.Id, got, err)
			}
		})
	}
	group.Go(func() {
		<-start
		// 20133f3 的商品服务只更新评价与审核凭据，不写商品汇总。
		if _, err := db.ExecContext(ctx, `UPDATE review
SET status=?,reviewer_id=?,decision_request_id=?,decision_reason=?,reviewed_at=UTC_TIMESTAMP(3) WHERE id=?`,
			"visible", 98, "old-approve-8", "", 8); err != nil {
			t.Errorf("旧版裁决失败，%v", err)
		}
	})
	close(start)
	group.Wait()
	if _, err := s.DecideReview(ctx, first); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DecideReview(ctx, &product.ReviewDecisionReq{Id: 6, ReviewerId: 99, RequestId: "reject-6", Decision: "reject", Reason: "测试原因"}); err != nil {
		t.Fatal(err)
	}

	public, err := s.ListReviews(ctx, &product.ListReviewsReq{Id: 100})
	if err != nil || public.GetCount() != 5 || public.GetAverage() != 2.8 ||
		public.GetStarCounts().GetOne() != 2 || public.GetStarCounts().GetThree() != 1 ||
		public.GetStarCounts().GetFour() != 1 || public.GetStarCounts().GetFive() != 1 {
		t.Fatalf("公开星级只统计实际可见评价，实际 %+v，%v", public, err)
	}
	detail, err := s.GetProduct(ctx, &product.GetReq{Id: 100})
	if err != nil || detail.GetRating() != 4.7 || detail.GetReviewCount() != 123 {
		t.Fatalf("页头应在 4.8/120 的目录基线上只增加三笔订单评价，实际 %+v，%v", detail, err)
	}
	results, err := s.Search(ctx, &product.SearchReq{Q: new("降噪耳机 Pro"), RatingMin: new(4.7)})
	if err != nil || len(results.GetItems()) != 1 || results.Items[0].GetId() != 100 ||
		results.Items[0].GetRating() != 4.7 || results.Items[0].GetReviewCount() != 123 {
		t.Fatalf("搜索筛选和卡片应读取同一评分投影，实际 %+v，%v", results, err)
	}
}
