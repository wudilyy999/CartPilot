package service

import (
	"context"
	"net/http"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"golang.org/x/sync/semaphore"
)

func isCheckoutBusy(err error) bool {
	e, ok := errs.As(err)
	return ok && e.Status == http.StatusServiceUnavailable && e.Code == "CHECKOUT_BUSY" && e.Retryable
}

func TestCheckoutPrepareQueueOrder(t *testing.T) {
	for _, tc := range []struct {
		name     string
		enabled  bool
		submitAt int
	}{{"shared_fifo", false, 6}, {"bounded_prepare", true, 2}} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := &Service{checkoutWork: semaphore.NewWeighted(2), prepareWaiters: semaphore.NewWeighted(2), LimitPrepareQueue: tc.enabled}
				// 连续两个试算都可占用执行位；排队位只在等待执行时持有。
				for range 2 {
					if err := s.acquireCheckoutWork(t.Context(), prepareAdmission); err != nil {
						t.Fatal(err)
					}
				}
				type result struct {
					operation string
					err       error
				}
				ready := make(chan result, 7)
				enqueue := func(operation string) {
					go func() { ready <- result{operation, s.acquireCheckoutWork(t.Context(), operation)} }()
					synctest.Wait()
				}
				for range 6 {
					enqueue(prepareAdmission)
				}
				enqueue(submitAdmission)

				for i := range 7 {
					s.checkoutWork.Release(1)
					got := <-ready
					if got.err != nil || (got.operation == submitAdmission) != (i == tc.submitAt) {
						t.Fatalf("第 %d 个执行位取得者为 %s，err=%v，提交应在第 %d 位", i+1, got.operation, got.err, tc.submitAt+1)
					}
					synctest.Wait()
					if s.checkoutWork.TryAcquire(1) {
						t.Fatal("并发超过共享执行上限")
					}
				}
				s.checkoutWork.Release(2)
				if !s.prepareWaiters.TryAcquire(2) {
					t.Fatal("试算排队位泄漏")
				}
				s.prepareWaiters.Release(2)
			})
		})
	}
}

func TestCheckoutPrepareQueueSharesDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &Service{checkoutWork: semaphore.NewWeighted(1), prepareWaiters: semaphore.NewWeighted(1), LimitPrepareQueue: true}
		s.checkoutWork.TryAcquire(1)
		s.prepareWaiters.TryAcquire(1)
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		defer cancel()
		start := time.Now()
		done := make(chan error, 1)
		go func() { done <- s.acquireCheckoutWork(ctx, prepareAdmission) }()
		synctest.Wait()
		time.Sleep(1500 * time.Millisecond)
		s.prepareWaiters.Release(1)
		if err := <-done; !isCheckoutBusy(err) || ctx.Err() != nil || time.Since(start) != 2*time.Second {
			t.Fatalf("两次等待应共用 2 秒预算: err=%v ctx=%v elapsed=%v", err, ctx.Err(), time.Since(start))
		}
		s.checkoutWork.Release(1)
		if err := s.acquireCheckoutWork(t.Context(), prepareAdmission); err != nil {
			t.Fatalf("排队超时后再次试算: %v", err)
		}
		s.checkoutWork.Release(1)
	})
}
