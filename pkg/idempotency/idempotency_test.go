package idempotency

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Zesadv7/voyacart-agent/pkg/testkit"
)

func TestLifecycle(t *testing.T) {
	rdb, prefix := testkit.Redis(t)
	s := New(rdb, prefix)
	ctx := context.Background()
	fp := Fingerprint("POST", "/orders", []byte(`{"a":1}`))

	token, r, err := s.Begin(ctx, "u1", "k1", fp)
	if token == "" || r != nil || err != nil {
		t.Fatalf("first begin = %q %v %v", token, r, err)
	}
	if _, _, err := s.Begin(ctx, "u1", "k1", fp); !errors.Is(err, ErrInFlight) {
		t.Fatalf("second begin err = %v", err)
	}
	other := Fingerprint("POST", "/orders", []byte(`{"a":2}`))
	if _, _, err := s.Begin(ctx, "u1", "k1", other); !errors.Is(err, ErrReused) {
		t.Fatalf("different body err = %v", err)
	}
	if tok, r, err := s.Begin(ctx, "u2", "k1", fp); tok == "" || r != nil || err != nil {
		t.Fatalf("other subject must be independent: %v, %v", r, err)
	}

	body := "{\"trade_no\":\"T1\"}\n"
	if ok, err := s.Complete(ctx, "u1", "k1", fp, token, Response{Status: 201, Body: []byte(body)}); !ok || err != nil {
		t.Fatalf("complete = %v, %v", ok, err)
	}
	_, r, err = s.Begin(ctx, "u1", "k1", fp)
	if err != nil || r == nil || r.Status != 201 || string(r.Body) != body {
		t.Fatalf("replay = %+v, %v", r, err)
	}
	if ttl := rdb.TTL(ctx, prefix+"idem:u1:k1").Val(); ttl < 23*time.Hour {
		t.Fatalf("done ttl = %v", ttl)
	}
	if _, _, err := s.Begin(ctx, "u1", "k1", other); !errors.Is(err, ErrReused) {
		t.Fatalf("reuse after done err = %v", err)
	}
}

func TestFingerprintNormalizesJSON(t *testing.T) {
	a := Fingerprint("POST", "/x", []byte(`{"b": 2, "a": [1, {"d":1,"c":2}]}`))
	b := Fingerprint("POST", "/x", []byte("{\"a\":[1,{\"c\":2,\"d\":1}],\"b\":2}\n"))
	if a != b {
		t.Fatal("equivalent JSON produced different fingerprints")
	}
	if a == Fingerprint("POST", "/x", []byte(`{"a":[1,{"c":2,"d":1}],"b":3}`)) {
		t.Fatal("different JSON produced same fingerprint")
	}
	if Fingerprint("POST", "/x", []byte(`{"n":10000000000000001}`)) == Fingerprint("POST", "/x", []byte(`{"n":10000000000000000}`)) {
		t.Fatal("large numbers lost precision")
	}
}

// 处理中记录过期后被同指纹的重试重新占用：旧请求晚到的 Complete / Abandon 不能影响新请求。
func TestStaleHolderCannotTouchNewHolder(t *testing.T) {
	rdb, prefix := testkit.Redis(t)
	s := New(rdb, prefix)
	s.InFlightTTL = 100 * time.Millisecond
	ctx := context.Background()
	fp := Fingerprint("POST", "/pay", nil)
	old, _, err := s.Begin(ctx, "u", "k", fp)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(150 * time.Millisecond)
	fresh, _, err := s.Begin(ctx, "u", "k", fp)
	if err != nil || fresh == "" || fresh == old {
		t.Fatalf("re-begin after expiry = %q, %v", fresh, err)
	}
	if ok, err := s.Complete(ctx, "u", "k", fp, old, Response{Status: 200}); ok || err != nil {
		t.Fatalf("stale complete = %v, %v", ok, err)
	}
	if err := s.Abandon(ctx, "u", "k", fp, old); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Begin(ctx, "u", "k", fp); !errors.Is(err, ErrInFlight) {
		t.Fatalf("new holder lost its record: %v", err)
	}
	if err := s.Abandon(ctx, "u", "k", fp, fresh); err != nil {
		t.Fatal(err)
	}
	if tok, r, err := s.Begin(ctx, "u", "k", fp); tok == "" || r != nil || err != nil {
		t.Fatalf("retry after abandon = %v, %v", r, err)
	}
}

func TestConcurrentBeginAdmitsExactlyOne(t *testing.T) {
	rdb, prefix := testkit.Redis(t)
	s := New(rdb, prefix)
	ctx := context.Background()
	fp := Fingerprint("POST", "/orders", []byte("x"))
	var admitted, inflight atomic.Int32
	var wg sync.WaitGroup
	for range 50 {
		wg.Go(func() {
			tok, r, err := s.Begin(ctx, "u", "same", fp)
			switch {
			case err == nil && r == nil && tok != "":
				admitted.Add(1)
			case errors.Is(err, ErrInFlight):
				inflight.Add(1)
			default:
				t.Errorf("unexpected %v %v", r, err)
			}
		})
	}
	wg.Wait()
	if admitted.Load() != 1 || inflight.Load() != 49 {
		t.Fatalf("admitted=%d inflight=%d", admitted.Load(), inflight.Load())
	}
}

// 已提交：同键重试拿到原令牌与 Commit 的数据（不再执行写入），重新生成响应后以原令牌 Complete；
// 不同请求复用键仍是 ErrReused，Abandon 删不掉已提交记录，其他令牌不能改写它。
func TestCommittedReplay(t *testing.T) {
	rdb, prefix := testkit.Redis(t)
	s := New(rdb, prefix)
	ctx := context.Background()
	fp := Fingerprint("PATCH", "/cart/items/9", []byte(`{"sku_id":"10"}`))
	token, _, err := s.Begin(ctx, "u", "k", fp)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := s.Commit(ctx, "u", "k", fp, token, []byte("已更换规格")); !ok || err != nil {
		t.Fatalf("commit = %v, %v", ok, err)
	}
	if ttl := rdb.TTL(ctx, prefix+"idem:u:k").Val(); ttl < 23*time.Hour {
		t.Fatalf("committed ttl = %v", ttl)
	}
	if _, _, err := s.Begin(ctx, "u", "k", Fingerprint("PATCH", "/cart/items/9", []byte(`{"sku_id":"11"}`))); !errors.Is(err, ErrReused) {
		t.Fatalf("different body err = %v", err)
	}
	if err := s.Abandon(ctx, "u", "k", fp, token); err != nil {
		t.Fatal(err)
	}
	replay, r, err := s.Begin(ctx, "u", "k", fp)
	if err != nil || replay != token || r == nil || !r.Committed || string(r.Body) != "已更换规格" {
		t.Fatalf("replay = %q %+v %v", replay, r, err)
	}
	// 重放仍没生成响应时再次 Commit（续期），其他令牌不能改写。
	if ok, err := s.Commit(ctx, "u", "k", fp, replay, []byte("已更换规格")); !ok || err != nil {
		t.Fatalf("re-commit = %v, %v", ok, err)
	}
	if ok, err := s.Complete(ctx, "u", "k", fp, "other", Response{Status: 200}); ok || err != nil {
		t.Fatalf("foreign complete = %v, %v", ok, err)
	}
	if ok, err := s.Complete(ctx, "u", "k", fp, replay, Response{Status: 200, Body: []byte(`{"notice":"已更换规格"}`)}); !ok || err != nil {
		t.Fatalf("complete after replay = %v, %v", ok, err)
	}
	if tok, r, err := s.Begin(ctx, "u", "k", fp); tok != "" || err != nil || r == nil || r.Committed || r.Status != 200 || string(r.Body) != `{"notice":"已更换规格"}` {
		t.Fatalf("done replay = %q %+v %v", tok, r, err)
	}
}
