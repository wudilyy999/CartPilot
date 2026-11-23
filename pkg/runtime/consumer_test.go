package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/mq"
)

func TestEventBoundary(t *testing.T) {
	var calls int
	failed := errors.New("业务事务失败")
	start := time.Now()
	handler := eventHandler(func(ctx context.Context, event mq.Envelope) error {
		calls++
		if deadline, ok := ctx.Deadline(); !ok || deadline.Before(start.Add(5*time.Second)) || deadline.After(time.Now().Add(5*time.Second)) {
			t.Fatal("消费必须限制处理时间为 5 秒")
		}
		return failed
	})
	event := mq.Envelope{EventID: "event-1", EventType: "order.paid", SchemaVersion: 1, OccurredAt: time.Now(), Data: json.RawMessage(`{"trade_no":"T1"}`)}
	body, err := json.Marshal(event)
	if err != nil {
		t.Fatal(err)
	}
	for _, delivery := range []mq.Delivery{{Key: "other", Body: body}, {Key: "event-1", Body: []byte("broken")}} {
		if err := handler(context.Background(), delivery); !errors.Is(err, mq.ErrPermanent) {
			t.Fatalf("非法消息不能调用业务: %v", err)
		}
	}
	if calls != 0 {
		t.Fatal("非法消息触发业务")
	}
	if err := handler(context.Background(), mq.Delivery{Key: "event-1", Body: body}); !errors.Is(err, failed) || calls != 1 {
		t.Fatalf("业务失败必须交给队列重投: %v, %d", err, calls)
	}
}

func TestBusinessErrorsArePermanent(t *testing.T) {
	event := mq.Envelope{EventID: "event-1", EventType: "order.paid", SchemaVersion: 1, OccurredAt: time.Now(), Data: json.RawMessage(`{}`)}
	body, err := json.Marshal(event)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		err       error
		permanent bool
	}{
		{errs.Invalid("坏参数"), true},
		{errs.NotFound, true},
		{errs.Conflict("released"), true},
		{errs.Business("PAYLOAD_MISMATCH", "载荷不一致"), true},
		{errs.OutcomeUnknown, false},
		{errs.Degraded("flash"), false},
		{errors.New("数据库断开"), false},
	}
	for _, c := range cases {
		handler := eventHandler(func(context.Context, mq.Envelope) error { return c.err })
		got := handler(context.Background(), mq.Delivery{Key: "event-1", Body: body})
		if errors.Is(got, mq.ErrPermanent) != c.permanent || !errors.Is(got, c.err) {
			t.Fatalf("%v: permanent=%v, got %v", c.err, c.permanent, got)
		}
	}
}

func TestHistoricalReplayDoesNotExpandLiveSubscription(t *testing.T) {
	var console QueueConsole
	handle := func(context.Context, mq.Envelope) error { return nil }
	console.RegisterConsumer(nil, "old", map[string]string{"vc_order": "closed"}, handle)
	console.RegisterReplay("old", map[string]string{"vc_order": "closed", "vc_logistics": "exception"}, handle)
	console.RegisterConsumer(nil, "logistics", map[string]string{"vc_logistics": "exception"}, handle)
	if len(console.groups["old"].topics) != 1 || console.groups["old"].topics["vc_order"] != "closed" {
		t.Fatal("旧组实时订阅被历史重放扩展")
	}
	if console.eventType("old", "vc_logistics", "exception") != "logistics.exception" ||
		console.eventType("logistics", "vc_logistics", "exception") != "logistics.exception" {
		t.Fatal("迁移前后原标签均应可重放")
	}
	for _, args := range [][3]string{{"old", "vc_logistics", "created"}, {"logistics", "vc_order", "closed"}, {"unknown", "vc_order", "closed"}} {
		if got := console.eventType(args[0], args[1], args[2]); got != "" {
			t.Fatalf("允许重放未订阅事件 %v: %s", args, got)
		}
	}
}
