package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	marketing "github.com/Zesadv7/voyacart-agent/api/gen/marketing"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/mq"
	"github.com/Zesadv7/voyacart-agent/pkg/testkit"
	"github.com/redis/go-redis/v9"
)

type inventoryFake struct {
	mu                   sync.Mutex
	normal               int32
	allocations          map[int64]FlashAllocation
	closures             map[int64]FlashClosure
	sold                 map[int64]int32
	loseAllocateResponse bool
	loseCloseResponse    bool
}

func (i *inventoryFake) Allocate(_ context.Context, a FlashAllocation) error {
	i.mu.Lock()
	defer i.mu.Unlock()
	if prior, ok := i.allocations[a.ActivitySKUID]; ok {
		if prior != a {
			return errs.IdempotencyReused
		}
		return nil
	}
	if i.normal < a.Total {
		return errs.Business("INVENTORY_INSUFFICIENT", "普通库存不足")
	}
	i.normal -= a.Total
	i.allocations[a.ActivitySKUID] = a
	if i.loseAllocateResponse {
		i.loseAllocateResponse = false
		return errors.New("划拨成功后响应丢失")
	}
	return nil
}

func (i *inventoryFake) Close(_ context.Context, id int64) (FlashClosure, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if prior, ok := i.closures[id]; ok {
		return prior, nil
	}
	a, ok := i.allocations[id]
	if !ok {
		return FlashClosure{}, errs.NotFound
	}
	result := FlashClosure{Sold: i.sold[id], Returned: a.Total - i.sold[id]}
	i.normal += result.Returned
	i.closures[id] = result
	if i.loseCloseResponse {
		i.loseCloseResponse = false
		return FlashClosure{}, errors.New("归还成功后响应丢失")
	}
	return result, nil
}

// ordersFake 订单服务的秒杀结局：没有登记的预约视为订单服务没有处理过。
type ordersFake struct{ outcomes map[string]FlashOutcome }

func (o *ordersFake) FlashOutcome(_ context.Context, rid string, _ int64) (FlashOutcome, error) {
	if out, ok := o.outcomes[rid]; ok {
		return out, nil
	}
	return FlashOutcome{Status: "unknown"}, nil
}

type eligibilityFake struct{ err error }

func (e *eligibilityFake) Check(context.Context, *marketing.FlashTokenReq) error { return e.err }

type flashFixture struct {
	*fixture
	rdb       *redis.Client
	prefix    string
	inventory *inventoryFake
	orders    *ordersFake
	risk      *eligibilityFake
	logs      *bytes.Buffer
	log       *slog.Logger
}

func newFlashFixture(t *testing.T) *flashFixture {
	t.Helper()
	f := newFixture(t)
	rdb, prefix := testkit.Redis(t)
	i := &inventoryFake{normal: 1000, allocations: map[int64]FlashAllocation{}, closures: map[int64]FlashClosure{}, sold: map[int64]int32{}}
	orders := &ordersFake{outcomes: map[string]FlashOutcome{}}
	risk := &eligibilityFake{}
	logs := &bytes.Buffer{}
	log := slog.New(slog.NewTextHandler(logs, nil))
	f.s.Flash = NewFlash(f.s.db, f.s.ids, rdb, i, orders, risk, prefix, log)
	return &flashFixture{f, rdb, prefix, i, orders, risk, logs, log}
}

func (f *flashFixture) register(t *testing.T, total, limit int32) (int64, *marketing.FlashRegistration) {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC()
	session, err := f.s.CreateFlashSession(ctx, &marketing.FlashSessionInput{StartAtMs: now.Add(2 * time.Minute).UnixMilli(), EndAtMs: now.Add(time.Hour).UnixMilli(), RegisterDeadlineMs: now.Add(time.Minute).UnixMilli()})
	if err != nil {
		t.Fatal(err)
	}
	sku, err := f.s.ids.Next()
	if err != nil {
		t.Fatal(err)
	}
	req := &marketing.FlashRegistration{SessionId: session, SkuId: sku, ShopId: 9, FlashPriceCents: 123, Total: total, PerUserLimit: limit}
	id, err := f.s.RegisterFlash(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	return id, req
}

func (f *flashFixture) active(t *testing.T, total, limit int32) int64 {
	t.Helper()
	ctx := context.Background()
	id, req := f.register(t, total, limit)
	if _, err := f.s.DecideFlash(ctx, &marketing.FlashDecision{Id: id, Approve: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.db.ExecContext(ctx, `UPDATE flash_session SET start_at=UTC_TIMESTAMP(3)-INTERVAL 1 SECOND WHERE id=?`, req.SessionId); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.WarmupFlash(ctx, &marketing.ByIdReq{Id: id}); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestFlashAdminPagesAndScheduledWarmupBeyondFirstHundred(t *testing.T) {
	f := newFlashFixture(t)
	ctx := t.Context()
	now := time.Now()
	session, err := f.s.CreateFlashSession(ctx, &marketing.FlashSessionInput{
		StartAtMs: now.Add(2 * time.Minute).UnixMilli(), EndAtMs: now.Add(time.Hour).UnixMilli(), RegisterDeadlineMs: now.Add(time.Minute).UnixMilli(),
	})
	if err != nil {
		t.Fatal(err)
	}
	for id := 1; id <= 102; id++ {
		if _, err := f.s.db.ExecContext(ctx, `INSERT INTO flash_activity_sku (id,session_id,sku_id,shop_id,flash_price_cents,total,per_user_limit,status) VALUES (?,?,?,9,123,10,1,'approved')`, id, session, id); err != nil {
			t.Fatal(err)
		}
	}
	first, err := f.s.ListAdminFlashActivities(ctx, &marketing.FlashActivityPage{SessionId: session})
	if err != nil || len(first.GetItems()) != 100 || first.GetNextAfterId() != 100 {
		t.Fatalf("运营活动首页错误：数量 %d，下一页 %d，%v", len(first.GetItems()), first.GetNextAfterId(), err)
	}
	later, err := f.s.ListAdminFlashActivities(ctx, &marketing.FlashActivityPage{SessionId: session, AfterId: first.GetNextAfterId()})
	if err != nil || len(later.GetItems()) != 2 || later.GetItems()[0].GetId() != 101 || later.GetItems()[1].GetId() != 102 || later.IsSetNextAfterId() {
		t.Fatalf("运营后续活动错误：%v，%v", later, err)
	}
	if _, err := f.s.WarmupFlash(ctx, &marketing.ByIdReq{Id: later.GetItems()[1].GetId()}); err != nil {
		t.Fatal(err)
	}
	if err := f.s.RunFlashJobs(ctx, "test"); err != nil {
		t.Fatal(err)
	}
	if got := f.sqlCount(t, `SELECT COUNT(*) FROM flash_activity_sku WHERE status='active'`); got != 101 {
		t.Fatalf("第一轮超出活动批次或漏预热：%d", got)
	}
	if err := f.s.RunFlashJobs(ctx, "test"); err != nil {
		t.Fatal(err)
	}
	if got := f.stock(t, 101); got != 10 {
		t.Fatalf("第二轮未预热后续活动：库存 %d", got)
	}
}

func (f *flashFixture) request(t *testing.T, id, uid int64, qty int32) *marketing.FlashReserveReq {
	t.Helper()
	token, err := f.s.IssueFlashToken(context.Background(), &marketing.FlashTokenReq{ActivitySkuId: id, UserId: uid, AddressId: uid, DeviceId: "test-device", Ip: "127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	return &marketing.FlashReserveReq{ActivitySkuId: id, UserId: uid, Token: token.Token, Qty: qty}
}

func (f *flashFixture) reserve(t *testing.T, id, uid int64, qty int32) *marketing.FlashReserveReq {
	t.Helper()
	req := f.request(t, id, uid, qty)
	if _, err := f.s.ReserveFlash(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	return req
}

func (f *flashFixture) drain(t *testing.T, id int64) {
	t.Helper()
	for {
		n, err := f.s.Flash.TransferFlash(context.Background(), id, "test-relay", 100)
		if err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			return
		}
	}
}

func (f *flashFixture) sqlCount(t *testing.T, query string, args ...any) int64 {
	t.Helper()
	var count int64
	if err := f.s.db.QueryRowContext(context.Background(), query, args...).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

func (f *flashFixture) stock(t *testing.T, id int64) int64 {
	t.Helper()
	v, err := f.rdb.Get(context.Background(), f.s.Flash.keys(id)[1]).Int64()
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestFlashConcurrentNoOversell(t *testing.T) {
	f := newFlashFixture(t)
	id := f.active(t, 20, 1)
	ctx := context.Background()
	var wg sync.WaitGroup
	results := make(chan error, 100)
	for uid := int64(1); uid <= 100; uid++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			token, err := f.s.IssueFlashToken(ctx, &marketing.FlashTokenReq{ActivitySkuId: id, UserId: uid, AddressId: uid, DeviceId: "load", Ip: "127.0.0.1"})
			if err == nil {
				_, err = f.s.ReserveFlash(ctx, &marketing.FlashReserveReq{ActivitySkuId: id, UserId: uid, Token: token.Token, Qty: 1})
			}
			results <- err
		}()
	}
	wg.Wait()
	close(results)
	accepted := 0
	for err := range results {
		if err == nil {
			accepted++
		} else if e, ok := errs.As(err); !ok || e.Code != "SOLD_OUT" {
			t.Fatal(err)
		}
	}
	if accepted != 20 || f.stock(t, id) != 0 {
		t.Fatalf("accepted=%d remaining=%d", accepted, f.stock(t, id))
	}
	// 并发两个转运器，包含待确认消息的重认领。
	for worker := range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := f.s.Flash.TransferFlash(ctx, id, fmt.Sprint(worker), 100)
			if err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	f.drain(t, id)
	if got := f.sqlCount(t, `SELECT reserved FROM flash_activity_sku WHERE id=?`, id); got != 20 {
		t.Fatalf("reserved=%d", got)
	}
	if got := f.sqlCount(t, `SELECT COUNT(*) FROM outbox WHERE tag='reserved'`); got != 20 {
		t.Fatalf("outbox=%d", got)
	}
	if f.inventory.normal != 980 {
		t.Fatalf("普通库存被重复扣减: %d", f.inventory.normal)
	}
	status, err := f.s.Flash.ReconcileFlash(ctx, id)
	if err != nil || status.Status != "active" {
		t.Fatalf("reconcile=%+v %v", status, err)
	}
}

func TestFlashSameQualificationConcurrentRetry(t *testing.T) {
	f := newFlashFixture(t)
	id := f.active(t, 20, 3)
	req := f.request(t, id, 7, 2)
	ctx := context.Background()
	var wg sync.WaitGroup
	for range 40 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			v, err := f.s.ReserveFlash(ctx, req)
			if err != nil || v.ReservationId != req.Token {
				t.Errorf("retry=%+v %v", v, err)
			}
		}()
	}
	wg.Wait()
	if got := f.stock(t, id); got != 18 {
		t.Fatalf("remaining=%d", got)
	}
	if got, err := f.rdb.XLen(ctx, f.s.Flash.keys(id)[5]).Result(); err != nil || got != 1 {
		t.Fatalf("stream=%d %v", got, err)
	}
	changed := *req
	changed.Qty = 1
	if _, err := f.s.ReserveFlash(ctx, &changed); !errs.Is(err, errs.IdempotencyReused) {
		t.Fatalf("changed retry=%v", err)
	}
	changed = *req
	changed.UserId = 8
	if _, err := f.s.ReserveFlash(ctx, &changed); !errs.Is(err, errs.IdempotencyReused) {
		t.Fatalf("identity retry=%v", err)
	}
	if _, err := f.s.GetFlashReservation(ctx, &marketing.FlashReservationReq{ActivitySkuId: id, UserId: 8, ReservationId: req.Token}); !errs.Is(err, errs.NotFound) {
		t.Fatalf("cross buyer=%v", err)
	}
	f.drain(t, id)
	if f.sqlCount(t, `SELECT COUNT(*) FROM flash_reservation`) > 1 || f.sqlCount(t, `SELECT COUNT(*) FROM outbox WHERE tag='reserved'`) != 1 {
		t.Fatal("重复资格产生重复预约")
	}
}

func TestFlashConcurrentPerUserLimit(t *testing.T) {
	f := newFlashFixture(t)
	id := f.active(t, 20, 3)
	ctx := context.Background()
	var wg sync.WaitGroup
	for range 40 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 4 {
				token, err := f.s.IssueFlashToken(ctx, &marketing.FlashTokenReq{ActivitySkuId: id, UserId: 7, AddressId: 7, DeviceId: "limit", Ip: "127.0.0.1"})
				if err == nil {
					_, err = f.s.ReserveFlash(ctx, &marketing.FlashReserveReq{ActivitySkuId: id, UserId: 7, Token: token.Token, Qty: 1})
				}
				if err != nil {
					e, ok := errs.As(err)
					if !ok || (e.Code != "LIMIT_REACHED" && e.Code != "INVALID_TOKEN") {
						t.Error(err)
					}
				}
			}
		}()
	}
	wg.Wait()
	f.drain(t, id)
	if got := f.sqlCount(t, `SELECT reserved FROM flash_activity_sku WHERE id=?`, id); got != 3 {
		t.Fatalf("reserved=%d", got)
	}
	if f.stock(t, id) != 17 {
		t.Fatalf("remaining=%d", f.stock(t, id))
	}
}

func TestFlashCrashBeforeTransferAndAfterCommitBeforeAck(t *testing.T) {
	f := newFlashFixture(t)
	id := f.active(t, 10, 2)
	ctx := context.Background()
	req := f.reserve(t, id, 7, 1)
	f.reserve(t, id, 7, 1)
	if f.sqlCount(t, `SELECT COUNT(*) FROM flash_reservation`) != 0 {
		t.Fatal("预扣不应直接写数据库")
	}
	// 模拟原进程读流并提交后未 ACK 就退出。
	streams, err := f.rdb.XReadGroup(ctx, &redis.XReadGroupArgs{Group: "marketing", Consumer: "dead-worker", Streams: []string{f.s.Flash.keys(id)[5], ">"}, Count: 2, Block: -1}).Result()
	if err != nil {
		t.Fatal(err)
	}
	var payloads []flashPayload
	for _, m := range streams[0].Messages {
		var p flashPayload
		if err := json.Unmarshal([]byte(m.Values["p"].(string)), &p); err != nil {
			t.Fatal(err)
		}
		payloads = append(payloads, p)
	}
	// 同一组内重放相同快照也不得重复计数。
	payloads = append(payloads, payloads[0])
	if err := f.s.Flash.persistReservations(ctx, id, payloads); err != nil {
		t.Fatal(err)
	}
	f.s.Flash = NewFlash(f.s.db, f.s.ids, f.rdb, f.inventory, f.orders, f.risk, f.prefix, f.log)
	f.drain(t, id)
	if got := f.sqlCount(t, `SELECT COUNT(*) FROM outbox WHERE tag='reserved'`); got != 2 {
		t.Fatalf("outbox=%d", got)
	}
	if got := f.sqlCount(t, `SELECT reserved FROM flash_activity_sku WHERE id=?`, id); got != 2 {
		t.Fatalf("reserved=%d", got)
	}
	if pending, err := f.rdb.XPending(ctx, f.s.Flash.keys(id)[5], "marketing").Result(); err != nil || pending.Count != 0 {
		t.Fatalf("pending=%+v %v", pending, err)
	}
	if got := f.sqlCount(t, `SELECT qty FROM flash_buyer WHERE act_sku_id=? AND user_id=7`, id); got != 2 {
		t.Fatalf("buyer qty=%d", got)
	}
	if err := f.s.HandleEvent(ctx, event(t, "created", "flashsale.created", orderEvent{TradeNo: "T-REPLAY", ReservationID: req.Token})); err != nil {
		t.Fatal(err)
	}
	if result, err := f.s.ReserveFlash(ctx, req); err != nil || result.Status != "created" || result.TradeNo != "T-REPLAY" {
		t.Fatalf("replay=%+v %v", result, err)
	}
	// 第三个预约只有 Lua 成功，新实例从新消息恢复。
	f.reserve(t, id, 8, 1)
	f.s.Flash = NewFlash(f.s.db, f.s.ids, f.rdb, f.inventory, f.orders, f.risk, f.prefix, f.log)
	f.drain(t, id)
	if f.sqlCount(t, `SELECT COUNT(*) FROM outbox WHERE tag='reserved'`) != 3 {
		t.Fatal("脚本成功后重启漏预约")
	}
}

func TestFlashOutboxFailureRollsBackAndRetainsPending(t *testing.T) {
	f := newFlashFixture(t)
	id := f.active(t, 10, 1)
	f.reserve(t, id, 7, 1)
	f.reserve(t, id, 8, 1)
	ctx := context.Background()
	if _, err := f.s.db.ExecContext(ctx, `RENAME TABLE outbox TO unavailable_outbox`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.Flash.TransferFlash(ctx, id, "relay", 10); err == nil {
		t.Fatal("缺失 outbox 必须失败")
	}
	if f.sqlCount(t, `SELECT COUNT(*) FROM flash_reservation`) != 0 || f.sqlCount(t, `SELECT reserved FROM flash_activity_sku WHERE id=?`, id) != 0 {
		t.Fatal("预约和配额未回滚")
	}
	if pending, err := f.rdb.XPending(ctx, f.s.Flash.keys(id)[5], "marketing").Result(); err != nil || pending.Count != 2 {
		t.Fatalf("pending=%+v %v", pending, err)
	}
	if _, err := f.s.db.ExecContext(ctx, `RENAME TABLE unavailable_outbox TO outbox`); err != nil {
		t.Fatal(err)
	}
	f.drain(t, id)
	if f.sqlCount(t, `SELECT COUNT(*) FROM outbox WHERE tag='reserved'`) != 2 {
		t.Fatal("恢复转运未写唯一 outbox")
	}
}

// 第二组转运中途出现非法快照时，仅第一组提交并 ACK；第二组的预约和 outbox 全部回滚。
func TestFlashBatchRollbackAfterCommittedChunk(t *testing.T) {
	f := newFlashFixture(t)
	ctx := t.Context()
	id := f.active(t, 100, 1)
	stream := f.s.Flash.keys(id)[5]
	for uid := int64(1); uid <= flashTransferTxSize; uid++ {
		f.reserve(t, id, uid, 1)
	}
	req := f.reserve(t, id, 99, 1)
	raw, err := f.rdb.HGet(ctx, f.s.Flash.keys(id)[3], req.Token).Result()
	if err != nil {
		t.Fatal(err)
	}
	var p flashPayload
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		t.Fatal(err)
	}
	p.PriceCents++
	bad, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	badID, err := f.rdb.XAdd(ctx, &redis.XAddArgs{Stream: stream, Values: map[string]any{"rid": req.Token, "p": string(bad)}}).Result()
	if err != nil {
		t.Fatal(err)
	}
	n, err := f.s.Flash.TransferFlash(ctx, id, "relay", 100)
	if err == nil || n != flashTransferTxSize {
		t.Fatalf("processed=%d err=%v", n, err)
	}
	for _, query := range []string{
		`SELECT COUNT(*) FROM flash_reservation`,
		`SELECT SUM(reserved) FROM flash_activity_sku`,
		`SELECT SUM(qty) FROM flash_buyer`,
		`SELECT COUNT(*) FROM outbox WHERE tag='reserved'`,
	} {
		if got := f.sqlCount(t, query); got != flashTransferTxSize {
			t.Fatalf("%s: %d", query, got)
		}
	}
	if pending, err := f.rdb.XPending(ctx, stream, "marketing").Result(); err != nil || pending.Count != 2 {
		t.Fatalf("pending=%+v %v", pending, err)
	}
	if got := f.sqlCount(t, `SELECT COUNT(*) FROM flash_activity_sku WHERE id=? AND status='frozen'`, id); got != 1 ||
		f.sqlCount(t, `SELECT COUNT(*) FROM outbox WHERE tag='frozen'`) != 1 {
		t.Fatal("非法流应冻结活动并产生告警")
	}
	if value, err := f.rdb.HGet(ctx, f.s.Flash.keys(id)[0], "state").Result(); err != nil || value != "frozen" {
		t.Fatalf("Redis 未冻结: %q %v", value, err)
	}
	// 移除测试注入的非法消息，验证正常预约仍可重放恢复。
	if err := f.rdb.XAck(ctx, stream, "marketing", badID).Err(); err != nil {
		t.Fatal(err)
	}
	f.drain(t, id)
	if got := f.sqlCount(t, `SELECT COUNT(*) FROM outbox WHERE tag='reserved'`); got != flashTransferTxSize+1 {
		t.Fatalf("outbox=%d", got)
	}
	if got := f.sqlCount(t, `SELECT reserved FROM flash_activity_sku WHERE id=?`, id); got != flashTransferTxSize+1 {
		t.Fatalf("reserved=%d", got)
	}
}

// 同一事务内必须累计活动与同买家配额，失败预约的 Redis 占用仍须回补。
func TestFlashBatchDurableGatesAndReplay(t *testing.T) {
	f := newFlashFixture(t)
	ctx := t.Context()
	id := f.active(t, 10, 3)
	first := f.request(t, id, 7, 1)
	if result, err := f.s.ReserveFlash(ctx, first); err != nil || result.ReservationId != first.Token || result.Status != "queued" {
		t.Fatalf("fresh reservation=%+v %v", result, err)
	}
	limit := f.reserve(t, id, 7, 1)
	second := f.reserve(t, id, 8, 1)
	stock := f.reserve(t, id, 9, 1)
	// 构造 Redis 与数据库门限不一致的场景，Redis 回补所需数据保持完整。
	if _, err := f.s.db.ExecContext(ctx, `UPDATE flash_activity_sku SET total=2,per_user_limit=1 WHERE id=?`, id); err != nil {
		t.Fatal(err)
	}
	f.drain(t, id)
	for _, tc := range []struct {
		req            *marketing.FlashReserveReq
		status, reason string
	}{
		{first, "queued", ""}, {limit, "failed", "LIMIT_GATE"},
		{second, "queued", ""}, {stock, "failed", "STOCK_GATE"},
	} {
		result, err := f.s.ReserveFlash(ctx, tc.req)
		if err != nil || result.Status != tc.status || result.Reason != tc.reason {
			t.Fatalf("replay=%+v %v, want %s %s", result, err, tc.status, tc.reason)
		}
	}
	if f.stock(t, id) != 8 || f.sqlCount(t, `SELECT COUNT(*) FROM flash_reservation WHERE release_pending=TRUE`) != 0 {
		t.Fatal("失败预约未完整回补")
	}
	if f.sqlCount(t, `SELECT reserved FROM flash_activity_sku WHERE id=?`, id) != 2 ||
		f.sqlCount(t, `SELECT SUM(qty) FROM flash_buyer WHERE act_sku_id=?`, id) != 2 ||
		f.sqlCount(t, `SELECT qty FROM flash_buyer WHERE act_sku_id=? AND user_id=7`, id) != 1 ||
		f.sqlCount(t, `SELECT COUNT(*) FROM outbox WHERE tag='reserved'`) != 2 {
		t.Fatal("批次配额或事件数量不一致")
	}
}

func TestFlashReleaseFailureAndResponseLossAreRecoverable(t *testing.T) {
	f := newFlashFixture(t)
	id := f.active(t, 10, 1)
	req := f.reserve(t, id, 7, 1)
	f.drain(t, id)
	ctx := context.Background()
	e := event(t, "failed", "flashsale.failed", orderEvent{ReservationID: req.Token, Reason: "ADDRESS_INVALID"})
	if err := f.rdb.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.s.HandleEvent(ctx, e); err == nil {
		t.Fatal("Redis 故障必须返回错误")
	}
	if f.sqlCount(t, `SELECT COUNT(*) FROM flash_reservation WHERE status='failed' AND release_pending=TRUE`) != 1 {
		t.Fatal("回补意图未持久化")
	}
	result, err := f.s.GetFlashReservation(ctx, &marketing.FlashReservationReq{ActivitySkuId: id, UserId: 7, ReservationId: req.Token})
	if err != nil || result.Status != "releasing" {
		t.Fatalf("pending release=%+v %v", result, err)
	}
	recovered := redis.NewClient(f.rdb.Options())
	defer recovered.Close()
	f.rdb = recovered
	f.s.Flash.rdb = recovered
	// 模拟 Redis 回补成功、数据库确认前退出；消费重试不得再次增加库存。
	if _, err := releaseScript.Run(ctx, recovered, f.s.Flash.keys(id), req.Token).Result(); err != nil {
		t.Fatal(err)
	}
	if err := f.s.HandleEvent(ctx, e); err != nil {
		t.Fatal(err)
	}
	if err := f.s.HandleEvent(ctx, event(t, "failed-again", "flashsale.failed", orderEvent{ReservationID: req.Token, Reason: "ADDRESS_INVALID"})); err != nil {
		t.Fatal(err)
	}
	if f.stock(t, id) != 10 || f.sqlCount(t, `SELECT COUNT(*) FROM flash_reservation WHERE release_pending=TRUE`) != 0 {
		t.Fatal("回补重复或意图未清除")
	}
	if f.sqlCount(t, `SELECT reserved FROM flash_activity_sku WHERE id=?`, id) != 0 {
		t.Fatal("数据库配额未释放")
	}
	f.reserve(t, id, 7, 1)
}

func TestFlashOutOfOrderTerminalAndEndSettlement(t *testing.T) {
	for _, terminal := range []string{"paid", "closed"} {
		t.Run(terminal, func(t *testing.T) {
			f := newFlashFixture(t)
			id := f.active(t, 10, 1)
			req := f.reserve(t, id, 7, 1)
			f.drain(t, id)
			ctx := context.Background()
			if err := f.s.HandleEvent(ctx, event(t, "terminal", "order."+terminal, orderEvent{TradeNo: "flash-trade"})); err != nil {
				t.Fatal(err)
			}
			created := event(t, "created", "flashsale.created", orderEvent{TradeNo: "flash-trade", ReservationID: req.Token})
			if err := f.s.HandleEvent(ctx, created); err != nil {
				t.Fatal(err)
			}
			if err := f.s.HandleEvent(ctx, created); err != nil {
				t.Fatal(err)
			}
			result, err := f.s.GetFlashReservation(ctx, &marketing.FlashReservationReq{ActivitySkuId: id, UserId: 7, ReservationId: req.Token})
			if err != nil || result.Status != terminal {
				t.Fatalf("result=%+v %v", result, err)
			}
			if terminal == "paid" {
				f.inventory.sold[id] = 1
			}
			if _, err := f.s.db.ExecContext(ctx, `UPDATE flash_session SET end_at=UTC_TIMESTAMP(3)-INTERVAL 1 SECOND WHERE id=(SELECT session_id FROM flash_activity_sku WHERE id=?)`, id); err != nil {
				t.Fatal(err)
			}
			f.inventory.loseCloseResponse = true
			if err := f.s.Flash.EndFlash(ctx, id); err != nil {
				t.Fatal(err)
			}
			if f.inventory.normal != 990 || f.sqlCount(t, `SELECT COUNT(*) FROM flash_activity_sku WHERE status='returning'`) != 1 {
				t.Fatal("活动结束只登记归还意图")
			}
			if err := f.s.Flash.ResumeTransfers(ctx); err == nil {
				t.Fatal("归还响应丢失必须报告")
			}
			if err := f.s.Flash.ResumeTransfers(ctx); err != nil {
				t.Fatal(err)
			}
			if err := f.s.Flash.EndFlash(ctx, id); err != nil {
				t.Fatal(err)
			}
			want := int32(1000)
			if terminal == "paid" {
				want = 999
			}
			if f.inventory.normal != want {
				t.Fatalf("normal=%d want=%d", f.inventory.normal, want)
			}
			if f.sqlCount(t, `SELECT COUNT(*) FROM flash_activity_sku WHERE status='ended'`) != 1 {
				t.Fatal("结算未完成")
			}
		})
	}
}

func TestFlashEndWaitsForStreamAndPendingOrder(t *testing.T) {
	f := newFlashFixture(t)
	id := f.active(t, 10, 1)
	req := f.reserve(t, id, 7, 1)
	ctx := context.Background()
	if _, err := f.s.db.ExecContext(ctx, `UPDATE flash_session SET end_at=UTC_TIMESTAMP(3)-INTERVAL 1 SECOND WHERE id=(SELECT session_id FROM flash_activity_sku WHERE id=?)`, id); err != nil {
		t.Fatal(err)
	}
	if err := f.s.Flash.EndFlash(ctx, id); !errs.Is(err, errs.IdempotencyInFlight) {
		t.Fatalf("stream end=%v", err)
	}
	f.drain(t, id)
	if err := f.s.Flash.EndFlash(ctx, id); !errs.Is(err, errs.IdempotencyInFlight) {
		t.Fatalf("pending end=%v", err)
	}
	if f.inventory.normal != 990 {
		t.Fatal("待支付前归还普通库存")
	}
	if err := f.s.HandleEvent(ctx, event(t, "failed", "flashsale.failed", orderEvent{ReservationID: req.Token, Reason: "ADDRESS_INVALID"})); err != nil {
		t.Fatal(err)
	}
	if err := f.s.Flash.EndFlash(ctx, id); err != nil {
		t.Fatal(err)
	}
	if err := f.s.Flash.ResumeTransfers(ctx); err != nil {
		t.Fatal(err)
	}
	if f.inventory.normal != 1000 {
		t.Fatal("结束未归还")
	}
}

func TestFlashAllocationAndRejectionResumeSameKey(t *testing.T) {
	f := newFlashFixture(t)
	f.inventory.loseAllocateResponse = true
	ctx := context.Background()
	now := time.Now()
	session, err := f.s.CreateFlashSession(ctx, &marketing.FlashSessionInput{StartAtMs: now.Add(2 * time.Minute).UnixMilli(), EndAtMs: now.Add(time.Hour).UnixMilli(), RegisterDeadlineMs: now.Add(time.Minute).UnixMilli()})
	if err != nil {
		t.Fatal(err)
	}
	req := &marketing.FlashRegistration{SessionId: session, SkuId: 7, ShopId: 9, FlashPriceCents: 100, Total: 10, PerUserLimit: 1}
	if _, err := f.s.RegisterFlash(ctx, req); err == nil {
		t.Fatal("划拨响应丢失应返回错误")
	}
	id, err := f.s.RegisterFlash(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if f.inventory.normal != 990 || len(f.inventory.allocations) != 1 {
		t.Fatal("重试重复划拨")
	}
	changed := *req
	changed.Total = 11
	if _, err := f.s.RegisterFlash(ctx, &changed); !errs.Is(err, errs.IdempotencyReused) {
		t.Fatalf("changed registration=%v", err)
	}
	if _, err := f.s.DecideFlash(ctx, &marketing.FlashDecision{Id: id, Approve: false}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.DecideFlash(ctx, &marketing.FlashDecision{Id: id, Approve: false}); err != nil {
		t.Fatal(err)
	}
	if f.inventory.normal != 1000 {
		t.Fatal("驳回未幂等归还")
	}
}

func TestFlashRedisLossFreezesAndWarmupDoesNotReset(t *testing.T) {
	f := newFlashFixture(t)
	id := f.active(t, 100, 1)
	req := f.reserve(t, id, 7, 1)
	ctx := context.Background()
	f.drain(t, id)
	if f.stock(t, id) != 98 {
		t.Fatal("1%安全余量未保留")
	}
	if _, err := f.s.WarmupFlash(ctx, &marketing.ByIdReq{Id: id}); err != nil {
		t.Fatal(err)
	}
	if f.stock(t, id) != 98 {
		t.Fatal("重复预热重置库存")
	}
	if err := f.rdb.HDel(ctx, f.s.Flash.keys(id)[3], req.Token).Err(); err != nil {
		t.Fatal(err)
	}
	status, err := f.s.Flash.ReconcileFlash(ctx, id)
	if err != nil || status.Status != "frozen" {
		t.Fatalf("freeze=%+v %v", status, err)
	}
	if _, err := f.s.WarmupFlash(ctx, &marketing.ByIdReq{Id: id}); err == nil {
		t.Fatal("冻结后不能重新初始化库存")
	}
	if _, err := f.s.IssueFlashToken(ctx, &marketing.FlashTokenReq{ActivitySkuId: id, UserId: 8, AddressId: 8, DeviceId: "test", Ip: "127.0.0.1"}); err == nil {
		t.Fatal("冻结后仍发资格")
	}
	if f.sqlCount(t, `SELECT COUNT(*) FROM outbox WHERE tag='frozen'`) != 1 {
		t.Fatal("未持久化冻结告警")
	}
}

func TestFlashDurableGateSurvivesRedisCounterLoss(t *testing.T) {
	for _, mode := range []string{"stock", "limit"} {
		t.Run(mode, func(t *testing.T) {
			f := newFlashFixture(t)
			id := f.active(t, 2, 1)
			ctx := context.Background()
			f.reserve(t, id, 7, 1)
			if mode == "stock" {
				f.reserve(t, id, 8, 1)
			}
			f.drain(t, id)
			if err := f.rdb.Set(ctx, f.s.Flash.keys(id)[1], 2, 0).Err(); err != nil {
				t.Fatal(err)
			}
			if err := f.rdb.Del(ctx, f.s.Flash.keys(id)[2]).Err(); err != nil {
				t.Fatal(err)
			}
			uid := int64(9)
			if mode == "limit" {
				uid = 7
			}
			req := f.reserve(t, id, uid, 1)
			f.drain(t, id)
			result, err := f.s.GetFlashReservation(ctx, &marketing.FlashReservationReq{ActivitySkuId: id, UserId: uid, ReservationId: req.Token})
			if err != nil || result.Status != "failed" {
				t.Fatalf("gate=%+v %v", result, err)
			}
			want := int64(2)
			if mode == "limit" {
				want = 1
			}
			if got := f.sqlCount(t, `SELECT reserved FROM flash_activity_sku WHERE id=?`, id); got != want {
				t.Fatalf("durable reserved=%d", got)
			}
			if got := f.sqlCount(t, `SELECT COUNT(*) FROM outbox WHERE tag='reserved'`); got != want {
				t.Fatalf("outbox=%d", got)
			}
			status, err := f.s.Flash.ReconcileFlash(ctx, id)
			if err != nil || status.Status != "frozen" {
				t.Fatalf("reconcile=%+v %v", status, err)
			}
		})
	}
}

func TestFlashEligibilityAddressAndRedisFailure(t *testing.T) {
	f := newFlashFixture(t)
	id := f.active(t, 10, 2)
	ctx := context.Background()
	f.risk.err = errs.PermissionDenied
	if _, err := f.s.IssueFlashToken(ctx, &marketing.FlashTokenReq{ActivitySkuId: id, UserId: 7, AddressId: 7, DeviceId: "test", Ip: "127.0.0.1"}); !errs.Is(err, errs.PermissionDenied) {
		t.Fatalf("risk=%v", err)
	}
	f.risk.err = nil
	req := f.request(t, id, 7, 1)
	stolen := *req
	stolen.UserId = 8
	if _, err := f.s.ReserveFlash(ctx, &stolen); !errs.Is(err, errs.Business("INVALID_TOKEN", "")) {
		t.Fatalf("别人的资格不可提交: %v", err)
	}
	if err := f.rdb.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.ReserveFlash(ctx, req); err == nil {
		t.Fatal("Redis 故障不能绕过约束")
	}
	if got := f.sqlCount(t, `SELECT reserved FROM flash_activity_sku WHERE id=?`, id); got != 0 {
		t.Fatalf("redis failure reserved=%s", strconv.FormatInt(got, 10))
	}
}

func TestFlashTokenExpiryAndBinding(t *testing.T) {
	f := newFlashFixture(t)
	id := f.active(t, 10, 2)
	ctx := context.Background()
	req := f.request(t, id, 7, 1)
	retry := f.request(t, id, 7, 1)
	if req.Token != retry.Token {
		t.Fatal("同买家活动同时发出两个资格")
	}
	if _, err := f.s.IssueFlashToken(ctx, &marketing.FlashTokenReq{ActivitySkuId: id, UserId: 7, AddressId: 8, DeviceId: "test", Ip: "127.0.0.1"}); err == nil {
		t.Fatal("资格地址不能替换")
	}
	keys := f.s.Flash.keys(id)
	base := keys[0][:len(keys[0])-4]
	if err := f.rdb.ExpireAt(ctx, base+"tk:"+req.Token, time.Unix(1, 0)).Err(); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.ReserveFlash(ctx, req); err == nil {
		t.Fatal("过期资格不可提交")
	}
	if f.stock(t, id) != 10 {
		t.Fatal("过期资格扣减库存")
	}
}

// 会场列表：未预热按落库预约算剩余名额，进行中读 Redis 可售数；我的预约只取每个活动商品最近一次落库的预约。
func TestFlashListingRemainingAndMyReservations(t *testing.T) {
	f := newFlashFixture(t)
	ctx := context.Background()
	pending, reg := f.register(t, 200, 2)
	if _, err := f.s.DecideFlash(ctx, &marketing.FlashDecision{Id: pending, Approve: true}); err != nil {
		t.Fatal(err)
	}
	list, err := f.s.ListFlashActivities(ctx, &marketing.ByIdReq{Id: reg.SessionId})
	if err != nil || len(list.GetItems()) != 1 || list.GetItems()[0].GetBudget() != 198 || list.GetItems()[0].GetRemaining() != 198 {
		t.Fatalf("未预热 = %+v, %v", list, err)
	}
	id := f.active(t, 10, 2)
	v, _, _, err := f.s.Flash.activity(ctx, f.s.db, id, false)
	if err != nil {
		t.Fatal(err)
	}
	first := f.reserve(t, id, 7, 1)
	list, err = f.s.ListFlashActivities(ctx, &marketing.ByIdReq{Id: v.Input.SessionId})
	if err != nil || len(list.GetItems()) != 1 || list.GetItems()[0].GetRemaining() != 9 || list.GetItems()[0].GetReserved() != 0 {
		t.Fatalf("进行中未转运 = %+v, %v", list, err)
	}
	mine, err := f.s.ListMyFlashReservations(ctx, &marketing.MyFlashReservationsReq{UserId: 7, ActivitySkuIds: []int64{id}})
	if err != nil || len(mine.GetItems()) != 0 {
		t.Fatalf("未转运的预约不应出现 = %+v, %v", mine, err)
	}
	f.drain(t, id)
	second := f.reserve(t, id, 7, 1)
	f.drain(t, id)
	if _, err := f.s.db.ExecContext(ctx, `UPDATE flash_reservation SET created_at=UTC_TIMESTAMP(3) WHERE act_sku_id=?`, id); err != nil {
		t.Fatal(err)
	}
	mine, err = f.s.ListMyFlashReservations(ctx, &marketing.MyFlashReservationsReq{UserId: 7, ActivitySkuIds: []int64{id, pending}})
	if err != nil || len(mine.GetItems()) != 1 || mine.GetItems()[0].GetActivitySkuId() != id ||
		mine.GetItems()[0].GetReservation().GetReservationId() != second.Token || mine.GetItems()[0].GetReservation().GetStatus() != "queued" {
		t.Fatalf("我的预约 = %+v, %v（第一次 %s）", mine, err, first.Token)
	}
	other, err := f.s.ListMyFlashReservations(ctx, &marketing.MyFlashReservationsReq{UserId: 8, ActivitySkuIds: []int64{id}})
	if err != nil || len(other.GetItems()) != 0 {
		t.Fatalf("别人的预约不应可见 = %+v, %v", other, err)
	}
}

// 抢购不带地址：预约快照用取资格时绑定的地址；资格已消费后同一请求重试仍得到同一地址与预约。
func TestFlashReserveUsesTokenAddress(t *testing.T) {
	f := newFlashFixture(t)
	id := f.active(t, 10, 2)
	ctx := context.Background()
	token, err := f.s.IssueFlashToken(ctx, &marketing.FlashTokenReq{ActivitySkuId: id, UserId: 7, AddressId: 55, DeviceId: "test", Ip: "127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	req := &marketing.FlashReserveReq{ActivitySkuId: id, UserId: 7, Token: token.Token, Qty: 1}
	for range 2 {
		if v, err := f.s.ReserveFlash(ctx, req); err != nil || v.Status != "queued" {
			t.Fatalf("reserve=%+v %v", v, err)
		}
	}
	f.drain(t, id)
	if got := f.sqlCount(t, `SELECT address_id FROM flash_reservation WHERE reservation_id=?`, token.Token); got != 55 {
		t.Fatalf("预约地址=%d", got)
	}
	if f.stock(t, id) != 9 {
		t.Fatal("重试重复扣减")
	}
}

// 活动不可抢时返回买家能理解的原因，而不是通用状态冲突：未开始带开抢时间、冻结为暂停、场次结束为已结束、未审核为不存在。
func TestFlashUnavailableReasons(t *testing.T) {
	f := newFlashFixture(t)
	ctx := context.Background()
	token := func(id int64) error {
		_, err := f.s.IssueFlashToken(ctx, &marketing.FlashTokenReq{ActivitySkuId: id, UserId: 7, AddressId: 7, DeviceId: "test", Ip: "127.0.0.1"})
		return err
	}
	pending, _ := f.register(t, 10, 1)
	if err := token(pending); !errs.Is(err, errs.NotFound) {
		t.Fatalf("未审核=%v", err)
	}
	approved, _ := f.register(t, 10, 1)
	if _, err := f.s.DecideFlash(ctx, &marketing.FlashDecision{Id: approved, Approve: true}); err != nil {
		t.Fatal(err)
	}
	err := token(approved)
	if e, ok := errs.As(err); !ok || e.Code != "SESSION_NOT_STARTED" || e.Details["starts_at"] == nil {
		t.Fatalf("未开始=%v", err)
	}

	frozen := f.active(t, 10, 1)
	req := f.request(t, frozen, 7, 1)
	if _, err := f.s.db.ExecContext(ctx, `UPDATE flash_activity_sku SET status='frozen' WHERE id=?`, frozen); err != nil {
		t.Fatal(err)
	}
	if err := f.rdb.HSet(ctx, f.s.Flash.keys(frozen)[0], "state", "frozen").Err(); err != nil {
		t.Fatal(err)
	}
	if err := token(frozen); !errs.Is(err, errs.Business("FROZEN", "")) {
		t.Fatalf("冻结取资格=%v", err)
	}
	if _, err := f.s.ReserveFlash(ctx, req); !errs.Is(err, errs.Business("FROZEN", "")) {
		t.Fatalf("冻结抢购=%v", err)
	}

	ended := f.active(t, 10, 1)
	req = f.request(t, ended, 7, 1)
	if _, err := f.s.db.ExecContext(ctx, `UPDATE flash_session SET end_at=UTC_TIMESTAMP(3)-INTERVAL 1 SECOND WHERE id=(SELECT session_id FROM flash_activity_sku WHERE id=?)`, ended); err != nil {
		t.Fatal(err)
	}
	if err := f.rdb.HSet(ctx, f.s.Flash.keys(ended)[0], "end", time.Now().Add(-time.Second).UnixMilli()).Err(); err != nil {
		t.Fatal(err)
	}
	if err := token(ended); !errs.Is(err, errs.Business("SESSION_ENDED", "")) {
		t.Fatalf("已结束取资格=%v", err)
	}
	if _, err := f.s.ReserveFlash(ctx, req); !errs.Is(err, errs.Business("SESSION_ENDED", "")) {
		t.Fatalf("已结束抢购=%v", err)
	}
	if _, err := f.s.db.ExecContext(ctx, `UPDATE flash_activity_sku SET status='ended' WHERE id=?`, ended); err != nil {
		t.Fatal(err)
	}
	if err := token(ended); !errs.Is(err, errs.Business("SESSION_ENDED", "")) {
		t.Fatalf("已结算=%v", err)
	}
}

// 某个活动的 Redis 可售数缺失时只影响该商品（按落库预约展示），会场其余商品照常列出。
func TestFlashListingSurvivesMissingStockKey(t *testing.T) {
	f := newFlashFixture(t)
	ctx := context.Background()
	id := f.active(t, 100, 1)
	if err := f.rdb.Del(ctx, f.s.Flash.keys(id)[1]).Err(); err != nil {
		t.Fatal(err)
	}
	v, _, _, err := f.s.Flash.activity(ctx, f.s.db, id, false)
	if err != nil {
		t.Fatal(err)
	}
	list, err := f.s.ListFlashActivities(ctx, &marketing.ByIdReq{Id: v.Input.SessionId})
	if err != nil || len(list.GetItems()) != 1 || list.GetItems()[0].GetRemaining() != 99 {
		t.Fatalf("list=%+v %v", list, err)
	}
}

// 库存服务业务拒绝划拨（可售不足）：活动转为终态 rejected 并记下原因，业务错误原样返回；
// 定时任务的划拨续跑不再碰到它报错。商家补货后同参数重新报名会重新划拨，划拨成功后改参数仍判幂等冲突。
func TestFlashAllocationRejectedIsTerminal(t *testing.T) {
	f := newFlashFixture(t)
	ctx := context.Background()
	f.inventory.normal = 5
	now := time.Now()
	session, err := f.s.CreateFlashSession(ctx, &marketing.FlashSessionInput{StartAtMs: now.Add(2 * time.Minute).UnixMilli(), EndAtMs: now.Add(time.Hour).UnixMilli(), RegisterDeadlineMs: now.Add(time.Minute).UnixMilli()})
	if err != nil {
		t.Fatal(err)
	}
	req := &marketing.FlashRegistration{SessionId: session, SkuId: 7, ShopId: 9, FlashPriceCents: 100, Total: 10, PerUserLimit: 1}
	if _, err := f.s.RegisterFlash(ctx, req); !errs.Is(err, errs.Business("INVENTORY_INSUFFICIENT", "")) {
		t.Fatalf("可售不足应原样返回业务错误: %v", err)
	}
	var status string
	if err := f.s.db.QueryRowContext(ctx, `SELECT status FROM flash_activity_sku WHERE session_id=?`, session).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "rejected" {
		t.Errorf("被拒绝的报名应为终态 rejected，实际 %s", status)
	}
	if err := f.s.Flash.ResumeTransfers(ctx); err != nil {
		t.Errorf("被拒绝的报名不应再被续跑而阻塞定时任务: %v", err)
	}
	if got := f.sqlCount(t, `SELECT COUNT(*) FROM flash_activity_sku WHERE status='rejected' AND reason='INVENTORY_INSUFFICIENT'`); got != 1 {
		t.Fatalf("拒绝原因未落库: %d", got)
	}
	f.inventory.normal = 1000
	id, err := f.s.RegisterFlash(ctx, req)
	if err != nil {
		t.Fatalf("补货后重新报名: %v", err)
	}
	if got := f.sqlCount(t, `SELECT COUNT(*) FROM flash_activity_sku WHERE id=? AND status='pending'`, id); got != 1 || f.inventory.normal != 990 {
		t.Fatalf("重新报名未完成划拨: pending=%d normal=%d", got, f.inventory.normal)
	}
	changed := *req
	changed.Total = 11
	if _, err := f.s.RegisterFlash(ctx, &changed); !errs.Is(err, errs.IdempotencyReused) {
		t.Fatalf("划拨成功后改参数应冲突: %v", err)
	}
}

// 预热转运与库存补偿独立：损坏活动不阻塞正常预约；归还失败不阻塞后续划拨。
func TestFlashJobsIsolateBrokenActivities(t *testing.T) {
	f := newFlashFixture(t)
	ctx := context.Background()
	stuck, _ := f.register(t, 10, 1)
	delete(f.inventory.allocations, stuck)
	if _, err := f.s.db.ExecContext(ctx, `UPDATE flash_activity_sku SET status='returning' WHERE id=?`, stuck); err != nil {
		t.Fatal(err)
	}
	lost := f.active(t, 10, 1)
	f.reserve(t, lost, 7, 1)
	if err := f.rdb.Del(ctx, f.s.Flash.keys(lost)[5]).Err(); err != nil {
		t.Fatal(err)
	}
	noMeta := f.active(t, 10, 1)
	if err := f.rdb.Del(ctx, f.s.Flash.keys(noMeta)[0]).Err(); err != nil {
		t.Fatal(err)
	}
	healthy := f.active(t, 10, 1)
	f.reserve(t, healthy, 8, 1)
	f.inventory.loseAllocateResponse = true
	if _, err := f.s.RegisterFlash(ctx, &marketing.FlashRegistration{SessionId: f.sessionOf(t, healthy), SkuId: 99, ShopId: 9, FlashPriceCents: 100, Total: 10, PerUserLimit: 1}); err == nil {
		t.Fatal("划拨响应丢失应返回错误")
	}
	allocating := f.sqlCount(t, `SELECT id FROM flash_activity_sku WHERE status='allocating'`)

	err := f.s.RunFlashJobs(ctx, "job")
	if err == nil || strings.Contains(err.Error(), strconv.FormatInt(stuck, 10)) || !strings.Contains(err.Error(), "NOGROUP") {
		t.Errorf("整轮应汇总返回坏活动的错误: %v", err)
	}
	if got := f.sqlCount(t, `SELECT COUNT(*) FROM flash_reservation WHERE act_sku_id=?`, healthy); got != 1 {
		t.Errorf("正常活动的预约未转运: %d", got)
	}
	if got := f.sqlCount(t, `SELECT COUNT(*) FROM flash_activity_sku WHERE id=? AND status='allocating'`, allocating); got != 1 {
		t.Errorf("正常活动扫描不应执行库存补偿: %d", got)
	}
	if err := f.s.Flash.ResumeTransfers(ctx); err == nil || !strings.Contains(err.Error(), strconv.FormatInt(stuck, 10)) {
		t.Fatalf("独立补偿应报告坏活动：%v", err)
	}
	if got := f.sqlCount(t, `SELECT COUNT(*) FROM flash_activity_sku WHERE id=? AND status='pending'`, allocating); got != 1 {
		t.Errorf("后面的划拨未续跑: %d", got)
	}
	for id, reason := range map[int64]string{lost: "STREAM_MISSING", noMeta: "MISSING_STATE"} {
		if got := f.sqlCount(t, `SELECT COUNT(*) FROM flash_activity_sku WHERE id=? AND status='frozen'`, id); got != 1 {
			t.Errorf("活动 %d 应冻结", id)
		}
		if got := f.sqlCount(t, `SELECT COUNT(*) FROM outbox WHERE tag='frozen' AND JSON_EXTRACT(payload,'$.data.activity_sku_id')=? AND JSON_EXTRACT(payload,'$.data.reason')=?`, strconv.FormatInt(id, 10), reason); got != 1 {
			t.Errorf("活动 %d 缺少冻结告警 %s: %d", id, reason, got)
		}
		if !strings.Contains(f.logs.String(), "level=ERROR") || !strings.Contains(f.logs.String(), reason) {
			t.Errorf("冻结 %s 应记 Error 日志: %s", reason, f.logs.String())
		}
	}
	if state, err := f.rdb.HGet(ctx, f.s.Flash.keys(lost)[0], "state").Result(); err != nil || state != "frozen" {
		t.Errorf("预约流丢失后应关闭入口: %s %v", state, err)
	}
	// 冻结只告警一次：下一轮仍汇总报错，但不重复写冻结事件。
	if err := f.s.RunFlashJobs(ctx, "job"); err == nil {
		t.Error("坏活动下一轮仍应报错")
	}
	if got := f.sqlCount(t, `SELECT COUNT(*) FROM outbox WHERE tag='frozen'`); got != 2 {
		t.Errorf("冻结告警重复: %d", got)
	}
}

// 低 ID 的归还一直失败时，后续划拨和归还仍能推进；绕回后重试低 ID，换进程也能确认已归还的库存。
func TestResumeTransfersBeyondFirstHundred(t *testing.T) {
	f := newFlashFixture(t)
	ctx := t.Context()
	now := time.Now()
	session, err := f.s.CreateFlashSession(ctx, &marketing.FlashSessionInput{
		StartAtMs: now.Add(time.Hour).UnixMilli(), EndAtMs: now.Add(2 * time.Hour).UnixMilli(), RegisterDeadlineMs: now.Add(30 * time.Minute).UnixMilli(),
	})
	if err != nil {
		t.Fatal(err)
	}
	for id := int64(1); id <= 102; id++ {
		status := "returning"
		if id == 101 {
			status = "allocating"
		}
		if _, err := f.s.db.ExecContext(ctx, `INSERT INTO flash_activity_sku (id,session_id,sku_id,shop_id,flash_price_cents,total,per_user_limit,status)
VALUES (?,?,?,9,123,10,1,?)`, id, session, id, status); err != nil {
			t.Fatal(err)
		}
	}
	// 前 100 条没有库存池，归还会持续失败。第 102 条已有库存池，可以归还。
	if err := f.inventory.Allocate(ctx, FlashAllocation{ActivitySKUID: 102, SKUID: 102, ShopID: 9, Total: 10}); err != nil {
		t.Fatal(err)
	}
	if err := f.s.Flash.ResumeTransfers(ctx); err == nil {
		t.Fatal("首轮应报告归还失败")
	}
	if f.inventory.normal != 990 || f.sqlCount(t, `SELECT COUNT(*) FROM flash_activity_sku WHERE (id=101 AND status='allocating') OR (id=102 AND status='returning')`) != 2 {
		t.Fatal("首轮不能处理第 101、102 条")
	}

	f.inventory.loseCloseResponse = true
	if err := f.s.Flash.ResumeTransfers(ctx); err == nil || !strings.Contains(err.Error(), "归还成功后响应丢失") {
		t.Fatalf("次轮应处理后两条并报告归还响应丢失: %v", err)
	}
	if f.inventory.normal != 990 || f.sqlCount(t, `SELECT COUNT(*) FROM flash_activity_sku WHERE id=101 AND status='pending'`) != 1 ||
		f.sqlCount(t, `SELECT COUNT(*) FROM flash_activity_sku WHERE id=102 AND status='returning'`) != 1 {
		t.Fatal("高 ID 应完成划拨和库存归还，丢失响应的归还仍待确认")
	}

	// 低 ID 的库存池恢复；第三轮应绕回，并保留其他归还失败。
	if err := f.inventory.Allocate(ctx, FlashAllocation{ActivitySKUID: 1, SKUID: 1, ShopID: 9, Total: 10}); err != nil {
		t.Fatal(err)
	}
	if err := f.s.Flash.ResumeTransfers(ctx); err == nil {
		t.Fatal("绕回后仍应报告其余归还失败")
	}
	if f.inventory.normal != 990 || f.sqlCount(t, `SELECT COUNT(*) FROM flash_activity_sku WHERE id=1 AND status='ended'`) != 1 {
		t.Fatal("绕回后低 ID 应完成归还")
	}

	// 模拟另一个进程当选：从数据库重放丢失响应的归还，不能再加一次普通库存。
	next := New(f.s.db, f.s.ids, f.log)
	next.Flash = NewFlash(next.db, next.ids, f.rdb, f.inventory, f.orders, f.risk, f.prefix, f.log)
	if err := next.Flash.ResumeTransfers(ctx); err == nil {
		t.Fatal("接任后仍应报告其余归还失败")
	}
	if f.inventory.normal != 990 || f.sqlCount(t, `SELECT COUNT(*) FROM flash_activity_sku WHERE id=102 AND status='ended'`) != 1 {
		t.Fatal("接任进程应确认高 ID 归还，且不能重复增加库存")
	}
}

// 一轮定时任务对每个活动连续转运到读空，积压超过单批 100 条也能在同一轮落库。
// 单轮时间上限调大到 1 分钟：机器负载高时一批 100 条可能就超过 8 秒，测试只验证“读空才停”，不依赖机器速度。
func TestFlashJobsDrainBacklogInOneRound(t *testing.T) {
	budget := flashTransferBudget
	flashTransferBudget = time.Minute
	t.Cleanup(func() { flashTransferBudget = budget })
	f := newFlashFixture(t)
	ctx := context.Background()
	id := f.active(t, 400, 1)
	for uid := int64(1); uid <= 350; uid++ {
		f.reserve(t, id, uid, 1)
	}
	if err := f.s.RunFlashJobs(ctx, "job"); err != nil {
		t.Fatal(err)
	}
	if got := f.sqlCount(t, `SELECT COUNT(*) FROM flash_reservation WHERE act_sku_id=?`, id); got != 350 {
		t.Errorf("一轮应转运全部 350 条预约: %d", got)
	}
}

// 排队超过 2 分钟的预约按预约号向订单服务核实：已建单、已失败按对应结果推进（失败回补名额）；
// 订单服务没有处理过（reserved 消息进了死信）时重发 reserved，2 分钟内不重复重发，排队超过 10 分钟记 Error 告警。
func TestFlashJobsSettleStaleQueued(t *testing.T) {
	f := newFlashFixture(t)
	ctx := context.Background()
	id := f.active(t, 10, 1)
	lost := f.reserve(t, id, 1, 1).Token
	created := f.reserve(t, id, 2, 1).Token
	failed := f.reserve(t, id, 3, 1).Token
	fresh := f.reserve(t, id, 4, 1).Token
	f.drain(t, id)
	f.orders.outcomes[created] = FlashOutcome{Status: "created", TradeNo: "T-STALE-1"}
	f.orders.outcomes[failed] = FlashOutcome{Status: "failed", Reason: "ITEM_UNAVAILABLE"}
	f.orders.outcomes[fresh] = FlashOutcome{Status: "failed", Reason: "ITEM_UNAVAILABLE"}
	if _, err := f.s.db.ExecContext(ctx, `UPDATE flash_reservation SET created_at=UTC_TIMESTAMP(3)-INTERVAL 3 MINUTE WHERE reservation_id IN (?,?)`, created, failed); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.db.ExecContext(ctx, `UPDATE flash_reservation SET created_at=UTC_TIMESTAMP(3)-INTERVAL 11 MINUTE WHERE reservation_id=?`, lost); err != nil {
		t.Fatal(err)
	}
	if err := f.s.RunFlashJobs(ctx, "job"); err != nil {
		t.Fatal(err)
	}
	state := `SELECT COUNT(*) FROM flash_reservation WHERE reservation_id=? AND status=? AND trade_no=? AND reason=? AND release_pending=FALSE`
	for _, c := range [][4]string{{created, "created", "T-STALE-1", ""}, {failed, "failed", "", "ITEM_UNAVAILABLE"}, {fresh, "queued", "", ""}, {lost, "queued", "", ""}} {
		if got := f.sqlCount(t, state, c[0], c[1], c[2], c[3]); got != 1 {
			t.Errorf("预约 %s 应为 %v", c[0], c[1:])
		}
	}
	if got := f.sqlCount(t, `SELECT reserved FROM flash_activity_sku WHERE id=?`, id); got != 3 {
		t.Errorf("失败的预约应退回活动配额: reserved=%d", got)
	}
	reserved := `SELECT COUNT(*) FROM outbox WHERE tag='reserved' AND JSON_UNQUOTE(JSON_EXTRACT(payload,'$.data.reservation_id'))=?`
	if got := f.sqlCount(t, reserved, lost); got != 2 {
		t.Errorf("订单服务无记录的预约应重发 reserved: %d", got)
	}
	if got := f.sqlCount(t, reserved, fresh); got != 1 {
		t.Errorf("未超时的预约不应重发: %d", got)
	}
	if !strings.Contains(f.logs.String(), "level=ERROR") || !strings.Contains(f.logs.String(), lost) {
		t.Errorf("超过 10 分钟仍未建单应记 Error 日志: %s", f.logs.String())
	}
	if err := f.s.RunFlashJobs(ctx, "job"); err != nil {
		t.Fatal(err)
	}
	if got := f.sqlCount(t, reserved, lost); got != 2 {
		t.Errorf("2 分钟内不应重复重发: %d", got)
	}
}

func (f *flashFixture) sessionOf(t *testing.T, id int64) int64 {
	t.Helper()
	return f.sqlCount(t, `SELECT session_id FROM flash_activity_sku WHERE id=?`, id)
}

func TestFlashConcurrentCreatedAndTerminalEvents(t *testing.T) {
	f := newFlashFixture(t)
	id := f.active(t, 40, 1)
	ctx := t.Context()
	for i := range 20 {
		uid := int64(100 + i)
		req := f.reserve(t, id, uid, 1)
		f.drain(t, id)
		trade := fmt.Sprintf("flash-concurrent-%d", i)
		terminal := "closed"
		if i%2 == 0 {
			terminal = "paid"
		}
		created := event(t, trade+"-created", "flashsale.created", orderEvent{TradeNo: trade, ReservationID: req.Token})
		result := event(t, trade+"-terminal", "order."+terminal, orderEvent{TradeNo: trade})
		var wg sync.WaitGroup
		start := make(chan struct{})
		for _, e := range []mq.Envelope{created, result} {
			wg.Go(func() {
				<-start
				if err := f.s.HandleEvent(ctx, e); err != nil {
					t.Error(err)
				}
			})
		}
		close(start)
		wg.Wait()
		res, err := f.s.GetFlashReservation(ctx, &marketing.FlashReservationReq{ActivitySkuId: id, UserId: uid, ReservationId: req.Token})
		if err != nil || res.GetStatus() != terminal {
			t.Fatalf("预约未收敛至 %s: %v %v", terminal, res, err)
		}
	}
}

func TestFlashReconcileFreezesIncompleteRecord(t *testing.T) {
	f := newFlashFixture(t)
	ctx := t.Context()
	id := f.active(t, 10, 1)
	req := f.reserve(t, id, 7, 1)
	f.drain(t, id)
	if err := f.rdb.HSet(ctx, f.s.Flash.keys(id)[3], req.Token, `{"user_id":"7","qty":1}`).Err(); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		result, err := f.s.Flash.ReconcileFlash(ctx, id)
		if err != nil || result.Status != "frozen" {
			t.Fatalf("损坏预约未冻结: %+v %v", result, err)
		}
	}
	if f.sqlCount(t, `SELECT COUNT(*) FROM outbox WHERE tag='frozen'`) != 1 {
		t.Fatal("应当仅生成一次冻结告警")
	}
	if state, err := f.rdb.HGet(ctx, f.s.Flash.keys(id)[0], "state").Result(); err != nil || state != "frozen" {
		t.Fatalf("Redis 入口未冻结: %s %v", state, err)
	}
}

func TestFlashReconcileFreezesChangedAddress(t *testing.T) {
	f := newFlashFixture(t)
	ctx := t.Context()
	id := f.active(t, 10, 1)
	req := f.reserve(t, id, 7, 1)
	f.drain(t, id)
	key := f.s.Flash.keys(id)[3]
	raw, err := f.rdb.HGet(ctx, key, req.Token).Result()
	if err != nil {
		t.Fatal(err)
	}
	var record flashPayload
	if err := json.Unmarshal([]byte(raw), &record); err != nil {
		t.Fatal(err)
	}
	record.AddressID++
	revised, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.rdb.HSet(ctx, key, req.Token, string(revised)).Err(); err != nil {
		t.Fatal(err)
	}
	result, err := f.s.Flash.ReconcileFlash(ctx, id)
	if err != nil || result.Status != "frozen" || f.sqlCount(t, `SELECT COUNT(*) FROM outbox WHERE tag='frozen'`) != 1 {
		t.Fatalf("持久化地址不一致需冻结: %+v %v", result, err)
	}
}
