package gatewayobserve

import (
	"context"
	"github.com/Zesadv7/voyacart-agent/pkg/observe"
	"github.com/cloudwego/hertz/pkg/app"
	"go.opentelemetry.io/otel/trace"
)

// HertzRequest 在公网入口创建链路，以匹配的路由模板记录耗时。
func HertzRequest(ctx context.Context, c *app.RequestContext) {
	route := c.FullPath()
	if route == "" {
		route = "unmatched"
	}
	ctx, finish := observe.Begin(ctx, "http", route, trace.SpanKindServer)
	c.Next(ctx)
	finish(HTTPResult(c.Response.StatusCode()))
}

func InternalRequest(ctx context.Context, c *app.RequestContext) {
	HertzRequest(observe.RemoteParent(ctx, string(c.Request.Header.Peek("traceparent"))), c)
}

func HTTPResult(status int) string {
	if status >= 500 {
		return "error"
	}
	if status >= 400 {
		return "rejected"
	}
	return "ok"
}
