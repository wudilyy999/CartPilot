package service

import (
	"context"
	"testing"

	"github.com/Zesadv7/voyacart-agent/api/gen/product"
)

func TestOpsProductsAcrossShopsAndQueues(t *testing.T) {
	s := newService(t)
	ctx := context.Background()
	if _, err := s.db.Exec(`UPDATE spu SET status='auditing' WHERE id=102`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO spu_draft (spu_id,title,brand,category_id,images,submitted_at)
VALUES (100,'待审新品名','REVISION',3,'["img/new.jpg"]',UTC_TIMESTAMP(3) + INTERVAL 1 DAY)`); err != nil {
		t.Fatal(err)
	}
	p := &product.OpsProductsReq{Page: 1, PageSize: 1, AuditKind: ptr("all")}
	got, err := s.ListOpsProducts(ctx, p)
	if err != nil || got.Total != 2 || len(got.Items) != 1 {
		t.Fatalf("审核第 1 页 = %v, %v", got, err)
	}
	row := got.Items[0]
	if row.Id != 100 || row.ShopId != 10 || row.GetAuditKind() != "revision" ||
		row.Title != "待审新品名" || row.Brand != "REVISION" || row.Category != "家居" ||
		row.Image != "img/new.jpg" || row.GetMinPriceCents() != 89900 || row.GetMaxPriceCents() != 99900 {
		t.Fatalf("修改稿用待审内容、现行价格：%v", row)
	}
	p.Page = 2
	got, err = s.ListOpsProducts(ctx, p)
	if err != nil || got.Total != 2 || len(got.Items) != 1 || got.Items[0].Id != 102 ||
		got.Items[0].ShopId != 20 || got.Items[0].GetAuditKind() != "new" {
		t.Fatalf("审核第 2 页应来自另一店铺：%v, %v", got, err)
	}
	p = &product.OpsProductsReq{Page: 1, PageSize: 20, AuditKind: ptr("revision"), Q: ptr("REVISION")}
	got, err = s.ListOpsProducts(ctx, p)
	if err != nil || got.Total != 1 || len(got.Items) != 1 || got.Items[0].Id != 100 {
		t.Fatalf("修改稿品牌筛选 = %v, %v", got, err)
	}
	p.AuditKind, p.Q, p.ShopId, p.Status = nil, ptr("AURA"), ptr(int64(10)), ptr("on_sale")
	got, err = s.ListOpsProducts(ctx, p)
	if err != nil || got.Total != 2 || len(got.Items) != 2 {
		t.Fatalf("现行商品品牌与状态筛选 = %v, %v", got, err)
	}
	p.Q = ptr("100")
	got, err = s.ListOpsProducts(ctx, p)
	if err != nil || got.Total != 1 || len(got.Items) != 1 || got.Items[0].Title != "降噪耳机 Pro" ||
		!got.Items[0].PendingReview || got.Items[0].IsSetAuditKind() {
		t.Fatalf("平台商品显示现行内容与待审标记：%v, %v", got, err)
	}
	detail, err := s.GetOpsAuditProduct(ctx, &product.GetReq{Id: 100})
	if err != nil || detail.GetVersion() != 1 || detail.GetInput().GetTitle() != "降噪耳机 Pro" ||
		detail.GetPendingReview().GetTitle() != "待审新品名" {
		t.Fatalf("待审详情 = %v, %v", detail, err)
	}

	// 被处理的提交时间可能在未来（例如同毫秒多次覆盖）。新一轮也不能复用旧时间。
	seen := detail.GetPendingReview().GetSubmittedAtMs()
	decision := &product.AuditProductsReq{SpuIds: []int64{100}, Reason: ptr("请补主图"), RevisionSubmittedAtMs: map[int64]int64{100: seen}}
	if res, err := s.AuditProducts(ctx, decision); err != nil || !res.Results[0].Ok {
		t.Fatalf("旧客户端按提交时间驳回当前稿 = %v, %v", res, err)
	}
	edit, err := s.GetProductEdit(ctx, &product.ShopProductReq{Id: 100, ShopId: 10})
	if err != nil {
		t.Fatal(err)
	}
	edit.Input.Title, edit.Input.ShippingTemplateId = "再次提交的修改稿", 9
	fresh, err := s.SaveProduct(ctx, &product.SaveProductReq{ShopId: 10, Id: ptr(int64(100)), Version: edit.Version, Input: edit.Input})
	if err != nil || fresh.GetPendingReview().GetSubmittedAtMs() <= seen {
		t.Fatalf("重提的提交时间没有推进：%v, %v", fresh, err)
	}
	if res, err := s.AuditProducts(ctx, decision); err != nil || res.Results[0].GetCode() != "REVISION_CHANGED" {
		t.Fatalf("重提后旧提交时间 = %v, %v", res, err)
	}
	decision.RevisionSubmittedAtMs[100] = fresh.PendingReview.SubmittedAtMs
	decision.Versions = map[int64]int64{100: edit.Version}
	if res, err := s.AuditProducts(ctx, decision); err != nil || res.Results[0].GetCode() != "REVISION_CHANGED" {
		t.Fatalf("新时间与旧商品版本 = %v, %v", res, err)
	}
	decision.Versions[100] = fresh.Version
	if res, err := s.AuditProducts(ctx, decision); err != nil || !res.Results[0].Ok {
		t.Fatalf("两个最新凭据 = %v, %v", res, err)
	}
}
