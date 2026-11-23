package main

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"strconv"
	"strings"
	"testing"

	"github.com/cloudwego/hertz/pkg/common/ut"
	callopt "github.com/cloudwego/kitex/client/callopt"

	"github.com/Zesadv7/voyacart-agent/api/gen/merchant"
	"github.com/Zesadv7/voyacart-agent/api/gen/merchant/merchantservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/product"
	"github.com/Zesadv7/voyacart-agent/api/gen/shopstats"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/observe"
	"github.com/Zesadv7/voyacart-agent/pkg/testkit"
	"github.com/cloudwego/hertz/pkg/app/server"
)

// mockProducts 实现 productservice.Client，仅覆盖测试分支。
type mockProducts struct {
	visits          []*shopstats.Visit
	lastSearch      *product.SearchReq
	missing         map[int64]bool
	skusErr         error          // 非空时 GetSkus 直接返回该错误
	offShelf        map[int64]bool // 已下架或店铺冻结的商品：详情 404，批量卡片 available=false
	getProductN     int            // GetProduct 调用次数
	cardPrice       int64          // 非 0 时批量卡片用这个最低价（模拟收藏后降价）
	reviewSubmitted bool
	reviewRequests  []*product.ReviewSubmissionReq
}

func (m *mockProducts) RecordProductVisit(_ context.Context, v *shopstats.Visit, _ ...callopt.Option) (*product.Empty, error) {
	m.visits = append(m.visits, v)
	return &product.Empty{}, nil
}

// GetProductCards 与 product 一致：一次 1–100 个商品，下架商品也返回卡片。
func (m *mockProducts) GetProductCards(_ context.Context, req *product.GetProductCardsReq, _ ...callopt.Option) (*product.ProductCardsResp, error) {
	if n := len(req.GetSpuIds()); n == 0 || n > 100 {
		return nil, errs.InvalidField("spu_ids", "商品数须在 1–100")
	}
	price := int64(9900)
	if m.cardPrice != 0 {
		price = m.cardPrice
	}
	resp := &product.ProductCardsResp{Items: []*product.ProductCardState{}}
	for _, id := range req.GetSpuIds() {
		card := &product.ProductCard{Id: id, Title: "降噪耳机", PriceCents: price, ShopName: "旗舰店", Tags: []string{}}
		resp.Items = append(resp.Items, &product.ProductCardState{Card: card, Available: !m.offShelf[id]})
	}
	return resp, nil
}

func (m *mockProducts) GetCategories(context.Context, *product.Empty, ...callopt.Option) (*product.CategoriesResp, error) {
	return &product.CategoriesResp{Items: []*product.Category{{Id: 7, Name: "数码", Tagline: "精选", ProductCount: 3}}}, nil
}

func (m *mockProducts) Search(_ context.Context, req *product.SearchReq, _ ...callopt.Option) (*product.SearchResp, error) {
	m.lastSearch = req
	return &product.SearchResp{
		Items: []*product.ProductCard{{
			Id: 101, Title: "降噪耳机", Brand: "A", Subtitle: "轻便", Image: "https://cdn/1.png",
			PriceCents: 9900, Rating: 4.7, ReviewCount: 12, SalesLabel: "已售 12", ShopName: "旗舰店", Tags: []string{"热卖"},
		}},
		Total: 1, Page: req.GetPage(), PageSize: req.GetPageSize(),
		Categories: []*product.Facet{{Id: "7", Name: "数码", Count: 1}},
		Brands:     []*product.Facet{{Name: "A", Count: 1}},
	}, nil
}

func (m *mockProducts) GetSku(_ context.Context, req *product.GetReq, _ ...callopt.Option) (*product.SkuSnapshot, error) {
	if m.missing[req.GetId()] {
		return nil, errs.NotFound
	}
	return &product.SkuSnapshot{SkuId: req.GetId(), SpuId: 101, ShopId: 3, Title: "降噪耳机", Spec: `{"颜色":"黑"}`, PriceCents: 9900, PurchaseLimit: 5}, nil
}

func (m *mockProducts) GetSkus(_ context.Context, req *product.GetSkusReq, _ ...callopt.Option) (*product.SkuSnapshots, error) {
	// 与 product 服务一致：一次 1–100 个规格。
	if n := len(req.GetSkuIds()); n == 0 || n > 100 {
		return nil, errs.InvalidField("sku_ids", "规格数须在 1–100")
	}
	if m.skusErr != nil {
		return nil, m.skusErr
	}
	items := []*product.SkuSnapshot{}
	for _, id := range req.GetSkuIds() {
		if !m.missing[id] {
			items = append(items, &product.SkuSnapshot{SkuId: id, SpuId: 101, ShopId: 3, Title: "降噪耳机", SpecLabel: new("黑"), PriceCents: 9900, PurchaseLimit: 5})
		}
	}
	return &product.SkuSnapshots{Items: items}, nil
}

func (m *mockProducts) GetProduct(_ context.Context, req *product.GetReq, _ ...callopt.Option) (*product.ProductDetail, error) {
	m.getProductN++
	if m.offShelf[req.GetId()] {
		return nil, errs.NotFound
	}
	return &product.ProductDetail{
		Id: req.GetId(), Title: "降噪耳机", Brand: "A", Subtitle: "轻便", Description: "好声音",
		Images: []string{"https://cdn/1.png"}, CategoryId: 7, CategoryName: "数码",
		Highlights: []*product.Highlight{{Label: "续航", Detail: "40 小时"}},
		Attributes: []*product.Attr{{Name: "产地", Value: "中国"}},
		SpecDims:   []*product.SpecDim{{Name: "颜色", Values: []string{"黑"}}},
		Skus: []*product.Sku{{
			Id: 9, Spec: map[string]string{"颜色": "黑"}, PriceCents: 9900,
			StockState: "in_stock", PurchaseLimit: 5,
		}},
		Rating: 4.7, ReviewCount: 12, SalesLabel: "已售 12",
		Shop:       &product.ShopBrief{Id: 3, Name: "旗舰店", Wordmark: "F", Rating: 4.8, Followers: 20},
		DataNotice: "演示数据",
		Favorited:  req.GetUserId() != 0,
	}, nil
}

// ListReviews 模拟 product：25 条评价（id 1..25 依次变旧），每页 20 条，游标只接受 "创建毫秒:id"。
func (mockProducts) ListReviews(_ context.Context, req *product.ListReviewsReq, _ ...callopt.Option) (*product.ListReviewsResp, error) {
	const total, pageSize = 25, 20
	from := int64(1)
	if req.Cursor != nil {
		ms, id, ok := strings.Cut(req.GetCursor(), ":")
		_, msErr := strconv.ParseInt(ms, 10, 64)
		last, idErr := strconv.ParseInt(id, 10, 64)
		if !ok || msErr != nil || idErr != nil {
			return nil, errs.Invalid("游标不合法")
		}
		from = last + 1
	}
	resp := &product.ListReviewsResp{Average: 4.2, Count: total, StarCounts: &product.StarCounts{One: 1, Two: 2, Three: 3, Four: 4, Five: 15}}
	for id := from; id <= total && len(resp.Items) < pageSize; id++ {
		resp.Items = append(resp.Items, &product.Review{Id: id, Rating: 5, Content: "很好", Author: "匿名用户", CreatedAt: "2026-01-01T00:00:00Z", Images: []string{}})
	}
	hasMore := from+pageSize <= total
	resp.HasMore = &hasMore
	if hasMore {
		cursor := "1767225600000:" + strconv.FormatInt(from+pageSize-1, 10)
		resp.NextCursor = &cursor
	}
	return resp, nil
}

func (mockProducts) CompareProducts(_ context.Context, req *product.CompareReq, _ ...callopt.Option) (*product.CompareResp, error) {
	items := []*product.ProductCard{}
	for _, id := range req.GetSpuIds() {
		items = append(items, &product.ProductCard{Id: id, Title: "商品", Tags: []string{}})
	}
	return &product.CompareResp{Products: items, Rows: []*product.CompareRow{{Name: "品牌", Values: []string{"A", "B"}, Different: true}}}, nil
}

func (mockProducts) GetShop(_ context.Context, req *product.GetReq, _ ...callopt.Option) (*product.Shop, error) {
	return &product.Shop{Id: req.GetId(), Name: "旗舰店", Wordmark: "F", Rating: 4.8, Followers: 20,
		Intro: "欢迎", ProductCount: 2, OpenedAt: "2025-01-01T00:00:00Z"}, nil
}

func (mockProducts) ListShopProducts(_ context.Context, req *product.ListShopProductsReq, _ ...callopt.Option) (*product.ProductListResp, error) {
	return &product.ProductListResp{Items: []*product.ProductCard{{Id: 101, Title: "耳机", Tags: []string{}}}, Total: 1}, nil
}

func newCatalogTest(t *testing.T) (*server.Hertz, *mockProducts) {
	t.Helper()
	rdb, prefix := testkit.Redis(t)
	_, _, _, verifier := generateKeys(t)
	products := &mockProducts{}
	a := newApp(observe.NewLogger(io.Discard, "test", slog.LevelError), rdb, prefix, verifier, &mockUsers{}, products)
	a.promos = &mockPromos{}
	a.merchants = &shopLogoMerchant{}
	return newTestApp(a), products
}

func TestSearchPassThroughAndStringIDs(t *testing.T) {
	hz, products := newCatalogTest(t)
	w := ut.PerformRequest(hz.Engine, "GET", routePrefix+"/search?q=%E8%80%B3%E6%9C%BA&category_id=7&brand=A&price_min_cents=100&price_max_cents=20000&in_stock=true&sort=sales&page=2&page_size=5", nil)
	if w.Code != 200 {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	req := products.lastSearch
	if req == nil || req.GetQ() != "耳机" || req.GetCategoryId() != 7 || req.GetBrand() != "A" ||
		req.GetPriceMinCents() != 100 || req.GetPriceMaxCents() != 20000 || !req.GetInStock() ||
		req.GetSort() != "sales" || req.GetPage() != 2 || req.GetPageSize() != 5 {
		t.Fatalf("透传参数 = %+v", req)
	}
	var resp map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	items, ok := resp["items"].([]any)
	if !ok || len(items) != 1 || items[0].(map[string]any)["id"] != "101" {
		t.Fatalf("items = %+v", resp["items"])
	}
}

func TestProductDetailMapping(t *testing.T) {
	hz, _ := newCatalogTest(t)
	w := ut.PerformRequest(hz.Engine, "GET", routePrefix+"/products/101", nil)
	if w.Code != 200 {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp["id"] != "101" || resp["favorited"] != false {
		t.Fatalf("detail = %+v", resp)
	}
	cat := resp["category"].(map[string]any)
	if cat["id"] != "7" {
		t.Fatalf("category = %+v", cat)
	}
	shop := resp["shop"].(map[string]any)
	if shop["id"] != "3" {
		t.Fatalf("shop = %+v", shop)
	}
	skus := resp["skus"].([]any)
	if skus[0].(map[string]any)["id"] != "9" {
		t.Fatalf("skus = %+v", skus)
	}
	if _, ok := resp["coupons"].([]any); !ok {
		t.Fatalf("coupons = %+v", resp["coupons"])
	}
}

func TestCompareValidationAndDifferent(t *testing.T) {
	hz, _ := newCatalogTest(t)
	for i, ids := range [][]string{{"1"}, {"1", "2", "3", "4", "5"}} {
		body, _ := json.Marshal(map[string]any{"spu_ids": ids})
		w := ut.PerformRequest(hz.Engine, "POST", routePrefix+"/products/compare",
			&ut.Body{Body: strings.NewReader(string(body)), Len: len(body)},
			ut.Header{Key: "Content-Type", Value: "application/json"},
			ut.Header{Key: "Idempotency-Key", Value: "cmp-invalid-" + strconv.Itoa(i)})
		if w.Code != 400 {
			t.Fatalf("ids=%v status = %d, body = %s", ids, w.Code, w.Body.String())
		}
	}
	body, _ := json.Marshal(map[string]any{"spu_ids": []string{"1", "2"}})
	w := ut.PerformRequest(hz.Engine, "POST", routePrefix+"/products/compare",
		&ut.Body{Body: strings.NewReader(string(body)), Len: len(body)},
		ut.Header{Key: "Content-Type", Value: "application/json"},
		ut.Header{Key: "Idempotency-Key", Value: "cmp-ok"})
	if w.Code != 200 {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	rows := resp["rows"].([]any)
	row := rows[0].(map[string]any)
	if row["name"] != "品牌" || row["different"] != true {
		t.Fatalf("row = %+v", row)
	}
}

// 评价分页透传 product 的 (created_at,id) 游标与 has_more；星级汇总取 product 的全量统计，不按当页数。
func TestReviewsPassProductCursor(t *testing.T) {
	hz, _ := newCatalogTest(t)
	get := func(query string) map[string]any {
		t.Helper()
		w := ut.PerformRequest(hz.Engine, "GET", routePrefix+"/products/101/reviews"+query, nil)
		if w.Code != 200 {
			t.Fatalf("%s status = %d, body = %s", query, w.Code, w.Body.String())
		}
		var page map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
			t.Fatal(err)
		}
		return page
	}
	first := get("")
	stars := first["summary"].(map[string]any)["star_counts"].(map[string]any)
	if stars["1"] != float64(1) || stars["4"] != float64(4) || stars["5"] != float64(15) {
		t.Fatalf("星级汇总 = %+v", stars)
	}
	cursor, _ := first["next_cursor"].(string)
	if len(first["items"].([]any)) != 20 || first["has_more"] != true || cursor == "" {
		t.Fatalf("第一页 = %d 条 has_more=%v cursor=%q", len(first["items"].([]any)), first["has_more"], cursor)
	}
	second := get("?cursor=" + cursor)
	items := second["items"].([]any)
	if len(items) != 5 || second["has_more"] != false || second["next_cursor"] != nil || items[0].(map[string]any)["id"] != "21" {
		t.Fatalf("第二页 = %+v", second)
	}
	if w := ut.PerformRequest(hz.Engine, "GET", routePrefix+"/products/101/reviews?cursor=%25%25", nil); w.Code != 400 {
		t.Fatalf("非法游标 status = %d, body = %s", w.Code, w.Body.String())
	}
}

// 收藏与足迹列表：商品下架或店铺冻结后仍列出（available=false）以便移除，不因单件商品整页失败；整页只批量查一次商品。
func TestSavedListsKeepUnavailableProducts(t *testing.T) {
	rdb, prefix := testkit.Redis(t)
	_, _, signer, verifier := generateKeys(t)
	products := &mockProducts{}
	a := newApp(observe.NewLogger(io.Discard, "test", slog.LevelError), rdb, prefix, verifier, &mockUsers{}, products)
	a.promos, a.stocks = &mockPromos{}, &mockStocks{}
	hz := newTestApp(a)
	sid, _, err := a.sessions.Create(context.Background(), 42, "test", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	header := ut.Header{Key: "Authorization", Value: "Bearer " + accessToken(t, signer, 42, sid)}
	for _, id := range []string{"101", "102"} {
		if w := ut.PerformRequest(hz.Engine, "PUT", routePrefix+"/me/favorites/"+id, nil, header, ut.Header{Key: "Idempotency-Key", Value: "fav-" + id}); w.Code != 200 {
			t.Fatalf("收藏 %s status = %d, body = %s", id, w.Code, w.Body.String())
		}
		if w := ut.PerformRequest(hz.Engine, "GET", routePrefix+"/products/"+id, nil, header); w.Code != 200 {
			t.Fatalf("浏览 %s status = %d, body = %s", id, w.Code, w.Body.String())
		}
	}
	products.offShelf = map[int64]bool{102: true}
	products.getProductN = 0
	products.cardPrice = 8900
	for _, path := range []string{"/me/favorites", "/me/history"} {
		w := ut.PerformRequest(hz.Engine, "GET", routePrefix+path, nil, header)
		if w.Code != 200 {
			t.Fatalf("%s status = %d, body = %s", path, w.Code, w.Body.String())
		}
		var page struct {
			Items []struct {
				Product struct {
					ID string `json:"id"`
				} `json:"product"`
				Available bool  `json:"available"`
				PriceDrop int64 `json:"price_drop_cents"`
			} `json:"items"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
			t.Fatal(err)
		}
		if len(page.Items) != 2 || page.Items[0].Product.ID != "102" || page.Items[0].Available || page.Items[1].Product.ID != "101" || !page.Items[1].Available {
			t.Fatalf("%s = %s", path, w.Body.String())
		}
		// 收藏时最低价 9900，现价 8900，降价 1000；足迹没有降价字段。
		if wantDrop := map[string]int64{"/me/favorites": 1000, "/me/history": 0}[path]; page.Items[1].PriceDrop != wantDrop {
			t.Fatalf("%s 降价 = %d，期望 %d", path, page.Items[1].PriceDrop, wantDrop)
		}
	}
	if products.getProductN != 0 {
		t.Fatalf("列表逐条查询商品详情 %d 次", products.getProductN)
	}
}

type productsDuringFavoriteList struct {
	*mockProducts
	removeFavorite func()
}

func (m productsDuringFavoriteList) GetProductCards(ctx context.Context, req *product.GetProductCardsReq, opts ...callopt.Option) (*product.ProductCardsResp, error) {
	m.removeFavorite()
	return m.mockProducts.GetProductCards(ctx, req, opts...)
}

func TestFavoriteListDuringRemovalOmitsUnknownPriceDrop(t *testing.T) {
	rdb, prefix := testkit.Redis(t)
	_, _, signer, verifier := generateKeys(t)
	products := &mockProducts{cardPrice: 8900}
	a := newApp(observe.NewLogger(io.Discard, "test", slog.LevelError), rdb, prefix, verifier, &mockUsers{}, products)
	hz := newTestApp(a)
	sid, _, err := a.sessions.Create(context.Background(), 42, "test", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	header := ut.Header{Key: "Authorization", Value: "Bearer " + accessToken(t, signer, 42, sid)}
	for _, id := range []string{"101", "102"} {
		if w := ut.PerformRequest(hz.Engine, "PUT", routePrefix+"/me/favorites/"+id, nil, header, ut.Header{Key: "Idempotency-Key", Value: "fav-" + id}); w.Code != 200 {
			t.Fatalf("收藏 %s: %d %s", id, w.Code, w.Body.String())
		}
	}
	// 列表已读取成员，在批量查商品期间插入真实取消收藏请求，确保随后 HMGET 缺一条价格。
	a.products = productsDuringFavoriteList{products, func() {
		if w := ut.PerformRequest(hz.Engine, "DELETE", routePrefix+"/me/favorites/101", nil, header, ut.Header{Key: "Idempotency-Key", Value: "unfav-101"}); w.Code != 200 {
			t.Fatalf("取消收藏: %d %s", w.Code, w.Body.String())
		}
	}}
	w := ut.PerformRequest(hz.Engine, "GET", routePrefix+"/me/favorites", nil, header)
	if w.Code != 200 {
		t.Fatalf("收藏列表: %d %s", w.Code, w.Body.String())
	}
	var page struct {
		Items []struct {
			Product struct {
				ID string `json:"id"`
			} `json:"product"`
			PriceDrop *int64 `json:"price_drop_cents"`
		} `json:"items"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	drops := map[string]*int64{}
	for _, item := range page.Items {
		drops[item.Product.ID] = item.PriceDrop
	}
	if len(drops) != 2 || drops["101"] != nil || drops["102"] == nil || *drops["102"] != 1000 {
		t.Fatalf("缺价条目不报降价，有历史价的条目仍显示真实降价: %s", w.Body.String())
	}
}

func TestPublicCatalogRoutesNoAuth(t *testing.T) {
	hz, _ := newCatalogTest(t)
	for _, path := range []string{"/home", "/home/feed", "/categories", "/search", "/search/suggest?q=a", "/search/hot",
		"/products/101", "/products/101/reviews", "/shops/3", "/shops/3/products"} {
		w := ut.PerformRequest(hz.Engine, "GET", routePrefix+path, nil)
		if w.Code != 200 {
			t.Fatalf("%s status = %d, body = %s", path, w.Code, w.Body.String())
		}
	}
}

type shopLogoMerchant struct {
	merchantservice.Client
	logo *string
	err  error
}

func (m *shopLogoMerchant) GetShop(_ context.Context, req *merchant.ByIdReq, _ ...callopt.Option) (*merchant.Shop, error) {
	if req.Id != 3 {
		return nil, errs.NotFound
	}
	return &merchant.Shop{Id: req.Id, LogoKey: m.logo}, m.err
}

func TestBuyerShopLogo(t *testing.T) {
	const image = "/api/merchant/v1/uploads/objects/3-0123456789abcdef0123456789abcdef"
	for _, tc := range []struct {
		name string
		logo *string
		err  error
	}{
		{"uploaded", optional(image), nil},
		{"wordmark", nil, nil},
		{"merchant unavailable", nil, errs.NotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := &appState{log: slog.Default(), products: &mockProducts{}, promos: &mockPromos{}, merchants: &shopLogoMerchant{logo: tc.logo, err: tc.err}}
			hz := newTestApp(a)
			w := ut.PerformRequest(hz.Engine, "GET", routePrefix+"/shops/3", nil)
			view := decodeMap(t, w.Body.Bytes())
			if w.Code != 200 || view["wordmark"] != "F" {
				t.Fatalf("店铺响应 %d %s", w.Code, w.Body.String())
			}
			if tc.logo != nil && view["logo"] != image || tc.logo == nil && view["logo"] != nil {
				t.Fatalf("logo = %v", view["logo"])
			}
			if tc.err != nil {
				degraded := view["degraded"].([]any)
				if len(degraded) != 1 || degraded[0] != "logo" {
					t.Fatalf("degraded = %v", degraded)
				}
			} else if view["degraded"] != nil {
				t.Fatalf("degraded = %v", view["degraded"])
			}
		})
	}
}
