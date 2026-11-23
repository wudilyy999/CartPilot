package service

import (
	"cmp"
	"context"
	"database/sql"
	"slices"
	"testing"
	"time"

	product "github.com/Zesadv7/voyacart-agent/api/gen/product"
	"github.com/Zesadv7/voyacart-agent/pkg/idgen"
	"github.com/Zesadv7/voyacart-agent/pkg/testkit"
)

func seed(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO category (id, level, name, tagline, sort) VALUES (1,1,'数码','精选',1),(2,2,'耳机','',1),(3,1,'家居','',2)`)
	exec(`INSERT INTO shop (id, owner_id, name, wordmark, opened_at) VALUES (10,1,'声学工坊','声','2025-01-01 00:00:00'),(20,2,'居家研究所','居','2025-02-01 00:00:00')`)
	exec(`INSERT INTO spu (id, shop_id, category_id, title, brand, subtitle, main_image, rating_avg, rating_count, sales_count, created_at, updated_at)
VALUES (100,10,2,'降噪耳机 Pro','AURA','40dB 主动降噪','img/pro.jpg',4.8,120,1500,NOW(3),NOW(3)),
(101,10,2,'入门耳机','AURA','轻盈佩戴','img/basic.jpg',4.5,80,300,NOW(3),NOW(3)),
(102,20,3,'粗陶马克杯','陶然','手作釉面','img/cup.jpg',4.9,200,2000,NOW(3),NOW(3))`)
	exec(`INSERT INTO spu_detail (spu_id, images, description, highlights, attributes, spec_dims) VALUES
(100,'["img/p1.jpg"]','好声音','[{"label":"降噪","detail":"40dB"}]','[{"name":"颜色","value":"黑"},{"name":"材质","value":"铝合金"}]','[{"name":"颜色","values":["黑","白"]}]'),
(101,'[]','','[]','[]','[]'),(102,'[]','','[]','[]','[]')`)
	exec(`INSERT INTO sku (id, spu_id, shop_id, spec, spec_digest, price_cents, original_price_cents, available) VALUES
(1000,100,10,'{"颜色":"黑"}','d1',89900,108000,108000),(1001,100,10,'{"颜色":"白"}','d2',99900,119000,0),
(1010,101,10,'{"颜色":"黑"}','d1',29900,0,5),(1020,102,20,'{}','d0',11800,0,50)`)
	exec(`INSERT INTO review (id, spu_id, sku_id, buyer_id, rating, content, images, created_at, status, reviewer_id) VALUES
(1,100,1000,1,5,'很好用','[]',NOW(3),'visible',99),(2,100,1001,2,4,'不错','[]',NOW(3),'visible',99)`)
}

func newService(t *testing.T) *Service {
	t.Helper()
	db := testkit.MySQL(t, "../../migrations")
	rdb, prefix := testkit.Redis(t)
	_ = rdb
	ctx := context.Background()
	seed(t, ctx, db)
	ids, err := idgen.New(1)
	if err != nil {
		t.Fatal(err)
	}
	return New(db, rdb, prefix, ids)
}

func TestCategoriesAndSearch(t *testing.T) {
	s := newService(t)
	ctx := context.Background()
	cats, err := s.GetCategories(ctx, &product.Empty{})
	if err != nil || len(cats.GetItems()) != 3 {
		t.Fatalf("cats = %v, %v", len(cats.GetItems()), err)
	}
	res, err := s.Search(ctx, &product.SearchReq{Q: strPtr("耳机"), Sort: strPtr("price_asc")})
	if err != nil {
		t.Fatal(err)
	}
	if res.GetTotal() != 2 || len(res.GetItems()) != 2 {
		t.Fatalf("search total=%d items=%d", res.GetTotal(), len(res.GetItems()))
	}
	// 价格升序，入门耳机在前
	if res.GetItems()[0].GetId() != 101 {
		t.Fatalf("first = %d, want 101", res.GetItems()[0].GetId())
	}
	if len(res.GetPriceRanges()) != 4 || len(res.GetCategories()) == 0 {
		t.Fatalf("facets = cat %d price %d", len(res.GetCategories()), len(res.GetPriceRanges()))
	}
	brandRes, err := s.Search(ctx, &product.SearchReq{Brand: strPtr("AURA"), Sort: strPtr("price_asc")})
	if err != nil || len(brandRes.GetItems()) != 2 || brandRes.GetItems()[0].GetPriceCents() != 29900 {
		t.Fatalf("品牌搜索 = %+v, %v", brandRes, err)
	}
	// 100 的最低价 SKU 是黑色 89900（划线价 108000），不能挂上白色 SKU 的划线价。
	pro, err := s.productCard(ctx, 100)
	if err != nil || pro.GetPriceCents() != 89900 || pro.GetOriginalPriceCents() != 108000 {
		t.Fatalf("最低价与划线价 = %+v, %v", pro, err)
	}
	byBrand, err := s.Search(ctx, &product.SearchReq{Brand: strPtr("陶然")})
	if err != nil || byBrand.GetTotal() != 1 || byBrand.GetItems()[0].GetId() != 102 {
		t.Fatalf("brand search = %v, %v", byBrand, err)
	}
}

func TestProductDetailSkusReviews(t *testing.T) {
	s := newService(t)
	ctx := context.Background()
	d, err := s.GetProduct(ctx, &product.GetReq{Id: 100})
	if err != nil {
		t.Fatal(err)
	}
	if d.GetTitle() != "降噪耳机 Pro" || len(d.GetSkus()) != 2 || d.GetShop().GetName() != "声学工坊" {
		t.Fatalf("detail = %+v", d)
	}
	if d.GetCategoryName() != "耳机" || len(d.GetImages()) != 1 || d.GetImages()[0] == "" {
		t.Fatalf("detail category/images = %+v", d)
	}
	if d.GetSkus()[0].GetStockState() != "in_stock" || d.GetSkus()[0].GetPurchaseLimit() != 10 {
		t.Fatalf("sku = %+v", d.GetSkus()[0])
	}
	if d.GetSkus()[1].GetStockState() != "out" || d.GetSkus()[1].GetPurchaseLimit() != 1 {
		t.Fatalf("缺货 sku = %+v", d.GetSkus()[1])
	}
	revs, err := s.ListReviews(ctx, &product.ListReviewsReq{Id: 100})
	if err != nil || revs.GetCount() != 2 || len(revs.GetItems()) != 2 {
		t.Fatalf("reviews = %v, %v", revs, err)
	}
	if _, err := s.GetProduct(ctx, &product.GetReq{Id: 999}); err == nil {
		t.Fatal("不存在的商品应返回错误")
	}
}

// 评价按 (created_at,id) 倒序分页：每页 20 条，游标为上一页最后一条的 "创建毫秒:id"；
// 每 3 条共用一个时间戳，检验同一时刻按 id 续翻不漏不重；星级汇总统计全部可见评价。
func TestListReviewsCursorPages(t *testing.T) {
	s := newService(t)
	ctx := context.Background()
	base := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	type row struct {
		id int64
		at time.Time
	}
	want := []row{}
	for i := int64(1); i <= 25; i++ {
		at := base.Add(-time.Duration(i/3) * time.Second)
		if _, err := s.db.ExecContext(ctx, `INSERT INTO review (id, spu_id, sku_id, buyer_id, rating, content, images, created_at, status, reviewer_id)
VALUES (?,101,1010,?,?,'评价','[]',?,'visible',99)`, 100+i, i, 1+i%5, at); err != nil {
			t.Fatal(err)
		}
		want = append(want, row{100 + i, at})
	}
	slices.SortFunc(want, func(a, b row) int {
		if c := b.at.Compare(a.at); c != 0 {
			return c
		}
		return cmp.Compare(b.id, a.id)
	})
	first, err := s.ListReviews(ctx, &product.ListReviewsReq{Id: 101})
	if err != nil {
		t.Fatal(err)
	}
	if len(first.GetItems()) != 20 || !first.GetHasMore() || first.GetNextCursor() == "" {
		t.Fatalf("第一页 %d 条 has_more=%v cursor=%q", len(first.GetItems()), first.GetHasMore(), first.GetNextCursor())
	}
	cursor := first.GetNextCursor()
	second, err := s.ListReviews(ctx, &product.ListReviewsReq{Id: 101, Cursor: &cursor})
	if err != nil {
		t.Fatal(err)
	}
	if len(second.GetItems()) != 5 || second.GetHasMore() || second.NextCursor != nil {
		t.Fatalf("第二页 %d 条 has_more=%v cursor=%v", len(second.GetItems()), second.GetHasMore(), second.NextCursor)
	}
	got := append(first.GetItems(), second.GetItems()...)
	for i, r := range got {
		if r.GetId() != want[i].id {
			t.Fatalf("第 %d 条 id=%d，期望 %d", i, r.GetId(), want[i].id)
		}
	}
	stars := second.GetStarCounts()
	if second.GetCount() != 25 || stars.GetOne() != 5 || stars.GetTwo() != 5 || stars.GetThree() != 5 || stars.GetFour() != 5 || stars.GetFive() != 5 {
		t.Fatalf("汇总 count=%d stars=%+v", second.GetCount(), stars)
	}
}

// 批量卡片：在售商品 available=true；在库（商家下架）与店铺冻结的商品仍返回卡片但 available=false；不存在的编号不返回。
func TestGetProductCards(t *testing.T) {
	s := newService(t)
	ctx := context.Background()
	if _, err := s.db.ExecContext(ctx, `UPDATE spu SET status='in_warehouse' WHERE id=101`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE shop SET status='frozen' WHERE id=20`); err != nil {
		t.Fatal(err)
	}
	resp, err := s.GetProductCards(ctx, &product.GetProductCardsReq{SpuIds: []int64{100, 101, 102, 999}})
	if err != nil {
		t.Fatal(err)
	}
	got := map[int64]*product.ProductCardState{}
	for _, item := range resp.GetItems() {
		got[item.GetCard().GetId()] = item
	}
	if len(got) != 3 || !got[100].GetAvailable() || got[100].GetCard().GetPriceCents() != 89900 || got[100].GetCard().GetShopName() != "声学工坊" {
		t.Fatalf("在售商品 = %+v（共 %d 件）", got[100], len(got))
	}
	if got[101].GetAvailable() || got[101].GetCard().GetPriceCents() != 29900 || got[102].GetAvailable() || got[102].GetCard().GetTitle() != "粗陶马克杯" {
		t.Fatalf("不可售商品 = %+v / %+v", got[101], got[102])
	}
	if _, err := s.GetProductCards(ctx, &product.GetProductCardsReq{SpuIds: make([]int64, 101)}); err == nil {
		t.Fatal("超过 100 个应报错")
	}
}

func TestCompareAndShop(t *testing.T) {
	s := newService(t)
	ctx := context.Background()
	cmp, err := s.CompareProducts(ctx, &product.CompareReq{SpuIds: []int64{100, 101}})
	if err != nil || len(cmp.GetProducts()) != 2 || len(cmp.GetRows()) < 3 {
		t.Fatalf("compare = %v, %v", cmp, err)
	}
	if _, err := s.CompareProducts(ctx, &product.CompareReq{SpuIds: []int64{100}}); err == nil {
		t.Fatal("少于 2 个应报错")
	}
	sh, err := s.GetShop(ctx, &product.GetReq{Id: 10})
	if err != nil || sh.GetName() != "声学工坊" || sh.GetProductCount() != 2 {
		t.Fatalf("shop = %+v, %v", sh, err)
	}
	list, err := s.ListShopProducts(ctx, &product.ListShopProductsReq{ShopId: 10})
	if err != nil || list.GetTotal() != 2 {
		t.Fatalf("shop products = %v, %v", list.GetTotal(), err)
	}
}

func strPtr(v string) *string { return &v }

func TestImageURL(t *testing.T) {
	const prefix = "/api/merchant/v1/uploads/objects/"
	const hex = "0123456789abcdef0123456789abcdef"
	const cdn = "https://cdn.voyacart.local/"
	for _, tc := range []struct{ key, want string }{
		{"", ""},
		{"http://old/image", "http://old/image"},
		{"https://old/image", "https://old/image"},
		{"placeholder/mug", cdn + "placeholder/mug"},
		{prefix + "123-" + hex, prefix + "123-" + hex},
	} {
		if got := imageURL(tc.key); got != tc.want {
			t.Errorf("imageURL(%q) = %q, want %q", tc.key, got, tc.want)
		}
	}
	for _, key := range []string{"/other", prefix + "0-" + hex, prefix + "01-" + hex,
		prefix + "1-" + hex[:31], prefix + "1-A" + hex[1:], prefix + "1-" + hex + "/extra",
		prefix + "1-" + hex + "?size=10"} {
		if got := imageURL(key); got != cdn+key {
			t.Errorf("非规范路径 %q 解析为 %q", key, got)
		}
	}
}
