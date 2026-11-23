package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Zesadv7/voyacart-agent/pkg/testkit"
	"github.com/Zesadv7/voyacart-agent/services/payment/mockchannel"
)

func TestChannelLedgerKeepsOriginalChargeAndReversal(t *testing.T) {
	l := ledger{testkit.MySQL(t, "migrations")}
	ctx := context.Background()
	pub, signer, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	apiKey := strings.Repeat("c", 32)
	reversalKey := strings.Repeat("r", 32)
	mux := http.NewServeMux()
	channelRoutes(mux, l, signer, []byte(apiKey), []byte(reversalKey), slog.New(slog.NewTextHandler(io.Discard, nil)))
	call := func(method, path, token string, body []byte, want int) []byte {
		t.Helper()
		req := httptest.NewRequest(method, path, bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set(mockchannel.NonceHeader, "test-nonce")
		out := httptest.NewRecorder()
		mux.ServeHTTP(out, req)
		if out.Code != want {
			t.Fatalf("%s %s: %d, want %d (%s)", method, path, out.Code, want, out.Body)
		}
		if want == http.StatusOK {
			sig, err := hex.DecodeString(out.Header().Get(mockchannel.SignatureHeader))
			if err != nil || !ed25519.Verify(pub, mockchannel.ReplyMessage(path, "test-nonce", out.Body.Bytes()), sig) {
				t.Fatalf("验签失败: %s", path)
			}
		}
		return out.Body.Bytes()
	}
	const query = "/internal/paymock/charges/P100"
	call(http.MethodGet, query, "", nil, http.StatusUnauthorized)
	call(http.MethodGet, query, reversalKey, nil, http.StatusUnauthorized)
	if body := call(http.MethodGet, query, apiKey, nil, http.StatusOK); string(body) != "null" {
		t.Fatalf("未扣款却返回 %s", body)
	}
	charge, err := l.charge(ctx, "P100", 123)
	if err != nil {
		t.Fatal(err)
	}
	again, err := l.charge(ctx, "P100", 999)
	if err != nil || again != charge {
		t.Fatalf("异额重试改写通道原笔 %v, %v", again, err)
	}
	day := mockchannel.Today(time.Now()).AddDate(0, 0, -1)
	if _, err := l.db.Exec(`UPDATE charge SET paid_at=?`, day.UTC()); err != nil {
		t.Fatal(err)
	}
	charge.PaidAtMS = day.UnixMilli()
	bill := "/internal/paymock/bills/" + day.Format(time.DateOnly)
	if body := call(http.MethodGet, bill, apiKey, nil, http.StatusOK); !strings.Contains(string(body), "P100,mock-P100,123,") {
		t.Fatalf("账单缺原始扣款: %s", body)
	}
	call(http.MethodGet, bill, reversalKey, nil, http.StatusUnauthorized)
	const reverse = "/internal/paymock/reversals/P100"
	call(http.MethodPost, reverse, reversalKey, []byte(`{"payment_no":"P100","amount_cents":1,"channel_txn_no":"mock-P100","paid_at_ms":1700000000000}`), http.StatusConflict)
	payload, err := json.Marshal(charge)
	if err != nil {
		t.Fatal(err)
	}
	call(http.MethodPost, reverse, apiKey, payload, http.StatusUnauthorized)
	if current, err := l.get(ctx, charge.PaymentNo); err != nil || current.Reversed {
		t.Fatalf("查询凭据不能冲正: %v, %v", current, err)
	}
	for range 2 {
		var result mockchannel.Fact
		body := call(http.MethodPost, reverse, reversalKey, payload, http.StatusOK)
		if err := json.Unmarshal(body, &result); err != nil || !result.Reversed || result.PaidAtMS != day.UnixMilli() {
			t.Fatalf("冲正结果：%v, %v", result, err)
		}
	}
	if body := call(http.MethodGet, bill, apiKey, nil, http.StatusOK); !strings.Contains(string(body), ",true\n") {
		t.Fatalf("账单缺冲正标记: %s", body)
	}
}
