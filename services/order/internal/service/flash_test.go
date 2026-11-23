package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	inventory "github.com/Zesadv7/voyacart-agent/api/gen/inventory"
	order "github.com/Zesadv7/voyacart-agent/api/gen/order"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/idgen"
	"github.com/Zesadv7/voyacart-agent/pkg/mq"
)

const missingAddress int64 = 99

func flashEvent(rid string, sku, address int64, qty int32) mq.Envelope {
	data, err := json.Marshal(map[string]any{
		"reservation_id": rid, "activity_sku_id": "88", "sku_id": fmt.Sprint(sku), "shop_id": "10", "user_id": fmt.Sprint(buyer),
		"address_id": fmt.Sprint(address), "flash_price_cents": "4900", "qty": qty, "stock_source": "flash", "payment_timeout_seconds": 300,
	})
	if err != nil {
		panic(err)
	}
	return mq.Envelope{EventType: "flashsale.reserved", Data: data}
}

func rid(n int) string { return fmt.Sprintf("%064x", n) }

// flashOutcomes 秒杀结果事件：tag → 载荷列表。
func flashOutcomes(t *testing.T, f *checkoutFixture) map[string][]map[string]string {
	t.Helper()
	shard := f.s.router.ByBuyer(buyer)
	rows, err := shard.DB.Query(`SELECT tag, JSON_EXTRACT(payload, '$.data') FROM outbox WHERE topic='vc_flash' ORDER BY seq`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string][]map[string]string{}
	for rows.Next() {
		var tag string
		var data []byte
		var m map[string]string
		if err := rows.Scan(&tag, &data); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(data, &m); err != nil {
			t.Fatal(err)
		}
		out[tag] = append(out[tag], m)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// 秒杀预约建单：秒杀价 × 数量、未满 99 元收运费 8 元、5 分钟支付期限、订单行标记 flash、活动池预占；
// 建单与 flashsale.created 同事务，重复投递只建一单、只发一次结果。
func TestFlashReservedCreatesTrade(t *testing.T) {
	f := newCheckout(t)
	ctx := context.Background()
	start := time.Now()
	for range 2 {
		if err := f.s.HandleEvent(ctx, flashEvent(rid(1), 1, 1, 1)); err != nil {
			t.Fatal(err)
		}
	}
	trade, err := f.s.findByRequest(ctx, f.s.router.ByBuyer(buyer).DB, f.s.router.ByBuyer(buyer).Table("trade"), buyer, rid(1))
	if err != nil || trade == nil {
		t.Fatalf("trade = %+v, %v", trade, err)
	}
	created := trade.GetTrade()
	if created.GetPayCents() != 4900+800 || len(created.GetOrders()) != 1 || created.GetOrders()[0].GetShopName() != "声学工坊" {
		t.Fatalf("交易 = %+v", created)
	}
	deadline := time.UnixMilli(created.GetPayDeadlineMs())
	if deadline.Before(start.Add(5*time.Minute-time.Second)) || deadline.After(time.Now().Add(5*time.Minute+time.Second)) {
		t.Fatalf("支付期限 = %v，应为 5 分钟", deadline)
	}
	if len(f.stock.lastItems) != 1 || f.stock.lastItems[0].GetActSkuId() != 88 || f.stock.lastItems[0].GetQuantity() != 1 {
		t.Fatalf("预占 = %+v，应从活动池 88 预占", f.stock.lastItems)
	}
	if expiry := time.UnixMilli(f.stock.lastExpiry); expiry.After(time.Now().Add(10*time.Minute + time.Second)) {
		t.Fatalf("预占过期 = %v，应为支付期限后 5 分钟", expiry)
	}
	shard := f.s.router.ByBuyer(buyer)
	var source, stockSource, title string
	var price int64
	var receiver []byte
	if err := shard.DB.QueryRow(`SELECT t.source, i.stock_source, i.title, i.price_cents, o.receiver FROM `+shard.Table("trade")+` t
JOIN `+shard.Table("shop_order")+` o ON o.trade_no=t.trade_no JOIN `+shard.Table("order_item")+` i ON i.order_no=o.order_no WHERE t.trade_no=?`, created.GetTradeNo()).
		Scan(&source, &stockSource, &title, &price, &receiver); err != nil {
		t.Fatal(err)
	}
	if source != "flash" || stockSource != "flash" || title != "商品1" || price != 4900 {
		t.Fatalf("source=%s stock_source=%s title=%s price=%d", source, stockSource, title, price)
	}
	if plain, err := f.box.Open(receiver, receiverAAD(buyer)); err != nil || !strings.Contains(plain, "世纪大道 1 号") {
		t.Fatalf("收货地址 = %q, %v", plain, err)
	}
	outcomes := flashOutcomes(t, f)
	if len(outcomes["created"]) != 1 || outcomes["created"][0]["reservation_id"] != rid(1) || outcomes["created"][0]["trade_no"] != created.GetTradeNo() || len(outcomes["failed"]) != 0 {
		t.Fatalf("结果事件 = %v", outcomes)
	}
	// 满 99 元包邮：3 件 × 49 元。
	if err := f.s.HandleEvent(ctx, flashEvent(rid(2), 1, 1, 3)); err != nil {
		t.Fatal(err)
	}
	if trade, err := f.s.findByRequest(ctx, shard.DB, shard.Table("trade"), buyer, rid(2)); err != nil || trade.GetTrade().GetPayCents() != 14700 {
		t.Fatalf("包邮 = %+v, %v", trade, err)
	}
}

// 重试也不会成功的情况写 flashsale.failed（营销据此退回名额），重复投递只发一次；载荷不合法转死信。
func TestFlashReservedFailures(t *testing.T) {
	f := newCheckout(t)
	ctx := context.Background()
	cases := []struct {
		rid    string
		event  mq.Envelope
		reason string
	}{
		{rid(11), flashEvent(rid(11), 9, 1, 1), "ITEM_UNAVAILABLE"},
		{rid(12), flashEvent(rid(12), 1, missingAddress, 1), "ADDRESS_UNAVAILABLE"},
	}
	for _, c := range cases {
		for range 2 {
			if err := f.s.HandleEvent(ctx, c.event); err != nil {
				t.Fatalf("%s: %v", c.reason, err)
			}
		}
	}
	f.stock.short = true
	for range 2 {
		if err := f.s.HandleEvent(ctx, flashEvent(rid(13), 1, 1, 1)); err != nil {
			t.Fatalf("活动池不足: %v", err)
		}
	}
	f.stock.short = false
	outcomes := flashOutcomes(t, f)
	want := map[string]string{rid(11): "ITEM_UNAVAILABLE", rid(12): "ADDRESS_UNAVAILABLE", rid(13): "STOCK_POOL"}
	if len(outcomes["failed"]) != 3 || len(outcomes["created"]) != 0 {
		t.Fatalf("结果事件 = %v", outcomes)
	}
	for _, m := range outcomes["failed"] {
		if want[m["reservation_id"]] != m["reason"] {
			t.Fatalf("失败事件 = %v", m)
		}
	}
	// 已判定失败的预约再次投递时活动池恢复，也不会建单。
	if err := f.s.HandleEvent(ctx, flashEvent(rid(13), 1, 1, 1)); err != nil {
		t.Fatal(err)
	}
	shard := f.s.router.ByBuyer(buyer)
	var trades int
	if err := shard.DB.QueryRow(`SELECT COUNT(*) FROM ` + shard.Table("trade")).Scan(&trades); err != nil || trades != 0 {
		t.Fatalf("失败的预约不应建单: %d, %v", trades, err)
	}
	for name, data := range map[string]string{
		"格式":     `{`,
		"预约号":    `{"reservation_id":"x","activity_sku_id":"88","sku_id":"1","user_id":"7","address_id":"1","flash_price_cents":"4900","qty":1,"stock_source":"flash","payment_timeout_seconds":300}`,
		"数量":     `{"reservation_id":"` + rid(20) + `","activity_sku_id":"88","sku_id":"1","user_id":"7","address_id":"1","flash_price_cents":"4900","qty":0,"stock_source":"flash","payment_timeout_seconds":300}`,
		"库存来源":   `{"reservation_id":"` + rid(20) + `","activity_sku_id":"88","sku_id":"1","user_id":"7","address_id":"1","flash_price_cents":"4900","qty":1,"stock_source":"normal","payment_timeout_seconds":300}`,
		"支付期限":   `{"reservation_id":"` + rid(20) + `","activity_sku_id":"88","sku_id":"1","user_id":"7","address_id":"1","flash_price_cents":"4900","qty":1,"stock_source":"flash","payment_timeout_seconds":0}`,
		"价格非字符串": `{"reservation_id":"` + rid(20) + `","activity_sku_id":"88","sku_id":"1","user_id":"7","address_id":"1","flash_price_cents":4900,"qty":1,"stock_source":"flash","payment_timeout_seconds":300}`,
	} {
		if err := f.s.HandleEvent(ctx, mq.Envelope{EventType: "flashsale.reserved", Data: json.RawMessage(data)}); !errors.Is(err, mq.ErrPermanent) {
			t.Fatalf("%s 应转入死信: %v", name, err)
		}
	}
}

// 同一预约并发投递：只建一单、只发一次 created；库存调用失败（结果未知）返回错误由消息重投，不写失败结果。
func TestFlashReservedConcurrentAndRetry(t *testing.T) {
	f := newCheckout(t)
	ctx := context.Background()
	var wg sync.WaitGroup
	errsOut := make([]error, 4)
	for i := range errsOut {
		wg.Go(func() { errsOut[i] = f.s.HandleEvent(ctx, flashEvent(rid(31), 1, 1, 1)) })
	}
	wg.Wait()
	for _, err := range errsOut {
		if err != nil && !errors.Is(err, errIdemRace) {
			t.Fatalf("并发投递 = %v", errsOut)
		}
	}
	shard := f.s.router.ByBuyer(buyer)
	var trades int
	if err := shard.DB.QueryRow(`SELECT COUNT(*) FROM ` + shard.Table("trade")).Scan(&trades); err != nil || trades != 1 {
		t.Fatalf("并发投递建了 %d 单, %v", trades, err)
	}
	if outcomes := flashOutcomes(t, f); len(outcomes["created"]) != 1 || len(outcomes["failed"]) != 0 {
		t.Fatalf("结果事件 = %v", outcomes)
	}
	f.stock.fail = true
	if err := f.s.HandleEvent(ctx, flashEvent(rid(32), 1, 1, 1)); err == nil || errors.Is(err, mq.ErrPermanent) {
		t.Fatalf("库存结果未知应可重试: %v", err)
	}
	f.stock.fail = false
	if outcomes := flashOutcomes(t, f); len(outcomes["failed"]) != 0 {
		t.Fatalf("结果未知不应判定失败: %v", outcomes)
	}
	if err := f.s.HandleEvent(ctx, flashEvent(rid(32), 1, 1, 1)); err != nil {
		t.Fatal(err)
	}
	if outcomes := flashOutcomes(t, f); len(outcomes["created"]) != 2 {
		t.Fatalf("重投后应建单: %v", outcomes)
	}
}

// poolStock 按交易号幂等的活动池替身（与 inventory.Reserve 语义一致）：同一交易号重复预占直接成功，
// 已释放的交易号再预占返回幂等冲突；loseNext 模拟预占已提交但响应丢失（调用方看到超时）。
type poolStock struct {
	mu       sync.Mutex
	left     int32
	held     map[string]int32
	released map[string]bool
	loseNext bool
	trades   []string
}

func (p *poolStock) Reserve(_ context.Context, req *inventory.ReserveReq) (*inventory.ReserveResult_, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	trade, qty := req.GetTradeNo(), req.GetItems()[0].GetQuantity()
	p.trades = append(p.trades, trade)
	if p.released[trade] {
		return nil, errs.IdempotencyReused
	}
	if _, ok := p.held[trade]; ok {
		return &inventory.ReserveResult_{Ok: true}, nil
	}
	if p.left < qty {
		return &inventory.ReserveResult_{Ok: false, InsufficientSkuIds: []int64{req.GetItems()[0].GetSkuId()}}, nil
	}
	p.left -= qty
	p.held[trade] = qty
	if p.loseNext {
		p.loseNext = false
		return nil, context.DeadlineExceeded
	}
	return &inventory.ReserveResult_{Ok: true}, nil
}

func (p *poolStock) Release(_ context.Context, req *inventory.ReserveReq) (*inventory.ChangeResult_, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if qty, ok := p.held[req.GetTradeNo()]; ok {
		p.left += qty
		delete(p.held, req.GetTradeNo())
		p.released[req.GetTradeNo()] = true
	}
	return &inventory.ChangeResult_{Ok: true}, nil
}

// 活动池只剩 1 件：第一次投递预占已提交但响应超时，消息重投必须沿用同一交易号命中上次的预占并建单，
// 不能换新交易号再占一次而被判活动池不足。交易号带买家基因，按单号路由回买家分片。
// 预占过期被库存兜底释放后再重投，同一交易号已不能再预占，判定失败 STOCK_POOL 让营销退回名额。
func TestFlashRedeliveryReusesTradeNo(t *testing.T) {
	f := newCheckout(t)
	ctx := context.Background()
	pool := &poolStock{left: 1, held: map[string]int32{}, released: map[string]bool{}, loseNext: true}
	f.s.stock = pool
	if err := f.s.HandleEvent(ctx, flashEvent(rid(41), 1, 1, 1)); err == nil || errors.Is(err, mq.ErrPermanent) {
		t.Fatalf("预占响应丢失应返回可重试错误: %v", err)
	}
	if err := f.s.HandleEvent(ctx, flashEvent(rid(41), 1, 1, 1)); err != nil {
		t.Fatal(err)
	}
	outcomes := flashOutcomes(t, f)
	if len(outcomes["created"]) != 1 || len(outcomes["failed"]) != 0 {
		t.Fatalf("重投应命中上次预占并建单: 结果事件 = %v, 预占交易号 = %v", outcomes, pool.trades)
	}
	tradeNo := outcomes["created"][0]["trade_no"]
	if len(pool.trades) != 2 || pool.trades[0] != pool.trades[1] || pool.trades[0] != tradeNo || pool.left != 0 || len(pool.held) != 1 {
		t.Fatalf("两次投递应使用同一交易号且只占一件: trades=%v created=%s left=%d", pool.trades, tradeNo, pool.left)
	}
	shard, err := f.s.router.ByNo(tradeNo)
	if err != nil || shard.Index != idgen.Gene(buyer) {
		t.Fatalf("交易号 %s 应路由到买家分片 %d: %+v %v", tradeNo, idgen.Gene(buyer), shard.Index, err)
	}

	pool.left, pool.loseNext = 1, true
	if err := f.s.HandleEvent(ctx, flashEvent(rid(42), 1, 1, 1)); err == nil {
		t.Fatal("预占响应丢失应返回错误")
	}
	stale := pool.trades[len(pool.trades)-1]
	if _, err := pool.Release(ctx, &inventory.ReserveReq{TradeNo: stale}); err != nil {
		t.Fatal(err)
	}
	if err := f.s.HandleEvent(ctx, flashEvent(rid(42), 1, 1, 1)); err != nil {
		t.Fatal(err)
	}
	outcomes = flashOutcomes(t, f)
	if len(outcomes["failed"]) != 1 || outcomes["failed"][0]["reservation_id"] != rid(42) || outcomes["failed"][0]["reason"] != "STOCK_POOL" {
		t.Fatalf("过期释放后重投应判定失败: %v", outcomes)
	}
	if pool.trades[len(pool.trades)-1] != stale || pool.left != 1 {
		t.Fatalf("过期释放后不应换交易号再占活动池: trades=%v left=%d", pool.trades, pool.left)
	}
}

// 营销对排队过久的预约按预约号核实结局：已建单返回 created 与交易号，已判定失败返回 failed 与原因，
// 订单服务没有处理过（reserved 消息进了死信或尚未到达）返回 unknown。
func TestGetFlashOutcome(t *testing.T) {
	f := newCheckout(t)
	ctx := context.Background()
	if err := f.s.HandleEvent(ctx, flashEvent(rid(52), 1, 1, 1)); err != nil {
		t.Fatal(err)
	}
	if err := f.s.HandleEvent(ctx, flashEvent(rid(53), 9, 1, 1)); err != nil {
		t.Fatal(err)
	}
	created := flashOutcomes(t, f)["created"]
	if len(created) != 1 {
		t.Fatalf("应建一单: %v", created)
	}
	for r, want := range map[string][3]string{
		rid(51): {"unknown", "", ""},
		rid(52): {"created", created[0]["trade_no"], ""},
		rid(53): {"failed", "", "ITEM_UNAVAILABLE"},
	} {
		got, err := f.s.GetFlashOutcome(ctx, &order.FlashOutcomeReq{ReservationId: r, BuyerId: buyer})
		if err != nil || [3]string{got.GetStatus(), got.GetTradeNo(), got.GetReason()} != want {
			t.Errorf("%s: got %+v %v, want %v", r, got, err, want)
		}
	}
	for _, req := range []*order.FlashOutcomeReq{{ReservationId: "x", BuyerId: buyer}, {ReservationId: rid(52), BuyerId: 0}} {
		if _, err := f.s.GetFlashOutcome(ctx, req); !errs.Is(err, errs.Invalid("")) {
			t.Errorf("参数不合法应拒绝: %+v %v", req, err)
		}
	}
}
