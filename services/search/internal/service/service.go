package service

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/Zesadv7/voyacart-agent/api/gen/product"
	"github.com/Zesadv7/voyacart-agent/api/gen/product/productindexservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/product/productservice"
	search "github.com/Zesadv7/voyacart-agent/api/gen/search"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/redis/go-redis/v9"
	"golang.org/x/sync/singleflight"
)

type Service struct {
	inferenceID string
	dimensions  int
	endpoint    string
	apiKey      string
	http        *http.Client
	index       productindexservice.Client
	products    productservice.Client
	redis       redis.UniversalClient
	prefix      string
	log         *slog.Logger
	// 仅由 search.catalog 的领导任务访问；领导期改变时生成新的物理索引。
	leadership    context.Context
	catalogIndex  string
	catalogWriter string
	catalogCursor int64
	catalogEpoch  string
	catalogTarget int64
	SyncTimeout   time.Duration
	syncFailure   atomic.Pointer[catalogSyncFailure]
	indexReads    singleflight.Group
}

func New(endpoint, apiKey, prefix string, httpClient *http.Client, index productindexservice.Client, products productservice.Client, rdb redis.UniversalClient, log *slog.Logger) *Service {
	return &Service{endpoint: strings.TrimRight(endpoint, "/"), apiKey: apiKey, http: httpClient, index: index, products: products, redis: rdb, prefix: prefix, log: log, SyncTimeout: 5 * time.Minute}
}

type hit struct {
	ID int64 `json:"id"`
}

type buckets struct {
	Buckets []struct {
		Key     int64  `json:"key"`
		KeyText string `json:"key_as_string"`
		Count   int32  `json:"doc_count"`
		Names   struct {
			Buckets []struct {
				Key string `json:"key"`
			} `json:"buckets"`
		} `json:"names"`
	} `json:"buckets"`
}

type result struct {
	TimedOut bool `json:"timed_out"`
	Shards   struct {
		Failed int `json:"failed"`
	} `json:"_shards"`
	Hits struct {
		Total struct {
			Value int32 `json:"value"`
		} `json:"total"`
		Hits []struct {
			Source hit `json:"_source"`
		} `json:"hits"`
	} `json:"hits"`
	Aggregations struct {
		VectorScope struct {
			Count int64 `json:"doc_count"`
		} `json:"vector_scope"`
		Categories buckets `json:"categories"`
		BrandScope struct {
			Brands struct {
				Buckets []struct {
					Key   string `json:"key"`
					Count int32  `json:"doc_count"`
				} `json:"buckets"`
			} `json:"brands"`
		} `json:"brand_scope"`
		Prices struct {
			Buckets []struct {
				Count int32 `json:"doc_count"`
			} `json:"buckets"`
		} `json:"prices"`
	} `json:"aggregations"`
}

func checkedQuery(q string) (string, error) {
	q = strings.TrimSpace(q)
	if utf8.RuneCountInString(q) > 100 {
		return "", errs.New(http.StatusBadRequest, "QUERY_TOO_LONG", "搜索词不能超过 100 个字")
	}
	return q, nil
}

func term(field string, value any) object {
	return object{"term": object{field: value}}
}

func priceRange(field, bound string, value int64) object {
	return object{"range": object{field: object{bound: value}}}
}

var priceBands = [][2]int64{{0, 9900}, {9900, 29900}, {29900, 59900}, {59900, 0}}

func searchBody(req *product.SearchReq, q string, page, size int32) (object, error) {
	query := object{"match_all": object{}}
	if q != "" {
		query = object{"multi_match": object{
			"query": q, "fields": []string{"title^5", "brand.text^3", "subtitle^2", "category_name.text", "category_path", "attributes.text"},
			"type": "cross_fields", "operator": "and",
		}}
	}
	filter := []object{}
	category := object{"match_all": object{}}
	if req.GetCategoryId() > 0 {
		category = term("category_id", req.GetCategoryId())
		filter = append(filter, category)
	}
	if b := strings.TrimSpace(req.GetBrand()); b != "" {
		filter = append(filter, term("brand", b))
	}
	if brands := req.GetBrandIds(); len(brands) > 0 {
		if len(brands) > 20 {
			return nil, errs.InvalidField("brand_ids", "最多筛选 20 个品牌")
		}
		filter = append(filter, object{"terms": object{"brand": brands}})
	}
	if req.IsSetPriceMinCents() {
		if req.GetPriceMinCents() < 0 {
			return nil, errs.InvalidField("price_min_cents", "价格不能为负数")
		}
		filter = append(filter, priceRange("price_cents", "gte", req.GetPriceMinCents()))
	}
	if req.IsSetPriceMaxCents() {
		if req.GetPriceMaxCents() <= req.GetPriceMinCents() {
			return nil, errs.InvalidField("price_max_cents", "最高价须高于最低价")
		}
		filter = append(filter, priceRange("price_cents", "lt", req.GetPriceMaxCents()))
	}
	if req.IsSetRatingMin() {
		r := req.GetRatingMin()
		if !(r >= 0 && r <= 5) {
			return nil, errs.InvalidField("rating_min", "评分须在 0–5 之间")
		}
		filter = append(filter, object{"range": object{"rating": object{"gte": r}}})
	}
	if req.GetInStock() {
		filter = append(filter, term("in_stock", true))
	}
	if req.GetFreeShipping() {
		filter = append(filter, priceRange("price_cents", "gte", 9900))
	}
	if kind := req.GetKind(); kind != "" {
		filter = append(filter, term("kind", kind))
	}
	if attrs := strings.TrimSpace(req.GetAttrs()); attrs != "" {
		values := strings.Split(attrs, ",")
		if len(values) > 12 {
			return nil, errs.InvalidField("attrs", "最多筛选 12 个属性")
		}
		for _, value := range values {
			name, value, ok := strings.Cut(value, ":")
			name, value = strings.TrimSpace(name), strings.TrimSpace(value)
			if !ok || name == "" || value == "" || utf8.RuneCountInString(name+value) > 200 {
				return nil, errs.InvalidField("attrs", "属性格式为 名称:值")
			}
			filter = append(filter, term("attributes", name+":"+value))
		}
	}

	sort := []object{{"_score": "desc"}, {"sales": "desc"}, {"rating": "desc"}, {"id": "asc"}}
	switch req.GetSort() {
	case "sales":
		sort = []object{{"sales": "desc"}, {"id": "asc"}}
	case "price_asc":
		sort = []object{{"price_cents": "asc"}, {"id": "asc"}}
	case "price_desc":
		sort = []object{{"price_cents": "desc"}, {"id": "asc"}}
	case "newest":
		sort = []object{{"created_at_ms": "desc"}, {"id": "asc"}}
	}
	ranges := make([]object, 0, len(priceBands))
	for _, band := range priceBands {
		r := object{"from": band[0]}
		if band[1] != 0 {
			r["to"] = band[1]
		}
		ranges = append(ranges, r)
	}
	return object{
		"query": query, "post_filter": object{"bool": object{"filter": filter}},
		"from": (page - 1) * size, "size": size, "_source": []string{"id"}, "sort": sort,
		"track_total_hits": true, "timeout": "800ms",
		"aggs": object{
			"categories":  object{"terms": object{"field": "category_id", "size": 100}, "aggs": object{"names": object{"terms": object{"field": "category_name", "size": 1}}}},
			"brand_scope": object{"filter": category, "aggs": object{"brands": object{"terms": object{"field": "brand", "size": 12}}}},
			"prices":      object{"range": object{"field": "price_cents", "ranges": ranges}},
		},
	}, nil
}

func (s *Service) execute(ctx context.Context, body object) (result, []*product.ProductCard, error) {
	var res result
	payload, err := json.Marshal(body)
	if err != nil {
		return res, nil, err
	}
	// 仅共享相同查询的在途索引结果。每个调用仍独立回查商品主库、过滤上下架并统计热度。
	pending := s.indexReads.DoChan(string(payload), func() (any, error) {
		work, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2500*time.Millisecond)
		defer cancel()
		var indexResult result
		err := s.elastic(work, http.MethodPost, "/"+catalogAlias+"/_search", "application/json", payload, &indexResult)
		return indexResult, err
	})
	select {
	case <-ctx.Done():
		return res, nil, ctx.Err()
	case shared := <-pending:
		if shared.Err != nil {
			s.log.Warn("商品索引查询失败", "err", shared.Err)
			return res, nil, errs.New(http.StatusServiceUnavailable, "SEARCH_UNAVAILABLE", "商品搜索暂不可用")
		}
		res = shared.Val.(result)
	}
	if res.TimedOut || res.Shards.Failed != 0 {
		s.log.Warn("商品索引只返回部分结果", "timeout", res.TimedOut, "failed_shards", res.Shards.Failed)
		return res, nil, errs.New(http.StatusServiceUnavailable, "SEARCH_UNAVAILABLE", "商品搜索暂不可用")
	}
	items := make([]*product.ProductCard, 0, len(res.Hits.Hits))
	if len(res.Hits.Hits) == 0 {
		return res, items, nil
	}
	ids := make([]int64, 0, len(res.Hits.Hits))
	for _, hit := range res.Hits.Hits {
		ids = append(ids, hit.Source.ID)
	}
	// 商品库为上下架、店铺冻结与展示价格的权威来源，索引过期不能直接暴露已下架商品。
	fresh, err := s.products.GetProductCards(ctx, &product.GetProductCardsReq{SpuIds: ids})
	if err != nil {
		return res, nil, err
	}
	visible := make(map[int64]*product.ProductCard, len(fresh.Items))
	for _, state := range fresh.Items {
		if state.Available {
			visible[state.Card.Id] = state.Card
		}
	}
	for _, id := range ids {
		if card := visible[id]; card != nil {
			items = append(items, card)
		}
	}
	return res, items, nil
}

func (s *Service) Search(ctx context.Context, req *product.SearchReq) (*product.SearchResp, error) {
	q, err := checkedQuery(req.GetQ())
	if err != nil {
		return nil, err
	}
	page, size := min(50, max(1, req.GetPage())), min(48, req.GetPageSize())
	if size < 1 {
		size = 24
	}
	body, err := searchBody(req, q, page, size)
	if err != nil {
		return nil, err
	}
	eligible := utf8.RuneCountInString(q) >= 4 && (req.GetSort() == "" || req.GetSort() == "relevance")
	chosen, hybrid := body, false
	if eligible && s.inferenceID != "" {
		chosen, hybrid = s.hybrid(ctx, body, q)
	}
	res, items, err := s.execute(ctx, chosen)
	if hybrid && err != nil && ctx.Err() == nil {
		if e, ok := errs.As(err); ok && e.Code == "SEARCH_UNAVAILABLE" {
			hybrid = false
			res, items, err = s.execute(ctx, body)
		}
	}
	if err != nil {
		return nil, err
	}
	out := &product.SearchResp{Items: make([]*product.ProductCard, 0, len(items)), Total: res.Hits.Total.Value,
		Page: page, PageSize: size, Categories: []*product.Facet{}, Brands: []*product.Facet{}, PriceRanges: []*product.PriceRange{}}
	if eligible && (!hybrid || res.Aggregations.VectorScope.Count == 0) {
		out.Degraded = []string{"semantic"}
	}
	for _, item := range items {
		if req.IsSetPriceMinCents() && item.PriceCents < req.GetPriceMinCents() ||
			req.IsSetPriceMaxCents() && item.PriceCents >= req.GetPriceMaxCents() ||
			req.GetFreeShipping() && item.PriceCents < 9900 || req.IsSetRatingMin() && item.Rating < req.GetRatingMin() {
			continue
		}
		out.Items = append(out.Items, item)
	}
	for _, category := range res.Aggregations.Categories.Buckets {
		if len(category.Names.Buckets) > 0 {
			out.Categories = append(out.Categories, &product.Facet{Id: strconv.FormatInt(category.Key, 10), Name: category.Names.Buckets[0].Key, Count: category.Count})
		}
	}
	for _, brand := range res.Aggregations.BrandScope.Brands.Buckets {
		if brand.Key != "" {
			out.Brands = append(out.Brands, &product.Facet{Name: brand.Key, Count: brand.Count})
		}
	}
	for i, band := range priceBands {
		r := &product.PriceRange{MinCents: band[0]}
		if band[1] != 0 {
			r.MaxCents = new(band[1])
		}
		if i < len(res.Aggregations.Prices.Buckets) {
			r.Count = res.Aggregations.Prices.Buckets[i].Count
		}
		out.PriceRanges = append(out.PriceRanges, r)
	}
	if q != "" && page == 1 && len(out.Items) > 0 {
		// 仅存商品 ID，展示热搜时重新确认商品可见。
		term := strconv.FormatInt(out.Items[0].Id, 10)
		if err := s.count(ctx, term); err != nil {
			s.log.Warn("搜索热度写入失败", "err", err)
		}
	}
	return out, nil
}

func (s *Service) Suggest(ctx context.Context, req *search.SuggestReq) (*search.Terms, error) {
	q, err := checkedQuery(req.GetQ())
	if err != nil {
		return nil, err
	}
	out := &search.Terms{Items: []string{}}
	if q == "" {
		return out, nil
	}
	_, cards, err := s.execute(ctx, object{
		"query":   object{"multi_match": object{"query": q, "type": "bool_prefix", "fields": []string{"title.prefix", "title.prefix._2gram", "title.prefix._3gram"}, "operator": "and"}},
		"_source": []string{"id"}, "size": 10, "timeout": "500ms",
	})
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for _, c := range cards {
		if !seen[c.Title] {
			out.Items = append(out.Items, c.Title)
			seen[c.Title] = true
		}
		if len(out.Items) == 5 {
			break
		}
	}
	return out, nil
}

func (s *Service) hotKey(hour time.Time) string {
	return s.prefix + "{search:hot-id}:" + hour.UTC().Format("2006010215")
}

func (s *Service) count(ctx context.Context, term string) error {
	key := s.hotKey(time.Now())
	_, err := s.redis.TxPipelined(ctx, func(p redis.Pipeliner) error {
		p.ZIncrBy(ctx, key, 1, term)
		p.Expire(ctx, key, 25*time.Hour)
		return nil
	})
	return err
}

func (s *Service) Hot(ctx context.Context, _ *search.Empty) (*search.Terms, error) {
	current := time.Now()
	keys, weights := make([]string, 24), make([]float64, 24)
	for i := range keys {
		keys[i] = s.hotKey(current.Add(-time.Duration(i) * time.Hour))
		weights[i] = float64(24 - i)
	}
	terms, err := s.redis.ZUnionWithScores(ctx, redis.ZStore{Keys: keys, Weights: weights}).Result()
	if err != nil {
		return nil, fmt.Errorf("search: 热搜聚合: %w", err)
	}
	ids := make([]int64, 0, min(100, len(terms)))
	for i := len(terms) - 1; i >= 0 && len(ids) < 100; i-- {
		id, err := strconv.ParseInt(terms[i].Member.(string), 10, 64)
		if err != nil {
			return nil, fmt.Errorf("search: 热搜缓存商品 ID 格式损坏: %w", err)
		}
		ids = append(ids, id)
	}
	top := make([]string, 0, 8)
	if len(ids) > 0 {
		cards, err := s.products.GetProductCards(ctx, &product.GetProductCardsReq{SpuIds: ids})
		if err != nil {
			return nil, err
		}
		visible := map[int64]string{}
		for _, state := range cards.Items {
			if state.Available {
				visible[state.Card.Id] = state.Card.Title
			}
		}
		seen := map[string]bool{}
		for _, id := range ids {
			if title := visible[id]; title != "" && !seen[title] {
				top = append(top, title)
				seen[title] = true
				if len(top) == 8 {
					break
				}
			}
		}
	}
	return &search.Terms{Items: top}, nil
}
