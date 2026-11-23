package service

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	logistics "github.com/Zesadv7/voyacart-agent/api/gen/logistics"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/testkit"
)

func create(t *testing.T, f *fixture, order, carrier, waybill string) {
	t.Helper()
	if _, err := f.s.CreateShipment(context.Background(), &logistics.CreateShipmentReq{OrderNo: order, Carrier: carrier, WaybillNo: waybill}); err != nil {
		t.Fatal(err)
	}
}

func report(t *testing.T, f *fixture, carrier, waybill string, events ...*logistics.TrackEventInput) {
	t.Helper()
	if _, err := f.reportEvents(context.Background(), &logistics.ReportEventsReq{Carrier: carrier, WaybillNo: waybill, Events: events}); err != nil {
		t.Fatal(err)
	}
}

func tracking(t *testing.T, f *fixture, carrier, waybill string) *logistics.TrackingResp {
	t.Helper()
	r, err := f.s.GetTracking(context.Background(), &logistics.ByWaybillReq{Carrier: carrier, WaybillNo: waybill})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func count(t *testing.T, db *sql.DB, query string, want int) {
	t.Helper()
	var n int
	if err := db.QueryRow(query).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != want {
		t.Fatalf("%s = %d, want %d", query, n, want)
	}
}

func TestCarrierIsolationAndCreationConflict(t *testing.T) {
	f := newFixture(t)
	create(t, f, "O1", "sf", "shared")
	create(t, f, "O2", "yto", "shared")
	at := time.Now().Add(-time.Hour).UnixMilli()
	for _, c := range []string{"sf", "yto"} {
		report(t, f, c, "shared", &logistics.TrackEventInput{EventTimeMs: at, EventCode: "picked", Description: c})
	}
	report(t, f, "sf", "shared", &logistics.TrackEventInput{EventTimeMs: at + 1, EventCode: "delivered"})
	a, b := tracking(t, f, "sf", "shared"), tracking(t, f, "yto", "shared")
	if len(a.Events) != 2 || len(b.Events) != 1 || b.Events[0].Description != "yto" || a.Shipment.Status != "delivered" || b.Shipment.Status != "in_transit" {
		t.Fatalf("隔离失败: %+v / %+v", a, b)
	}
	count(t, f.s.db, "SELECT COUNT(*) FROM outbox", 3)
	if _, err := f.s.CreateShipment(context.Background(), &logistics.CreateShipmentReq{OrderNo: "O3", Carrier: "sf", WaybillNo: "shared"}); err == nil {
		t.Fatal("重复承运商运单未拒绝")
	} else if e, ok := errs.As(err); !ok || e.Code != "WAYBILL_EXISTS" {
		t.Fatal(err)
	}
	if _, err := f.s.CreateShipment(context.Background(), &logistics.CreateShipmentReq{OrderNo: "O1", Carrier: "yto", WaybillNo: "shared"}); err == nil {
		t.Fatal("同订单更换承运商未拒绝")
	}
}

func TestOutOfOrderRecoveryAndTerminalDelivery(t *testing.T) {
	f := newFixture(t)
	create(t, f, "O1", "sf", "WB1")
	base := time.Now().Add(-time.Hour).UnixMilli()
	report(t, f, "sf", "WB1", &logistics.TrackEventInput{EventTimeMs: base + 20, EventCode: "exception"})
	if tracking(t, f, "sf", "WB1").Shipment.Status != "exception" {
		t.Fatal("异常未落库")
	}
	report(t, f, "sf", "WB1", &logistics.TrackEventInput{EventTimeMs: base + 30, EventCode: "out_for_delivery"})
	report(t, f, "sf", "WB1", &logistics.TrackEventInput{EventTimeMs: base + 10, EventCode: "exception"})
	if tracking(t, f, "sf", "WB1").Shipment.Status != "in_transit" {
		t.Fatal("旧异常回退状态")
	}
	// 迟到的签收（早于最后一条轨迹）也转终态，签收时间取轨迹时间。
	report(t, f, "sf", "WB1", &logistics.TrackEventInput{EventTimeMs: base + 60, EventCode: "in_transit"}, &logistics.TrackEventInput{EventTimeMs: base + 40, EventCode: "delivered"})
	if r := tracking(t, f, "sf", "WB1"); r.Shipment.Status != "delivered" || r.Shipment.GetDeliveredAtMs() != base+40 {
		t.Fatalf("迟到签收未转终态: %+v", r.Shipment)
	}
	// 更早的签收轨迹再到达：只修正为最早签收时间；之后的异常与签收都不改终态、不重复发签收事件。
	report(t, f, "sf", "WB1", &logistics.TrackEventInput{EventTimeMs: base + 15, EventCode: "delivered"})
	report(t, f, "sf", "WB1", &logistics.TrackEventInput{EventTimeMs: base + 70, EventCode: "exception"}, &logistics.TrackEventInput{EventTimeMs: base + 80, EventCode: "delivered"})
	r := tracking(t, f, "sf", "WB1")
	if r.Shipment.Status != "delivered" || r.Shipment.GetDeliveredAtMs() != base+15 || len(r.Events) != 8 {
		t.Fatalf("签收终态/最早签收时间失败: %+v", r)
	}
	var watermark time.Time
	if err := f.s.db.QueryRow("SELECT last_event_time FROM shipment WHERE order_no='O1'").Scan(&watermark); err != nil {
		t.Fatal(err)
	}
	if watermark.UnixMilli() != base+80 {
		t.Fatal(watermark)
	}
	count(t, f.s.db, "SELECT COUNT(*) FROM outbox WHERE tag='delivered'", 1)
	count(t, f.s.db, "SELECT COUNT(*) FROM outbox WHERE tag='exception'", 1)
	count(t, f.s.db, fmt.Sprintf(`SELECT COUNT(*) FROM outbox WHERE topic='vc_logistics' AND sharding_key='O1' AND JSON_UNQUOTE(JSON_EXTRACT(payload, '$.data.order_no'))='O1' AND JSON_UNQUOTE(JSON_EXTRACT(payload, '$.data.carrier'))='sf' AND JSON_UNQUOTE(JSON_EXTRACT(payload, '$.data.waybill_no'))='WB1' AND JSON_EXTRACT(payload, '$.data.event_time_ms')=%d AND tag='delivered'`, base+40), 1)
}

func TestReportValidationAndAtomicOutbox(t *testing.T) {
	f := newFixture(t)
	create(t, f, "O1", "sf", "WB1")
	base := time.Now().Add(-time.Hour).UnixMilli()
	for name, ev := range map[string]*logistics.TrackEventInput{
		"nil": nil, "zero": {EventTimeMs: 0, EventCode: "picked"}, "negative": {EventTimeMs: -1, EventCode: "picked"}, "code": {EventTimeMs: base, EventCode: "unknown"},
		"future": {EventTimeMs: time.Now().Add(6 * time.Minute).UnixMilli(), EventCode: "picked"}, "length": {EventTimeMs: base, EventCode: "picked", Description: strings.Repeat("中", 501)},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := f.reportEvents(context.Background(), &logistics.ReportEventsReq{Carrier: "sf", WaybillNo: "WB1", Events: []*logistics.TrackEventInput{{EventTimeMs: base, EventCode: "picked"}, ev}})
			if !errs.Is(err, errs.Invalid("")) {
				t.Fatalf("err = %v", err)
			}
			count(t, f.s.db, "SELECT COUNT(*) FROM tracking_event", 0)
			count(t, f.s.db, "SELECT COUNT(*) FROM outbox", 0)
		})
	}
	if _, err := f.reportEvents(context.Background(), &logistics.ReportEventsReq{Carrier: "sf", WaybillNo: "WB1", Events: make([]*logistics.TrackEventInput, 201)}); !errs.Is(err, errs.Invalid("")) {
		t.Fatal(err)
	}
	if _, err := f.s.db.Exec(`CREATE TRIGGER reject_outbox BEFORE INSERT ON outbox FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='test outbox failure'`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.reportEvents(context.Background(), &logistics.ReportEventsReq{Carrier: "sf", WaybillNo: "WB1", Events: []*logistics.TrackEventInput{{EventTimeMs: base, EventCode: "delivered"}}}); err == nil {
		t.Fatal("outbox 失败被吞")
	}
	count(t, f.s.db, "SELECT COUNT(*) FROM tracking_event", 0)
	if tracking(t, f, "sf", "WB1").Shipment.Status != "created" {
		t.Fatal("失败事务未回滚")
	}
	if _, err := f.s.db.Exec("DROP TRIGGER reject_outbox"); err != nil {
		t.Fatal(err)
	}
	events := make([]*logistics.TrackEventInput, 200)
	for i := range events {
		events[i] = &logistics.TrackEventInput{EventTimeMs: base + int64(i), EventCode: "in_transit"}
	}
	report(t, f, "sf", "WB1", events...)
	report(t, f, "sf", "WB1", &logistics.TrackEventInput{EventTimeMs: time.Now().Add(4 * time.Minute).UnixMilli(), EventCode: "out_for_delivery"})
	count(t, f.s.db, "SELECT COUNT(*) FROM tracking_event", 201)
}

func TestBoundaryValidation(t *testing.T) {
	s := &Service{}
	ctx := context.Background()
	if _, err := s.GetTracking(ctx, &logistics.ByWaybillReq{WaybillNo: "WB"}); !errs.Is(err, errs.Invalid("")) {
		t.Fatal(err)
	}
	if _, err := s.ReportEvents(ctx, &logistics.ReportEventsReq{WaybillNo: "WB"}); !errs.Is(err, errs.Invalid("")) {
		t.Fatal(err)
	}
	if _, err := s.GetByOrder(ctx, &logistics.ByOrderReq{}); !errs.Is(err, errs.Invalid("")) {
		t.Fatal(err)
	}
	if _, err := s.CreateShipment(ctx, &logistics.CreateShipmentReq{OrderNo: "O", Carrier: "sf", WaybillNo: strings.Repeat("单", 65)}); !errs.Is(err, errs.Invalid("")) {
		t.Fatal(err)
	}
}

func TestConcurrentReportsAndCreation(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	var wg sync.WaitGroup
	errors := make(chan error, 64)
	start := make(chan struct{})
	for i := range 16 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			_, err := f.s.CreateShipment(ctx, &logistics.CreateShipmentReq{OrderNo: "O1", Carrier: "sf", WaybillNo: fmt.Sprintf("WB%d", i%2)})
			if e, ok := errs.As(err); err != nil && (!ok || e.Code != "SHIPMENT_ORDER_CONFLICT") {
				errors <- err
			}
		}(i)
	}
	close(start)
	wg.Wait()
	close(errors)
	for err := range errors {
		t.Fatal(err)
	}
	count(t, f.s.db, "SELECT COUNT(*) FROM shipment", 1)
	sh, err := f.s.GetByOrder(ctx, &logistics.ByOrderReq{OrderNo: "O1"})
	if err != nil {
		t.Fatal(err)
	}
	base := time.Now().Add(-time.Hour).UnixMilli()
	errors = make(chan error, 64)
	start = make(chan struct{})
	for i := range 64 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			code := "in_transit"
			if i%32 == 31 {
				code = "delivered"
			}
			_, err := f.reportEvents(ctx, &logistics.ReportEventsReq{Carrier: "sf", WaybillNo: sh.WaybillNo, Events: []*logistics.TrackEventInput{{EventTimeMs: base + int64(i%32), EventCode: code}}})
			if err != nil {
				errors <- err
			}
		}(i)
	}
	close(start)
	wg.Wait()
	close(errors)
	for err := range errors {
		t.Fatal(err)
	}
	r := tracking(t, f, "sf", sh.WaybillNo)
	if r.Shipment.Status != "delivered" || r.Shipment.GetDeliveredAtMs() != base+31 || len(r.Events) != 32 {
		t.Fatalf("并发结果: %+v", r)
	}
	count(t, f.s.db, "SELECT COUNT(*) FROM outbox", 32)
	count(t, f.s.db, "SELECT COUNT(*) FROM outbox WHERE tag='delivered'", 1)
}

func migration(db *sql.DB, file string) error {
	b, err := os.ReadFile("../../migrations/" + file)
	if err != nil {
		return err
	}
	_, err = db.Exec(string(b))
	return err
}

func TestLegacyMigrationRejectsAmbiguousOrOrphanTracking(t *testing.T) {
	for _, ambiguous := range []bool{true, false} {
		t.Run(fmt.Sprint(ambiguous), func(t *testing.T) {
			db := testkit.MySQL(t)
			if err := migration(db, "0001_init.up.sql"); err != nil {
				t.Fatal(err)
			}
			if ambiguous {
				if _, err := db.Exec(`INSERT INTO shipment (id,waybill_no,carrier,order_no,created_at,updated_at) VALUES (1,'same','sf','O1',UTC_TIMESTAMP(3),UTC_TIMESTAMP(3)),(2,'same','yto','O2',UTC_TIMESTAMP(3),UTC_TIMESTAMP(3))`); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := db.Exec(`INSERT INTO tracking_event (id,waybill_no,event_time,event_code,created_at) VALUES (3,'same',UTC_TIMESTAMP(3),'picked',UTC_TIMESTAMP(3))`); err != nil {
				t.Fatal(err)
			}
			if err := migration(db, "0002_shipment_events.up.sql"); err == nil || !strings.Contains(err.Error(), "legacy_tracking_requires_exactly_one_shipment") {
				t.Fatalf("必须说明无法唯一归属: %v", err)
			}
			count(t, db, "SELECT COUNT(*) FROM tracking_event WHERE waybill_no='same'", 1)
			count(t, db, "SELECT COUNT(*) FROM information_schema.columns WHERE table_schema=DATABASE() AND table_name='shipment' AND column_name='last_event_time'", 0)
		})
	}
}

func TestLegacyMigrationAndRollback(t *testing.T) {
	db := testkit.MySQL(t)
	if err := migration(db, "0001_init.up.sql"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO shipment (id,waybill_no,carrier,order_no,status,delivered_at,created_at,updated_at) VALUES (1,'WB','sf','O1','delivered',UTC_TIMESTAMP(3),UTC_TIMESTAMP(3),UTC_TIMESTAMP(3)); INSERT INTO tracking_event (id,waybill_no,event_time,event_code,created_at) VALUES (2,'WB','2026-01-01 00:00:00.123','delivered',UTC_TIMESTAMP(3)),(3,'WB','2026-01-02 00:00:00.123','in_transit',UTC_TIMESTAMP(3))`); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"0002_shipment_events.up.sql", "0003_outbox.up.sql"} {
		if err := migration(db, file); err != nil {
			t.Fatal(err)
		}
	}
	count(t, db, "SELECT COUNT(*) FROM tracking_event WHERE shipment_id=1", 2)
	count(t, db, `SELECT COUNT(*) FROM shipment WHERE last_event_time='2026-01-02 00:00:00.123' AND delivered_at='2026-01-01 00:00:00.123'`, 1)
	for _, file := range []string{"0003_outbox.down.sql", "0002_shipment_events.down.sql", "0002_shipment_events.up.sql", "0003_outbox.up.sql"} {
		if err := migration(db, file); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`INSERT INTO shipment (id,waybill_no,carrier,order_no,created_at,updated_at) VALUES (4,'WB','yto','O2',UTC_TIMESTAMP(3),UTC_TIMESTAMP(3))`); err != nil {
		t.Fatal(err)
	}
	if err := migration(db, "0002_shipment_events.down.sql"); err == nil {
		t.Fatal("不安全回滚必须失败")
	}
	count(t, db, "SELECT COUNT(*) FROM tracking_event WHERE shipment_id=1", 2)
}

// 同一组轨迹无论按什么顺序、分几批到达，最终都是签收终态、签收时间为最早签收、只发一次签收事件。
func TestDeliveryIndependentOfArrivalOrder(t *testing.T) {
	base := time.Now().Add(-time.Hour).UnixMilli()
	ev := func(offset int64, code string) *logistics.TrackEventInput {
		return &logistics.TrackEventInput{EventTimeMs: base + offset, EventCode: code}
	}
	picked, transit, signed, resigned, late := ev(0, "picked"), ev(10, "in_transit"), ev(20, "delivered"), ev(25, "delivered"), ev(30, "in_transit")
	orders := map[string][][]*logistics.TrackEventInput{
		"顺序单批":   {{picked, transit, signed, resigned, late}},
		"签收最后到":  {{picked, transit, late}, {resigned}, {signed}},
		"签收最先到":  {{resigned}, {signed}, {late, transit, picked}},
		"逐条倒序到达": {{late}, {resigned}, {signed}, {transit}, {picked}},
	}
	for name, batches := range orders {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			create(t, f, "O1", "sf", "WB1")
			for _, batch := range batches {
				report(t, f, "sf", "WB1", batch...)
			}
			r := tracking(t, f, "sf", "WB1")
			if r.Shipment.Status != "delivered" || r.Shipment.GetDeliveredAtMs() != base+20 || len(r.Events) != 5 {
				t.Fatalf("结果与到达顺序有关: %+v", r.Shipment)
			}
			count(t, f.s.db, "SELECT COUNT(*) FROM outbox WHERE tag='delivered'", 1)
		})
	}
}

// 0004 修正旧逻辑遗留：有签收轨迹却停在非终态的运单转终态，签收时间取最早签收；无签收轨迹的运单不动。
func TestLateDeliveryMigrationRepairsLegacyRows(t *testing.T) {
	db := testkit.MySQL(t)
	for _, file := range []string{"0001_init.up.sql", "0002_shipment_events.up.sql", "0003_outbox.up.sql"} {
		if err := migration(db, file); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`INSERT INTO shipment (id,waybill_no,carrier,order_no,status,delivered_at,last_event_time,created_at,updated_at) VALUES
(1,'WB1','sf','O1','in_transit',NULL,'2026-01-03 00:00:00.000',UTC_TIMESTAMP(3),UTC_TIMESTAMP(3)),
(2,'WB2','sf','O2','delivered','2026-01-05 00:00:00.000','2026-01-05 00:00:00.000',UTC_TIMESTAMP(3),UTC_TIMESTAMP(3)),
(3,'WB3','sf','O3','in_transit',NULL,'2026-01-01 00:00:00.000',UTC_TIMESTAMP(3),UTC_TIMESTAMP(3));
INSERT INTO tracking_event (id,shipment_id,event_time,event_code,created_at) VALUES
(10,1,'2026-01-02 00:00:00.000','delivered',UTC_TIMESTAMP(3)),(11,1,'2026-01-03 00:00:00.000','in_transit',UTC_TIMESTAMP(3)),(12,1,'2026-01-01 00:00:00.000','delivered',UTC_TIMESTAMP(3)),
(20,2,'2026-01-04 00:00:00.000','delivered',UTC_TIMESTAMP(3)),(21,2,'2026-01-05 00:00:00.000','delivered',UTC_TIMESTAMP(3)),
(30,3,'2026-01-01 00:00:00.000','in_transit',UTC_TIMESTAMP(3))`); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"0004_late_delivery.up.sql", "0004_late_delivery.up.sql"} {
		if err := migration(db, file); err != nil {
			t.Fatal(err)
		}
	}
	count(t, db, `SELECT COUNT(*) FROM shipment WHERE id=1 AND status='delivered' AND delivered_at='2026-01-01 00:00:00.000' AND last_event_time='2026-01-03 00:00:00.000'`, 1)
	count(t, db, `SELECT COUNT(*) FROM shipment WHERE id=2 AND status='delivered' AND delivered_at='2026-01-04 00:00:00.000'`, 1)
	count(t, db, `SELECT COUNT(*) FROM shipment WHERE id=3 AND status='in_transit' AND delivered_at IS NULL`, 1)
	if err := migration(db, "0004_late_delivery.down.sql"); err != nil {
		t.Fatal(err)
	}
	count(t, db, `SELECT COUNT(*) FROM shipment WHERE status='delivered'`, 2)
}
