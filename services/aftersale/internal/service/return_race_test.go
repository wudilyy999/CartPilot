package service

import (
	"testing"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/aftersale"
)

// 扫描先看见过期 returning，在写锁处排队。签收事务先提交后，扫描必须复核刚提交的状态。
func TestExpiryScanWaitsForSignedReturn(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	a := f.create(t, typeReturn, 701)
	if _, err := f.s.Approve(ctx, &aftersale.ShopReq{ShopId: shopID, AsNo: a.AsNo, ReturnAddress: ptr("地址")}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.db.Exec("UPDATE aftersale SET deadline_at=UTC_TIMESTAMP(3)-INTERVAL 1 SECOND WHERE as_no=?", a.AsNo); err != nil {
		t.Fatal(err)
	}
	tx, err := f.s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec("UPDATE aftersale SET status='returned',return_carrier='SF',return_waybill_no='SF701234',deadline_at=UTC_TIMESTAMP(3)+INTERVAL 7 DAY WHERE as_no=?", a.AsNo); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec("INSERT INTO return_delivery VALUES (?,'SF','SF701234',UTC_TIMESTAMP(3))", a.AsNo); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := f.s.SweepTimeouts(ctx, 10); done <- err }()
	until := time.Now().Add(8 * time.Second)
	for {
		var waiting bool
		if err := f.s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM performance_schema.data_locks WHERE OBJECT_SCHEMA=DATABASE() AND OBJECT_NAME='aftersale' AND LOCK_STATUS='WAITING')`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		if time.Now().After(until) {
			t.Fatal("过期扫描没有在售后写锁上等待")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if f.status(t, a.AsNo) != stReturned {
		t.Fatal("等待签收事务期间把售后错误关闭")
	}
}
