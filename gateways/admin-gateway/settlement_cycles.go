package main

import (
	"github.com/Zesadv7/voyacart-agent/api/gen/settlement"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/rpc"
)

const settlementView = "finance:settlement:view"
const settlementReview = "finance:settlement:review"

func init() {
	permissions[settlementReview] = "生成与审核结算单"
}

func (a *app) cycleRoutes(route func(string, string, mode, action)) {
	route("GET /finance/settlement-cycles", settlementView, read, a.listCycles)
	route("GET /finance/settlement-cycles/{id}", settlementView, read, a.getCycle)
	route("GET /finance/settlement-cycles/operations/{request_id}", settlementView, read, a.getCycleReview)
	route("POST /finance/settlement-cycles", settlementReview, rpcWrite, a.generateCycle)
	route("POST /finance/settlement-cycles/{id}/decision", settlementReview, replayableRPCWrite, a.decideCycle)
	route("POST /finance/payment-reconciliation", "finance:payment:view", rpcWrite, a.comparePaymentBill)
}

func cycleRow(v *settlement.SettlementCycle) object {
	out := object{"id": sid(v.Id), "shop_id": sid(v.ShopId), "cutoff_at": stampMS(v.CutoffAtMs), "status": v.Status, "amount_cents": v.AmountCents}
	if v.IsSetReviewRequestId() {
		out["review_request_id"] = v.GetReviewRequestId()
		out["reviewer_id"] = sid(v.GetReviewerId())
		out["reviewed_at"] = stampMS(v.GetReviewedAtMs())
	}
	return out
}

func (a *app) listCycles(r *request) (any, error) {
	p, err := paging(r)
	if err != nil {
		return nil, err
	}
	q := r.URL.Query()
	req := &settlement.SettlementCyclesReq{Page: int32(p.number), PageSize: int32(p.size)}
	if status := q.Get("status"); status != "" {
		req.Status = &status
	}
	if raw := q.Get("shop_id"); raw != "" {
		id, err := parseID(raw, "shop_id")
		if err != nil {
			return nil, err
		}
		req.ShopId = &id
	}
	out, err := a.settlement.ListSettlementCycles(rpc.WithOperationsKey(r.Context(), a.operationsKey), req)
	if err != nil {
		return nil, err
	}
	items := make([]object, 0, len(out.Items))
	for _, item := range out.Items {
		items = append(items, cycleRow(item))
	}
	return p.result(items, out.Total), nil
}

func (a *app) getCycle(r *request) (any, error) {
	id, err := parseID(r.PathValue("id"), "id")
	if err != nil {
		return nil, err
	}
	shop, err := parseID(r.URL.Query().Get("shop_id"), "shop_id")
	if err != nil {
		return nil, err
	}
	req := &settlement.CycleDetailReq{Id: id, ShopId: shop, PageSize: 50}
	if c := r.URL.Query().Get("after_order_no"); c != "" {
		req.AfterOrderNo = &c
	}
	out, err := a.settlement.GetSettlementCycle(rpc.WithOperationsKey(r.Context(), a.operationsKey), req)
	if err != nil {
		return nil, err
	}
	v := cycleRow(out.Batch)
	v["items"] = out.Items
	if out.IsSetNextOrderNo() {
		v["next_order_no"] = out.GetNextOrderNo()
	}
	return v, nil
}

func (a *app) getCycleReview(r *request) (any, error) {
	out, err := a.settlement.GetSettlementCycleByReview(rpc.WithOperationsKey(r.Context(), a.operationsKey), &settlement.CycleReviewReq{ReviewRequestId: r.PathValue("request_id")})
	if err != nil {
		return nil, err
	}
	return cycleRow(out), nil
}

func (a *app) generateCycle(r *request) (any, error) {
	var in struct {
		Shop string `json:"shop_id"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	shop, err := parseID(in.Shop, "shop_id")
	if err != nil {
		return nil, err
	}
	r.refs = []string{sid(shop)}
	if err := r.persistIntent(); err != nil {
		return nil, err
	}
	out, err := a.settlement.GenerateSettlementCycle(rpc.WithOperationsKey(r.Context(), a.operationsKey), &settlement.CycleShopReq{ShopId: shop})
	if err != nil {
		return nil, err
	}
	return cycleRow(out), nil
}

func (a *app) decideCycle(r *request) (any, error) {
	id, err := parseID(r.PathValue("id"), "id")
	if err != nil {
		return nil, err
	}
	var in struct {
		Shop     string `json:"shop_id"`
		Decision string `json:"decision"`
		Reason   string `json:"reason"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	shop, err := parseID(in.Shop, "shop_id")
	if err != nil {
		return nil, err
	}
	if in.Decision != "approve" && in.Decision != "reject" {
		return nil, errs.InvalidField("decision", "审核决定不合法")
	}
	if in.Decision == "reject" || in.Reason != "" {
		if err := reason(r, in.Reason); err != nil {
			return nil, err
		}
	}
	r.refs = []string{sid(id), sid(shop)}
	if err := r.persistIntent(); err != nil {
		return nil, err
	}
	req := &settlement.CycleDecisionReq{Id: id, ShopId: shop, Decision: in.Decision, ReviewRequestId: r.id, ReviewerId: r.staff.id}
	out, err := a.settlement.DecideSettlementCycle(rpc.WithOperationsKey(r.Context(), a.operationsKey), req)
	if err != nil {
		return nil, err
	}
	return cycleRow(out), nil
}

func (a *app) comparePaymentBill(r *request) (any, error) {
	var req settlement.PaymentBillReq
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	r.refs = []string{req.GetBusinessDay(), req.GetChannel()}
	if err := r.persistIntent(); err != nil {
		return nil, err
	}
	return a.settlement.ReconcilePaymentBill(rpc.WithOperationsKey(r.Context(), a.operationsKey), &req)
}
