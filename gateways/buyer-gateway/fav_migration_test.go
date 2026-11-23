package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/cloudwego/hertz/pkg/common/ut"
	"github.com/redis/go-redis/v9"
	"github.com/testcontainers/testcontainers-go"
	tcexec "github.com/testcontainers/testcontainers-go/exec"
	tcredis "github.com/testcontainers/testcontainers-go/modules/redis"

	"github.com/Zesadv7/voyacart-agent/pkg/observe"
)

// 在单机 Redis 离线演练：双向合并、写失败保源、修复后重跑及重复执行。
// 用户 300 模拟旧脚本中断：收藏在新键，价格还在旧键。
func TestFavKeyMigrationScript(t *testing.T) {
	if testing.Short() {
		t.Skip("需要 Docker，-short 下跳过")
	}
	ctx := context.Background()
	script, err := os.ReadFile("../../scripts/ops/migrate_fav_keys.sh")
	if err != nil {
		t.Fatal(err)
	}
	ctr, err := tcredis.Run(ctx, "redis:8.2-alpine", testcontainers.WithFiles(testcontainers.ContainerFile{
		Reader: bytes.NewReader(script), ContainerFilePath: "/migrate_fav_keys.sh", FileMode: 0o644,
	}))
	testcontainers.CleanupContainer(t, ctr)
	if err != nil {
		t.Fatal(err)
	}
	addr, err := ctr.Endpoint(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	rdb := redis.NewClient(&redis.Options{Addr: addr})
	defer rdb.Close()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	const prefix = "vc:rr 2[1]:"
	oldFav := func(uid int) string { return fmt.Sprintf("%sfav:%d", prefix, uid) }
	oldPrice := func(uid int) string { return fmt.Sprintf("%sfavprice:%d", prefix, uid) }
	newFav := func(uid int) string { return fmt.Sprintf("%s{u:%d}:fav", prefix, uid) }
	newPrice := func(uid int) string { return fmt.Sprintf("%s{u:%d}:favprice", prefix, uid) }

	// 用户 1..200 各有 20 条旧收藏；用户 1 在新键里已有新版本写入的条目（同一商品以新键为准）。
	type saved struct {
		score float64
		price string
	}
	want := map[int]map[string]saved{}
	pipe := rdb.Pipeline()
	for uid := 1; uid <= 200; uid++ {
		want[uid] = map[string]saved{}
		for j := range 20 {
			member, item := strconv.Itoa(1000+j), saved{float64(1_763_400_000_000 + uid*100 + j), strconv.Itoa(9900 + j)}
			pipe.ZAdd(ctx, oldFav(uid), redis.Z{Score: item.score, Member: member})
			pipe.HSet(ctx, oldPrice(uid), member, item.price)
			want[uid][member] = item
		}
	}
	for member, item := range map[string]saved{"1000": {1_763_500_000_000, "8800"}, "2000": {1_763_500_000_001, "8800"}} {
		pipe.ZAdd(ctx, newFav(1), redis.Z{Score: item.score, Member: member})
		pipe.HSet(ctx, newPrice(1), member, item.price)
		want[1][member] = item
	}
	want[300] = map[string]saved{}
	for j := range 3 {
		member, item := strconv.Itoa(1000+j), saved{float64(1_763_400_000_000 + j), strconv.Itoa(9900 + j)}
		pipe.ZAdd(ctx, newFav(300), redis.Z{Score: item.score, Member: member})
		pipe.HSet(ctx, oldPrice(300), member, item.price)
		want[300][member] = item
	}
	// ZADD 失败时目标价格已经写入，两类来源仍必须完整保留。
	pipe.Set(ctx, newFav(150), "错类型", 0)
	// 收藏价在两边都找不到时拒绝丢弃来源；修复后才能继续。
	want[999] = map[string]saved{"101": {1_763_400_000_001, "9900"}}
	pipe.ZAdd(ctx, oldFav(999), redis.Z{Score: 1_763_400_000_001, Member: "101"})
	// 这个前缀若被误作 Redis MATCH 模式，会命中其他前缀。
	pipe.Set(ctx, "vc:rr 21:fav:999", "另一个前缀", 0)
	_, err = pipe.Exec(ctx)
	must(err)

	_, _, signer, verifier := generateKeys(t)
	a := newApp(observe.NewLogger(t.Output(), "test", slog.LevelError), rdb, prefix, verifier, &mockUsers{}, &mockProducts{cardPrice: 8900})
	hz := newTestApp(a)
	sid, _, err := a.sessions.Create(ctx, 300, "test", "127.0.0.1")
	must(err)
	header := ut.Header{Key: "Authorization", Value: "Bearer " + accessToken(t, signer, 300, sid)}
	list := func() *ut.ResponseRecorder {
		return ut.PerformRequest(hz.Engine, "GET", routePrefix+"/me/favorites", nil, header)
	}
	run := func(mode string) (int, string) {
		t.Helper()
		code, reader, err := ctr.Exec(ctx, []string{"env", "P=" + prefix, "sh", "/migrate_fav_keys.sh", mode}, tcexec.Multiplexed())
		must(err)
		out, err := io.ReadAll(reader)
		must(err)
		t.Logf("sh migrate_fav_keys.sh %s 退出码 %d，输出：\n%s", mode, code, out)
		return code, string(out)
	}
	snapshot := func(uid int, favKey, priceKey string) map[string]saved {
		rows, err := rdb.ZRangeWithScores(ctx, favKey, 0, -1).Result()
		must(err)
		prices, err := rdb.HGetAll(ctx, priceKey).Result()
		must(err)
		out := map[string]saved{}
		for _, row := range rows {
			out[row.Member.(string)] = saved{row.Score, prices[row.Member.(string)]}
		}
		if len(prices) != len(out) {
			t.Fatalf("用户 %d 价格 %d 条，收藏 %d 条", uid, len(prices), len(out))
		}
		return out
	}

	if w := list(); w.Code != 200 || strings.Count(w.Body.String(), `"saved_at"`) != 3 || strings.Contains(w.Body.String(), `"price_drop_cents"`) {
		t.Fatalf("旧脚本中断后用户 300 的收藏缺价，不应展示降价：%d %s", w.Code, w.Body.String())
	}

	code, out := run("forward")
	if code == 0 || !strings.Contains(out, "用户 150 迁移失败") || !strings.Contains(out, "WRONGTYPE") {
		t.Fatalf("前滚应在用户 150 的 ZADD 处失败退出：%d %s", code, out)
	}
	if got := snapshot(150, oldFav(150), oldPrice(150)); !maps.Equal(got, want[150]) {
		t.Fatalf("前滚失败后来源不完整：%v", got)
	}
	failedFav, err := rdb.Get(ctx, newFav(150)).Result()
	must(err)
	targetPrices, err := rdb.HGetAll(ctx, newPrice(150)).Result()
	must(err)
	if failedFav != "错类型" || len(targetPrices) != len(want[150]) {
		t.Fatalf("应先写价格，收藏写入失败时目标收藏键仍保持原样：%q %v", failedFav, targetPrices)
	}
	for uid := range want {
		exists, err := rdb.Exists(ctx, oldFav(uid), oldPrice(uid)).Result()
		must(err)
		// 用户按编号字符串排序处理，排在 "150" 之前的已迁移，之后的保持原样。
		if migrated := strconv.Itoa(uid) < "150"; (exists == 0) != migrated {
			t.Fatalf("用户 %d 中断后迁移状态不对，期望已迁移=%v", uid, migrated)
		}
	}

	must(rdb.Del(ctx, newFav(150)).Err())
	if code, out := run("forward"); code == 0 || !strings.Contains(out, "用户 999 迁移失败") || !strings.Contains(out, "缺少收藏价: 101") {
		t.Fatalf("找不到收藏价时应中止：%d %s", code, out)
	}
	rows, err := rdb.ZRangeWithScores(ctx, oldFav(999), 0, -1).Result()
	must(err)
	exists, err := rdb.Exists(ctx, newFav(999), newPrice(999)).Result()
	must(err)
	if len(rows) != 1 || rows[0].Member != "101" || rows[0].Score != want[999]["101"].score || exists != 0 {
		t.Fatalf("缺价失败后应保留旧收藏且不创建目标：%v，目标键数=%d", rows, exists)
	}
	must(rdb.HSet(ctx, oldPrice(999), "101", "9900").Err())
	if code, out := run("forward"); code != 0 || !strings.Contains(out, "forward 完成，共 1 个用户") {
		t.Fatalf("修复后重跑前滚：%d %s", code, out)
	}
	for uid, items := range want {
		exists, err := rdb.Exists(ctx, oldFav(uid), oldPrice(uid)).Result()
		must(err)
		if got := snapshot(uid, newFav(uid), newPrice(uid)); !maps.Equal(got, items) || exists != 0 {
			t.Fatalf("前滚后用户 %d = %v，期望 %v，剩余来源键=%d", uid, got, items, exists)
		}
	}
	if w := list(); w.Code != 200 || strings.Count(w.Body.String(), `"saved_at"`) != 3 || !strings.Contains(w.Body.String(), `"price_drop_cents":1000`) {
		t.Fatalf("前滚恢复旧脚本中断的价格：%d %s", w.Code, w.Body.String())
	}
	if code, out := run("forward"); code != 0 || !strings.Contains(out, "forward 完成，共 0 个用户") {
		t.Fatalf("重复执行前滚：%d %s", code, out)
	}

	// 回滚的目标价写失败时，来源与目标收藏应保持不变。
	must(rdb.Set(ctx, oldPrice(150), "错类型", 0).Err())
	if code, out := run("rollback"); code == 0 || !strings.Contains(out, "用户 150 迁移失败") || !strings.Contains(out, "WRONGTYPE") {
		t.Fatalf("回滚应在用户 150 的 HSETNX 处失败退出：%d %s", code, out)
	}
	exists, err = rdb.Exists(ctx, oldFav(150)).Result()
	must(err)
	if got := snapshot(150, newFav(150), newPrice(150)); !maps.Equal(got, want[150]) || exists != 0 {
		t.Fatalf("回滚写价失败后来源不完整或创建了目标收藏：%v", got)
	}
	must(rdb.Del(ctx, oldPrice(150)).Err())
	if code, out := run("rollback"); code != 0 || !strings.Contains(out, "rollback 完成") {
		t.Fatalf("修复后重跑回滚：%d %s", code, out)
	}
	for uid, items := range want {
		exists, err := rdb.Exists(ctx, newFav(uid), newPrice(uid)).Result()
		must(err)
		if got := snapshot(uid, oldFav(uid), oldPrice(uid)); !maps.Equal(got, items) || exists != 0 {
			t.Fatalf("回滚后用户 %d = %v，期望 %v，剩余来源键=%d", uid, got, items, exists)
		}
	}
	if code, out := run("rollback"); code != 0 || !strings.Contains(out, "rollback 完成，共 0 个用户") {
		t.Fatalf("重复执行回滚：%d %s", code, out)
	}
	if got, err := rdb.Get(ctx, "vc:rr 21:fav:999").Result(); err != nil || got != "另一个前缀" {
		t.Fatalf("其他前缀的数据被改动：%q %v", got, err)
	}
}
