package main

import (
	"context"
	"errors"
	"slices"
	"testing"
)

func TestSoakKeepsCloseFailuresAndChecksInventoryAfterCommit(t *testing.T) {
	for _, recoverStock := range []bool{false, true} {
		r := stockAudit{Trade: "T-real", State: "pending_payment", SKU: 17, Expected: 2, Quantity: 2, ReserveAvailable: -2, ReserveReserved: 2, Status: 1}
		calls, reads := 0, 0
		var stages []string
		count := reconcileSoak("B123", func() []stockAudit {
			reads++
			if reads == 4 && recoverStock {
				r.Status, r.Available, r.Reserved = 3, 2, -2
			}
			return []stockAudit{r}
		}, func(_ context.Context, trade string) error {
			calls++
			if trade != r.Trade {
				t.Errorf("关单号 %s", trade)
			}
			if calls == 2 {
				r.State = "closed"
			}
			return errors.New("超时")
		}, func(v any) {
			msg := v.(map[string]any)
			stage := msg["case"].(string)
			if stage != "sustained_cleanup_audit" {
				stages = append(stages, stage)
			}
			switch stage {
			case "sustained_close_initial":
				if msg["failures"] != 1 {
					t.Errorf("首次失败缺失 %v", msg)
				}
			case "sustained_cleanup_residual":
				rows := msg["residual"].([]stockAudit)
				if (len(rows) == 0) != recoverStock {
					t.Errorf("残留错误 %v", rows)
				}
			}
		}, 0)
		if count.initialFailures != 1 || count.matched != 1 || (count.remaining == 0) != recoverStock || calls != 2 || !slices.Equal(stages, []string{"sustained_close_initial", "sustained_close_retry", "sustained_close_retry", "sustained_cleanup_residual"}) {
			t.Fatalf("库存恢复 %v, 结果 %+v, 关单次数 %d, 证据 %v", recoverStock, count, calls, stages)
		}
	}
}

func TestSoakRequiresMatchingReleaseLedger(t *testing.T) {
	base := stockAudit{State: "closed", Expected: 2, Quantity: 2, ReserveAvailable: -2, ReserveReserved: 2, Status: 3, Available: 2, Reserved: -2}
	if !base.released() {
		t.Fatal("正确释放未通过")
	}
	for _, change := range []func(*stockAudit){
		func(r *stockAudit) { r.State = "paid" }, func(r *stockAudit) { r.Expected = 0 },
		func(r *stockAudit) { r.Quantity = 1 }, func(r *stockAudit) { r.Status = 2 },
		func(r *stockAudit) { r.ReserveAvailable = 0 }, func(r *stockAudit) { r.ReserveReserved = 0 }, func(r *stockAudit) { r.ReserveSold = 1 },
		func(r *stockAudit) { r.Available = 0 }, func(r *stockAudit) { r.Reserved = 0 }, func(r *stockAudit) { r.Sold = 1 },
	} {
		r := base
		change(&r)
		if r.released() {
			t.Errorf("漏报 %+v", r)
		}
	}
}
