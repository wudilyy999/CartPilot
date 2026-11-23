package main

import (
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/aftersale"
	"github.com/Zesadv7/voyacart-agent/api/gen/llm"
	"github.com/Zesadv7/voyacart-agent/api/gen/merchant"
	"github.com/Zesadv7/voyacart-agent/api/gen/notify"
	"github.com/Zesadv7/voyacart-agent/api/gen/order"
	"github.com/Zesadv7/voyacart-agent/api/gen/payment"
	"github.com/Zesadv7/voyacart-agent/api/gen/product"
	"github.com/Zesadv7/voyacart-agent/api/gen/settlement"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/idgen"
	"github.com/Zesadv7/voyacart-agent/pkg/rpc"
)

func (a *app) domainRoutes(route func(string, string, mode, action)) {
	route("GET /merchants/applications", "merchant:application:view", read, a.applications)
	route("GET /merchants/applications/{id}", "merchant:application:view", read, a.application)
	route("GET /merchants/applications/{id}/licenses/{key}", "merchant:application:view", read, a.applicationLicense)
	route("POST /merchants/applications/{id}/decision", "merchant:application:decide", rpcWrite, a.decideApplication)
	route("GET /merchants", "merchant:view", read, a.merchants)
	route("GET /merchants/{id}", "merchant:view", read, a.shop)
	route("POST /merchants/{id}/freeze", "merchant:freeze", rpcWrite, a.changeShop(false))
	route("POST /merchants/{id}/unfreeze", "merchant:freeze", rpcWrite, a.changeShop(true))
	route("GET /merchants/{id}/staff/{account}/messages/unread", "merchant:messages:view", read, a.merchantUnread)

	route("GET /products", "product:view", read, a.products(false))
	route("GET /products/audit-queue", "product:audit", read, a.products(true))
	route("GET /products/{id}/audit", "product:audit", read, a.productRevision)
	route("POST /products/audit", "product:audit", rpcWrite, a.auditProducts)
	route("POST /products/{id}/audit", "product:audit", rpcWrite, a.auditProducts)
	route("POST /products/{id}/takedown", "product:takedown", rpcWrite, a.changeProduct(false))
	route("POST /products/{id}/restore", "product:takedown", rpcWrite, a.changeProduct(true))

	route("GET /orders", "order:view", read, a.configuredOrderSearch)
	route("GET /orders/{no}", "order:view", read, a.orderDetail)
	route("GET /aftersale/arbitrations", "aftersale:view", read, a.arbitrations)
	route("POST /aftersale/arbitrations/{no}/ruling", "aftersale:arbitrate", replayableRPCWrite, a.ruleArbitration)
	route("GET /finance/shops/{id}/accounts/{type}", "finance:settlement:view", read, a.shopAccount)
	route("GET /finance/payments/{no}", "finance:payment:view", read, a.getPayment)
	route("GET /ai/model-routes", "ai:view", read, a.modelRoutes)
	route("GET /ai/model-metering", "ai:view", read, a.modelMetering)
	route("GET /ai/metrics", "ai:view", read, a.aiMetrics)
	a.withdrawalRoutes(route)
	a.cycleRoutes(route)
}

func applicationResult(v *merchant.Application) object {
	item := object{"id": sid(v.Id), "status": v.Status, "version": v.Version}
	if v.ShopId > 0 {
		item["shop_id"] = sid(v.ShopId)
	}
	if v.RejectReason != nil {
		item["reject_reason"] = *v.RejectReason
	}
	return item
}

func applicationSummary(id int64, version int32, status, entityType, entityName, shopName string, categories []int64, submitted *int64) object {
	if entityType == "enterprise" {
		entityType = "company"
	}
	cats := make([]string, 0, len(categories))
	for _, cat := range categories {
		cats = append(cats, sid(cat))
	}
	item := object{"id": sid(id), "version": version, "status": status, "entity_type": entityType,
		"entity_name": entityName, "shop_name": shopName, "categories": cats}
	if submitted != nil {
		item["submitted_at"] = stampMS(*submitted)
	}
	return item
}

func (a *app) applications(r *request) (any, error) {
	p, err := paging(r)
	if err != nil {
		return nil, err
	}
	status, q := r.URL.Query().Get("status"), r.URL.Query().Get("q")
	if status == "all" {
		status = ""
	}
	v, err := a.merchant.ListOpsApplications(r.Context(), &merchant.OpsPageReq{
		Page: int32(p.number), PageSize: int32(p.size), Status: &status, Q: &q,
	})
	if err != nil {
		return nil, err
	}
	items := make([]object, 0, len(v.Items))
	for _, row := range v.Items {
		items = append(items, applicationSummary(row.Id, row.Version, row.Status, row.EntityType, row.EntityName, row.ShopName, row.CategoryIds, row.SubmittedAtMs))
	}
	return p.result(items, v.Total), nil
}

func (a *app) application(r *request) (any, error) {
	id, err := parseID(r.PathValue("id"), "id")
	if err != nil {
		return nil, err
	}
	v, err := a.merchant.GetOpsApplication(r.Context(), &merchant.ByIdReq{Id: id})
	if err != nil {
		return nil, err
	}
	in := v.Input
	item := applicationSummary(v.Id, v.Version, v.Status, in.EntityType, in.EntityName, in.GetShopName(), in.CategoryIds, v.SubmittedAtMs)
	item["credit_code"], item["legal_person"] = in.CreditCode, in.LegalPerson
	item["contact_name"], item["contact_phone"] = in.Contact, in.GetContactPhone()
	item["license_images"] = append([]string{}, in.LicenseImages...)
	item["applicant_staff_id"] = sid(in.ApplicantStaffId)
	if v.ShopId > 0 {
		item["shop_id"] = sid(v.ShopId)
	}
	if v.RejectReason != nil {
		item["reject_reason"] = *v.RejectReason
	}
	return item, nil
}

func (a *app) applicationLicense(r *request) (any, error) {
	id, err := parseID(r.PathValue("id"), "id")
	if err != nil {
		return nil, err
	}
	version, err := parseID(r.URL.Query().Get("version"), "version")
	if err != nil || version > 1<<31-1 {
		return nil, errs.InvalidField("version", "需要申请版本")
	}
	value, err := a.merchant.GetApplicationLicense(r.Context(), &merchant.LicenseForApplication{
		ApplicationId: id, Key: r.PathValue("key"), Version: int32(version),
	})
	if err != nil {
		return nil, err
	}
	return object{"content_type": value.ContentType, "base64": value.Content}, nil
}

func (a *app) decideApplication(r *request) (any, error) {
	id, err := parseID(r.PathValue("id"), "id")
	if err != nil {
		return nil, err
	}
	var in struct {
		Decision   string   `json:"decision"`
		Version    int32    `json:"version"`
		Plan       string   `json:"commission_plan_id"`
		Categories []string `json:"category_ids"`
		Reason     string   `json:"reason"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	if in.Version <= 0 {
		return nil, errs.InvalidField("version", "需要审核时看到的申请版本")
	}
	req := &merchant.DecideApplicationReq{ApplicationId: id, Version: in.Version, CategoryIds: []int64{}}
	switch in.Decision {
	case "approve":
		plan, err := parseID(in.Plan, "commission_plan_id")
		if err != nil {
			return nil, err
		}
		cats, err := listIDs(in.Categories, "category_ids", 1, 100)
		if err != nil {
			return nil, err
		}
		req.Approve, req.CommissionPlanId, req.CategoryIds = true, &plan, cats
	case "reject":
		if err := reason(r, in.Reason); err != nil {
			return nil, err
		}
		req.RejectReason = &r.reason
	default:
		return nil, errs.InvalidField("decision", "需要 approve 或 reject")
	}
	r.refs = []string{sid(id)}
	if err := r.persistIntent(); err != nil {
		return nil, err
	}
	v, err := a.merchant.DecideApplication(r.Context(), req)
	if err != nil {
		return nil, err
	}
	return applicationResult(v), nil
}

func shopItem(v *merchant.Shop) object {
	return object{"shop_id": sid(v.Id), "name": v.Name, "status": v.Status, "application_id": sid(v.ApplicationId), "commission_plan_id": sid(v.CommissionPlanId), "rating": float64(v.Rating) / 100}
}

func (a *app) merchants(r *request) (any, error) {
	p, err := paging(r)
	if err != nil {
		return nil, err
	}
	status, q := r.URL.Query().Get("status"), r.URL.Query().Get("q")
	v, err := a.merchant.ListOpsShops(r.Context(), &merchant.OpsPageReq{
		Page: int32(p.number), PageSize: int32(p.size), Status: &status, Q: &q,
	})
	if err != nil {
		return nil, err
	}
	items := make([]object, 0, len(v.Items))
	for _, sh := range v.Items {
		items = append(items, shopItem(sh))
	}
	return p.result(items, v.Total), nil
}

func (a *app) shop(r *request) (any, error) {
	id, err := parseID(r.PathValue("id"), "id")
	if err != nil {
		return nil, err
	}
	req := &merchant.ByIdReq{Id: id}
	v, err := a.merchant.GetShop(r.Context(), req)
	if err != nil {
		return nil, err
	}
	profile, err := a.merchant.GetShopProfile(r.Context(), req)
	if err != nil {
		return nil, err
	}
	item := shopItem(v)
	item["opened_at"] = stampMS(profile.OpenedAtMs)
	item["intro"] = profile.Intro
	if profile.LogoKey != nil {
		item["logo"] = *profile.LogoKey
	}
	return item, nil
}

func (a *app) changeShop(unfreeze bool) action {
	return func(r *request) (any, error) {
		id, err := parseID(r.PathValue("id"), "id")
		if err != nil {
			return nil, err
		}
		var in struct {
			Reason string `json:"reason"`
		}
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		if err := reason(r, in.Reason); err != nil {
			return nil, err
		}
		current, err := a.merchant.GetShop(r.Context(), &merchant.ByIdReq{Id: id})
		if err != nil {
			return nil, err
		}
		if current.Status != "active" && current.Status != "frozen" {
			return nil, errs.Conflict(current.Status)
		}
		status := "frozen"
		if unfreeze {
			status = "active"
		}
		r.refs = []string{sid(id)}
		if err := r.persistIntent(); err != nil {
			return nil, err
		}
		if _, err := a.merchant.SetShopStatus(r.Context(), &merchant.SetShopStatusReq{Id: id, Status: status}); err != nil {
			return nil, err
		}
		return object{"shop_id": sid(id), "status": status}, nil
	}
}

func (a *app) merchantUnread(r *request) (any, error) {
	shop, err := parseID(r.PathValue("id"), "id")
	if err != nil {
		return nil, err
	}
	account, err := parseID(r.PathValue("account"), "account")
	if err != nil {
		return nil, err
	}
	if _, err := a.merchant.GetStaffAccess(r.Context(), &merchant.StaffShopReq{AccountId: account, ShopId: shop}); err != nil {
		return nil, err
	}
	v, err := a.notify.UnreadCount(r.Context(), &notify.CountReq{UserType: "merchant", UserId: account})
	if err != nil {
		return nil, err
	}
	return object{"account_id": sid(account), "scope": "merchant_account", "unread": v.Unread}, nil
}

func (a *app) products(queue bool) action {
	return func(r *request) (any, error) {
		query := r.URL.Query()
		p, err := paging(r)
		if err != nil {
			return nil, err
		}
		status, q := query.Get("status"), query.Get("q")
		req := &product.OpsProductsReq{Page: int32(p.number), PageSize: int32(p.size), Status: &status, Q: &q}
		if raw := query.Get("shop_id"); raw != "" {
			id, err := parseID(raw, "shop_id")
			if err != nil {
				return nil, err
			}
			req.ShopId = &id
		}
		if queue {
			if query.Get("risk") != "" {
				return nil, errs.Degraded("product_ai_review")
			}
			kind := query.Get("kind")
			if kind == "" {
				kind = "all"
			}
			req.AuditKind = &kind
		}
		v, err := a.product.ListOpsProducts(r.Context(), req)
		if err != nil {
			return nil, err
		}
		items := make([]object, 0, len(v.Items))
		for _, row := range v.Items {
			item := object{
				"spu_id": sid(row.Id), "shop_id": sid(row.ShopId), "shop_name": row.ShopName,
				"title": row.Title, "brand": row.Brand, "image": row.Image, "category": row.Category,
				"status": row.Status, "updated_at": stampMS(row.UpdatedAtMs), "sales": row.Sales, "pending_review": row.PendingReview,
			}
			if row.MinPriceCents != nil {
				item["min_price_cents"], item["max_price_cents"] = row.GetMinPriceCents(), row.GetMaxPriceCents()
			}
			if row.RejectReason != nil {
				item["reason"] = *row.RejectReason
			}
			if row.AuditKind != nil {
				item["audit_kind"] = *row.AuditKind
			}
			items = append(items, item)
		}
		out := p.result(items, v.Total)
		if queue {
			out["degraded"] = []string{"product_ai_review"}
		}
		return out, nil
	}
}

func (a *app) productRevision(r *request) (any, error) {
	id, err := parseID(r.PathValue("id"), "id")
	if err != nil {
		return nil, err
	}
	var shopID int64
	if raw := r.URL.Query().Get("shop_id"); raw != "" {
		shopID, err = parseID(raw, "shop_id")
		if err != nil {
			return nil, err
		}
	}
	v, err := a.product.GetOpsAuditProduct(r.Context(), &product.GetReq{Id: id})
	if err != nil {
		return nil, err
	}
	if shopID != 0 && shopID != v.ShopId {
		return nil, errs.NotFound
	}
	in := v.Input
	skus := make([]object, 0, len(in.Skus))
	for _, sku := range in.Skus {
		skus = append(skus, object{"id": sid(sku.GetId()), "spec": sku.Spec, "price_cents": sku.PriceCents, "code": sku.Code})
	}
	out := object{"spu_id": sid(v.Id), "shop_id": sid(v.ShopId), "status": v.Status, "version": sid(v.Version),
		"title": in.Title, "brand": in.Brand, "category_id": sid(in.CategoryId), "subtitle": in.Subtitle,
		"description": in.Description, "images": append([]string{}, in.Images...), "attributes": in.Attributes,
		"spec_dims": in.SpecDims, "skus": skus, "audit_kind": "new"}
	if rev := v.PendingReview; rev != nil {
		out["audit_kind"] = "revision"
		out["revision"] = object{"title": rev.Title, "category_id": sid(rev.CategoryId), "images": append([]string{}, rev.Images...), "submitted_at": stampMS(rev.SubmittedAtMs), "submitted_at_ms": rev.SubmittedAtMs, "brand": rev.GetBrand(), "subtitle": rev.GetSubtitle(), "description": rev.GetDescription(), "attributes": rev.Attributes, "spec_dims": rev.SpecDims, "sku_specs": rev.SkuSpecs}
	}
	return out, nil
}

func (a *app) auditProducts(r *request) (any, error) {
	var in struct {
		IDs      []string          `json:"spu_ids"`
		Decision string            `json:"decision"`
		Reason   string            `json:"reason"`
		Template string            `json:"template"`
		Note     string            `json:"note"`
		Revision map[string]int64  `json:"revision_submitted_at_ms"`
		Versions map[string]string `json:"versions"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	if id := r.PathValue("id"); id != "" {
		if len(in.IDs) != 0 {
			return nil, errs.InvalidField("spu_ids", "单商品接口不接收商品列表")
		}
		in.IDs = []string{id}
	}
	ids, err := listIDs(in.IDs, "spu_ids", 1, 50)
	if err != nil {
		return nil, err
	}
	req := &product.AuditProductsReq{SpuIds: ids, RevisionSubmittedAtMs: map[int64]int64{}, Versions: map[int64]int64{}}
	r.refs = in.IDs
	for raw, version := range in.Versions {
		id, err := parseID(raw, "versions")
		if err != nil || !slices.Contains(ids, id) {
			return nil, errs.InvalidField("versions", "版本须对应本次审核的商品")
		}
		seen, err := parseID(version, "versions")
		if err != nil {
			return nil, err
		}
		req.Versions[id] = seen
	}
	for raw, ms := range in.Revision {
		id, err := parseID(raw, "revision_submitted_at_ms")
		if err != nil || !slices.Contains(ids, id) || ms <= 0 {
			return nil, errs.InvalidField("revision_submitted_at_ms", "版本须对应本次审核的商品与提交时间")
		}
		req.RevisionSubmittedAtMs[id] = ms
	}
	switch in.Decision {
	case "approve":
		req.Approve = true
	case "reject":
		reject := in.Reason
		if in.Template != "" {
			reject = strings.TrimSpace(in.Template + " " + in.Note)
		}
		if err := reason(r, reject); err != nil {
			return nil, err
		}
		req.Reason = &r.reason
	default:
		return nil, errs.InvalidField("decision", "需要 approve 或 reject")
	}
	if err := r.persistIntent(); err != nil {
		return nil, err
	}
	v, err := a.product.AuditProducts(r.Context(), req)
	if err != nil {
		return nil, err
	}
	items := []object{}
	failed := 0
	for _, res := range v.Results {
		if !res.Ok {
			failed++
		}
		item := object{"spu_id": sid(res.Id), "ok": res.Ok}
		if res.Code != nil {
			item["code"] = *res.Code
		}
		if res.Message != nil {
			item["message"] = *res.Message
		}
		items = append(items, item)
	}
	r.recordBatch(len(items), failed)
	return object{"results": items}, nil
}

func (a *app) changeProduct(restore bool) action {
	return func(r *request) (any, error) {
		id, err := parseID(r.PathValue("id"), "id")
		if err != nil {
			return nil, err
		}
		var in struct {
			Reason string `json:"reason"`
		}
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		if err := reason(r, in.Reason); err != nil {
			return nil, err
		}
		call := a.product.TakedownProduct
		if restore {
			call = a.product.RestoreProduct
		}
		r.refs = []string{sid(id)}
		if err := r.persistIntent(); err != nil {
			return nil, err
		}
		v, err := call(r.Context(), &product.TakedownReq{SpuId: id, Reason: r.reason})
		if err != nil {
			return nil, err
		}
		return object{"spu_id": sid(v.SpuId), "status": v.Status}, nil
	}
}

func businessNo(raw, field string, kind byte) error {
	if _, err := idgen.ParseGene(raw); err == nil && raw[0] == kind && strings.Trim(raw[1:], "0123456789") == "" {
		return nil
	}
	return errs.InvalidField(field, "业务单号格式不合法")
}

func (a *app) loadOrder(r *request, no string) (*order.ShopOrderDetail, error) {
	if err := businessNo(no, "order_no", 'O'); err != nil {
		return nil, err
	}
	raw := r.URL.Query().Get("buyer_id")
	req := &order.OpsOrderRef{OrderNo: no}
	if raw != "" {
		buyer, err := parseID(raw, "buyer_id")
		if err != nil {
			return nil, err
		}
		req.BuyerId = &buyer
	}
	return a.order.GetOpsOrder(rpc.WithOperationsKey(r.Context(), a.orderLookupKey), req)
}

func orderRow(v *order.ShopOrderDetail) object {
	s := v.Row.Summary
	return object{"order_no": s.OrderNo, "trade_no": s.TradeNo, "shop_id": sid(s.ShopId), "shop_name": s.ShopName, "status": s.Status, "pay_cents": s.PayCents, "created_at": stampMS(s.CreatedAtMs), "buyer_masked": v.Row.BuyerMasked}
}

func (a *app) exactOrder(r *request) (any, error) {
	return a.exactOrderResult(r, true)
}
func (a *app) exactOrderResult(r *request, degraded bool) (any, error) {
	q := r.URL.Query()
	p, err := paging(r)
	if err != nil {
		return nil, err
	}
	if q.Get("buyer_phone") != "" || q.Get("from") != "" || q.Get("to") != "" {
		return nil, errs.Degraded("order_platform_search")
	}
	var shop int64
	if raw := q.Get("shop_id"); raw != "" {
		shop, err = parseID(raw, "shop_id")
		if err != nil {
			return nil, err
		}
	}
	items, shops := []object{}, []object{}
	var total int64
	if no := q.Get("order_no"); no != "" {
		v, err := a.loadOrder(r, no)
		if err != nil && !errs.Is(err, errs.NotFound) {
			return nil, err
		}
		if err == nil && (shop == 0 || shop == v.Row.Summary.ShopId) {
			total = 1
			if p.number == 1 {
				items = append(items, orderRow(v))
			}
			shops = append(shops, object{"id": sid(v.Row.Summary.ShopId), "name": v.Row.Summary.ShopName})
		}
	}
	out := p.result(items, total)
	out["shops"] = shops
	if degraded {
		out["degraded"] = []string{"order_index"}
	}
	return out, nil
}

func (a *app) orderDetail(r *request) (any, error) {
	v, err := a.loadOrder(r, r.PathValue("no"))
	if err != nil {
		return nil, err
	}
	out := orderRow(v)
	p := v.Price
	out["items_cents"], out["discount_cents"], out["platform_subsidy_cents"], out["shipping_cents"] = p.ItemsCents, p.ShopDiscountCents+p.PlatformDiscountCents, p.PlatformDiscountCents, p.ShippingCents
	out["commission_cents"] = v.CommissionCents
	if v.IsSetShipmentCarrier() {
		out["shipment"] = object{"carrier": v.GetShipmentCarrier(), "waybill_no": v.GetShipmentWaybillNo()}
	}
	lines, timeline := []object{}, []object{}
	for _, l := range v.Row.Summary.Lines {
		lines = append(lines, object{"id": sid(l.Id), "sku_id": sid(l.SkuId), "title": l.Title, "image": l.Image, "spec_label": l.SpecLabel, "quantity": l.Quantity, "price_cents": l.PriceCents, "pay_cents": l.PayCents, "refunded_cents": l.RefundedCents})
	}
	for _, t := range v.Timeline {
		timeline = append(timeline, object{"status": t.Status, "time": stampMS(t.AtMs)})
	}
	out["lines"], out["timeline"] = lines, timeline
	out["aftersale_status"] = v.Row.Summary.AftersaleStatus
	return out, nil
}

func (a *app) arbitrations(r *request) (any, error) {
	p, err := paging(r)
	if err != nil {
		return nil, err
	}
	v, err := a.aftersale.ListArbitrations(rpc.WithOperationsKey(r.Context(), a.arbitrationKey), &aftersale.ArbitrationReq{
		Status: r.URL.Query().Get("status"), Page: int32(p.number), PageSize: int32(p.size),
	})
	if err != nil {
		return nil, err
	}
	items := make([]object, 0, len(v.Items))
	for _, row := range v.Items {
		x := row.Application
		status, amount := "pending", x.AmountCents
		if row.IsSetRuling() {
			status, amount = "ruled", row.GetRequestedCents()
		}
		claim := strings.TrimSpace(x.Reason + " " + x.Description)
		if row.GetEscalationReason() != "" {
			claim += "。申请介入时补充：" + row.GetEscalationReason()
		}
		items = append(items, object{"as_no": x.AsNo, "order_no": x.OrderNo, "shop_name": x.ShopName,
			"item_title": x.Line.Title, "image": x.Line.Image, "status": status, "case_status": x.Status,
			"amount_cents": amount, "escalated_at": stampMS(row.EscalatedAtMs), "buyer_masked": "已脱敏",
			"buyer_claim": claim, "merchant_claim": row.MerchantClaim, "evidence": []object{},
			"ruling": row.GetRulingReason(), "ruling_decision": row.GetRuling(), "ruled_cents": row.GetRuledCents(),
			"operation_id": row.GetOperationId()})
	}
	return p.result(items, v.Total), nil
}

func (a *app) ruleArbitration(r *request) (any, error) {
	no := r.PathValue("no")
	if err := businessNo(no, "as_no", 'A'); err != nil {
		return nil, err
	}
	var in struct {
		Decision string `json:"decision"`
		Amount   int64  `json:"amount_cents"`
		Reason   string `json:"reason"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	if err := reason(r, in.Reason); err != nil {
		return nil, err
	}
	r.refs = []string{no}
	if err := r.persistIntent(); err != nil {
		return nil, err
	}
	out, err := a.aftersale.Rule(rpc.WithOperationsKey(r.Context(), a.arbitrationKey), &aftersale.RulingReq{AsNo: no, Decision: in.Decision, AmountCents: in.Amount, Reason: r.reason, OperationId: r.id})
	if err != nil {
		return nil, err
	}
	return object{"as_no": out.AsNo, "status": out.Status, "amount_cents": out.AmountCents}, nil
}

func (a *app) shopAccount(r *request) (any, error) {
	id, err := parseID(r.PathValue("id"), "id")
	if err != nil {
		return nil, err
	}
	kind := r.PathValue("type")
	if !slices.Contains([]string{"merchant_pending", "merchant_available", "merchant_frozen"}, kind) {
		return nil, errs.InvalidField("type", "需要商家待结算、可提现或冻结账户类型")
	}
	v, err := a.settlement.GetAccount(r.Context(), &settlement.GetAccountReq{OwnerType: "merchant", OwnerId: id, Type: kind})
	if err != nil {
		return nil, err
	}
	return object{"id": sid(v.Id), "shop_id": sid(v.OwnerId), "type": v.Type, "balance_cents": v.BalanceCents}, nil
}

func (a *app) getPayment(r *request) (any, error) {
	no := r.PathValue("no")
	if err := businessNo(no, "payment_no", 'P'); err != nil {
		return nil, err
	}
	v, err := a.payment.GetPayment(r.Context(), &payment.ByNoReq{No: no})
	if err != nil {
		return nil, err
	}
	out := object{"payment_no": v.PaymentNo, "trade_no": v.TradeNo, "status": v.Status, "amount_cents": v.AmountCents}
	if v.PaidAtMs != nil {
		out["paid_at"] = stampMS(*v.PaidAtMs)
	}
	return out, nil
}

func (a *app) modelRoutes(r *request) (any, error) {
	v, err := a.llm.Routes(r.Context(), &llm.Empty{})
	if err != nil {
		return nil, err
	}
	var routes struct {
		Items []json.RawMessage `json:"items"`
	}
	if err := json.Unmarshal([]byte(v.Json), &routes); err != nil {
		return nil, err
	}
	models := []string{}
	for _, item := range routes.Items {
		var row struct{ Primary, Fallback string }
		if err := json.Unmarshal(item, &row); err != nil {
			return nil, err
		}
		if row.Primary != "" {
			models = append(models, row.Primary)
		}
		if row.Fallback != "" {
			models = append(models, row.Fallback)
		}
	}
	slices.Sort(models)
	return object{"items": routes.Items, "models": slices.Compact(models)}, nil
}

func (a *app) modelMetering(r *request) (any, error) {
	q := r.URL.Query()
	from, e1 := time.Parse(time.RFC3339, q.Get("from"))
	to, e2 := time.Parse(time.RFC3339, q.Get("to"))
	if e1 != nil || e2 != nil || !from.Before(to) || to.Sub(from) > 31*24*time.Hour {
		return nil, errs.Invalid("from 和 to 须为 RFC3339 时间，跨度最多 31 天")
	}
	v, err := a.llm.Metering(r.Context(), &llm.MeteringReq{From: from.Format(time.RFC3339), To: to.Format(time.RFC3339)})
	if err != nil {
		return nil, err
	}
	return json.RawMessage(v.Json), nil
}
