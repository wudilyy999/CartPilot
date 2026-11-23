// Package lifecycle 实现 Kubernetes 就绪约束中的探针与优雅停机（docs/platform/01 §7）。
//
// 收到 SIGTERM 后：先把 /readyz 置为失败（摘流）→ 等待 drainDelay 让负载均衡感知 →
// 按注册的逆序停止各组件（停止拉取消息、等待在途请求）→ 退出。总时长不超过 25 秒。
package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"github.com/Zesadv7/voyacart-agent/pkg/observe"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

const ShutdownBudget = 25 * time.Second

// Check 是就绪检查，例如 db.PingContext。
type Check func(context.Context) error

type App struct {
	log        *slog.Logger
	draining   atomic.Bool
	mu         sync.Mutex
	checks     map[string]Check
	stops      []stop
	drainDelay time.Duration
	failWhen   <-chan struct{}
	failCause  error
}

type stop struct {
	name string
	fn   func(context.Context) error
}

func New(log *slog.Logger) *App {
	return &App{log: log, checks: map[string]Check{}, drainDelay: 3 * time.Second}
}

// NewService 开启进程级观测，进程退出时在业务组件之后排空链路。
func NewService(log *slog.Logger, name string) *App {
	a := New(log)
	stop, err := observe.StartTracing(context.Background(), name)
	if err != nil {
		panic(err)
	}
	if stop != nil {
		a.OnStop("tracing", stop)
	}
	return a
}

func (a *App) AddCheck(name string, c Check) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.checks[name] = c
}

// FailWhen 在服务启动前登记不可恢复的依赖失效。信号关闭后立即摘流，Wait 执行原停止流程并返回原因。
func (a *App) FailWhen(name string, signal <-chan struct{}, cause error, check Check) {
	a.failWhen, a.failCause = signal, cause
	a.AddCheck(name, check)
}

// OnStop 注册停止动作；停机时按注册的逆序执行（后启动的先停）。
func (a *App) OnStop(name string, fn func(context.Context) error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.stops = append(a.stops, stop{name, fn})
}

// Healthz 只说明进程存活。
func (a *App) Healthz(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }

// Readyz 在停机中或任一依赖不可用时返回 503，响应体列出失败的依赖。
func (a *App) Readyz(w http.ResponseWriter, r *http.Request) {
	if a.draining.Load() {
		http.Error(w, "draining", http.StatusServiceUnavailable)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Second)
	defer cancel()
	a.mu.Lock()
	checks := make(map[string]Check, len(a.checks))
	for k, v := range a.checks {
		checks[k] = v
	}
	a.mu.Unlock()
	var failed []string
	for name, check := range checks {
		if err := check(ctx); err != nil {
			failed = append(failed, fmt.Sprintf("%s: %v", name, err))
		}
	}
	if len(failed) > 0 {
		http.Error(w, fmt.Sprint(failed), http.StatusServiceUnavailable)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// Probes 返回挂载 /healthz、/readyz 的处理器，供运维端口使用。
func (a *App) Probes() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /metrics", promhttp.Handler())
	mux.HandleFunc("GET /healthz", a.Healthz)
	mux.HandleFunc("GET /readyz", a.Readyz)
	return mux
}

// Wait 等待信号、上下文取消或不可恢复的依赖失效，再执行优雅停机。
func (a *App) Wait(ctx context.Context) error {
	sig, cancel := signal.NotifyContext(ctx, syscall.SIGTERM, os.Interrupt)
	defer cancel()
	select {
	case <-a.failWhen:
		return errors.Join(a.failCause, a.Shutdown())
	case <-sig.Done():
		return a.Shutdown()
	}
}

func (a *App) Shutdown() error {
	a.draining.Store(true)
	a.log.Info("shutdown: 摘除就绪", "drain_delay", a.drainDelay)
	ctx, cancel := context.WithTimeout(context.Background(), ShutdownBudget)
	defer cancel()
	select {
	case <-time.After(a.drainDelay):
	case <-ctx.Done():
	}
	a.mu.Lock()
	stops := append([]stop(nil), a.stops...)
	a.mu.Unlock()
	var errs []error
	for i := len(stops) - 1; i >= 0; i-- {
		s := stops[i]
		start := time.Now()
		if err := s.fn(ctx); err != nil {
			errs = append(errs, fmt.Errorf("停止 %s: %w", s.name, err))
		}
		a.log.Info("shutdown: 已停止", "component", s.name, "took", time.Since(start))
	}
	return errors.Join(errs...)
}
