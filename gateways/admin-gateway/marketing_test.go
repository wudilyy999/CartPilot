package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/marketing"
	"github.com/Zesadv7/voyacart-agent/api/gen/marketing/marketingservice"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/cloudwego/kitex/client/callopt"
	"github.com/google/uuid"
)

type campaignLookupProbe struct {
	marketingservice.Client
	template *marketing.TemplateInput
	creates  int
}

func (m *campaignLookupProbe) CreateTemplate(_ context.Context, req *marketing.TemplateInput, _ ...callopt.Option) (int64, error) {
	m.creates++
	m.template = req
	if req.GetCampaignTitle() == "成功保存" {
		return 9007199254740993, nil
	}
	return 0, errors.New("测试：模板保存后响应丢失")
}

func (m *campaignLookupProbe) GetPlatformTemplateByOperation(_ context.Context, req *marketing.ByOperationIdReq, _ ...callopt.Option) (*marketing.Template, error) {
	if req.OperationId != m.template.GetOperationId() {
		return nil, errs.NotFound
	}
	return &marketing.Template{Id: 9007199254740993, Input: m.template, Status: "draft"}, nil
}

func (*campaignLookupProbe) GetFlashSessionByOperation(_ context.Context, req *marketing.ByOperationIdReq, _ ...callopt.Option) (*marketing.FlashSession, error) {
	title := "保存的场次"
	return &marketing.FlashSession{Id: 2, Input: &marketing.FlashSessionInput{CampaignTitle: &title, OperationId: &req.OperationId, StartAtMs: time.Now().Add(time.Hour).UnixMilli(), EndAtMs: time.Now().Add(2 * time.Hour).UnixMilli()}}, nil
}

func TestCampaignOperationLookupValidatesInput(t *testing.T) {
	a := &app{marketing: &campaignLookupProbe{}}
	const id = "74e372b6-c1a7-4719-9c7a-f96b903ebe88"
	for _, tc := range []struct{ kind, id string }{
		{"coupon", id},
		{"platform_coupon", strings.ToUpper(id)},
		{"platform_coupon", strings.ReplaceAll(id, "-", "")},
		{"platform_coupon", "74e372b6-c1a7-7719-9c7a-f96b903ebe88"},
		{"platform_coupon", "74e372b6-c1a7-4719-7c7a-f96b903ebe88"},
	} {
		raw := httptest.NewRequest(http.MethodGet, "/", nil)
		raw.SetPathValue("kind", tc.kind)
		raw.SetPathValue("operation_id", tc.id)
		if _, err := a.campaignOperation(&request{Request: raw}); !errs.Is(err, errs.Invalid("")) {
			t.Fatalf("%+v: 未拒绝非法查询，err=%v", tc, err)
		}
	}
	raw := httptest.NewRequest(http.MethodGet, "/", nil)
	raw.SetPathValue("kind", "flash_session")
	raw.SetPathValue("operation_id", id)
	got, err := a.campaignOperation(&request{Request: raw})
	if err != nil || got.(object)["id"] != "2" || got.(object)["operation_id"] != id || got.(object)["title"] != "保存的场次" {
		t.Fatalf("未返回原操作的场次：%v, %v", got, err)
	}
}

func TestCampaignUnknownWriteLookupMySQL(t *testing.T) {
	a := sqlApp(t)
	m := &campaignLookupProbe{}
	a.marketing = m
	c := webTest{t, a.handler()}
	root := c.session("/auth/sessions", makeEnrollment(t, a, "chief", true)).Access
	role := c.post("/system/roles", `{"name":"只读看板","permissions":["dashboard:view"]}`, root, 200)["id"].(string)
	c.post("/system/staff", `{"username":"operator","name":"值班员","role_ids":["`+role+`"]}`, root, 200)
	viewer := c.session("/auth/sessions", makeEnrollment(t, a, "operator", false)).Access
	key := uuid.NewString()
	now := time.Now()
	body := fmt.Sprintf(`{"title":"原平台券","kind":"discount","value":850,"total":20,"per_user_limit":1,"valid_from":%q,"valid_to":%q}`,
		stamp(now), stamp(now.Add(time.Hour)))
	first := c.request(http.MethodPost, "/campaigns/coupons", body, root, key, 504)["request_id"].(string)
	replay := c.request(http.MethodPost, "/campaigns/coupons", body, root, key, 504)
	conflict := c.request(http.MethodPost, "/campaigns/coupons", strings.Replace(body, "850", "860", 1), root, key, 409)
	if replay["request_id"] != first || conflict["request_id"] == first || m.template.GetOperationId() != first || m.creates != 1 {
		t.Fatalf("未知重放或冲突没有遵守原审计请求号：first=%s replay=%v conflict=%v writes=%d", first, replay, conflict, m.creates)
	}
	path := "/campaigns/operations/platform_coupon/" + first
	c.request(http.MethodGet, path, "", "", "", 401)
	c.request(http.MethodGet, path, "", viewer, "", 403)
	found := c.request(http.MethodGet, path, "", root, "", 200)
	if found["id"] != "9007199254740993" || found["title"] != "原平台券" || found["status"] != "draft" || found["operation_id"] != first ||
		found["can_activate"] != true || found["coupon_rule"].(map[string]any)["value"] != float64(850) {
		t.Fatalf("查询未找到原请求保存的券：%v", found)
	}
	c.request(http.MethodGet, "/campaigns/operations/platform_coupon/"+uuid.NewString(), "", root, "", 404)
	c.request(http.MethodPost, path, "", root, uuid.NewString(), 404)
	if m.creates != 1 {
		t.Fatal("核对重新发起了创建")
	}

	badKey := uuid.NewString()
	bad := c.request(http.MethodPost, "/campaigns/coupons", "{}", root, badKey, 400)
	badReplay := c.request(http.MethodPost, "/campaigns/coupons", "{}", root, badKey, 400)
	if badReplay["request_id"] != bad["request_id"] {
		t.Fatalf("业务失败的重放换了审计请求号：%v / %v", bad, badReplay)
	}
	okKey := uuid.NewString()
	for range 2 {
		req := httptest.NewRequest(http.MethodPost, prefix+"/campaigns/coupons", strings.NewReader(strings.Replace(body, "原平台券", "成功保存", 1)))
		req.Header.Set("Authorization", "Bearer "+root)
		req.Header.Set("Idempotency-Key", okKey)
		w := httptest.NewRecorder()
		c.h.ServeHTTP(w, req)
		if w.Code != 200 || w.Header().Get("X-Request-Id") != m.template.GetOperationId() || m.creates != 2 {
			t.Fatalf("成功写入或重放异常：HTTP %d, 请求号 %q, 写入次数 %d", w.Code, w.Header().Get("X-Request-Id"), m.creates)
		}
	}
}
