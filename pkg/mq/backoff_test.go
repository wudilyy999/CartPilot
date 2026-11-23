package mq

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"maps"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unsafe"

	rmq "github.com/apache/rocketmq-clients/golang/v5"
)

func TestBackoffGrowsAndCaps(t *testing.T) {
	want := map[int32]time.Duration{1: 10 * time.Second, 2: 20 * time.Second, 5: 160 * time.Second, 9: 30 * time.Minute, 16: 30 * time.Minute}
	for attempt, d := range want {
		if got := Backoff(attempt, false); got != d {
			t.Fatalf("Backoff(%d, false) = %v, want %v", attempt, got, d)
		}
	}
	// 顺序消息封顶 60 秒。
	ordered := map[int32]time.Duration{1: 10 * time.Second, 2: 20 * time.Second, 3: 40 * time.Second, 4: time.Minute, 16: time.Minute}
	for attempt, d := range ordered {
		if got := Backoff(attempt, true); got != d {
			t.Fatalf("Backoff(%d, true) = %v, want %v", attempt, got, d)
		}
	}
}

// fakeSimpleConsumer 只实现 Run 用到的方法；嵌入接口满足 SDK 的未导出方法，误调其他方法会直接 panic。
type fakeSimpleConsumer struct {
	rmq.SimpleConsumer
	batch     []*rmq.MessageView
	stop      context.CancelFunc
	received  int
	acked     int
	invisible []time.Duration
}

func (f *fakeSimpleConsumer) Receive(ctx context.Context, _ int32, _ time.Duration) ([]*rmq.MessageView, error) {
	f.received++
	if f.received == 1 {
		return f.batch, nil
	}
	// 第二次拉取时模拟停机，使 Run 返回。
	if f.stop != nil {
		f.stop()
	}
	<-ctx.Done()
	return nil, ctx.Err()
}

func (f *fakeSimpleConsumer) Ack(context.Context, *rmq.MessageView) error {
	f.acked++
	return nil
}

func (f *fakeSimpleConsumer) ChangeInvisibleDuration(_ *rmq.MessageView, d time.Duration) error {
	f.invisible = append(f.invisible, d)
	return nil
}

// 停机时处理被取消：立即退出批处理，不改不可见时间、不确认、不处理本批剩余消息。
func TestRunExitsOnShutdown(t *testing.T) {
	fake := &fakeSimpleConsumer{batch: []*rmq.MessageView{{}, {}}}
	c := &Consumer{c: fake, pollers: 1, log: slog.New(slog.NewTextHandler(io.Discard, nil)), Batch: 16, Invisible: 30 * time.Second}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	handled := 0
	err := c.Run(ctx, func(ctx context.Context, _ Delivery) error {
		handled++
		cancel()
		return ctx.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	if handled != 1 || fake.acked != 0 || len(fake.invisible) != 0 || fake.received != 1 {
		t.Fatalf("handled=%d acked=%d invisible=%v received=%d", handled, fake.acked, fake.invisible, fake.received)
	}
}

// 未停机时的处理失败仍调整不可见时间且不确认（SDK 不允许在包外设置投递次数，退避数值由上面的用例覆盖）。
func TestRunBacksOffOnFailure(t *testing.T) {
	ordered := &rmq.MessageView{}
	ordered.SetMessageGroup("T1")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	fake := &fakeSimpleConsumer{batch: []*rmq.MessageView{ordered, {}}, stop: cancel}
	c := &Consumer{c: fake, pollers: 1, log: slog.New(slog.NewTextHandler(io.Discard, nil)), Batch: 16, Invisible: 30 * time.Second}
	handled := 0
	err := c.Run(ctx, func(context.Context, Delivery) error {
		handled++
		return errors.New("下游暂不可用")
	})
	if err != nil {
		t.Fatal(err)
	}
	if handled != 2 || fake.acked != 0 || len(fake.invisible) != 2 || fake.invisible[0] != 10*time.Second || fake.invisible[1] != 10*time.Second {
		t.Fatalf("handled=%d acked=%d invisible=%v", handled, fake.acked, fake.invisible)
	}
}

// viewAt 构造第 attempt 次投递的消息：SDK 没有导出投递次数的设置方法，测试经反射写入未导出字段。
func viewAt(attempt int32, group string) *rmq.MessageView {
	v := &rmq.MessageView{}
	if group != "" {
		v.SetMessageGroup(group)
	}
	f := reflect.ValueOf(v).Elem().FieldByName("deliveryAttempt")
	reflect.NewAt(f.Type(), unsafe.Pointer(f.UnsafeAddr())).Elem().SetInt(int64(attempt))
	return v
}

// 可重试失败到第 MaxAttempts 次投递：写本服务死信（原因注明重试耗尽）后确认，不再留给 RocketMQ 转入无人消费的 %DLQ%；
// 未到上限的仍按投递次数退避。
func TestRunDeadLettersExhaustedRetries(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	fake := &fakeSimpleConsumer{batch: []*rmq.MessageView{viewAt(MaxAttempts, "T1"), viewAt(MaxAttempts, ""), viewAt(MaxAttempts-1, "")}, stop: cancel}
	var causes []error
	c := &Consumer{c: fake, pollers: 1, log: slog.New(slog.NewTextHandler(io.Discard, nil)), Batch: 16, Invisible: 30 * time.Second,
		dead: func(_ context.Context, _ Delivery, cause error) error {
			causes = append(causes, cause)
			return nil
		}}
	downstream := errors.New("下游暂不可用")
	if err := c.Run(ctx, func(context.Context, Delivery) error { return downstream }); err != nil {
		t.Fatal(err)
	}
	if len(causes) != 2 || fake.acked != 2 || len(fake.invisible) != 1 || fake.invisible[0] != Backoff(MaxAttempts-1, false) {
		t.Fatalf("死信 %v 确认 %d 退避 %v", causes, fake.acked, fake.invisible)
	}
	for _, cause := range causes {
		if !errors.Is(cause, downstream) || !strings.Contains(cause.Error(), "重试耗尽") {
			t.Fatalf("死信原因 = %v", cause)
		}
	}
}

// 重试耗尽但死信写入失败：不确认，同组后续消息也不处理；broker 在 -r 次重投之外还会再投一次，届时再写死信。
func TestRunKeepsExhaustedWhenDeadLetterFails(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	fake := &fakeSimpleConsumer{batch: []*rmq.MessageView{viewAt(MaxAttempts, "T1"), viewAt(1, "T1")}, stop: cancel}
	c := &Consumer{c: fake, pollers: 1, log: slog.New(slog.NewTextHandler(io.Discard, nil)), Batch: 16, Invisible: 30 * time.Second,
		dead: func(context.Context, Delivery, error) error { return errors.New("死信表不可用") }}
	handled := 0
	err := c.Run(ctx, func(context.Context, Delivery) error {
		handled++
		return errors.New("下游暂不可用")
	})
	if err != nil {
		t.Fatal(err)
	}
	if handled != 1 || fake.acked != 0 || len(fake.invisible) != 0 {
		t.Fatalf("handled=%d acked=%d invisible=%v", handled, fake.acked, fake.invisible)
	}
}

// topics.sh 的 -r 与 MaxAttempts 必须一致：-r 更小时消息会在消费端写死信之前被 RocketMQ 转入 %DLQ%。
func TestTopicsRetryMatchesMaxAttempts(t *testing.T) {
	b, err := os.ReadFile("../../deploy/compose/rocketmq/topics.sh")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`updateSubGroup .* -r (\d+)`).FindAllSubmatch(b, -1)
	if len(m) != 2 {
		t.Fatalf("topics.sh 应有顺序与普通消费组的两处重试配置: %q", m)
	}
	for _, match := range m {
		if string(match[1]) != strconv.Itoa(MaxAttempts) {
			t.Fatalf("topics.sh 的 -r 应为 %d: %q", MaxAttempts, match)
		}
	}
}

func TestFlashConsumerGroupsMatchCompose(t *testing.T) {
	b, err := os.ReadFile("../../deploy/compose/rocketmq/topics.sh")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^for g in ([^;\n]+); do\n.*updateSubGroup .* -o (true|false) -r [0-9]+`).FindAllSubmatch(b, -1)
	groups := map[string]string{}
	for _, match := range m {
		for _, group := range strings.Fields(string(match[1])) {
			if _, exists := groups[group]; exists {
				t.Fatalf("消费组重复注册: %s", group)
			}
			groups[group] = string(match[2])
		}
	}
	for group, orderly := range map[string]string{"cg_order": "true", "cg_marketing": "true", "cg_payment": "true", "cg_order_flash": "false", "cg_marketing_flash": "false"} {
		if groups[group] != orderly {
			t.Fatalf("消费组 %s 的顺序配置 = %q，期望 %s", group, groups[group], orderly)
		}
	}
}

func TestFIFOTopicsMatchCompose(t *testing.T) {
	b, err := os.ReadFile("../../deploy/compose/rocketmq/topics.sh")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^for t in ([^;\n]+); do create "\$t" FIFO; done$`).FindAllSubmatch(b, -1)
	if len(m) != 1 {
		t.Fatalf("topics.sh 应有一处 FIFO 主题清单，实际 %d", len(m))
	}
	want := strings.Fields(string(m[0][1]))
	slices.Sort(want)
	if got := slices.Sorted(maps.Keys(fifoTopics)); !slices.Equal(got, want) {
		t.Fatalf("Go FIFO 主题清单 = %v，topics.sh = %v", got, want)
	}
}

// 空闲队列上的拉取不会阻塞其他拉取，停机等待所有拉取返回。
type blockingReceives struct {
	rmq.SimpleConsumer
	started chan struct{}
	exited  chan struct{}
}

func (f *blockingReceives) Receive(ctx context.Context, _ int32, _ time.Duration) ([]*rmq.MessageView, error) {
	f.started <- struct{}{}
	<-ctx.Done()
	f.exited <- struct{}{}
	return nil, ctx.Err()
}

func TestParallelPollersStopTogether(t *testing.T) {
	const pollers = 8
	f := &blockingReceives{started: make(chan struct{}, pollers), exited: make(chan struct{}, pollers)}
	c := &Consumer{c: f, pollers: pollers}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- c.Run(ctx, func(context.Context, Delivery) error { return errors.New("unexpected delivery") })
	}()
	for range pollers {
		select {
		case <-f.started:
		case <-ctx.Done():
			t.Fatal("并行拉取未全部启动")
		}
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if len(f.exited) != pollers {
		t.Fatalf("返回后仍有拉取未退出: %d", pollers-len(f.exited))
	}
}
