package service

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"testing"
	"time"

	logistics "github.com/Zesadv7/voyacart-agent/api/gen/logistics"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/idgen"
	"github.com/Zesadv7/voyacart-agent/pkg/testkit"
	"github.com/Zesadv7/voyacart-agent/services/logistics/mockcarrier"
)

type fixture struct {
	s   *Service
	key ed25519.PrivateKey
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	db := testkit.MySQL(t, "../../migrations")
	ids, err := idgen.New(1)
	if err != nil {
		t.Fatal(err)
	}
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	return &fixture{s: New(db, ids, pub), key: key}
}

func TestShipmentTrackingAndStatus(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	_, err := f.s.CreateShipment(ctx, &logistics.CreateShipmentReq{OrderNo: "O1", Carrier: "sf", WaybillNo: "WB1"})
	if err != nil {
		t.Fatal(err)
	}
	// 同订单重复创建返回原单（幂等）。
	again, err := f.s.CreateShipment(ctx, &logistics.CreateShipmentReq{OrderNo: "O1", Carrier: "sf", WaybillNo: "WB1"})
	if err != nil || again.GetWaybillNo() != "WB1" {
		t.Fatalf("again = %+v, %v", again, err)
	}
	if _, err := f.s.CreateShipment(ctx, &logistics.CreateShipmentReq{OrderNo: "O1", Carrier: "sf", WaybillNo: "WB-other"}); err == nil {
		t.Fatal("同订单不同运单必须冲突")
	} else if e, ok := errs.As(err); !ok || e.Code != "SHIPMENT_ORDER_CONFLICT" {
		t.Fatalf("冲突错误 = %v", err)
	}
	base := time.Now().Add(-time.Hour).UnixMilli()
	events := []*logistics.TrackEventInput{
		{EventTimeMs: base, EventCode: "picked", Description: "已揽收"},
		{EventTimeMs: base + 1000, EventCode: "in_transit", Description: "运输中"},
	}
	if _, err := f.reportEvents(ctx, &logistics.ReportEventsReq{Carrier: "sf", WaybillNo: "WB1", Events: events}); err != nil {
		t.Fatal(err)
	}
	// 重复上报同一轨迹去重。
	if _, err := f.reportEvents(ctx, &logistics.ReportEventsReq{Carrier: "sf", WaybillNo: "WB1", Events: events}); err != nil {
		t.Fatal(err)
	}
	track, err := f.s.GetTracking(ctx, &logistics.ByWaybillReq{Carrier: "sf", WaybillNo: "WB1"})
	if err != nil || len(track.GetEvents()) != 2 {
		t.Fatalf("track = %+v, %v", track, err)
	}
	if track.GetShipment().GetStatus() != "in_transit" {
		t.Fatalf("status = %s, want in_transit", track.GetShipment().GetStatus())
	}
	// 签收推进 delivered。
	if _, err := f.reportEvents(ctx, &logistics.ReportEventsReq{Carrier: "sf", WaybillNo: "WB1", Events: []*logistics.TrackEventInput{
		{EventTimeMs: base + 2000, EventCode: "delivered", Description: "已签收"},
	}}); err != nil {
		t.Fatal(err)
	}
	sh, err := f.s.GetByOrder(ctx, &logistics.ByOrderReq{OrderNo: "O1"})
	if err != nil || sh.GetStatus() != "delivered" || sh.GetDeliveredAtMs() != base+2000 {
		t.Fatalf("shipment = %+v, %v", sh, err)
	}
}

func TestInvalidAndMissing(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if _, err := f.s.CreateShipment(ctx, &logistics.CreateShipmentReq{OrderNo: "O1"}); err == nil {
		t.Fatal("缺字段应报错")
	}
	if _, err := f.s.GetTracking(ctx, &logistics.ByWaybillReq{Carrier: "sf", WaybillNo: "none"}); !errs.Is(err, errs.NotFound) {
		t.Fatal("不存在的运单应报错")
	}
	if _, err := f.s.CreateShipment(ctx, &logistics.CreateShipmentReq{OrderNo: "O2", Carrier: "sf", WaybillNo: "WB2"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.ReportEvents(ctx, &logistics.ReportEventsReq{Carrier: "sf", WaybillNo: "WB2", Events: []*logistics.TrackEventInput{{EventTimeMs: 1}}}); err == nil {
		t.Fatal("空事件码应报错")
	}
}

func (f *fixture) reportEvents(ctx context.Context, req *logistics.ReportEventsReq) (*logistics.Empty, error) {
	if err := signReport(req, f.key, time.Now()); err != nil {
		return nil, err
	}
	return f.s.ReportEvents(ctx, req)
}

func signReport(req *logistics.ReportEventsReq, key ed25519.PrivateKey, at time.Time) error {
	timestamp := at.UnixMilli()
	req.TimestampMs = &timestamp
	message, err := mockcarrier.Message(req)
	if err != nil {
		return err
	}
	signature := hex.EncodeToString(ed25519.Sign(key, message))
	req.Signature = &signature
	return nil
}
