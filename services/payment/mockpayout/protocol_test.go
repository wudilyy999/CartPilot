package mockpayout

import (
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/Zesadv7/voyacart-agent/services/payment/mockchannel"
)

// 已收齐的 POST 可在超时响应和一次签名空查单之后才被渠道受理。
func TestSubmitTimeoutAndDelayedSignedFact(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	order := Order{ID: 17, Shop: 5, Amount: 700, Review: "a4efbb56-7258-4111-9015-3428b6bace38"}
	received := make(chan Order, 1)
	var visible, sign atomic.Bool
	sign.Store(true)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			var submitted Order
			if err := json.NewDecoder(r.Body).Decode(&submitted); err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			received <- submitted
			w.WriteHeader(http.StatusGatewayTimeout)
			return
		}
		body := []byte("null")
		if visible.Load() {
			var err error
			body, err = json.Marshal(Fact{Order: order, Status: "paid", Transaction: transaction(order.ID), FinishedMS: 1000})
			if err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
		}
		if sign.Load() {
			message := mockchannel.ReplyMessage(r.URL.Path, r.Header.Get(mockchannel.NonceHeader), body)
			w.Header().Set(mockchannel.SignatureHeader, hex.EncodeToString(ed25519.Sign(priv, message)))
		}
		if _, err := w.Write(body); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()
	client := Client{Base: server.URL, Public: pub}
	if err := client.Submit(t.Context(), order); err == nil {
		t.Fatal("超时响应应返回待查")
	}
	select {
	case got := <-received:
		if got != order {
			t.Fatalf("通道收到的指令 %+v", got)
		}
	default:
		t.Fatal("请求未送达模拟接收端")
	}
	if fact, err := client.Lookup(t.Context(), order.ID); err != nil || fact != nil {
		t.Fatalf("延迟受理之前应查到签名空流水: %+v / %v", fact, err)
	}
	visible.Store(true)
	sign.Store(false)
	if _, err := client.Lookup(t.Context(), order.ID); err == nil {
		t.Fatal("不能用未签名流水确认结果")
	}
	sign.Store(true)
	if fact, err := client.Lookup(t.Context(), order.ID); err != nil || fact == nil || fact.Order != order || fact.Status != "paid" {
		t.Fatalf("原指令延迟受理后应能查到签名原单: %+v / %v", fact, err)
	}
}
