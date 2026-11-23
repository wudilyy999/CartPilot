package agent

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"github.com/Zesadv7/voyacart-agent/pkg/opsapi"
	"github.com/google/uuid"
)

func TestOpsEvalFromRedactedRun(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	p := buyer(55)
	conv, err := e.svc.CreateConversation(ctx, p, "验收")
	if err != nil {
		t.Fatal(err)
	}
	run, err := e.svc.Start(ctx, p, conv.ID, "ops-fixture", "隐私测试原文", PageContext{})
	if err != nil {
		t.Fatal(err)
	}
	call := func(op string, q opsapi.AIInput) map[string]any {
		t.Helper()
		b, err := json.Marshal(q)
		if err != nil {
			t.Fatal(err)
		}
		v, err := e.svc.OpsAI(ctx, op, 92, b)
		if err != nil {
			t.Fatal(op, err)
		}
		b, err = json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), "隐私测试原文") {
			t.Fatal("泄露原文")
		}
		var out map[string]any
		if err = json.Unmarshal(b, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	parse := func(v any) int64 {
		t.Helper()
		id, err := strconv.ParseInt(v.(string), 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	suites := opsapi.AIInput{Name: "验收集", Role: "buyer", RequestID: uuid.NewString()}
	suite := parse(call("ai-suite-create", suites)["id"])
	if parse(call("ai-suite-create", suites)["id"]) != suite {
		t.Fatal("重复评测集")
	}
	call("ai-label", opsapi.AIInput{ID: run.ID, Labels: []string{"事实错误"}, Suite: suite})
	out := call("ai-detail", opsapi.AIInput{ID: run.ID})
	candidate := parse(out["candidates"].([]any)[0].(map[string]any)["id"])
	if len(call("ai-runs", opsapi.AIInput{Label: "事实错误", Limit: 20})["items"].([]any)) != 1 {
		t.Fatal("标注过滤")
	}
	call("ai-case-approve", opsapi.AIInput{ID: candidate, Prompt: "合成问题", Expected: "预期回答"})
	input := opsapi.AIInput{Suite: suite, Scene: "buyer_chat", MaxTokens: 128, RequestID: uuid.NewString()}
	id := parse(call("ai-eval-start", input)["id"])
	if id != parse(call("ai-eval-start", input)["id"]) {
		t.Fatal("重复运行")
	}
	e.model.script(reply(say("预期回答")))
	if err = e.svc.RunEvalCase(ctx); err != nil {
		t.Fatal(err)
	}
	if err = e.svc.RunEvalCase(ctx); err != nil {
		t.Fatal(err)
	}
	report := call("ai-eval-report", opsapi.AIInput{ID: id})
	if report["status"] != "finished" || report["success_rate"] != float64(1) || report["cases"].([]any)[0].(map[string]any)["passed"] != true {
		t.Fatal(report)
	}
	if len(e.model.requests) != 1 || len(e.model.requests[0].Tools) != 0 || e.model.requests[0].Messages[0].Content != "合成问题" {
		t.Fatal("模型用例执行边界错误")
	}
	list := call("ai-suites", opsapi.AIInput{})
	latest := list["items"].([]any)[0].(map[string]any)["last_run"].(map[string]any)
	if latest["id"] != stringID(id) {
		t.Fatal("评测集没有关联最后一次运行", list)
	}
	input.RequestID = uuid.NewString()
	unknown := parse(call("ai-eval-start", input)["id"])
	if err = e.svc.RunEvalCase(ctx); err != nil {
		t.Fatal(err)
	}
	result := call("ai-eval-report", opsapi.AIInput{ID: unknown})
	if result["success_rate"] != nil || result["cases"].([]any)[0].(map[string]any)["passed"] != nil {
		t.Fatal("未知被计入成功率", result)
	}

}
