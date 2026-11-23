package service

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/product"
	"github.com/Zesadv7/voyacart-agent/api/gen/product/productindexservice"
	"github.com/cloudwego/kitex/client/callopt"
	"github.com/google/uuid"
)

type changingCatalog struct {
	productindexservice.Client
	docs       map[int64]*product.SearchDocument
	ids        []int64
	scans      int
	afterScan  func()
	epoch      string
	floor      int64
	beforePage func()
}

func (c *changingCatalog) set(id int64, title string, price int64) {
	c.docs[id] = &product.SearchDocument{Id: id, Title: title, PriceCents: price, Attributes: []*product.Attr{}}
	c.ids = append(c.ids, id)
}

func (c *changingCatalog) remove(id int64) {
	delete(c.docs, id)
	c.ids = append(c.ids, id)
}

func (c *changingCatalog) ListSearchDocuments(_ context.Context, req *product.SearchDocumentsReq, _ ...callopt.Option) (*product.SearchDocuments, error) {
	c.scans++
	page := &product.SearchDocuments{Items: []*product.SearchDocument{}}
	for id, doc := range c.docs {
		if id > req.AfterId {
			page.Items = append(page.Items, doc)
		}
	}
	slices.SortFunc(page.Items, func(a, b *product.SearchDocument) int { return cmp.Compare(a.Id, b.Id) })
	if c.afterScan != nil {
		hook := c.afterScan
		c.afterScan = nil
		hook()
	}
	return page, nil
}

func (c *changingCatalog) GetSearchWatermark(context.Context, *product.Empty, ...callopt.Option) (*product.SearchWatermark, error) {
	return &product.SearchWatermark{Seq: int64(len(c.ids)), Epoch: c.epoch, FloorSeq: c.floor}, nil
}

func (c *changingCatalog) ListSearchChanges(_ context.Context, req *product.SearchChangesReq, _ ...callopt.Option) (*product.SearchChanges, error) {
	if c.beforePage != nil {
		hook := c.beforePage
		c.beforePage = nil
		hook()
	}
	watermark, _ := c.GetSearchWatermark(context.Background(), &product.Empty{})
	out := &product.SearchChanges{NextSeq: req.ThroughSeq, Items: []*product.SearchChange{}, Watermark: watermark}
	if req.AfterSeq < c.floor || req.ThroughSeq > watermark.Seq || req.GetEpoch() != c.epoch {
		out.NextSeq = req.AfterSeq
		return out, nil
	}
	seen := map[int64]bool{}
	for _, id := range c.ids[req.AfterSeq:req.ThroughSeq] {
		if !seen[id] {
			out.Items = append(out.Items, &product.SearchChange{SpuId: id, Document: c.docs[id]})
			seen[id] = true
		}
	}
	return out, nil
}

func TestSearchIncrementalReplayAndLeadership(t *testing.T) {
	catalog := &changingCatalog{docs: map[int64]*product.SearchDocument{}}
	catalog.set(10, "旧标题", 100)
	catalog.set(20, "未变化", 200)
	catalog.afterScan = func() {
		catalog.remove(10)
		catalog.set(5, "扫描期间新增", 500)
	}
	indices := map[string]map[string]document{}
	writers := map[string]string{}
	var alias string
	var failNext, unknownNext bool
	var builds int
	var mu sync.Mutex
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		path := strings.TrimPrefix(r.URL.Path, "/")
		write := func(v any) {
			if err := json.NewEncoder(w).Encode(v); err != nil {
				t.Error(err)
			}
		}
		switch {
		case r.Method == http.MethodGet && path == "_alias/"+catalogAlias:
			if alias == "" {
				w.WriteHeader(404)
				return
			}
			write(object{alias: object{}})
		case r.Method == http.MethodGet && path == catalogAlias+"-*/_alias":
			found := object{}
			for name := range indices {
				found[name] = object{}
			}
			write(found)
		case r.Method == http.MethodHead && path == "_alias/"+catalogAlias:
			if alias == "" {
				w.WriteHeader(404)
			}
		case r.Method == http.MethodPut:
			var body struct {
				Aliases map[string]json.RawMessage `json:"aliases"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.Aliases) != 1 {
				t.Errorf("索引写入别名: %v %v", body, err)
			}
			for writer := range body.Aliases {
				writers[writer] = path
			}
			indices[path] = map[string]document{}
			builds++
			write(object{"acknowledged": true})
		case strings.HasSuffix(path, "/_bulk"):
			writer := strings.TrimSuffix(path, "/_bulk")
			index := writers[writer]
			docs := indices[index]
			if docs == nil || r.URL.Query().Get("require_alias") != "true" {
				w.WriteHeader(404)
				return
			}
			if alias == index && r.URL.Query().Get("refresh") != "true" {
				t.Error("在线索引更新未刷新")
			}
			result := []object{}
			scanner := bufio.NewScanner(r.Body)
			for scanner.Scan() {
				var actions map[string]map[string]string
				if err := json.Unmarshal(scanner.Bytes(), &actions); err != nil {
					t.Error(err)
					break
				}
				for action, meta := range actions {
					id := meta["_id"]
					status, outcome := 200, "deleted"
					if action == "index" {
						var doc document
						if !scanner.Scan() {
							t.Error("缺少索引文档")
							break
						}
						if err := json.Unmarshal(scanner.Bytes(), &doc); err != nil {
							t.Error(err)
							break
						}
						docs[id] = doc
						status, outcome = 201, "created"
					} else if _, ok := docs[id]; !ok {
						status, outcome = 404, "not_found"
					} else {
						delete(docs, id)
					}
					item := object{"_id": id, "status": status, "result": outcome}
					if failNext {
						failNext = false
						item["status"] = 429
						item["error"] = object{"type": "rejected"}
					}
					result = append(result, object{action: item})
				}
			}
			if err := scanner.Err(); err != nil {
				t.Error(err)
			}
			if unknownNext {
				unknownNext = false
				write(object{})
				return
			}
			write(object{"items": result})
		case strings.HasSuffix(path, "/_refresh"):
			write(object{"_shards": object{"failed": 0}})
		case path == "_aliases":
			var body struct {
				Actions []map[string]struct {
					Index     string `json:"index"`
					MustExist bool   `json:"must_exist"`
				} `json:"actions"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			for _, action := range body.Actions {
				if remove, ok := action["remove"]; ok {
					if !remove.MustExist || remove.Index != alias {
						w.WriteHeader(409)
						return
					}
				}
				if add, ok := action["add"]; ok {
					if indices[add.Index] == nil {
						w.WriteHeader(404)
						return
					}
					alias = add.Index
				}
			}
			write(object{"acknowledged": true})
		case r.Method == http.MethodDelete:
			if path == alias {
				t.Error("误删在线索引")
			}
			delete(indices, path)
			write(object{"acknowledged": true})
		default:
			t.Errorf("非预期请求 %s %s", r.Method, path)
			w.WriteHeader(500)
		}
	}))
	defer server.Close()
	svc := New(server.URL, "", "vc:", server.Client(), catalog, cardsFixture{}, nil, slog.New(slog.DiscardHandler))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	indexState := func() (string, int, map[string]document) {
		mu.Lock()
		defer mu.Unlock()
		return alias, builds, maps.Clone(indices[alias])
	}
	runSync := func() (string, int, map[string]document) {
		t.Helper()
		if err := svc.sync(ctx, 1); err != nil {
			t.Fatal(err)
		}
		return indexState()
	}
	current, count, docs := runSync()
	if count != 1 || len(docs) != 2 || docs["5"].Title != "扫描期间新增" || docs["10"].ID != 0 {
		t.Fatalf("全量扫描并发变更未回放: %v", docs)
	}
	initial, scans := current, catalog.scans
	catalog.set(5, "改价", 600)
	catalog.set(5, "最新审核", 700)
	catalog.remove(20)
	mu.Lock()
	failNext = true
	mu.Unlock()
	before := svc.catalogCursor
	if err := svc.sync(ctx, 1); err == nil || svc.catalogCursor != before {
		t.Fatalf("部分失败推进水位: %v", err)
	}
	catalog.remove(5)
	catalog.set(30, "新上架", 800)
	current, count, docs = runSync()
	if current != initial || count != 1 || catalog.scans != scans || len(docs) != 1 || docs["30"].Price != 800 {
		t.Fatalf("增量重放或删除错误: %v, builds=%d scans=%d", docs, count, catalog.scans)
	}
	catalog.set(30, "新价格", 900)
	_, count, docs = runSync()
	if docs["30"].Price != 900 || count != 1 {
		t.Fatal("普通修改触发全量或价格未更新")
	}
	oldWriter := svc.catalogWriter
	catalog.set(30, "未知结果", 1000)
	mu.Lock()
	unknownNext = true
	mu.Unlock()
	if err := svc.sync(ctx, 1); err == nil || svc.catalogIndex != "" {
		t.Fatalf("不确定写入没有隔离: %v", err)
	}
	catalog.remove(30)
	_, count, docs = runSync()
	if count != 2 || len(docs) != 0 {
		t.Fatal("未知写入恢复错误")
	}
	// 新实例接任，继续补偿停机期间提交的变化；旧写入别名不能污染新索引。
	cancel()
	catalog.set(40, "停机期间新增", 400)
	next := New(server.URL, "", "vc:", server.Client(), catalog, cardsFixture{}, nil, slog.New(slog.DiscardHandler))
	// 旧领导者已发出的发布先到达 ES，新领导者的第一次交换条件失败，下一轮继续恢复。
	previous, err := svc.aliasIndices(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	catalog.afterScan = func() {
		if err := svc.rebuild(t.Context(), previous, 1); err != nil {
			t.Fatal(err)
		}
	}
	if err := next.sync(t.Context(), 2); err == nil {
		t.Fatal("过期别名条件仍允许发布")
	}
	if err := next.sync(t.Context(), 2); err != nil {
		t.Fatal(err)
	}
	if err := next.bulk(t.Context(), oldWriter, []*product.SearchChange{{SpuId: 30, Document: &product.SearchDocument{Id: 30}}}, true); err == nil {
		t.Fatal("旧写入别名仍然有效")
	}
	_, count, docs = indexState()
	if count != 5 || len(docs) != 1 || docs["40"].Title != "停机期间新增" {
		t.Fatal("接任补偿或旧数据隔离失败")
	}
	// 模拟旧实例扫描到一半租约交接，新实例先发布；旧候选不能覆盖新别名。
	winner := New(server.URL, "", "vc:", server.Client(), catalog, cardsFixture{}, nil, slog.New(slog.DiscardHandler))
	catalog.afterScan = func() {
		catalog.remove(40)
		if err := winner.sync(t.Context(), 3); err != nil {
			t.Fatal(err)
		}
	}
	snapshot, err := next.aliasIndices(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := next.rebuild(t.Context(), snapshot, 2); err == nil {
		t.Fatal("过期候选成功覆盖新别名")
	}
	current, _, docs = indexState()
	if current != winner.catalogIndex || len(docs) != 0 {
		t.Fatal("过期发布污染当前索引")
	}
	if err := next.sync(t.Context(), 2); !errors.Is(err, catalogSuperseded) {
		t.Fatalf("旧任期读到新别名后仍尝试重建: %v", err)
	}

	// 模拟旧代未知发布遗留候选及更高任期正在构建，只有前者可回收。
	orphan := fmt.Sprintf("%s-2-%s", catalogAlias, uuid.NewString())
	higher := fmt.Sprintf("%s-4-%s", catalogAlias, uuid.NewString())
	mu.Lock()
	indices[orphan], indices[higher] = map[string]document{}, map[string]document{}
	mu.Unlock()
	// 同一世代水位回退，必须废弃旧索引；下一轮自动重建。
	catalog.ids = nil
	catalog.set(51, "恢复后的商品", 510)
	if err := winner.sync(t.Context(), 3); !errors.Is(err, catalogLogReset) || winner.catalogIndex != "" {
		t.Fatalf("水位回退未触发重建: %v", err)
	}
	if err := winner.sync(t.Context(), 3); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	if len(indices[alias]) != 1 || indices[alias]["51"].Price != 510 || indices[orphan] != nil || indices[higher] == nil {
		t.Error("恢复或候选回收错误")
	}
	mu.Unlock()
	// epoch 变化即使水位未回退也要重建。
	catalog.epoch = "restored"
	if err := winner.sync(t.Context(), 3); !errors.Is(err, catalogLogReset) {
		t.Fatalf("世代切换未触发重建: %v", err)
	}
	if err := winner.sync(t.Context(), 3); err != nil {
		t.Fatal(err)
	}
	// 在取上界和分页之间清理旧日志，检测缺口后重建。
	catalog.set(51, "最新价格", 520)
	catalog.beforePage = func() { catalog.floor = int64(len(catalog.ids)) }
	if err := winner.sync(t.Context(), 3); !errors.Is(err, catalogLogReset) {
		t.Fatalf("分页回收缺口未触发重建: %v", err)
	}
	if err := winner.Ready(t.Context()); err == nil {
		t.Fatal("有同步错误时领导者未报告就绪异常")
	}
	if err := winner.sync(t.Context(), 3); err != nil {
		t.Fatal(err)
	}
	if err := winner.Ready(t.Context()); err != nil {
		t.Fatalf("同步恢复后仍不健康: %v", err)
	}
	mu.Lock()
	if indices[alias]["51"].Price != 520 {
		t.Error("回收后重建投影不正确")
	}
	mu.Unlock()
}

// 使用专用空 ES：该测试实际切换 vc-products 别名，不接受已有在线目录。
func TestSearchIncrementalRealES(t *testing.T) {
	endpoint := os.Getenv("VC_TEST_SEARCH_ES_URL")
	if testing.Short() || endpoint == "" {
		t.Skip("需要专用空 Elasticsearch，设置 VC_TEST_SEARCH_ES_URL")
	}
	catalog := &changingCatalog{docs: map[int64]*product.SearchDocument{}}
	catalog.set(9007199254740993, "原商品", 100)
	svc := New(endpoint, "", "vc:", &http.Client{Timeout: 10 * time.Second}, catalog, cardsFixture{}, nil, slog.New(slog.DiscardHandler))
	old, err := svc.aliasIndices(t.Context())
	if err != nil || len(old) != 0 {
		t.Fatalf("需要空 ES 目录别名: %v %v", old, err)
	}
	t.Cleanup(func() {
		if svc.catalogIndex != "" {
			if err := svc.elastic(context.Background(), http.MethodDelete, "/"+svc.catalogIndex, "", nil, nil); err != nil {
				t.Error(err)
			}
		}
	})
	ctx := t.Context()
	sync := func() {
		t.Helper()
		if err := svc.Sync(ctx); err != nil {
			t.Fatal(err)
		}
	}
	assertDoc := func(id int64, price int64, exists bool) {
		t.Helper()
		var res struct {
			Source document `json:"_source"`
		}
		err := svc.elastic(ctx, http.MethodGet, "/"+catalogAlias+"/_doc/"+strconv.FormatInt(id, 10), "", nil, &res)
		if !exists {
			if e, ok := err.(*elasticError); !ok || e.status != 404 {
				t.Fatalf("删除未生效: %v %v", res, err)
			}
			return
		}
		if err != nil || res.Source.ID != id || res.Source.Price != price {
			t.Fatalf("ES 文档错误: %v %v", res, err)
		}
	}
	sync()
	initial := svc.catalogIndex
	assertDoc(9007199254740993, 100, true)
	catalog.set(9007199254740993, "审核改名", 200)
	catalog.set(42, "新增", 300)
	sync()
	assertDoc(9007199254740993, 200, true)
	assertDoc(42, 300, true)
	catalog.remove(9007199254740993)
	catalog.remove(999)
	sync()
	assertDoc(9007199254740993, 0, false)
	if svc.catalogIndex != initial {
		t.Fatal("增量不应切换索引")
	}
	var res result
	if err := svc.request(ctx, "/"+catalogAlias+"/_search", object{"query": object{"match_all": object{}}}, &res); err != nil || res.Hits.Total.Value != 1 {
		t.Fatalf("增量未及时刷新 %v %v", res, err)
	}
	catalog.set(9007199254740993, "解冻", 400)
	sync()
	assertDoc(9007199254740993, 400, true)
	if err := svc.Rebuild(ctx); err != nil {
		t.Fatal(fmt.Errorf("恢复重建: %w", err))
	}
	assertDoc(9007199254740993, 400, true)
	assertDoc(42, 300, true)
	// 在真实 ES 验证旧别名条件不能覆盖新代，并由后续成功发布回收未知候选。
	stale, err := svc.aliasIndices(ctx)
	if err != nil {
		t.Fatal(err)
	}
	oldService := svc
	winner := New(endpoint, "", "vc:", svc.http, catalog, cardsFixture{}, nil, slog.New(slog.DiscardHandler))
	if err := winner.sync(ctx, 1); err != nil {
		t.Fatal(err)
	}
	svc = winner // 测试清理只针对当前已知在线索引。
	if err := oldService.rebuild(ctx, stale, 0); err == nil {
		t.Fatal("ES 接受了过期别名交换")
	}
	if err := oldService.sync(ctx, 0); !errors.Is(err, catalogSuperseded) {
		t.Fatalf("旧领导者未被拒绝: %v", err)
	}
	active, err := winner.aliasIndices(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := active[winner.catalogIndex]; !ok || len(active) != 1 {
		t.Fatalf("在线索引回退: %v", active)
	}
	if err := winner.rebuild(ctx, active, 1); err != nil {
		t.Fatal(err)
	}
	var inventory map[string]json.RawMessage
	if err := winner.elastic(ctx, http.MethodGet, "/"+catalogAlias+"-*/_alias?allow_no_indices=true", "", nil, &inventory); err != nil {
		t.Fatal(err)
	}
	if len(inventory) != 1 {
		t.Fatalf("候选未回收: %v", inventory)
	}
	assertDoc(9007199254740993, 400, true)
}

// 重建扫描超时必须由领导者探针报告，同步失败不会被清除直到领导期结束或成功同步。
type timeoutCatalog struct{ indexFixture }

func (timeoutCatalog) ListSearchDocuments(ctx context.Context, _ *product.SearchDocumentsReq, _ ...callopt.Option) (*product.SearchDocuments, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestSearchSyncTimeoutReadiness(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			_, _ = w.Write([]byte(`{"vc-products-old":{}}`))
			return
		}
		_, _ = w.Write([]byte(`{"acknowledged":true}`))
	}))
	defer server.Close()
	svc := New(server.URL, "", "", server.Client(), timeoutCatalog{}, cardsFixture{}, nil, slog.New(slog.DiscardHandler))
	svc.SyncTimeout = 20 * time.Millisecond
	leadCtx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if err := svc.sync(leadCtx, 1); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("重建超时错误: %v", err)
	}
	if err := svc.Ready(t.Context()); err == nil || !strings.Contains(err.Error(), "cursor=") {
		t.Fatalf("超时诊断: %v", err)
	}
	cancel()
	if err := svc.Ready(t.Context()); err != nil {
		t.Fatalf("旧任期错误不应影响待机实例: %v", err)
	}
}
