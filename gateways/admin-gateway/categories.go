package main

import (
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/opsapi"
)

func init() {
	permissions["category:view"] = "查看商品类目与佣金"
	permissions["category:edit"] = "维护商品类目、佣金及属性"
}
func (a *app) categoryRoutes(route func(string, string, mode, action)) {
	route("GET /categories", "category:view", read, a.categories("category-list"))
	for pattern, op := range map[string]string{"POST /categories": "category-create", "PUT /categories/{id}": "category-rename", "PUT /categories/{id}/commission": "category-commission", "PUT /categories/{id}/attributes": "category-attributes"} {
		route(pattern, "category:edit", replayableRPCWrite, a.categories(op))
	}
}
func (a *app) categories(op string) action {
	return func(r *request) (any, error) {
		var q opsapi.CategoryChange
		if op != "category-list" {
			raw := r.PathValue("id")
			switch op {
			case "category-create":
				var in struct {
					Name   string
					Parent string `json:"parent_id"`
				}
				if err := decode(r, &in); err != nil {
					return nil, err
				}
				raw, q.Name = in.Parent, in.Name
			case "category-rename":
				var in struct{ Name string }
				if err := decode(r, &in); err != nil {
					return nil, err
				}
				q.Name = in.Name
			case "category-commission":
				var in struct {
					Rate   *int `json:"rate_bp"`
					Reason string
				}
				if err := decode(r, &in); err != nil {
					return nil, err
				}
				if err := reason(r, in.Reason); err != nil {
					return nil, err
				}
				q.Rate = in.Rate
			case "category-attributes":
				var in struct{ Items *[]opsapi.CategoryAttribute }
				if err := decode(r, &in); err != nil {
					return nil, err
				}
				if in.Items == nil {
					return nil, errs.Invalid("请提交属性列表")
				}
				q.Attributes = *in.Items
			}
			id, err := parseID(raw, "category_id")
			if err != nil {
				return nil, err
			}
			q.ID, q.RequestID = id, r.id
			r.refs = []string{sid(id)}
			if err := r.persistIntent(); err != nil {
				return nil, err
			}
		}
		var out object
		err := a.opsCall(r.Context(), r, "product", op, q, &out)
		return out, err
	}
}
