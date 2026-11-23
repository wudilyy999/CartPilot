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

	"github.com/Zesadv7/voyacart-agent/api/gen/product"
)

func TestVectorRefillFencesDocumentVersionAndPublishedGeneration(t *testing.T) {
	const generation = "vc-products-2-00000000-0000-4000-8000-000000000001"
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		switch r.URL.Path {
		case "/vc-products/_search":
			var request object
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request["seq_no_primary_term"] != true {
				t.Errorf("缺少版本 %v", request)
			}
			_, _ = io.WriteString(w, `{"hits":{"hits":[{"_index":"`+generation+`","_id":"112","_seq_no":15,"_primary_term":3,"_source":{"title":"保温杯"}}]}}`)
		case "/_inference/text_embedding/e5-v1":
			var in struct {
				Input []string
				Kind  string `json:"input_type"`
			}
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.Kind != "ingest" || len(in.Input) != 1 || !strings.Contains(in.Input[0], "保温杯") {
				t.Errorf("错误推理输入 %+v", in)
			}
			_, _ = io.WriteString(w, `{"text_embedding":[{"embedding":[1,2]}]}`)
		case "/_bulk":
			raw, err := io.ReadAll(r.Body)
			if err != nil || !strings.Contains(string(raw), generation+"-write") || !strings.Contains(string(raw), `"if_seq_no":15`) || !strings.Contains(string(raw), `"if_primary_term":3`) || r.URL.Query().Get("require_alias") != "true" || strings.Contains(string(raw), "upsert") {
				t.Errorf("没有条件写入 %s", raw)
			}
			_, _ = io.WriteString(w, `{"items":[{"update":{"_id":"112","status":409,"error":{"type":"version_conflict_engine_exception"}}}]}`)
		default:
			t.Errorf("未知请求 %s", r.URL)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	svc := New(server.URL, "", "", server.Client(), nil, nil, nil, slog.New(slog.DiscardHandler))
	if err := svc.ConfigureSemantic("e5-v1", 2); err != nil {
		t.Fatal(err)
	}
	var mapping object
	if err := json.Unmarshal(svc.mapping("write"), &mapping); err != nil || !strings.Contains(string(svc.mapping("write")), `"dims":2`) {
		t.Fatalf("向量索引映射 %v", err)
	}
	if err := svc.Enrich(t.Context()); err != nil || calls != 3 {
		t.Fatalf("回填请求 %d, %v", calls, err)
	}
}

func TestHybridKeepsFiltersAndFallsBackWhenModelUnavailable(t *testing.T) {
	for _, scenario := range []string{"ok", "offline", "wrong_dims", "no_vectors"} {
		t.Run(scenario, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasPrefix(r.URL.Path, "/_inference") {
					switch scenario {
					case "offline":
						w.WriteHeader(503)
						return
					case "wrong_dims":
						_, _ = io.WriteString(w, `{"text_embedding":[{"embedding":[42]}]}`)
						return
					}
					_, _ = io.WriteString(w, `{"text_embedding":[{"embedding":[1,2]}]}`)
					return
				}
				raw, err := io.ReadAll(r.Body)
				if err != nil {
					t.Fatal(err)
				}
				body := string(raw)
				hybrid := strings.Contains(body, `"knn"`)
				if hybrid != (scenario == "ok" || scenario == "no_vectors") || !strings.Contains(body, `"price_cents":{"gte":1000}`) || hybrid && (!strings.Contains(body, `"vector_model":"e5-v1"`) || strings.Count(body, `"price_cents":{"gte":1000}`) < 2) {
					t.Errorf("搜索过滤或降级错误 %s", body)
				}
				count := "0"
				if scenario == "ok" {
					count = "1"
				}
				_, _ = io.WriteString(w, `{"hits":{"total":{"value":0},"hits":[]},"aggregations":{"vector_scope":{"doc_count":`+count+`}}}`)
			}))
			defer server.Close()
			svc := New(server.URL, "", "", server.Client(), nil, nil, nil, slog.New(slog.DiscardHandler))
			if err := svc.ConfigureSemantic("e5-v1", 2); err != nil {
				t.Fatal(err)
			}
			out, err := svc.Search(context.Background(), &product.SearchReq{Q: new("适合户外露营"), PriceMinCents: new(int64(1000))})
			if err != nil || (len(out.Degraded) > 0) != (scenario != "ok") {
				t.Fatalf("降级标记 %v %v", out, err)
			}
		})
	}
}
