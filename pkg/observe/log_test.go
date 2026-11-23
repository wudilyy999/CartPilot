package observe

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"testing"
)

func TestLoggerAddsContextFields(t *testing.T) {
	var buf bytes.Buffer
	log := NewLogger(&buf, "order", slog.LevelInfo).With("role", "server")
	ctx := WithUserID(WithRequestID(context.Background(), "req_1"), 42)
	log.InfoContext(ctx, "placed", "trade_no", "T1")

	var line map[string]any
	if err := json.Unmarshal(buf.Bytes(), &line); err != nil {
		t.Fatal(err)
	}
	for k, want := range map[string]any{"service": "order", "role": "server", "request_id": "req_1", "user_id": float64(42), "trade_no": "T1", "msg": "placed"} {
		if line[k] != want {
			t.Errorf("%s = %v, want %v", k, line[k], want)
		}
	}
}
