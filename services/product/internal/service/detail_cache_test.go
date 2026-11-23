package service

import (
	"context"
	"fmt"
	"github.com/redis/go-redis/v9"
	"testing"
	"time"

	product "github.com/Zesadv7/voyacart-agent/api/gen/product"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
)

func TestDetailCacheAcrossInstances(t *testing.T) {
	s := newService(t)
	other := New(s.db, s.rdb, s.prefix, nil)
	ctx := t.Context()
	exec := func(q string) {
		t.Helper()
		if _, err := s.db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	get := func(srv *Service, user int64) *product.ProductDetail {
		t.Helper()
		detail, err := srv.GetProduct(ctx, &product.GetReq{Id: 100, UserId: &user})
		if err != nil {
			t.Fatal(err)
		}
		return detail
	}
	exec("INSERT INTO favorite (user_id,spu_id,price_at_fav_cents,created_at) VALUES (7,100,89900,UTC_TIMESTAMP(3))")
	if !get(s, 7).Favorited || get(other, 8).Favorited {
		t.Fatal("收藏跨用户泄露或丢失")
	}
	var stamp string
	if err := s.db.QueryRowContext(ctx, "SELECT HEX(stamp) FROM product_detail_revision WHERE spu_id=100").Scan(&stamp); err != nil {
		t.Fatal(err)
	}
	key := fmt.Sprintf("%sproduct:detail:v1:100:%s", s.prefix, stamp)
	ttl, err := s.rdb.TTL(ctx, key).Result()
	if err != nil || ttl < 24*time.Minute || ttl > 35*time.Minute {
		t.Fatalf("缓存过期 %v: %v", ttl, err)
	}
	exec("UPDATE sku SET price_cents=80000 WHERE id=1000")
	exec("UPDATE spu_detail SET description='新描述' WHERE spu_id=100")
	for _, srv := range []*Service{s, other} {
		d := get(srv, 0)
		if d.Skus[0].PriceCents != 80000 || d.Description != "新描述" {
			t.Fatal(d)
		}
	}
	exec("UPDATE shop SET status='frozen' WHERE id=10")
	if _, err := other.GetProduct(ctx, &product.GetReq{Id: 100}); !errs.Is(err, errs.NotFound) {
		t.Fatalf("冻结商品: %v", err)
	}
	exec("UPDATE shop SET status='active' WHERE id=10")
	exec("UPDATE spu SET status='off_sale' WHERE id=100")
	if _, err := s.GetProduct(ctx, &product.GetReq{Id: 100}); !errs.Is(err, errs.NotFound) {
		t.Fatalf("下架仍可见: %v", err)
	}
	exec("UPDATE spu SET status='on_sale' WHERE id=100")
	get(other, 0)
	if _, err := s.GetProduct(ctx, &product.GetReq{Id: 999}); !errs.Is(err, errs.NotFound) {
		t.Fatal(err)
	}
	if err := s.RefreshPresence(ctx); err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{999, 1255} {
		missing, err := other.excludedByPresence(ctx, id)
		if err != nil || !missing {
			t.Fatalf("跨实例不存在商品 %d: %v %v", id, missing, err)
		}
	}
	exec("INSERT INTO spu (id,shop_id,category_id,title,created_at,updated_at) SELECT 999,shop_id,category_id,title,UTC_TIMESTAMP(3),UTC_TIMESTAMP(3) FROM spu WHERE id=100")
	for _, srv := range []*Service{s, other} {
		if _, err := srv.GetProduct(ctx, &product.GetReq{Id: 999}); err != nil {
			t.Fatal("新增商品被旧过滤器遮挡", err)
		}
	}
}

func TestDetailCacheReadComparison(t *testing.T) {
	s := newService(t)
	ctx := context.Background()
	for _, tc := range []struct {
		name string
		srv  *Service
	}{{"database", New(s.db, nil, s.prefix, nil)}, {"cache", s}} {
		req := &product.GetReq{Id: 100}
		if _, err := tc.srv.GetProduct(ctx, req); err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		for i := 0; i < 256; i++ {
			if _, err := tc.srv.GetProduct(ctx, req); err != nil {
				t.Fatal(err)
			}
		}
		t.Logf("%s 256 次串行商品详情读取 %s", tc.name, time.Since(start))
	}
}

type slowDetailRedis struct{ redis.Cmdable }

func (r slowDetailRedis) Get(ctx context.Context, key string) *redis.StringCmd {
	<-ctx.Done()
	return redis.NewStringResult("", ctx.Err())
}

func TestSlowAndCorruptDetailCacheUseDatabase(t *testing.T) {
	s := newService(t)
	ctx := t.Context()
	other := New(s.db, slowDetailRedis{s.rdb}, s.prefix, nil)
	deadline, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	if _, err := other.GetProduct(deadline, &product.GetReq{Id: 100}); err != nil {
		t.Fatalf("Redis 读慢应留出回源预算: %v", err)
	}
	var stamp string
	if err := s.db.QueryRowContext(ctx, "SELECT HEX(stamp) FROM product_detail_revision WHERE spu_id=100").Scan(&stamp); err != nil {
		t.Fatal(err)
	}
	key := fmt.Sprintf("%sproduct:detail:v1:100:%s", s.prefix, stamp)
	if err := s.rdb.Set(ctx, key, "{", time.Minute).Err(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetProduct(ctx, &product.GetReq{Id: 100}); err != nil {
		t.Fatal(err)
	}
	data, err := s.rdb.Get(ctx, key).Bytes()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = decodeDetail(data); err != nil {
		t.Fatal("损坏的共享缓存没有修复", err)
	}
}
