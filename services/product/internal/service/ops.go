package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/product"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
)

func (s *Service) ListOpsProducts(ctx context.Context, req *product.OpsProductsReq) (*product.OpsProductsResp, error) {
	p, n := int64(req.Page), int64(req.PageSize)
	if p < 1 || n < 1 || n > 100 || p*n > 10000 {
		return nil, errs.Invalid("分页超出范围，请缩小查询条件")
	}
	q := strings.TrimSpace(req.GetQ())
	if len(q) > 256 {
		return nil, errs.InvalidField("q", "搜索内容过长")
	}
	where, args := " WHERE 1=1", []any{}
	if req.IsSetShopId() {
		if req.GetShopId() <= 0 {
			return nil, errs.InvalidField("shop_id", "店铺编号不合法")
		}
		where += " AND p.shop_id=?"
		args = append(args, req.GetShopId())
	}
	if st := req.GetStatus(); st != "" {
		if !slices.Contains(productStatuses, st) {
			return nil, errs.InvalidField("status", "商品状态不合法")
		}
		where += " AND p.status=?"
		args = append(args, st)
	}
	const initial = "p.status='auditing'"
	const revision = "(p.status IN ('on_sale','in_warehouse','taken_down') AND d.spu_id IS NOT NULL)"
	kind := req.GetAuditKind()
	switch kind {
	case "":
	case "all":
		where += " AND (" + initial + " OR " + revision + ")"
	case "new":
		where += " AND " + initial
	case "revision":
		where += " AND " + revision
	default:
		return nil, errs.InvalidField("audit_kind", "需要 all、new 或 revision")
	}
	title, brand, image, category, updated := "p.title", "p.brand", "p.main_image", "p.category_id", "p.updated_at"
	if kind != "" {
		title, brand = "COALESCE(d.title,p.title)", "COALESCE(d.brand,p.brand)"
		image, category = "COALESCE(JSON_UNQUOTE(JSON_EXTRACT(d.images,'$[0]')),p.main_image)", "COALESCE(d.category_id,p.category_id)"
		updated = "COALESCE(d.submitted_at,p.updated_at)"
	}
	if q != "" {
		where += " AND (LOCATE(?, " + title + ")>0 OR LOCATE(?, " + brand + ")>0 OR CAST(p.id AS CHAR)=?)"
		args = append(args, q, q, q)
	}
	const source = " FROM spu p LEFT JOIN spu_draft d ON d.spu_id=p.id"
	out := &product.OpsProductsResp{Items: []*product.OpsProductRow{}}
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*)"+source+where, args...).Scan(&out.Total); err != nil {
		return nil, fmt.Errorf("product: 统计运营商品: %w", err)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT p.id, p.shop_id, COALESCE(s.name,''), `+title+","+brand+","+image+`, COALESCE(c.name,''),
p.status, p.sales_count, p.reject_reason, `+updated+`, d.spu_id IS NOT NULL,
(SELECT MIN(k.price_cents) FROM sku k WHERE k.spu_id=p.id AND k.status='active'),
(SELECT MAX(k.price_cents) FROM sku k WHERE k.spu_id=p.id AND k.status='active')`+source+
		" LEFT JOIN shop s ON s.id=p.shop_id LEFT JOIN category c ON c.id="+category+where+
		" ORDER BY "+updated+" DESC, p.id DESC LIMIT ? OFFSET ?", append(args, n, (p-1)*n)...)
	if err != nil {
		return nil, fmt.Errorf("product: 查询运营商品: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var row product.OpsProductRow
		var updatedAt time.Time
		var reason string
		var low, high sql.NullInt64
		if err := rows.Scan(&row.Id, &row.ShopId, &row.ShopName, &row.Title, &row.Brand, &row.Image, &row.Category, &row.Status,
			&row.Sales, &reason, &updatedAt, &row.PendingReview, &low, &high); err != nil {
			return nil, err
		}
		row.UpdatedAtMs = updatedAt.UnixMilli()
		if reason != "" {
			row.RejectReason = &reason
		}
		if low.Valid {
			row.MinPriceCents, row.MaxPriceCents = &low.Int64, &high.Int64
		}
		if kind != "" {
			auditKind := "new"
			if row.Status != "auditing" {
				auditKind = "revision"
			}
			row.AuditKind = &auditKind
		}
		out.Items = append(out.Items, &row)
	}
	return out, rows.Err()
}

// 审核员查看的商品、规格、修改稿和版本来自同一个一致性快照。
func (s *Service) GetOpsAuditProduct(ctx context.Context, req *product.GetReq) (*product.ProductEdit, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return nil, err
	}
	var shopID int64
	var item *product.ProductEdit
	err = tx.QueryRowContext(ctx, "SELECT shop_id FROM spu WHERE id=?", req.GetId()).Scan(&shopID)
	if err == nil {
		item, err = loadEdit(ctx, tx, shopID, req.GetId())
	} else if errors.Is(err, sql.ErrNoRows) {
		err = errs.NotFound
	}
	if err := errors.Join(err, tx.Rollback()); err != nil {
		return nil, err
	}
	if item.Status != "auditing" && item.PendingReview == nil {
		return nil, errs.Conflict(item.Status)
	}
	return item, nil
}
