package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Zesadv7/voyacart-agent/pkg/errs"
)

func cartPreview(kind string, args json.RawMessage) (Preview, error) {
	return Preview{
		Payload:    json.RawMessage(`{"mode":"remove_only_v1","sku_ids":["123"]}`),
		Snapshot:   json.RawMessage(`{"P1":{"price_cents":12900,"stock":"in_stock"}}`),
		Title:      "从购物车移除",
		Lines:      json.RawMessage(`[{"label":"保温杯 · 黑色","amount_cents":12900}]`),
		Effect:     "确认后从购物车移除",
		Source:     "购物车预览",
		VerifiedAt: time.Now().UTC(),
	}, nil
}

// 让模型生成一个移除预览并返回预览记录。
func (e *env) propose(t *testing.T, p Principal) Proposal {
	t.Helper()
	e.commerce.preview = cartPreview
	e.model.script(
		reply(call(0, "p", "propose_cart_changes", `{"changes":[{"sku_id":"123","quantity":0,"action":"remove"}],"rationale":"黑色符合你的要求"}`), end("tool_calls")),
		reply(say("已生成移除预览，待你确认。"), end("stop")),
	)
	r := e.start(t, p, "把黑色的从购物车移除", PageContext{Page: "home"})
	e.execute(t, r)
	list, err := e.svc.Proposals(context.Background(), p, "pending")
	if err != nil || len(list) != 1 {
		t.Fatalf("预览 %+v %v", list, err)
	}
	return list[0]
}

// 写工具只生成预览：领域 dry-run 收到不含说明的参数；预览记录带指纹、有效期与事件；模型不能自行执行。
func TestProposalCreatedOnlyAsPreview(t *testing.T) {
	e := newEnv(t)
	p := buyer(1001)
	v := e.propose(t, p)
	if e.commerce.previewArgs[0] != `cart_changes {"changes":[{"action":"remove","quantity":0,"sku_id":"123"}]}` {
		t.Fatalf("预览参数 %v", e.commerce.previewArgs)
	}
	if v.Kind != "cart_changes" || v.Status != "pending" || v.Version != 1 || v.Rationale != "黑色符合你的要求" || len(v.Fingerprint) != 64 {
		t.Fatalf("预览 %+v", v)
	}
	if left := time.Until(v.ExpiresAt); left < 29*time.Minute || left > 31*time.Minute {
		t.Fatalf("有效期 %v", left)
	}
	if e.commerce.count("exec") != 0 {
		t.Fatal("确认前不得执行")
	}
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "payload") || strings.Contains(string(b), "snapshot") || strings.Contains(string(b), "fingerprint") {
		t.Fatalf("对外 JSON 不暴露内部执行数据: %s", b)
	}
	msgs, err := e.svc.Messages(context.Background(), p, v.ConversationID)
	if err != nil || len(msgs[1].Proposals) != 1 || msgs[1].Proposals[0].ID != v.ID {
		t.Fatalf("消息带回预览 %+v %v", msgs, err)
	}
	if !strings.Contains(joined(e.eventTypes(t, v.RunID)), "proposal.created") {
		t.Fatal("缺少 proposal.created")
	}
}

// 确认：只执行一次，用户会话身份（不是委托令牌）、预览 ID 作为幂等键、带原快照与内容指纹。
func TestProposalApproveOnceWithUserAuthority(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	p := buyer(1001)
	v := e.propose(t, p)
	var mu sync.Mutex
	e.commerce.execute = func(in Execution) (Outcome, error) {
		mu.Lock()
		defer mu.Unlock()
		return Outcome{Status: "executed", Result: json.RawMessage(`{"message":"已从购物车移除","link":"/cart"}`)}, nil
	}
	_, err := e.svc.Decide(ctx, p, "user-session", v.ID, 2, "approve")
	wantCode(t, err, "VERSION_MISMATCH")
	_, err = e.svc.Decide(ctx, buyer(2002), "user-session", v.ID, 1, "approve")
	wantCode(t, err, "NOT_FOUND")
	_, err = e.svc.Decide(ctx, without(p, "cart.write"), "user-session", v.ID, 1, "approve")
	wantCode(t, err, "PERMISSION_DENIED")
	agentAct := p
	agentAct.Act = "agent"
	_, err = e.svc.Decide(ctx, agentAct, "token", v.ID, 1, "approve")
	wantCode(t, err, "AGENT_SCOPE_DENIED")
	_, err = e.svc.Decide(ctx, p, "user-session", v.ID, 1, "maybe")
	wantCode(t, err, "INVALID_ARGUMENT")

	var wg sync.WaitGroup
	results := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := e.svc.Decide(ctx, p, "user-session", v.ID, 1, "approve")
			results <- err
		}()
	}
	wg.Wait()
	close(results)
	for err := range results {
		if err != nil {
			t.Fatalf("同一决策重试应读回原结果: %v", err)
		}
	}
	if e.commerce.count("exec") != 1 {
		t.Fatalf("并发确认只能执行一次: %d", e.commerce.count("exec"))
	}
	in, a := e.commerce.execs[0], e.commerce.execAuth[0]
	if in.ProposalID != stringID(v.ID) || in.Kind != "cart_changes" || in.Fingerprint != v.Fingerprint || !strings.Contains(string(in.Snapshot), "12900") {
		t.Fatalf("执行请求 %+v", in)
	}
	if a.Principal.Act != "user" || a.Token != "user-session" || a.RunID != stringID(v.RunID) {
		t.Fatalf("执行必须用用户会话: %+v", a)
	}
	got, err := e.svc.Proposal(ctx, p, v.ID)
	if err != nil || got.Status != "executed" || got.Version != 2 || !strings.Contains(string(got.Result), "/cart") {
		t.Fatalf("执行结果 %+v %v", got, err)
	}
	_, err = e.svc.Decide(ctx, p, "user-session", v.ID, 1, "reject")
	wantCode(t, err, "CONFLICT")
	_, err = e.svc.Decide(ctx, p, "user-session", v.ID, 2, "approve")
	wantCode(t, err, "CONFLICT")
	if e.commerce.count("exec") != 1 {
		t.Fatal("已决策的预览不得再次执行")
	}
	types := joined(e.eventTypes(t, v.RunID))
	if strings.Count(types, "proposal.updated") != 2 {
		t.Fatalf("应推送 executing 与 executed 两次更新: %s", types)
	}
}

// 拒绝、过期与篡改：都不调用领域执行。
func TestProposalRejectExpireAndIntegrity(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	p := buyer(1001)
	e.commerce.execute = func(Execution) (Outcome, error) { t.Fatal("不得执行"); return Outcome{}, nil }
	v := e.propose(t, p)
	got, err := e.svc.Decide(ctx, p, "", v.ID, 1, "reject")
	if err != nil || got.Status != "rejected" {
		t.Fatalf("拒绝 %+v %v", got, err)
	}
	again, err := e.svc.Decide(ctx, p, "", v.ID, 1, "reject")
	if err != nil || again.Status != "rejected" {
		t.Fatalf("重复拒绝应幂等 %+v %v", again, err)
	}

	v2 := e.propose(t, p)
	if _, err := e.db.Exec(`UPDATE agent_proposal SET expires_at=UTC_TIMESTAMP(3)-INTERVAL 1 SECOND WHERE id=?`, v2.ID); err != nil {
		t.Fatal(err)
	}
	got, err = e.svc.Decide(ctx, p, "user-session", v2.ID, 1, "approve")
	if err != nil || got.Status != "expired" {
		t.Fatalf("过期 %+v %v", got, err)
	}

	v3 := e.propose(t, p)
	if _, err := e.db.Exec(`UPDATE agent_proposal SET payload=JSON_SET(payload,'$.sku_ids[0]','999') WHERE id=?`, v3.ID); err != nil {
		t.Fatal(err)
	}
	_, err = e.svc.Decide(ctx, p, "user-session", v3.ID, 1, "approve")
	wantCode(t, err, "PROPOSAL_INTEGRITY")
	if cur, err := e.svc.Proposal(ctx, p, v3.ID); err != nil || cur.Status != "pending" {
		t.Fatalf("指纹不一致时保持原状 %+v %v", cur, err)
	}
	_, err = e.svc.Decide(ctx, p, "", v3.ID, 1, "approve")
	if err == nil {
		t.Fatal("没有用户会话凭据不能确认")
	}
}

func TestLegacyCartProposalRemainsUnavailable(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	p := buyer(1001)
	v := e.propose(t, p)
	payload := json.RawMessage(`{"changes":[{"sku_id":"123","quantity":1,"action":"add"}]}`)
	fp, err := ProposalFingerprint(v.Kind, payload, v.Snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Exec(`UPDATE agent_proposal SET payload=?,fingerprint=? WHERE id=?`, payload, fp, v.ID); err != nil {
		t.Fatal(err)
	}
	_, err = e.svc.Decide(ctx, p, "user-session", v.ID, v.Version, "approve")
	wantCode(t, err, "PROPOSAL_APPROVAL_UNAVAILABLE")
	got, err := e.svc.Proposal(ctx, p, v.ID)
	if err != nil || got.Status != "pending" || got.Version != v.Version || e.commerce.count("exec") != 0 {
		t.Fatalf("旧提案须保持待决策状态：%+v，%v", got, err)
	}
}

// 事实变化：领域核对快照后返回 stale 与差异，预览不执行。
func TestProposalStale(t *testing.T) {
	e := newEnv(t)
	p := buyer(1001)
	v := e.propose(t, p)
	e.commerce.execute = func(Execution) (Outcome, error) {
		return Outcome{Status: "stale", Diff: json.RawMessage(`["保温杯 · 黑色 已经没货了"]`)}, nil
	}
	got, err := e.svc.Decide(context.Background(), p, "user-session", v.ID, 1, "approve")
	if err != nil || got.Status != "stale" || !strings.Contains(string(got.Diff), "没货") {
		t.Fatalf("stale %+v %v", got, err)
	}
	b, err := json.Marshal(got)
	if err != nil || !strings.Contains(string(b), `"diff":["保温杯 · 黑色 已经没货了"]`) {
		t.Fatalf("diff 须为字符串数组 %s %v", b, err)
	}
}

// 结果未知：保持 executing，后台只用同一幂等键查询收敛，绝不再次执行。
func TestProposalUnknownOutcomeReconciles(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	p := buyer(1001)
	v := e.propose(t, p)
	e.commerce.execute = func(Execution) (Outcome, error) { return Outcome{}, errors.New("网关超时") }
	_, err := e.svc.Decide(ctx, p, "user-session", v.ID, 1, "approve")
	wantCode(t, err, "OUTCOME_UNKNOWN")
	got, err := e.svc.Proposal(ctx, p, v.ID)
	if err != nil || got.Status != "executing" {
		t.Fatalf("未知结果保持 executing %+v %v", got, err)
	}
	again, err := e.svc.Decide(ctx, p, "user-session", v.ID, 1, "approve")
	if err != nil || again.Status != "executing" || e.commerce.count("exec") != 1 {
		t.Fatalf("用户重试只读回状态 %+v %v exec=%d", again, err, e.commerce.count("exec"))
	}
	state := "processing"
	e.commerce.lookup = func(owner, kind, key string) (Outcome, error) {
		if owner != p.Key() || kind != v.Kind || key != stringID(v.ID) {
			t.Fatalf("查单参数 %s %s", owner, key)
		}
		if state == "executed" {
			return Outcome{Status: "executed", Result: json.RawMessage(`{"message":"已从购物车移除","link":"/cart"}`)}, nil
		}
		return Outcome{Status: state}, nil
	}
	if err := e.svc.ReconcileProposals(ctx); err != nil {
		t.Fatal(err)
	}
	state = "not_found"
	if err := e.svc.ReconcileProposals(ctx); err != nil {
		t.Fatal(err)
	}
	if got, _ := e.svc.Proposal(ctx, p, v.ID); got.Status != "executing" {
		t.Fatalf("processing/not_found 不改变状态: %s", got.Status)
	}
	state = "executed"
	if err := e.svc.ReconcileProposals(ctx); err != nil {
		t.Fatal(err)
	}
	got, err = e.svc.Proposal(ctx, p, v.ID)
	if err != nil || got.Status != "executed" || e.commerce.count("exec") != 1 || e.commerce.count("lookup") != 3 {
		t.Fatalf("收敛 %+v %v exec=%d lookup=%d", got, err, e.commerce.count("exec"), e.commerce.count("lookup"))
	}
	if err := e.svc.ReconcileProposals(ctx); err != nil || e.commerce.count("lookup") != 3 {
		t.Fatalf("已收敛的预览不再查询 %v", err)
	}
	// 领域返回不合规的结果时报错，状态仍保持 executing 等下次核对。
	v2 := e.propose(t, p)
	e.commerce.execute = func(Execution) (Outcome, error) {
		return Outcome{Status: "executed", Result: json.RawMessage(`{}`)}, nil
	}
	_, err = e.svc.Decide(ctx, p, "user-session", v2.ID, 1, "approve")
	wantCode(t, err, "EXECUTION_RESULT_INVALID")
	if got, _ := e.svc.Proposal(ctx, p, v2.ID); got.Status != "executing" {
		t.Fatalf("不合规结果不收敛: %s", got.Status)
	}
}

func TestProposalAuthorizationFailureSettles(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	p := buyer(1001)
	v := e.propose(t, p)
	e.commerce.execute = func(Execution) (Outcome, error) {
		return Outcome{}, errs.Unauthenticated
	}
	for range 2 {
		out, err := e.svc.Decide(ctx, p, "expired-session", v.ID, 1, "approve")
		if err != nil || out.Status != "failed" || !strings.Contains(string(out.Result), "本次未执行") {
			t.Fatalf("应返回原失败回执：%+v %v", out, err)
		}
	}
	if e.commerce.count("exec") != 1 {
		t.Fatal("重放不得再执行")
	}
}

func TestProposalReconcileAdvancesPastUnresolvedBatch(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	p := buyer(1001)
	v := e.propose(t, p)
	// 一批最旧提案始终没有可确认回执，后面还有已知成功提案。
	for i := range int64(102) {
		if _, err := e.svc.DB.ExecContext(ctx, `INSERT INTO agent_proposal
			(id,owner_key,conversation_id,run_id,kind,required_scope,payload,snapshot,fingerprint,title,preview_lines,effect,rationale,status,expires_at)
			SELECT ?,owner_key,conversation_id,run_id,kind,required_scope,payload,snapshot,fingerprint,title,preview_lines,effect,rationale,'executing',expires_at
			FROM agent_proposal WHERE id=?`, i+1, v.ID); err != nil {
			t.Fatal(err)
		}
	}
	badReceipt := errors.New("查单暂时失败")
	e.commerce.lookup = func(owner, kind, key string) (Outcome, error) {
		if owner != p.Key() || kind != v.Kind {
			t.Fatalf("查单主体或提案类型不匹配：%s %s", owner, kind)
		}
		switch key {
		case "1":
			return Outcome{}, badReceipt
		case "2", "102":
			return Outcome{Status: "executed", Result: json.RawMessage(`{"message":"已移除"}`)}, nil
		case "3":
			return Outcome{Status: "processing"}, nil
		default:
			return Outcome{Status: "not_found"}, nil
		}
	}
	if err := e.svc.ReconcileProposals(ctx); !errors.Is(err, badReceipt) || e.commerce.count("lookup") != 100 {
		t.Fatalf("首条查单失败也应检查整批：%v，查单 %d", err, e.commerce.count("lookup"))
	}
	got, err := e.svc.Proposal(ctx, p, 2)
	if err != nil || got.Status != "executed" {
		t.Fatalf("同批下一条未收敛：%s %v", got.Status, err)
	}
	if err := e.svc.ReconcileProposals(ctx); err != nil && !errors.Is(err, badReceipt) {
		t.Fatal(err)
	}
	got, err = e.svc.Proposal(ctx, p, 102)
	if err != nil || got.Status != "executed" || e.commerce.count("exec") != 0 {
		t.Fatalf("后续批次未收敛或重新执行：%s %v", got.Status, err)
	}
}

func TestMerchantProposalRequiresOriginalSession(t *testing.T) {
	e := newEnv(t)
	p := merchant(1001, 2001)
	p.MerchantSessionID = "original-merchant-session"
	e.commerce.preview = func(kind string, args json.RawMessage) (Preview, error) {
		return Preview{Payload: args, Snapshot: json.RawMessage(`[{"sku_id":123,"before_cents":100,"price_cents":90}]`),
			Title: "改价", Lines: json.RawMessage(`[{"label":"测试商品","before":"¥1.00","after":"¥0.90"}]`), Source: "商品服务", VerifiedAt: time.Now()}, nil
	}
	e.model.script(reply(call(0, "p", "propose_price_changes", `{"items":[{"sku_id":"123","price_cents":90}],"rationale":"测试"}`), end("tool_calls")),
		reply(say("等待确认"), end("stop")))
	r := e.start(t, p, "改价", PageContext{Page: "products"})
	e.execute(t, r)
	list, err := e.svc.Proposals(t.Context(), p, "pending")
	if err != nil || len(list) != 1 {
		t.Fatalf("预览 %+v %v", list, err)
	}
	v := list[0]
	otherSession := p
	otherSession.MerchantSessionID = "another-merchant-session"
	_, err = e.svc.Decide(t.Context(), otherSession, "user-credential", v.ID, 1, "approve")
	wantCode(t, err, errs.AgentScopeDenied.Code)
	_, err = e.svc.Decide(t.Context(), without(p, "product.write"), "user-credential", v.ID, 1, "approve")
	wantCode(t, err, errs.PermissionDenied.Code)
	if e.commerce.count("exec") != 0 {
		t.Fatal("未授权确认不得执行")
	}
	e.commerce.execute = func(in Execution) (Outcome, error) {
		return Outcome{Status: "executed", Result: json.RawMessage(`{"message":"已修改售价"}`)}, nil
	}
	out, err := e.svc.Decide(t.Context(), p, "user-credential", v.ID, 1, "approve")
	if err != nil || out.Status != "executed" || e.commerce.count("exec") != 1 {
		t.Fatalf("确认 %+v %v", out, err)
	}
	if e.commerce.execAuth[0].Principal.MerchantSessionID != p.MerchantSessionID {
		t.Fatal("执行未保留原始商家会话")
	}
}
