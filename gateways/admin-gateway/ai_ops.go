package main

import (
	"encoding/json"
	"sort"
	"time"

	llm "github.com/Zesadv7/voyacart-agent/api/gen/llm"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/opsapi"
)

func init() {
	permissions["ai:run:view"] = "查看脱敏运行记录"
	permissions["ai:run:label"] = "标注运行"
	permissions["ai:eval:view"] = "查看评测集和结果"
	permissions["ai:eval:run"] = "维护用例及执行评测"
}
func (a *app) aiRoutes(route func(string, string, mode, action)) {
	route("GET /ai/runs", "ai:run:view", read, a.aiOps("ai-runs"))
	route("GET /ai/runs/{id}", "ai:run:view", read, a.aiOps("ai-detail"))
	route("POST /ai/runs/{id}/label", "ai:run:label", rpcWrite, a.aiOps("ai-label"))
	route("GET /ai/eval-suites", "ai:eval:view", read, a.aiOps("ai-suites"))
	route("POST /ai/eval-suites", "ai:eval:run", replayableRPCWrite, a.aiOps("ai-suite-create"))
	route("POST /ai/eval-cases/{id}/approve", "ai:eval:run", rpcWrite, a.aiOps("ai-case-approve"))
	route("GET /ai/eval-runs", "ai:eval:view", read, a.aiOps("ai-eval-runs"))
	route("GET /ai/eval-runs/{id}", "ai:eval:view", read, a.aiOps("ai-eval-report"))
	route("POST /ai/eval-runs", "ai:eval:run", replayableRPCWrite, a.aiOps("ai-eval-start"))
}
func (a *app) evalScenes(r *request) (map[string]int, error) {
	routes, err := a.llm.Routes(r.Context(), &llm.Empty{})
	if err != nil {
		return nil, err
	}
	var data struct {
		Items []struct {
			Scene     string
			Available bool
			MaxOutput int `json:"max_output"`
		}
	}
	if err = json.Unmarshal([]byte(routes.Json), &data); err != nil {
		return nil, err
	}
	scenes := map[string]int{}
	for _, row := range data.Items {
		if row.Available && row.MaxOutput > 0 {
			scenes[row.Scene] = min(row.MaxOutput, 512)
		}
	}
	return scenes, nil
}
func (a *app) aiOps(op string) action {
	return func(r *request) (any, error) {
		q := opsapi.AIInput{RequestID: r.id}
		var err error
		if id := r.PathValue("id"); id != "" {
			q.ID, err = parseID(id, "id")
			if err != nil {
				return nil, err
			}
			r.refs = []string{id}
		}
		switch op {
		case "ai-runs":
			p, err := paging(r)
			if err != nil {
				return nil, err
			}
			q.Limit, q.Offset = p.size, p.offset()
			v := r.URL.Query()
			q.Actor, q.Tool, q.Status, q.Label = v.Get("actor"), v.Get("tool"), v.Get("status"), v.Get("label")
			if v.Get("from") != "" {
				t, err := time.Parse(time.RFC3339, v.Get("from"))
				if err != nil {
					return nil, errs.Invalid("起始时间无效")
				}
				q.From = &t
			}
		case "ai-label", "ai-suite-create", "ai-case-approve", "ai-eval-start":
			var in struct {
				Name, Role, Model, Prompt, Expected, Note string
				Labels                                    []string
				Suite                                     string `json:"suite_id"`
			}
			if err := decode(r, &in); err != nil {
				return nil, err
			}
			q.Name, q.Role, q.Scene, q.Prompt, q.Expected, q.Note, q.Labels = in.Name, in.Role, in.Model, in.Prompt, in.Expected, in.Note, in.Labels
			if in.Suite != "" {
				q.Suite, err = parseID(in.Suite, "suite_id")
				if err != nil {
					return nil, err
				}
				r.refs = append(r.refs, in.Suite)
			}
			if op == "ai-eval-start" {
				scenes, err := a.evalScenes(r)
				if err != nil {
					return nil, err
				}
				q.MaxTokens = scenes[q.Scene]
				if q.MaxTokens == 0 {
					return nil, errs.Invalid("该模型路由当前不可用")
				}
			}
			if err := r.persistIntent(); err != nil {
				return nil, err
			}
		}
		var out object
		if err := a.opsCall(r.Context(), r, "agent", op, q, &out); err != nil {
			return nil, err
		}
		if op == "ai-detail" || op == "ai-eval-report" {
			meterOp := "run-calls"
			if op == "ai-eval-report" {
				meterOp = "eval-calls"
			}
			var calls struct{ Items []map[string]any }
			if err := opsapi.Call(r.Context(), a.signer, r.staff.id, "llm-gateway", a.llmOpsAddr, meterOp, opsapi.AIInput{ID: q.ID}, &calls); err != nil {
				a.log.Warn("运行模型账本暂不可用", "run_id", q.ID, "err", err)
				out["metering_status"] = "unavailable"
			} else {
				out["model_calls"] = calls.Items
				out["metering_status"] = "available"
			}
		}
		if op == "ai-suites" {
			scenes, err := a.evalScenes(r)
			if err != nil {
				a.log.Warn("评测路由暂不可用", "err", err)
				out["routes_unavailable"] = true
			}
			names := []string{}
			for scene := range scenes {
				names = append(names, scene)
			}
			sort.Strings(names)
			out["models"] = names
		}
		if op == "ai-runs" {
			out["page_size"] = q.Limit
			out["page"] = q.Offset/q.Limit + 1
		}
		return out, nil
	}
}
