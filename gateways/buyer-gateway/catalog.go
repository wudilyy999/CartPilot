package main

import (
	"context"
	"encoding/base64"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/redis/go-redis/v9"

	"github.com/Zesadv7/voyacart-agent/api/gen/merchant"
	"github.com/Zesadv7/voyacart-agent/api/gen/product"
	"github.com/Zesadv7/voyacart-agent/api/gen/search"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
)

// ---------- 商品目录 DTO：ID 为字符串，可选数值按契约省略 ----------

type categoryView struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Tagline      string `json:"tagline"`
	ProductCount int32  `json:"product_count"`
}

type categoryChild struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Image        string   `json:"image"`
	ProductCount int32    `json:"product_count"`
	Brands       []string `json:"brands"`
}

type categoryNode struct {
	categoryView
	Children []categoryChild `json:"children"`
}

func toCategory(c *product.Category) categoryView {
	return categoryView{ID: strconv.FormatInt(c.GetId(), 10), Name: c.GetName(), Tagline: c.GetTagline(), ProductCount: c.GetProductCount()}
}

type shopBriefView struct {
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	Wordmark  string  `json:"wordmark"`
	Rating    float64 `json:"rating"`
	Followers int32   `json:"followers"`
}

func toShopBrief(s *product.ShopBrief) shopBriefView {
	return shopBriefView{ID: strconv.FormatInt(s.GetId(), 10), Name: s.GetName(), Wordmark: s.GetWordmark(), Rating: s.GetRating(), Followers: s.GetFollowers()}
}

type skuView struct {
	ID                 string            `json:"id"`
	Spec               map[string]string `json:"spec"`
	PriceCents         int64             `json:"price_cents"`
	OriginalPriceCents *int64            `json:"original_price_cents,omitempty"`
	StockState         string            `json:"stock_state"`
	StockHint          *string           `json:"stock_hint,omitempty"`
	PurchaseLimit      int32             `json:"purchase_limit"`
}

func toSku(s *product.Sku) skuView {
	return skuView{
		ID: strconv.FormatInt(s.GetId(), 10), Spec: s.GetSpec(), PriceCents: s.GetPriceCents(),
		OriginalPriceCents: s.OriginalPriceCents, StockState: s.GetStockState(), StockHint: s.StockHint,
		PurchaseLimit: s.GetPurchaseLimit(),
	}
}

type productCardView struct {
	ID                 string   `json:"id"`
	Title              string   `json:"title"`
	Brand              string   `json:"brand"`
	Subtitle           string   `json:"subtitle"`
	Image              string   `json:"image"`
	PriceCents         int64    `json:"price_cents"`
	OriginalPriceCents *int64   `json:"original_price_cents,omitempty"`
	Rating             float64  `json:"rating"`
	ReviewCount        int32    `json:"review_count"`
	SalesLabel         string   `json:"sales_label"`
	ShopName           string   `json:"shop_name"`
	Tags               []string `json:"tags"`
}

func toCard(c *product.ProductCard) productCardView {
	tags := c.GetTags()
	if tags == nil {
		tags = []string{}
	}
	return productCardView{
		ID: strconv.FormatInt(c.GetId(), 10), Title: c.GetTitle(), Brand: c.GetBrand(), Subtitle: c.GetSubtitle(),
		Image: c.GetImage(), PriceCents: c.GetPriceCents(), OriginalPriceCents: c.OriginalPriceCents,
		Rating: c.GetRating(), ReviewCount: c.GetReviewCount(), SalesLabel: c.GetSalesLabel(),
		ShopName: c.GetShopName(), Tags: tags,
	}
}

type productDetailView struct {
	ID          string   `json:"id"`
	Title       string   `json:"title"`
	Brand       string   `json:"brand"`
	Subtitle    string   `json:"subtitle"`
	Description string   `json:"description"`
	Images      []string `json:"images"`
	Category    struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"category"`
	Highlights    []namedDetail        `json:"highlights"`
	Attributes    []nameValue          `json:"attributes"`
	SpecDims      []specDimView        `json:"spec_dims"`
	Skus          []skuView            `json:"skus"`
	Rating        float64              `json:"rating"`
	ReviewCount   int32                `json:"review_count"`
	SalesLabel    string               `json:"sales_label"`
	Shop          shopBriefView        `json:"shop"`
	Coupons       []couponTemplateView `json:"coupons"`
	FlashSale     *flashInfoView       `json:"flash_sale,omitempty"`
	Favorited     bool                 `json:"favorited"`
	DataNotice    string               `json:"data_notice"`
	RestockAlerts []string             `json:"restock_alerts"`
	Degraded      []string             `json:"degraded,omitempty"`
}

type namedDetail struct {
	Detail string `json:"detail"`
	Label  string `json:"label"`
}

type nameValue struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type specDimView struct {
	Name   string   `json:"name"`
	Values []string `json:"values"`
}

func toProductDetail(d *product.ProductDetail) productDetailView {
	out := productDetailView{
		ID: strconv.FormatInt(d.GetId(), 10), Title: d.GetTitle(), Brand: d.GetBrand(), Subtitle: d.GetSubtitle(),
		Description: d.GetDescription(), Images: d.GetImages(), Rating: d.GetRating(),
		ReviewCount: d.GetReviewCount(), SalesLabel: d.GetSalesLabel(), Shop: toShopBrief(d.GetShop()),
		Coupons: []couponTemplateView{}, Favorited: d.GetFavorited(), DataNotice: d.GetDataNotice(), RestockAlerts: []string{},
	}
	out.Category.ID, out.Category.Name = strconv.FormatInt(d.GetCategoryId(), 10), d.GetCategoryName()
	for _, h := range d.GetHighlights() {
		out.Highlights = append(out.Highlights, namedDetail{Label: h.GetLabel(), Detail: h.GetDetail()})
	}
	for _, at := range d.GetAttributes() {
		out.Attributes = append(out.Attributes, nameValue{Name: at.GetName(), Value: at.GetValue()})
	}
	for _, dim := range d.GetSpecDims() {
		out.SpecDims = append(out.SpecDims, specDimView{Name: dim.GetName(), Values: dim.GetValues()})
	}
	for _, sk := range d.GetSkus() {
		out.Skus = append(out.Skus, toSku(sk))
	}
	if out.Highlights == nil {
		out.Highlights = []namedDetail{}
	}
	if out.Attributes == nil {
		out.Attributes = []nameValue{}
	}
	if out.SpecDims == nil {
		out.SpecDims = []specDimView{}
	}
	if out.Images == nil {
		out.Images = []string{}
	}
	if out.Skus == nil {
		out.Skus = []skuView{}
	}
	return out
}

func lowestPrice(skus []*product.Sku) int64 {
	var min int64
	for i, sk := range skus {
		if i == 0 || sk.GetPriceCents() < min {
			min = sk.GetPriceCents()
		}
	}
	return min
}

type reviewView struct {
	ID        string   `json:"id"`
	Rating    int32    `json:"rating"`
	Content   string   `json:"content"`
	Spec      string   `json:"spec"`
	Author    string   `json:"author"`
	CreatedAt string   `json:"created_at"`
	Images    []string `json:"images"`
	Reply     *string  `json:"reply,omitempty"`
}

func toReview(r *product.Review) reviewView {
	images := r.GetImages()
	if images == nil {
		images = []string{}
	}
	return reviewView{
		ID: strconv.FormatInt(r.GetId(), 10), Rating: r.GetRating(), Content: r.GetContent(), Spec: r.GetSpec(),
		Author: r.GetAuthor(), CreatedAt: r.GetCreatedAt(), Images: images, Reply: r.Reply,
	}
}

type shopView struct {
	shopBriefView
	Logo         string               `json:"logo,omitempty"`
	Intro        string               `json:"intro"`
	ProductCount int32                `json:"product_count"`
	OpenedAt     string               `json:"opened_at"`
	Followed     bool                 `json:"followed"`
	Coupons      []couponTemplateView `json:"coupons"`
	Degraded     []string             `json:"degraded,omitempty"`
}

type compareRowView struct {
	Name      string   `json:"name"`
	Values    []string `json:"values"`
	Different bool     `json:"different"`
}

// ---------- 光标分页：与 mock 一致，cursor 是偏移量的 base64url ----------

func cursorOffset(cursor string) (int, error) {
	if cursor == "" {
		return 0, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return 0, errs.Invalid("cursor 不合法")
	}
	n, err := strconv.Atoi(string(raw))
	if err != nil || n < 0 {
		return 0, errs.Invalid("cursor 不合法")
	}
	return n, nil
}

func pageCursor(offset int) *string {
	encoded := base64.RawURLEncoding.EncodeToString([]byte(strconv.Itoa(offset)))
	return &encoded
}

func pageResult(items []any, offset, total, limit int) map[string]any {
	next := offset + limit
	out := map[string]any{"items": items, "has_more": next < total}
	if next < total {
		out["next_cursor"] = pageCursor(next)
	}
	return out
}

// withViewer 为公开路由识别可选登录态：无令牌或无效令牌按匿名（uid=0）。
func (a *appState) withViewer(next app.HandlerFunc) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		c.Set(identityKey, identity{})
		raw, ok := strings.CutPrefix(string(c.GetHeader("Authorization")), "Bearer ")
		if !ok || raw == "" {
			next(ctx, c)
			return
		}
		claims, err := a.verify.Verify(raw)
		if err != nil {
			next(ctx, c)
			return
		}
		alive, err := a.sessions.Alive(ctx, claims.UserID(), claims.SID)
		if err != nil {
			a.fail(ctx, c, err)
			return
		}
		if alive {
			c.Set(identityKey, identity{uid: claims.UserID(), sid: claims.SID})
		}
		next(ctx, c)
	}
}

func viewer(c *app.RequestContext) int64 { return current(c).uid }

// ---------- 首页、类目与搜索 ----------

func (a *appState) categories(ctx context.Context, c *app.RequestContext) {
	resp, err := a.products.GetCategories(ctx, &product.Empty{})
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	items := make([]categoryNode, 0, len(resp.GetItems()))
	for _, cat := range resp.GetItems() {
		items = append(items, categoryNode{categoryView: toCategory(cat), Children: []categoryChild{}})
	}
	c.JSON(http.StatusOK, map[string]any{"items": items})
}

func categoryViews(ctx context.Context, a *appState) ([]categoryView, error) {
	resp, err := a.products.GetCategories(ctx, &product.Empty{})
	if err != nil {
		return nil, err
	}
	items := make([]categoryView, 0, len(resp.GetItems()))
	for _, cat := range resp.GetItems() {
		items = append(items, toCategory(cat))
	}
	return items, nil
}

func (a *appState) home(ctx context.Context, c *app.RequestContext) {
	cats, err := categoryViews(ctx, a)
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	home := map[string]any{
		"hero": []any{}, "categories": cats, "editorial": []any{}, "products": []any{},
		"assistant_prompt": map[string]any{
			"title": "说说你想买什么", "placeholder": "例如：600 元以内、适合长途飞行的降噪耳机",
			"suggestions": []string{"600 元以内的降噪耳机", "帮我凑单省钱", "给爸妈挑个保温壶"},
		},
	}
	// 首页秒杀条：正在进行的场次优先，否则下一场；秒杀不可用时只隐藏这一块。
	board, err := a.flashBoard(ctx)
	if err == nil {
		mine := map[int64]*flashReservationView{}
		if uid := viewer(c); uid != 0 {
			mine, err = a.myFlashReservations(ctx, uid, board)
		}
		if err == nil {
			sessions := flashSessionViews(board, mine, time.Now().UnixMilli())
			live := slices.IndexFunc(sessions, func(s flashSessionView) bool { return s.Status == "live" })
			upcoming := slices.IndexFunc(sessions, func(s flashSessionView) bool { return s.Status == "upcoming" })
			if live >= 0 {
				home["flash"] = sessions[live]
			} else if upcoming >= 0 {
				home["flash"] = sessions[upcoming]
			}
			if upcoming >= 0 {
				home["next_flash"] = sessions[upcoming]
			}
		}
	}
	if degraded := a.degraded(ctx, map[string]error{"flash": err}); degraded != nil {
		home["degraded"] = degraded
	}
	c.JSON(http.StatusOK, home)
}

const (
	feedPageSize  = 12
	historyMax    = 200
	favoriteLimit = 20
)

func (a *appState) homeFeed(ctx context.Context, c *app.RequestContext) {
	offset, err := cursorOffset(c.Query("cursor"))
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	page := int32(offset/feedPageSize + 1)
	size := int32(feedPageSize)
	sortBy := "sales"
	resp, err := a.products.Search(ctx, &product.SearchReq{Sort: &sortBy, Page: &page, PageSize: &size})
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	items := make([]any, 0, len(resp.GetItems()))
	for _, row := range resp.GetItems() {
		items = append(items, toCard(row))
	}
	c.JSON(http.StatusOK, pageResult(items, offset, int(resp.GetTotal()), feedPageSize))
}

func toInt64Ptr(v string) (*int64, error) {
	if v == "" {
		return nil, nil
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return nil, errs.Invalid("参数不是整数")
	}
	return &n, nil
}

func toFloat64Ptr(v string) (*float64, error) {
	if v == "" {
		return nil, nil
	}
	n, err := strconv.ParseFloat(v, 64)
	if err != nil {
		return nil, errs.Invalid("参数不是数字")
	}
	return &n, nil
}

func toInt32Ptr(v string, def int32) (*int32, error) {
	if v == "" {
		return &def, nil
	}
	n, err := strconv.ParseInt(v, 10, 32)
	if err != nil {
		return nil, errs.Invalid("参数不是整数")
	}
	val := int32(n)
	return &val, nil
}

func (a *appState) searchProducts(ctx context.Context, req *product.SearchReq) (*product.SearchResp, error) {
	if a.searchIndex != nil {
		return a.searchIndex.Search(ctx, req)
	}
	return a.products.Search(ctx, req)
}

func (a *appState) search(ctx context.Context, c *app.RequestContext) {
	req := &product.SearchReq{}
	if q := strings.TrimSpace(c.Query("q")); q != "" {
		req.Q = &q
	}
	var err error
	if req.CategoryId, err = toInt64Ptr(c.Query("category_id")); err != nil {
		a.fail(ctx, c, err)
		return
	}
	if brand := c.Query("brand"); brand != "" {
		req.Brand = &brand
	}
	if brands := c.Query("brand_ids"); brands != "" {
		req.BrandIds = strings.Split(brands, ",")
	}
	if attrs := c.Query("attrs"); attrs != "" {
		req.Attrs = &attrs
	}
	if kind := c.Query("kind"); kind != "" {
		req.Kind = &kind
	}
	if rating, err := toFloat64Ptr(c.Query("rating_min")); err != nil {
		a.fail(ctx, c, err)
		return
	} else {
		req.RatingMin = rating
	}
	if free := c.Query("free_shipping"); free == "true" || free == "false" {
		val := free == "true"
		req.FreeShipping = &val
	}
	if req.PriceMinCents, err = toInt64Ptr(c.Query("price_min_cents")); err != nil {
		a.fail(ctx, c, err)
		return
	}
	if req.PriceMaxCents, err = toInt64Ptr(c.Query("price_max_cents")); err != nil {
		a.fail(ctx, c, err)
		return
	}
	if inStock := c.Query("in_stock"); inStock == "true" || inStock == "false" {
		val := inStock == "true"
		req.InStock = &val
	}
	if sortBy := c.Query("sort"); sortBy != "" {
		req.Sort = &sortBy
	}
	if req.Page, err = toInt32Ptr(c.Query("page"), 1); err != nil {
		a.fail(ctx, c, err)
		return
	}
	if req.PageSize, err = toInt32Ptr(c.Query("page_size"), 24); err != nil {
		a.fail(ctx, c, err)
		return
	}
	resp, err := a.searchProducts(ctx, req)
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	items := make([]productCardView, 0, len(resp.GetItems()))
	for _, row := range resp.GetItems() {
		items = append(items, toCard(row))
	}
	categories := make([]map[string]any, 0, len(resp.GetCategories()))
	for _, f := range resp.GetCategories() {
		categories = append(categories, map[string]any{"id": f.GetId(), "name": f.GetName(), "count": f.GetCount()})
	}
	brands := make([]map[string]any, 0, len(resp.GetBrands()))
	for _, f := range resp.GetBrands() {
		brands = append(brands, map[string]any{"name": f.GetName(), "count": f.GetCount()})
	}
	priceRanges := make([]map[string]any, 0, len(resp.GetPriceRanges()))
	for _, r := range resp.GetPriceRanges() {
		item := map[string]any{"min_cents": r.GetMinCents(), "count": r.GetCount()}
		if r.IsSetMaxCents() {
			item["max_cents"] = r.GetMaxCents()
		}
		priceRanges = append(priceRanges, item)
	}
	out := map[string]any{
		"items": items, "total": resp.GetTotal(), "page": resp.GetPage(), "page_size": resp.GetPageSize(),
		"facets": map[string]any{"categories": categories, "brands": brands, "price_ranges": priceRanges},
	}
	if len(resp.GetDegraded()) != 0 {
		out["degraded"] = resp.GetDegraded()
	}
	if resp.IsSetCorrectedQuery() {
		out["corrected_query"] = resp.GetCorrectedQuery()
	}
	c.JSON(http.StatusOK, out)
}

func (a *appState) searchSuggest(ctx context.Context, c *app.RequestContext) {
	q := strings.TrimSpace(c.Query("q"))
	if q == "" {
		c.JSON(http.StatusOK, map[string]any{"items": []string{}})
		return
	}
	if a.searchIndex != nil {
		resp, err := a.searchIndex.Suggest(ctx, &search.SuggestReq{Q: q})
		if err != nil {
			a.fail(ctx, c, err)
			return
		}
		c.JSON(http.StatusOK, map[string]any{"items": resp.GetItems()})
		return
	}
	page, size := int32(1), int32(5)
	resp, err := a.products.Search(ctx, &product.SearchReq{Q: &q, Page: &page, PageSize: &size})
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	items := make([]string, 0, len(resp.GetItems()))
	for _, row := range resp.GetItems() {
		items = append(items, row.GetTitle())
	}
	c.JSON(http.StatusOK, map[string]any{"items": items})
}

func (a *appState) searchHot(ctx context.Context, c *app.RequestContext) {
	if a.searchIndex != nil {
		resp, err := a.searchIndex.Hot(ctx, &search.Empty{})
		if err != nil {
			a.fail(ctx, c, err)
			return
		}
		c.JSON(http.StatusOK, map[string]any{"items": resp.GetItems()})
		return
	}
	c.JSON(http.StatusOK, map[string]any{"items": []string{"降噪耳机", "登机箱", "移动电源", "手冲咖啡", "露营灯", "保温壶", "收纳袋", "充电器"}})
}

// ---------- 商品与店铺 ----------

func (a *appState) parseIDErr(ctx context.Context, c *app.RequestContext) (int64, error) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		a.fail(ctx, c, errs.NotFound)
		return 0, errs.NotFound
	}
	return id, nil
}

func (a *appState) parseID(ctx context.Context, c *app.RequestContext) (int64, bool) {
	id, err := a.parseIDErr(ctx, c)
	return id, err == nil
}

func (a *appState) getProduct(ctx context.Context, c *app.RequestContext) {
	id, ok := a.parseID(ctx, c)
	if !ok {
		return
	}
	uid := viewer(c)
	req := &product.GetReq{Id: id}
	if uid != 0 {
		req.UserId = &uid
	}
	detail, err := a.products.GetProduct(ctx, req)
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	if uid != 0 {
		key := a.prefix + "hist:" + strconv.FormatInt(uid, 10)
		now := float64(time.Now().UnixMilli())
		member := strconv.FormatInt(id, 10)
		pipe := a.rdb.TxPipeline()
		pipe.ZAdd(ctx, key, redis.Z{Score: now, Member: member})
		pipe.ZRemRangeByRank(ctx, key, 0, -historyMax-1)
		if _, err := pipe.Exec(ctx); err != nil {
			a.log.ErrorContext(ctx, "记录浏览足迹失败", "err", err)
		}
	}
	view := toProductDetail(detail)
	a.productExtras(ctx, uid, detail, &view)
	c.JSON(http.StatusOK, view)
}

// listReviews 透传 product 的评价分页：对外游标是 product 游标（"创建毫秒:id"）的 base64url，保持不透明（docs/platform/03）；
// 星级汇总由 product 按全部可见评价统计。
func (a *appState) listReviews(ctx context.Context, c *app.RequestContext) {
	id, ok := a.parseID(ctx, c)
	if !ok {
		return
	}
	req := &product.ListReviewsReq{Id: id}
	if filter := string(c.Query("filter")); filter != "" {
		req.Filter = &filter
	}
	if raw := string(c.Query("cursor")); raw != "" {
		cursor, err := base64.RawURLEncoding.DecodeString(raw)
		if err != nil {
			a.fail(ctx, c, errs.Invalid("cursor 不合法"))
			return
		}
		inner := string(cursor)
		req.Cursor = &inner
	}
	resp, err := a.products.ListReviews(ctx, req)
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	items := make([]reviewView, 0, len(resp.GetItems()))
	for _, row := range resp.GetItems() {
		items = append(items, toReview(row))
	}
	stars := resp.GetStarCounts()
	page := map[string]any{
		"items": items, "has_more": resp.GetHasMore(),
		"summary": map[string]any{
			"average": resp.GetAverage(), "count": resp.GetCount(), "tags": []any{},
			"star_counts": map[string]int32{"1": stars.GetOne(), "2": stars.GetTwo(), "3": stars.GetThree(), "4": stars.GetFour(), "5": stars.GetFive()},
		},
	}
	if resp.NextCursor != nil {
		page["next_cursor"] = base64.RawURLEncoding.EncodeToString([]byte(resp.GetNextCursor()))
	}
	c.JSON(http.StatusOK, page)
}

type compareInput struct {
	SPUIDs []string `json:"spu_ids"`
}

func (a *appState) compareProducts(ctx context.Context, c *app.RequestContext) {
	var in compareInput
	if !decode(c, &in) {
		a.fail(ctx, c, errs.Invalid("请求体不是合法 JSON"))
		return
	}
	seen := map[int64]bool{}
	ids := make([]int64, 0, len(in.SPUIDs))
	for _, raw := range in.SPUIDs {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || id <= 0 {
			a.fail(ctx, c, errs.Invalid("商品 ID 不合法"))
			return
		}
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	if len(ids) < 2 || len(ids) > 4 {
		a.fail(ctx, c, errs.Invalid("请选择 2–4 件商品进行对比"))
		return
	}
	resp, err := a.products.CompareProducts(ctx, &product.CompareReq{SpuIds: ids})
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	products := make([]productCardView, 0, len(resp.GetProducts()))
	for _, row := range resp.GetProducts() {
		products = append(products, toCard(row))
	}
	rows := make([]compareRowView, 0, len(resp.GetRows()))
	for _, row := range resp.GetRows() {
		values := row.GetValues()
		if values == nil {
			values = []string{}
		}
		rows = append(rows, compareRowView{Name: row.GetName(), Values: values, Different: row.GetDifferent()})
	}
	c.JSON(http.StatusOK, map[string]any{"products": products, "rows": rows})
}

func (a *appState) getShop(ctx context.Context, c *app.RequestContext) {
	id, err := a.parseIDErr(ctx, c)
	if err != nil {
		return
	}
	uid := viewer(c)
	req := &product.GetReq{Id: id}
	if uid != 0 {
		req.UserId = &uid
	}
	sh, err := a.products.GetShop(ctx, req)
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	followed := sh.GetFollowed()
	if uid != 0 {
		followed, err = a.rdb.SIsMember(ctx, a.prefix+"shopfollow:"+strconv.FormatInt(uid, 10), strconv.FormatInt(id, 10)).Result()
		if err != nil {
			a.fail(ctx, c, err)
			return
		}
	}
	shop, logoErr := a.merchants.GetShop(ctx, &merchant.ByIdReq{Id: id})
	coupons, err := a.shopCoupons(ctx, uid, id, 0, true)
	view := shopView{
		shopBriefView: toShopBrief(&product.ShopBrief{Id: sh.GetId(), Name: sh.GetName(), Wordmark: sh.GetWordmark(), Rating: sh.GetRating(), Followers: sh.GetFollowers()}),
		Intro:         sh.GetIntro(), ProductCount: sh.GetProductCount(), OpenedAt: sh.GetOpenedAt(), Followed: followed, Coupons: coupons,
		Degraded: a.degraded(ctx, map[string]error{"coupons": err, "logo": logoErr}),
	}
	if logoErr == nil {
		view.Logo = shop.GetLogoKey()
	}
	if view.Coupons == nil {
		view.Coupons = []couponTemplateView{}
	}
	c.JSON(http.StatusOK, view)
}

func (a *appState) listShopProducts(ctx context.Context, c *app.RequestContext) {
	id, err := a.parseIDErr(ctx, c)
	if err != nil {
		return
	}
	offset, err := cursorOffset(c.Query("cursor"))
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	const limit = 12
	page := int32(offset/limit + 1)
	size := int32(limit)
	resp, err := a.products.ListShopProducts(ctx, &product.ListShopProductsReq{ShopId: id, Page: &page, PageSize: &size})
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	items := make([]any, 0, len(resp.GetItems()))
	for _, row := range resp.GetItems() {
		items = append(items, toCard(row))
	}
	c.JSON(http.StatusOK, pageResult(items, offset, int(resp.GetTotal()), limit))
}

// ---------- 收藏、足迹与关注店铺 ----------

// 收藏的两个键在同一事务里写，共用 hash tag {u:<uid>} 才能在 Redis Cluster 下落到同一槽位。
func (a *appState) favKey(uid int64) string {
	return a.prefix + "{u:" + strconv.FormatInt(uid, 10) + "}:fav"
}
func (a *appState) favPriceKey(uid int64) string {
	return a.prefix + "{u:" + strconv.FormatInt(uid, 10) + "}:favprice"
}
func (a *appState) histKey(uid int64) string { return a.prefix + "hist:" + strconv.FormatInt(uid, 10) }
func (a *appState) shopFollowKey(uid int64) string {
	return a.prefix + "shopfollow:" + strconv.FormatInt(uid, 10)
}

func (a *appState) productRequest(ctx context.Context, c *app.RequestContext, id int64, uid int64) (*product.ProductDetail, error) {
	req := &product.GetReq{Id: id}
	if uid != 0 {
		req.UserId = &uid
	}
	return a.products.GetProduct(ctx, req)
}

func (a *appState) addFavorite(ctx context.Context, c *app.RequestContext) {
	id, ok := a.parseID(ctx, c)
	if !ok {
		return
	}
	uid := current(c).uid
	detail, err := a.productRequest(ctx, c, id, uid)
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	key := strconv.FormatInt(id, 10)
	pipe := a.rdb.TxPipeline()
	pipe.ZAdd(ctx, a.favKey(uid), redis.Z{Score: float64(time.Now().UnixMilli()), Member: key})
	pipe.HSet(ctx, a.favPriceKey(uid), key, lowestPrice(detail.GetSkus()))
	if _, err := pipe.Exec(ctx); err != nil {
		a.fail(ctx, c, err)
		return
	}
	c.JSON(http.StatusOK, map[string]any{"favorited": true})
}

func (a *appState) removeFavorite(ctx context.Context, c *app.RequestContext) {
	id, ok := a.parseID(ctx, c)
	if !ok {
		return
	}
	uid := current(c).uid
	key := strconv.FormatInt(id, 10)
	pipe := a.rdb.TxPipeline()
	pipe.ZRem(ctx, a.favKey(uid), key)
	pipe.HDel(ctx, a.favPriceKey(uid), key)
	if _, err := pipe.Exec(ctx); err != nil {
		a.fail(ctx, c, err)
		return
	}
	c.JSON(http.StatusOK, map[string]any{"favorited": false})
}

// savedCards 一次批量取收藏、足迹当页商品的卡片（含下架与店铺冻结的商品），按商品编号索引。
func (a *appState) savedCards(ctx context.Context, rows []redis.Z) (map[string]*product.ProductCardState, error) {
	out := make(map[string]*product.ProductCardState, len(rows))
	if len(rows) == 0 {
		return out, nil
	}
	ids := make([]int64, len(rows))
	for i, row := range rows {
		id, err := strconv.ParseInt(row.Member.(string), 10, 64)
		if err != nil {
			return nil, err
		}
		ids[i] = id
	}
	resp, err := a.products.GetProductCards(ctx, &product.GetProductCardsReq{SpuIds: ids})
	if err != nil {
		return nil, err
	}
	for _, item := range resp.GetItems() {
		out[strconv.FormatInt(item.GetCard().GetId(), 10)] = item
	}
	return out, nil
}

// listFavorites 下架或店铺冻结的商品仍列出（available=false）以便买家移除；商品编号已不存在的条目不展示。
func (a *appState) listFavorites(ctx context.Context, c *app.RequestContext) {
	uid := current(c).uid
	offset, err := cursorOffset(c.Query("cursor"))
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	end := offset + favoriteLimit - 1
	rows, err := a.rdb.ZRevRangeWithScores(ctx, a.favKey(uid), int64(offset), int64(end)).Result()
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	total, err := a.rdb.ZCard(ctx, a.favKey(uid)).Result()
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	cards, err := a.savedCards(ctx, rows)
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	items := make([]any, 0, len(rows))
	if len(rows) > 0 {
		members := make([]string, len(rows))
		for i, row := range rows {
			members[i] = row.Member.(string)
		}
		// 读取列表后可能并发取消收藏，HMGET 此时会缺少收藏价；保留快照里的卡片，省略未知的降价。
		prices, err := a.rdb.HMGet(ctx, a.favPriceKey(uid), members...).Result()
		if err != nil {
			a.fail(ctx, c, err)
			return
		}
		for i, row := range rows {
			card, ok := cards[members[i]]
			if !ok {
				continue
			}
			item := map[string]any{
				"product": toCard(card.GetCard()), "available": card.GetAvailable(),
				"saved_at": time.UnixMilli(int64(row.Score)).UTC().Format(time.RFC3339Nano),
			}
			if prices[i] != nil {
				saved, err := strconv.ParseInt(prices[i].(string), 10, 64)
				if err != nil {
					a.fail(ctx, c, err)
					return
				}
				if drop := saved - card.GetCard().GetPriceCents(); drop > 0 {
					item["price_drop_cents"] = drop
				}
			}
			items = append(items, item)
		}
	}
	c.JSON(http.StatusOK, pageResult(items, offset, int(total), favoriteLimit))
}

func (a *appState) listHistory(ctx context.Context, c *app.RequestContext) {
	uid := current(c).uid
	offset, err := cursorOffset(c.Query("cursor"))
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	rows, err := a.rdb.ZRevRangeWithScores(ctx, a.histKey(uid), int64(offset), int64(offset+favoriteLimit-1)).Result()
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	total, err := a.rdb.ZCard(ctx, a.histKey(uid)).Result()
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	cards, err := a.savedCards(ctx, rows)
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	items := make([]any, 0, len(rows))
	for _, row := range rows {
		card, ok := cards[row.Member.(string)]
		if !ok {
			continue
		}
		items = append(items, map[string]any{
			"product": toCard(card.GetCard()), "available": card.GetAvailable(),
			"viewed_at": time.UnixMilli(int64(row.Score)).UTC().Format(time.RFC3339Nano),
		})
	}
	c.JSON(http.StatusOK, pageResult(items, offset, int(total), favoriteLimit))
}

func (a *appState) clearHistory(ctx context.Context, c *app.RequestContext) {
	var in struct {
		SPUIDs []string `json:"spu_ids"`
	}
	if len(c.Request.Body()) > 0 && !decode(c, &in) {
		a.fail(ctx, c, errs.Invalid("请求体不是合法 JSON"))
		return
	}
	key := a.histKey(current(c).uid)
	if len(in.SPUIDs) == 0 {
		if err := a.rdb.Del(ctx, key).Err(); err != nil {
			a.fail(ctx, c, err)
			return
		}
	} else {
		members := make([]any, 0, len(in.SPUIDs))
		for _, raw := range in.SPUIDs {
			id, err := strconv.ParseInt(raw, 10, 64)
			if err != nil {
				a.fail(ctx, c, errs.Invalid("商品 ID 不合法"))
				return
			}
			members = append(members, strconv.FormatInt(id, 10))
		}
		if err := a.rdb.ZRem(ctx, key, members...).Err(); err != nil {
			a.fail(ctx, c, err)
			return
		}
	}
	c.Status(http.StatusNoContent)
}

func (a *appState) setShopFollow(ctx context.Context, c *app.RequestContext, follow bool) {
	id, err := a.parseIDErr(ctx, c)
	if err != nil {
		return
	}
	uid := current(c).uid
	req := &product.GetReq{Id: id}
	if _, err := a.products.GetShop(ctx, req); err != nil {
		a.fail(ctx, c, err)
		return
	}
	key := a.shopFollowKey(uid)
	member := strconv.FormatInt(id, 10)
	if follow {
		err = a.rdb.SAdd(ctx, key, member).Err()
	} else {
		err = a.rdb.SRem(ctx, key, member).Err()
	}
	if err != nil {
		a.fail(ctx, c, err)
		return
	}
	c.JSON(http.StatusOK, map[string]any{"followed": follow})
}

func (a *appState) followShop(ctx context.Context, c *app.RequestContext) {
	a.setShopFollow(ctx, c, true)
}
func (a *appState) unfollowShop(ctx context.Context, c *app.RequestContext) {
	a.setShopFollow(ctx, c, false)
}
