package service

import (
	"reflect"
	"testing"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/settlement"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/testkit"
)

func TestPaymentBillMySQL(t *testing.T) {
	f := newFixture(t)
	payment := testkit.MySQL(t, "../../../payment/migrations")
	f.s.cycleSources = &cycleSchemas{payment: dbName(t, payment)}
	start := time.Date(2026, 1, 2, 0, 0, 0, 0, shanghai)
	for _, row := range []struct {
		no, channel string
		at          time.Time
	}{
		{"ok", "mock", start},
		{"amount", "mock", start.Add(time.Hour)},
		{"short", "mock", start.Add(24*time.Hour - time.Millisecond)},
		{"outside", "mock", start.Add(24 * time.Hour)},
		{"other-channel", "other", start},
	} {
		if _, err := payment.ExecContext(t.Context(), `INSERT INTO payment
(payment_no,trade_no,buyer_id,channel,amount_cents,status,channel_txn_no,paid_at,created_at,updated_at)
VALUES (?, ?, 64, ?, 1000, 'succeeded', ?, ?, ?, ?)`, row.no, row.no, row.channel, "txn-"+row.no, row.at.UTC(), row.at.UTC(), row.at.UTC()); err != nil {
			t.Fatal(err)
		}
	}
	paid(t, f, "ok", 1000)
	paid(t, f, "amount", 999)
	paid(t, f, "short", 1000)
	got, err := f.s.ReconcilePaymentBill(t.Context(), &settlement.PaymentBillReq{
		BusinessDay: "2026-01-02", Channel: "mock", Rows: []*settlement.PaymentBillRow{
			{PaymentNo: "ok", ChannelTxnNo: "txn-ok", AmountCents: 1000},
			{PaymentNo: "long", ChannelTxnNo: "txn-long", AmountCents: 2000},
			{PaymentNo: "amount", ChannelTxnNo: "txn-different", AmountCents: 999},
		},
	})
	if err != nil || got.GetPlatformCount() != 3 || got.GetChannelCount() != 3 {
		t.Fatalf("账单核对：%v, %v", got, err)
	}
	var kinds []string
	for _, row := range got.Differences {
		kinds = append(kinds, row.PaymentNo+"/"+row.Kind)
	}
	want := []string{"amount/amount_mismatch", "amount/channel_txn_mismatch", "amount/ledger_mismatch", "long/channel_only", "short/platform_only"}
	if !reflect.DeepEqual(kinds, want) {
		t.Fatalf("账单差异：%v；预期 %v", kinds, want)
	}
	var count int
	if err := f.s.db.QueryRow("SELECT COUNT(*) FROM journal_entry").Scan(&count); err != nil || count != 3 {
		t.Fatalf("核对只读，分录条数 %d：%v", count, err)
	}
}

func TestPaymentBillRejectsDuplicatesBeforeDB(t *testing.T) {
	service := &Service{}
	row := &settlement.PaymentBillRow{PaymentNo: "payment", ChannelTxnNo: "txn", AmountCents: 100}
	req := &settlement.PaymentBillReq{BusinessDay: "2026-01-02", Channel: "mock", Rows: []*settlement.PaymentBillRow{row, row}}
	if _, err := service.ReconcilePaymentBill(t.Context(), req); !errs.Is(err, errs.Invalid("")) {
		t.Fatalf("重复账单标识：%v", err)
	}
}
