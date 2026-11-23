package outbox

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Zesadv7/voyacart-agent/pkg/idgen"
	"github.com/Zesadv7/voyacart-agent/pkg/mq"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
	"github.com/Zesadv7/voyacart-agent/pkg/testkit"
)

type recorder struct {
	mu   sync.Mutex
	sent []mq.Message
	fail func(mq.Message) error
}

func (r *recorder) Publish(_ context.Context, m mq.Message) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.fail != nil {
		if err := r.fail(m); err != nil {
			return err
		}
	}
	r.sent = append(r.sent, m)
	return nil
}

func setup(t *testing.T) (*sql.DB, *Writer) {
	t.Helper()
	db := testkit.MySQL(t, "testdata")
	ids, err := idgen.New(1)
	if err != nil {
		t.Fatal(err)
	}
	return db, NewWriter(ids, "test")
}

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func add(t *testing.T, db *sql.DB, w *Writer, e Event) int64 {
	t.Helper()
	var id int64
	err := store.Tx(context.Background(), db, func(tx *sql.Tx) error {
		var err error
		id, err = w.Add(context.Background(), tx, e)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestEventRolledBackWithBusinessTransaction(t *testing.T) {
	db, w := setup(t)
	ctx := context.Background()
	boom := errors.New("业务失败")
	err := store.Tx(ctx, db, func(tx *sql.Tx) error {
		if _, err := w.Add(ctx, tx, Event{Topic: "vc_order", Tag: "created", Type: "order.created", Data: map[string]string{"x": "1"}}); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	if pending, _, err := Stats(ctx, db); err != nil || pending != 0 {
		t.Fatalf("pending = %d, %v", pending, err)
	}
}

func TestDispatchDeliversEnvelopeAndDelay(t *testing.T) {
	db, w := setup(t)
	ctx := context.Background()
	at := time.Now().Add(30 * time.Minute).UTC().Truncate(time.Millisecond)
	id := add(t, db, w, Event{Topic: "vc_order_delay", Tag: "close_timeout", Type: "order.close_timeout", DeliverAt: at, Data: map[string]string{"trade_no": "T1"}})

	pub := &recorder{}
	n, err := NewDispatcher(db, pub, quiet()).DispatchOnce(ctx)
	if err != nil || n != 1 {
		t.Fatalf("dispatch = %d, %v", n, err)
	}
	m := pub.sent[0]
	if m.Key != strconv.FormatInt(id, 10) || m.Topic != "vc_order_delay" || m.Tag != "close_timeout" || !m.DeliverAt.Equal(at) {
		t.Fatalf("message = %+v", m)
	}
	var env mq.Envelope
	if err := json.Unmarshal(m.Body, &env); err != nil {
		t.Fatal(err)
	}
	var data map[string]string
	if err := json.Unmarshal(env.Data, &data); err != nil {
		t.Fatal(err)
	}
	if env.EventID != m.Key || env.EventType != "order.close_timeout" || data["trade_no"] != "T1" {
		t.Fatalf("envelope = %+v", env)
	}
	if pending, _, _ := Stats(ctx, db); pending != 0 {
		t.Fatalf("pending after dispatch = %d", pending)
	}
}

func TestRejectsOrderedDelayedEvent(t *testing.T) {
	db, w := setup(t)
	_, err := w.Add(context.Background(), db, Event{Topic: "t", Type: "x", ShardingKey: "k", DeliverAt: time.Now()})
	if err == nil {
		t.Fatal("accepted ordered+delayed event")
	}
}

func TestFailedSendBacksOffAndBlocksSameKeyOnly(t *testing.T) {
	db, w := setup(t)
	ctx := context.Background()
	first := add(t, db, w, Event{Topic: "vc_order", Tag: "created", Type: "order.created", ShardingKey: "T1"})
	add(t, db, w, Event{Topic: "vc_order", Tag: "paid", Type: "order.paid", ShardingKey: "T1"})
	other := add(t, db, w, Event{Topic: "vc_order", Tag: "created", Type: "order.created", ShardingKey: "T2"})

	pub := &recorder{fail: func(m mq.Message) error {
		if m.Key == strconv.FormatInt(first, 10) {
			return errors.New("broker down")
		}
		return nil
	}}
	d := NewDispatcher(db, pub, quiet())
	if _, err := d.DispatchOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if len(pub.sent) != 1 || pub.sent[0].Key != strconv.FormatInt(other, 10) {
		t.Fatalf("sent = %+v; T1/paid must wait for T1/created", pub.sent)
	}
	var attempts int
	var lastErr string
	var retryIn float64
	if err := db.QueryRowContext(ctx, `SELECT attempts, last_error, TIMESTAMPDIFF(MICROSECOND, UTC_TIMESTAMP(3), next_retry_at)/1e6 FROM outbox WHERE id=?`, first).
		Scan(&attempts, &lastErr, &retryIn); err != nil {
		t.Fatal(err)
	}
	if attempts != 1 || lastErr != "broker down" || retryIn < 0.5 || retryIn > 1.5 {
		t.Fatalf("attempts=%d err=%q retryIn=%.2fs", attempts, lastErr, retryIn)
	}

	pub.fail = nil
	if _, err := db.ExecContext(ctx, `UPDATE outbox SET next_retry_at=UTC_TIMESTAMP(3) WHERE id=?`, first); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if _, err := d.DispatchOnce(ctx); err != nil {
			t.Fatal(err)
		}
	}
	var tags []string
	for _, m := range pub.sent[1:] {
		tags = append(tags, m.Tag)
	}
	if len(tags) != 2 || tags[0] != "created" || tags[1] != "paid" {
		t.Fatalf("T1 order = %v", tags)
	}
}

func TestConcurrentDispatchersDeliverEachOnceInKeyOrder(t *testing.T) {
	db, w := setup(t)
	ctx := context.Background()
	const keys, perKey = 20, 10
	for i := range perKey {
		for k := range keys {
			add(t, db, w, Event{Topic: "vc_order", Tag: strconv.Itoa(i), Type: "order.step", ShardingKey: "T" + strconv.Itoa(k)})
		}
	}
	pub := &recorder{}
	var wg sync.WaitGroup
	for range 4 {
		d := NewDispatcher(db, pub, quiet())
		d.Batch = 7
		wg.Go(func() {
			for {
				n, err := d.DispatchOnce(ctx)
				if err != nil {
					t.Error(err)
					return
				}
				if n == 0 {
					if pending, _, _ := Stats(ctx, db); pending == 0 {
						return
					}
				}
			}
		})
	}
	wg.Wait()
	if len(pub.sent) != keys*perKey {
		t.Fatalf("sent %d, want %d", len(pub.sent), keys*perKey)
	}
	seen := map[string]bool{}
	next := map[string]int{}
	for _, m := range pub.sent {
		if seen[m.Key] {
			t.Fatalf("duplicate %s", m.Key)
		}
		seen[m.Key] = true
		if m.Tag != strconv.Itoa(next[m.Group]) {
			t.Fatalf("group %s got step %s, want %d", m.Group, m.Tag, next[m.Group])
		}
		next[m.Group]++
	}
}

func TestConsumeIsIdempotentAndRollsBackOnError(t *testing.T) {
	db, _ := setup(t)
	ctx := context.Background()
	if _, err := db.ExecContext(ctx, `CREATE TABLE counter (id INT PRIMARY KEY, n INT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO counter VALUES (1, 0)`); err != nil {
		t.Fatal(err)
	}
	inc := func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE counter SET n=n+1 WHERE id=1`)
		return err
	}
	boom := errors.New("fail")
	if _, err := Consume(ctx, db, "inventory", "e1", func(tx *sql.Tx) error { _ = inc(tx); return boom }); !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	for i, wantDup := range []bool{false, true, true} {
		dup, err := Consume(ctx, db, "inventory", "e1", inc)
		if err != nil || dup != wantDup {
			t.Fatalf("attempt %d dup=%v err=%v", i, dup, err)
		}
	}
	if dup, err := Consume(ctx, db, "notify", "e1", inc); err != nil || dup {
		t.Fatalf("other group dup=%v err=%v", dup, err)
	}
	var n int
	if err := db.QueryRowContext(ctx, `SELECT n FROM counter`).Scan(&n); err != nil || n != 2 {
		t.Fatalf("n = %d, %v", n, err)
	}
}

func TestPurgeKeepsRecentAndPending(t *testing.T) {
	db, w := setup(t)
	ctx := context.Background()
	old := add(t, db, w, Event{Topic: "t", Tag: "a", Type: "a"})
	recent := add(t, db, w, Event{Topic: "t", Tag: "b", Type: "b"})
	add(t, db, w, Event{Topic: "t", Tag: "c", Type: "c"})
	if _, err := db.ExecContext(ctx, `UPDATE outbox SET status=1, delivered_at=UTC_TIMESTAMP(3) - INTERVAL 4 DAY WHERE id=?`, old); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE outbox SET status=1, delivered_at=UTC_TIMESTAMP(3) WHERE id=?`, recent); err != nil {
		t.Fatal(err)
	}
	n, err := Purge(ctx, db, 72*time.Hour, 1)
	if err != nil || n != 1 {
		t.Fatalf("purged %d, %v", n, err)
	}
	var left int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM outbox`).Scan(&left); err != nil || left != 2 {
		t.Fatalf("left %d, %v", left, err)
	}
}

func TestCrashedClaimIsReclaimedAfterLease(t *testing.T) {
	db, w := setup(t)
	ctx := context.Background()
	add(t, db, w, Event{Topic: "vc_order", Tag: "created", Type: "order.created", ShardingKey: "T1"})
	crashed := NewDispatcher(db, &recorder{}, quiet())
	crashed.Lease = 2 * time.Second
	// 模拟认领后进程崩溃：只认领、不发送也不回写。
	if rows, err := crashed.claim(ctx); err != nil || len(rows) != 1 {
		t.Fatalf("claim %d, %v", len(rows), err)
	}
	pub := &recorder{}
	d := NewDispatcher(db, pub, quiet())
	if n, err := d.DispatchOnce(ctx); err != nil || n != 0 {
		t.Fatalf("租约内被重复认领: %d, %v", n, err)
	}
	time.Sleep(crashed.Lease + 200*time.Millisecond)
	if n, err := d.DispatchOnce(ctx); err != nil || n != 1 {
		t.Fatalf("租约到期后未重新认领: %d, %v", n, err)
	}
	if len(pub.sent) != 1 || pub.sent[0].Tag != "created" {
		t.Fatalf("sent = %v", pub.sent)
	}
}

func TestConcurrentConsumeAppliesOnce(t *testing.T) {
	db, _ := setup(t)
	ctx := context.Background()
	if _, err := db.ExecContext(ctx, `CREATE TABLE counter (id INT PRIMARY KEY, n INT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO counter VALUES (1, 0)`); err != nil {
		t.Fatal(err)
	}
	const workers = 8
	var wg sync.WaitGroup
	var mu sync.Mutex
	applied := 0
	for range workers {
		wg.Go(func() {
			dup, err := Consume(ctx, db, "inventory", "same-event", func(tx *sql.Tx) error {
				_, err := tx.ExecContext(ctx, `UPDATE counter SET n=n+1 WHERE id=1`)
				return err
			})
			if err != nil {
				t.Error(err)
				return
			}
			if !dup {
				mu.Lock()
				applied++
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	var n int
	if err := db.QueryRowContext(ctx, `SELECT n FROM counter`).Scan(&n); err != nil || n != 1 || applied != 1 {
		t.Fatalf("n=%d applied=%d err=%v", n, applied, err)
	}
}

func TestExpiredClaimCannotOverwriteNewLease(t *testing.T) {
	db, w := setup(t)
	ctx := t.Context()
	id := add(t, db, w, Event{Topic: "vc_order", Tag: "created", Type: "order.created"})
	d := NewDispatcher(db, &recorder{}, quiet())
	old, err := d.claim(ctx)
	if err != nil || len(old) != 1 {
		t.Fatalf("first claim: %v %v", old, err)
	}
	if _, err := db.ExecContext(ctx, "UPDATE outbox SET next_retry_at=UTC_TIMESTAMP(3)-INTERVAL 1 SECOND WHERE id=?", id); err != nil {
		t.Fatal(err)
	}
	d.Lease += time.Second
	current, err := d.claim(ctx)
	if err != nil || len(current) != 1 {
		t.Fatalf("second claim: %v %v", current, err)
	}
	if err := d.fail(ctx, old[0], errors.New("stale publish result")); err != nil {
		t.Fatal(err)
	}
	var attempts int
	var until time.Time
	if err := db.QueryRowContext(ctx, "SELECT attempts,next_retry_at FROM outbox WHERE id=?", id).Scan(&attempts, &until); err != nil {
		t.Fatal(err)
	}
	if attempts != 0 || !until.Equal(current[0].leaseUntil) {
		t.Fatalf("旧认领覆盖新租期: attempts=%d next=%v", attempts, until)
	}
}

type jsonColumn struct {
	store.Querier
	payload string
}

func (q *jsonColumn) ExecContext(_ context.Context, _ string, args ...any) (sql.Result, error) {
	text, ok := args[4].(string)
	if !ok {
		return nil, errors.New("MySQL 参数插值会为字节数组添加二进制字符集，JSON 列要求文本")
	}
	q.payload = text
	return nil, nil
}
func TestEventEnvelopeUsesTextParameter(t *testing.T) {
	ids, err := idgen.New(1)
	if err != nil {
		t.Fatal(err)
	}
	sink := &jsonColumn{}
	_, err = NewWriter(ids, "order").Add(t.Context(), sink, Event{Topic: "vc_order", Type: "order.created", Tag: "created", Data: map[string]string{"title": "商品🧳"}})
	if err != nil {
		t.Fatal(err)
	}
	var e mq.Envelope
	if err := json.Unmarshal([]byte(sink.payload), &e); err != nil || e.EventType != "order.created" || string(e.Data) != `{"title":"商品🧳"}` {
		t.Fatalf("消息内容 %s, %v", sink.payload, err)
	}
}

func TestFailedSendStoresUTF8Within512Bytes(t *testing.T) {
	db, w := setup(t)
	ctx := t.Context()
	prefix := strings.Repeat("a", 509)
	for _, tc := range []struct{ name, message, want string }{
		{"exact boundary", prefix + "错", prefix + "错"},
		{"whole character at limit", prefix + "错!", prefix + "错"},
		{"partial character", prefix + "🧳", prefix},
		{"ASCII overflow", strings.Repeat("a", 513), strings.Repeat("a", 512)},
		{"invalid bytes", "x\xffy", "xy"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id := add(t, db, w, Event{Topic: "t", Type: "x"})
			pub := &recorder{fail: func(mq.Message) error { return errors.New(tc.message) }}
			d := NewDispatcher(db, pub, quiet())
			d.backoff = func(int) time.Duration { return time.Hour }
			if n, err := d.DispatchOnce(ctx); err != nil || n != 1 {
				t.Fatalf("dispatch = %d, %v", n, err)
			}
			var attempts int
			var msg string
			if err := db.QueryRowContext(ctx, "SELECT attempts, last_error FROM outbox WHERE id=?", id).Scan(&attempts, &msg); err != nil {
				t.Fatal(err)
			}
			if attempts != 1 || msg != tc.want {
				t.Fatalf("attempts=%d last_error=%q, want 1 and %q", attempts, msg, tc.want)
			}
		})
	}
}
