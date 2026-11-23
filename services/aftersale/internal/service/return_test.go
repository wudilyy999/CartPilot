package service

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"github.com/Zesadv7/voyacart-agent/api/gen/aftersale"
	"github.com/Zesadv7/voyacart-agent/api/gen/aftersale/aftersaleservice"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/rpc"
	"github.com/Zesadv7/voyacart-agent/services/logistics/mockcarrier"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func deliverForTest(t *testing.T, f *fixture, no, carrier, waybill string, at time.Time) error {
	t.Helper()
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	f.s.CarrierKey = pub
	req := &aftersale.ReturnDeliveryReq{AsNo: no, Carrier: carrier, WaybillNo: waybill, DeliveredAtMs: at.UnixMilli(), TimestampMs: time.Now().UnixMilli()}
	msg, err := mockcarrier.ReturnMessage(req)
	if err != nil {
		t.Fatal(err)
	}
	req.Signature = hex.EncodeToString(ed25519.Sign(key, msg))
	_, err = f.s.RecordReturnDelivery(context.Background(), req)
	return err
}

func TestSignedReturnDelivery(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	f.s.CarrierKey = pub
	listen, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := aftersaleservice.NewServer(f.s, rpc.ServerOptions(listen)...)
	done := make(chan error, 1)
	go func() { done <- server.Run() }()
	t.Cleanup(func() {
		if err := server.Stop(); err != nil {
			t.Error(err)
		}
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	client, err := aftersaleservice.NewClient("aftersale", rpc.ClientOptions(listen.Addr().String(), 3*time.Second)...)
	if err != nil {
		t.Fatal(err)
	}
	h := mockcarrier.ReturnHandler(client, key, []byte("test-token"), slog.Default())
	for i, first := range []bool{false, true} {
		a := f.create(t, typeReturn, int64(i+1))
		_, err := f.s.Approve(ctx, &aftersale.ShopReq{AsNo: a.AsNo, ShopId: shopID, ReturnAddress: ptr("地址")})
		if err != nil {
			t.Fatal(err)
		}
		waybill := []string{"SF12345678", "SF87654321"}[i]
		ship := &aftersale.ReturnShipmentReq{AsNo: a.AsNo, BuyerId: buyerID, Carrier: "SF", WaybillNo: waybill}
		at := time.Now().UTC().Truncate(time.Millisecond)
		push := func(token string, at time.Time, want int) {
			t.Helper()
			body, err := json.Marshal(map[string]any{"as_no": a.AsNo, "carrier": "SF", "waybill_no": waybill, "delivered_at_ms": at.UnixMilli()})
			if err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequest("POST", "/internal/carriermock/return-delivery", bytes.NewReader(body))
			req.Header.Set("Authorization", "Bearer "+token)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			if w.Code != want {
				t.Fatalf("HTTP %d: %s", w.Code, w.Body.String())
			}
		}
		push("bad", at, http.StatusUnauthorized)
		if first {
			if _, err := f.s.db.Exec("UPDATE aftersale SET deadline_at=UTC_TIMESTAMP(3)-INTERVAL 1 SECOND WHERE as_no=?", a.AsNo); err != nil {
				t.Fatal(err)
			}
			push("test-token", at.Add(time.Second), 204)
			if n, err := f.s.SweepTimeouts(ctx, 20); err != nil || n != 0 || f.status(t, a.AsNo) != stReturned {
				t.Fatalf("签收后仍按未寄回关闭 %d %v", n, err)
			}
		}
		submitted, err := f.s.SubmitReturn(ctx, ship)
		if err != nil {
			t.Fatal(err)
		}
		if !first && submitted.DeadlineAtMs != 0 {
			t.Fatalf("填写运单即启动计时 %d", submitted.DeadlineAtMs)
		}
		if n, err := f.s.SweepTimeouts(ctx, 20); err != nil || n != 0 {
			t.Fatalf("提前自动确认 %d %v", n, err)
		}
		push("test-token", at, 204)
		push("test-token", at, 204)
		push("test-token", at.Add(time.Minute), 204)
		row, err := f.s.GetForBuyer(ctx, &aftersale.BuyerReq{AsNo: a.AsNo, BuyerId: buyerID})
		if err != nil || row.DeadlineAtMs != at.Add(returnWindow).UnixMilli() {
			t.Fatalf("签收校正后期限 %v %v", row, err)
		}
		req := &aftersale.ReturnDeliveryReq{AsNo: a.AsNo, Carrier: "SF", WaybillNo: waybill, DeliveredAtMs: at.UnixMilli(), TimestampMs: time.Now().UnixMilli()}
		msg, err := mockcarrier.ReturnMessage(req)
		if err != nil {
			t.Fatal(err)
		}
		req.Signature = hex.EncodeToString(ed25519.Sign(key, msg))
		req.WaybillNo = "SF99999999"
		if _, err := client.RecordReturnDelivery(ctx, req); !errs.Is(err, errs.PermissionDenied) {
			t.Fatalf("篡改运单 %v", err)
		}
		req.TimestampMs = time.Now().Add(-6 * time.Minute).UnixMilli()
		msg, err = mockcarrier.ReturnMessage(req)
		if err != nil {
			t.Fatal(err)
		}
		req.Signature = hex.EncodeToString(ed25519.Sign(key, msg))
		if _, err := client.RecordReturnDelivery(ctx, req); !errs.Is(err, errs.PermissionDenied) {
			t.Fatalf("过期签名 %v", err)
		}
		ship.WaybillNo = req.WaybillNo
		if _, err := f.s.SubmitReturn(ctx, ship); !errs.Is(err, errs.IdempotencyReused) {
			t.Fatalf("重复绑定不同运单 %v", err)
		}
	}
}
