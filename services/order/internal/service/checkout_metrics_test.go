package service

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"testing"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/Zesadv7/voyacart-agent/pkg/errs"
)

func TestCheckoutStageMetrics(t *testing.T) {
	const operation = "submit.create_trade"
	// 读取实际被告警使用的直方图，以增量断言，允许包内其他用例先记录该阶段。
	counts := func(t *testing.T) map[string]uint64 {
		t.Helper()
		families, err := prometheus.DefaultGatherer.Gather()
		if err != nil {
			t.Fatal(err)
		}
		result := map[string]uint64{}
		for _, family := range families {
			if family.GetName() != "voyacart_operation_seconds" {
				continue
			}
			for _, metric := range family.GetMetric() {
				labels := map[string]string{}
				for _, label := range metric.GetLabel() {
					labels[label.GetName()] = label.GetValue()
				}
				if labels["layer"] == "checkout" && labels["operation"] == operation {
					result[labels["result"]] = metric.GetHistogram().GetSampleCount()
				}
			}
		}
		return result
	}
	stock := errs.Business("INVENTORY_INSUFFICIENT", "库存不足")
	for _, tc := range []struct {
		name   string
		err    error
		result string
	}{
		{"success", nil, "ok"},
		{"insufficient_stock", stock, "rejected"},
		{"wrapped_conflict", fmt.Errorf("结算版本: %w", errs.VersionMismatch), "rejected"},
		{"degraded", errs.Degraded("inventory"), "error"},
		{"outcome_unknown", errs.OutcomeUnknown, "error"},
		{"deadline", context.DeadlineExceeded, "error"},
		{"storage", errors.New("存储写入失败"), "error"},
		{"failed_compensation", errors.Join(stock, errors.New("释放失败")), "error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want := counts(t)
			want[tc.result]++
			_, finish := checkoutStage(t.Context(), operation)
			finish(tc.err)
			if got := counts(t); !maps.Equal(got, want) {
				t.Fatalf("指标计数得到 %v，预期 %v", got, want)
			}
		})
	}
}
