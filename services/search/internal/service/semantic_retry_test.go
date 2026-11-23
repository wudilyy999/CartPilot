package service

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestEnrichRejectedProductDoesNotBlock33(t *testing.T) {
	const index = "vc-products-2-00000000-0000-4000-8000-000000000001"
	for _, changeDuringInference := range []bool{false, true} {
		t.Run(fmt.Sprintf("concurrent_update_%t", changeDuringInference), func(t *testing.T) {
			type productState struct {
				seq   int
				done  bool
				retry time.Time
			}
			state := make([]productState, 34)
			for i := range state {
				state[i].seq = 11
			}
			markers, repairs := 0, 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/vc-products/_search":
					var request struct {
						Size  int
						Query json.RawMessage
					}
					if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
						t.Error(err)
						return
					}
					filter := string(request.Query)
					if request.Size != 32 || !strings.Contains(filter, `"must_not":[{"term":{"vector_model":"e5-v1"}},{"bool":{"filter":[{"term":{"vector_retry_model":"e5-v1"}},{"range":{"vector_retry_at":{"gt":"now"}}`) {
						t.Errorf("退避过滤 %s", filter)
					}
					var hits []object
					for id := 1; id < len(state) && len(hits) < request.Size; id++ {
						v := state[id]
						if v.done || v.retry.After(time.Now()) {
							continue
						}
						title := fmt.Sprint(id)
						if id == 1 && v.seq == 11 {
							title = "拒绝"
						}
						hits = append(hits, object{"_index": index, "_id": fmt.Sprint(id), "_seq_no": v.seq, "_primary_term": 2, "_source": object{"title": title}})
					}
					json.NewEncoder(w).Encode(object{"hits": object{"hits": hits}})
				case "/_inference/text_embedding/e5-v1":
					var req struct{ Input []string }
					if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
						t.Error(err)
						return
					}
					var result []object
					for _, input := range req.Input {
						if strings.TrimSpace(input) == "拒绝" {

							w.WriteHeader(400)
							return
						}
						result = append(result, object{"embedding": []float32{1, 2}})
					}
					json.NewEncoder(w).Encode(object{"text_embedding": result})
				case "/" + index + "-write/_mapping":
					raw, err := io.ReadAll(r.Body)
					if err != nil || string(raw) != `{"properties":{"vector_retry_model":{"type":"keyword"},"vector_retry_at":{"type":"date"}}}` || r.Method != "PUT" {
						t.Errorf("修复映射错误 %s %s", r.Method, raw)
					}
					repairs++
					if changeDuringInference {
						state[1].seq++
					}
					io.WriteString(w, `{"acknowledged":true}`)
				case "/_bulk":
					dec := json.NewDecoder(r.Body)
					var items []object
					for {
						var op struct {
							Update struct {
								ID    string `json:"_id"`
								Index string `json:"_index"`
								Seq   int    `json:"if_seq_no"`
								Term  int    `json:"if_primary_term"`
							}
						}
						if err := dec.Decode(&op); err == io.EOF {
							break
						} else if err != nil {
							t.Error(err)
							return
						}
						var src struct {
							Doc struct {
								Model      string    `json:"vector_model"`
								RetryModel string    `json:"vector_retry_model"`
								Retry      time.Time `json:"vector_retry_at"`
							}
						}
						if err := dec.Decode(&src); err != nil {
							t.Error(err)
							return
						}
						u := op.Update
						if u.Index != index+"-write" || u.Term != 2 || r.URL.Query().Get("require_alias") != "true" {
							t.Errorf("写入缺少索引代保护 %+v", u)
						}
						id, err := strconv.Atoi(u.ID)
						if err != nil {
							t.Error(err)
							return
						}
						if src.Doc.RetryModel != "" {
							if repairs == 0 {
								rejection := object{"type": "strict_dynamic_mapping_exception"}
								if changeDuringInference {
									rejection = object{"type": "document_parsing_exception", "caused_by": rejection}
								}
								items = append(items, object{"update": object{"_id": u.ID, "status": 400, "error": rejection}})
								continue
							}
							markers++
							if id != 1 || src.Doc.RetryModel != "e5-v1" || time.Until(src.Doc.Retry) < 4*time.Minute || time.Until(src.Doc.Retry) > 5*time.Minute {
								t.Errorf("错误退避 %+v", src.Doc)
							}
						}
						ack := object{"_id": u.ID, "status": 200}
						if state[id].seq != u.Seq {
							ack["status"] = 409
							ack["error"] = object{"type": "version_conflict_engine_exception"}
						} else {
							state[id].done = src.Doc.Model == "e5-v1"
							state[id].retry = src.Doc.Retry
							state[id].seq++
						}
						items = append(items, object{"update": ack})
					}
					json.NewEncoder(w).Encode(object{"items": items})
				default:
					t.Errorf("未知请求 %s", r.URL)
					w.WriteHeader(404)
				}
			}))
			defer server.Close()
			s := New(server.URL, "", "", server.Client(), nil, nil, nil, slog.New(slog.DiscardHandler))
			if err := s.ConfigureSemantic("e5-v1", 2); err != nil {
				t.Fatal(err)
			}
			if err := s.Enrich(t.Context()); err != nil {
				t.Fatal(err)
			}
			if state[33].done || !state[32].done || markers != 1 || repairs != 1 {
				t.Fatal("首次没有隔离单条拒绝", markers)
			}
			if err := s.Enrich(t.Context()); err != nil {
				t.Fatal(err)
			}
			if !state[33].done || state[1].done != changeDuringInference || markers != 1 {
				t.Fatal("第33条或并发新版被阻塞")
			}
		})
	}
}

func TestEnrichProviderUnavailableDoesNotDeferProducts(t *testing.T) {
	for _, status := range []int{401, 404, 429, 503} {
		calls := 0
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			if !strings.HasPrefix(r.URL.Path, "/_inference/") {
				t.Errorf("错误写入 %s", r.URL)
			}
			w.WriteHeader(status)
			io.WriteString(w, "private input")
		}))
		s := New(ts.URL, "", "", ts.Client(), nil, nil, nil, slog.New(slog.DiscardHandler))
		err := s.enrichRows(t.Context(), make([]enrichmentHit, 32))
		ts.Close()
		if err == nil || strings.Contains(err.Error(), "private input") || calls != 1 {
			t.Fatalf("状态 %d: %v, %d 请求", status, err, calls)
		}
	}
}

type semanticTransport func(*http.Request) (*http.Response, error)

func (f semanticTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

// 一次请求都在预算内，整棵拆分树却可能超过 15 秒。推进虚拟时间验证剩余商品可以完成。
func TestEnrichSlowRejectionPreservesProgress(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const index = "vc-products-2-00000000-0000-4000-8000-000000000001"
		updated := map[string]bool{}
		do := semanticTransport(func(req *http.Request) (*http.Response, error) {
			status := 200
			var body string
			switch req.URL.Path {
			case "/vc-products/_search":
				body = `{"hits":{"hits":[{"_index":"` + index + `","_id":"1","_seq_no":1,"_primary_term":1,"_source":{"title":"bad"}},{"_index":"` + index + `","_id":"2","_seq_no":1,"_primary_term":1,"_source":{"title":"good"}}]}}`
			case "/_inference/text_embedding/e5-v1":
				select {
				case <-req.Context().Done():
					return nil, req.Context().Err()
				case <-time.After(6 * time.Second):
				}
				raw, err := io.ReadAll(req.Body)
				if err != nil {
					return nil, err
				}
				if strings.Contains(string(raw), "bad") {
					status = 422
				} else {
					body = `{"text_embedding":[{"embedding":[1,2]}]}`
				}
			case "/_bulk":
				var op struct {
					Update struct {
						ID string `json:"_id"`
					}
				}
				dec := json.NewDecoder(req.Body)
				if err := dec.Decode(&op); err != nil {
					return nil, err
				}
				var doc struct{ Doc map[string]any }
				if err := dec.Decode(&doc); err != nil {
					return nil, err
				}
				updated[op.Update.ID] = doc.Doc["vector_model"] == "e5-v1"
				body = fmt.Sprintf(`{"items":[{"update":{"_id":%q,"status":200}}]}`, op.Update.ID)
			default:
				t.Fatalf("未知请求 %s", req.URL)
			}
			return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
		})
		s := New("http://index.test", "", "", &http.Client{Transport: do, Timeout: 10 * time.Second}, nil, nil, nil, slog.New(slog.DiscardHandler))
		if err := s.ConfigureSemantic("e5-v1", 2); err != nil {
			t.Fatal(err)
		}
		if err := s.Enrich(t.Context()); err != nil || len(updated) != 2 || updated["1"] || !updated["2"] {
			t.Fatal(updated, err)
		}
	})
}
