package auth

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Zesadv7/voyacart-agent/pkg/testkit"
)

func keys(t *testing.T) (priv, pub []byte) {
	t.Helper()
	p, k, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pk, _ := x509.MarshalPKCS8PrivateKey(k)
	pb, _ := x509.MarshalPKIXPublicKey(p)
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pk}), pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pb})
}

func TestTokenSignVerify(t *testing.T) {
	priv, pub := keys(t)
	_, otherPub := keys(t)
	s, err := ParsePrivateKey(priv, "k1")
	if err != nil {
		t.Fatal(err)
	}
	v, err := ParsePublicKeys(Buyer, map[string][]byte{"k1": pub, "k0": otherPub})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := s.Sign(Claims{Side: Buyer, SID: "s1", RegisteredClaims: subject("42")}, 15*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	c, err := v.Verify(raw)
	if err != nil || c.UserID() != 42 || c.SID != "s1" {
		t.Fatalf("verify = %+v, %v", c, err)
	}

	merchant, _ := ParsePublicKeys(Merchant, map[string][]byte{"k1": pub})
	if _, err := merchant.Verify(raw); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("buyer token accepted by merchant: %v", err)
	}
	wrongKey, _ := ParsePublicKeys(Buyer, map[string][]byte{"k1": otherPub})
	if _, err := wrongKey.Verify(raw); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("wrong key accepted: %v", err)
	}
	s.now = func() time.Time { return time.Now().Add(-time.Hour) }
	expired, _ := s.Sign(Claims{Side: Buyer, SID: "s1", RegisteredClaims: subject("42")}, 15*time.Minute)
	if _, err := v.Verify(expired); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("expired accepted: %v", err)
	}
	signature := strings.LastIndexByte(raw, '.') + 1
	tampered := []byte(raw)
	tampered[signature] = 'A'
	if raw[signature] == 'A' {
		tampered[signature] = 'B'
	}
	if _, err := v.Verify(string(tampered)); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("tampered accepted: %v", err)
	}
}

func TestSessionRotationAndReuseDetection(t *testing.T) {
	rdb, prefix := testkit.Redis(t)
	s := NewSessions(rdb, prefix, Buyer)
	ctx := context.Background()
	sid, r1, err := s.Create(ctx, 7, "iPhone", "1.1.1.1")
	if err != nil {
		t.Fatal(err)
	}
	uid, gotSID, r2, err := s.Rotate(ctx, r1)
	if err != nil || uid != 7 || gotSID != sid || r2 == r1 {
		t.Fatalf("rotate = %d %s %v", uid, gotSID, err)
	}
	if _, _, _, err := s.Rotate(ctx, "7."+sid+".forged"); !errors.Is(err, ErrSessionGone) {
		t.Fatalf("forged err = %v", err)
	}
	if alive, _ := s.Alive(ctx, 7, sid); !alive {
		t.Fatal("forged token must not revoke the session")
	}
	if _, _, _, err := s.Rotate(ctx, r1); !errors.Is(err, ErrRefreshReused) {
		t.Fatalf("reuse err = %v", err)
	}
	if alive, _ := s.Alive(ctx, 7, sid); alive {
		t.Fatal("session alive after reuse")
	}
	if _, _, _, err := s.Rotate(ctx, r2); !errors.Is(err, ErrSessionGone) {
		t.Fatalf("latest token after revoke err = %v", err)
	}
	for _, bad := range []string{"", "x", "a.b.c", "0.s.x", "7..x"} {
		if _, _, _, err := s.Rotate(ctx, bad); !errors.Is(err, ErrSessionGone) {
			t.Fatalf("%q err = %v", bad, err)
		}
	}
}

func TestConcurrentRotationOnlyOneWins(t *testing.T) {
	rdb, prefix := testkit.Redis(t)
	s := NewSessions(rdb, prefix, Buyer)
	ctx := context.Background()
	_, r, _ := s.Create(ctx, 8, "web", "")
	var ok, reused atomic.Int32
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			_, _, _, err := s.Rotate(ctx, r)
			switch {
			case err == nil:
				ok.Add(1)
			case errors.Is(err, ErrRefreshReused), errors.Is(err, ErrSessionGone):
				reused.Add(1)
			default:
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if ok.Load() != 1 {
		t.Fatalf("rotations succeeded = %d", ok.Load())
	}
}

func TestSessionLimitListAndRevoke(t *testing.T) {
	rdb, prefix := testkit.Redis(t)
	s := NewSessions(rdb, prefix, Buyer)
	s.Max = 3
	ctx := context.Background()
	base := time.Now()
	var sids []string
	for i := range 4 {
		s.now = func() time.Time { return base.Add(time.Duration(i) * time.Second) }
		sid, _, err := s.Create(ctx, 9, "d", "")
		if err != nil {
			t.Fatal(err)
		}
		sids = append(sids, sid)
	}
	list, err := s.List(ctx, 9)
	if err != nil || len(list) != 3 || list[0].ID != sids[3] || list[2].ID != sids[1] {
		t.Fatalf("list = %+v, %v", list, err)
	}
	if alive, _ := s.Alive(ctx, 9, sids[0]); alive {
		t.Fatal("oldest session not evicted")
	}
	if ok, err := s.Revoke(ctx, 9, sids[1]); !ok || err != nil {
		t.Fatalf("revoke = %v %v", ok, err)
	}
	if ok, _ := s.Revoke(ctx, 9, sids[1]); ok {
		t.Fatal("double revoke reported success")
	}
	if err := s.RevokeAll(ctx, 9, sids[3]); err != nil {
		t.Fatal(err)
	}
	list, _ = s.List(ctx, 9)
	if len(list) != 1 || list[0].ID != sids[3] {
		t.Fatalf("after revoke all = %+v", list)
	}
	other := NewSessions(rdb, prefix, Merchant)
	if l, _ := other.List(ctx, 9); len(l) != 0 {
		t.Fatal("merchant side sees buyer sessions")
	}
}

func TestSessionListSkipsExpiredHash(t *testing.T) {
	rdb, prefix := testkit.Redis(t)
	s := NewSessions(rdb, prefix, Buyer)
	ctx := t.Context()
	expired, _, err := s.Create(ctx, 9, "old", "")
	if err != nil {
		t.Fatal(err)
	}
	live, _, err := s.Create(ctx, 9, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := rdb.PExpire(ctx, s.hash(9, expired), 0).Err(); err != nil {
		t.Fatal(err)
	}
	list, err := s.List(ctx, 9)
	if err != nil || len(list) != 1 || list[0].ID != live {
		t.Fatalf("list = %+v, %v", list, err)
	}
}

func TestSessionListRejectsCorruptFields(t *testing.T) {
	for _, tc := range []struct {
		name, field string
		remove      []string
		value       string
	}{
		{name: "invalid creation", field: "created_at", value: "invalid"},
		{name: "overflow activity", field: "active_at", value: "9223372036854775808"},
		{name: "only refresh remains", field: "device", remove: []string{"device", "ip", "created_at", "active_at"}},
		{name: "missing device", field: "device", remove: []string{"device"}},
		{name: "missing IP", field: "ip", remove: []string{"ip"}},
		{name: "missing creation", field: "created_at", remove: []string{"created_at"}},
		{name: "missing activity", field: "active_at", remove: []string{"active_at"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rdb, prefix := testkit.Redis(t)
			s := NewSessions(rdb, prefix, Buyer)
			ctx := t.Context()
			sid, _, err := s.Create(ctx, 9, "web", "")
			if err != nil {
				t.Fatal(err)
			}
			key := s.hash(9, sid)
			if len(tc.remove) > 0 {
				err = rdb.HDel(ctx, key, tc.remove...).Err()
			} else {
				err = rdb.HSet(ctx, key, tc.field, tc.value).Err()
			}
			if err != nil {
				t.Fatal(err)
			}
			if list, err := s.List(ctx, 9); err == nil || !strings.Contains(err.Error(), tc.field) {
				t.Fatalf("list = %+v, want error naming %s, got %v", list, tc.field, err)
			}
		})
	}
}
