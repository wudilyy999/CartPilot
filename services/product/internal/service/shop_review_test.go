package service

import (
	"context"
	"fmt"
	"github.com/Zesadv7/voyacart-agent/api/gen/product"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"testing"
)

func TestShopReviewLifecycle(t *testing.T) {
	s := newService(t)
	ctx := context.Background()
	if _, err := s.db.Exec("UPDATE review SET rating=2 WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	page := &product.ShopReviewsReq{ShopId: 10, Limit: 1, Rating: "bad", Replied: new(false)}
	list, err := s.ListShopReviews(ctx, page)
	if err != nil || list.Total != 1 || list.Counts.All != 2 || list.Items[0].Id != 1 {
		t.Fatalf("筛选 %+v %v", list, err)
	}
	page.Offset = 1
	list, err = s.ListShopReviews(ctx, page)
	if err != nil || len(list.Items) != 0 || list.Total != 1 {
		t.Fatalf("分页 %+v %v", list, err)
	}
	write := product.ShopReviewWrite{ShopId: 20, Id: 1, Action: "reply", RequestId: "wrong", Text: "感谢反馈"}
	if _, err := s.WriteShopReview(ctx, &write); !errs.Is(err, errs.NotFound) {
		t.Fatal(err)
	}
	write.ShopId = 10
	type result struct {
		key string
		err error
	}
	results := make(chan result, 8)
	for i := range 8 {
		go func() {
			r := write
			r.RequestId = fmt.Sprint(i)
			_, err := s.WriteShopReview(ctx, &r)
			results <- result{r.RequestId, err}
		}()
	}
	winnerKey := ""
	winners := 0
	for range 8 {
		r := <-results
		if r.err == nil {
			winners++
			winnerKey = r.key
		} else if !errs.Is(r.err, errs.Conflict("")) {
			t.Fatal(r.err)
		}
	}
	write.RequestId = winnerKey
	if winners != 1 {
		t.Fatal(winners)
	}
	if _, err := s.WriteShopReview(ctx, &write); err != nil {
		t.Fatal(err)
	}
	write.Text = "变更"
	if _, err := s.WriteShopReview(ctx, &write); !errs.Is(err, errs.IdempotencyReused) {
		t.Fatal(err)
	}
	pub, err := s.ListReviews(ctx, &product.ListReviewsReq{Id: 100, Filter: new("negative")})
	if err != nil || len(pub.Items) != 1 || pub.Items[0].GetReply() != "感谢反馈" {
		t.Fatalf("公开回复 %+v %v", pub, err)
	}
	write.Action = "appeal"
	write.RequestId = "appeal"
	write.Id = 2
	if _, err := s.WriteShopReview(ctx, &write); err == nil {
		t.Fatal("好评可申诉")
	}
	write.Id = 1
	for range 2 {
		if _, err := s.WriteShopReview(ctx, &write); err != nil {
			t.Fatal(err)
		}
	}
	queue, err := s.ListPendingReviewAppeals(ctx, &product.PendingReviewsReq{Limit: 1})
	if err != nil || len(queue.Items) != 1 || queue.Items[0].Id != 1 {
		t.Fatalf("队列 %+v %v", queue, err)
	}
	decision := &product.ReviewDecisionReq{Id: 1, ReviewerId: 50, RequestId: "D1", Decision: "approve"}
	for range 2 {
		if _, err := s.DecideReviewAppeal(ctx, decision); err != nil {
			t.Fatal(err)
		}
	}
	decision.Decision = "reject"
	decision.Reason = "不成立"
	if _, err := s.DecideReviewAppeal(ctx, decision); !errs.Is(err, errs.IdempotencyReused) {
		t.Fatal(err)
	}
	pub, err = s.ListReviews(ctx, &product.ListReviewsReq{Id: 100})
	if err != nil || pub.Count != 1 || pub.Items[0].Id != 2 {
		t.Fatalf("隐藏 %+v %v", pub, err)
	}
	list, err = s.ListShopReviews(ctx, &product.ShopReviewsReq{ShopId: 10, Limit: 10, Rating: "bad"})
	if err != nil || list.Total != 1 || list.Items[0].GetAppealStatus() != "accepted" {
		t.Fatalf("店铺记录 %+v %v", list, err)
	}
}

// 已有目录评分的商品，申诉只移除这条订单评价贡献的点数。
func TestReviewAppealCatalogRating(t *testing.T) {
	s := newService(t)
	ctx := t.Context()
	_, err := s.db.ExecContext(ctx, `INSERT INTO review (id,spu_id,sku_id,buyer_id,order_item_id,rating,content,images,status,created_at)
 VALUES (3,100,1000,15,41,1,'测试评价',JSON_ARRAY(),'pending',UTC_TIMESTAMP(3))`)
	if err != nil {
		t.Fatal(err)
	}
	moderation := &product.ReviewDecisionReq{Id: 3, ReviewerId: 52, RequestId: "moderate", Decision: "approve"}
	if _, err = s.DecideReview(ctx, moderation); err != nil {
		t.Fatal(err)
	}
	if _, err = s.WriteShopReview(ctx, &product.ShopReviewWrite{ShopId: 10, Id: 3, Action: "appeal", Text: "测试原因", RequestId: "appeal"}); err != nil {
		t.Fatal(err)
	}
	if _, err = s.DecideReviewAppeal(ctx, &product.ReviewDecisionReq{Id: 3, ReviewerId: 52, RequestId: "decide", Decision: "approve"}); err != nil {
		t.Fatal(err)
	}
	if _, err = s.DecideReview(ctx, moderation); err != nil {
		t.Fatal(err)
	}
	pending, err := s.ListShopReviews(ctx, &product.ShopReviewsReq{ShopId: 10, Limit: 10, Replied: new(false)})
	if err != nil || pending.Counts.Unreplied != 2 || pending.Total != 2 || len(pending.Items) != 2 {
		t.Fatalf("隐藏评价仍在待回复中: %+v %v", pending, err)
	}
	var points, count int
	var avg float64
	if err := s.db.QueryRowContext(ctx, "SELECT rating_review_points,rating_count,rating_avg FROM spu WHERE id=100").Scan(&points, &count, &avg); err != nil || points != 0 || count != 120 || avg != 4.8 {
		t.Fatalf("目录评分 %d %d %.1f %v", points, count, avg, err)
	}
}

func TestFlashCandidatesPagedByShop(t *testing.T) {
	s := newService(t)
	ctx := t.Context()
	req := &product.FlashCandidateQuery{ShopId: 10, Limit: 1, Offset: 1, Q: "降噪"}
	out, err := s.ListFlashCandidates(ctx, req)
	if err != nil || out.Total != 2 || len(out.Items) != 1 || out.Items[0].SkuId != 1001 {
		t.Fatalf("%+v %v", out, err)
	}
	req.Q = "白"
	req.Offset = 0
	out, err = s.ListFlashCandidates(ctx, req)
	if err != nil || out.Total != 1 || out.Items[0].SkuId != 1001 {
		t.Fatalf("%+v %v", out, err)
	}
	req.ShopId = 20
	out, err = s.ListFlashCandidates(ctx, req)
	if err != nil || out.Total != 0 {
		t.Fatalf("%+v %v", out, err)
	}
}
