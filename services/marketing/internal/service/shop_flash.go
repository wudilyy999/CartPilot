package service

import (
	"context"
	"database/sql"
	"errors"
	"github.com/Zesadv7/voyacart-agent/api/gen/marketing"
	"github.com/Zesadv7/voyacart-agent/api/gen/product"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
	"time"
)

func (s *Service) ListShopFlashSessions(ctx context.Context, req *marketing.ShopTemplatePage) (*marketing.FlashSessions, error) {
	if req.ShopId <= 0 || req.Offset < 0 || req.Limit < 1 || req.Limit > 100 {
		return nil, errs.Invalid("店铺或分页无效")
	}
	now := time.Now().UTC()
	out := &marketing.FlashSessions{Items: []*marketing.FlashSession{}, Total: new(int64)}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM flash_session WHERE end_at>?", now).Scan(out.Total); err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT s.id,s.start_at,s.end_at,s.register_deadline,s.campaign_title,
 (SELECT COUNT(*) FROM flash_activity_sku a WHERE a.session_id=s.id AND a.shop_id=?) FROM flash_session s
 WHERE s.end_at>? ORDER BY s.start_at,s.id LIMIT ? OFFSET ?`, req.ShopId, now, req.Limit, req.Offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		v := &marketing.FlashSession{Input: new(marketing.FlashSessionInput), Registered: new(int32)}
		var start, end, deadline time.Time
		if err := rows.Scan(&v.Id, &start, &end, &deadline, &v.Input.CampaignTitle, v.Registered); err != nil {
			return nil, err
		}
		v.Input.StartAtMs, v.Input.EndAtMs, v.Input.RegisterDeadlineMs = start.UnixMilli(), end.UnixMilli(), deadline.UnixMilli()
		out.Items = append(out.Items, v)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, tx.Commit()
}

const registrationColumns = `SELECT a.id,a.session_id,a.sku_id,a.shop_id,a.flash_price_cents,a.total,a.per_user_limit,
 COALESCE(a.decision,CASE WHEN a.status='allocating' THEN 'allocating' WHEN a.status='rejected' THEN 'rejected' WHEN a.status IN ('active','approved','frozen') THEN 'approved'
 WHEN a.status IN ('returning','ended') THEN 'closed' ELSE 'pending' END),COALESCE(NULLIF(a.reject_reason,''),a.reason),
 COALESCE(NULLIF(a.sku_title,''),CONCAT('SKU ',a.sku_id)),COALESCE(a.spec_label,''),COALESCE(a.image,''),a.price_cents,
 COALESCE(NULLIF(a.shop_name,''),CONCAT('店铺 ',a.shop_id)),s.start_at,s.end_at,s.register_deadline,s.campaign_title,a.status
 FROM flash_activity_sku a JOIN flash_session s ON s.id=a.session_id`

func scanRegistration(row interface{ Scan(...any) error }) (*marketing.FlashRegistrationRow, string, error) {
	var transferStatus string
	in := new(marketing.FlashRegistration)
	session := &marketing.FlashSession{Input: new(marketing.FlashSessionInput)}
	v := &marketing.FlashRegistrationRow{Input: in, Session: session}
	var start, end, deadline time.Time
	err := row.Scan(&v.Id, &in.SessionId, &in.SkuId, &in.ShopId, &in.FlashPriceCents, &in.Total, &in.PerUserLimit, &v.Status, &v.RejectReason, &v.Title, &v.SpecLabel, &v.Image, &v.PriceCents, &v.ShopName, &start, &end, &deadline, &session.Input.CampaignTitle, &transferStatus)
	session.Id = in.SessionId
	session.Input.StartAtMs, session.Input.EndAtMs, session.Input.RegisterDeadlineMs = start.UnixMilli(), end.UnixMilli(), deadline.UnixMilli()
	return v, transferStatus, err
}
func (s *Service) ListShopFlashRegistrations(ctx context.Context, req *marketing.ShopTemplatePage) (*marketing.FlashRegistrationRows, error) {
	return s.registrationPage(ctx, "a.shop_id=?", req.ShopId, req.Offset, req.Limit)
}
func (s *Service) ListSessionRegistrations(ctx context.Context, req *marketing.SessionRegistrationPage) (*marketing.FlashRegistrationRows, error) {
	return s.registrationPage(ctx, "a.session_id=?", req.SessionId, req.Offset, req.Limit)
}
func (s *Service) registrationPage(ctx context.Context, scope string, id int64, offset, limit int32) (*marketing.FlashRegistrationRows, error) {
	if id <= 0 || offset < 0 || limit < 1 || limit > 100 {
		return nil, errs.Invalid("报名分页参数无效")
	}
	out := &marketing.FlashRegistrationRows{Items: []*marketing.FlashRegistrationRow{}}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM flash_activity_sku a WHERE "+scope, id).Scan(&out.Total); err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, registrationColumns+" WHERE "+scope+" ORDER BY a.id DESC LIMIT ? OFFSET ?", id, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		v, _, err := scanRegistration(rows)
		if err != nil {
			return nil, err
		}
		out.Items = append(out.Items, v)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, tx.Commit()
}

func (s *Service) SubmitShopFlash(ctx context.Context, req *marketing.ShopFlashInput) (*marketing.FlashRegistrationRow, error) {
	in := req.Registration
	if in == nil || in.ShopId <= 0 || in.SkuId <= 0 || in.SessionId <= 0 || in.FlashPriceCents <= 0 || in.Total < 1 || in.Total > 10000 || in.PerUserLimit < 1 || in.PerUserLimit > 5 || req.RequestId == "" || len(req.RequestId) > 64 {
		return nil, errs.Invalid("秒杀报名参数无效")
	}
	// 先查原请求。库存服务超时或商品下架后仍能用同一活动号恢复。
	load := func() (*marketing.FlashRegistrationRow, string, error) {
		return scanRegistration(s.db.QueryRowContext(ctx, registrationColumns+" WHERE a.request_id=?", req.RequestId))
	}
	replay := func() (*marketing.FlashRegistrationRow, error) {
		v, status, err := load()
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		if *v.Input != *in {
			return nil, errs.IdempotencyReused
		}
		if status == "allocating" {
			if err := s.Flash.resumeTransfer(ctx, v.Id); err != nil {
				return nil, err
			}
			v, status, err = load()
			if err != nil {
				return nil, err
			}
		}
		if status == "rejected" {
			return nil, errs.Business(v.RejectReason, "库存服务拒绝划拨")
		}
		return v, nil
	}
	if v, err := replay(); v != nil || err != nil {
		return v, err
	}
	skus, err := s.GetSkus(ctx, &product.GetSkusReq{SkuIds: []int64{in.SkuId}})
	if err != nil {
		return nil, err
	}
	if len(skus.Items) == 0 || skus.Items[0].ShopId != in.ShopId {
		return nil, errs.NotFound
	}
	sk := skus.Items[0]
	if in.FlashPriceCents >= sk.PriceCents {
		return nil, errs.InvalidField("flash_price_cents", "须低于当前日常价")
	}
	id, err := s.ids.Next()
	if err != nil {
		return nil, err
	}
	err = store.Tx(ctx, s.db, func(tx *sql.Tx) error {
		var deadline time.Time
		err := tx.QueryRowContext(ctx, "SELECT register_deadline FROM flash_session WHERE id=? FOR SHARE", in.SessionId).Scan(&deadline)
		if errors.Is(err, sql.ErrNoRows) {
			return errs.NotFound
		}
		if err != nil {
			return err
		}
		if !time.Now().Before(deadline) {
			return errs.Business("REGISTRATION_CLOSED", "报名已截止")
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO flash_activity_sku(id,session_id,sku_id,shop_id,flash_price_cents,total,per_user_limit,status,request_id,
 sku_title,spec_label,image,price_cents,shop_name) VALUES(?,?,?,?,?,?,?,'allocating',?,?,?,?,?,?)`, id, in.SessionId, in.SkuId, in.ShopId, in.FlashPriceCents, in.Total, in.PerUserLimit, req.RequestId, sk.Title, sk.GetSpecLabel(), sk.Image, sk.PriceCents, sk.GetShopName())
		return err
	})
	if err != nil && !store.IsDuplicate(err) && !errs.Is(err, errs.Business("REGISTRATION_CLOSED", "")) {
		return nil, err
	}
	if v, replayErr := replay(); v != nil || replayErr != nil {
		return v, replayErr
	}
	if err != nil && !store.IsDuplicate(err) {
		return nil, err
	}
	return nil, errs.Conflict("registered")
}
