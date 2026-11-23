package main

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/Zesadv7/voyacart-agent/pkg/lifecycle"
	"github.com/Zesadv7/voyacart-agent/pkg/observe"
)

// 在途请求的会话检查与幂等保存都要用 Redis：停机须先停 HTTP（等在途请求结束），Redis 最后关闭。
// lifecycle 固定先等 3 秒摘流，本用例因此耗时约 3 秒。
func TestShutdownStopsHTTPBeforeRedis(t *testing.T) {
	lc := lifecycle.New(observe.NewLogger(io.Discard, "test", slog.LevelError))
	var order []string
	record := func(name string) func(context.Context) error {
		return func(context.Context) error {
			order = append(order, name)
			return nil
		}
	}
	registerStops(lc, record("http"), record("probe"), record("redis"))
	if err := lc.Shutdown(); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(order, ","); got != "http,probe,redis" {
		t.Fatalf("停机顺序 = %s，期望 http,probe,redis", got)
	}
}
