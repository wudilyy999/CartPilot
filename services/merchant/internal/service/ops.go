package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/Zesadv7/voyacart-agent/api/gen/merchant"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
)

func opsPage(req *merchant.OpsPageReq, statuses []string) (string, error) {
	p, n := int64(req.Page), int64(req.PageSize)
	if p < 1 || n < 1 || n > 100 || p*n > 10000 {
		return "", errs.Invalid("分页超出范围，请缩小查询条件")
	}
	if st := req.GetStatus(); st != "" && !slices.Contains(statuses, st) {
		return "", errs.InvalidField("status", "状态不合法")
	}
	q := strings.TrimSpace(req.GetQ())
	if len(q) > 256 {
		return "", errs.InvalidField("q", "搜索内容过长")
	}
	return q, nil
}

func (s *Service) ListOpsApplications(ctx context.Context, req *merchant.OpsPageReq) (*merchant.OpsApplicationsResp, error) {
	q, err := opsPage(req, []string{"pending_review", "approved", "rejected"})
	if err != nil {
		return nil, err
	}
	where := " WHERE status IN ('pending_review', 'approved', 'rejected')"
	var args []any
	if st := req.GetStatus(); st != "" {
		where = " WHERE status=?"
		args = append(args, st)
	}
	if q != "" {
		where += " AND (CAST(id AS CHAR)=? OR (status<>'rejected' AND (LOCATE(?, shop_name)>0 OR LOCATE(?, entity_name)>0)))"
		args = append(args, q, q, q)
	}
	out := &merchant.OpsApplicationsResp{Items: []*merchant.ApplicationSummary{}}
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM merchant_application"+where, args...).Scan(&out.Total); err != nil {
		return nil, fmt.Errorf("merchant: 统计运营入驻申请: %w", err)
	}
	// 历史驳回记录可能已被旧版草稿覆盖，运营只保留该记录的状态与审阅结果。
	rows, err := s.db.QueryContext(ctx, `SELECT id, IF(status='rejected','',entity_name), IF(status='rejected','',entity_type),
IF(status='rejected','',shop_name), status, version, IF(status='rejected',NULL,apply_category_ids), submitted_at
FROM merchant_application`+where+` ORDER BY submitted_at DESC, id DESC LIMIT ? OFFSET ?`,
		append(args, req.PageSize, (req.Page-1)*req.PageSize)...)
	if err != nil {
		return nil, fmt.Errorf("merchant: 查询运营入驻申请: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var item merchant.ApplicationSummary
		var categories []byte
		var submitted sql.NullTime
		if err := rows.Scan(&item.Id, &item.EntityName, &item.EntityType, &item.ShopName, &item.Status, &item.Version, &categories, &submitted); err != nil {
			return nil, err
		}
		if len(categories) > 0 {
			if err := json.Unmarshal(categories, &item.CategoryIds); err != nil {
				return nil, fmt.Errorf("merchant: 解析申请类目: %w", err)
			}
		}
		if submitted.Valid {
			ms := submitted.Time.UnixMilli()
			item.SubmittedAtMs = &ms
		}
		out.Items = append(out.Items, &item)
	}
	return out, rows.Err()
}

func (s *Service) GetOpsApplication(ctx context.Context, req *merchant.ByIdReq) (*merchant.Application, error) {
	app, err := s.loadApplication(ctx, req.Id)
	if err != nil {
		return nil, err
	}
	if app.Status == "draft" {
		return nil, errs.NotFound
	}
	if app.Status == "rejected" {
		app.Input = &merchant.ApplicationInput{}
	} else if app.Status != "pending_review" || !validLicenseKeys(app.GetInput().GetLicenseImages()) {
		// 旧 URL 可能带存储凭据，不能出现在运营详情或预览请求中。
		app.Input.LicenseImages = nil
	}
	return app, nil
}

func (s *Service) ListOpsShops(ctx context.Context, req *merchant.OpsPageReq) (*merchant.OpsShopsResp, error) {
	q, err := opsPage(req, []string{"active", "frozen", "terminated"})
	if err != nil {
		return nil, err
	}
	where := " WHERE 1=1"
	var args []any
	if st := req.GetStatus(); st != "" {
		where += " AND status=?"
		args = append(args, st)
	}
	if q != "" {
		where += " AND (LOCATE(?, name)>0 OR CAST(id AS CHAR)=?)"
		args = append(args, q, q)
	}
	out := &merchant.OpsShopsResp{Items: []*merchant.Shop{}}
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM shop"+where, args...).Scan(&out.Total); err != nil {
		return nil, fmt.Errorf("merchant: 统计平台店铺: %w", err)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, application_id, name, status, commission_plan_id, rating
FROM shop`+where+` ORDER BY id DESC LIMIT ? OFFSET ?`, append(args, req.PageSize, (req.Page-1)*req.PageSize)...)
	if err != nil {
		return nil, fmt.Errorf("merchant: 查询平台店铺: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var item merchant.Shop
		if err := rows.Scan(&item.Id, &item.ApplicationId, &item.Name, &item.Status, &item.CommissionPlanId, &item.Rating); err != nil {
			return nil, err
		}
		out.Items = append(out.Items, &item)
	}
	return out, rows.Err()
}
