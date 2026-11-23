package main

import (
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/ratelimit"
	"strconv"
	"time"
)

func init() {
	permissions["ops:switch:view"] = "查看降级开关和限流"
	permissions["ops:switch:edit"] = "修改降级开关"
	permissions["ops:ratelimit:edit"] = "调整买家网关限流"
}
func (a *app) switchRoutes(route func(string, string, mode, action)) {
	route("GET /ops/switches", "ops:switch:view", read, a.switches)
	route("PUT /ops/switches/order_index", "ops:switch:edit", localWrite, a.setOrderSearch)
	route("GET /ops/rate-limits", "ops:switch:view", read, a.rateLimits)
	route("PUT /ops/rate-limits/{key}", "ops:ratelimit:edit", rpcWrite, a.setRateLimit)
}
func (a *app) switches(r *request) (any, error) {
	var enabled bool
	var actor string
	var at time.Time
	if err := r.q.QueryRowContext(r.Context(), "SELECT enabled,updated_by,updated_at FROM admin_order_search_switch WHERE id=1").Scan(&enabled, &actor, &at); err != nil {
		return nil, err
	}
	return object{"items": []object{{"key": "order_index", "label": "运营订单范围检索", "description": "关闭后仅支持完整订单号查询", "enabled": enabled, "auto": false, "updated_by": actor, "updated_at": at}}}, nil
}
func (a *app) setOrderSearch(r *request) (any, error) {
	var in struct {
		Enabled *bool
		Reason  string
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	if in.Enabled == nil {
		return nil, errs.Invalid("请指定开关状态")
	}
	if err := reason(r, in.Reason); err != nil {
		return nil, err
	}
	_, err := r.q.ExecContext(r.Context(), "UPDATE admin_order_search_switch SET enabled=?,updated_by=?,updated_at=UTC_TIMESTAMP(3) WHERE id=1", *in.Enabled, r.staff.name)
	return object{"enabled": *in.Enabled}, err
}
func (a *app) configuredOrderSearch(r *request) (any, error) {
	var enabled bool
	if err := r.q.QueryRowContext(r.Context(), "SELECT enabled FROM admin_order_search_switch WHERE id=1").Scan(&enabled); err != nil {
		return nil, err
	}
	if !enabled {
		return a.exactOrder(r)
	}
	return a.searchOrders(r)
}
func (a *app) rateLimits(r *request) (any, error) {
	if a.settingsRedis == nil {
		return nil, errs.Degraded("rate_limits")
	}
	items := []object{}
	for _, rule := range ratelimit.BuyerPublicRules {
		v, err := a.settingsRedis.HGetAll(r.Context(), a.redisPrefix+"ops:limit:"+rule.Key).Result()
		if err != nil {
			return nil, err
		}
		row := object{"key": rule.Key, "label": rule.Label, "scope": "ip", "window": "1h", "limit": rule.Default, "updated_by": "系统默认"}
		if len(v) > 0 {
			n, err := strconv.Atoi(v["limit"])
			if err != nil {
				return nil, err
			}
			row["limit"], row["updated_by"], row["updated_at"] = n, v["actor"], v["at"]
		}
		items = append(items, row)
	}
	return object{"items": items}, nil
}
func (a *app) setRateLimit(r *request) (any, error) {
	if a.settingsRedis == nil {
		return nil, errs.Degraded("rate_limits")
	}
	key := r.PathValue("key")
	allowed := false
	for _, rule := range ratelimit.BuyerPublicRules {
		if rule.Key == key {
			allowed = true
			break
		}
	}
	if !allowed {
		return nil, errs.NotFound
	}
	var in struct {
		Limit  int
		Reason string
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	if in.Limit < 1 || in.Limit > 1000000 {
		return nil, errs.Invalid("限流阈值超出范围")
	}
	if err := reason(r, in.Reason); err != nil {
		return nil, err
	}
	if err := r.persistIntent(); err != nil {
		return nil, err
	}
	err := a.settingsRedis.HSet(r.Context(), a.redisPrefix+"ops:limit:"+key, "limit", in.Limit, "actor", r.staff.name, "at", time.Now().UTC().Format(time.RFC3339Nano)).Err()
	return object{"limit": in.Limit}, err
}
