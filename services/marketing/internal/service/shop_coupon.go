package service

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Zesadv7/voyacart-agent/api/gen/marketing"
	"github.com/Zesadv7/voyacart-agent/api/gen/product"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"golang.org/x/sync/errgroup"
)

func (s *Service) CreateShopTemplate(ctx context.Context, in *marketing.TemplateInput) (*marketing.ShopTemplateRow, error) {
	operation := in.GetOperationId()
	if _, err := hex.DecodeString(operation); err != nil || len(operation) != 32 || in.Issuer != "shop" || in.ShopId <= 0 {
		return nil, errs.Invalid("店铺或请求号不合法")
	}
	if in.Total < 1 || in.Total > 1000000 || in.PerUserLimit < 1 || int64(in.PerUserLimit) > in.Total ||
		in.ThresholdCents < 0 || in.ThresholdCents > 100000000 || in.Value < 1 || in.Value > 100000000 ||
		in.Type != "full_reduction" && in.Type != "discount" || in.Type == "discount" && in.Value >= 1000 ||
		in.MaxDiscountCents != 0 || in.ValidFromMs <= 0 || in.ValidToMs <= in.ValidFromMs ||
		in.ValidToMs-in.ValidFromMs > (366*24*time.Hour).Milliseconds() ||
		strings.TrimSpace(in.GetCampaignTitle()) == "" || utf8.RuneCountInString(in.GetCampaignTitle()) > 80 {
		return nil, errs.Invalid("优惠规则、发行量、名称或有效期不合法")
	}
	ids := slices.Clone(in.GetProductIds())
	slices.Sort(ids)
	ids = slices.Compact(ids)
	if len(ids) > 100 || len(ids) > 0 && ids[0] <= 0 {
		return nil, errs.InvalidField("product_ids", "适用商品须为有效 SPU，最多 100 件")
	}
	// 先查原请求，重放时即使商品已下架也返回原范围与模板。
	row, err := scanTemplate(s.db.QueryRowContext(ctx, `SELECT `+templateColumns+` FROM coupon_template t WHERE t.operation_id=?`, operation))
	if errors.Is(err, sql.ErrNoRows) {
		var scope []byte
		if len(ids) > 0 {
			group, lookupCtx := errgroup.WithContext(ctx)
			group.SetLimit(8)
			for _, id := range ids {
				group.Go(func() error {
					p, err := s.GetProduct(lookupCtx, &product.GetReq{Id: id})
					if errs.Is(err, errs.NotFound) || err == nil && p.GetShop().GetId() != in.ShopId {
						return errs.InvalidField("product_ids", "适用商品须为本店在售商品")
					}
					return err
				})
			}
			if err := group.Wait(); err != nil {
				return nil, err
			}
			scope, err = json.Marshal(ids)
			if err != nil {
				return nil, err
			}
		}
		id, idErr := s.ids.Next()
		if idErr != nil {
			return nil, idErr
		}
		now := time.Now().UTC()
		if _, err = s.db.ExecContext(ctx, `INSERT INTO coupon_template
(id,issuer,shop_id,type,threshold_cents,value,total,per_user_limit,valid_from,valid_to,status,created_at,updated_at,campaign_title,operation_id,scope)
VALUES (?,'shop',?,?,?,?,?,?,?,?,'active',?,?,?,?,?) ON DUPLICATE KEY UPDATE id=id`,
			id, in.ShopId, in.Type, in.ThresholdCents, in.Value, in.Total, in.PerUserLimit,
			time.UnixMilli(in.ValidFromMs).UTC(), time.UnixMilli(in.ValidToMs).UTC(), now, now, in.CampaignTitle, operation, scope); err != nil {
			return nil, err
		}
		row, err = scanTemplate(s.db.QueryRowContext(ctx, `SELECT `+templateColumns+` FROM coupon_template t WHERE t.operation_id=?`, operation))
	}
	if err != nil {
		return nil, err
	}
	v := row.Input
	if v.Issuer != "shop" || v.ShopId != in.ShopId || !slices.Equal(v.GetProductIds(), ids) || v.Type != in.Type || v.ThresholdCents != in.ThresholdCents || v.Value != in.Value || v.Total != in.Total ||
		v.PerUserLimit != in.PerUserLimit || v.ValidFromMs != in.ValidFromMs || v.ValidToMs != in.ValidToMs || v.GetCampaignTitle() != in.GetCampaignTitle() {
		return nil, errs.New(409, "PAYLOAD_MISMATCH", "同一请求号已有不同店铺券")
	}
	ref := &marketing.ShopTemplateRef{ShopId: in.ShopId, Id: row.Id}
	return s.shopTemplate(ctx, ref)
}

func (s *Service) shopTemplate(ctx context.Context, ref *marketing.ShopTemplateRef) (*marketing.ShopTemplateRow, error) {
	var used int64
	t, err := scanTemplate(s.db.QueryRowContext(ctx, `SELECT `+templateColumns+`,
 (SELECT COUNT(*) FROM user_coupon c WHERE c.template_id=t.id AND c.status='used')
 FROM coupon_template t WHERE t.issuer='shop' AND t.shop_id=? AND t.id=?`, ref.ShopId, ref.Id), &used)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errs.NotFound
	}
	if err != nil {
		return nil, err
	}
	return &marketing.ShopTemplateRow{Template: t, Used: used}, nil
}

func (s *Service) ListShopTemplates(ctx context.Context, req *marketing.ShopTemplatePage) (*marketing.ShopTemplates, error) {
	if req.ShopId <= 0 || req.Limit < 1 || req.Limit > 100 || req.Offset < 0 || req.Offset >= 1000000 {
		return nil, errs.Invalid("店铺或分页不合法")
	}
	out := &marketing.ShopTemplates{Items: []*marketing.ShopTemplateRow{}}
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM coupon_template WHERE issuer='shop' AND shop_id=?`, req.ShopId).Scan(&out.Total); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+templateColumns+`,
 (SELECT COUNT(*) FROM user_coupon c WHERE c.template_id=t.id AND c.status='used')
 FROM coupon_template t WHERE t.issuer='shop' AND t.shop_id=? ORDER BY t.id DESC LIMIT ? OFFSET ?`, req.ShopId, req.Limit, req.Offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var used int64
		t, err := scanTemplate(rows, &used)
		if err != nil {
			return nil, err
		}
		out.Items = append(out.Items, &marketing.ShopTemplateRow{Template: t, Used: used})
	}
	return out, rows.Err()
}

func (s *Service) StopShopTemplate(ctx context.Context, ref *marketing.ShopTemplateRef) (*marketing.ShopTemplateRow, error) {
	if _, err := s.db.ExecContext(ctx, `UPDATE coupon_template SET status='ended',updated_at=UTC_TIMESTAMP(3)
 WHERE issuer='shop' AND shop_id=? AND id=? AND status IN ('draft','active')`, ref.ShopId, ref.Id); err != nil {
		return nil, err
	}
	return s.shopTemplate(ctx, ref)
}

func (s *Service) GetShopTemplateStats(ctx context.Context, ref *marketing.ShopTemplateRef) (*marketing.ShopTemplateStats, error) {
	row, err := s.shopTemplate(ctx, ref)
	if err != nil {
		return nil, err
	}
	out := &marketing.ShopTemplateStats{Claimed: row.Template.Claimed, Used: row.Used, Daily: []*marketing.ShopTemplateDay{}, ProductIds: row.Template.Input.GetProductIds()}
	now := time.Now().UTC().Add(8 * time.Hour)
	since := time.Date(now.Year(), now.Month(), now.Day(), 16, 0, 0, 0, time.UTC).AddDate(0, 0, -30)
	rows, err := s.db.QueryContext(ctx, `SELECT date,SUM(claimed),SUM(used) FROM (
 SELECT DATE_FORMAT(DATE_ADD(created_at,INTERVAL 8 HOUR),'%Y-%m-%d') date,COUNT(*) claimed,0 used
 FROM user_coupon WHERE template_id=? AND created_at>=? GROUP BY date
 UNION ALL
 SELECT DATE_FORMAT(DATE_ADD(updated_at,INTERVAL 8 HOUR),'%Y-%m-%d') date,0 claimed,COUNT(*) used
 FROM user_coupon WHERE template_id=? AND status='used' AND updated_at>=? GROUP BY date
 ) buckets GROUP BY date ORDER BY date`, ref.Id, since, ref.Id, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		d := &marketing.ShopTemplateDay{}
		if err := rows.Scan(&d.Date, &d.Claimed, &d.Used); err != nil {
			return nil, err
		}
		out.Daily = append(out.Daily, d)
	}
	return out, rows.Err()
}
