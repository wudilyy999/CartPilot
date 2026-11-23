package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/opsapi"
)

type opsCategory struct {
	ID         string                     `json:"id"`
	Parent     string                     `json:"parent_id"`
	Level      int                        `json:"level"`
	Name       string                     `json:"name"`
	Rate       int                        `json:"commission_rate_bp"`
	Count      int                        `json:"product_count"`
	Attributes []opsapi.CategoryAttribute `json:"attributes,omitempty"`
	Children   []*opsCategory             `json:"children,omitempty"`
}

func (s *Service) categoryTree(ctx context.Context) (any, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT c.id,c.parent_id,c.level,c.name,c.commission_rate_bp,c.attribute_template,
 (SELECT COUNT(*) FROM spu p WHERE p.category_id=c.id AND p.status='on_sale') FROM category c ORDER BY level,sort,id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	byID := map[string]*opsCategory{}
	roots := []*opsCategory{}
	for rows.Next() {
		var node opsCategory
		var attrs []byte
		if err := rows.Scan(&node.ID, &node.Parent, &node.Level, &node.Name, &node.Rate, &attrs, &node.Count); err != nil {
			return nil, err
		}
		if len(attrs) > 0 {
			if err := json.Unmarshal(attrs, &node.Attributes); err != nil {
				return nil, err
			}
		}
		for i := range node.Attributes {
			if node.Attributes[i].Filterable == nil {
				v := true
				node.Attributes[i].Filterable = &v
			}
		}
		byID[node.ID] = &node
		if p := byID[node.Parent]; p != nil {
			p.Children = append(p.Children, &node)
			for p != nil {
				p.Count += node.Count
				p = byID[p.Parent]
			}
		} else {
			roots = append(roots, &node)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	rows, err = tx.QueryContext(ctx, `SELECT category_id,rate_bp,created_at,actor_id FROM category_operation WHERE rate_bp IS NOT NULL ORDER BY created_at DESC,request_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	history := map[string][]map[string]any{}
	for rows.Next() {
		var id, actor string
		var rate int
		var at time.Time
		if err := rows.Scan(&id, &rate, &at, &actor); err != nil {
			return nil, err
		}
		history[id] = append(history[id], map[string]any{"rate_bp": rate, "effective_at": at, "actor": actor})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return map[string]any{"items": roots, "commission_history": history}, tx.Commit()
}

func (s *Service) CategoryOps(ctx context.Context, op string, actor int64, body []byte) (any, error) {
	if op == "category-list" {
		return s.categoryTree(ctx)
	}
	var in opsapi.CategoryChange
	if err := json.Unmarshal(body, &in); err != nil {
		return nil, errs.Invalid("类目参数格式错误")
	}
	if in.RequestID == "" || in.ID <= 0 {
		return nil, errs.Invalid("缺少请求号或类目编号")
	}
	id := in.ID
	err := s.writeTx(ctx, func(tx *sql.Tx) error {
		// 按固定 ID 顺序锁定类目树，让子类新增与上级调佣串行，避免新增类目继承旧费率。
		rows, err := tx.QueryContext(ctx, "SELECT id FROM category ORDER BY id FOR UPDATE")
		if err != nil {
			return err
		}
		for rows.Next() {
			var locked int64
			if err := rows.Scan(&locked); err != nil {
				rows.Close()
				return err
			}
		}
		if err := rows.Err(); err != nil {
			return err
		}
		rows.Close()
		err = tx.QueryRowContext(ctx, "SELECT category_id FROM category_operation WHERE request_id=?", in.RequestID).Scan(&id)
		if err == nil {
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		var level, rate int
		var parent int64
		var path, name string
		err = tx.QueryRowContext(ctx, "SELECT parent_id,level,name,path,commission_rate_bp FROM category WHERE id=?", in.ID).Scan(&parent, &level, &name, &path, &rate)
		if errors.Is(err, sql.ErrNoRows) {
			return errs.NotFound
		}
		if err != nil {
			return err
		}
		switch op {
		case "category-create", "category-rename":
			in.Name = strings.TrimSpace(in.Name)
			if in.Name == "" || utf8.RuneCountInString(in.Name) > 20 {
				return errs.Invalid("类目名须为 1–20 字")
			}
			siblingParent := parent
			if op == "category-create" {
				siblingParent = in.ID
			}
			var duplicate bool
			if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM category WHERE parent_id=? AND name=? AND id<>?)", siblingParent, in.Name, in.ID).Scan(&duplicate); err != nil {
				return err
			}
			if duplicate {
				return errs.Conflict("同级类目已存在")
			}
			if op == "category-create" {
				if level >= 3 {
					return errs.Invalid("最多三级类目")
				}
				id, err = s.ids.Next()
				if err != nil {
					return err
				}
				if path == "" {
					path = name
				}
				_, err = tx.ExecContext(ctx, `INSERT INTO category(id,parent_id,level,name,path,commission_rate_bp) VALUES(?,?,?,?,?,?)`, id, in.ID, level+1, in.Name, path+"/"+in.Name, rate)
			} else {
				if level == 1 {
					return errs.Invalid("一级类目不可改名")
				}
				var parentPath string
				if err := tx.QueryRowContext(ctx, "SELECT IF(path='',name,path) FROM category WHERE id=?", parent).Scan(&parentPath); err != nil {
					return err
				}
				newPath := parentPath + "/" + in.Name
				_, err = tx.ExecContext(ctx, "UPDATE category SET name=?,path=? WHERE id=?", in.Name, newPath, id)
				if err != nil {
					return err
				}
				_, err = tx.ExecContext(ctx, "UPDATE category SET path=CONCAT(?,'/',name) WHERE parent_id=?", newPath, id)
			}
		case "category-commission":
			if level != 1 || in.Rate == nil || *in.Rate < 0 || *in.Rate > 3000 {
				return errs.Invalid("一级类目佣金必须在 0–30% 之间")
			}
			_, err = tx.ExecContext(ctx, `UPDATE category c LEFT JOIN category p ON p.id=c.parent_id SET c.commission_rate_bp=? WHERE c.id=? OR c.parent_id=? OR p.parent_id=?`, *in.Rate, id, id, id)
		case "category-attributes":
			if level != 3 {
				return errs.Invalid("属性模板须挂在三级类目")
			}
			if err := validateCategoryTemplate(in.Attributes); err != nil {
				return err
			}
			var template any
			if len(in.Attributes) > 0 {
				b, err := json.Marshal(in.Attributes)
				if err != nil {
					return err
				}
				template = b
			}
			_, err = tx.ExecContext(ctx, "UPDATE category SET attribute_template=? WHERE id=?", template, id)
		default:
			return errs.NotFound
		}
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, "INSERT INTO category_operation(request_id,category_id,actor_id,rate_bp) VALUES(?,?,?,?)", in.RequestID, id, actor, in.Rate)
		return err
	})
	if err != nil {
		return nil, err
	}
	return map[string]string{"id": strconv.FormatInt(id, 10)}, nil
}

func validateCategoryTemplate(attrs []opsapi.CategoryAttribute) error {
	if len(attrs) > 50 {
		return errs.Invalid("属性最多 50 项")
	}
	names := map[string]bool{}
	for _, a := range attrs {
		if strings.TrimSpace(a.Name) == "" || a.Name != strings.TrimSpace(a.Name) || utf8.RuneCountInString(a.Name) > 64 || names[a.Name] || !slices.Contains([]string{"text", "select", "multi_select", "number"}, a.InputType) {
			return errs.Invalid("属性名称或类型不合法")
		}
		names[a.Name] = true
		choice := a.InputType == "select" || a.InputType == "multi_select"
		if choice != (len(a.Options) > 0) || len(a.Options) > 100 {
			return errs.Invalid("选择型属性需设置可选值")
		}
		seen := map[string]bool{}
		for _, v := range a.Options {
			if v == "" || v != strings.TrimSpace(v) || strings.Contains(v, ",") || seen[v] || utf8.RuneCountInString(v) > 100 {
				return errs.Invalid("可选值重复或格式不合法")
			}
			seen[v] = true
		}
	}
	return nil
}
