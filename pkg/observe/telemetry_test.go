package observe

import (
	"context"
	"go.opentelemetry.io/otel/trace"
	"testing"
)

func TestMessageParentRoundTrip(t *testing.T) {
	sc := trace.NewSpanContext(trace.SpanContextConfig{TraceID: trace.TraceID{1}, SpanID: trace.SpanID{2}, TraceFlags: trace.FlagsSampled})
	ctx := trace.ContextWithSpanContext(context.Background(), sc)
	got := trace.SpanContextFromContext(RemoteParent(context.Background(), TraceParent(ctx)))
	if !got.IsRemote() || got.TraceID() != sc.TraceID() || got.SpanID() != sc.SpanID() || !got.IsSampled() {
		t.Fatal(got)
	}
	if TraceParent(context.Background()) != "" {
		t.Fatal("无父链路不应写消息头")
	}
}
func TestTracingConfig(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	if stop, err := StartTracing(t.Context(), "test"); err != nil || stop != nil {
		t.Fatal("未配置收集器不应导出")
	}
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "bad-endpoint")
	if _, err := StartTracing(t.Context(), "test"); err == nil {
		t.Fatal("错误配置应在启动时报错")
	}
}
