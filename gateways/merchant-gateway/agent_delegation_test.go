package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/ut"

	agentcore "github.com/Zesadv7/voyacart-agent/services/agent"
)

func TestMerchantAgentReadGrantBindsRunAndLivePermissions(t *testing.T) {
	access := &stockInsightAccessRPC{perms: []string{"orders.view", "assistant.use"}}
	g := testGateway(t, access)
	orders := &shippingDeadlineRPC{}
	g.orders = orders
	h := server.New()
	g.registerAgentTools(h, "internal-test-key")
	sid, _, err := g.sessions.Create(t.Context(), 70, "", "")
	if err != nil {
		t.Fatal(err)
	}
	call := func(path, token string, body any, want int) string {
		t.Helper()
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		res := ut.PerformRequest(h.Engine, "POST", path, &ut.Body{Body: strings.NewReader(string(b)), Len: len(b)},
			ut.Header{Key: "Content-Type", Value: "application/json"},
			ut.Header{Key: "Authorization", Value: "Bearer " + token},
			ut.Header{Key: "X-Internal-Authorization", Value: "Bearer internal-test-key"})
		if res.Code != want {
			t.Fatalf("状态 %d，预期 %d：%s", res.Code, want, res.Body.String())
		}
		return res.Body.String()
	}
	principal := agentcore.Principal{ID: 70, ShopID: 101, Role: "merchant", Act: "user",
		Scopes: []string{"assistant.use", "order.read", "inventory.read", "inventory.write"}, MerchantSessionID: sid}
	const run = "9007199254741234"
	issued := call("/internal/agent-delegations", "", map[string]any{"principal": principal, "run_id": run, "ttl_seconds": 210}, 200)
	var grant struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal([]byte(issued), &grant); err != nil || len(grant.Token) != 43 {
		t.Fatalf("没有签发短期委托：%v", err)
	}
	principal.Act, principal.MerchantSessionID = "agent", ""
	authority := agentcore.Authority{Principal: principal, RunID: "1"}
	body := map[string]any{"authority": &authority, "args": map[string]any{}}
	const shipping = "/internal/agent-tools/list_shipping_deadlines"
	call(shipping, grant.Token, body, 403)
	authority.RunID = run
	authority.Principal.ShopID = 102
	call(shipping, grant.Token, body, 403)
	authority.Principal.ShopID = 101
	access.perms = append(access.perms, "inventory.view")
	call("/internal/agent-tools/list_low_stock", grant.Token, body, 403)
	if orders.req != nil {
		t.Fatal("不匹配的委托不应进入工具")
	}
	call(shipping, grant.Token, body, 200)
	if orders.req.GetShopId() != 101 {
		t.Fatalf("工具没有收到原会话店铺：%v", orders.req)
	}
	orders.req = nil
	access.perms = []string{"assistant.use"}
	call(shipping, grant.Token, body, 403)
	access.perms = []string{"orders.view", "assistant.use"}
	if _, err := g.sessions.Revoke(t.Context(), 70, sid); err != nil {
		t.Fatal(err)
	}
	call(shipping, grant.Token, body, 401)
	if orders.req != nil {
		t.Fatal("权限收回或会话撤销后不应查询订单")
	}
}
