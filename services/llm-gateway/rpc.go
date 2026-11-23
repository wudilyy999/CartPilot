package llmgateway

import (
	"context"
	"encoding/json"
	"time"

	api "github.com/Zesadv7/voyacart-agent/api/gen/llm"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
)

type RPC struct{ Gateway *Gateway }

func (r *RPC) Status(context.Context, *api.Empty) (*api.StatusResp, error) {
	return &api.StatusResp{Available: r.Gateway.Available()}, nil
}
func (r *RPC) Generate(ctx context.Context, q *api.GenerateReq) (*api.GenerateResp, error) {
	var messages []Message
	var tools []Tool
	if err := json.Unmarshal([]byte(q.MessagesJson), &messages); err != nil {
		return nil, errs.Invalid("messages 不是 JSON")
	}
	if err := json.Unmarshal([]byte(q.ToolsJson), &tools); err != nil {
		return nil, errs.Invalid("tools 不是 JSON")
	}
	chunks := []Chunk{}
	u, err := r.Gateway.Stream(ctx, Request{CallID: q.CallId, RunID: q.RunId, Subject: q.Subject, Scene: q.Scene, Messages: messages, Tools: tools, MaxTokens: int(q.MaxTokens)}, func(c Chunk) error { chunks = append(chunks, c); return nil })
	if err != nil {
		return nil, err
	}
	b, err := json.Marshal(chunks)
	if err != nil {
		return nil, err
	}
	usage, err := json.Marshal(u)
	if err != nil {
		return nil, err
	}
	return &api.GenerateResp{ChunksJson: string(b), UsageJson: string(usage)}, nil
}
func (r *RPC) Routes(ctx context.Context, _ *api.Empty) (*api.JSONResp, error) {
	v, err := r.Gateway.Routes(ctx)
	if err != nil {
		return nil, err
	}
	return jsonResp(map[string]any{"items": v})
}
func (r *RPC) Metering(ctx context.Context, q *api.MeteringReq) (*api.JSONResp, error) {
	from, e1 := time.Parse(time.RFC3339, q.From)
	to, e2 := time.Parse(time.RFC3339, q.To)
	if e1 != nil || e2 != nil {
		return nil, errs.Invalid("from、to 须为 RFC3339 时间")
	}
	v, err := r.Gateway.Metering(ctx, from, to)
	if err != nil {
		return nil, err
	}
	return jsonResp(map[string]any{"items": v})
}
func jsonResp(v any) (*api.JSONResp, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return &api.JSONResp{Json: string(b)}, nil
}
