package rpc

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/Zesadv7/voyacart-agent/pkg/errs"
)

func TestErrorRoundTrip(t *testing.T) {
	// 超过 2^53 的雪花 ID 按 float64 解码会丢精度：即使有处把数字 ID 写进 details，客户端也要拿到原样的数字文本。
	sent := errs.Business("INVENTORY_INSUFFICIENT", "部分商品库存不足").With("sku_ids", []any{"1", "2"}).With("snowflake_id", int64(1855000000000000123))
	sent.Retryable = true
	server := ServerErrors(func(context.Context, any, any) error { return sent })
	client := ClientErrors(server)
	err := client(context.Background(), nil, nil)
	got, ok := errs.As(err)
	if !ok {
		t.Fatalf("not *errs.Error: %v", err)
	}
	if got.Status != 422 || got.Code != sent.Code || got.Message != sent.Message || !got.Retryable {
		t.Fatalf("got %+v", got)
	}
	if ids, _ := got.Details["sku_ids"].([]any); len(ids) != 2 {
		t.Fatalf("details = %v", got.Details)
	}
	if n, ok := got.Details["snowflake_id"].(json.Number); !ok || n.String() != "1855000000000000123" {
		t.Fatalf("大整数往返后 = %#v", got.Details["snowflake_id"])
	}

	plain := errors.New("db down")
	if err := ClientErrors(ServerErrors(func(context.Context, any, any) error { return plain }))(context.Background(), nil, nil); !errors.Is(err, plain) {
		t.Fatalf("plain error changed: %v", err)
	}
}
