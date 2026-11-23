package llmgateway

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/opsapi"
)

// 只返回计量账本中与该运行关联的行，不读取模型输入输出。
func (g *Gateway) OpsCalls(ctx context.Context, op string, _ int64, raw []byte) (any, error) {
	var q opsapi.AIInput
	if op != "run-calls" && op != "eval-calls" {
		return nil, errs.NotFound
	}
	if err := json.Unmarshal(raw, &q); err != nil || q.ID <= 0 {
		return nil, errs.Invalid("运行编号错误")
	}
	runKey := strconv.FormatInt(q.ID, 10)
	if op == "eval-calls" {
		runKey = "eval:" + runKey
	}
	rows, err := g.DB.QueryContext(ctx, "SELECT call_id,model,status,input_tokens,output_tokens,cost_micros,latency_ms,created_at FROM llm_call WHERE run_id=? ORDER BY created_at,call_id", runKey)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []map[string]any{}
	for rows.Next() {
		var callID, model, status string
		var in, out, cost, latency *int64
		var at time.Time
		if err := rows.Scan(&callID, &model, &status, &in, &out, &cost, &latency, &at); err != nil {
			return nil, err
		}
		row := map[string]any{"kind": "model", "model": model, "status": status, "tokens_in": in, "tokens_out": out, "cost_micros": cost, "latency_ms": latency, "time": at.UTC()}
		if op == "eval-calls" {
			row["case_id"] = strings.TrimPrefix(callID, runKey+":")
		}
		items = append(items, row)
	}
	return map[string]any{"items": items}, rows.Err()
}
