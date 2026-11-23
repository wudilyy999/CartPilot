package rpc

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/cloudwego/kitex/client"
	"github.com/cloudwego/kitex/pkg/kerrors"
	"github.com/cloudwego/kitex/server"

	notify "github.com/Zesadv7/voyacart-agent/api/gen/notify"
	"github.com/Zesadv7/voyacart-agent/api/gen/notify/notifyservice"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
)

// probe 是本机回环调用的测试服务，按标题选择行为。
type probe struct {
	remaining chan time.Duration
	canceled  chan error
}

func (p *probe) Send(ctx context.Context, req *notify.SendReq) (int64, error) {
	switch req.GetTitle() {
	case "biz":
		return 0, errs.Business("DEMO_RULE", "业务拒绝").With("field", "title")
	case "slow":
		select {
		case <-ctx.Done():
			p.canceled <- ctx.Err()
		case <-time.After(5 * time.Second):
			p.canceled <- nil
		}
		return 0, ctx.Err()
	}
	deadline, ok := ctx.Deadline()
	if !ok {
		p.remaining <- 0
		return 1, nil
	}
	p.remaining <- time.Until(deadline)
	return 1, nil
}

func (*probe) List(context.Context, *notify.ListReq) (*notify.ListResp, error) { return nil, nil }

func (*probe) MarkRead(context.Context, *notify.MarkReadReq) (*notify.Empty, error) {
	return nil, nil
}

func (*probe) UnreadCount(context.Context, *notify.CountReq) (*notify.CountResp, error) {
	return nil, nil
}

// 客户端超时经 TTHeader 传到服务端：处理器 ctx 带截止时间，超时后两端都结束；业务错误跨进程还原。
func TestKitexTimeoutAndBizErrorOverTTHeader(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := &probe{remaining: make(chan time.Duration, 1), canceled: make(chan error, 1)}
	svr := notifyservice.NewServer(p, ServerOptions(ln)...)
	ran := make(chan error, 1)
	go func() { ran <- svr.Run() }()
	t.Cleanup(func() {
		if err := svr.Stop(); err != nil {
			t.Error(err)
		}
		if err := <-ran; err != nil {
			t.Error(err)
		}
	})
	ctx := context.Background()

	cli := notifyservice.MustNewClient("notify", ClientOptions(ln.Addr().String(), 2*time.Second)...)
	if _, err := cli.Send(ctx, &notify.SendReq{Title: "deadline"}); err != nil {
		t.Fatal(err)
	}
	if left := <-p.remaining; left <= 0 || left > 2*time.Second {
		t.Fatalf("服务端处理器剩余时间 = %v，应在 (0, 2s]", left)
	}

	_, err = cli.Send(ctx, &notify.SendReq{Title: "biz"})
	if e, ok := errs.As(err); !ok || e.Status != 422 || e.Code != "DEMO_RULE" || e.Details["field"] != "title" {
		t.Fatalf("业务错误未还原: %v", err)
	}

	// 尚未接入 TTHeader 的旧客户端：业务错误仍以错误返回，不会变成空结果的成功。
	legacy := notifyservice.MustNewClient("notify", client.WithHostPorts(ln.Addr().String()), client.WithMiddleware(ClientErrors))
	if _, err := legacy.Send(ctx, &notify.SendReq{Title: "biz"}); err == nil {
		t.Fatal("旧客户端收到业务错误时不能返回成功")
	}

	fast := notifyservice.MustNewClient("notify", ClientOptions(ln.Addr().String(), 300*time.Millisecond)...)
	start := time.Now()
	_, err = fast.Send(ctx, &notify.SendReq{Title: "slow"})
	if !errors.Is(err, kerrors.ErrRPCTimeout) || time.Since(start) > 2*time.Second {
		t.Fatalf("客户端应在 300ms 左右超时: err=%v took=%v", err, time.Since(start))
	}
	select {
	case cause := <-p.canceled:
		if !errors.Is(cause, context.DeadlineExceeded) {
			t.Fatalf("服务端处理器未按超时取消: %v", cause)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("服务端处理器 3 秒内未结束")
	}
}

func TestMethodKeysOverTTHeader(t *testing.T) {
	for _, tc := range []struct {
		name        string
		require     func(string, ...string) server.Option
		with, other func(context.Context, string) context.Context
		denied      *errs.Error
	}{
		{"operations", RequireOperationsKey, WithOperationsKey, WithBuyerKey, ErrOperationsKey},
		{"buyer", RequireBuyerKey, WithBuyerKey, WithOperationsKey, ErrBuyerKey},
		{"agent-effects", RequireAgentEffectsKey, WithAgentEffectsKey, WithOperationsKey, ErrAgentEffectsKey},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			p := &probe{remaining: make(chan time.Duration, 1)}
			const key = "internal-test-key"
			svr := notifyservice.NewServer(p, append(ServerOptions(ln), tc.require(key, "Send"))...)
			ran := make(chan error, 1)
			go func() { ran <- svr.Run() }()
			t.Cleanup(func() {
				if err := svr.Stop(); err != nil {
					t.Error(err)
				}
				if err := <-ran; err != nil {
					t.Error(err)
				}
			})
			cli := notifyservice.MustNewClient("notify", ClientOptions(ln.Addr().String(), 2*time.Second)...)
			ctx := context.Background()
			for _, unauthorized := range []context.Context{ctx, tc.with(ctx, "incorrect-key"), tc.other(ctx, key)} {
				if _, err := cli.Send(unauthorized, &notify.SendReq{Title: "biz"}); !errs.Is(err, tc.denied) {
					t.Fatalf("受保护方法应拒绝调用: %v", err)
				}
			}
			if _, err := cli.Send(tc.with(ctx, key), &notify.SendReq{Title: "deadline"}); err != nil {
				t.Fatalf("授权调用未到达处理器: %v", err)
			}
			if _, err := cli.List(ctx, &notify.ListReq{}); err != nil {
				t.Fatalf("普通方法不应要求专用内部密钥: %v", err)
			}
		})
	}
}
