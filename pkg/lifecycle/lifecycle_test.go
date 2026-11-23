package lifecycle

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func newApp() *App {
	a := New(slog.New(slog.NewTextHandler(io.Discard, nil)))
	a.drainDelay = 0
	return a
}

func status(t *testing.T, h http.Handler, path string) (int, string) {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec.Code, rec.Body.String()
}

func TestReadyzReflectsChecksAndDraining(t *testing.T) {
	a := newApp()
	dbErr := errors.New("down")
	var dbFail bool
	a.AddCheck("mysql", func(context.Context) error {
		if dbFail {
			return dbErr
		}
		return nil
	})
	h := a.Probes()
	if code, _ := status(t, h, "/readyz"); code != 200 {
		t.Fatalf("ready = %d", code)
	}
	dbFail = true
	if code, body := status(t, h, "/readyz"); code != 503 || !strings.Contains(body, "mysql: down") {
		t.Fatalf("ready with failing db = %d %q", code, body)
	}
	dbFail = false
	if err := a.Shutdown(); err != nil {
		t.Fatal(err)
	}
	if code, _ := status(t, h, "/readyz"); code != 503 {
		t.Fatalf("ready while draining = %d", code)
	}
	if code, _ := status(t, h, "/healthz"); code != 200 {
		t.Fatalf("healthz while draining = %d", code)
	}
}

func TestShutdownStopsInReverseOrderAndJoinsErrors(t *testing.T) {
	a := newApp()
	var order []string
	a.OnStop("db", func(context.Context) error { order = append(order, "db"); return nil })
	a.OnStop("consumer", func(context.Context) error { order = append(order, "consumer"); return errors.New("stuck") })
	a.OnStop("http", func(context.Context) error { order = append(order, "http"); return nil })
	err := a.Shutdown()
	if got := strings.Join(order, ","); got != "http,consumer,db" {
		t.Fatalf("order = %s", got)
	}
	if err == nil || !strings.Contains(err.Error(), "consumer: stuck") {
		t.Fatalf("err = %v", err)
	}
}

func TestPermanentDependencyFailureWithdrawsReadinessAndStops(t *testing.T) {
	a := newApp()
	lost := make(chan struct{})
	leaseErr := errors.New("机器号租约丢失")
	stopErr := errors.New("停止失败")
	a.FailWhen("idgen", lost, leaseErr, func(context.Context) error {
		select {
		case <-lost:
			return leaseErr
		default:
			return nil
		}
	})
	a.OnStop("dependencies", func(context.Context) error { return stopErr })
	h := a.Probes()
	if code, _ := status(t, h, "/readyz"); code != 200 {
		t.Fatalf("依赖有效时应就绪，得到 %d", code)
	}
	close(lost)
	if code, body := status(t, h, "/readyz"); code != 503 || !strings.Contains(body, "idgen") {
		t.Fatalf("依赖失效应立即摘流，得到 %d %q", code, body)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	err := a.Wait(ctx)
	if !errors.Is(err, leaseErr) || !errors.Is(err, stopErr) {
		t.Fatalf("应保留失效原因和清理错误：%v", err)
	}
}
