package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	inventory "github.com/Zesadv7/voyacart-agent/api/gen/inventory"
	order "github.com/Zesadv7/voyacart-agent/api/gen/order"
	"github.com/Zesadv7/voyacart-agent/api/gen/payment"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/idgen"
	"github.com/Zesadv7/voyacart-agent/pkg/mq"
	"github.com/Zesadv7/voyacart-agent/pkg/sharding"
	"github.com/Zesadv7/voyacart-agent/pkg/testkit"
)

type fakeStock struct {
	mu         sync.Mutex // 并发投递的测试会同时调用
	reserved   map[string]bool
	released   map[string]bool
	fail       bool
	reserveErr error
	lastItems  []*inventory.ReserveItem
	lastExpiry int64
	short      bool // 模拟库存（或秒杀活动池）不足
}

func (f *fakeStock) Reserve(_ context.Context, req *inventory.ReserveReq) (*inventory.ReserveResult_, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail {
		return nil, context.DeadlineExceeded
	}
	if f.reserveErr != nil {
		return nil, f.reserveErr
	}
	if f.short {
		return &inventory.ReserveResult_{Ok: false, InsufficientSkuIds: []int64{req.GetItems()[0].GetSkuId()}}, nil
	}
	f.lastItems, f.lastExpiry = req.GetItems(), req.GetExpiresAtMs()
	f.reserved[req.GetTradeNo()] = true
	return &inventory.ReserveResult_{Ok: true}, nil
}
func (f *fakeStock) Release(_ context.Context, req *inventory.ReserveReq) (*inventory.ChangeResult_, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.released[req.GetTradeNo()] = true
	return &inventory.ChangeResult_{Ok: true}, nil
}

const buyer int64 = 7

func newService(t *testing.T, stock *fakeStock) (*Service, *sql.DB, *sharding.Router) {
	t.Helper()
	db := testkit.MySQL(t, "../../migrations")
	ids, err := idgen.New(1)
	if err != nil {
		t.Fatal(err)
	}
	router, err := sharding.New([]*sql.DB{db}, 64)
	if err != nil {
		t.Fatal(err)
	}
	return New(router, ids, stock, func(context.Context, *payment.ByNoReq) (*payment.TradeCloseResult_, error) {
		return &payment.TradeCloseResult_{}, nil
	}), db, router
}

func createReq(key string) *order.CreateTradeReq {
	return &order.CreateTradeReq{BuyerId: buyer, IdempotencyKey: key, Receiver: []byte("sealed"), Shops: []*order.ShopInput{
		{ShopId: 10, ShippingCents: 500, Items: []*order.ItemInput{
			{SkuId: 1, SpuId: 100, Title: "耳机", PriceCents: 89900, Quantity: 1},
			{SkuId: 2, SpuId: 101, Title: "杯", PriceCents: 11800, Quantity: 2},
		}},
	}}
}

func TestCreateTradeIsIdempotent(t *testing.T) {
	stock := &fakeStock{reserved: map[string]bool{}, released: map[string]bool{}}
	s, _, _ := newService(t, stock)
	ctx := context.Background()
	first, err := s.CreateTrade(ctx, createReq("key-1"))
	if err != nil || !first.GetCreated() || first.GetTrade().GetPayCents() != 89900+23600+500 {
		t.Fatalf("first = %+v, %v", first, err)
	}
	second, err := s.CreateTrade(ctx, createReq("key-1"))
	if err != nil || !second.GetCreated() || second.GetTrade().GetTradeNo() != first.GetTrade().GetTradeNo() {
		t.Fatalf("second = %+v, %v", second, err)
	}
	if len(first.GetTrade().GetOrderNos()) != 1 {
		t.Fatalf("orderNos = %v", first.GetTrade().GetOrderNos())
	}
	// 不同幂等键创建不同交易单。
	other, err := s.CreateTrade(ctx, createReq("key-2"))
	if err != nil || other.GetTrade().GetTradeNo() == first.GetTrade().GetTradeNo() {
		t.Fatalf("other = %+v, %v", other, err)
	}
}

func TestCreateTradeRollsBackOnStockFailure(t *testing.T) {
	stock := &fakeStock{reserved: map[string]bool{}, released: map[string]bool{}, fail: true}
	s, _, _ := newService(t, stock)
	if _, err := s.CreateTrade(context.Background(), createReq("key-1")); err == nil {
		t.Fatal("库存下游超时应返回错误")
	}
}

// 库存不足的 details.sku_ids 必须是字符串：雪花 ID 超过 2^53，以数字跨 RPC 传到网关会丢精度（docs/platform/03 ID 一律为字符串）。
func TestInsufficientSkuIDsAreStrings(t *testing.T) {
	stock := &fakeStock{reserved: map[string]bool{}, released: map[string]bool{}, short: true}
	s, _, _ := newService(t, stock)
	req := createReq("short-1")
	req.Shops[0].Items = req.Shops[0].Items[:1]
	req.Shops[0].Items[0].SkuId = 1855000000000000123
	_, err := s.CreateTrade(context.Background(), req)
	e, ok := errs.As(err)
	if !ok || e.Code != "INVENTORY_INSUFFICIENT" {
		t.Fatalf("err = %v", err)
	}
	if ids, _ := e.Details["sku_ids"].([]string); len(ids) != 1 || ids[0] != "1855000000000000123" {
		t.Fatalf("sku_ids = %#v", e.Details["sku_ids"])
	}
}

func TestPaidCloseAndTransitions(t *testing.T) {
	stock := &fakeStock{reserved: map[string]bool{}, released: map[string]bool{}}
	s, _, _ := newService(t, stock)
	ctx := context.Background()
	created, err := s.CreateTrade(ctx, createReq("key-1"))
	if err != nil {
		t.Fatal(err)
	}
	tradeNo := created.GetTrade().GetTradeNo()
	orderNo := created.GetTrade().GetOrderNos()[0]
	// 同一支付单重复到达幂等。
	for range 2 {
		if err := s.markPaid(ctx, tradeNo, "P-1", created.GetTrade().GetPayCents(), time.Now().UTC()); err != nil {
			t.Fatal(err)
		}
	}
	// 另一笔支付单再次到账是重复扣款，不能静默确认。
	if err := s.markPaid(ctx, tradeNo, "P-2", created.GetTrade().GetPayCents(), time.Now().UTC()); !errors.Is(err, mq.ErrPermanent) {
		t.Fatalf("重复扣款应转人工核对: %v", err)
	}
	assertStatus(t, s, orderNo, statusPaid)
	// 发货 → 确认收货。
	if _, err := s.ShipOrder(ctx, &order.OrderRef{OrderNo: orderNo, BuyerId: buyer}); err != nil {
		t.Fatal(err)
	}
	assertStatus(t, s, orderNo, statusShipped)
	if _, err := s.ConfirmReceipt(ctx, &order.OrderRef{OrderNo: orderNo, BuyerId: buyer}); err != nil {
		t.Fatal(err)
	}
	assertStatus(t, s, orderNo, statusDone)
	if _, err := s.ConfirmReceipt(ctx, &order.OrderRef{OrderNo: orderNo, BuyerId: buyer}); err != nil {
		t.Fatalf("重复确认应幂等: %v", err)
	}
}

func TestCloseTradeReleasesStock(t *testing.T) {
	stock := &fakeStock{reserved: map[string]bool{}, released: map[string]bool{}}
	s, _, _ := newService(t, stock)
	ctx := context.Background()
	created, err := s.CreateTrade(ctx, createReq("key-1"))
	if err != nil {
		t.Fatal(err)
	}
	tradeNo := created.GetTrade().GetTradeNo()
	orderNo := created.GetTrade().GetOrderNos()[0]
	for range 2 {
		if _, err := s.CloseTrade(ctx, &order.TradeRefReq{TradeNo: tradeNo}); err != nil {
			t.Fatal(err)
		}
	}
	assertStatus(t, s, orderNo, statusClosed)
	if !stock.released[tradeNo] {
		t.Fatal("关单应释放库存")
	}
	// 关单后到账不改变状态，转人工退款核对。
	if err := s.markPaid(ctx, tradeNo, "P-late", created.GetTrade().GetPayCents(), time.Now().UTC()); !errors.Is(err, mq.ErrPermanent) {
		t.Fatalf("关单后到账应转人工核对: %v", err)
	}
	assertStatus(t, s, orderNo, statusClosed)
}

func TestCancelOrder(t *testing.T) {
	stock := &fakeStock{reserved: map[string]bool{}, released: map[string]bool{}}
	s, _, _ := newService(t, stock)
	ctx := context.Background()
	created, err := s.CreateTrade(ctx, createReq("key-1"))
	if err != nil {
		t.Fatal(err)
	}
	orderNo := created.GetTrade().GetOrderNos()[0]
	if _, err := s.CancelOrder(ctx, &order.OrderRef{OrderNo: orderNo, BuyerId: buyer}); err != nil {
		t.Fatal(err)
	}
	assertStatus(t, s, orderNo, statusClosed)
}

func assertStatus(t *testing.T, s *Service, orderNo, want string) {
	t.Helper()
	shard, err := s.router.ByNo(orderNo)
	if err != nil {
		t.Fatal(err)
	}
	var got string
	if err := shard.DB.QueryRowContext(context.Background(),
		"SELECT status FROM "+shard.Table("shop_order")+" WHERE order_no=?", orderNo).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("status = %s, want %s", got, want)
	}
}

var _ = time.Now
var _ = sql.ErrNoRows

// 同一 SKU 跨行/跨店须合并为一个预占项，否则重复主键导致预占失败。
func TestCreateTradeAggregatesDuplicateSku(t *testing.T) {
	stock := &fakeStock{reserved: map[string]bool{}, released: map[string]bool{}}
	s, _, _ := newService(t, stock)
	req := createReq("key-dup")
	req.Shops[0].Items = append(req.Shops[0].Items, &order.ItemInput{SkuId: 1, SpuId: 100, Title: "耳机", PriceCents: 89900, Quantity: 2})
	req.Shops = append(req.Shops, &order.ShopInput{ShopId: 11, Items: []*order.ItemInput{
		{SkuId: 1, SpuId: 100, Title: "耳机", PriceCents: 89900, Quantity: 1},
	}})
	if _, err := s.CreateTrade(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if len(stock.lastItems) != 2 {
		t.Fatalf("预占项数 = %d, want 2（sku1 与 sku2 各一）: %+v", len(stock.lastItems), stock.lastItems)
	}
	for _, it := range stock.lastItems {
		if it.GetSkuId() == 1 && it.GetQuantity() != 4 {
			t.Fatalf("sku1 数量 = %d, want 4", it.GetQuantity())
		}
	}
}

// 下游明确的业务错误须原样透传，不能伪装成结果未知。
func TestCreateTradePassesThroughBusinessError(t *testing.T) {
	stock := &fakeStock{reserved: map[string]bool{}, released: map[string]bool{}, reserveErr: errs.IdempotencyReused}
	s, _, _ := newService(t, stock)
	_, err := s.CreateTrade(context.Background(), createReq("key-err"))
	e, ok := errs.As(err)
	if !ok || e.Code != errs.IdempotencyReused.Code {
		t.Fatalf("err = %v, want IDEMPOTENCY_KEY_REUSED", err)
	}
}

// 已支付订单不可取消，返回冲突。
func TestCancelOrderPaidConflict(t *testing.T) {
	stock := &fakeStock{reserved: map[string]bool{}, released: map[string]bool{}}
	s, _, _ := newService(t, stock)
	ctx := context.Background()
	created, err := s.CreateTrade(ctx, createReq("key-paid"))
	if err != nil {
		t.Fatal(err)
	}
	tradeNo := created.GetTrade().GetTradeNo()
	if err := s.markPaid(ctx, tradeNo, "P-1", created.GetTrade().GetPayCents(), time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	orderNo := created.GetTrade().GetOrderNos()[0]
	_, err = s.CancelOrder(ctx, &order.OrderRef{OrderNo: orderNo, BuyerId: buyer})
	e, ok := errs.As(err)
	if !ok || e.Code != "CONFLICT" {
		t.Fatalf("err = %v, want CONFLICT", err)
	}
}

// 买家取消查到待付款后、加锁前支付先落定：closeTrade 必须返回冲突而不是“取消成功”；已关闭的交易重复取消幂等成功。
func TestBuyerCloseLosesToPayment(t *testing.T) {
	stock := &fakeStock{reserved: map[string]bool{}, released: map[string]bool{}}
	s, _, _ := newService(t, stock)
	ctx := context.Background()
	created, err := s.CreateTrade(ctx, createReq("key-race"))
	if err != nil {
		t.Fatal(err)
	}
	tradeNo := created.GetTrade().GetTradeNo()
	if err := s.markPaid(ctx, tradeNo, "P-race", created.GetTrade().GetPayCents(), time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	_, err = s.closeTrade(ctx, &order.TradeRefReq{TradeNo: tradeNo}, false, "buyer", "买家取消")
	if e, ok := errs.As(err); !ok || e.Code != "CONFLICT" {
		t.Fatalf("err = %v, want CONFLICT", err)
	}
	if _, err := s.CloseTrade(ctx, &order.TradeRefReq{TradeNo: tradeNo}); err != nil {
		t.Fatalf("超时关单遇到已付款应静默: %v", err)
	}
	closed, err := s.CreateTrade(ctx, createReq("key-closed"))
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := s.closeTrade(ctx, &order.TradeRefReq{TradeNo: closed.GetTrade().GetTradeNo()}, false, "buyer", "买家取消"); err != nil {
			t.Fatalf("重复取消应幂等: %v", err)
		}
	}
}

// 不存在的交易单支付到账返回 NotFound。
func TestMarkPaidMissingTradeNotFound(t *testing.T) {
	stock := &fakeStock{reserved: map[string]bool{}, released: map[string]bool{}}
	s, _, _ := newService(t, stock)
	missingNo := idgen.BizNo('T', 1, idgen.Gene(buyer))
	err := s.markPaid(context.Background(), missingNo, "P-1", 1, time.Now().UTC())
	if !errors.Is(err, errs.NotFound) {
		t.Fatalf("err = %v, want NOT_FOUND", err)
	}
}

// 关键状态迁移须同事务产出 outbox 事件。
func TestOutboxEvents(t *testing.T) {
	stock := &fakeStock{reserved: map[string]bool{}, released: map[string]bool{}}
	s, db, _ := newService(t, stock)
	ctx := context.Background()
	created, err := s.CreateTrade(ctx, createReq("key-evt"))
	if err != nil {
		t.Fatal(err)
	}
	tradeNo := created.GetTrade().GetTradeNo()
	assertEvent(t, db, "order.created", 1)
	assertEvent(t, db, "order.close_timeout", 1)
	// 关单产出 closed（用另一个交易，避免与状态冲突）。
	if _, err := s.CloseTrade(ctx, &order.TradeRefReq{TradeNo: tradeNo}); err != nil {
		t.Fatal(err)
	}
	assertEvent(t, db, "order.closed", 1)

	// paid 事件。
	created2, err := s.CreateTrade(ctx, createReq("key-evt-2"))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.markPaid(ctx, created2.GetTrade().GetTradeNo(), "P-evt", created2.GetTrade().GetPayCents(), time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	assertEvent(t, db, "order.paid", 1)
	var payload []byte
	if err := db.QueryRow(`SELECT payload FROM outbox WHERE JSON_EXTRACT(payload, '$.event_type')='order.paid'`).Scan(&payload); err != nil {
		t.Fatal(err)
	}
	var paid struct {
		Data struct {
			TradeNo   string `json:"trade_no"`
			BuyerID   string `json:"buyer_id"`
			PayCents  int64  `json:"pay_cents"`
			PaymentNo string `json:"payment_no"`
			Orders    []struct {
				OrderNo string `json:"order_no"`
				ShopID  string `json:"shop_id"`
			} `json:"orders"`
		} `json:"data"`
	}
	if err := json.Unmarshal(payload, &paid); err != nil {
		t.Fatal(err)
	}
	if paid.Data.TradeNo != created2.GetTrade().GetTradeNo() || paid.Data.BuyerID == "" || paid.Data.PaymentNo != "P-evt" || paid.Data.PayCents != created2.GetTrade().GetPayCents() || len(paid.Data.Orders) != len(created2.GetTrade().GetOrderNos()) || paid.Data.Orders[0].ShopID == "" {
		t.Fatalf("order.paid 载荷=%s", payload)
	}
}

func assertEvent(t *testing.T, db *sql.DB, eventType string, want int) {
	t.Helper()
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM outbox WHERE JSON_EXTRACT(payload, '$.event_type')=?`, eventType).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != want {
		t.Fatalf("event %s count = %d, want %d", eventType, n, want)
	}
}

func TestQueryTradeState(t *testing.T) {
	stock := &fakeStock{reserved: map[string]bool{}, released: map[string]bool{}}
	s, _, _ := newService(t, stock)
	ctx := context.Background()
	created, err := s.CreateTrade(ctx, createReq("key-state"))
	if err != nil {
		t.Fatal(err)
	}
	no := created.GetTrade().GetTradeNo()
	if state, err := s.QueryTradeState(ctx, no); err != nil || state != "pending" {
		t.Fatalf("state = %s, %v", state, err)
	}
	if err := s.markPaid(ctx, no, "P-1", created.GetTrade().GetPayCents(), time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if state, err := s.QueryTradeState(ctx, no); err != nil || state != "paid" {
		t.Fatalf("state = %s, %v", state, err)
	}
	missing := idgen.BizNo('T', 1, idgen.Gene(buyer))
	if _, err := s.QueryTradeState(ctx, missing); !errors.Is(err, errs.NotFound) {
		t.Fatalf("missing = %v", err)
	}
}

// 同一幂等键并发下单：只建一单，输掉的请求释放自己那份预占，赢家的预占保持不动。
func TestConcurrentSameKeyReleasesOnlyLoser(t *testing.T) {
	stock := &syncStock{reserved: map[string]bool{}, released: map[string]bool{}}
	s, _, _ := newService(t, &fakeStock{})
	s.stock = stock
	ctx := context.Background()
	results := make(chan *order.TradeResult_, 6)
	failures := make(chan error, 6)
	var group sync.WaitGroup
	for range 6 {
		group.Go(func() {
			res, err := s.CreateTrade(ctx, createReq("same-key"))
			if err != nil {
				failures <- err
				return
			}
			results <- res
		})
	}
	group.Wait()
	close(results)
	close(failures)
	for err := range failures {
		t.Fatal(err)
	}
	winner := ""
	for res := range results {
		if winner == "" {
			winner = res.GetTrade().GetTradeNo()
		}
		if res.GetTrade().GetTradeNo() != winner {
			t.Fatalf("同一幂等键建了多单: %s / %s", winner, res.GetTrade().GetTradeNo())
		}
	}
	stock.mu.Lock()
	defer stock.mu.Unlock()
	if stock.released[winner] {
		t.Fatal("赢家订单的预占被释放")
	}
	for trade := range stock.reserved {
		if trade != winner && !stock.released[trade] {
			t.Fatalf("输家预占 %s 未释放", trade)
		}
	}
}

type syncStock struct {
	mu       sync.Mutex
	reserved map[string]bool
	released map[string]bool
}

func (f *syncStock) Reserve(_ context.Context, req *inventory.ReserveReq) (*inventory.ReserveResult_, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reserved[req.GetTradeNo()] = true
	return &inventory.ReserveResult_{Ok: true}, nil
}

func (f *syncStock) Release(_ context.Context, req *inventory.ReserveReq) (*inventory.ChangeResult_, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.released[req.GetTradeNo()] = true
	return &inventory.ChangeResult_{Ok: true}, nil
}

// rowLockStock 预占成功后用另一条连接插入同一交易号与请求号的交易单但暂不提交，让 writeTrade 写交易单时等锁直到调用方超时；
// 调用方超时 300 毫秒后提交（模拟 COMMIT 已生效但响应丢失，交易单已落库）或回滚（没有落单）。
type rowLockStock struct {
	*fakeStock
	db     *sql.DB
	table  string
	key    string
	commit bool
	done   chan error
}

func (b *rowLockStock) Reserve(ctx context.Context, req *inventory.ReserveReq) (*inventory.ReserveResult_, error) {
	res, err := b.fakeStock.Reserve(ctx, req)
	if err != nil {
		return nil, err
	}
	tx, err := b.db.Begin()
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(fmt.Sprintf(`INSERT INTO %s (trade_no, buyer_id, status, total_cents, pay_cents, pay_deadline, idempotency_key, created_at)
VALUES (?, ?, 'pending_payment', 1, 1, UTC_TIMESTAMP(3), ?, UTC_TIMESTAMP(3))`, b.table), req.GetTradeNo(), buyer, b.key); err != nil {
		return nil, errors.Join(err, tx.Rollback())
	}
	go func() {
		<-ctx.Done()
		time.Sleep(300 * time.Millisecond)
		if b.commit {
			b.done <- tx.Commit()
			return
		}
		b.done <- tx.Rollback()
	}()
	return res, nil
}

// 调用方在落单期间超时（网关传来 3 秒截止时间）：复查与补偿不能沿用已取消的 ctx。
// 交易单没有落库时立即退回本次预占与锁券；交易单其实已落库时返回该单，预占与锁券保持不动。
func TestCreateTradeCallerTimeoutDuringWrite(t *testing.T) {
	for _, landed := range []bool{false, true} {
		t.Run(fmt.Sprintf("landed=%t", landed), func(t *testing.T) {
			f := newCheckout(t)
			shard := f.s.router.ByBuyer(buyer)
			key := fmt.Sprintf("timeout-%t", landed)
			lock := &rowLockStock{fakeStock: f.stock, db: shard.DB, table: shard.Table("trade"), key: key, commit: landed, done: make(chan error, 1)}
			f.s.stock = lock
			ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
			res, err := f.s.CreateTrade(ctx, f.twoShopReq(key))
			cancel()
			if blockErr := <-lock.done; blockErr != nil {
				t.Fatal(blockErr)
			}
			if len(f.stock.reserved) != 1 || len(f.coupons.locked) != 1 {
				t.Fatalf("预占 %v 锁券 %v", f.stock.reserved, f.coupons.locked)
			}
			var tradeNo string
			for trade := range f.stock.reserved {
				tradeNo = trade
			}
			if landed {
				if err != nil || res.GetTrade().GetTradeNo() != tradeNo || f.stock.released[tradeNo] || f.coupons.unlocked[tradeNo] {
					t.Fatalf("已落库的交易应返回该单并保留预占与锁券: %+v, %v, 释放 %v 解锁 %v", res, err, f.stock.released, f.coupons.unlocked)
				}
				return
			}
			if err == nil || !f.stock.released[tradeNo] || !f.coupons.unlocked[tradeNo] {
				t.Fatalf("没有落单应立即退回预占与锁券: %v, 释放 %v 解锁 %v", err, f.stock.released, f.coupons.unlocked)
			}
		})
	}
}

// 库存预占超时（结果未知）：普通单的交易号只属于这次请求，立即按交易号释放可能已提交的预占；
// 买家重试会生成新交易号，旧预占不能等过期回收。
func TestCreateTradeReleasesOnReserveTimeout(t *testing.T) {
	s, _, _ := newService(t, &fakeStock{})
	pool := &poolStock{left: 5, held: map[string]int32{}, released: map[string]bool{}, loseNext: true}
	s.stock = pool
	if _, err := s.CreateTrade(context.Background(), createReq("reserve-timeout")); !errs.Is(err, errs.OutcomeUnknown) {
		t.Fatalf("err = %v", err)
	}
	if len(pool.trades) != 1 || !pool.released[pool.trades[0]] || len(pool.held) != 0 || pool.left != 5 {
		t.Fatalf("预占超时应立即释放: trades=%v held=%v left=%d", pool.trades, pool.held, pool.left)
	}
}

// 延迟关单消息丢失时，兜底扫描关闭超过截止 2 分钟的交易；未到期和已支付的不动。
func TestCloseOverdue(t *testing.T) {
	stock := &fakeStock{reserved: map[string]bool{}, released: map[string]bool{}}
	s, db, router := newService(t, stock)
	ctx := context.Background()
	overdue, err := s.CreateTrade(ctx, createReq("overdue"))
	if err != nil {
		t.Fatal(err)
	}
	fresh, err := s.CreateTrade(ctx, createReq("fresh"))
	if err != nil {
		t.Fatal(err)
	}
	paid, err := s.CreateTrade(ctx, createReq("paid"))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.markPaid(ctx, paid.GetTrade().GetTradeNo(), "P-1", paid.GetTrade().GetPayCents(), time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	table := router.ByBuyer(buyer).Table("trade")
	for _, no := range []string{overdue.GetTrade().GetTradeNo(), paid.GetTrade().GetTradeNo()} {
		if _, err := db.ExecContext(ctx, "UPDATE "+table+" SET pay_deadline=UTC_TIMESTAMP(3)-INTERVAL 3 MINUTE WHERE trade_no=?", no); err != nil {
			t.Fatal(err)
		}
	}
	n, err := s.CloseOverdue(ctx, 100)
	if err != nil || n != 1 {
		t.Fatalf("兜底关单 = %d, %v", n, err)
	}
	assertStatus(t, s, overdue.GetTrade().GetOrderNos()[0], statusClosed)
	assertStatus(t, s, fresh.GetTrade().GetOrderNos()[0], statusPending)
	assertStatus(t, s, paid.GetTrade().GetOrderNos()[0], statusPaid)
	if !stock.released[overdue.GetTrade().GetTradeNo()] {
		t.Fatal("兜底关单应释放库存")
	}
	if n, err := s.CloseOverdue(ctx, 100); err != nil || n != 0 {
		t.Fatalf("重复扫描 = %d, %v", n, err)
	}
}
