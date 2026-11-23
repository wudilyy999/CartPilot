package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/Zesadv7/voyacart-agent/api/gen/notify"
	"github.com/Zesadv7/voyacart-agent/api/gen/notify/notifyservice"
	"github.com/Zesadv7/voyacart-agent/pkg/observe"
	"github.com/Zesadv7/voyacart-agent/pkg/testkit"
	"github.com/cloudwego/hertz/pkg/common/ut"
	"github.com/cloudwego/kitex/client/callopt"
)

type mockNotices struct {
	notifyservice.Client
	lists []*notify.ListReq
	marks []*notify.MarkReadReq
}

func (client *mockNotices) List(ctx context.Context, req *notify.ListReq, options ...callopt.Option) (*notify.ListResp, error) {
	client.lists = append(client.lists, req)
	next := "41"
	link, empty := "/orders/O1", ""
	return &notify.ListResp{Items: []*notify.Message{
		{Id: 42, Type: "trade", Title: "支付成功", Body: "商家会尽快发货", Link: &link, CreatedAtMs: 1763280000123},
		{Id: 41, Type: "system", Title: "公告", Body: "无跳转", Link: &empty, CreatedAtMs: 1763280000000},
	}, HasMore: true, NextCursor: &next}, nil
}

func (client *mockNotices) MarkRead(ctx context.Context, req *notify.MarkReadReq, options ...callopt.Option) (*notify.Empty, error) {
	client.marks = append(client.marks, req)
	return &notify.Empty{}, nil
}

func (client *mockNotices) UnreadCount(ctx context.Context, req *notify.CountReq, options ...callopt.Option) (*notify.CountResp, error) {
	return &notify.CountResp{Unread: 3}, nil
}

func TestMessagesUseSessionIdentityAndExplicitReadScope(t *testing.T) {
	rdb, prefix := testkit.Redis(t)
	_, _, signer, verifier := generateKeys(t)
	state := newApp(observe.NewLogger(io.Discard, "test", slog.LevelError), rdb, prefix, verifier, &mockUsers{}, &mockProducts{})
	notices := &mockNotices{}
	state.notices = notices
	sid, _, err := state.sessions.Create(context.Background(), 42, "test", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	header := ut.Header{Key: "Authorization", Value: "Bearer " + accessToken(t, signer, 42, sid)}
	jsonHeader := ut.Header{Key: "Content-Type", Value: "application/json"}
	hz := newTestApp(state)

	cursor := base64.RawURLEncoding.EncodeToString([]byte("99"))
	response := ut.PerformRequest(hz.Engine, "GET", routePrefix+"/messages?type=trade&cursor="+cursor+"&user_id=7", nil, header)
	if response.Code != 200 {
		t.Fatalf("列表响应=%d %s", response.Code, response.Body.String())
	}
	var page struct {
		Items []struct {
			ID   string `json:"id"`
			Read bool   `json:"read"`
		} `json:"items"`
		NextCursor string `json:"next_cursor"`
		HasMore    bool   `json:"has_more"`
		Unread     int    `json:"unread"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	list := notices.lists[0]
	if list.GetUserId() != 42 || list.GetUserType() != "buyer" || list.GetType() != "trade" || list.GetCursor() != "99" || list.GetLimit() != messagePageSize {
		t.Fatalf("列表请求=%+v", list)
	}
	if !strings.Contains(response.Body.String(), `"link":"/orders/O1"`) || !strings.Contains(response.Body.String(), `"id":"41","type":"system","title":"公告","body":"无跳转","link":null`) {
		t.Fatalf("空链接应输出 null: %s", response.Body.String())
	}
	if len(page.Items) != 2 || page.Items[0].ID != "42" || page.Items[0].Read || !page.HasMore || page.Unread != 3 || page.NextCursor != base64.RawURLEncoding.EncodeToString([]byte("41")) {
		t.Fatalf("列表响应=%s", response.Body.String())
	}
	if !strings.Contains(response.Body.String(), `"created_at":"2025-11-16T08:00:00.123Z"`) {
		t.Fatalf("时间不是 RFC 3339 毫秒: %s", response.Body.String())
	}
	response = ut.PerformRequest(hz.Engine, "GET", routePrefix+"/messages?type=all", nil, header)
	if response.Code != 200 || notices.lists[1].Type != nil {
		t.Fatalf("all 不应传给 notify: %d %+v", response.Code, notices.lists[1])
	}

	read := func(key string, body map[string]any) int {
		return ut.PerformRequest(hz.Engine, "POST", routePrefix+"/messages/read", jsonBody(t, body), header, jsonHeader, ut.Header{Key: "Idempotency-Key", Value: key}).Code
	}
	tooMany := make([]string, 201)
	for i := range tooMany {
		tooMany[i] = "1"
	}
	for key, body := range map[string]map[string]any{
		"empty": {}, "empty-ids": {"ids": []string{}}, "both": {"all": true, "ids": []string{"1"}}, "all-empty-ids": {"all": true, "ids": []string{}}, "zero": {"ids": []string{"0"}}, "too-many": {"ids": tooMany}, "typed-ids": {"ids": []string{"1"}, "type": "trade"},
	} {
		if code := read(key, body); code != 400 {
			t.Fatalf("%s 应被拒绝: %d", key, code)
		}
	}
	if len(notices.marks) != 0 {
		t.Fatalf("非法请求触达 notify: %+v", notices.marks)
	}
	if code := read("ids", map[string]any{"ids": []string{"42"}, "user_id": "7"}); code != 200 {
		t.Fatalf("按 ID 已读=%d", code)
	}
	if code := read("typed-all", map[string]any{"all": true, "type": "promotion"}); code != 200 {
		t.Fatalf("按类型全部已读=%d", code)
	}
	if code := read("all", map[string]any{"all": true, "type": "all"}); code != 200 {
		t.Fatalf("全部已读=%d", code)
	}
	byID, typed, all := notices.marks[0], notices.marks[1], notices.marks[2]
	if byID.GetUserId() != 42 || len(byID.Ids) != 1 || byID.Ids[0] != 42 || byID.Type != nil {
		t.Fatalf("按 ID 已读请求=%+v", byID)
	}
	if typed.Ids != nil || typed.GetType() != "promotion" || all.Ids != nil || all.Type != nil {
		t.Fatalf("全部已读必须传 nil ids: %+v %+v", typed, all)
	}
	if response := ut.PerformRequest(hz.Engine, "GET", routePrefix+"/messages", nil); response.Code != 401 {
		t.Fatalf("未登录可读站内信: %d", response.Code)
	}
}
