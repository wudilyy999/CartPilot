package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// inferenceID 对应 ES 管理员配置的版本化模型端点。换模型必须换 ID 并重建索引。
func (s *Service) ConfigureSemantic(id string, dimensions int) error {
	if !regexp.MustCompile("^[a-z0-9][a-z0-9_-]{0,95}$").MatchString(id) || dimensions < 1 || dimensions > 4096 {
		return fmt.Errorf("语义检索需要有效的推理端点 ID 和 1 至 4096 维向量")
	}
	s.inferenceID, s.dimensions = id, dimensions
	return nil
}

// 只有输入拒绝或单条无效向量需要隔离；不可用、限流等仍由下一轮重试整批。
var errRejectedInput = errors.New("推理端点拒绝输入")

func (s *Service) embeddings(ctx context.Context, inputs []string, kind string) ([][]float32, error) {
	var result struct {
		Items []struct {
			Vector []float32 `json:"embedding"`
		} `json:"text_embedding"`
	}
	if err := s.request(ctx, "/_inference/text_embedding/"+s.inferenceID, object{"input": inputs, "input_type": kind}, &result); err != nil {
		// 推理服务的原始报错可能含有买家查询内容。
		if e, ok := err.(*elasticError); ok {
			switch e.status {
			case http.StatusBadRequest, http.StatusRequestEntityTooLarge, http.StatusUnprocessableEntity:
				return nil, fmt.Errorf("%w (HTTP %d)", errRejectedInput, e.status)
			default:
				return nil, fmt.Errorf("向量推理 HTTP %d", e.status)
			}
		}
		return nil, err
	}
	if len(result.Items) != len(inputs) {
		return nil, fmt.Errorf("向量结果数量与输入不一致")
	}
	vectors := make([][]float32, len(inputs))
	for i, item := range result.Items {
		var norm float64
		for _, n := range item.Vector {
			norm += float64(n) * float64(n)
		}
		if len(item.Vector) != s.dimensions || norm == 0 || math.IsInf(norm, 0) {
			return nil, fmt.Errorf("%w: 向量维度或模长无效", errRejectedInput)
		}
		vectors[i] = item.Vector
	}
	return vectors, nil
}

type enrichmentHit struct {
	Index string   `json:"_index"`
	ID    string   `json:"_id"`
	Seq   int64    `json:"_seq_no"`
	Term  int64    `json:"_primary_term"`
	Doc   document `json:"_source"`
}

// Enrich 独立于商品上下架同步。按读取时的索引代和文档版本回写，期间改价或下架交给下一轮。
func (s *Service) Enrich(lead context.Context) error {
	ctx, cancel := context.WithTimeout(lead, 15*time.Second)
	defer cancel()
	var page struct {
		Hits struct {
			Rows []enrichmentHit `json:"hits"`
		} `json:"hits"`
	}
	deferred := object{"bool": object{"filter": []object{term("vector_retry_model", s.inferenceID), {"range": object{"vector_retry_at": object{"gt": "now"}}}}}}
	err := s.request(ctx, "/"+catalogAlias+"/_search", object{"size": 32, "seq_no_primary_term": true, "sort": []object{{"id": "asc"}}, "_source": []string{"title", "brand", "category_path", "subtitle", "attributes"}, "query": object{"bool": object{"must_not": []object{term("vector_model", s.inferenceID), deferred}}}}, &page)
	if err != nil {
		return err
	}
	rows := page.Hits.Rows
	if len(rows) == 0 {
		return nil
	}
	return s.enrichRows(lead, rows)
}

func (s *Service) enrichRows(lead context.Context, rows []enrichmentHit) error {
	// 每个子批独立限时，整轮服从选主上下文；慢拒绝不能耗尽后续单条的预算。
	ctx, cancel := context.WithTimeout(lead, 15*time.Second)
	defer cancel()
	texts := make([]string, len(rows))
	for i, row := range rows {
		d := row.Doc
		texts[i] = strings.Join([]string{d.Title, d.Brand, d.CategoryPath, d.Subtitle, strings.Join(d.Attributes, " ")}, " ")
	}
	vectors, err := s.embeddings(ctx, texts, "ingest")
	if err != nil && !errors.Is(err, errRejectedInput) {
		return err
	}
	if err != nil && len(rows) > 1 {
		mid := len(rows) / 2
		if err := s.enrichRows(lead, rows[:mid]); err != nil {
			return err
		}
		return s.enrichRows(lead, rows[mid:])
	}
	var body bytes.Buffer
	enc := json.NewEncoder(&body)
	for i, row := range rows {
		if _, ok := catalogRevision(row.Index); !ok || row.Term <= 0 {
			return fmt.Errorf("向量回填缺少有效索引代或版本")
		}
		if err := enc.Encode(object{"update": object{"_index": row.Index + "-write", "_id": row.ID, "if_seq_no": row.Seq, "if_primary_term": row.Term}}); err != nil {
			return err
		}
		var doc object
		if err != nil {
			doc = object{"vector_retry_model": s.inferenceID, "vector_retry_at": time.Now().UTC().Add(5 * time.Minute).Format(time.RFC3339Nano)}
		} else {
			doc = object{"vector_model": s.inferenceID, "vector": vectors[i]}
		}
		if err := enc.Encode(object{"doc": doc}); err != nil {
			return err
		}
	}
	writeErr := s.writeEnrichment(ctx, rows, body.Bytes())
	if err == nil || !errors.Is(writeErr, errStrictVectorMapping) {
		return writeErr
	}
	// 旧代使用 strict 映射。只通过读取时的专属写别名添加字段，随后原样重送同一次 CAS。
	var mappingAck struct {
		Acknowledged bool `json:"acknowledged"`
	}
	if err := s.elastic(ctx, http.MethodPut, "/"+rows[0].Index+"-write/_mapping", "application/json", []byte(`{"properties":{`+vectorRetryProperties+`}}`), &mappingAck); err != nil {
		return err
	}
	if !mappingAck.Acknowledged {
		return fmt.Errorf("向量退避字段映射未确认")
	}
	return s.writeEnrichment(ctx, rows, body.Bytes())
}

const vectorRetryProperties = `"vector_retry_model":{"type":"keyword"},"vector_retry_at":{"type":"date"}`

var errStrictVectorMapping = errors.New("向量回填被严格映射拒绝")

func (s *Service) writeEnrichment(ctx context.Context, rows []enrichmentHit, payload []byte) error {
	var ack struct {
		Items []struct {
			Update struct {
				ID     string `json:"_id"`
				Status int    `json:"status"`
				Error  struct {
					Type     string `json:"type"`
					CausedBy struct {
						Type string `json:"type"`
					} `json:"caused_by"`
				} `json:"error"`
			} `json:"update"`
		} `json:"items"`
	}
	if err := s.elastic(ctx, http.MethodPost, "/_bulk?require_alias=true&refresh=true", "application/x-ndjson", payload, &ack); err != nil {
		return err
	}
	if len(ack.Items) != len(rows) {
		return fmt.Errorf("缺少向量更新回执")
	}
	for i, item := range ack.Items {
		u := item.Update
		if u.ID == rows[i].ID && (u.Status == 200 || u.Status == 409 && u.Error.Type == "version_conflict_engine_exception" || u.Status == 404 && u.Error.Type == "document_missing_exception") {
			continue
		}
		if u.ID == rows[i].ID && u.Status == 400 && (u.Error.Type == "strict_dynamic_mapping_exception" || u.Error.CausedBy.Type == "strict_dynamic_mapping_exception") {
			return fmt.Errorf("%w: %s", errStrictVectorMapping, u.ID)
		}
		return fmt.Errorf("向量更新 %s 返回 HTTP %d (%s)", rows[i].ID, u.Status, u.Error.Type)
	}
	return nil
}

func (s *Service) mapping(writer string) []byte {
	vector := ""
	if s.inferenceID != "" {
		vector = vectorRetryProperties + `,"vector_model":{"type":"keyword"},"vector":{"type":"dense_vector","dims":` + strconv.Itoa(s.dimensions) + `,"index":true,"similarity":"cosine"},`
	}
	return []byte(fmt.Sprintf(mapping, writer, vector))
}

func (s *Service) hybrid(ctx context.Context, body object, q string) (object, bool) {
	// 查询有独立的推理预算，超时继续按原词检索。
	work, cancel := context.WithTimeout(ctx, 250*time.Millisecond)
	defer cancel()
	vectors, err := s.embeddings(work, []string{q}, "search")
	if err != nil {
		s.log.Warn("语义检索降级", "err", err)
		return body, false
	}
	hybrid := make(object, len(body))
	for k, v := range body {
		hybrid[k] = v
	}
	knn := object{"field": "vector", "query_vector": vectors[0], "k": 96, "num_candidates": 192, "filter": []object{body["post_filter"].(object), term("vector_model", s.inferenceID)}}
	hybrid["query"] = object{"bool": object{"should": []any{body["query"], object{"knn": knn}}, "minimum_should_match": 1}}
	// 识别预热期：至少一个匹配文档已由本版模型编码。
	aggs := make(object)
	for k, v := range body["aggs"].(object) {
		aggs[k] = v
	}
	aggs["vector_scope"] = object{"filter": term("vector_model", s.inferenceID)}
	hybrid["aggs"] = aggs
	return hybrid, true
}
