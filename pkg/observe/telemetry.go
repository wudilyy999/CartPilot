package observe

import (
	"context"
	"errors"
	"net/url"
	"os"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

var (
	latency = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Name: "voyacart_operation_seconds", Help: "Time spent handling a registered operation.",
		Buckets: []float64{.001, .005, .01, .025, .05, .1, .25, .5, 1, 2, 5, 10, 30},
	}, []string{"layer", "operation", "result"})
	CacheReads  = promauto.NewCounterVec(prometheus.CounterOpts{Name: "voyacart_cache_reads_total", Help: "Reads by cache and result."}, []string{"cache", "result"})
	DeadLetters = promauto.NewCounterVec(prometheus.CounterOpts{Name: "voyacart_dead_letter_writes_total", Help: "Successful dead letter writes by consumer."}, []string{"group"})
)

// StartTracing 只在配置了收集器时启用网络导出。批量导出的关闭在在途请求排空后执行。
func StartTracing(ctx context.Context, service string) (func(context.Context) error, error) {
	raw := os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT")
	if raw == "" {
		return nil, nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return nil, errors.New("OTEL_EXPORTER_OTLP_ENDPOINT 需要 http(s) 收集器地址")
	}
	exporter, err := otlptracehttp.New(ctx)
	if err != nil {
		return nil, err
	}
	provider := sdktrace.NewTracerProvider(sdktrace.WithBatcher(exporter), sdktrace.WithResource(resource.NewSchemaless(attribute.String("service.name", service))))
	otel.SetTracerProvider(provider)
	return provider.Shutdown, nil
}

func TraceParent(ctx context.Context) string {
	if !trace.SpanContextFromContext(ctx).IsValid() {
		return ""
	}
	carrier := propagation.MapCarrier{}
	propagation.TraceContext{}.Inject(ctx, carrier)
	return carrier.Get("traceparent")
}

func RemoteParent(ctx context.Context, parent string) context.Context {
	if parent == "" {
		return ctx
	}
	return propagation.TraceContext{}.Extract(ctx, propagation.MapCarrier{"traceparent": parent})
}

// operation 只允许路由模板、RPC 方法名或注册的消息主题，不能传商品号、用户输入或完整路径。
func Begin(ctx context.Context, layer, operation string, kind trace.SpanKind) (context.Context, func(string)) {
	started := time.Now()
	ctx, span := otel.Tracer("voyacart").Start(ctx, operation, trace.WithSpanKind(kind))
	return ctx, func(result string) {
		latency.WithLabelValues(layer, operation, result).Observe(time.Since(started).Seconds())
		if result == "error" {
			span.SetStatus(codes.Error, "operation failed")
		}
		span.End()
	}
}
