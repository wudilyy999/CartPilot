package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	api "github.com/Zesadv7/voyacart-agent/api/gen/agent"
	"github.com/Zesadv7/voyacart-agent/api/gen/agent/agentservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/merchant"
	"github.com/Zesadv7/voyacart-agent/api/gen/product"
	"github.com/Zesadv7/voyacart-agent/api/gen/product/productservice"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/rpc"
	core "github.com/Zesadv7/voyacart-agent/services/agent"
	llm "github.com/Zesadv7/voyacart-agent/services/llm-gateway"
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/kitex/client/callopt"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"golang.org/x/sync/errgroup"
)

type draftEmployee struct {
	accountRPC
	perms []string
}

func (d *draftEmployee) GetStaffAccess(_ context.Context, q *merchant.StaffShopReq, _ ...callopt.Option) (*merchant.StaffAccess, error) {
	return &merchant.StaffAccess{Role: "operator", Shop: &merchant.StaffShop{ShopId: q.ShopId, Status: "active"}, Permissions: d.perms}, nil
}

type draftCatalog struct {
	productservice.Client
	name string
}

func (d draftCatalog) GetCategories(context.Context, *product.Empty, ...callopt.Option) (*product.CategoriesResp, error) {
	return &product.CategoriesResp{Items: []*product.Category{{Id: 2, Name: d.name, Attributes: []*product.CategoryAttribute{{Name: "面料", InputType: "text"}}}}}, nil
}

type draftProduct struct{ dashboardRPC }

func (d draftProduct) GetProductEdit(_ context.Context, q *product.ShopProductReq, _ ...callopt.Option) (*product.ProductEdit, error) {
	if q.ShopId != 101 || q.Id != 7 {
		return nil, errs.NotFound
	}
	return &product.ProductEdit{Input: &product.ProductInput{Title: "轻便纯棉衬衫", CategoryId: 2}}, nil
}

func TestProductDraftThroughMerchantAgentAndModelStream(t *testing.T) {
	var calls atomic.Int32
	var fail atomic.Bool
	offline := (&llm.Gateway{Config: llm.Config{Routes: map[string]llm.Route{"merchant_chat": {Primary: "offline", MaxOutput: 4096}}, Endpoints: map[string]llm.Endpoint{"offline": {Label: "offline", Model: "offline"}}}}).Handler("fixture")
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if fail.Load() {
			offline.ServeHTTP(w, r)
			return
		}
		var q llm.Request
		if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
			t.Error(err)
			return
		}
		if r.URL.Path != "/stream" || r.Header.Get("Authorization") != "Bearer fixture" || q.Scene != "merchant_chat" || q.Subject != "merchant:70:101" || q.MaxTokens != 1000 || len(q.Tools) != 0 || len(q.Messages) != 2 {
			t.Error("模型请求身份、预算或工具范围错误")
		}
		content := `{"suggestions":[{"field":"subtitle","suggested":"轻便纯棉","quote":"轻便纯棉衬衫"}]}`
		b, err := json.Marshal(map[string]any{"choices": []any{map[string]any{"index": 0, "delta": map[string]string{"content": content}, "finish_reason": "stop"}}, "usage": map[string]int{"prompt_tokens": 80, "completion_tokens": 25, "total_tokens": 105}})
		if err != nil {
			t.Error(err)
			return
		}
		fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", b)
	}))
	defer model.Close()
	staff := &draftEmployee{perms: []string{"assistant.use", "products.edit"}}
	g := testGateway(t, staff)
	g.agentWriteKey = "unit-role"
	g.catalog = draftCatalog{name: "衣物"}
	g.products = &draftProduct{}
	svc := core.New(nil, g.redis.(*redis.Client), g.prefix, nil, nil, nil, &llm.Client{BaseURL: model.URL, Secret: "fixture", HTTP: model.Client()})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := agentservice.NewServer(&core.RPC{Service: svc}, append(rpc.ServerOptions(ln), rpc.RequireMerchantKey(g.agentWriteKey, "StartProductDraft", "GetProductDraft"))...)
	done := make(chan error, 1)
	go func() { done <- srv.Run() }()
	t.Cleanup(func() {
		if err := errors.Join(srv.Stop(), <-done); err != nil {
			t.Error(err)
		}
	})
	g.agent = agentservice.MustNewClient("agent", rpc.ClientOptions(ln.Addr().String(), 3*time.Second)...)
	h := server.New()
	g.register(h)
	token := testToken(t, g, 70, 101)
	otherShop := testToken(t, g, 70, 102)
	otherStaff := testToken(t, g, 71, 101)
	const path = "/agent/product-drafts"
	const input = `{"spu_id":"7"}`
	request(t, h, "POST", path, "", uuid.NewString(), input, 401)
	request(t, h, "POST", path, otherShop, uuid.NewString(), input, 404)
	staff.perms = []string{"products.edit"}
	request(t, h, "POST", path, token, uuid.NewString(), input, 403)
	staff.perms = []string{"assistant.use"}
	request(t, h, "POST", path, token, uuid.NewString(), input, 403)
	staff.perms = []string{"assistant.use", "products.edit"}
	getID := func(raw string) (string, error) {
		var out struct {
			ID string `json:"task_id"`
		}
		err := json.Unmarshal([]byte(raw), &out)
		return out.ID, err
	}
	key := uuid.NewString()
	id, err := getID(request(t, h, "POST", path, token, key, input, 202))
	if err != nil || len(id) != 64 {
		t.Fatal(id, err)
	}
	// 商家原请求未改，运营重命名类目后仍应取回同一任务。
	g.catalog = draftCatalog{name: "服饰"}
	var concurrent errgroup.Group
	for range 8 {
		concurrent.Go(func() error {
			again, err := getID(request(t, h, "POST", path, token, key, input, 202))
			if again != id {
				return errors.New("重复请求生成不同任务")
			}
			return err
		})
	}
	if err := concurrent.Wait(); err != nil {
		t.Fatal(err)
	}
	request(t, h, "POST", path, token, key, `{"spu_id":"7","title":"不同草稿"}`, 409)
	poll := func(task, want string) string {
		t.Helper()
		for until := time.Now().Add(4 * time.Second); time.Now().Before(until); {
			body := request(t, h, "GET", path+"/"+task, token, "", "", 200)
			if strings.Contains(body, `"status":"`+want+`"`) {
				return body
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("未取得任务终态 %s", want)
		return ""
	}
	if body := poll(id, "succeeded"); !strings.Contains(body, `"suggested":"轻便纯棉"`) || calls.Load() != 1 {
		t.Fatal(body, calls.Load())
	}
	for _, foreign := range []string{otherStaff, otherShop} {
		request(t, h, "GET", path+"/"+id, foreign, "", "", 404)
	}
	staff.perms = []string{"products.edit"}
	request(t, h, "GET", path+"/"+id, token, "", "", 403)
	staff.perms = []string{"assistant.use", "products.edit"}
	if _, err := g.agent.GetProductDraft(rpc.WithBuyerKey(t.Context(), g.agentWriteKey), &api.ProductDraftRef{Principal: &api.Principal{Scopes: []string{}}, TaskId: id}); !errs.Is(err, rpc.ErrMerchantKey) {
		t.Fatal(err)
	}
	fail.Store(true)
	failed, err := getID(request(t, h, "POST", path, token, uuid.NewString(), input, 202))
	if err != nil {
		t.Fatal(err)
	}
	if body := poll(failed, "failed"); !strings.Contains(body, `"error"`) || strings.Contains(body, "suggestions") {
		t.Fatal(body)
	}
}
