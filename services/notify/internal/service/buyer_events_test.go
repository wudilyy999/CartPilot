package service

import (
	"context"
	"testing"

	"github.com/redis/go-redis/v9"

	"github.com/Zesadv7/voyacart-agent/api/gen/notify"
	"github.com/Zesadv7/voyacart-agent/pkg/buyerevents"
	"github.com/Zesadv7/voyacart-agent/pkg/testkit"
)

func TestBuyerNotificationOutboxRetriesAndDoesNotDuplicate(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	f.s.EnableBuyerEvents()
	rdb, prefix := testkit.Redis(t)
	q := &notify.SendReq{UserType: "buyer", UserId: 7, Type: "assistant", Title: "测试提醒", Body: "测试内容", IdempotencyKey: "outbox-1"}
	id, err := f.s.Send(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	if duplicate, err := f.s.Send(ctx, q); err != nil || duplicate != id {
		t.Fatalf("重复发送未返回原消息：%d %v", duplicate, err)
	}
	for range 2 {
		if _, err := f.s.MarkRead(ctx, &notify.MarkReadReq{UserType: "buyer", UserId: 7, Ids: []int64{id}}); err != nil {
			t.Fatal(err)
		}
	}
	unavailable := redis.NewClient(rdb.Options())
	if err := unavailable.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.s.PublishBuyerEvents(ctx, unavailable, prefix); err == nil {
		t.Fatal("Redis 不可用时投递不应成功")
	}
	for range 2 {
		if err := f.s.PublishBuyerEvents(ctx, rdb, prefix); err != nil {
			t.Fatal(err)
		}
	}
	got, err := rdb.XRange(ctx, buyerevents.Key(prefix, 7), "-", "+").Result()
	if err != nil || len(got) != 2 || got[0].Values["type"] != "message.created" || got[1].Values["type"] != "message.read" ||
		len(got[0].Values) != 1 || len(got[1].Values) != 1 {
		t.Fatalf("通知不应丢失、重复或携带业务正文：%+v %v", got, err)
	}
}
