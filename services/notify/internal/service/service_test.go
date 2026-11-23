package service

import (
	"context"
	"fmt"
	"testing"

	notify "github.com/Zesadv7/voyacart-agent/api/gen/notify"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/idgen"
	"github.com/Zesadv7/voyacart-agent/pkg/testkit"
)

type fixture struct {
	s   *Service
	seq int
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	db := testkit.MySQL(t, "../../migrations")
	ids, err := idgen.New(1)
	if err != nil {
		t.Fatal(err)
	}
	return &fixture{s: New(db, ids)}
}

func send(t *testing.T, f *fixture, typ string) int64 {
	t.Helper()
	f.seq++
	id, err := f.s.Send(context.Background(), &notify.SendReq{
		UserType: "buyer", UserId: 7, Type: typ, Title: "订单更新", Body: "已发货", IdempotencyKey: fmt.Sprintf("send-%d", f.seq),
	})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestSendListUnreadMarkRead(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	send(t, f, "trade")
	send(t, f, "promotion")
	send(t, f, "trade")

	n, err := f.s.UnreadCount(ctx, &notify.CountReq{UserType: "buyer", UserId: 7})
	if err != nil || n.GetUnread() != 3 {
		t.Fatalf("unread = %+v, %v", n, err)
	}
	// 只列 order 类型，分页 limit=1。
	page, err := f.s.List(ctx, &notify.ListReq{UserType: "buyer", UserId: 7, Type: ptr("trade"), Limit: 1})
	if err != nil || len(page.GetItems()) != 1 || !page.GetHasMore() {
		t.Fatalf("page = %+v, %v", page, err)
	}
	cursor := page.GetNextCursor()
	page2, err := f.s.List(ctx, &notify.ListReq{UserType: "buyer", UserId: 7, Type: ptr("trade"), Cursor: &cursor, Limit: 1})
	if err != nil || len(page2.GetItems()) != 1 || page2.GetHasMore() {
		t.Fatalf("page2 = %+v, %v", page2, err)
	}
	// 标记其中一条已读。
	ids := []int64{page.GetItems()[0].GetId()}
	if _, err := f.s.MarkRead(ctx, &notify.MarkReadReq{UserType: "buyer", UserId: 7, Ids: ids}); err != nil {
		t.Fatal(err)
	}
	n, err = f.s.UnreadCount(ctx, &notify.CountReq{UserType: "buyer", UserId: 7})
	if err != nil || n.GetUnread() != 2 {
		t.Fatalf("unread after one read = %d, want 2", n.GetUnread())
	}
	// 全部已读。
	if _, err := f.s.MarkRead(ctx, &notify.MarkReadReq{UserType: "buyer", UserId: 7}); err != nil {
		t.Fatal(err)
	}
	n, err = f.s.UnreadCount(ctx, &notify.CountReq{UserType: "buyer", UserId: 7})
	if err != nil || n.GetUnread() != 0 {
		t.Fatalf("unread after all read = %d", n.GetUnread())
	}
}

func TestIsolationAndInvalid(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	send(t, f, "trade") // buyer 7
	_, err := f.s.Send(ctx, &notify.SendReq{UserType: "merchant", UserId: 7, Type: "order", Title: "x", Body: "y", IdempotencyKey: "send-1"})
	if err != nil {
		t.Fatal(err)
	}
	// buyer 与 merchant 隔离。
	n, err := f.s.UnreadCount(ctx, &notify.CountReq{UserType: "merchant", UserId: 7})
	if err != nil || n.GetUnread() != 1 {
		t.Fatalf("merchant unread = %d", n.GetUnread())
	}
	n, err = f.s.UnreadCount(ctx, &notify.CountReq{UserType: "buyer", UserId: 8})
	if err != nil || n.GetUnread() != 0 {
		t.Fatalf("other user unread = %d", n.GetUnread())
	}
	if _, err := f.s.Send(ctx, &notify.SendReq{UserType: "bad", UserId: 7, Type: "x"}); err == nil {
		t.Fatal("非法 user_type 应报错")
	}
	if _, err := f.s.List(ctx, &notify.ListReq{UserType: "buyer", UserId: 7, Limit: 0}); err == nil {
		t.Fatal("非法 limit 应报错")
	}
}

func ptr(v string) *string { return &v }

func TestTypesFollowRecipientSideAndTypedReadAll(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	for _, r := range []struct{ side, typ string }{{"buyer", "order"}, {"buyer", "audit"}, {"merchant", "trade"}, {"merchant", "assistant"}} {
		if _, err := f.s.Send(ctx, &notify.SendReq{UserType: r.side, UserId: 7, Type: r.typ, Title: "标题", Body: "正文", IdempotencyKey: "cross-" + r.typ}); !errs.Is(err, errs.Invalid("")) {
			t.Fatalf("%s 不应接受 %s: %v", r.side, r.typ, err)
		}
	}
	send(t, f, "trade")
	send(t, f, "promotion")
	send(t, f, "promotion")
	for _, bad := range []*notify.MarkReadReq{
		{UserType: "buyer", UserId: 7, Type: ptr("order")},
		{UserType: "buyer", UserId: 7, Ids: []int64{1}, Type: ptr("trade")},
	} {
		if _, err := f.s.MarkRead(ctx, bad); !errs.Is(err, errs.Invalid("")) {
			t.Fatalf("类型过滤边界 %+v: %v", bad, err)
		}
	}
	if _, err := f.s.MarkRead(ctx, &notify.MarkReadReq{UserType: "buyer", UserId: 7, Type: ptr("promotion")}); err != nil {
		t.Fatal(err)
	}
	n, err := f.s.UnreadCount(ctx, &notify.CountReq{UserType: "buyer", UserId: 7})
	if err != nil || n.GetUnread() != 1 {
		t.Fatalf("按类型全部已读后未读=%+v %v", n, err)
	}
}
