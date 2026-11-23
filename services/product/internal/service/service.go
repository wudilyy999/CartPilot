// Package service 实现 product 服务（docs/platform/04 §2-3）。商品读多写少，查询走 MySQL + Redis 缓存。
package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/redis/go-redis/v9"
	"golang.org/x/sync/singleflight"

	"github.com/Zesadv7/voyacart-agent/api/gen/inventory"
	"github.com/Zesadv7/voyacart-agent/api/gen/order"
	product "github.com/Zesadv7/voyacart-agent/api/gen/product"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/idgen"
	"github.com/Zesadv7/voyacart-agent/pkg/outbox"
)

// Service 持有商品服务依赖。库存可售数由调用方（网关）从 inventory 聚合，这里只给出区间状态。
type Service struct {
	db           *sql.DB
	rdb          redis.Cmdable
	prefix       string
	productReads singleflight.Group
	detailMu     sync.Mutex
	detailReads  map[string]*detailRead
	bodyLoads    chan struct{}
	detailSlots  [256]atomic.Pointer[detailEntry]
	ids          *idgen.Generator
	events       *outbox.Writer

	ReviewOrder      func(context.Context, *order.OrderItemRef) (*order.OrderSummary, error)
	InventoryEffects func(context.Context, *inventory.AgentStockReq) (*inventory.AgentStockReceipt, error)
}

func New(db *sql.DB, rdb redis.Cmdable, prefix string, ids *idgen.Generator) *Service {
	return &Service{db: db, rdb: rdb, prefix: prefix, ids: ids, detailReads: make(map[string]*detailRead), bodyLoads: make(chan struct{}, max(1, min(16, db.Stats().MaxOpenConnections/2))), events: outbox.NewWriter(ids, "product")}
}

func (s *Service) key(parts ...string) string { return s.prefix + strings.Join(parts, "") }

var uploadedImageURL = regexp.MustCompile(`^/api/merchant/v1/uploads/objects/[1-9][0-9]{0,18}-[0-9a-f]{32}$`)

func imageURL(key string) string {
	if key == "" {
		return ""
	}
	if strings.HasPrefix(key, "http://") || strings.HasPrefix(key, "https://") || uploadedImageURL.MatchString(key) {
		return key
	}
	return "https://cdn.voyacart.local/" + key
}

func salesLabel(n int) string {
	switch {
	case n >= 10000:
		return fmt.Sprintf("已售 %.1f万+", float64(n)/10000)
	case n >= 1000:
		return fmt.Sprintf("已售 %d千+", n/1000)
	default:
		return fmt.Sprintf("已售 %d", n)
	}
}

// GetCategories 返回两级类目树、在售商品数与属性模板（前端按 parent_id 组装）。
func (s *Service) GetCategories(ctx context.Context, _ *product.Empty) (*product.CategoriesResp, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT c.id, c.name, c.tagline,
(SELECT COUNT(*) FROM spu p WHERE p.category_id=c.id AND p.status='on_sale'), c.parent_id, c.level, c.attribute_template
FROM category c ORDER BY c.level, c.sort`)
	if err != nil {
		return nil, fmt.Errorf("product: 查询类目: %w", err)
	}
	defer rows.Close()
	items := []*product.Category{}
	for rows.Next() {
		var c product.Category
		var parentID int64
		var level int32
		var template []byte
		if err := rows.Scan(&c.Id, &c.Name, &c.Tagline, &c.ProductCount, &parentID, &level, &template); err != nil {
			return nil, err
		}
		if template != nil {
			if err := json.Unmarshal(template, &c.Attributes); err != nil {
				return nil, fmt.Errorf("product: 解析类目属性模板: %w", err)
			}
		}
		if parentID > 0 {
			c.ParentId = &parentID
		}
		c.Level = &level
		items = append(items, &c)
	}
	return &product.CategoriesResp{Items: items}, rows.Err()
}

const cardSelect = `SELECT p.id, p.title, p.brand, p.subtitle, p.main_image, p.rating_avg, p.rating_count, p.sales_count, sh.name,
COALESCE(pr.price_cents, 0), COALESCE(pr.original_price_cents, 0)
FROM spu p JOIN shop sh ON sh.id=p.shop_id AND sh.status='active'
LEFT JOIN (
  SELECT spu_id, price_cents, original_price_cents FROM (
    SELECT spu_id, price_cents, original_price_cents,
      ROW_NUMBER() OVER (PARTITION BY spu_id ORDER BY price_cents, id) rn
    FROM sku WHERE status='active') x WHERE rn=1
) pr ON pr.spu_id=p.id
WHERE p.status='on_sale'`

type cardRow struct {
	id                                        int64
	title, brand, subtitle, image, salesLabel string
	shopName                                  string
	rating                                    float64
	reviewCount, salesCount                   int
	price, original                           int64
}

// scanCard 读取 cardSelect 的列；extra 接收查询在这些列之后追加的列。
func scanCard(rows *sql.Rows, extra ...any) (*product.ProductCard, error) {
	var c product.ProductCard
	var rating float64
	var sales int
	var original int64
	dest := append([]any{&c.Id, &c.Title, &c.Brand, &c.Subtitle, &c.Image, &rating, &c.ReviewCount, &sales, &c.ShopName, &c.PriceCents, &original}, extra...)
	if err := rows.Scan(dest...); err != nil {
		return nil, err
	}
	c.Rating = rating
	c.Image = imageURL(c.Image)
	c.SalesLabel = salesLabel(sales)
	c.Tags = []string{}
	if original > c.PriceCents {
		c.OriginalPriceCents = &original
	}
	return &c, nil
}

func orderBy(sortBy string) string {
	switch sortBy {
	case "sales":
		return " p.sales_count DESC, p.id"
	case "price_asc":
		return " pr.price_cents ASC, p.id"
	case "price_desc":
		return " pr.price_cents DESC, p.id"
	case "newest":
		return " p.created_at DESC, p.id"
	default:
		return " (p.rating_avg*1000 + LOG(p.sales_count+1)) DESC, p.id"
	}
}

// Search 关键词与筛选使用 MySQL；关键词匹配标题或品牌，规格化后按请求排序、分页。
// Search 关键词与筛选使用 MySQL；facet 基于只应用关键词的集合（类目全量，品牌叠加类目）。
func (s *Service) Search(ctx context.Context, req *product.SearchReq) (*product.SearchResp, error) {
	q := strings.TrimSpace(req.GetQ())
	if len([]rune(q)) > 100 {
		return nil, errs.New(http.StatusBadRequest, "QUERY_TOO_LONG", "搜索词不能超过 100 个字")
	}
	page, size := int(req.GetPage()), int(req.GetPageSize())
	if page < 1 {
		page = 1
	}
	if page > 50 {
		page = 50
	}
	if size < 1 {
		size = 24
	}
	if size > 48 {
		size = 48
	}
	// 只应用 q 的 base 条件，供 facets 使用。
	baseArgs := []any{}
	baseWhere := ""
	if q != "" {
		baseWhere = " AND (p.title LIKE ? OR p.brand LIKE ?)"
		baseArgs = append(baseArgs, "%"+q+"%", "%"+q+"%")
	}
	// 主查询条件：在 base 上叠加用户选的筛选项。
	where, args := baseWhere, append([]any{}, baseArgs...)
	if req.GetCategoryId() != 0 {
		where += " AND p.category_id=?"
		args = append(args, req.GetCategoryId())
	}
	if b := strings.TrimSpace(req.GetBrand()); b != "" {
		where += " AND p.brand=?"
		args = append(args, b)
	}
	if ids := req.GetBrandIds(); len(ids) > 0 {
		where += " AND p.brand IN (" + placeholders(len(ids)) + ")"
		for _, id := range ids {
			args = append(args, id)
		}
	}
	if req.IsSetPriceMinCents() {
		where += " AND pr.price_cents>=?"
		args = append(args, req.GetPriceMinCents())
	}
	if req.IsSetPriceMaxCents() {
		where += " AND pr.price_cents<?"
		args = append(args, req.GetPriceMaxCents())
	}
	if req.IsSetRatingMin() {
		where += " AND p.rating_avg>=?"
		args = append(args, req.GetRatingMin())
	}
	if req.GetInStock() {
		where += " AND EXISTS (SELECT 1 FROM sku s2 WHERE s2.spu_id=p.id AND s2.status='active' AND s2.available>0)"
	}
	if req.GetFreeShipping() {
		where += " AND pr.price_cents>=9900"
	}
	if kind := req.GetKind(); kind != "" {
		where += " AND p.source=?"
		args = append(args, kind)
	}
	base := cardSelect + where
	var total int32
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM (`+base+`) t`, args...).Scan(&total); err != nil {
		return nil, fmt.Errorf("product: 统计搜索: %w", err)
	}
	rows, err := s.db.QueryContext(ctx, base+" ORDER BY"+orderBy(req.GetSort())+" LIMIT ? OFFSET ?",
		append(append([]any{}, args...), size, (page-1)*size)...)
	if err != nil {
		return nil, fmt.Errorf("product: 搜索商品: %w", err)
	}
	defer rows.Close()
	items := []*product.ProductCard{}
	for rows.Next() {
		c, err := scanCard(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	resp := &product.SearchResp{Items: items, Total: total, Page: int32(page), PageSize: int32(size),
		Categories: []*product.Facet{}, Brands: []*product.Facet{}, PriceRanges: []*product.PriceRange{}}
	// 类目 facet：只基于关键词集合。
	catRows, err := s.db.QueryContext(ctx, `SELECT p.category_id, c.name, COUNT(*) FROM spu p
JOIN shop sh ON sh.id=p.shop_id AND sh.status='active' JOIN category c ON c.id=p.category_id
WHERE p.status='on_sale'`+baseWhere+` GROUP BY p.category_id ORDER BY COUNT(*) DESC`, baseArgs...)
	if err != nil {
		return nil, fmt.Errorf("product: 类目聚合: %w", err)
	}
	for catRows.Next() {
		var id int64
		var f product.Facet
		if err := catRows.Scan(&id, &f.Name, &f.Count); err != nil {
			catRows.Close()
			return nil, err
		}
		f.Id = strconv.FormatInt(id, 10)
		resp.Categories = append(resp.Categories, &f)
	}
	if err := catRows.Close(); err != nil {
		return nil, err
	}
	// 品牌 facet：关键词集合 + 选中的类目。
	brandWhere := baseWhere
	brandArgs := append([]any{}, baseArgs...)
	if req.GetCategoryId() != 0 {
		brandWhere += " AND p.category_id=?"
		brandArgs = append(brandArgs, req.GetCategoryId())
	}
	brandRows, err := s.db.QueryContext(ctx, `SELECT p.brand, COUNT(*) FROM spu p
JOIN shop sh ON sh.id=p.shop_id AND sh.status='active' WHERE p.status='on_sale'`+brandWhere+`
GROUP BY p.brand ORDER BY COUNT(*) DESC LIMIT 12`, brandArgs...)
	if err != nil {
		return nil, fmt.Errorf("product: 品牌聚合: %w", err)
	}
	for brandRows.Next() {
		f := &product.Facet{}
		if err := brandRows.Scan(&f.Name, &f.Count); err != nil {
			brandRows.Close()
			return nil, err
		}
		resp.Brands = append(resp.Brands, f)
	}
	if err := brandRows.Close(); err != nil {
		return nil, err
	}
	// 价格分面：基于关键词集合，四档按最低价统计。
	ranges := [][2]int64{{0, 9900}, {9900, 29900}, {29900, 59900}, {59900, 0}}
	for _, r := range ranges {
		pr := &product.PriceRange{MinCents: r[0]}
		if r[1] > 0 {
			pr.MaxCents = &r[1]
		}
		var n int32
		countSQL := `SELECT COUNT(*) FROM (SELECT MIN(sk.price_cents) price_cents FROM spu p
JOIN shop sh ON sh.id=p.shop_id AND sh.status='active' JOIN sku sk ON sk.spu_id=p.id AND sk.status='active'
WHERE p.status='on_sale'` + qOnly(q) + ` GROUP BY p.id) t WHERE t.price_cents>=?`
		ca := []any{}
		if q != "" {
			ca = append(ca, qPattern(q), qPattern(q))
		}
		ca = append(ca, r[0])
		if r[1] > 0 {
			countSQL += " AND t.price_cents<?"
			ca = append(ca, r[1])
		}
		if err := s.db.QueryRowContext(ctx, countSQL, ca...).Scan(&n); err != nil {
			return nil, fmt.Errorf("product: 价格分面: %w", err)
		}
		pr.Count = n
		resp.PriceRanges = append(resp.PriceRanges, pr)
	}
	return resp, nil
}

func qPattern(q string) string { return "%" + q + "%" }

func qOnly(q string) string {
	if q == "" {
		return ""
	}
	return " AND (p.title LIKE ? OR p.brand LIKE ?)"
}

func placeholders(n int) string {
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}

func (s *Service) GetProduct(ctx context.Context, req *product.GetReq) (*product.ProductDetail, error) {
	id := req.GetId()
	if id <= 0 {
		return nil, errs.NotFound
	}
	slot := s.detailSlots[uint64(id)%uint64(len(s.detailSlots))].Load()
	if slot == nil || slot.id != id || time.Now().After(slot.until) {
		excluded, err := s.excludedByPresence(ctx, id)
		if err != nil {
			return nil, err
		}
		if excluded {
			return nil, errs.NotFound
		}
	}
	detail, err := s.publicProduct(ctx, id)
	if err != nil {
		return nil, err
	}
	detail.Favorited, err = s.isFavorite(ctx, req.GetUserId(), id)
	if err != nil {
		return nil, err
	}
	return detail, nil
}

func (s *Service) publicProduct(ctx context.Context, id int64) (*product.ProductDetail, error) {
	var p product.ProductDetail
	var stamp, visibility, shopStatus string
	var categoryID, shopID int64
	var mainImage string
	var shopName, wordmark string
	var shopRating float64
	var followers, salesCount int
	err := s.db.QueryRowContext(ctx, `SELECT p.id, p.title, p.brand, p.subtitle, p.main_image, p.category_id,
p.rating_avg, p.rating_count, p.sales_count, sh.id, sh.name, sh.wordmark, sh.rating, sh.followers,
c.name, COALESCE(HEX(v.stamp),''), p.status, sh.status
FROM spu p JOIN shop sh ON sh.id=p.shop_id JOIN category c ON c.id=p.category_id
LEFT JOIN product_detail_revision v ON v.spu_id=p.id
WHERE p.id=?`, id).Scan(
		&p.Id, &p.Title, &p.Brand, &p.Subtitle, &mainImage, &categoryID,
		&p.Rating, &p.ReviewCount, &salesCount, &shopID, &shopName, &wordmark, &shopRating, &followers, &p.CategoryName, &stamp, &visibility, &shopStatus)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errs.NotFound
	}
	if err != nil {
		return nil, fmt.Errorf("product: 查询商品: %w", err)
	}
	if visibility != "on_sale" || shopStatus != "active" {
		return nil, errs.NotFound
	}
	p.CategoryId = categoryID
	p.SalesLabel = salesLabel(salesCount)
	p.Shop = &product.ShopBrief{Id: shopID, Name: shopName, Wordmark: wordmark, Rating: shopRating, Followers: int32(followers)}
	body, err := s.cachedBody(ctx, id, stamp)
	if err != nil {
		return nil, err
	}
	p.Images = body.Images
	if len(p.Images) == 0 {
		p.Images = []string{imageURL(mainImage)}
	}
	p.Description, p.Highlights, p.Attributes, p.SpecDims, p.Skus = body.Description, body.Highlights, body.Attributes, body.SpecDims, body.Skus
	p.DataNotice = "演示数据：价格、库存与评价仅供展示"
	return &p, nil
}

func (s *Service) loadBody(ctx context.Context, id int64) (*detailBody, error) {
	p := detailBody{}
	var images, highlights, attributes, specDims, description []byte
	err := s.db.QueryRowContext(ctx, `SELECT images, description, highlights, attributes, spec_dims FROM spu_detail WHERE spu_id=?`, id).
		Scan(&images, &description, &highlights, &attributes, &specDims)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("product: 查询商品详情: %w", err)
	}
	if err == nil {
		p.Description = string(description)
		if err := json.Unmarshal(images, &p.Images); err != nil {
			return nil, fmt.Errorf("product: 解析图片: %w", err)
		}
		for i, v := range p.Images {
			p.Images[i] = imageURL(v)
		}
		if err := json.Unmarshal(highlights, &p.Highlights); err != nil {
			return nil, fmt.Errorf("product: 解析亮点: %w", err)
		}
		if err := json.Unmarshal(attributes, &p.Attributes); err != nil {
			return nil, fmt.Errorf("product: 解析属性: %w", err)
		}
		if err := json.Unmarshal(specDims, &p.SpecDims); err != nil {
			return nil, fmt.Errorf("product: 解析规格维度: %w", err)
		}
	}
	if p.Highlights == nil {
		p.Highlights = []*product.Highlight{}
	}
	if p.Attributes == nil {
		p.Attributes = []*product.Attr{}
	}
	if p.SpecDims == nil {
		p.SpecDims = []*product.SpecDim{}
	}
	skus, err := s.listSkus(ctx, id)
	if err != nil {
		return nil, err
	}
	p.Skus = skus
	return &p, nil
}

func (s *Service) listSkus(ctx context.Context, spuID int64) ([]*product.Sku, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, spec, price_cents, original_price_cents, available FROM sku WHERE spu_id=? AND status='active' ORDER BY id`, spuID)
	if err != nil {
		return nil, fmt.Errorf("product: 查询规格: %w", err)
	}
	defer rows.Close()
	out := []*product.Sku{}
	for rows.Next() {
		var sk product.Sku
		var spec []byte
		var original int64
		var available int
		if err := rows.Scan(&sk.Id, &spec, &sk.PriceCents, &original, &available); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(spec, &sk.Spec); err != nil {
			return nil, fmt.Errorf("product: 解析规格: %w", err)
		}
		if original > sk.PriceCents {
			sk.OriginalPriceCents = &original
		}
		switch {
		case available <= 0:
			sk.StockState = "out"
		case available <= 10:
			sk.StockState = "low"
			hint := fmt.Sprintf("仅剩 %d 件", available)
			sk.StockHint = &hint
			sk.StockState = "low"
		default:
			sk.StockState = "in_stock"
		}
		limit := available
		if limit < 1 {
			limit = 1
		}
		if limit > 10 {
			limit = 10
		}
		sk.PurchaseLimit = int32(limit)
		out = append(out, &sk)
	}
	return out, rows.Err()
}

func (s *Service) isFavorite(ctx context.Context, userID, spuID int64) (bool, error) {
	if userID == 0 {
		return false, nil
	}
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM favorite WHERE user_id=? AND spu_id=?`, userID, spuID).Scan(&n); err != nil {
		return false, fmt.Errorf("product: 查询收藏: %w", err)
	}
	return n > 0, nil
}

// reviewPageSize 是评价列表每页条数。
const reviewPageSize = 20

const visibleReview = "r.status='visible' AND (r.order_item_id IS NULL OR r.reviewer_id IS NOT NULL)"

func (s *Service) ListReviews(ctx context.Context, req *product.ListReviewsReq) (*product.ListReviewsResp, error) {
	where := " WHERE r.spu_id=? AND " + visibleReview
	args := []any{req.GetId()}
	switch req.GetFilter() {
	case "with_images":
		where += " AND JSON_LENGTH(r.images)>0"
	case "positive":
		where += " AND r.rating>=4"
	case "negative":
		where += " AND r.rating<=2"
	}
	// 游标 = 上一条的 (created_at,id)，按时间倒序向后翻。
	if cur := req.GetCursor(); cur != "" {
		parts := strings.Split(cur, ":")
		if len(parts) != 2 {
			return nil, errs.Invalid("游标不合法")
		}
		at, err := strconv.ParseInt(parts[0], 10, 64)
		if err != nil {
			return nil, errs.Invalid("游标不合法")
		}
		id, err := strconv.ParseInt(parts[1], 10, 64)
		if err != nil {
			return nil, errs.Invalid("游标不合法")
		}
		where += " AND (r.created_at < ? OR (r.created_at = ? AND r.id < ?))"
		args = append(args, time.UnixMilli(at).UTC(), time.UnixMilli(at).UTC(), id)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT r.id, r.rating, r.content, r.images, r.anonymous, r.created_at, r.reply,
COALESCE(sk.spec,'{}')
FROM review r LEFT JOIN sku sk ON sk.id=r.sku_id`+where+` ORDER BY r.created_at DESC, r.id DESC LIMIT `+strconv.Itoa(reviewPageSize+1), args...)
	if err != nil {
		return nil, fmt.Errorf("product: 评价列表: %w", err)
	}
	defer rows.Close()
	items := []*product.Review{}
	createdMs := []int64{} // 与 items 对应，用于生成下一页游标
	for rows.Next() {
		var r product.Review
		var created time.Time
		var images []byte
		var spec []byte
		var anonymous int
		var reply string
		if err := rows.Scan(&r.Id, &r.Rating, &r.Content, &images, &anonymous, &created, &reply, &spec); err != nil {
			return nil, err
		}
		r.Author = "匿名用户"
		if anonymous == 0 {
			r.Author = "买家"
		}
		var specMap map[string]string
		if err := json.Unmarshal(spec, &specMap); err != nil {
			return nil, fmt.Errorf("product: 解析评价规格: %w", err)
		}
		vals := make([]string, 0, len(specMap))
		for _, v := range specMap {
			vals = append(vals, v)
		}
		r.Spec = strings.Join(vals, " · ")
		if err := json.Unmarshal(images, &r.Images); err != nil {
			return nil, fmt.Errorf("product: 解析评价图片: %w", err)
		}
		r.CreatedAt = created.UTC().Format("2006-01-02T15:04:05.000Z07:00")
		if reply != "" {
			r.Reply = &reply
		}
		items = append(items, &r)
		createdMs = append(createdMs, created.UnixMilli())
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// 多取的一条只用来判断是否还有下一页。
	hasMore := len(items) > reviewPageSize
	var nextCursor *string
	if hasMore {
		items = items[:reviewPageSize]
		cursor := strconv.FormatInt(createdMs[reviewPageSize-1], 10) + ":" + strconv.FormatInt(items[reviewPageSize-1].Id, 10)
		nextCursor = &cursor
	}
	var avg sql.NullFloat64
	var count int32
	stars := &product.StarCounts{}
	sum := int32(0)
	starRows, err := s.db.QueryContext(ctx, `SELECT r.rating, COUNT(*) FROM review r
WHERE r.spu_id=? AND `+visibleReview+` GROUP BY r.rating`, req.GetId())
	if err != nil {
		return nil, fmt.Errorf("product: 评价摘要: %w", err)
	}
	defer starRows.Close()
	for starRows.Next() {
		var rating, n int32
		if err := starRows.Scan(&rating, &n); err != nil {
			return nil, err
		}
		count += n
		sum += rating * n
		switch rating {
		case 1:
			stars.One = n
		case 2:
			stars.Two = n
		case 3:
			stars.Three = n
		case 4:
			stars.Four = n
		case 5:
			stars.Five = n
		}
	}
	if err := starRows.Err(); err != nil {
		return nil, err
	}
	if count > 0 {
		avg.Float64 = float64(sum) / float64(count)
		avg.Valid = true
	}
	resp := &product.ListReviewsResp{Items: items, Average: avg.Float64, Count: count, StarCounts: stars, NextCursor: nextCursor, HasMore: &hasMore}
	return resp, nil
}

func (s *Service) CompareProducts(ctx context.Context, req *product.CompareReq) (*product.CompareResp, error) {
	seen := map[int64]bool{}
	ids := []int64{}
	for _, id := range req.GetSpuIds() {
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	if len(ids) < 2 || len(ids) > 4 {
		return nil, errs.Invalid("请选择 2 到 4 个商品对比")
	}
	out := &product.CompareResp{Products: []*product.ProductCard{}, Rows: []*product.CompareRow{}}
	attrMaps := make([]map[string]string, len(ids))
	attrNames := []string{}
	attrSeen := map[string]bool{}
	for i, id := range ids {
		c, err := s.productCard(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, errs.NotFound
		}
		if err != nil {
			return nil, err
		}
		out.Products = append(out.Products, c)
		attrMaps[i] = map[string]string{}
		var raw []byte
		if err := s.db.QueryRowContext(ctx, `SELECT attributes FROM spu_detail WHERE spu_id=?`, id).Scan(&raw); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("product: 对比属性: %w", err)
		} else if err == nil {
			var list []*product.Attr
			if err := json.Unmarshal(raw, &list); err != nil {
				return nil, fmt.Errorf("product: 解析对比属性: %w", err)
			}
			for _, a := range list {
				attrMaps[i][a.Name] = a.Value
				if !attrSeen[a.Name] {
					attrSeen[a.Name] = true
					attrNames = append(attrNames, a.Name)
				}
			}
		}
	}
	price, rating, brand, shop, sales, reviewCount := []string{}, []string{}, []string{}, []string{}, []string{}, []string{}
	for _, c := range out.Products {
		price = append(price, strconv.FormatInt(c.GetPriceCents(), 10))
		rating = append(rating, strconv.FormatFloat(c.GetRating(), 'f', 1, 64))
		brand = append(brand, c.GetBrand())
		shop = append(shop, c.GetShopName())
		sales = append(sales, c.GetSalesLabel())
		reviewCount = append(reviewCount, strconv.Itoa(int(c.GetReviewCount())))
	}
	addRow := func(name string, vals []string) {
		out.Rows = append(out.Rows, &product.CompareRow{Name: name, Values: vals, Different: distinct(vals)})
	}
	addRow("最低价", price)
	addRow("评分", rating)
	addRow("品牌", brand)
	addRow("店铺", shop)
	addRow("销量", sales)
	addRow("评价数", reviewCount)
	for _, name := range attrNames {
		vals := make([]string, len(ids))
		for i, m := range attrMaps {
			vals[i] = m[name]
		}
		addRow(name, vals)
	}
	return out, nil
}

// GetProductCards 收藏、足迹列表用：按编号批量取卡片，不过滤上下架与店铺状态，由 available 标明当前能否购买；
// 价格取启用规格的最低价，不存在的编号不返回。
func (s *Service) GetProductCards(ctx context.Context, req *product.GetProductCardsReq) (*product.ProductCardsResp, error) {
	ids := req.GetSpuIds()
	if len(ids) == 0 || len(ids) > 100 {
		return nil, errs.InvalidField("spu_ids", "商品数须在 1–100")
	}
	args := make([]any, 0, 2*len(ids))
	for range 2 {
		for _, id := range ids {
			args = append(args, id)
		}
	}
	in := placeholders(len(ids))
	rows, err := s.db.QueryContext(ctx, `SELECT p.id, p.title, p.brand, p.subtitle, p.main_image, p.rating_avg, p.rating_count, p.sales_count, sh.name,
COALESCE(pr.price_cents, 0), COALESCE(pr.original_price_cents, 0), p.status='on_sale' AND sh.status='active'
FROM spu p JOIN shop sh ON sh.id=p.shop_id
LEFT JOIN (
  SELECT spu_id, price_cents, original_price_cents FROM (
    SELECT spu_id, price_cents, original_price_cents,
      ROW_NUMBER() OVER (PARTITION BY spu_id ORDER BY price_cents, id) rn
    FROM sku WHERE status='active' AND spu_id IN (`+in+`)) x WHERE rn=1
) pr ON pr.spu_id=p.id
WHERE p.id IN (`+in+`)`, args...)
	if err != nil {
		return nil, fmt.Errorf("product: 批量查询商品卡片: %w", err)
	}
	defer rows.Close()
	out := &product.ProductCardsResp{Items: []*product.ProductCardState{}}
	for rows.Next() {
		var available bool
		card, err := scanCard(rows, &available)
		if err != nil {
			return nil, err
		}
		out.Items = append(out.Items, &product.ProductCardState{Card: card, Available: available})
	}
	return out, rows.Err()
}

func (s *Service) productCard(ctx context.Context, id int64) (*product.ProductCard, error) {
	rows, err := s.db.QueryContext(ctx, cardSelect+` AND p.id=?`, id)
	if err != nil {
		return nil, fmt.Errorf("product: 查询商品: %w", err)
	}
	defer rows.Close()
	if !rows.Next() {
		return nil, sql.ErrNoRows
	}
	return scanCard(rows)
}

func distinct(vals []string) bool {
	for _, v := range vals[1:] {
		if v != vals[0] {
			return true
		}
	}
	return false
}

func (s *Service) GetShop(ctx context.Context, req *product.GetReq) (*product.Shop, error) {
	var sh product.Shop
	var opened time.Time
	err := s.db.QueryRowContext(ctx, `SELECT sh.id, sh.name, sh.wordmark, sh.rating, sh.followers, sh.intro,
(SELECT COUNT(*) FROM spu p WHERE p.shop_id=sh.id AND p.status='on_sale'), sh.opened_at
FROM shop sh WHERE sh.id=? AND sh.status='active'`, req.GetId()).Scan(&sh.Id, &sh.Name, &sh.Wordmark, &sh.Rating, &sh.Followers,
		&sh.Intro, &sh.ProductCount, &opened)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errs.NotFound
	}
	if err != nil {
		return nil, fmt.Errorf("product: 查询店铺: %w", err)
	}
	sh.OpenedAt = opened.UTC().Format(time.RFC3339Nano)
	sh.Followed = false
	return &sh, nil
}

func (s *Service) ListShopProducts(ctx context.Context, req *product.ListShopProductsReq) (*product.ProductListResp, error) {
	page, size := int(req.GetPage()), int(req.GetPageSize())
	if page < 1 {
		page = 1
	}
	if size < 1 || size > 48 {
		size = 24
	}
	var total int32
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM spu WHERE shop_id=? AND status='on_sale'`, req.GetShopId()).Scan(&total); err != nil {
		return nil, fmt.Errorf("product: 统计店铺商品: %w", err)
	}
	rows, err := s.db.QueryContext(ctx, cardSelect+` AND p.shop_id=? ORDER BY p.sales_count DESC LIMIT ? OFFSET ?`,
		req.GetShopId(), size, (page-1)*size)
	if err != nil {
		return nil, fmt.Errorf("product: 店铺商品: %w", err)
	}
	defer rows.Close()
	items := []*product.ProductCard{}
	for rows.Next() {
		c, err := scanCard(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, c)
	}
	return &product.ProductListResp{Items: items, Total: total}, rows.Err()
}
