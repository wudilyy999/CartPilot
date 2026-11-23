package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/product"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/opsapi"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
)

const searchDocumentSelect = `SELECT p.id,p.title,p.brand,p.subtitle,c.id,c.name,c.path,p.source,
 COALESCE((SELECT MIN(k.price_cents) FROM sku k WHERE k.spu_id=p.id AND k.status='active'),0),
 p.rating_avg,p.sales_count,EXISTS(SELECT 1 FROM sku k WHERE k.spu_id=p.id AND k.status='active' AND k.available>0),
 p.created_at,d.attributes,c.attribute_template
 FROM spu p JOIN shop s ON s.id=p.shop_id AND s.status='active'
 JOIN category c ON c.id=p.category_id LEFT JOIN spu_detail d ON d.spu_id=p.id
 WHERE p.status='on_sale'`

func (s *Service) ListSearchDocuments(ctx context.Context, req *product.SearchDocumentsReq) (*product.SearchDocuments, error) {
	if req.GetAfterId() < 0 {
		return nil, errs.InvalidField("after_id", "游标不能为负数")
	}
	rows, err := s.db.QueryContext(ctx, searchDocumentSelect+` AND p.id>? ORDER BY p.id LIMIT 200`, req.GetAfterId())
	if err != nil {
		return nil, fmt.Errorf("product: 读取搜索索引投影: %w", err)
	}
	items, err := scanSearchDocuments(rows)
	if err != nil {
		return nil, err
	}
	return &product.SearchDocuments{Items: items}, nil
}

func scanSearchDocuments(rows *sql.Rows) ([]*product.SearchDocument, error) {
	defer rows.Close()
	out := []*product.SearchDocument{}
	for rows.Next() {
		var doc product.SearchDocument
		var created time.Time
		var attributes, template []byte
		if err := rows.Scan(&doc.Id, &doc.Title, &doc.Brand, &doc.Subtitle, &doc.CategoryId,
			&doc.CategoryName, &doc.CategoryPath, &doc.Kind, &doc.PriceCents, &doc.Rating,
			&doc.Sales, &doc.InStock, &created, &attributes, &template); err != nil {
			return nil, err
		}
		doc.CreatedAtMs = created.UnixMilli()
		if len(attributes) > 0 {
			if err := json.Unmarshal(attributes, &doc.Attributes); err != nil {
				return nil, fmt.Errorf("product: 商品 %d 索引属性: %w", doc.Id, err)
			}
		}
		if len(template) > 0 && len(doc.Attributes) > 0 {
			var attributes []opsapi.CategoryAttribute
			if err := json.Unmarshal(template, &attributes); err != nil {
				return nil, fmt.Errorf("product: 类目 %d 索引属性模板: %w", doc.CategoryId, err)
			}
			multiple := map[string]bool{}
			excluded := map[string]bool{}
			for _, attribute := range attributes {
				multiple[attribute.Name] = attribute.InputType == "multi_select"
				excluded[attribute.Name] = attribute.Filterable != nil && !*attribute.Filterable
			}
			values := make([]*product.Attr, 0, len(doc.Attributes))
			for _, attribute := range doc.Attributes {
				if excluded[attribute.Name] {
					continue
				}
				if !multiple[attribute.Name] {
					values = append(values, attribute)
					continue
				}
				for _, option := range strings.Split(attribute.Value, ",") {
					values = append(values, &product.Attr{Name: attribute.Name, Value: option})
				}
			}
			doc.Attributes = values
		}
		if doc.Attributes == nil {
			doc.Attributes = []*product.Attr{}
		}
		out = append(out, &doc)
	}
	return out, rows.Err()
}

// GetSearchWatermark 只返回已经提交的日志上界。
func (s *Service) GetSearchWatermark(ctx context.Context, _ *product.Empty) (*product.SearchWatermark, error) {
	return searchWatermark(ctx, s.db)
}

func searchWatermark(ctx context.Context, db store.Querier) (*product.SearchWatermark, error) {
	var watermark product.SearchWatermark
	if err := db.QueryRowContext(ctx, `SELECT epoch,floor_seq,COALESCE((SELECT MAX(seq) FROM search_change),0)
 FROM search_change_lock WHERE id=1`).Scan(&watermark.Epoch, &watermark.FloorSeq, &watermark.Seq); err != nil {
		return nil, err
	}
	return &watermark, nil
}

func (s *Service) ListSearchChanges(ctx context.Context, req *product.SearchChangesReq) (*product.SearchChanges, error) {
	if req.AfterSeq < 0 || req.ThroughSeq < req.AfterSeq {
		return nil, errs.InvalidField("after_seq", "变更游标范围不合法")
	}
	// 同一快照读取日志和当前公开投影，重复事件只需写一次最新商品。
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	watermark, err := searchWatermark(ctx, tx)
	if err != nil {
		return nil, err
	}
	out := &product.SearchChanges{NextSeq: req.AfterSeq, Items: []*product.SearchChange{}, Watermark: watermark}
	if req.IsSetEpoch() && req.GetEpoch() != watermark.Epoch || req.AfterSeq < watermark.FloorSeq || req.ThroughSeq > watermark.Seq {
		// 与日志在同一快照检查保留范围，防止回收或恢复发生在两次 RPC 之间。
		return out, tx.Commit()
	}
	rows, err := tx.QueryContext(ctx, `SELECT seq,spu_id FROM search_change WHERE seq>? AND seq<=? ORDER BY seq LIMIT 200`, req.AfterSeq, req.ThroughSeq)
	if err != nil {
		return nil, err
	}
	byID := map[int64]*product.SearchChange{}
	ids := []int64{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&out.NextSeq, &id); err != nil {
			rows.Close()
			return nil, err
		}
		if _, seen := byID[id]; !seen {
			change := &product.SearchChange{SpuId: id}
			byID[id] = change
			out.Items = append(out.Items, change)
			ids = append(ids, id)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(ids) > 0 {
		rows, err := tx.QueryContext(ctx, searchDocumentSelect+` AND p.id IN (`+placeholders(len(ids))+`)`, int64Args(ids)...)
		if err != nil {
			return nil, err
		}
		docs, err := scanSearchDocuments(rows)
		if err != nil {
			return nil, err
		}
		for _, doc := range docs {
			byID[doc.Id].Document = doc
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return out, nil
}

// TrimSearchChanges 每次至多删除 1000 条旧日志，保留最近 10 万个编号。
// 与日志写入共享提交锁，删除和推进下界同事务；滞后消费者检测下界后重建。
func (s *Service) TrimSearchChanges(ctx context.Context) error {
	return s.writeTx(ctx, func(tx *sql.Tx) error {
		var floor int64
		if err := tx.QueryRowContext(ctx, `SELECT floor_seq FROM search_change_lock WHERE id=1 FOR UPDATE`).Scan(&floor); err != nil {
			return err
		}
		var through sql.NullInt64
		if err := tx.QueryRowContext(ctx, `SELECT MAX(seq) FROM (
 SELECT seq FROM search_change WHERE seq<=(SELECT COALESCE(MAX(seq),0)-100000 FROM search_change)
 ORDER BY seq LIMIT 1000) AS oldest`).Scan(&through); err != nil {
			return err
		}
		if !through.Valid || through.Int64 <= floor {
			return nil
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM search_change WHERE seq<=?`, through.Int64); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE search_change_lock SET floor_seq=? WHERE id=1`, through.Int64)
		return err
	})
}
