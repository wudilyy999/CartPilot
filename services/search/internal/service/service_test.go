package service

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cloudwego/kitex/client/callopt"

	"github.com/Zesadv7/voyacart-agent/api/gen/product"
	"github.com/Zesadv7/voyacart-agent/api/gen/product/productindexservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/product/productservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/search"
)

type indexFixture struct{ productindexservice.Client }

func (indexFixture) ListSearchDocuments(_ context.Context, req *product.SearchDocumentsReq, _ ...callopt.Option) (*product.SearchDocuments, error) {
	page := &product.SearchDocuments{}
	if req.AfterId == 0 {
		page.Items = []*product.SearchDocument{{Id: 9007199254740993, Title: "折叠露营灯", Attributes: []*product.Attr{{Name: "颜色", Value: "黑色"}}}}
	}
	return page, nil
}

func (indexFixture) GetSearchWatermark(context.Context, *product.Empty, ...callopt.Option) (*product.SearchWatermark, error) {
	return &product.SearchWatermark{}, nil
}

type cardsFixture struct{ productservice.Client }

func (cardsFixture) GetProductCards(_ context.Context, req *product.GetProductCardsReq, _ ...callopt.Option) (*product.ProductCardsResp, error) {
	cards := make([]*product.ProductCardState, 0, len(req.SpuIds))
	for _, id := range req.SpuIds {
		cards = append(cards, &product.ProductCardState{
			Card: &product.ProductCard{Id: id, Title: "折叠露营灯", PriceCents: 19900}, Available: id == 9007199254740993,
		})
	}
	return &product.ProductCardsResp{Items: cards}, nil
}

func TestRebuildPublishesOnlyAfterCompleteBulkAndRefresh(t *testing.T) {
	for _, partial := range []bool{false, true} {
		t.Run(map[bool]string{false: "complete", true: "partial"}[partial], func(t *testing.T) {
			var sequence []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodGet:
					if strings.HasSuffix(r.URL.Path, "*/_alias") {
						sequence = append(sequence, "inventory")
						_, _ = io.WriteString(w, `{}`)
						return
					}
					sequence = append(sequence, "lookup")
					_, _ = io.WriteString(w, `{"vc-products-00000000-0000-4000-8000-000000000001":{}}`)
				case r.Method == http.MethodPut:
					sequence = append(sequence, "create")
					_, _ = io.WriteString(w, `{"acknowledged":true}`)
				case strings.HasSuffix(r.URL.Path, "/_bulk"):
					sequence = append(sequence, "bulk")
					body, err := io.ReadAll(r.Body)
					if err != nil || !strings.Contains(string(body), `"_id":"9007199254740993"`) || !strings.Contains(string(body), "颜色:黑色") {
						t.Errorf("索引格式异常 %q %v", body, err)
					}
					status := 201
					if partial {
						status = 429
					}
					_ = json.NewEncoder(w).Encode(object{"items": []object{{"index": object{"status": status, "_id": "9007199254740993"}}}})
				case strings.HasSuffix(r.URL.Path, "/_refresh"):
					sequence = append(sequence, "refresh")
					_, _ = io.WriteString(w, `{}`)
				case r.URL.Path == "/_aliases":
					sequence = append(sequence, "alias")
					_, _ = io.WriteString(w, `{"acknowledged":true}`)
				case r.Method == http.MethodDelete:
					sequence = append(sequence, "cleanup")
					_, _ = io.WriteString(w, `{}`)
				default:
					t.Errorf("非预期请求 %s %s", r.Method, r.URL.Path)
					w.WriteHeader(500)
				}
			}))
			defer server.Close()
			svc := New(server.URL, "", "vc:", server.Client(), indexFixture{}, cardsFixture{}, nil, slog.New(slog.DiscardHandler))
			err := svc.Rebuild(t.Context())
			if partial && (err == nil || strings.Join(sequence, ",") != "lookup,create,bulk,cleanup") {
				t.Fatalf("部分写失败应清理候选索引 %v %v", sequence, err)
			}
			if !partial && (err != nil || strings.Join(sequence, ",") != "lookup,create,bulk,refresh,inventory,alias,cleanup") {
				t.Fatalf("先刷新再发布 %v %v", sequence, err)
			}
		})
	}
}

func TestSearchFiltersRetiredProductsAndPreservesPriceFacets(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body object
		if r.URL.Path != "/vc-products/_search" || json.NewDecoder(r.Body).Decode(&body) != nil || body["query"] == nil {
			t.Error("未通过公开目录索引查询")
		}
		_, _ = io.WriteString(w, `{
		  "hits":{"total":{"value":2},"hits":[{"_source":{"id":9007199254740992}},{"_source":{"id":9007199254740993}}]},
		  "aggregations":{"prices":{"buckets":[{"key":"0.0-9900.0","doc_count":1},{"key":"9900.0-29900.0","doc_count":1}]}}
		}`)
	}))
	defer server.Close()
	svc := New(server.URL, "", "vc:", server.Client(), indexFixture{}, cardsFixture{}, nil, slog.New(slog.DiscardHandler))
	res, err := svc.Search(t.Context(), &product.SearchReq{Attrs: new("颜色:黑色")})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != 1 || res.Items[0].Id != 9007199254740993 || len(res.PriceRanges) != 4 || res.PriceRanges[1].Count != 1 {
		t.Fatalf("结果或分面错误 %+v", res)
	}
	suggestions, err := svc.Suggest(t.Context(), &search.SuggestReq{Q: "折叠"})
	if err != nil || len(suggestions.GetItems()) != 1 {
		t.Fatalf("联想未过滤下架商品 %v %v", suggestions, err)
	}
}
