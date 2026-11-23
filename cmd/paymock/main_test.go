package main

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/payment"
	"github.com/Zesadv7/voyacart-agent/pkg/paymock"
	"github.com/Zesadv7/voyacart-agent/services/payment/mockchannel"
	"github.com/cloudwego/kitex/client/callopt"
)

type channelFixture struct {
	callback *payment.NotifyReq
	reads    int
}

func (fixture *channelFixture) GetPayment(context.Context, *payment.ByNoReq, ...callopt.Option) (*payment.PaymentView, error) {
	fixture.reads++
	return &payment.PaymentView{TradeNo: "T1001", PaymentNo: "P1002", Status: "paying", AmountCents: 1099}, nil
}

func (fixture *channelFixture) Notify(_ context.Context, request *payment.NotifyReq, _ ...callopt.Option) (*payment.NotifyResult_, error) {
	fixture.callback = request
	return &payment.NotifyResult_{Accepted: true}, nil
}

func TestPayPageRequiresConfirmationAndUsesPaymentAmount(t *testing.T) {
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	fixture := &channelFixture{}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	confirmKey := []byte(strings.Repeat("x", 32))
	handler := payHandler(fixture, func(_ context.Context, no string, amount int64) (mockchannel.Fact, error) {
		return mockchannel.Fact{PaymentNo: no, AmountCents: amount, Transaction: "mock-" + no, PaidAtMS: time.Now().Add(-time.Hour).UnixMilli()}, nil
	}, private, confirmKey, log)
	route := "/paymock/pay/P1002"
	deadline := time.Now().Add(time.Minute)
	for _, query := range []string{
		"",
		"?confirm=" + paymock.ConfirmToken(confirmKey, "P0000", "T1001", deadline),
		"?confirm=" + paymock.ConfirmToken(confirmKey, "P1002", "T1001", time.Now().Add(-time.Minute)),
	} {
		req := httptest.NewRequest(http.MethodPost, route+query, nil)
		req.SetPathValue("payment", "P1002")
		resp := httptest.NewRecorder()
		handler.ServeHTTP(resp, req)
		if resp.Code != http.StatusForbidden || fixture.reads != 0 || fixture.callback != nil {
			t.Fatalf("未经授权的请求不得读取支付单或付款: %d", resp.Code)
		}
	}
	token := paymock.ConfirmToken(confirmKey, "P1002", "T1001", deadline)
	request := httptest.NewRequest(http.MethodGet, route+"?confirm="+token, nil)
	request.SetPathValue("payment", "P1002")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK || fixture.callback != nil || !strings.Contains(response.Body.String(), "10.99") {
		t.Fatalf("访问确认页 code=%d, callback=%+v", response.Code, fixture.callback)
	}

	request = httptest.NewRequest(http.MethodPost, route+"?confirm="+token+"&amount_cents=1", nil)
	request.SetPathValue("payment", "P1002")
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusSeeOther || response.Header().Get("Location") != "/pay/result?trade=T1001" {
		t.Fatalf("支付后跳转 code=%d, location=%q", response.Code, response.Header().Get("Location"))
	}
	if fixture.callback.GetAmountCents() != 1099 {
		t.Fatal("模拟通道必须以支付单的金额为准")
	}
	signed := mockchannel.NotifyMessage(fixture.callback)
	payload, err := hex.DecodeString(fixture.callback.GetSignature())
	if err != nil || !ed25519.Verify(public, signed, payload) || fixture.callback.GetPaidAtMs() >= fixture.callback.GetTimestampMs() {
		t.Fatal("回调签名不匹配")
	}
}
