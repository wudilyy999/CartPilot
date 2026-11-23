package main

import (
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/marketing"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/rpc"
	"github.com/google/uuid"
	"golang.org/x/sync/errgroup"
)

func (a *app) marketingRoutes(route func(string, string, mode, action)) {
	route("GET /campaigns", "marketing:view", read, a.campaigns)
	route("GET /campaigns/operations/{kind}/{operation_id}", "marketing:view", read, a.campaignOperation)
	route("POST /campaigns/coupons", "marketing:edit", rpcWrite, a.createCoupon)
	route("POST /campaigns/coupons/{id}/activate", "marketing:edit", rpcWrite, a.activateCoupon)
	route("POST /flash-sales/sessions", "flash:manage", rpcWrite, a.createFlash)
	route("GET /flash-sales/sessions/{id}", "marketing:view", read, a.flashSession)
	route("POST /flash-sales/sessions/{id}/warmup", "flash:manage", rpcWrite, a.warmupFlash)
	route("GET /flash-sales/sessions/{id}/warmup-status", "marketing:view", read, a.flashWarmup)
	route("POST /flash-sales/activities/{id}/reconcile", "flash:manage", rpcWrite, a.reconcileFlash)
	route("POST /flash-sales/registrations/{id}/decision", "flash:manage", replayableRPCWrite, a.decideFlash)
}

func (a *app) campaignOperation(r *request) (any, error) {
	operationID := r.PathValue("operation_id")
	id, err := uuid.Parse(operationID)
	if err != nil || id.String() != operationID || id.Version() != 4 || id.Variant() != uuid.RFC4122 {
		return nil, errs.InvalidField("operation_id", "需要原审计请求号（UUIDv4）")
	}
	req := &marketing.ByOperationIdReq{OperationId: operationID}
	kind := r.PathValue("kind")
	switch kind {
	case "platform_coupon":
		v, err := a.marketing.GetPlatformTemplateByOperation(r.Context(), req)
		if err != nil {
			return nil, err
		}
		return object{"id": sid(v.Id), "kind": kind, "operation_id": operationID, "title": v.Input.GetCampaignTitle(), "status": v.Status,
			"can_activate": v.Status == "draft" && v.Input.ValidToMs > time.Now().UnixMilli(), "coupon_rule": couponRule(v.Input)}, nil
	case "flash_session":
		v, err := a.marketing.GetFlashSessionByOperation(r.Context(), req)
		if err != nil {
			return nil, err
		}
		return object{"id": sid(v.Id), "kind": kind, "operation_id": operationID, "title": flashTitle(v.Input.GetCampaignTitle(), v.Id),
			"status": campaignStatus(time.Now().UnixMilli(), v.Input.StartAtMs, v.Input.EndAtMs)}, nil
	default:
		return nil, errs.InvalidField("kind", "需要 platform_coupon 或 flash_session")
	}
}

func (a *app) createCoupon(r *request) (any, error) {
	var in struct {
		Title       string    `json:"title"`
		Kind        string    `json:"kind"`
		Threshold   int64     `json:"threshold_cents"`
		Value       int64     `json:"value"`
		MaxDiscount int64     `json:"max_discount_cents"`
		Total       int64     `json:"total"`
		UserLimit   int32     `json:"per_user_limit"`
		From        time.Time `json:"valid_from"`
		To          time.Time `json:"valid_to"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	if !textSize(in.Title, 1, 80) || in.Threshold < 0 || in.Value <= 0 || in.Total <= 0 || in.UserLimit < 1 || int64(in.UserLimit) > in.Total ||
		in.From.IsZero() || !in.From.Before(in.To) || !in.To.After(time.Now()) || in.From.Year() < 1000 || in.To.Year() > 9999 {
		return nil, errs.Invalid("券名称、金额、发行量、限领或有效期不合法")
	}
	switch in.Kind {
	case "full_reduction":
		if in.Value > in.Threshold || in.MaxDiscount != 0 {
			return nil, errs.InvalidField("value", "满减金额不能超过使用门槛")
		}
	case "discount":
		if in.Value >= 1000 || in.MaxDiscount < 0 {
			return nil, errs.InvalidField("value", "折扣值为 1–999 的千分比")
		}
	default:
		return nil, errs.InvalidField("kind", "需要 full_reduction 或 discount")
	}
	req := &marketing.TemplateInput{Issuer: "platform", Type: in.Kind, ThresholdCents: in.Threshold, Value: in.Value, MaxDiscountCents: in.MaxDiscount,
		Total: in.Total, PerUserLimit: in.UserLimit, ValidFromMs: in.From.UnixMilli(), ValidToMs: in.To.UnixMilli()}
	title := strings.TrimSpace(in.Title)
	req.CampaignTitle, req.OperationId = &title, &r.id
	id, err := a.marketing.CreateTemplate(r.Context(), req)
	if err != nil {
		return nil, err
	}
	r.refs = []string{sid(id)}
	return object{"id": sid(id), "status": "draft"}, nil
}

func (a *app) activateCoupon(r *request) (any, error) {
	id, err := parseID(r.PathValue("id"), "id")
	if err != nil {
		return nil, err
	}
	req := &marketing.ByIdReq{Id: id}
	v, err := a.marketing.GetTemplate(r.Context(), req)
	if err != nil {
		return nil, err
	}
	if v.Input.Issuer != "platform" || v.Input.ShopId != 0 {
		return nil, errs.NotFound
	}
	if v.Input.ValidToMs <= time.Now().UnixMilli() {
		return nil, errs.Conflict("ended")
	}
	r.refs = []string{sid(id)}
	if v.Status != "active" {
		if err := r.persistIntent(); err != nil {
			return nil, err
		}
		if _, err := a.marketing.ActivateTemplate(r.Context(), req); err != nil {
			return nil, err
		}
	}
	title := v.Input.GetCampaignTitle()
	if title == "" {
		title = v.GetTitle()
	}
	return object{"id": sid(id), "title": title, "status": "active"}, nil
}

func campaignStatus(now, from, to int64) string {
	switch {
	case now >= to:
		return "ended"
	case now >= from:
		return "live"
	default:
		return "scheduled"
	}
}

func couponRule(in *marketing.TemplateInput) object {
	return object{"kind": in.Type, "threshold_cents": in.ThresholdCents, "value": in.Value, "max_discount_cents": in.MaxDiscountCents}
}

func (a *app) campaigns(r *request) (any, error) {
	p, err := paging(r)
	if err != nil {
		return nil, err
	}
	page := &marketing.AdminPage{Offset: int32(p.offset()), Limit: int32(p.size)}
	var templates *marketing.PlatformTemplates
	var sessions *marketing.FlashSessions
	group, ctx := errgroup.WithContext(r.Context())
	group.Go(func() error {
		res, err := a.marketing.ListPlatformTemplates(ctx, page)
		templates = res
		return err
	})
	group.Go(func() error {
		res, err := a.marketing.ListAdminFlashSessions(ctx, page)
		sessions = res
		return err
	})
	if err := group.Wait(); err != nil {
		return nil, err
	}
	couponIDs := []int64{}
	for _, v := range templates.Items {
		if v.Input.GetCampaignTitle() == "" {
			couponIDs = append(couponIDs, v.Id)
		}
	}
	flashIDs := []int64{}
	for _, v := range sessions.Items {
		if v.Input.GetCampaignTitle() == "" {
			flashIDs = append(flashIDs, v.Id)
		}
	}
	couponLabels, err := legacyCampaignLabels(r, "coupon", couponIDs)
	if err != nil {
		return nil, err
	}
	flashLabels, err := legacyCampaignLabels(r, "flash", flashIDs)
	if err != nil {
		return nil, err
	}
	now := time.Now().UnixMilli()
	items := make([]object, 0, len(templates.Items)+len(sessions.Items))
	for _, v := range templates.Items {
		in := v.Input
		status, title := campaignStatus(now, in.ValidFromMs, in.ValidToMs), in.GetCampaignTitle()
		if title == "" {
			title = couponLabels[v.Id]
			if title == "" {
				title = v.Title
			}
		}
		if v.Status == "ended" {
			status = "ended"
		} else if v.Status == "draft" && status != "ended" {
			status = "stopped"
		}
		items = append(items, object{"id": sid(v.Id), "kind": "platform_coupon", "title": title, "operation_id": in.GetOperationId(),
			"period": object{"from": stampMS(in.ValidFromMs), "to": stampMS(in.ValidToMs)}, "status": status, "template_status": v.Status,
			"coupon_rule": couponRule(in),
			"metrics":     []object{{"label": "已领", "value": sid(v.Claimed)}, {"label": "发行", "value": sid(in.Total)}}})
	}
	for _, v := range sessions.Items {
		in := v.Input
		title := in.GetCampaignTitle()
		if title == "" {
			title = flashLabels[v.Id]
		}
		items = append(items, object{"id": sid(v.Id), "kind": "flash_session", "title": flashTitle(title, v.Id), "operation_id": in.GetOperationId(),
			"period": object{"from": stampMS(in.StartAtMs), "to": stampMS(in.EndAtMs)},
			"status": campaignStatus(now, in.StartAtMs, in.EndAtMs), "metrics": []object{}})
	}
	return object{"items": items, "coupon_total": templates.Total, "flash_total": sessions.GetTotal(), "page": p.number, "page_size": p.size}, nil
}

func (a *app) createFlash(r *request) (any, error) {
	var in struct {
		Title    string    `json:"title"`
		Start    time.Time `json:"starts_at"`
		End      time.Time `json:"ends_at"`
		Deadline time.Time `json:"register_deadline"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	if !textSize(in.Title, 1, 80) || !in.Deadline.After(time.Now()) || !in.Deadline.Before(in.Start) || !in.Start.Before(in.End) || in.End.Year() > 9999 {
		return nil, errs.Invalid("秒杀场次名称或时间不合法")
	}
	title := strings.TrimSpace(in.Title)
	id, err := a.marketing.CreateFlashSession(r.Context(), &marketing.FlashSessionInput{
		StartAtMs: in.Start.UnixMilli(), EndAtMs: in.End.UnixMilli(), RegisterDeadlineMs: in.Deadline.UnixMilli(),
		CampaignTitle: &title, OperationId: &r.id,
	})
	if err != nil {
		return nil, err
	}
	r.refs = []string{sid(id)}
	return object{"id": sid(id)}, nil
}

func legacyCampaignLabels(r *request, kind string, ids []int64) (map[int64]string, error) {
	labels := map[int64]string{}
	if len(ids) == 0 {
		return labels, nil
	}
	args := []any{kind}
	for _, id := range ids {
		args = append(args, id)
	}
	rows, err := r.q.QueryContext(r.Context(), `SELECT domain_id,title FROM admin_campaign_label WHERE kind=? AND domain_id IN (`+strings.Repeat("?,", len(ids)-1)+"?)", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var title string
		if err := rows.Scan(&id, &title); err != nil {
			return nil, err
		}
		labels[id] = title
	}
	return labels, rows.Err()
}

func flashTitle(name string, id int64) string {
	if name != "" {
		return name
	}
	return "秒杀场次 " + sid(id)
}

func (a *app) flashSessionData(r *request) (*marketing.FlashSession, *marketing.FlashActivities, error) {
	id, err := parseID(r.PathValue("id"), "id")
	if err != nil {
		return nil, nil, err
	}
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return nil, nil, errs.Invalid("查询参数格式不正确")
	}
	var afterID int64
	if values, ok := query["after_id"]; ok {
		if len(values) != 1 {
			return nil, nil, errs.InvalidField("after_id", "只能提供一个活动起点")
		}
		afterID, err = parseID(values[0], "after_id")
		if err != nil {
			return nil, nil, err
		}
	}
	ctx := r.Context()
	req := &marketing.ByIdReq{Id: id}
	session, err := a.marketing.GetFlashSession(ctx, req)
	if err != nil {
		return nil, nil, err
	}
	activities, err := a.marketing.ListAdminFlashActivities(ctx, &marketing.FlashActivityPage{SessionId: id, AfterId: afterID})
	return session, activities, err
}

func nextFlashCursor(activities *marketing.FlashActivities) string {
	if activities.IsSetNextAfterId() {
		return sid(activities.GetNextAfterId())
	}
	return ""
}

func (a *app) flashSession(r *request) (any, error) {
	session, activities, err := a.flashSessionData(r)
	if err != nil {
		return nil, err
	}
	title := session.Input.GetCampaignTitle()
	if title == "" {
		labels, err := legacyCampaignLabels(r, "flash", []int64{session.Id})
		if err != nil {
			return nil, err
		}
		title = labels[session.Id]
	}
	items := []object{}
	for _, x := range activities.Items {
		items = append(items, flashActivity(x))
	}
	page := int64(1)
	if raw := r.URL.Query().Get("registration_page"); raw != "" {
		page, err = strconv.ParseInt(raw, 10, 32)
		if err != nil || page < 1 || page > 10000 {
			return nil, errs.InvalidField("registration_page", "页码须为 1 至 10000")
		}
	}
	const size = 20
	regs, err := a.marketing.ListSessionRegistrations(rpc.WithOperationsKey(r.Context(), a.flashOpsKey), &marketing.SessionRegistrationPage{SessionId: session.Id, Offset: int32(page-1) * size, Limit: size})
	if err != nil {
		return nil, err
	}
	registrations := make([]object, 0, len(regs.Items))
	for _, v := range regs.Items {
		registrations = append(registrations, object{"id": sid(v.Id), "sku_id": sid(v.Input.SkuId), "shop_id": sid(v.Input.ShopId), "title": v.Title, "spec_label": v.SpecLabel, "image": v.Image, "shop_name": v.ShopName, "price_cents": v.PriceCents, "flash_price_cents": v.Input.FlashPriceCents, "quantity": v.Input.Total, "per_user_limit": v.Input.PerUserLimit, "status": v.Status, "reject_reason": v.RejectReason})
	}
	in := session.Input
	return object{"id": sid(session.Id), "title": flashTitle(title, session.Id), "starts_at": stampMS(in.StartAtMs), "ends_at": stampMS(in.EndAtMs),
		"register_deadline": stampMS(in.RegisterDeadlineMs), "warmup": summarizeWarmup(activities.Items), "items": items,
		"next_after_id": nextFlashCursor(activities), "registrations": registrations, "registration_total": regs.Total, "registration_page": page, "registration_page_size": size}, nil
}

func summarizeWarmup(items []*marketing.FlashActivity) string {
	ready := len(items) > 0
	for _, item := range items {
		if item.Status == "frozen" {
			return "mismatch"
		}
		ready = ready && item.Status == "active"
	}
	if ready {
		return "ready"
	}
	return "not_started"
}

func flashActivity(v *marketing.FlashActivity) object {
	in := v.Input
	return object{"id": sid(v.Id), "activity_sku_id": sid(v.Id), "sku_id": sid(in.SkuId), "shop_id": sid(in.ShopId), "session_id": sid(in.SessionId),
		"flash_price_cents": in.FlashPriceCents, "total": in.Total, "per_user_limit": in.PerUserLimit, "status": v.Status, "budget": v.Budget, "remaining": v.Remaining, "reserved": v.Reserved}
}

func (a *app) decideFlash(r *request) (any, error) {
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
	switch in.Decision {
	case "approve":
	case "reject":
		if err := reason(r, in.Reason); err != nil {
			return nil, err
		}
	default:
		return nil, errs.InvalidField("decision", "需要 approve 或 reject")
	}
	r.refs = []string{sid(id)}
	if err := r.persistIntent(); err != nil {
		return nil, err
	}
	v, err := a.marketing.DecideFlash(rpc.WithOperationsKey(r.Context(), a.flashOpsKey), &marketing.FlashDecision{Id: id, Approve: in.Decision == "approve", Reason: &r.reason})
	if err != nil {
		return nil, err
	}
	return flashActivity(v), nil
}

func (a *app) warmupFlash(r *request) (any, error) {
	session, activities, err := a.flashSessionData(r)
	if err != nil {
		return nil, err
	}
	if len(activities.Items) == 0 {
		return nil, errs.Conflict("no_approved_activities")
	}
	results := make([]object, len(activities.Items))
	r.refs = make([]string, len(activities.Items))
	for i, activity := range activities.Items {
		r.refs[i] = sid(activity.Id)
	}
	if err := r.persistIntent(); err != nil {
		return nil, err
	}
	group, ctx := errgroup.WithContext(r.Context())
	group.SetLimit(10)
	for i, activity := range activities.Items {
		group.Go(func() error {
			item := object{"activity_sku_id": sid(activity.Id), "ok": true}
			results[i] = item
			_, err := a.marketing.WarmupFlash(ctx, &marketing.ByIdReq{Id: activity.Id})
			if err == nil {
				return nil
			}
			if e, ok := errs.As(err); ok && e.Status < 500 {
				item["ok"], item["code"], item["message"] = false, e.Code, e.Message
				return nil
			}
			return err
		})
	}
	if err := group.Wait(); err != nil {
		return nil, err
	}
	failed := 0
	for _, item := range results {
		if item["ok"] == false {
			failed++
		}
	}
	r.recordBatch(len(results), failed)
	return object{"id": sid(session.Id), "results": results, "next_after_id": nextFlashCursor(activities)}, nil
}

func (a *app) flashWarmup(r *request) (any, error) {
	_, activities, err := a.flashSessionData(r)
	if err != nil {
		return nil, err
	}
	items := []object{}
	for _, v := range activities.Items {
		items = append(items, object{"activity_sku_id": sid(v.Id), "status": v.Status, "remaining": v.Remaining})
	}
	return object{"warmup": summarizeWarmup(activities.Items), "items": items, "next_after_id": nextFlashCursor(activities), "reconciled": false}, nil
}

func (a *app) reconcileFlash(r *request) (any, error) {
	id, err := parseID(r.PathValue("id"), "id")
	if err != nil {
		return nil, err
	}
	r.refs = []string{sid(id)}
	if err := r.persistIntent(); err != nil {
		return nil, err
	}
	// 领域的 GetFlashWarmupStatus 可能关闭 Redis 入口和冻结活动，不能在 HTTP GET 中调用。
	v, err := a.marketing.GetFlashWarmupStatus(r.Context(), &marketing.ByIdReq{Id: id})
	if err != nil {
		return nil, err
	}
	return object{"activity_sku_id": sid(id), "status": v.Status, "remaining": v.Remaining, "pending": v.Pending}, nil
}
