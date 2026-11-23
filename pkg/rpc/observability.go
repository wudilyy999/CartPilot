package rpc

import (
	"context"

	"github.com/bytedance/gopkg/cloud/metainfo"
	"github.com/cloudwego/kitex/pkg/endpoint"
	"github.com/cloudwego/kitex/pkg/rpcinfo"
	"go.opentelemetry.io/otel/trace"

	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/observe"
)

func instrument(kind trace.SpanKind) endpoint.Middleware {
	return func(next endpoint.Endpoint) endpoint.Endpoint {
		return func(ctx context.Context, req, resp any) error {
			info := rpcinfo.GetRPCInfo(ctx).Invocation()
			if kind == trace.SpanKindServer {
				parent, _ := metainfo.GetValue(ctx, "traceparent")
				ctx = observe.RemoteParent(ctx, parent)
			}
			ctx, finish := observe.Begin(ctx, "rpc_"+kind.String(), info.ServiceName()+"/"+info.MethodName(), kind)
			if kind == trace.SpanKindClient {
				if parent := observe.TraceParent(ctx); parent != "" {
					ctx = metainfo.WithValue(ctx, "traceparent", parent)
				}
			}
			err := next(ctx, req, resp)
			result := "ok"
			if err != nil {
				result = "error"
				if e, ok := errs.As(err); ok && e.Status < 500 {
					result = "rejected"
				}
			}
			finish(result)
			return err
		}
	}
}
