package service

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	product "github.com/Zesadv7/voyacart-agent/api/gen/product"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/mq"
)

func hasCode(err error, code string) bool {
	e, ok := errs.As(err)
	return ok && e.Code == code
}

// 类目 1 配置属性模板（材质必填、产地可选且限定取值），其余类目不限制。
func withTemplate(t *testing.T, s *Service) {
	t.Helper()
	if _, err := s.db.Exec(`UPDATE category SET attribute_template=? WHERE id=2`,
		`[{"name":"材质","input_type":"select","options":["金属","塑料"],"required":true},{"name":"产地","input_type":"text","required":false}]`); err != nil {
		t.Fatal(err)
	}
}

func draftInput() *product.ProductInput {
	return &product.ProductInput{
		Title: "新款耳机", Brand: "AURA", CategoryId: 2, Images: []string{"img/new.jpg"},
		Attributes: map[string]string{},
		SpecDims:   []*product.SpecDim{{Name: "颜色", Values: []string{"黑", "白"}}},
		Skus: []*product.SkuInput{
			{Spec: map[string]string{"颜色": "黑"}, PriceCents: 19900, Stock: 5, Code: "NEW-B"},
			{Spec: map[string]string{"颜色": "白"}, PriceCents: 20900, Stock: 0},
		},
		ShippingTemplateId: 9,
	}
}

func fields(err error) map[string]string {
	e, ok := errs.As(err)
	if !ok {
		return nil
	}
	f, _ := e.Details["fields"].(map[string]string)
	return f
}

func (s *Service) outboxCount(t *testing.T, eventType string) int {
	t.Helper()
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM outbox WHERE topic='vc_product' AND JSON_UNQUOTE(JSON_EXTRACT(payload, '$.event_type'))=?`, eventType).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// 保存草稿：规格组合唯一、价格范围、属性取值；乐观锁；他店不可读写。
func TestSaveProductValidationAndVersion(t *testing.T) {
	s := newService(t)
	withTemplate(t, s)
	ctx := context.Background()
	bad := draftInput()
	bad.Skus[1].Spec = map[string]string{"颜色": "黑"}
	bad.Skus[0].PriceCents = 0
	bad.Skus[1].PriceCents = 100_000_001
	bad.Attributes = map[string]string{"材质": "木头", "尺寸": "大"}
	_, err := s.SaveProduct(ctx, &product.SaveProductReq{ShopId: 10, Input: bad, Actor: "林禾"})
	f := fields(err)
	if f["skus.1.spec"] != "规格组合重复" || f["skus.0.price_cents"] == "" || f["skus.1.price_cents"] == "" ||
		f["attributes.材质"] == "" || f["attributes.尺寸"] == "" {
		t.Fatalf("校验 = %v", err)
	}
	if _, ok := f["attributes.材质"]; ok && f["attributes.材质"] == "材质为必填" {
		t.Fatal("草稿不应要求必填属性")
	}
	created, err := s.SaveProduct(ctx, &product.SaveProductReq{ShopId: 10, Input: draftInput(), Actor: "林禾"})
	if err != nil || created.GetStatus() != "draft" || created.GetVersion() != 1 || len(created.GetInput().GetSkus()) != 2 {
		t.Fatalf("新建 = %+v, %v", created, err)
	}
	if code := created.GetInput().GetSkus()[1].GetCode(); code == "" {
		t.Fatal("未填编码应生成默认编码")
	}
	if _, err := s.GetProductEdit(ctx, &product.ShopProductReq{ShopId: 20, Id: created.GetId()}); !errs.Is(err, errs.NotFound) {
		t.Fatalf("他店读取 = %v", err)
	}
	in := created.GetInput()
	in.Title = "改名耳机"
	in.Skus[0].PriceCents = 18900
	if _, err := s.SaveProduct(ctx, &product.SaveProductReq{ShopId: 20, Id: ptr(created.GetId()), Version: 1, Input: in}); !errs.Is(err, errs.NotFound) {
		t.Fatalf("他店保存 = %v", err)
	}
	saved, err := s.SaveProduct(ctx, &product.SaveProductReq{ShopId: 10, Id: ptr(created.GetId()), Version: 1, Input: in, Actor: "林禾"})
	if err != nil || saved.GetVersion() != 2 || saved.GetInput().GetTitle() != "改名耳机" {
		t.Fatalf("保存 = %+v, %v", saved, err)
	}
	_, err = s.SaveProduct(ctx, &product.SaveProductReq{ShopId: 10, Id: ptr(created.GetId()), Version: 1, Input: in})
	if e, ok := errs.As(err); !ok || e.Code != "VERSION_MISMATCH" || e.Details["current_version"] != int64(2) {
		t.Fatalf("旧版本 = %v", err)
	}
	var logs int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM price_change_log WHERE sku_id=? AND old_cents=19900 AND new_cents=18900 AND actor='林禾'`,
		in.Skus[0].GetId()).Scan(&logs); err != nil || logs != 1 || s.outboxCount(t, "product.price_changed") != 1 {
		t.Fatalf("改价日志 = %d, %v", logs, err)
	}
	// 规格互换取值与删除后重新添加同一组合都不撞唯一索引。
	in = saved.GetInput()
	in.Skus[0].Spec, in.Skus[1].Spec = in.Skus[1].Spec, in.Skus[0].Spec
	swapped, err := s.SaveProduct(ctx, &product.SaveProductReq{ShopId: 10, Id: ptr(created.GetId()), Version: 2, Input: in})
	if err != nil {
		t.Fatalf("规格互换 = %v", err)
	}
	in = swapped.GetInput()
	white := in.Skus[0]
	in.Skus = in.Skus[1:]
	trimmed, err := s.SaveProduct(ctx, &product.SaveProductReq{ShopId: 10, Id: ptr(created.GetId()), Version: 3, Input: in})
	if err != nil || len(trimmed.GetInput().GetSkus()) != 1 {
		t.Fatalf("删除规格 = %+v, %v", trimmed, err)
	}
	in = trimmed.GetInput()
	in.Skus = append(in.Skus, &product.SkuInput{Spec: white.Spec, PriceCents: 100, Stock: 1})
	if _, err := s.SaveProduct(ctx, &product.SaveProductReq{ShopId: 10, Id: ptr(created.GetId()), Version: 4, Input: in}); err != nil {
		t.Fatalf("重新添加已删除组合 = %v", err)
	}
	// 他商品的规格 id 不能混入。
	in.Skus = append(in.Skus, &product.SkuInput{Id: ptr(int64(1000)), Spec: map[string]string{"颜色": "白"}, PriceCents: 100})
	if _, err := s.SaveProduct(ctx, &product.SaveProductReq{ShopId: 10, Id: ptr(created.GetId()), Version: 5, Input: in}); fields(err)["skus.2.id"] == "" {
		t.Fatalf("他商品规格 = %v", err)
	}
}

// 保存商品在同一事务内发布 product.skus_changed，inventory 据此建库存行、标记已删除规格。
// 载荷是保存后的完整规格快照：现存规格与初始库存、该商品全部已删除规格（ID 为字符串），version 为保存后的商品版本。
func TestSaveProductPublishesSkusChanged(t *testing.T) {
	s := newService(t)
	ctx := context.Background()
	latest := func(wantCount int, want string) {
		t.Helper()
		if n := s.outboxCount(t, "product.skus_changed"); n != wantCount {
			t.Fatalf("product.skus_changed 共 %d 条，应为 %d 条", n, wantCount)
		}
		var tag string
		var raw []byte
		if err := s.db.QueryRow(`SELECT tag, JSON_EXTRACT(payload, '$.data') FROM outbox
WHERE topic='vc_product' AND JSON_UNQUOTE(JSON_EXTRACT(payload, '$.event_type'))='product.skus_changed' ORDER BY seq DESC LIMIT 1`).Scan(&tag, &raw); err != nil {
			t.Fatal(err)
		}
		var got, exp any
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal([]byte(want), &exp); err != nil {
			t.Fatal(err)
		}
		if tag != "skus_changed" || !reflect.DeepEqual(got, exp) {
			t.Fatalf("事件 %s = %s，应为 %s", tag, raw, want)
		}
	}
	created, err := s.SaveProduct(ctx, &product.SaveProductReq{ShopId: 10, Input: draftInput()})
	if err != nil {
		t.Fatal(err)
	}
	id := idStr(created.GetId())
	black, white := idStr(created.GetInput().GetSkus()[0].GetId()), idStr(created.GetInput().GetSkus()[1].GetId())
	latest(1, `{"shop_id":"10","spu_id":"`+id+`","version":1,"items":[{"sku_id":"`+black+`","available":5},{"sku_id":"`+white+`","available":0}],"retired_sku_ids":[]}`)
	// 删除白色规格。
	in := created.GetInput()
	in.Skus = in.Skus[:1]
	trimmed, err := s.SaveProduct(ctx, &product.SaveProductReq{ShopId: 10, Id: ptr(created.GetId()), Version: 1, Input: in})
	if err != nil {
		t.Fatal(err)
	}
	latest(2, `{"shop_id":"10","spu_id":"`+id+`","version":2,"items":[{"sku_id":"`+black+`","available":5}],"retired_sku_ids":["`+white+`"]}`)
	// 重新添加白色是新规格；之前删除的规格仍在快照中，inventory 跳过中间版本也不会漏掉删除。
	in = trimmed.GetInput()
	in.Skus = append(in.Skus, &product.SkuInput{Spec: map[string]string{"颜色": "白"}, PriceCents: 100, Stock: 3})
	readded, err := s.SaveProduct(ctx, &product.SaveProductReq{ShopId: 10, Id: ptr(created.GetId()), Version: 2, Input: in})
	if err != nil {
		t.Fatal(err)
	}
	white2 := idStr(readded.GetInput().GetSkus()[1].GetId())
	latest(3, `{"shop_id":"10","spu_id":"`+id+`","version":3,"items":[{"sku_id":"`+black+`","available":5},{"sku_id":"`+white2+`","available":3}],"retired_sku_ids":["`+white+`"]}`)
}

// 提交审核：必填属性在提交时校验；draft→auditing 发 audit_requested；审核中不可修改；运营驳回后可再提交；通过进入仓库。
func TestSubmitAndAudit(t *testing.T) {
	s := newService(t)
	withTemplate(t, s)
	ctx := context.Background()
	created, err := s.SaveProduct(ctx, &product.SaveProductReq{ShopId: 10, Input: draftInput()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SubmitProduct(ctx, &product.SubmitProductReq{ShopId: 10, Id: created.GetId(), Version: 1}); fields(err)["attributes.材质"] != "材质为必填" {
		t.Fatalf("缺必填属性提交 = %v", err)
	}
	in := created.GetInput()
	in.Attributes = map[string]string{"材质": "金属"}
	saved, err := s.SaveProduct(ctx, &product.SaveProductReq{ShopId: 10, Id: ptr(created.GetId()), Version: 1, Input: in})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SubmitProduct(ctx, &product.SubmitProductReq{ShopId: 20, Id: created.GetId(), Version: 2}); !errs.Is(err, errs.NotFound) {
		t.Fatalf("他店提交 = %v", err)
	}
	submitted, err := s.SubmitProduct(ctx, &product.SubmitProductReq{ShopId: 10, Id: created.GetId(), Version: saved.GetVersion()})
	if err != nil || submitted.GetStatus() != "auditing" || s.outboxCount(t, "product.audit_requested") != 1 {
		t.Fatalf("提交 = %+v, %v", submitted, err)
	}
	if _, err := s.SaveProduct(ctx, &product.SaveProductReq{ShopId: 10, Id: ptr(created.GetId()), Version: submitted.GetVersion(), Input: in}); !hasCode(err, "CONFLICT") {
		t.Fatalf("审核中修改 = %v", err)
	}
	if _, err := s.AuditProducts(ctx, &product.AuditProductsReq{SpuIds: []int64{created.GetId()}}); !hasCode(err, "INVALID_ARGUMENT") {
		t.Fatalf("驳回无原因 = %v", err)
	}
	res, err := s.AuditProducts(ctx, &product.AuditProductsReq{SpuIds: []int64{created.GetId(), 999}, Reason: ptr("主图模糊"),
		Versions: map[int64]int64{created.GetId(): submitted.GetVersion()}})
	if err != nil || !res.GetResults()[0].GetOk() || res.GetResults()[1].GetCode() != "NOT_FOUND" {
		t.Fatalf("驳回 = %+v, %v", res, err)
	}
	rejected, err := s.GetProductEdit(ctx, &product.ShopProductReq{ShopId: 10, Id: created.GetId()})
	if err != nil || rejected.GetStatus() != "rejected" || rejected.GetRejectReason() != "主图模糊" {
		t.Fatalf("驳回后 = %+v, %v", rejected, err)
	}
	in = rejected.GetInput()
	in.Title = "修改后重新提交的商品"
	updated, err := s.SaveProduct(ctx, &product.SaveProductReq{ShopId: 10, Id: ptr(created.GetId()), Version: rejected.GetVersion(), Input: in})
	if err != nil {
		t.Fatal(err)
	}
	again, err := s.SubmitProduct(ctx, &product.SubmitProductReq{ShopId: 10, Id: created.GetId(), Version: updated.GetVersion()})
	if err != nil || again.RejectReason != nil {
		t.Fatalf("再次提交 = %+v, %v", again, err)
	}
	for _, versions := range []map[int64]int64{nil, {created.GetId(): submitted.GetVersion()}} {
		res, err := s.AuditProducts(ctx, &product.AuditProductsReq{SpuIds: []int64{created.GetId()}, Approve: true, Versions: versions})
		if err != nil || res.Results[0].GetCode() != "VERSION_MISMATCH" || s.outboxCount(t, "product.audit_decided") != 1 {
			t.Fatalf("重提后的旧审核 = %v, %v", res, err)
		}
	}
	view, err := s.GetOpsAuditProduct(ctx, &product.GetReq{Id: created.GetId()})
	if err != nil || view.Version != again.Version || view.GetInput().GetTitle() != in.Title {
		t.Fatalf("重提后的审核详情 = %v, %v", view, err)
	}
	res, err = s.AuditProducts(ctx, &product.AuditProductsReq{SpuIds: []int64{created.GetId()}, Approve: true,
		Versions: map[int64]int64{created.GetId(): view.Version}})
	if err != nil || !res.GetResults()[0].GetOk() || s.outboxCount(t, "product.audit_decided") != 2 {
		t.Fatalf("通过 = %+v, %v", res, err)
	}
	if res, err = s.AuditProducts(ctx, &product.AuditProductsReq{SpuIds: []int64{created.GetId()}, Approve: true}); err != nil || res.GetResults()[0].GetCode() != "CONFLICT" {
		t.Fatalf("重复审核 = %+v, %v", res, err)
	}
}

// 批量上下架：逐条结果覆盖他店、未审核、无库存、不在售、已是目标状态；上限 200。
func TestBatchShelve(t *testing.T) {
	s := newService(t)
	ctx := context.Background()
	if _, err := s.db.Exec(`UPDATE spu SET status='in_warehouse' WHERE id IN (100, 101)`); err != nil {
		t.Fatal(err)
	}
	draft, err := s.SaveProduct(ctx, &product.SaveProductReq{ShopId: 10, Input: draftInput()})
	if err != nil {
		t.Fatal(err)
	}
	res, err := s.BatchShelve(ctx, &product.BatchShelveReq{ShopId: 10, OnSale: true, SpuIds: []int64{100, 101, 102, draft.GetId()}, InStockSpuIds: []int64{100, draft.GetId()}})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"", "OUT_OF_STOCK", "NOT_FOUND", "NOT_APPROVED"}
	for i, r := range res.GetResults() {
		if r.GetOk() != (want[i] == "") || r.GetCode() != want[i] {
			t.Fatalf("上架第 %d 条 = %+v", i, r)
		}
	}
	res, err = s.BatchShelve(ctx, &product.BatchShelveReq{ShopId: 10, OnSale: true, SpuIds: []int64{100}, InStockSpuIds: []int64{100}})
	if err != nil || !res.GetResults()[0].GetOk() {
		t.Fatalf("重复上架应成功 = %+v, %v", res, err)
	}
	// 101 已在仓库，下架视为成功；草稿不在售。
	res, err = s.BatchShelve(ctx, &product.BatchShelveReq{ShopId: 10, SpuIds: []int64{100, 101, draft.GetId()}})
	if err != nil || !res.GetResults()[0].GetOk() || !res.GetResults()[1].GetOk() || res.GetResults()[2].GetCode() != "NOT_ON_SALE" {
		t.Fatalf("下架 = %+v, %v", res, err)
	}
	list, err := s.ListMerchantProducts(ctx, &product.MerchantProductsReq{ShopId: 10, Status: ptr("in_warehouse")})
	if err != nil || list.GetTotal() != 2 || list.GetCounts()["draft"] != 1 || list.GetCounts()["on_sale"] != 0 {
		t.Fatalf("列表 = %+v, %v", list, err)
	}
	ids := make([]int64, 201)
	if _, err := s.BatchShelve(ctx, &product.BatchShelveReq{ShopId: 10, SpuIds: ids}); !hasCode(err, "INVALID_ARGUMENT") {
		t.Fatalf("超过 200 = %v", err)
	}
}

// 批量改价：逐条结果、他店规格 NOT_FOUND、越界价格逐条失败、价格不变不写日志。
func TestBatchPrice(t *testing.T) {
	s := newService(t)
	ctx := context.Background()
	res, err := s.BatchPrice(ctx, &product.BatchPriceReq{ShopId: 10, Actor: "周屿", Items: []*product.PriceItem{
		{SkuId: 1000, PriceCents: 79900}, {SkuId: 1020, PriceCents: 100}, {SkuId: 1010, PriceCents: 0}, {SkuId: 1001, PriceCents: 99900},
	}})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"", "NOT_FOUND", "INVALID_ARGUMENT", ""}
	for i, r := range res.GetResults() {
		if r.GetOk() != (want[i] == "") || r.GetCode() != want[i] {
			t.Fatalf("改价第 %d 条 = %+v", i, r)
		}
	}
	var price int64
	if err := s.db.QueryRow(`SELECT price_cents FROM sku WHERE id=1000`).Scan(&price); err != nil || price != 79900 {
		t.Fatalf("价格 = %d, %v", price, err)
	}
	var logs int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM price_change_log`).Scan(&logs); err != nil || logs != 1 || s.outboxCount(t, "product.price_changed") != 1 {
		t.Fatalf("日志 = %d, %v", logs, err)
	}
	var data string
	if err := s.db.QueryRow(`SELECT JSON_EXTRACT(payload, '$.data.sku_id') FROM outbox`).Scan(&data); err != nil || data != `"1000"` {
		t.Fatalf("事件 sku_id 应为字符串 = %s, %v", data, err)
	}
}

// 在售商品修改标题生成待审版本，线上继续原标题；通过后替换；价格修改立即生效。
func TestOnSaleRevision(t *testing.T) {
	s := newService(t)
	ctx := context.Background()
	e, err := s.GetProductEdit(ctx, &product.ShopProductReq{ShopId: 10, Id: 100})
	if err != nil || e.GetStatus() != "on_sale" || len(e.GetInput().GetImages()) != 1 {
		t.Fatalf("编辑数据 = %+v, %v", e, err)
	}
	in := e.GetInput()
	in.Title = "降噪耳机 Pro 二代"
	in.Skus[0].PriceCents = 88800
	in.ShippingTemplateId = 9
	saved, err := s.SaveProduct(ctx, &product.SaveProductReq{ShopId: 10, Id: ptr(int64(100)), Version: e.GetVersion(), Input: in})
	if err != nil || saved.GetInput().GetTitle() != "降噪耳机 Pro" || saved.GetPendingReview().GetTitle() != "降噪耳机 Pro 二代" ||
		saved.GetInput().GetSkus()[0].GetPriceCents() != 88800 {
		t.Fatalf("待审版本 = %+v, %v", saved, err)
	}
	list, err := s.ListMerchantProducts(ctx, &product.MerchantProductsReq{ShopId: 10, Q: ptr("Pro")})
	if err != nil || len(list.GetItems()) != 1 || !list.GetItems()[0].GetPendingReview() || list.GetItems()[0].GetMinPriceCents() != 88800 {
		t.Fatalf("列表待审标记 = %+v, %v", list, err)
	}
	seen := map[int64]int64{100: saved.GetPendingReview().GetSubmittedAtMs()}
	if _, err := s.AuditProducts(ctx, &product.AuditProductsReq{SpuIds: []int64{100}, Approve: true, RevisionSubmittedAtMs: seen}); err != nil {
		t.Fatal(err)
	}
	after, err := s.GetProductEdit(ctx, &product.ShopProductReq{ShopId: 10, Id: 100})
	if err != nil || after.GetInput().GetTitle() != "降噪耳机 Pro 二代" || after.PendingReview != nil || after.GetStatus() != "on_sale" {
		t.Fatalf("通过后 = %+v, %v", after, err)
	}
}

// 审核员只能通过或驳回自己看到的待审版本：商家在审核员打开页面后又覆盖了待审内容，
// 带旧提交时间或不带提交时间都返回 REVISION_CHANGED，线上与新待审版本都不变；带当前提交时间才应用。
func TestAuditRevisionMustMatchSeenVersion(t *testing.T) {
	s := newService(t)
	ctx := context.Background()
	e, err := s.GetProductEdit(ctx, &product.ShopProductReq{ShopId: 10, Id: 100})
	if err != nil {
		t.Fatal(err)
	}
	in := e.GetInput()
	in.Title = "审核员看到的标题"
	in.ShippingTemplateId = 9
	first, err := s.SaveProduct(ctx, &product.SaveProductReq{ShopId: 10, Id: ptr(int64(100)), Version: e.GetVersion(), Input: in})
	if err != nil {
		t.Fatal(err)
	}
	seen := first.GetPendingReview().GetSubmittedAtMs()
	in = first.GetInput()
	in.Title = "审核员没看过的标题"
	second, err := s.SaveProduct(ctx, &product.SaveProductReq{ShopId: 10, Id: ptr(int64(100)), Version: first.GetVersion(), Input: in})
	if err != nil || second.GetPendingReview().GetSubmittedAtMs() <= seen {
		t.Fatalf("覆盖待审版本 = %+v, %v（提交时间应晚于 %d）", second.GetPendingReview(), err, seen)
	}
	stale := []*product.AuditProductsReq{
		{SpuIds: []int64{100}, Approve: true, RevisionSubmittedAtMs: map[int64]int64{100: seen}},
		{SpuIds: []int64{100}, Approve: true},
		{SpuIds: []int64{100}, Reason: ptr("图片不清晰"), RevisionSubmittedAtMs: map[int64]int64{100: seen}},
	}
	for i, req := range stale {
		res, err := s.AuditProducts(ctx, req)
		if err != nil || res.GetResults()[0].GetOk() || res.GetResults()[0].GetCode() != "REVISION_CHANGED" ||
			res.GetResults()[0].GetMessage() != "商家刚更新了待审内容，请刷新后重新审核" {
			t.Errorf("第 %d 个旧版本审核 = %+v, %v", i, res, err)
		}
	}
	now, err := s.GetProductEdit(ctx, &product.ShopProductReq{ShopId: 10, Id: 100})
	if err != nil || now.GetInput().GetTitle() != "降噪耳机 Pro" || now.GetPendingReview().GetTitle() != "审核员没看过的标题" ||
		s.outboxCount(t, "product.audit_decided") != 0 {
		t.Fatalf("旧版本审核后 = %+v, %v", now, err)
	}
	res, err := s.AuditProducts(ctx, &product.AuditProductsReq{SpuIds: []int64{100}, Approve: true,
		RevisionSubmittedAtMs: map[int64]int64{100: second.GetPendingReview().GetSubmittedAtMs()}})
	if err != nil || !res.GetResults()[0].GetOk() {
		t.Fatalf("按当前版本通过 = %+v, %v", res, err)
	}
	after, err := s.GetProductEdit(ctx, &product.ShopProductReq{ShopId: 10, Id: 100})
	if err != nil || after.GetInput().GetTitle() != "审核员没看过的标题" || after.PendingReview != nil {
		t.Fatalf("通过后 = %+v, %v", after, err)
	}
}

// 运营强制下架与恢复；店铺规格查询只返回本店；运费模板引用计数。
func TestTakedownSkusAndTemplateUsage(t *testing.T) {
	s := newService(t)
	ctx := context.Background()
	if _, err := s.TakedownProduct(ctx, &product.TakedownReq{SpuId: 100, Reason: " "}); !hasCode(err, "INVALID_ARGUMENT") {
		t.Fatalf("无原因 = %v", err)
	}
	if st, err := s.TakedownProduct(ctx, &product.TakedownReq{SpuId: 100, Reason: "资质存疑"}); err != nil || st.GetStatus() != "taken_down" || s.outboxCount(t, "product.takedown") != 1 {
		t.Fatalf("下架 = %+v, %v", st, err)
	}
	if _, err := s.TakedownProduct(ctx, &product.TakedownReq{SpuId: 100, Reason: "重复"}); !hasCode(err, "CONFLICT") {
		t.Fatalf("重复下架 = %v", err)
	}
	if st, err := s.RestoreProduct(ctx, &product.TakedownReq{SpuId: 100, Reason: "复核通过"}); err != nil || st.GetStatus() != "on_sale" {
		t.Fatalf("恢复 = %+v, %v", st, err)
	}
	skus, err := s.ListMerchantSkus(ctx, &product.MerchantSkusReq{ShopId: 10, SkuIds: []int64{1000, 1020}})
	if err != nil || len(skus.GetItems()) != 1 || skus.GetItems()[0].GetSpecLabel() != "黑" {
		t.Fatalf("店铺规格 = %+v, %v", skus, err)
	}
	if skus, err = s.ListMerchantSkus(ctx, &product.MerchantSkusReq{ShopId: 20, SpuIds: []int64{100}}); err != nil || len(skus.GetItems()) != 0 {
		t.Fatalf("他店商品规格 = %+v, %v", skus, err)
	}
	if _, err := s.db.Exec(`INSERT INTO shipping_template_ref (id, shop_id) VALUES (7, 10)`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE spu SET shipping_template_id=7 WHERE id IN (100, 101)`); err != nil {
		t.Fatal(err)
	}
	usage, err := s.CountTemplateUsage(ctx, &product.TemplateUsageReq{ShopId: 10, TemplateIds: []int64{7, 8}})
	if err != nil || usage.GetUsedBy()[7] != 2 || usage.GetUsedBy()[8] != 0 {
		t.Fatalf("模板引用 = %+v, %v", usage, err)
	}
	cats, err := s.GetCategories(ctx, &product.Empty{})
	if err != nil || cats.GetItems()[0].Attributes != nil {
		t.Fatalf("未配置模板的类目 = %+v, %v", cats, err)
	}
}

// 已审核的内容（在库、被运营强制下架）修改标题、类目或图片同样只写待审版本，必填属性始终校验：
// 商家先下架（或被下架）再改内容、再上架，线上仍是审核过的版本。
func TestReviewedContentRevisionAfterUnshelve(t *testing.T) {
	for _, status := range []string{"in_warehouse", "taken_down"} {
		t.Run(status, func(t *testing.T) {
			s := newService(t)
			withTemplate(t, s)
			ctx := context.Background()
			if status == "in_warehouse" {
				if res, err := s.BatchShelve(ctx, &product.BatchShelveReq{ShopId: 10, SpuIds: []int64{100}}); err != nil || !res.GetResults()[0].GetOk() {
					t.Fatalf("下架 = %+v, %v", res, err)
				}
			} else if _, err := s.TakedownProduct(ctx, &product.TakedownReq{SpuId: 100, Reason: "资质存疑"}); err != nil {
				t.Fatal(err)
			}
			edit := func() *product.ProductEdit {
				t.Helper()
				e, err := s.GetProductEdit(ctx, &product.ShopProductReq{ShopId: 10, Id: 100})
				if err != nil || e.GetStatus() != status {
					t.Fatalf("编辑数据 = %+v, %v", e, err)
				}
				e.Input.ShippingTemplateId = 9
				return e
			}
			e := edit()
			e.Input.Attributes = map[string]string{}
			if _, err := s.SaveProduct(ctx, &product.SaveProductReq{ShopId: 10, Id: ptr(int64(100)), Version: e.GetVersion(), Input: e.Input}); fields(err)["attributes.材质"] != "材质为必填" {
				t.Errorf("已审核商品删除必填属性 = %v", err)
			}
			e = edit()
			e.Input.Title = "未经审核的标题"
			e.Input.Images = []string{"img/unreviewed.jpg"}
			e.Input.Attributes = map[string]string{"材质": "金属"}
			saved, err := s.SaveProduct(ctx, &product.SaveProductReq{ShopId: 10, Id: ptr(int64(100)), Version: e.GetVersion(), Input: e.Input})
			if err != nil || saved.GetInput().GetTitle() != "降噪耳机 Pro" || saved.GetInput().GetImages()[0] != "img/p1.jpg" ||
				saved.GetPendingReview().GetTitle() != "未经审核的标题" || s.outboxCount(t, "product.audit_requested") != 1 {
				t.Errorf("已审核商品改标题与图片应只写待审版本 = %+v, %v", saved, err)
			}
			if status == "in_warehouse" {
				if res, err := s.BatchShelve(ctx, &product.BatchShelveReq{ShopId: 10, OnSale: true, SpuIds: []int64{100}, InStockSpuIds: []int64{100}}); err != nil || !res.GetResults()[0].GetOk() {
					t.Fatalf("上架 = %+v, %v", res, err)
				}
			} else if _, err := s.RestoreProduct(ctx, &product.TakedownReq{SpuId: 100, Reason: "复核通过"}); err != nil {
				t.Fatal(err)
			}
			var title, mainImage string
			if err := s.db.QueryRow(`SELECT title, main_image FROM spu WHERE id=100 AND status='on_sale'`).Scan(&title, &mainImage); err != nil ||
				title != "降噪耳机 Pro" || mainImage == "img/unreviewed.jpg" {
				t.Errorf("重新上架后线上 = %s %s, %v", title, mainImage, err)
			}
		})
	}
}

func ptr[T any](v T) *T { return &v }

// 店铺被冻结后，新建与修改商品、提交审核、改价、上架都返回 SHOP_FROZEN，价格与状态不变；下架仍可执行；解冻事件后恢复。
func TestFrozenShopRejectsWrites(t *testing.T) {
	s := newService(t)
	ctx := context.Background()
	draft, err := s.SaveProduct(ctx, &product.SaveProductReq{ShopId: 10, Input: draftInput()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE spu SET status='in_warehouse' WHERE id=101`); err != nil {
		t.Fatal(err)
	}
	e, err := s.GetProductEdit(ctx, &product.ShopProductReq{ShopId: 10, Id: 100})
	if err != nil {
		t.Fatal(err)
	}
	event := func(eventType string) {
		t.Helper()
		if err := s.HandleEvent(ctx, mq.Envelope{EventType: eventType, Data: json.RawMessage(`{"shop_id":"10"}`)}); err != nil {
			t.Fatalf("%s = %v", eventType, err)
		}
	}
	event("merchant.frozen")
	if _, err := s.SubmitProduct(ctx, &product.SubmitProductReq{ShopId: 10, Id: draft.GetId(), Version: 1}); !hasCode(err, "SHOP_FROZEN") {
		t.Errorf("冻结店铺提交审核 = %v", err)
	}
	if _, err := s.SaveProduct(ctx, &product.SaveProductReq{ShopId: 10, Input: draftInput()}); !hasCode(err, "SHOP_FROZEN") {
		t.Errorf("冻结店铺新建商品 = %v", err)
	}
	e.Input.ShippingTemplateId = 9
	e.Input.Skus[0].PriceCents = 100
	if _, err := s.SaveProduct(ctx, &product.SaveProductReq{ShopId: 10, Id: ptr(int64(100)), Version: e.GetVersion(), Input: e.Input}); !hasCode(err, "SHOP_FROZEN") {
		t.Errorf("冻结店铺修改商品 = %v", err)
	}
	if _, err := s.BatchPrice(ctx, &product.BatchPriceReq{ShopId: 10, Items: []*product.PriceItem{{SkuId: 1000, PriceCents: 200}}}); !hasCode(err, "SHOP_FROZEN") {
		t.Errorf("冻结店铺改价 = %v", err)
	}
	if _, err := s.BatchShelve(ctx, &product.BatchShelveReq{ShopId: 10, OnSale: true, SpuIds: []int64{101}, InStockSpuIds: []int64{101}}); !hasCode(err, "SHOP_FROZEN") {
		t.Errorf("冻结店铺上架 = %v", err)
	}
	var price int64
	var status string
	if err := s.db.QueryRow(`SELECT k.price_cents, p.status FROM sku k JOIN spu p ON p.id=101 WHERE k.id=1000`).Scan(&price, &status); err != nil || price != 89900 || status != "in_warehouse" {
		t.Errorf("冻结后价格与状态 = %d %s, %v", price, status, err)
	}
	if res, err := s.BatchShelve(ctx, &product.BatchShelveReq{ShopId: 10, SpuIds: []int64{100}}); err != nil || !res.GetResults()[0].GetOk() {
		t.Errorf("冻结店铺下架 = %+v, %v", res, err)
	}
	event("merchant.unfrozen")
	if res, err := s.BatchPrice(ctx, &product.BatchPriceReq{ShopId: 10, Items: []*product.PriceItem{{SkuId: 1000, PriceCents: 200}}}); err != nil || !res.GetResults()[0].GetOk() {
		t.Errorf("解冻后改价 = %+v, %v", res, err)
	}
}
