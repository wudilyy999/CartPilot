package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Zesadv7/voyacart-agent/api/gen/agent"
	"github.com/Zesadv7/voyacart-agent/api/gen/agent/agentmetricsservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/llm"
	"github.com/Zesadv7/voyacart-agent/api/gen/llm/llmservice"
	"github.com/cloudwego/kitex/client/callopt"
)

type runtimeMetricsFixture struct {
	agentmetricsservice.Client
}

func (runtimeMetricsFixture) GetRuntimeMetrics(context.Context, *agent.MetricsReq, ...callopt.Option) (*agent.RuntimeMetrics, error) {
	return &agent.RuntimeMetrics{}, nil
}

type meteringFixture struct {
	llmservice.Client
	body string
}

func (m meteringFixture) Metering(context.Context, *llm.MeteringReq, ...callopt.Option) (*llm.JSONResp, error) {
	return &llm.JSONResp{Json: m.body}, nil
}

func TestAIMetricsReadsMeteringItems(t *testing.T) {
	for _, tc := range []struct {
		name, body                         string
		tokens, cents, rejected, unmetered int64
	}{
		{name: "空账本", body: `{"items":[]}`},
		{name: "已有账本", body: `{"items":[{"date":"2026-11-18","input_tokens":20,"output_tokens":6,"cost_micros":15000,"rejected":2,"outcome_unknown":1}]}`,
			tokens: 26, cents: 2, rejected: 2, unmetered: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := app{agentMetrics: runtimeMetricsFixture{}, llm: meteringFixture{body: tc.body}}
			req := httptest.NewRequest(http.MethodGet, "/ai/metrics?from=2026-11-18&to=2026-11-19", nil)
			got, err := a.aiMetrics(&request{Request: req})
			if err != nil {
				t.Fatal(err)
			}
			row := got.(object)
			daily := row["daily"].([]object)
			if row["tokens"] != tc.tokens || row["cost_cents"] != tc.cents || row["degraded_count"] != tc.rejected ||
				row["unmetered_calls"] != tc.unmetered || len(daily) != 1 || daily[0]["cost_cents"] != tc.cents {
				t.Fatalf("计量统计 %+v", row)
			}
		})
	}
}
