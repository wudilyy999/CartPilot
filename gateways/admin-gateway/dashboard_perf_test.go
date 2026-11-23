package main

import (
	"context"
	"net/http/httptest"
	"testing"
	"testing/synctest"

	"github.com/cloudwego/kitex/client/callopt"

	"github.com/Zesadv7/voyacart-agent/api/gen/order"
	"github.com/Zesadv7/voyacart-agent/api/gen/order/orderopsservice"
)

type blockingDashboardRPC struct {
	orderopsservice.Client
	started chan struct{}
	release chan struct{}
	count   int
}

func (f *blockingDashboardRPC) GetOpsOrderDashboard(ctx context.Context, _ *order.OpsDashboardReq, _ ...callopt.Option) (*order.OpsOrderDashboard, error) {
	f.count++
	f.started <- struct{}{}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-f.release:
		return &order.OpsOrderDashboard{OrdersToday: 7}, nil
	}
}

func TestDashboardSharesOverlappingQueries(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &blockingDashboardRPC{started: make(chan struct{}, 2), release: make(chan struct{})}
		a := &app{orderOps: f}
		ctx, cancel := context.WithCancel(t.Context())
		first, second := make(chan error, 1), make(chan error, 1)
		go func() {
			_, err := a.dashboard(&request{Request: httptest.NewRequestWithContext(ctx, "GET", "/dashboard/realtime", nil)})
			first <- err
		}()
		<-f.started
		go func() {
			out, err := a.dashboard(&request{Request: httptest.NewRequest("GET", "/dashboard/realtime", nil)})
			if err == nil && out.(object)["orders_today"] != int64(7) {
				t.Error("看板汇总错误")
			}
			second <- err
		}()
		synctest.Wait()
		cancel()
		if err := <-first; err != context.Canceled {
			t.Fatalf("请求取消: %v", err)
		}
		close(f.release)
		if err := <-second; err != nil {
			t.Fatal(err)
		}
		if f.count != 1 {
			t.Fatalf("应共享一次聚合，实际 %d", f.count)
		}
		if _, err := a.dashboard(&request{Request: httptest.NewRequest("GET", "/dashboard/realtime", nil)}); err != nil || f.count != 2 {
			t.Fatalf("完成后必须重新读取: %d %v", f.count, err)
		}
	})
}
