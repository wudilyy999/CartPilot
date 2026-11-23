package service

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Zesadv7/voyacart-agent/api/gen/product"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
)

// 申诉成功后保留店铺处理记录，公开列表仍只读 visible。
const shopReviewJoin = " FROM review r JOIN spu p ON p.id=r.spu_id"
const shopReviewScope = " WHERE p.shop_id=? AND (" + visibleReview + " OR (r.status='hidden' AND r.appeal_status='accepted'))"
const shopReviewFields = `SELECT r.id,p.title,p.main_image,COALESCE(sk.spec,'{}'),COALESCE(d.spec_dims,'[]'),
 IF(r.anonymous,'匿名用户','买家'),r.rating,r.content,r.created_at,NULLIF(r.reply,''),r.appeal_status
 FROM review r JOIN spu p ON p.id=r.spu_id LEFT JOIN sku sk ON sk.id=r.sku_id LEFT JOIN spu_detail d ON d.spu_id=p.id`

func scanShopReview(row interface{ Scan(...any) error }) (*product.ShopReview, error) {
	v := new(product.ShopReview)
	var spec string
	var dims []byte
	var created time.Time
	if err := row.Scan(&v.Id, &v.ProductTitle, &v.Image, &spec, &dims, &v.Author, &v.Rating, &v.Content, &created, &v.Reply, &v.AppealStatus); err != nil {
		return nil, err
	}
	v.Image = imageURL(v.Image)
	v.CreatedAtMs = created.UnixMilli()
	label, err := specLabel(spec, dims)
	v.Spec = label
	return v, err
}

func (s *Service) ListShopReviews(ctx context.Context, req *product.ShopReviewsReq) (*product.ShopReviews, error) {
	if req.ShopId <= 0 || req.Offset < 0 || req.Limit < 1 || req.Limit > 100 {
		return nil, errs.Invalid("店铺或分页参数不正确")
	}
	filter := ""
	switch req.Rating {
	case "":
	case "good":
		filter += " AND r.rating>=4"
	case "neutral":
		filter += " AND r.rating=3"
	case "bad":
		filter += " AND r.rating<=2"
	default:
		return nil, errs.InvalidField("rating", "无效的评分筛选")
	}
	if req.IsSetReplied() {
		if req.GetReplied() {
			filter += " AND r.reply<>''"
		} else {
			filter += " AND r.reply='' AND r.status='visible'"
		}
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	out := &product.ShopReviews{Items: []*product.ShopReview{}, Counts: new(product.ReviewCounts)}
	c := out.Counts
	err = tx.QueryRowContext(ctx, `SELECT COUNT(*),COUNT(IF(r.rating>=4,1,NULL)),COUNT(IF(r.rating=3,1,NULL)),
 COUNT(IF(r.rating<=2,1,NULL)),COUNT(IF(r.reply='' AND r.status='visible',1,NULL)),COUNT(IF(TRUE`+filter+`,1,NULL))`+shopReviewJoin+shopReviewScope, req.ShopId).Scan(&c.All, &c.Good, &c.Neutral, &c.Bad, &c.Unreplied, &out.Total)
	if err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, shopReviewFields+shopReviewScope+filter+" ORDER BY r.created_at DESC,r.id DESC LIMIT ? OFFSET ?", req.ShopId, req.Limit, req.Offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		v, err := scanShopReview(rows)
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

func (s *Service) WriteShopReview(ctx context.Context, req *product.ShopReviewWrite) (*product.ShopReview, error) {
	text := strings.TrimSpace(req.Text)
	if req.ShopId <= 0 || req.Id <= 0 || req.RequestId == "" || len(req.RequestId) > 64 || (req.Action != "reply" && req.Action != "appeal") {
		return nil, errs.Invalid("店铺评价写入参数不正确")
	}
	if text == "" || !utf8.ValidString(text) || utf8.RuneCountInString(text) > 300 {
		return nil, errs.Invalid("请填写 1–300 字")
	}
	var out *product.ShopReview
	err := s.writeTx(ctx, func(tx *sql.Tx) error {
		var reply, reason, status string
		var replyKey, appealKey sql.NullString
		var rating int32
		err := tx.QueryRowContext(ctx, "SELECT r.reply,r.reply_request,r.appeal_reason,r.appeal_request,r.rating,r.status"+shopReviewJoin+shopReviewScope+" AND r.id=? FOR UPDATE", req.ShopId, req.Id).Scan(&reply, &replyKey, &reason, &appealKey, &rating, &status)
		if errors.Is(err, sql.ErrNoRows) {
			return errs.NotFound
		}
		if err != nil {
			return err
		}
		key, previous := replyKey, reply
		if req.Action == "appeal" {
			key, previous = appealKey, reason
		}
		switch {
		case key.Valid && key.String == req.RequestId:
			if previous != text {
				return errs.IdempotencyReused
			}
		case previous != "" || status != "visible":
			return errs.Conflict(status)
		case req.Action == "reply":
			_, err = tx.ExecContext(ctx, "UPDATE review SET reply=?,reply_request=? WHERE id=?", text, req.RequestId, req.Id)
		case rating > 3:
			return errs.Business("REVIEW_NOT_APPEALABLE", "仅中差评可以申诉")
		default:
			_, err = tx.ExecContext(ctx, "UPDATE review SET appeal_reason=?,appeal_request=?,appeal_status='pending' WHERE id=?", text, req.RequestId, req.Id)
		}
		if store.IsDuplicate(err) {
			return errs.IdempotencyReused
		}
		if err != nil {
			return err
		}
		out, err = scanShopReview(tx.QueryRowContext(ctx, shopReviewFields+" WHERE r.id=?", req.Id))
		return err
	})
	return out, err
}

func (s *Service) ListPendingReviewAppeals(ctx context.Context, req *product.PendingReviewsReq) (*product.PendingReviewAppeals, error) {
	if req.Limit < 1 || req.Limit > 100 || req.GetAfterId() < 0 {
		return nil, errs.Invalid("分页参数不正确")
	}
	rows, err := s.db.QueryContext(ctx, `SELECT r.id,r.appeal_reason,r.content,r.rating,p.shop_id FROM review r JOIN spu p ON p.id=r.spu_id
 WHERE r.appeal_status='pending' AND r.id>? ORDER BY r.id LIMIT ?`, req.GetAfterId(), req.Limit+1)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := &product.PendingReviewAppeals{Items: []*product.PendingReviewAppeal{}}
	for rows.Next() {
		v := new(product.PendingReviewAppeal)
		if err := rows.Scan(&v.Id, &v.Reason, &v.Content, &v.Rating, &v.ShopId); err != nil {
			return nil, err
		}
		if len(out.Items) == int(req.Limit) {
			out.NextId = &out.Items[len(out.Items)-1].Id
			break
		}
		out.Items = append(out.Items, v)
	}
	return out, rows.Err()
}

func (s *Service) DecideReviewAppeal(ctx context.Context, req *product.ReviewDecisionReq) (*product.ReviewSubmission, error) {
	reason := strings.TrimSpace(req.Reason)
	decision := "accepted"
	if req.Decision == "reject" {
		decision = "rejected"
	}
	if req.Id <= 0 || req.ReviewerId <= 0 || req.RequestId == "" || len(req.RequestId) > 64 ||
		(req.Decision != "approve" && req.Decision != "reject") || (decision == "rejected") != (reason != "") || utf8.RuneCountInString(reason) > 500 {
		return nil, errs.Invalid("申诉裁决参数不正确")
	}
	err := s.writeTx(ctx, func(tx *sql.Tx) error {
		var spuID int64
		var status, oldReason string
		var key sql.NullString
		var reviewer sql.NullInt64
		err := tx.QueryRowContext(ctx, "SELECT spu_id,appeal_status,appeal_decision_request,appeal_reviewer,appeal_decision_reason FROM review WHERE id=? AND appeal_status IS NOT NULL FOR UPDATE", req.Id).Scan(&spuID, &status, &key, &reviewer, &oldReason)
		if errors.Is(err, sql.ErrNoRows) {
			return errs.NotFound
		}
		if err != nil {
			return err
		}
		if key.Valid && key.String == req.RequestId {
			if status != decision || oldReason != reason || reviewer.Int64 != req.ReviewerId {
				return errs.IdempotencyReused
			}
			return nil
		}
		if status != "pending" {
			return errs.Conflict(status)
		}
		_, err = tx.ExecContext(ctx, `UPDATE review SET appeal_status=?,appeal_decision_request=?,appeal_reviewer=?,appeal_decision_reason=?,
 status=IF(?='accepted','hidden',status) WHERE id=?`, decision, req.RequestId, req.ReviewerId, reason, decision, req.Id)
		if store.IsDuplicate(err) {
			return errs.IdempotencyReused
		}
		if err != nil || decision != "accepted" {
			return err
		}
		// 与发布评价的触发器串行。目录基线已包含历史样本，有基线时仅叠加公开订单评价。
		var base int64
		if err := tx.QueryRowContext(ctx, "SELECT catalog_rating_count FROM spu WHERE id=? FOR UPDATE", spuID).Scan(&base); err != nil {
			return err
		}
		var points, count int64
		err = tx.QueryRowContext(ctx, "SELECT COALESCE(SUM(r.rating),0),COUNT(*) FROM review r WHERE r.spu_id=? AND "+visibleReview+" AND (?=0 OR r.order_item_id IS NOT NULL)", spuID, base).Scan(&points, &count)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE spu SET rating_review_points=?,rating_count=catalog_rating_count+?,
 rating_avg=IF(rating_count=0,0,ROUND((catalog_rating_avg*catalog_rating_count+?)/rating_count,1)) WHERE id=?`, points, count, points, spuID)
		return err
	})
	if err != nil {
		return nil, err
	}
	return &product.ReviewSubmission{Id: req.Id, Status: decision}, nil
}
