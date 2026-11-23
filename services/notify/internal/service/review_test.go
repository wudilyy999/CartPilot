package service

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"

	notify "github.com/Zesadv7/voyacart-agent/api/gen/notify"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/testkit"
)

func TestConcurrentSendIdempotencyAndConflict(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	var wg sync.WaitGroup
	start := make(chan struct{})
	ids, errors := make(chan int64, 32), make(chan error, 32)
	req := &notify.SendReq{UserType: "buyer", UserId: 7, Type: "aftersale", Title: "订单更新", Body: "已发货", Link: ptr("/orders/O1"), IdempotencyKey: "event-1"}
	for range 32 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			id, err := f.s.Send(ctx, req)
			if err != nil {
				errors <- err
				return
			}
			ids <- id
		}()
	}
	close(start)
	wg.Wait()
	close(ids)
	close(errors)
	for err := range errors {
		t.Fatal(err)
	}
	var want int64
	for id := range ids {
		if want == 0 {
			want = id
		}
		if id != want {
			t.Fatalf("同键 ID 不同: %d / %d", id, want)
		}
	}
	if want <= 0 {
		t.Fatal("没有消息 ID")
	}
	for name, mutate := range map[string]func(*notify.SendReq){
		"type": func(r *notify.SendReq) { r.Type = "system" }, "title": func(r *notify.SendReq) { r.Title = "不同" }, "body": func(r *notify.SendReq) { r.Body = "不同" }, "link": func(r *notify.SendReq) { r.Link = ptr("/other") },
	} {
		t.Run(name, func(t *testing.T) {
			conflict := *req
			mutate(&conflict)
			if _, err := f.s.Send(ctx, &conflict); !errs.Is(err, errs.IdempotencyReused) {
				t.Fatalf("载荷冲突: %v", err)
			}
		})
	}
	for _, recipient := range []struct {
		side string
		id   int64
	}{{"merchant", 7}, {"buyer", 8}} {
		other := *req
		other.UserType, other.UserId = recipient.side, recipient.id
		id, err := f.s.Send(ctx, &other)
		if err != nil || id == want {
			t.Fatalf("收件人隔离: %d %v", id, err)
		}
	}
	n, err := f.s.UnreadCount(ctx, &notify.CountReq{UserType: "buyer", UserId: 7})
	if err != nil || n.Unread != 1 {
		t.Fatalf("重复消息: %+v %v", n, err)
	}
	var total int
	if err := f.s.db.QueryRow("SELECT COUNT(*) FROM message").Scan(&total); err != nil {
		t.Fatal(err)
	}
	if total != 3 {
		t.Fatalf("消息数=%d", total)
	}
	start = make(chan struct{})
	ids = make(chan int64, 32)
	errors = make(chan error, 32)
	for i := range 32 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			r := *req
			r.IdempotencyKey = "racing-key"
			r.Body = fmt.Sprint(i % 2)
			id, err := f.s.Send(ctx, &r)
			if err != nil {
				if !errs.Is(err, errs.IdempotencyReused) {
					errors <- err
				}
				return
			}
			ids <- id
		}(i)
	}
	close(start)
	wg.Wait()
	close(ids)
	close(errors)
	for err := range errors {
		t.Fatal(err)
	}
	want = 0
	for id := range ids {
		if want == 0 {
			want = id
		}
		if id != want {
			t.Fatal("并发不同载荷写入多条消息")
		}
	}
	if want <= 0 {
		t.Fatal("冲突请求全部失败")
	}
	if err := f.s.db.QueryRow("SELECT COUNT(*) FROM message").Scan(&total); err != nil {
		t.Fatal(err)
	}
	if total != 4 {
		t.Fatalf("并发异载荷消息数=%d", total)
	}
}

func TestMarkReadNilEmptyBoundsAndIsolation(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	one, two := send(t, f, "trade"), send(t, f, "system")
	other, err := f.s.Send(ctx, &notify.SendReq{UserType: "merchant", UserId: 7, Type: "order", Title: "标题", Body: "正文", IdempotencyKey: "one"})
	if err != nil {
		t.Fatal(err)
	}
	for _, ids := range [][]int64{{}, {0}, {-1}, make([]int64, 201)} {
		_, err := f.s.MarkRead(ctx, &notify.MarkReadReq{UserType: "buyer", UserId: 7, Ids: ids})
		if len(ids) == 0 {
			if err != nil {
				t.Fatal(err)
			}
		} else if !errs.Is(err, errs.Invalid("")) {
			t.Fatalf("非法 IDs=%v: %v", ids, err)
		}
		n, err := f.s.UnreadCount(ctx, &notify.CountReq{UserType: "buyer", UserId: 7})
		if err != nil || n.Unread != 2 {
			t.Fatalf("不应标记已读: %+v %v", n, err)
		}
	}
	ids := make([]int64, 200)
	for i := range ids {
		ids[i] = one
	}
	ids[199] = other
	if _, err := f.s.MarkRead(ctx, &notify.MarkReadReq{UserType: "buyer", UserId: 7, Ids: ids}); err != nil {
		t.Fatal(err)
	}
	for _, r := range []struct {
		side string
		want int32
	}{{"buyer", 1}, {"merchant", 1}} {
		n, err := f.s.UnreadCount(ctx, &notify.CountReq{UserType: r.side, UserId: 7})
		if err != nil || n.Unread != r.want {
			t.Fatalf("已读隔离: %+v %v", n, err)
		}
	}
	if _, err := f.s.MarkRead(ctx, &notify.MarkReadReq{UserType: "buyer", UserId: 7}); err != nil {
		t.Fatal(err)
	}
	n, err := f.s.UnreadCount(ctx, &notify.CountReq{UserType: "buyer", UserId: 7})
	if err != nil || n.Unread != 0 {
		t.Fatalf("全读: %+v %v", n, err)
	}
	page, err := f.s.List(ctx, &notify.ListReq{UserType: "buyer", UserId: 7, Limit: 50})
	if err != nil || len(page.Items) != 2 || page.Items[0].Id != two || page.Items[0].ReadAtMs == nil || page.Items[1].ReadAtMs == nil {
		t.Fatalf("已读列表: %+v %v", page, err)
	}
}

func TestBoundaryValidation(t *testing.T) {
	s := &Service{}
	ctx := context.Background()
	for name, mutate := range map[string]func(*notify.SendReq){
		"side": func(r *notify.SendReq) { r.UserType = "admin" }, "identity": func(r *notify.SendReq) { r.UserId = 0 }, "negative_identity": func(r *notify.SendReq) { r.UserId = -1 },
		"type": func(r *notify.SendReq) { r.Type = "unknown" }, "key_empty": func(r *notify.SendReq) { r.IdempotencyKey = "" }, "key_long": func(r *notify.SendReq) { r.IdempotencyKey = strings.Repeat("中", 129) },
		"title_empty": func(r *notify.SendReq) { r.Title = "" }, "title_long": func(r *notify.SendReq) { r.Title = strings.Repeat("中", 201) }, "body_empty": func(r *notify.SendReq) { r.Body = "" }, "body_long": func(r *notify.SendReq) { r.Body = strings.Repeat("中", 2001) }, "link_long": func(r *notify.SendReq) { r.Link = ptr(strings.Repeat("中", 501)) }, "invalid_utf8": func(r *notify.SendReq) { r.Body = "\xff" },
	} {
		t.Run(name, func(t *testing.T) {
			r := &notify.SendReq{UserType: "buyer", UserId: 7, Type: "trade", Title: "标题", Body: "正文", IdempotencyKey: "key"}
			mutate(r)
			if _, err := s.Send(ctx, r); !errs.Is(err, errs.Invalid("")) {
				t.Fatalf("err=%v", err)
			}
		})
	}
	for _, r := range []*notify.ListReq{
		{UserType: "buyer", UserId: 0, Limit: 1}, {UserType: "buyer", UserId: -1, Limit: 1}, {UserType: "admin", UserId: 7, Limit: 1}, {UserType: "buyer", UserId: 7, Limit: 0}, {UserType: "buyer", UserId: 7, Limit: 51}, {UserType: "buyer", UserId: 7, Limit: 1, Type: ptr("unknown")},
		{UserType: "buyer", UserId: 7, Limit: 1, Cursor: ptr("0")}, {UserType: "buyer", UserId: 7, Limit: 1, Cursor: ptr("-1")}, {UserType: "buyer", UserId: 7, Limit: 1, Cursor: ptr("bad")},
	} {
		if _, err := s.List(ctx, r); !errs.Is(err, errs.Invalid("")) {
			t.Fatalf("List %+v: %v", r, err)
		}
	}
	for _, identity := range []struct {
		side string
		id   int64
	}{{"buyer", 0}, {"merchant", -1}, {"admin", 7}} {
		if _, err := s.UnreadCount(ctx, &notify.CountReq{UserType: identity.side, UserId: identity.id}); !errs.Is(err, errs.Invalid("")) {
			t.Fatal(err)
		}
		if _, err := s.MarkRead(ctx, &notify.MarkReadReq{UserType: identity.side, UserId: identity.id, Ids: []int64{}}); !errs.Is(err, errs.Invalid("")) {
			t.Fatal(err)
		}
	}
}

func TestPagination50AndCharacterLimits(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	for range 51 {
		send(t, f, "trade")
	}
	page, err := f.s.List(ctx, &notify.ListReq{UserType: "buyer", UserId: 7, Limit: 50})
	if err != nil || len(page.Items) != 50 || !page.HasMore || page.NextCursor == nil {
		t.Fatalf("page=%+v %v", page, err)
	}
	next, err := f.s.List(ctx, &notify.ListReq{UserType: "buyer", UserId: 7, Limit: 50, Cursor: page.NextCursor})
	if err != nil || len(next.Items) != 1 || next.HasMore || next.NextCursor != nil || page.Items[49].Id <= next.Items[0].Id {
		t.Fatalf("next=%+v %v", next, err)
	}
	r := &notify.SendReq{UserType: "merchant", UserId: 9, Type: "aftersale", Title: strings.Repeat("中", 200), Body: strings.Repeat("文", 2000), Link: ptr(strings.Repeat("链", 500)), IdempotencyKey: strings.Repeat("键", 128)}
	id, err := f.s.Send(ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	got, err := f.s.List(ctx, &notify.ListReq{UserType: "merchant", UserId: 9, Limit: 50})
	if err != nil || len(got.Items) != 1 || got.Items[0].Id != id || got.Items[0].Title != r.Title || got.Items[0].Body != r.Body || got.Items[0].GetLink() != r.GetLink() {
		t.Fatalf("字符边界=%+v %v", got, err)
	}
}

func TestMarkReadWirePreservesEmptyList(t *testing.T) {
	for _, ids := range [][]int64{nil, {}} {
		r := &notify.MarkReadReq{UserType: "buyer", UserId: 7, Ids: ids}
		buf := make([]byte, r.BLength())
		r.FastWriteNocopy(buf, nil)
		var decoded notify.MarkReadReq
		if _, err := decoded.FastRead(buf); err != nil {
			t.Fatal(err)
		}
		if (decoded.Ids == nil) != (ids == nil) {
			t.Fatalf("编解码丢失 nil/[]: %+v", decoded)
		}
	}
}

func TestLegacyMigrationAndRollback(t *testing.T) {
	db := testkit.MySQL(t)
	run := func(file string) {
		t.Helper()
		b, err := os.ReadFile("../../migrations/" + file)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(string(b)); err != nil {
			t.Fatal(err)
		}
	}
	run("0001_init.up.sql")
	if _, err := db.Exec(`INSERT INTO message (id,user_type,user_id,type,title,body,created_at) VALUES (1,'buyer',7,'order','旧标题','旧正文',UTC_TIMESTAMP(3)),(2,'buyer',7,'system','旧标题2','旧正文2',UTC_TIMESTAMP(3))`); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"0002_idempotency.up.sql", "0002_idempotency.down.sql", "0002_idempotency.up.sql"} {
		run(file)
	}
	var n int
	if err := db.QueryRow("SELECT COUNT(*) FROM message WHERE idempotency_key IS NULL AND fingerprint IS NULL AND read_at IS NULL").Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatalf("历史消息丢失: %d", n)
	}
	if err := db.QueryRow("SELECT COUNT(DISTINCT index_name) FROM information_schema.statistics WHERE table_schema=DATABASE() AND table_name='message' AND index_name IN ('idx_user_id','idx_user_type_time','idx_unread','uk_recipient_idempotency')").Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 4 {
		t.Fatalf("查询/唯一索引缺失: %d", n)
	}
}
