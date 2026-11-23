package main

import (
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/opsapi"
	"regexp"
	"time"
)

var eventStreamID = regexp.MustCompile(`^[0-9]{1,20}-[0-9]{1,20}$`)

func init() {
	permissions["risk:view"] = "查看秒杀风控"
	permissions["risk:blocklist:edit"] = "处置风险事件与黑名单"
	permissions["risk:rule:edit"] = "修改秒杀风控规则"
}
func (a *app) riskRoutes(route func(string, string, mode, action)) {
	for path, op := range map[string]string{"/risk/events": "risk-events", "/risk/blocklist": "risk-blocklist", "/risk/rules": "risk-rules"} {
		route("GET "+path, "risk:view", read, a.risk(op))
	}
	for path, op := range map[string]string{"POST /risk/blocklist": "risk-add", "DELETE /risk/blocklist/{id}": "risk-remove", "POST /risk/events/{id}/dismiss": "risk-dismiss"} {
		route(path, "risk:blocklist:edit", rpcWrite, a.risk(op))
	}
	route("PUT /risk/rules/{id}", "risk:rule:edit", rpcWrite, a.risk("risk-rule"))
}
func (a *app) risk(op string) action {
	return func(r *request) (any, error) {
		q := opsapi.RiskInput{ID: r.PathValue("id")}
		var p page
		switch op {
		case "risk-events":
			var err error
			p, err = paging(r)
			if err != nil {
				return nil, err
			}
			q.Type = r.URL.Query().Get("type")
			q.Offset, q.Limit = p.offset(), p.size
		case "risk-add":
			var in struct {
				Kind, Value, Reason string
				Expires             *time.Time `json:"expires_at"`
				EventID             string     `json:"event_id"`
			}
			if err := decode(r, &in); err != nil {
				return nil, err
			}
			if err := reason(r, in.Reason); err != nil {
				return nil, err
			}
			if in.EventID != "" && !eventStreamID.MatchString(in.EventID) {
				return nil, errs.Invalid("风险事件编号无效")
			}
			q.Kind, q.Value, q.Reason, q.EventID, q.Expires = in.Kind, in.Value, r.reason, in.EventID, in.Expires
		case "risk-dismiss":
			if !eventStreamID.MatchString(q.ID) {
				return nil, errs.Invalid("风险事件编号无效")
			}
			var in struct{ Reason string }
			if err := decode(r, &in); err != nil {
				return nil, err
			}
			if err := reason(r, in.Reason); err != nil {
				return nil, err
			}
			q.Reason = r.reason
		case "risk-rule":
			var in struct {
				Threshold int
				Enabled   *bool
			}
			if err := decode(r, &in); err != nil {
				return nil, err
			}
			q.Threshold, q.Enabled = in.Threshold, in.Enabled
		}
		if r.Method != "GET" {
			if q.ID != "" {
				r.refs = []string{q.ID}
			} else if q.EventID != "" {
				r.refs = []string{q.EventID}
			}
			if err := r.persistIntent(); err != nil {
				return nil, err
			}
		}
		var out object
		if err := a.opsCall(r.Context(), r, "marketing", op, q, &out); err != nil {
			return nil, err
		}
		if op == "risk-events" {
			out["page"], out["page_size"] = p.number, p.size
		}
		return out, nil
	}
}
