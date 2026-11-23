package service

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Zesadv7/voyacart-agent/api/gen/order"
	"github.com/Zesadv7/voyacart-agent/api/gen/product"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/outbox"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
)

const reviewWindow = 15 * 24 * time.Hour

var reviewExists = errs.New(http.StatusConflict, "REVIEW_EXISTS", "这件商品已经评价过了")

func (s *Service) GetReviewSubmissionState(ctx context.Context, req *product.ReviewSubmissionRef) (*product.ReviewSubmissionState, error) {
	if req.BuyerId <= 0 || req.OrderItemId <= 0 {
		return nil, errs.Invalid("买家或订单行编号不正确")
	}
	result := &product.ReviewSubmissionState{}
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM review WHERE order_item_id=? AND buyer_id=?)`,
		req.OrderItemId, req.BuyerId).Scan(&result.Submitted)
	return result, err
}

func (s *Service) SubmitReview(ctx context.Context, req *product.ReviewSubmissionReq) (*product.ReviewSubmission, error) {
	content := strings.TrimSpace(strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(req.Content))
	switch {
	case req.BuyerId <= 0 || req.OrderItemId <= 0:
		return nil, errs.InvalidField("order_item_id", "订单行编号不正确")
	case req.Rating < 1 || req.Rating > 5:
		return nil, errs.InvalidField("rating", "请选择 1–5 星")
	case !utf8.ValidString(content) || utf8.RuneCountInString(content) < 5 || utf8.RuneCountInString(content) > 500:
		return nil, errs.InvalidField("content", "请填写 5–500 字的评价")
	case req.IdempotencyKey == "":
		return nil, errs.MissingIdempotency
	case len(req.IdempotencyKey) > 64 || strings.ContainsFunc(req.IdempotencyKey, func(r rune) bool { return r < '!' || r > '~' }):
		return nil, errs.Invalid("Idempotency-Key 须为 1–64 个可见 ASCII 字符")
	}

	if result, err := s.replayReview(ctx, req, content); result != nil || err != nil {
		return result, err
	}

	sum, err := s.ReviewOrder(ctx, &order.OrderItemRef{BuyerId: req.BuyerId, OrderItemId: req.OrderItemId})
	acceptedAt := time.Now().UTC().Truncate(time.Millisecond)
	switch {
	case err != nil:
	case sum.Lines[0].GetReviewed():
		err = reviewExists
	case sum.GetStatus() != "completed" || sum.GetCompletedAtMs() <= 0 ||
		acceptedAt.Before(time.UnixMilli(sum.GetCompletedAtMs())) ||
		!acceptedAt.Before(time.UnixMilli(sum.GetCompletedAtMs()).Add(reviewWindow)):
		err = errs.Business("REVIEW_NOT_ALLOWED", "订单完成后 15 天内可以评价")
	}
	if err != nil {
		// 查订单期间，另一请求可能已受理且订单投影已经更新。
		if e, ok := errs.As(err); ok && e.Status < 500 {
			if result, replayErr := s.replayReview(ctx, req, content); result != nil || replayErr != nil {
				return result, replayErr
			}
		}
		return nil, err
	}

	line := sum.Lines[0]
	id, err := s.ids.Next()
	if err != nil {
		return nil, err
	}
	err = store.Tx(ctx, s.db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO review
(id,buyer_id,order_item_id,submission_key,spu_id,sku_id,rating,content,anonymous,images,status,created_at)
VALUES (?,?,?,?,?,?,?,?,?,JSON_ARRAY(),'pending',?)`,
			id, req.BuyerId, req.OrderItemId, req.IdempotencyKey, line.SpuId, line.SkuId, req.Rating, content, req.Anonymous, acceptedAt); err != nil {
			return err
		}
		_, err := s.events.Add(ctx, tx, outbox.Event{
			Topic: "vc_review", Tag: "submitted", Type: "review.submitted",
			Data: map[string]any{
				"review_id": strconv.FormatInt(id, 10), "buyer_id": strconv.FormatInt(req.BuyerId, 10), "order_no": sum.OrderNo,
				"order_item_id": strconv.FormatInt(req.OrderItemId, 10), "spu_id": strconv.FormatInt(line.SpuId, 10),
				"sku_id": strconv.FormatInt(line.SkuId, 10), "shop_id": strconv.FormatInt(sum.ShopId, 10), "accepted_at_ms": acceptedAt.UnixMilli(),
			},
		})
		return err
	})
	if store.IsDuplicate(err) {
		if result, replayErr := s.replayReview(ctx, req, content); result != nil || replayErr != nil {
			return result, replayErr
		}
	}
	if err != nil {
		return nil, err
	}
	return &product.ReviewSubmission{Id: id, Status: "pending"}, nil
}

// 按买家查键；同时命中键和订单行的不同记录时，由该键的原请求决定冲突类型。
func (s *Service) replayReview(ctx context.Context, req *product.ReviewSubmissionReq, content string) (*product.ReviewSubmission, error) {
	var id, itemID int64
	var rating int32
	var storedContent, key string
	var anonymous bool
	err := s.db.QueryRowContext(ctx, `SELECT id,order_item_id,rating,content,anonymous,submission_key FROM review
WHERE buyer_id=? AND (submission_key=? OR order_item_id=?) ORDER BY (submission_key=?) DESC LIMIT 1`,
		req.BuyerId, req.IdempotencyKey, req.OrderItemId, req.IdempotencyKey).
		Scan(&id, &itemID, &rating, &storedContent, &anonymous, &key)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if key != req.IdempotencyKey {
		return nil, reviewExists
	}
	if itemID != req.OrderItemId || rating != req.Rating || storedContent != content || anonymous != req.Anonymous {
		return nil, errs.IdempotencyReused
	}
	// 回放提交时的回执；运营决定不改变该写入的结果。
	return &product.ReviewSubmission{Id: id, Status: "pending"}, nil
}
