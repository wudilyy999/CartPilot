package main

import (
	"encoding/json"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/agent"
	"github.com/Zesadv7/voyacart-agent/api/gen/llm"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/rpc"
)

func (a *app) aiMetrics(r *request) (any, error) {
	if a.agentMetrics == nil {
		return nil, errs.Degraded("agent_runtime_metrics")
	}
	to := time.Now().UTC().Truncate(time.Second)
	from := to.Add(-7 * 24 * time.Hour)
	parse := func(value string) (time.Time, error) {
		if len(value) == len(time.DateOnly) {
			return time.Parse(time.DateOnly, value)
		}
		return time.Parse(time.RFC3339, value)
	}
	var err error
	if raw := r.URL.Query().Get("to"); raw != "" {
		to, err = parse(raw)
		if err != nil {
			return nil, errs.InvalidField("to", "统计结束时间不合法")
		}
		from = to.Add(-7 * 24 * time.Hour)
	}
	if raw := r.URL.Query().Get("from"); raw != "" {
		from, err = parse(raw)
		if err != nil {
			return nil, errs.InvalidField("from", "统计起始时间不合法")
		}
	}
	if !from.Before(to) || to.Sub(from) > 31*24*time.Hour || from.UnixMilli() <= 0 {
		return nil, errs.Invalid("统计区间须大于 0 且不超过 31 天")
	}
	ctx := rpc.WithOperationsKey(r.Context(), a.agentMetricsKey)
	runtime, err := a.agentMetrics.GetRuntimeMetrics(ctx, &agent.MetricsReq{FromMs: from.UnixMilli(), ToMs: to.UnixMilli()})
	if err != nil {
		return nil, err
	}
	meter, err := a.llm.Metering(r.Context(), &llm.MeteringReq{From: from.Format(time.RFC3339Nano), To: to.Format(time.RFC3339Nano)})
	if err != nil {
		return nil, err
	}
	var usage struct {
		Items []struct {
			Date     string `json:"date"`
			Input    int64  `json:"input_tokens"`
			Output   int64  `json:"output_tokens"`
			Cost     int64  `json:"cost_micros"`
			Rejected int64  `json:"rejected"`
			Unknown  int64  `json:"outcome_unknown"`
		} `json:"items"`
	}
	if err := json.Unmarshal([]byte(meter.Json), &usage); err != nil {
		return nil, err
	}
	dayCost := map[string]int64{}
	var tokens, cost, rejected, unknown int64
	for _, call := range usage.Items {
		tokens += call.Input + call.Output
		cost += call.Cost
		rejected += call.Rejected
		unknown += call.Unknown
		dayCost[call.Date] += call.Cost
	}
	ratio := func(n, d int64) float64 {
		if d == 0 {
			return 0
		}
		return float64(n) / float64(d)
	}
	runsByDay := map[string]agent.RunDaily{}
	var runs, terminal, succeeded, duration int64
	for _, v := range runtime.Daily {
		runs += v.Runs
		terminal += v.Terminal
		succeeded += v.Succeeded
		duration += v.DurationMs
		runsByDay[v.Date] = *v
	}
	dates := make([]string, 0, 31)
	for day := from.UTC().Truncate(24 * time.Hour); day.Before(to); day = day.AddDate(0, 0, 1) {
		dates = append(dates, day.Format(time.DateOnly))
	}
	byTool := make([]object, 0, len(runtime.Tools))
	for _, v := range runtime.Tools {
		byTool = append(byTool, object{"tool": v.Tool, "calls": v.Calls, "error_rate": ratio(v.Failures, v.Calls), "p95_ms": v.P95Ms})
	}
	daily := make([]object, 0, len(dates))
	for _, date := range dates {
		row := runsByDay[date]
		daily = append(daily, object{"date": date, "runs": row.Runs, "success_rate": ratio(row.Succeeded, row.Terminal), "cost_cents": (dayCost[date] + 5000) / 10000})
	}
	return object{"runs": runs, "success_rate": ratio(succeeded, terminal), "avg_duration_ms": ratio(duration, terminal),
		"tokens": tokens, "cost_cents": (cost + 5000) / 10000, "degraded_count": rejected, "unmetered_calls": unknown,
		"proposals_created": runtime.ProposalsCreated, "proposal_approval_rate": ratio(runtime.ProposalsConfirmed, runtime.ProposalsDecided),
		"automation_triggers": runtime.AutomationTriggers, "daily": daily, "by_tool": byTool}, nil
}
