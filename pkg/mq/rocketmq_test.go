package mq

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	rmq "github.com/apache/rocketmq-clients/golang/v5"
)

// 需要本地编排中的 RocketMQ：VC_TEST_MQ_ENDPOINT=127.0.0.1:18876 go test ./pkg/mq
func endpoint(t *testing.T) string {
	ep := os.Getenv("VC_TEST_MQ_ENDPOINT")
	if ep == "" {
		t.Skip("未设置 VC_TEST_MQ_ENDPOINT")
	}
	return ep
}

func TestPublishConsumeDelayAndDeadLetter(t *testing.T) {
	ep := endpoint(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	if err := Configure(false); err != nil {
		t.Fatal(err)
	}

	p, err := NewRocketMQ(ep, "vc_notify", "vc_order_delay")
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()

	run := strconv.FormatInt(time.Now().UnixNano(), 36)
	var mu sync.Mutex
	got := map[string]time.Time{}
	var dead []string
	c, err := NewConsumer(ep, "cg_test", map[string]string{"vc_notify": run, "vc_order_delay": run}, 1,
		func(_ context.Context, d Delivery, cause error) error {
			mu.Lock()
			defer mu.Unlock()
			dead = append(dead, d.Key)
			return nil
		}, log)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if c.Batch != 16 {
		t.Fatalf("普通与延时主题的批次 = %d，期望 16", c.Batch)
	}
	t.Logf("普通与延时主题的批次 = %d", c.Batch)
	donePull := make(chan struct{})
	go func() {
		defer close(donePull)
		_ = c.Run(ctx, func(_ context.Context, d Delivery) error {
			mu.Lock()
			defer mu.Unlock()
			if d.Key == "bad-"+run {
				return errors.Join(ErrPermanent, errors.New("坏数据"))
			}
			if _, ok := got[d.Key]; !ok {
				got[d.Key] = time.Now()
			}
			return nil
		})
	}()
	defer func() { cancel(); <-donePull }()
	// 消费组固定为 topics.sh 创建的 cg_test，用本轮唯一标签过滤掉历史消息；首次订阅需要时间完成路由与负载均衡。
	time.Sleep(3 * time.Second)

	sent := time.Now()
	for _, m := range []Message{
		{Topic: "vc_notify", Tag: run, Key: "now-" + run, Body: []byte("a")},
		{Topic: "vc_notify", Tag: run, Key: "bad-" + run, Body: []byte("b")},
		{Topic: "vc_order_delay", Tag: run, Key: "later-" + run, DeliverAt: sent.Add(5 * time.Second), Body: []byte("c")},
	} {
		if err := p.Publish(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	for {
		mu.Lock()
		done := len(got) == 2 && len(dead) == 1
		now, later := got["now-"+run], got["later-"+run]
		mu.Unlock()
		if done {
			if later.Sub(sent) < 4500*time.Millisecond {
				t.Fatalf("delayed message arrived after %v", later.Sub(sent))
			}
			t.Logf("immediate %v, delayed %v", now.Sub(sent), later.Sub(sent))
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("timeout: got=%v dead=%v", got, dead)
		case <-time.After(200 * time.Millisecond):
		}
	}
}

func TestRocketMQBatchWithMixedTopics(t *testing.T) {
	ep := endpoint(t)
	if err := Configure(false); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	c, err := NewConsumer(ep, "cg_test", map[string]string{"vc_order": "*", "vc_notify": "*", "vc_order_delay": "*"}, 1, nil, log)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if c.Batch != 1 {
		t.Fatalf("FIFO、普通与延时混订的批次 = %d，期望 1", c.Batch)
	}
	t.Logf("FIFO、普通与延时混订的批次 = %d", c.Batch)
}

// 只缩短重试的等待时间，拉取、投递次数、死信分支和确认仍走真实消费循环。
type fastFIFOConsumer struct {
	rmq.SimpleConsumer
	headAckStarted chan struct{}
	allowHeadAck   chan struct{}
}

func (c fastFIFOConsumer) Ack(ctx context.Context, v *rmq.MessageView) error {
	if keys := v.GetKeys(); len(keys) == 1 && keys[0] == "head" {
		close(c.headAckStarted)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-c.allowHeadAck:
		}
	}
	return c.SimpleConsumer.Ack(ctx, v)
}

func (c fastFIFOConsumer) ChangeInvisibleDuration(v *rmq.MessageView, _ time.Duration) error {
	return c.SimpleConsumer.ChangeInvisibleDuration(v, 400*time.Millisecond)
}

func TestRocketMQFIFORetryDeliveryAttempt(t *testing.T) {
	ep := endpoint(t)
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	if err := Configure(false); err != nil {
		t.Fatal(err)
	}
	const topic = "vc_order"
	run := strconv.FormatInt(time.Now().UnixNano(), 36)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	p, err := NewRocketMQ(ep, topic)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()

	retryable := errors.New("诊断：头消息固定失败")
	var headID string
	var rounds int32
	var deadCalls int
	var retryMu sync.Mutex
	c, err := NewConsumer(ep, "cg_test", map[string]string{topic: run}, 8, func(_ context.Context, d Delivery, cause error) error {
		retryMu.Lock()
		defer retryMu.Unlock()
		deadCalls++
		if d.Key != "head" || d.MessageID != headID || rounds != MaxAttempts || d.Attempt != MaxAttempts || !errors.Is(cause, retryable) {
			t.Fatalf("意外的死信回调：key=%s id=%s round=%d attempt=%d cause=%v", d.Key, d.MessageID, rounds, d.Attempt, cause)
		}
		t.Logf("死信回调（仅内存记录）：id=%s round=%d attempt=%d cause=%v", d.MessageID, rounds, d.Attempt, cause)
		return nil
	}, log)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if c.Batch != 1 {
		t.Fatalf("FIFO 批次 = %d，期望 1", c.Batch)
	}
	t.Logf("NewConsumer 选择 Batch=%d，不可见时间=%s，失败重投等待缩短至 400ms", c.Batch, c.Invisible)
	headAckStarted, allowHeadAck := make(chan struct{}), make(chan struct{})
	c.c = fastFIFOConsumer{SimpleConsumer: c.c, headAckStarted: headAckStarted, allowHeadAck: allowHeadAck}
	barrierDone := make(chan struct{})
	go func() {
		defer close(barrierDone)
		select {
		case <-ctx.Done():
		case <-headAckStarted:
			// 跨过一次完整空轮询窗口。broker 未收到 ACK 时，其他拉取循环不得拿到尾消息。
			select {
			case <-ctx.Done():
				t.Error("头消息尚未 ACK，消费循环提前退出")
			case <-time.After(5500 * time.Millisecond):
			}
		}
		close(allowHeadAck)
	}()
	defer func() { cancel(); <-barrierDone }()

	publish := func(key string) {
		t.Helper()
		if err := p.Publish(ctx, Message{Topic: topic, Tag: run, Key: key, Group: run, Body: []byte(key)}); err != nil {
			t.Fatal(err)
		}
	}
	publish("warmup")
	var sawTail bool
	if err := c.Run(ctx, func(_ context.Context, d Delivery) error {
		retryMu.Lock()
		defer retryMu.Unlock()
		switch d.Key {
		case "warmup":
			publish("head")
			return nil
		case "head":
			rounds++
			if rounds == 1 {
				headID = d.MessageID
			}
			t.Logf("头消息 id=%s round=%d attempt=%d", d.MessageID, rounds, d.Attempt)
			if d.MessageID != headID || d.Attempt != rounds || rounds > MaxAttempts {
				t.Fatalf("头消息投递与实际轮数不一致：id=%s round=%d attempt=%d", d.MessageID, rounds, d.Attempt)
			}
			if rounds < MaxAttempts {
				publish("tail-" + strconv.Itoa(int(rounds)))
			}
			return retryable
		default:
			select {
			case <-allowHeadAck:
			default:
				t.Error("头消息 ACK 屏障释放前已收到后续消息")
			}
			if deadCalls != 1 || d.Key != "tail-1" {
				t.Fatalf("意外收到后续消息：key=%s deadCalls=%d", d.Key, deadCalls)
			}
			sawTail = true
			t.Logf("头消息确认后收到同组下一条：key=%s attempt=%d", d.Key, d.Attempt)
			cancel()
			return nil
		}
	}); err != nil {
		t.Fatal(err)
	}
	if rounds != MaxAttempts || deadCalls != 1 || !sawTail {
		t.Fatalf("头消息投递=%d，死信回调=%d，收到同组下一条=%t", rounds, deadCalls, sawTail)
	}
}

// 真实 broker、多主题空闲长轮询与同组顺序。标签隔离业务消费组，验收组为 cg_test。
func TestParallelPullLatencyAndFIFO(t *testing.T) {
	ep := endpoint(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := Configure(false); err != nil {
		t.Fatal(err)
	}
	run := strconv.FormatInt(time.Now().UnixNano(), 36)
	topics := map[string]string{
		"vc_payment": run, "vc_order_delay": run, "vc_aftersale": run,
		"vc_flash": run, "vc_order": run, "vc_review": run, "vc_logistics": run,
	}
	p, err := NewRocketMQ(ep, "vc_payment")
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	c, err := NewConsumer(ep, "cg_test", topics, 56, func(_ context.Context, d Delivery, cause error) error {
		t.Errorf("意外死信 %s: %v", d.Key, cause)
		return nil
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	var mu sync.Mutex
	received := map[string][]string{}
	done := make(chan error, 1)
	go func() {
		done <- c.Run(ctx, func(_ context.Context, d Delivery) error {
			mu.Lock()
			// Broker/producer 至少一次投递；按业务键去重后验证首次处理顺序。
			if !slices.Contains(received[d.Group], d.Key) {
				received[d.Group] = append(received[d.Group], d.Key)
			} else {
				t.Logf("重复投递 group=%s key=%s", d.Group, d.Key)
			}
			mu.Unlock()
			return nil
		})
	}()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	time.Sleep(5 * time.Second)
	for i := 0; i < 12; i++ {
		group := run + "-" + strconv.Itoa(i)
		start := time.Now()
		for _, key := range []string{"one", "two"} {
			if err := p.Publish(ctx, Message{Topic: "vc_payment", Tag: run, Key: key, Group: group, Body: []byte(key)}); err != nil {
				t.Fatal(err)
			}
		}
		for {
			mu.Lock()
			got := append([]string(nil), received[group]...)
			mu.Unlock()
			if len(got) >= 2 {
				if len(got) != 2 || got[0] != "one" || got[1] != "two" {
					t.Fatalf("顺序异常：%v", got)
				}
				t.Logf("付款组 %d 两条消息 %.3f 秒", i, time.Since(start).Seconds())
				break
			}
			if time.Since(start) > 12*time.Second {
				t.Fatalf("付款组 %d 超过 12 秒: %v", i, got)
			}
			select {
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			case <-time.After(50 * time.Millisecond):
			}
		}
	}
}
