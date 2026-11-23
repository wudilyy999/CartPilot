package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/product"
	"github.com/Zesadv7/voyacart-agent/pkg/leader"
	"github.com/google/uuid"
)

type object = map[string]any

const catalogAlias = "vc-products"

const mapping = `{
 "aliases":{%q:{"is_write_index":true}},
 "settings":{"number_of_shards":1,"auto_expand_replicas":"0-1","refresh_interval":"-1",
  "analysis":{
   "filter":{"vc_zh":{"type":"cjk_bigram","output_unigrams":true}},
   "analyzer":{"vc_zh":{"tokenizer":"standard","filter":["cjk_width","lowercase","vc_zh"]}}
  }},

 "mappings":{"dynamic":"strict","properties":{
   %s"id":{"type":"long"},
   "title":{"type":"text","analyzer":"vc_zh","fields":{"prefix":{"type":"search_as_you_type","analyzer":"standard"}}},
   "brand":{"type":"keyword","fields":{"text":{"type":"text","analyzer":"vc_zh"}}},
   "subtitle":{"type":"text","analyzer":"vc_zh"},
   "category_id":{"type":"long"},
   "category_name":{"type":"keyword","fields":{"text":{"type":"text","analyzer":"vc_zh"}}},
   "category_path":{"type":"text","analyzer":"vc_zh"},
   "kind":{"type":"keyword"},
   "price_cents":{"type":"long"},
   "rating":{"type":"double"},
   "sales":{"type":"integer"},
   "in_stock":{"type":"boolean"},
   "created_at_ms":{"type":"long"},
   "attributes":{"type":"keyword","ignore_above":4096,"fields":{"text":{"type":"text","analyzer":"vc_zh"}}}
 }}
}`

type elasticError struct {
	status int
	body   string
}

func (e *elasticError) Error() string {
	return fmt.Sprintf("elasticsearch: HTTP %d: %s", e.status, e.body)
}

func (s *Service) elastic(ctx context.Context, method, path, contentType string, body []byte, dst any) error {
	req, err := http.NewRequestWithContext(ctx, method, s.endpoint+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if s.apiKey != "" {
		req.Header.Set("Authorization", "ApiKey "+s.apiKey)
	}
	res, err := s.http.Do(req)
	if err != nil {
		return fmt.Errorf("elasticsearch: %s %s: %w", method, path, err)
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		detail, err := io.ReadAll(io.LimitReader(res.Body, 2048))
		if err != nil {
			return fmt.Errorf("elasticsearch: HTTP %d, 读取错误: %w", res.StatusCode, err)
		}
		return &elasticError{status: res.StatusCode, body: string(detail)}
	}
	if dst == nil {
		_, err := io.Copy(io.Discard, res.Body)
		return err
	}
	return json.NewDecoder(res.Body).Decode(dst)
}

func (s *Service) request(ctx context.Context, path string, body object, dst any) error {
	payload, err := json.Marshal(body)
	if err != nil {
		return err
	}
	return s.elastic(ctx, http.MethodPost, path, "application/json", payload, dst)
}

type document struct {
	ID           int64    `json:"id"`
	Title        string   `json:"title"`
	Brand        string   `json:"brand"`
	Subtitle     string   `json:"subtitle"`
	CategoryID   int64    `json:"category_id"`
	Category     string   `json:"category_name"`
	CategoryPath string   `json:"category_path"`
	Kind         string   `json:"kind"`
	Price        int64    `json:"price_cents"`
	Rating       float64  `json:"rating"`
	Sales        int32    `json:"sales"`
	Stock        bool     `json:"in_stock"`
	Created      int64    `json:"created_at_ms"`
	Attributes   []string `json:"attributes"`
}

// bulkOutcomeUnknown 表示尚不能确认所有写入已经结束，后续不能在同一代索引继续写。
var bulkOutcomeUnknown = errors.New("elasticsearch: 批量写入结果未知")

func (s *Service) bulk(ctx context.Context, writer string, changes []*product.SearchChange, refresh bool) error {
	var data bytes.Buffer
	encoder := json.NewEncoder(&data)
	for _, change := range changes {
		id := strconv.FormatInt(change.SpuId, 10)
		row := change.Document
		if row == nil {
			if err := encoder.Encode(object{"delete": object{"_id": id}}); err != nil {
				return err
			}
			continue
		}
		attrs := make([]string, 0, len(row.GetAttributes()))
		for _, a := range row.GetAttributes() {
			attrs = append(attrs, a.GetName()+":"+a.GetValue())
		}
		if err := encoder.Encode(object{"index": object{"_id": id}}); err != nil {
			return err
		}
		if err := encoder.Encode(document{
			ID: row.GetId(), Title: row.GetTitle(), Brand: row.GetBrand(), Subtitle: row.GetSubtitle(),
			CategoryID: row.GetCategoryId(), Category: row.GetCategoryName(), CategoryPath: row.GetCategoryPath(),
			Kind: row.GetKind(), Price: row.GetPriceCents(), Rating: row.GetRating(), Sales: row.GetSales(),
			Stock: row.GetInStock(), Created: row.GetCreatedAtMs(), Attributes: attrs,
		}); err != nil {
			return err
		}
	}
	var response struct {
		Items []map[string]struct {
			Status int    `json:"status"`
			ID     string `json:"_id"`
			Result string `json:"result"`
			Shards struct {
				Failed int `json:"failed"`
			} `json:"_shards"`
			Error *struct {
				Type string `json:"type"`
			} `json:"error"`
		} `json:"items"`
	}
	path := "/" + writer + "/_bulk?require_alias=true&refresh=" + strconv.FormatBool(refresh) + "&filter_path=items.*.status,items.*._id,items.*.result,items.*._shards.failed,items.*.error.type"
	if err := s.elastic(ctx, http.MethodPost, path, "application/x-ndjson", data.Bytes(), &response); err != nil {
		return fmt.Errorf("%w: %w", bulkOutcomeUnknown, err)
	}
	if len(response.Items) != len(changes) {
		return fmt.Errorf("%w: 商品写入回执数 %d，应为 %d", bulkOutcomeUnknown, len(response.Items), len(changes))
	}
	for i, change := range changes {
		action := "index"
		if change.Document == nil {
			action = "delete"
		}
		item := response.Items[i][action]
		if item.ID != strconv.FormatInt(change.SpuId, 10) {
			return fmt.Errorf("%w: 商品 %d 回执 ID 不匹配", bulkOutcomeUnknown, change.SpuId)
		}
		if item.Error == nil && item.Shards.Failed == 0 && (item.Status >= 200 && item.Status < 300 || action == "delete" && item.Status == 404 && item.Result == "not_found") {
			continue
		}
		return fmt.Errorf("elasticsearch: 商品 %d %s 失败 HTTP %d, 失败分片 %d (%+v)", change.SpuId, action, item.Status, item.Shards.Failed, item.Error)
	}
	return nil
}

func (s *Service) aliasIndices(ctx context.Context) (map[string]json.RawMessage, error) {
	old := map[string]json.RawMessage{}
	err := s.elastic(ctx, http.MethodGet, "/_alias/"+catalogAlias, "", nil, &old)
	if e, ok := err.(*elasticError); ok && e.status == http.StatusNotFound {
		return old, nil
	}
	return old, err
}

var catalogLogReset = errors.New("product: 搜索日志世代或保留水位变化，需要重建")
var catalogSuperseded = errors.New("elasticsearch: 已发布更高领导修订号")

func checkWatermark(watermark *product.SearchWatermark, epoch string, cursor int64) error {
	if watermark.Epoch != epoch || watermark.Seq < cursor || watermark.FloorSeq > cursor {
		return fmt.Errorf("%w: cursor=%d head=%d floor=%d epoch=%s", catalogLogReset, cursor, watermark.Seq, watermark.FloorSeq, watermark.Epoch)
	}
	return nil
}

// replay 只推进已完整写入、可检索的页；失败页重新读取权威投影。
func (s *Service) replay(ctx context.Context, writer, epoch string, cursor *int64, refresh bool) error {
	watermark, err := s.index.GetSearchWatermark(ctx, &product.Empty{})
	if err != nil {
		return err
	}
	s.catalogTarget = watermark.Seq
	if err := checkWatermark(watermark, epoch, *cursor); err != nil {
		return err
	}
	for *cursor < watermark.Seq {
		page, err := s.index.ListSearchChanges(ctx, &product.SearchChangesReq{AfterSeq: *cursor, ThroughSeq: watermark.Seq, Epoch: &epoch})
		if err != nil {
			return err
		}
		if err := checkWatermark(page.Watermark, epoch, *cursor); err != nil {
			return err
		}
		if page.Watermark.Seq < watermark.Seq {
			return fmt.Errorf("%w: 分页水位回退 %d < %d", catalogLogReset, page.Watermark.Seq, watermark.Seq)
		}
		if page.NextSeq <= *cursor || page.NextSeq > watermark.Seq || len(page.Items) == 0 {
			return fmt.Errorf("product: 搜索变更页水位异常 %d -> %d（上界 %d）", *cursor, page.NextSeq, watermark.Seq)
		}
		if err := s.bulk(ctx, writer, page.Items, refresh); err != nil {
			return err
		}
		*cursor = page.NextSeq
	}
	return nil
}

// catalogRevision 识别本服务生成的索引；旧版 UUID 索引的修订号视为 0。
func catalogRevision(name string) (int64, bool) {
	suffix, ok := strings.CutPrefix(name, catalogAlias+"-")
	if !ok {
		return 0, false
	}
	if _, err := uuid.Parse(suffix); err == nil {
		return 0, true
	}
	rev, id, ok := strings.Cut(suffix, "-")
	if !ok {
		return 0, false
	}
	if _, err := uuid.Parse(id); err != nil {
		return 0, false
	}
	revision, err := strconv.ParseInt(rev, 10, 64)
	return revision, err == nil && revision >= 0
}

func checkLeadership(old map[string]json.RawMessage, revision int64) error {
	for name := range old {
		if active, ok := catalogRevision(name); ok && active > revision {
			return fmt.Errorf("%w: 当前 %d, 已发布 %d", catalogSuperseded, revision, active)
		}
	}
	return nil
}

type catalogSyncFailure struct {
	leadership context.Context
	err        error
}

// Sync 每个领导期建立自己的写入别名，避免已失去租约的在途请求污染新一代索引。
func (s *Service) Sync(leadCtx context.Context) error {
	return s.sync(leadCtx, leader.Revision(leadCtx))
}

func (s *Service) sync(leadCtx context.Context, revision int64) (err error) {
	ctx, cancel := context.WithTimeout(leadCtx, s.SyncTimeout)
	defer cancel()
	defer func() {
		if err == nil {
			s.syncFailure.Store(nil)
			return
		}
		err = fmt.Errorf("search: 索引同步未完成 (cursor=%d target=%d timeout=%s): %w", s.catalogCursor, s.catalogTarget, s.SyncTimeout, err)
		s.syncFailure.Store(&catalogSyncFailure{leadership: leadCtx, err: err})
	}()
	if s.leadership != leadCtx {
		s.leadership = leadCtx
		s.catalogIndex = ""
	}
	old, err := s.aliasIndices(ctx)
	if err != nil {
		return err
	}
	if err := checkLeadership(old, revision); err != nil {
		return err
	}
	if _, active := old[s.catalogIndex]; !active || len(old) != 1 {
		return s.rebuild(ctx, old, revision)
	}
	err = s.replay(ctx, s.catalogWriter, s.catalogEpoch, &s.catalogCursor, true)
	if errors.Is(err, bulkOutcomeUnknown) || errors.Is(err, catalogLogReset) {
		// 未知写入或日志恢复后废弃本代，下一轮重建。
		s.catalogIndex = ""
	}
	return err
}

// Rebuild 在新索引写完并刷盘可见后切换别名。请求结果不明时保留候选索引，避免误删在线数据。
func (s *Service) Rebuild(ctx context.Context) error {
	old, err := s.aliasIndices(ctx)
	if err != nil {
		return err
	}
	return s.rebuild(ctx, old, leader.Revision(ctx))
}

func (s *Service) rebuild(ctx context.Context, old map[string]json.RawMessage, revision int64) (err error) {
	if err := checkLeadership(old, revision); err != nil {
		return err
	}
	baseline, err := s.index.GetSearchWatermark(ctx, &product.Empty{})
	if err != nil {
		return err
	}
	s.catalogTarget = baseline.Seq
	index := fmt.Sprintf("%s-%d-%s", catalogAlias, revision, uuid.NewString())
	writer := index + "-write"
	if err := s.elastic(ctx, http.MethodPut, "/"+index, "application/json", s.mapping(writer), nil); err != nil {
		return err
	}
	published := false
	defer func() {
		if !published {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			if cleanupErr := s.elastic(cleanup, http.MethodDelete, "/"+index, "", nil, nil); cleanupErr != nil {
				err = fmt.Errorf("%w; 删除候选索引 %s: %w", err, index, cleanupErr)
			}
		}
	}()
	var cursor int64
	for {
		page, err := s.index.ListSearchDocuments(ctx, &product.SearchDocumentsReq{AfterId: cursor})
		if err != nil {
			return err
		}
		if len(page.Items) == 0 {
			break
		}
		changes := make([]*product.SearchChange, 0, len(page.Items))
		for _, doc := range page.Items {
			changes = append(changes, &product.SearchChange{SpuId: doc.Id, Document: doc})
		}
		if err := s.bulk(ctx, writer, changes, false); err != nil {
			return err
		}
		cursor = page.Items[len(page.Items)-1].GetId()
	}
	// 扫描前记录基线，扫描后回放至已提交水位，补偿已越过 ID 的变更。
	watermark := baseline.Seq
	if err := s.replay(ctx, writer, baseline.Epoch, &watermark, false); err != nil {
		return err
	}
	var refresh struct {
		Shards struct {
			Failed int `json:"failed"`
		} `json:"_shards"`
	}
	if err := s.elastic(ctx, http.MethodPost, "/"+index+"/_refresh", "", nil, &refresh); err != nil {
		return err
	}
	if refresh.Shards.Failed != 0 {
		return fmt.Errorf("elasticsearch: 候选索引刷新失败 %d 个分片", refresh.Shards.Failed)
	}
	// 记录发布前已存在的本服务物理索引。成功切换后，这些旧候选不能再以旧别名为条件发布。
	// 更高修订号的候选由新领导者自己回收，避免干扰接任期间的构建。
	retired := map[string]json.RawMessage{}
	if err := s.elastic(ctx, http.MethodGet, "/"+catalogAlias+"-*/_alias?allow_no_indices=true", "", nil, &retired); err != nil {
		s.log.Warn("查询待回收目录索引失败", "err", err)
	}
	for name := range old {
		retired[name] = nil
	}
	latest, err := s.index.GetSearchWatermark(ctx, &product.Empty{})
	if err != nil {
		return err
	}
	if err := checkWatermark(latest, baseline.Epoch, watermark); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// 用读取到的旧别名作为发布条件；过期领导者不能覆盖已切换的索引。
	actions := []object{}
	for name := range old {
		actions = append(actions, object{"remove": object{"index": name, "alias": catalogAlias, "must_exist": true}})
	}
	actions = append(actions, object{"add": object{"index": index, "alias": catalogAlias, "is_write_index": true}})
	var ack struct {
		Acknowledged bool `json:"acknowledged"`
		Errors       bool `json:"errors"`
	}
	published = true
	if err := s.request(ctx, "/_aliases", object{"actions": actions}, &ack); err != nil {
		return err
	}
	if !ack.Acknowledged || ack.Errors {
		return fmt.Errorf("elasticsearch: 索引 %s 切换未确认", index)
	}
	s.catalogIndex, s.catalogWriter, s.catalogCursor, s.catalogEpoch = index, writer, watermark, baseline.Epoch
	s.log.Info("商品搜索索引已切换", "index", index, "watermark", watermark)
	for name := range retired {
		if name == index {
			continue
		}
		if generation, ok := catalogRevision(name); !ok || generation > revision {
			continue
		}
		if err := s.elastic(ctx, http.MethodDelete, "/"+name, "", nil, nil); err != nil {
			if e, ok := err.(*elasticError); ok && e.status == http.StatusNotFound {
				continue // 已被另一次成功切换回收。
			}
			s.log.Warn("删除旧商品索引失败", "index", name, "err", err)
		}
	}
	return nil
}

func (s *Service) Ready(ctx context.Context) error {
	if err := s.elastic(ctx, http.MethodHead, "/_alias/"+catalogAlias, "", nil, nil); err != nil {
		return err
	}
	if failure := s.syncFailure.Load(); failure != nil && failure.leadership.Err() == nil {
		return failure.err
	}
	return nil
}
