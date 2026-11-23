package main

import (
	"encoding/base64"
	"github.com/bytedance/gopkg/cloud/metainfo"
	"strconv"
	"strings"

	"github.com/Zesadv7/voyacart-agent/api/gen/order"
	"github.com/Zesadv7/voyacart-agent/api/gen/product"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/rpc"
)

const (
	reviewView   = "review:view"
	reviewDecide = "review:decide"
	reviewReplay = "review:replay"
)

func init() {
	permissions[reviewView] = "查看待审评价"
	permissions[reviewDecide] = "审核买家评价"
	permissions[reviewReplay] = "重放订单评价投影"
}

func (a *app) reviewRoutes(route func(string, string, mode, action)) {
	route("GET /reviews/appeals", reviewView, read, a.pendingAppeals)
	route("POST /reviews/appeals/{id}/decision", reviewDecide, replayableRPCWrite, a.decideReview(true))
	route("GET /reviews/pending", reviewView, read, a.pendingReviews)
	route("POST /reviews/{id}/decision", reviewDecide, replayableRPCWrite, a.decideReview(false))
	route("GET /ops/mq/order-review/{id}/failures", reviewReplay, read, a.reviewProjectionFailures)
	route("POST /ops/mq/order-review/{id}/failures/{delivery}/replay", reviewReplay, replayableRPCWrite, a.replayReviewProjection)
}

func reviewQueuePage(r *request) (*product.PendingReviewsReq, error) {
	q := r.URL.Query()
	req := &product.PendingReviewsReq{Limit: 20}
	if raw := q.Get("limit"); raw != "" {
		n, err := strconv.ParseInt(raw, 10, 32)
		if err != nil || n < 1 || n > 100 {
			return nil, errs.InvalidField("limit", "每页 1–100 条")
		}
		req.Limit = int32(n)
	}
	if raw := q.Get("after_id"); raw != "" {
		id, err := parseID(raw, "after_id")
		if err != nil {
			return nil, err
		}
		req.AfterId = &id
	}
	return req, nil
}

func (a *app) pendingAppeals(r *request) (any, error) {
	req, err := reviewQueuePage(r)
	if err != nil {
		return nil, err
	}
	got, err := a.product.ListPendingReviewAppeals(rpc.WithOperationsKey(r.Context(), a.reviewKey), req)
	if err != nil {
		return nil, err
	}
	items := make([]object, 0, len(got.Items))
	for _, v := range got.Items {
		items = append(items, object{"id": sid(v.Id), "shop_id": sid(v.ShopId), "rating": v.Rating, "content": v.Content, "reason": v.Reason})
	}
	out := object{"items": items}
	if got.NextId != nil {
		out["next_id"] = sid(*got.NextId)
	}
	return out, nil
}

func (a *app) pendingReviews(r *request) (any, error) {
	req, err := reviewQueuePage(r)
	if err != nil {
		return nil, err
	}
	got, err := a.product.ListPendingReviews(rpc.WithOperationsKey(r.Context(), a.reviewKey), req)
	if err != nil {
		return nil, err
	}
	items := make([]object, 0, len(got.Items))
	for _, v := range got.Items {
		items = append(items, object{"id": sid(v.Id), "product_id": sid(v.SpuId), "rating": v.Rating,
			"content": v.Content, "created_at": stampMS(v.CreatedAtMs)})
	}
	out := object{"items": items}
	if got.IsSetNextId() {
		out["next_id"] = sid(got.GetNextId())
	}
	return out, nil
}

func (a *app) decideReview(appeal bool) action {
	return func(r *request) (any, error) {
		id, err := parseID(r.PathValue("id"), "id")
		if err != nil {
			return nil, err
		}
		var in struct {
			Decision string `json:"decision"`
			Reason   string `json:"reason"`
		}
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		r.reason = strings.TrimSpace(in.Reason)
		switch in.Decision {
		case "approve":
			if r.reason != "" {
				return nil, errs.InvalidField("reason", "审核通过不填写驳回理由")
			}
		case "reject":
			if !textSize(r.reason, 1, 500) {
				return nil, errs.InvalidField("reason", "请填写 1–500 字的驳回理由")
			}
		default:
			return nil, errs.InvalidField("decision", "需要 approve 或 reject")
		}
		r.refs = []string{sid(id)}
		if err := r.persistIntent(); err != nil {
			return nil, err
		}
		decide := a.product.DecideReview
		if appeal {
			decide = a.product.DecideReviewAppeal
		}
		got, err := decide(rpc.WithOperationsKey(r.Context(), a.reviewKey), &product.ReviewDecisionReq{
			Id: id, ReviewerId: r.staff.id, RequestId: r.id, Decision: in.Decision, Reason: r.reason,
		})
		if err != nil {
			return nil, err
		}
		return object{"id": sid(got.Id), "status": got.Status}, nil
	}

}

func (a *app) reviewProjectionFailures(r *request) (any, error) {
	id, err := parseID(r.PathValue("id"), "event_id")
	if err != nil {
		return nil, err
	}
	eventID := sid(id)
	failures, err := a.order.ListReviewProjectionFailures(rpc.WithOperationsKey(r.Context(), a.orderLookupKey),
		&order.ReviewFailureQuery{EventId: eventID})
	if err != nil {
		return nil, err
	}
	items := make([]object, 0, len(failures))
	for _, item := range failures {
		items = append(items, object{"message_id": item.MessageId,
			"content_fingerprint": item.ContentFingerprint, "failed_at": stampMS(item.FailedAtMs)})
	}
	return object{"event_id": eventID, "items": items}, nil
}

func (a *app) replayReviewProjection(r *request) (any, error) {
	id, err := parseID(r.PathValue("id"), "event_id")
	if err != nil {
		return nil, err
	}
	var in struct {
		Reason string `json:"reason"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	r.reason = strings.TrimSpace(in.Reason)
	if !textSize(r.reason, 1, 500) {
		return nil, errs.InvalidField("reason", "请填写 1–500 字的重放原因")
	}
	messageID := r.PathValue("delivery")
	if len(messageID) > 64 || !textSize(messageID, 1, 64) {
		return nil, errs.InvalidField("message_id", "请填写原始投递编号")
	}
	eventID := sid(id)
	r.refs = []string{eventID, messageID}
	if err := r.persistIntent(); err != nil {
		return nil, err
	}
	return a.submitReviewReplay(r, eventID, messageID)
}

func (a *app) submitReviewReplay(r *request, eventID, messageID string) (any, error) {
	ctx := metainfo.WithValue(r.Context(), "ops-review-actor", sid(r.staff.id))
	ctx = metainfo.WithValue(ctx, "ops-review-request", r.id)
	ctx = metainfo.WithValue(ctx, "ops-review-reason", base64.RawStdEncoding.EncodeToString([]byte(r.reason)))
	result, err := a.order.ReplayReviewProjection(rpc.WithOperationsKey(ctx, a.reviewReplayKey),
		&order.ReviewReplayReq{EventId: eventID, MessageId: messageID})
	if err != nil {
		return nil, err
	}
	return object{"event_id": eventID, "message_id": messageID, "content_fingerprint": result.ContentFingerprint, "status": "replayed"}, nil
}
