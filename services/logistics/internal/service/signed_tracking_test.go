package service

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/logistics"
	"github.com/Zesadv7/voyacart-agent/api/gen/logistics/logisticsservice"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/rpc"
	"github.com/Zesadv7/voyacart-agent/services/logistics/mockcarrier"
)

func TestSignedCarrierHTTPToOrderTracking(t *testing.T) {
	f := newFixture(t)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := logisticsservice.NewServer(f.s, rpc.ServerOptions(listener)...)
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
	client, err := logisticsservice.NewClient("logistics", rpc.ClientOptions(listener.Addr().String(), 3*time.Second)...)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := client.CreateShipment(ctx, &logistics.CreateShipmentReq{OrderNo: "O-actual", Carrier: "sf", WaybillNo: "WB1"}); err != nil {
		t.Fatal(err)
	}
	at := time.Now().Add(-time.Hour)
	req := &logistics.ReportEventsReq{Carrier: "sf", WaybillNo: "WB1", Events: []*logistics.TrackEventInput{
		{EventTimeMs: at.UnixMilli(), EventCode: "picked", Description: "已揽收"},
		{EventTimeMs: at.UnixMilli() + 1, EventCode: "delivered", Description: "已签收"},
	}}
	if _, err := client.ReportEvents(ctx, req); !errs.Is(err, errs.PermissionDenied) {
		t.Fatalf("缺签名：%v", err)
	}
	if err := signReport(req, f.key, time.Now().Add(-6*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err := client.ReportEvents(ctx, req); !errs.Is(err, errs.PermissionDenied) {
		t.Fatalf("过期签名：%v", err)
	}
	if err := signReport(req, f.key, time.Now()); err != nil {
		t.Fatal(err)
	}
	req.Events[0].Description = "修改签名后的描述"
	if _, err := client.ReportEvents(ctx, req); !errs.Is(err, errs.PermissionDenied) {
		t.Fatalf("篡改轨迹：%v", err)
	}
	req.Events[0].Description = "已揽收"
	key := strings.Repeat("k", 32)
	mock := httptest.NewServer(mockcarrier.TrackingHandler(client, f.key, []byte(key), slog.New(slog.NewTextHandler(io.Discard, nil))))
	defer mock.Close()
	push := func(token string, want int) {
		t.Helper()
		body, err := json.Marshal(map[string]any{"carrier": req.Carrier, "waybill_no": req.WaybillNo, "events": req.Events})
		if err != nil {
			t.Fatal(err)
		}
		call, err := http.NewRequest(http.MethodPost, mock.URL+"/internal/carriermock/tracking", bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		call.Header.Set("Authorization", "Bearer "+token)
		response, err := mock.Client().Do(call)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		if response.StatusCode != want {
			t.Fatalf("发送轨迹返回 HTTP %d，预期 %d", response.StatusCode, want)
		}
	}
	push("wrong", http.StatusUnauthorized)
	push(key, http.StatusNoContent)
	push(key, http.StatusNoContent)
	req.Events[0].Description = "同一事实不同描述"
	push(key, http.StatusConflict)
	sh, err := client.GetByOrder(ctx, &logistics.ByOrderReq{OrderNo: "O-actual"})
	if err != nil || sh.GetStatus() != "delivered" {
		t.Fatalf("订单读回运单：%+v，%v", sh, err)
	}
	tracks, err := client.GetTracking(ctx, &logistics.ByWaybillReq{Carrier: sh.Carrier, WaybillNo: sh.WaybillNo})
	if err != nil || len(tracks.GetEvents()) != 2 || tracks.Events[0].Description != "已揽收" ||
		tracks.Events[1].Description != "已签收" || sh.GetDeliveredAtMs() != req.Events[1].EventTimeMs {
		t.Fatalf("订单读回持久化轨迹：%+v，%v", tracks, err)
	}
	count(t, f.s.db, "SELECT COUNT(*) FROM outbox WHERE tag='delivered'", 1)
}
