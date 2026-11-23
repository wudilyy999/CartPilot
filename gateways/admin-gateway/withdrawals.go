package main

import (
	"github.com/Zesadv7/voyacart-agent/api/gen/settlement"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/rpc"
)

const (
	withdrawView   = "finance:withdraw:view"
	withdrawReview = "finance:withdraw:approve"
)

func init() {
	permissions[withdrawView] = "查看提现和核对审核结果"
	permissions[withdrawReview] = "审核提现"
}

func (a *app) withdrawalRoutes(route func(string, string, mode, action)) {
	route("GET /finance/withdrawals", withdrawView, read, a.withdrawals)
	route("GET /finance/withdrawals/operations/{request_id}", withdrawView, read, a.withdrawalReview)
	route("POST /finance/withdrawals/{id}/decision", withdrawReview, rpcWrite, a.decideWithdrawal)
}

func withdrawalItem(v *settlement.OpsWithdrawal) object {
	status := v.Status
	if status == "frozen" {
		status = "pending_review"
	}
	item := object{"id": sid(v.Id), "shop_id": sid(v.ShopId), "amount_cents": v.AmountCents,
		"status": status, "created_at": stampMS(v.CreatedAtMs)}
	if v.IsSetReviewRequestId() {
		item["review_request_id"] = v.GetReviewRequestId()
		item["reviewer_id"] = sid(v.GetReviewerId())
		item["reviewed_at"] = stampMS(v.GetReviewedAtMs())
	}
	if v.IsSetRejectReason() {
		item["reason"] = v.GetRejectReason()
	}
	return item
}

func (a *app) withdrawals(r *request) (any, error) {
	p, err := paging(r)
	if err != nil {
		return nil, err
	}
	query := r.URL.Query()
	status := query.Get("status")
	switch status {
	case "pending_review":
		status = "frozen"
	case "", "approved", "paying", "failed", "rejected", "paid":
	default:
		return nil, errs.InvalidField("status", "提现状态不合法")
	}
	req := &settlement.OpsWithdrawalsReq{Page: int32(p.number), PageSize: int32(p.size), Status: &status}
	if value := query.Get("shop_id"); value != "" {
		shop, err := parseID(value, "shop_id")
		if err != nil {
			return nil, err
		}
		req.ShopId = &shop
	}
	result, err := a.settlement.ListOpsWithdrawals(rpc.WithOperationsKey(r.Context(), a.operationsKey), req)
	if err != nil {
		return nil, err
	}
	items := make([]object, 0, len(result.Items))
	for _, row := range result.Items {
		items = append(items, withdrawalItem(row))
	}
	return p.result(items, result.Total), nil
}

func (a *app) decideWithdrawal(r *request) (any, error) {
	id, err := parseID(r.PathValue("id"), "id")
	if err != nil {
		return nil, err
	}
	var in struct {
		ShopID   string  `json:"shop_id"`
		Decision string  `json:"decision"`
		Reason   *string `json:"reason"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	shop, err := parseID(in.ShopID, "shop_id")
	if err != nil {
		return nil, err
	}
	req := &settlement.WithdrawalDecisionReq{Id: id, ShopId: shop, Decision: in.Decision, ReviewRequestId: r.id, ReviewerId: r.staff.id}
	switch in.Decision {
	case "approve":
		if in.Reason != nil {
			return nil, errs.InvalidField("reason", "审核通过不使用驳回原因")
		}
	case "reject":
		if in.Reason == nil {
			return nil, errs.InvalidField("reason", "请填写驳回原因")
		}
		if err := reason(r, *in.Reason); err != nil {
			return nil, err
		}
		req.RejectReason = &r.reason
	default:
		return nil, errs.InvalidField("decision", "需要 approve 或 reject")
	}
	r.refs = []string{sid(id), sid(shop)}
	if err := r.persistIntent(); err != nil {
		return nil, err
	}
	row, err := a.settlement.DecideWithdrawal(rpc.WithOperationsKey(r.Context(), a.operationsKey), req)
	if err != nil {
		return nil, err
	}
	return withdrawalItem(row), nil
}

func (a *app) withdrawalReview(r *request) (any, error) {
	row, err := a.settlement.GetWithdrawalByReview(rpc.WithOperationsKey(r.Context(), a.operationsKey), &settlement.WithdrawalReviewReq{ReviewRequestId: r.PathValue("request_id")})
	if err != nil {
		return nil, err
	}
	return withdrawalItem(row), nil
}
