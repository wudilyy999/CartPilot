package main

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/common/ut"
	"github.com/redis/go-redis/v9"
	"github.com/testcontainers/testcontainers-go"
	tcredis "github.com/testcontainers/testcontainers-go/modules/redis"

	"github.com/Zesadv7/voyacart-agent/pkg/observe"
)

// 部署形态是 Redis Cluster（docs/platform/11）：同一事务里的多个键必须落在同一槽位，否则 go-redis 返回 CROSSSLOT。
// 起一个单节点集群（全部槽位归它）跑收藏的增、查、删。
func TestFavoritesOnRedisCluster(t *testing.T) {
	if testing.Short() {
		t.Skip("需要 Docker，-short 下跳过")
	}
	ctx := context.Background()
	ctr, err := tcredis.Run(ctx, "redis:8.2-alpine", testcontainers.WithCmdArgs("--cluster-enabled", "yes"))
	testcontainers.CleanupContainer(t, ctr)
	if err != nil {
		t.Fatal(err)
	}
	addr, err := ctr.Endpoint(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	admin := redis.NewClient(&redis.Options{Addr: addr})
	defer admin.Close()
	if err := admin.Do(ctx, "CLUSTER", "ADDSLOTSRANGE", 0, 16383).Err(); err != nil {
		t.Fatal(err)
	}
	for i := 0; !strings.Contains(admin.ClusterInfo(ctx).Val(), "cluster_state:ok"); i++ {
		if i == 100 {
			t.Fatal("集群 5 秒内未就绪")
		}
		time.Sleep(50 * time.Millisecond)
	}
	// 集群上报的是容器内地址，客户端改用映射到宿主机的端口。
	rdb := redis.NewClusterClient(&redis.ClusterOptions{ClusterSlots: func(context.Context) ([]redis.ClusterSlot, error) {
		return []redis.ClusterSlot{{Start: 0, End: 16383, Nodes: []redis.ClusterNode{{Addr: addr}}}}, nil
	}})
	defer rdb.Close()

	_, _, signer, verifier := generateKeys(t)
	// 错误日志写到测试输出，失败时能看到 Redis 返回的原始错误。
	a := newApp(observe.NewLogger(t.Output(), "test", slog.LevelError), rdb, "vc:", verifier, &mockUsers{}, &mockProducts{})
	sid, _, err := a.sessions.Create(ctx, 42, "test", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	hz := newTestApp(a)
	header := ut.Header{Key: "Authorization", Value: "Bearer " + accessToken(t, signer, 42, sid)}
	list := func() string {
		w := ut.PerformRequest(hz.Engine, "GET", routePrefix+"/me/favorites", nil, header)
		if w.Code != http.StatusOK {
			t.Fatalf("收藏列表 status = %d, body = %s", w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	w := ut.PerformRequest(hz.Engine, "PUT", routePrefix+"/me/favorites/101", nil, header, ut.Header{Key: "Idempotency-Key", Value: "fav-put"})
	if w.Code != http.StatusOK {
		t.Fatalf("收藏 status = %d, body = %s", w.Code, w.Body.String())
	}
	if body := list(); !strings.Contains(body, `"id":"101"`) {
		t.Fatalf("收藏后列表 = %s", body)
	}
	w = ut.PerformRequest(hz.Engine, "DELETE", routePrefix+"/me/favorites/101", nil, header, ut.Header{Key: "Idempotency-Key", Value: "fav-del"})
	if w.Code != http.StatusOK {
		t.Fatalf("取消收藏 status = %d, body = %s", w.Code, w.Body.String())
	}
	if body := list(); !strings.Contains(body, `"items":[]`) {
		t.Fatalf("取消后列表 = %s", body)
	}
}
