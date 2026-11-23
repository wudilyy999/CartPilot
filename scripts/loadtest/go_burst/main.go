// 仅在 vc-module-close 隔离 Compose 网络中运行的 Go 领域压测。
// 直接调用正常领域 RPC，模拟已登录的合成买家；不测公网入口和网关风控。
package main

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/inventory"
	"github.com/Zesadv7/voyacart-agent/api/gen/inventory/inventoryservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/marketing"
	"github.com/Zesadv7/voyacart-agent/api/gen/marketing/marketingservice"
	"github.com/Zesadv7/voyacart-agent/api/gen/order"
	"github.com/Zesadv7/voyacart-agent/api/gen/order/orderservice"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/idgen"
	"github.com/Zesadv7/voyacart-agent/pkg/pii"
	"github.com/Zesadv7/voyacart-agent/pkg/rpc"
	mysql "github.com/go-sql-driver/mysql"
	"github.com/redis/go-redis/v9"
)

const (
	firstSPU      int64 = 9500000
	firstSKU      int64 = 9600000
	firstBuyer    int64 = 9700000
	firstAddress  int64 = 9800000
	syntheticShop int64 = 920010
	catalogCount        = 3000
)

type bench struct {
	db        *sql.DB
	redis     *redis.Client
	inventory inventoryservice.Client
	marketing marketingservice.Client
	order     orderservice.Client
	run       string
}

func must(err error) {
	if err != nil {
		log.Fatal(err)
	}
}
func readSecret(name string) string {
	raw, err := os.ReadFile("/fixture/secrets/" + name)
	must(err)
	return strings.TrimSpace(string(raw))
}
func resolved(host string) string {
	addr, err := net.ResolveTCPAddr("tcp", host)
	must(err)
	return addr.String()
}

func open() *bench {
	cfg := mysql.NewConfig()
	cfg.User, cfg.Passwd, cfg.Net, cfg.Addr = "root", readSecret("mysql_root_password"), "tcp", "mysql:3306"
	cfg.ParseTime = true
	cfg.Timeout = 3 * time.Second
	db, err := sql.Open("mysql", cfg.FormatDSN())
	must(err)
	db.SetMaxOpenConns(4)
	var shop string
	must(db.QueryRow("SELECT name FROM product_db.shop WHERE id=?", syntheticShop).Scan(&shop))
	if shop != "验收样例店" {
		log.Fatal("未确认隔离合成店铺")
	}
	return &bench{
		db: db, redis: redis.NewClient(&redis.Options{Addr: "redis-core:6379"}),
		inventory: inventoryservice.MustNewClient("inventory", rpc.ClientOptions(resolved("inventory:8891"), 3*time.Second)...),
		marketing: marketingservice.MustNewClient("marketing", rpc.ClientOptions(resolved("marketing:8893"), 3*time.Second)...),
		order:     orderservice.MustNewClient("order", rpc.ClientOptions(resolved("order:8892"), 3*time.Second)...),
		run:       fmt.Sprintf("B%x", time.Now().UnixNano()),
	}
}
func emit(v any) {
	must(json.NewEncoder(os.Stdout).Encode(v))
}
func code(err error) string {
	if err == nil {
		return "ok"
	}
	if e, yes := errs.As(err); yes {
		return e.Code
	}
	return "rpc_error"
}

type sample struct {
	MS   float64 `json:"ms"`
	Code string  `json:"code"`
}
type result struct {
	Case        string         `json:"case"`
	Concurrency int            `json:"concurrency"`
	Seconds     float64        `json:"seconds"`
	RPS         float64        `json:"rps"`
	P50         float64        `json:"p50_ms"`
	P95         float64        `json:"p95_ms"`
	P99         float64        `json:"p99_ms"`
	Codes       map[string]int `json:"codes"`
	Samples     []sample       `json:"samples"`
}

// 每轮并发从同一个屏障释放，单次请求沿用买家网关的 3 秒 RPC 等待预算。
func burst(name string, n int, action func(context.Context, int) string) result {
	rows := make([]sample, n)
	var ready, done sync.WaitGroup
	ready.Add(n)
	done.Add(n)
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		go func() {
			defer done.Done()
			ready.Done()
			<-start
			t := time.Now()
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			c := action(ctx, i)
			rows[i] = sample{float64(time.Since(t).Microseconds()) / 1000, c}
		}()
	}
	ready.Wait()
	t := time.Now()
	close(start)
	done.Wait()
	seconds := time.Since(t).Seconds()
	codes := map[string]int{}
	times := make([]float64, n)
	for i, r := range rows {
		codes[r.Code]++
		times[i] = r.MS
	}
	slices.Sort(times)
	percentile := func(p int) float64 { return times[(n*p+99)/100-1] }
	r := result{name, n, seconds, float64(n) / seconds, percentile(50), percentile(95), percentile(99), codes, rows}
	emit(r)
	return r
}

// 准备和收尾限并发，避免把这些操作混进被测阶段。
func bounded(n, parallel int, action func(context.Context, int) error) int {
	jobs := make(chan int)
	var wg sync.WaitGroup
	var mu sync.Mutex
	failed := 0
	for range parallel {
		wg.Go(func() {
			for i := range jobs {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				err := action(ctx, i)
				cancel()
				if err != nil {
					mu.Lock()
					failed++
					mu.Unlock()
				}
			}
		})
	}
	for i := 0; i < n; i++ {
		jobs <- i
	}
	close(jobs)
	wg.Wait()
	return failed
}
func (b *bench) seed() {
	key, err := hex.DecodeString(readSecret("pii_key"))
	must(err)
	mac, err := hex.DecodeString(readSecret("pii_mac_key"))
	must(err)
	box, err := pii.New(map[uint16][]byte{1: key}, 1, mac)
	must(err)
	tx, err := b.db.Begin()
	must(err)
	defer tx.Rollback()
	for i := 0; i < catalogCount; i++ {
		spu, sku := firstSPU+int64(i), firstSKU+int64(i)
		_, err = tx.Exec(`INSERT INTO product_db.spu(id,shop_id,category_id,title,brand,shipping_template_id,created_at,updated_at)
 VALUES (?,920010,920002,?,'并发合成',920001,UTC_TIMESTAMP(3),UTC_TIMESTAMP(3)) ON DUPLICATE KEY UPDATE id=id`, spu, fmt.Sprintf("并发合成商品 %04d", i))
		must(err)
		_, err = tx.Exec(`INSERT INTO product_db.spu_detail(spu_id,images,highlights,attributes,spec_dims)
 VALUES (?,JSON_ARRAY(),JSON_ARRAY(),JSON_ARRAY(),JSON_ARRAY()) ON DUPLICATE KEY UPDATE spu_id=spu_id`, spu)
		must(err)
		_, err = tx.Exec(`INSERT INTO product_db.sku(id,spu_id,shop_id,spec,spec_digest,price_cents,available,weight_g)
 VALUES (?,?,920010,JSON_OBJECT(),?,5000,10000,300) ON DUPLICATE KEY UPDATE id=id`, sku, spu, fmt.Sprintf("burst-%d", i))
		must(err)
		_, err = tx.Exec(`INSERT INTO inventory_db.sku_stock(sku_id,shop_id,available) VALUES (?,920010,10000) ON DUPLICATE KEY UPDATE sku_id=sku_id`, sku)
		must(err)
	}
	for i := 0; i < 1000; i++ {
		uid, addr := firstBuyer+int64(i), firstAddress+int64(i)
		phone := fmt.Sprintf("158002%05d", i)
		_, err = tx.Exec(`INSERT INTO user_db.user(id,phone_cipher,phone_digest,nickname,created_at,updated_at) VALUES (?,?,?,?,UTC_TIMESTAMP(3)-INTERVAL 30 DAY,UTC_TIMESTAMP(3)) ON DUPLICATE KEY UPDATE id=id`, uid, box.Seal(phone, "user.phone"), box.Digest(phone), "合成买家")
		must(err)
		_, err = tx.Exec(`INSERT INTO user_db.user_address(id,user_id,receiver_cipher,phone_cipher,phone_masked,region,detail_cipher,is_default,created_at,updated_at) VALUES (?,?,?,?,?,'上海市 浦东新区',?,1,UTC_TIMESTAMP(3),UTC_TIMESTAMP(3)) ON DUPLICATE KEY UPDATE id=id`, addr, uid, box.Seal("合成买家", "user.address.receiver"), box.Seal(phone, "user.address.phone"), "158****0000", box.Seal("隔离测试地址", "user.address.detail"))
		must(err)
	}
	must(tx.Commit())
	var catalog, users int
	must(b.db.QueryRow("SELECT COUNT(*) FROM product_db.spu WHERE id>=? AND id<? AND shop_id=920010 AND status='on_sale'", firstSPU, firstSPU+catalogCount).Scan(&catalog))
	must(b.db.QueryRow("SELECT COUNT(*) FROM user_db.user WHERE id>=? AND id<?", firstBuyer, firstBuyer+1000).Scan(&users))
	if catalog != catalogCount || users != 1000 {
		log.Fatal("合成数据不完整")
	}
	emit(map[string]any{"case": "seed", "catalog": catalog, "buyers": users})
}

func (b *bench) inventoryBurst(n int, hot bool) {
	ctx := context.Background()
	skuFor := func(i int) int64 {
		if hot {
			return firstSKU + int64(n/500)
		}
		return firstSKU + 100 + int64(i)
	}
	var initial int
	if hot {
		var available, reserved int
		must(b.db.QueryRow("SELECT available,reserved FROM inventory_db.sku_stock WHERE sku_id=?", skuFor(0)).Scan(&available, &reserved))
		if reserved != 0 {
			log.Fatal("上轮压测库存尚未释放")
		}
		initial = n * 60 / 100
		if available != initial {
			_, err := b.inventory.AdjustStock(ctx, &inventory.AdjustStockReq{ShopId: syntheticShop, SkuId: skuFor(0), Delta: int32(initial - available), Reason: "隔离压测容量设置", BizNo: b.run + "-adjust", Operator: "性能验收"})
			must(err)
		}
	}
	req := func(i int) *inventory.ReserveReq {
		return &inventory.ReserveReq{TradeNo: fmt.Sprintf("%s%04d", b.run, i), Items: []*inventory.ReserveItem{{SkuId: skuFor(i), Quantity: 1}}, ExpiresAtMs: time.Now().Add(10 * time.Minute).UnixMilli()}
	}
	name := "stock_spread"
	if hot {
		name = "stock_hot"
	}
	r := burst(name, n, func(ctx context.Context, i int) string {
		v, err := b.inventory.Reserve(ctx, req(i))
		if err != nil {
			return code(err)
		}
		if !v.GetOk() {
			return "insufficient"
		}
		return "reserved"
	})
	if r.Codes["rpc_error"] > 0 {
		time.Sleep(time.Second)
	}
	var actual int
	must(b.db.QueryRow("SELECT COUNT(*) FROM inventory_db.stock_reservation WHERE trade_no LIKE ? AND status=1", b.run+"%").Scan(&actual))
	expected := n
	if hot {
		expected = initial
	}
	emit(map[string]any{"case": name + "_check", "run": b.run, "reserved": actual, "expected": expected, "responses": r.Codes})
	if actual > expected {
		log.Fatal("预占超过容量")
	}
	b.cleanupStock(b.run, name)

	if hot {
		var a, reserved int
		must(b.db.QueryRow("SELECT available,reserved FROM inventory_db.sku_stock WHERE sku_id=?", skuFor(0)).Scan(&a, &reserved))
		if a != initial || reserved != 0 {
			log.Fatal("可售库存未恢复")
		}
	}
}

// 仅释放本轮合成业务号中实际仍处于预占态的行，丢失响应后读回同一个结果。
func (b *bench) cleanupStock(run, name string) {
	if !regexp.MustCompile(`^B[0-9a-f]{16}$`).MatchString(run) {
		log.Fatal("无效合成压测批次")
	}
	failures := 0
	for round := 0; round < 5; round++ {
		rows, err := b.db.Query("SELECT trade_no,sku_id,quantity FROM inventory_db.stock_reservation WHERE trade_no LIKE ? AND sku_id>=? AND sku_id<? AND status=1", run+"%", firstSKU, firstSKU+catalogCount)
		must(err)
		var reqs []*inventory.ReserveReq
		for rows.Next() {
			var trade string
			item := new(inventory.ReserveItem)
			must(rows.Scan(&trade, &item.SkuId, &item.Quantity))
			reqs = append(reqs, &inventory.ReserveReq{TradeNo: trade, Items: []*inventory.ReserveItem{item}})
		}
		must(rows.Err())
		must(rows.Close())
		if len(reqs) == 0 {
			emit(map[string]any{"case": name + "_cleanup", "rpc_errors": failures, "remaining_reservations": 0})
			return
		}
		failures += bounded(len(reqs), 16, func(ctx context.Context, i int) error { _, err := b.inventory.Release(ctx, reqs[i]); return err })
		time.Sleep(500 * time.Millisecond)
	}
	var left int
	must(b.db.QueryRow("SELECT COUNT(*) FROM inventory_db.stock_reservation WHERE trade_no LIKE ? AND status=1", run+"%").Scan(&left))
	emit(map[string]any{"case": name + "_cleanup", "rpc_errors": failures, "remaining_reservations": left})
	if left != 0 {
		log.Fatal("压测库存未释放")
	}
}

func (b *bench) checkoutBurst(n int, retry bool) {
	views := make([]*order.CheckoutView, n)
	create := func(ctx context.Context, i int) error {
		uid := firstBuyer + int64(i)
		v, err := b.order.CreateCheckout(ctx, &order.CreateCheckoutReq{BuyerId: uid, Source: "buy_now", Items: []*order.CheckoutItem{{SkuId: firstSKU + 1500 + int64(i), Quantity: 1}}, AddressId: new(firstAddress + int64(i))})
		if err == nil {
			views[i] = v
		}
		return err
	}
	burst("checkout_prepare", n, func(ctx context.Context, i int) string { return code(create(ctx, i)) })
	if failures := bounded(n, 24, func(ctx context.Context, i int) error {
		if views[i] != nil {
			return nil
		}
		return create(ctx, i)
	}); failures != 0 {
		log.Fatalf("结算预备仍有 %d 个失败", failures)
	}
	keys := func(i int) string { return fmt.Sprintf("%s%04d", b.run, i) }
	request := func(i int) *order.PlaceOrderReq {
		return &order.PlaceOrderReq{BuyerId: firstBuyer + int64(i), IdempotencyKey: keys(i), SessionId: views[i].GetId(), Version: views[i].GetVersion()}
	}
	burst("place_order", n, func(ctx context.Context, i int) string {
		v, err := b.order.PlaceOrder(ctx, request(i))
		if err != nil {
			return code(err)
		}
		if v.GetTrade() == nil {
			return "missing_trade"
		}
		return "created"
	})
	time.Sleep(time.Second)
	trades := make([]string, n)
	verify := func() (int, int) {
		unknown := bounded(n, 8, func(ctx context.Context, i int) error {
			uid := firstBuyer + int64(i)
			query := fmt.Sprintf("SELECT trade_no FROM order_db_0.trade_%02d WHERE buyer_id=? AND idempotency_key=?", uid%64)
			err := b.db.QueryRowContext(ctx, query, uid, keys(i)).Scan(&trades[i])
			if err == sql.ErrNoRows {
				return nil
			}
			return err
		})
		created := 0
		for _, v := range trades {
			if v != "" {
				created++
			}
		}
		return created, unknown
	}
	created, unknown := verify()
	emit(map[string]any{"case": "place_order_check", "run": b.run, "created": created, "expected": n, "lookup_errors": unknown})
	if retry {
		// 单独记录重试窗口；不把重试后结果计入前面的 3 秒突发成功率。
		started := time.Now()
		for round := 1; round <= 3 && created < n; round++ {
			failures := bounded(n, 24, func(ctx context.Context, i int) error {
				if trades[i] != "" {
					return nil
				}
				_, err := b.order.PlaceOrder(ctx, request(i))
				return err
			})
			created, unknown = verify()
			emit(map[string]any{"case": "place_order_retry_check", "run": b.run, "round": round, "created": created, "expected": n,
				"rpc_errors": failures, "lookup_errors": unknown, "elapsed_ms": time.Since(started).Milliseconds()})
		}
	}
	closedErrors := bounded(n, 24, func(ctx context.Context, i int) error {
		if trades[i] == "" {
			return nil
		}
		_, err := b.order.CloseTrade(ctx, &order.TradeRefReq{TradeNo: trades[i]})
		return err
	})
	emit(map[string]any{"case": "place_order_close", "close_errors": closedErrors})
}
func (b *bench) cleanupOrders() {
	var trades []string
	for shard := 0; shard < 64; shard++ {
		rows, err := b.db.Query(fmt.Sprintf("SELECT trade_no FROM order_db_0.trade_%02d WHERE buyer_id>=? AND buyer_id<? AND idempotency_key LIKE 'B%%' AND status='pending_payment'", shard), firstBuyer, firstBuyer+1000)
		must(err)
		for rows.Next() {
			var trade string
			must(rows.Scan(&trade))
			trades = append(trades, trade)
		}
		must(rows.Err())
		must(rows.Close())
	}
	fail := bounded(len(trades), 12, func(ctx context.Context, i int) error {
		_, err := b.order.CloseTrade(ctx, &order.TradeRefReq{TradeNo: trades[i]})
		return err
	})
	emit(map[string]any{"case": "recover_order_cleanup", "orders": len(trades), "close_errors": fail})
	if fail != 0 {
		log.Fatal("有合成订单尚未关单")
	}
}

func (b *bench) flashBurst(n int) {
	ctx := context.Background()
	start := time.Now().Add(8 * time.Second)
	session, err := b.marketing.CreateFlashSession(ctx, &marketing.FlashSessionInput{StartAtMs: start.UnixMilli(), EndAtMs: start.Add(25 * time.Minute).UnixMilli(), RegisterDeadlineMs: start.Add(-time.Second).UnixMilli(), CampaignTitle: new("隔离并发秒杀"), OperationId: new(b.run)})
	must(err)
	total := int32(n * 60 / 100)
	id, err := b.marketing.RegisterFlash(ctx, &marketing.FlashRegistration{SessionId: session, SkuId: firstSKU + int64(20+n/500), ShopId: syntheticShop, FlashPriceCents: 2000, Total: total, PerUserLimit: 1})
	must(err)
	_, err = b.marketing.DecideFlash(rpc.WithOperationsKey(ctx, readSecret("flash_operations_rpc_key")), &marketing.FlashDecision{Id: id, Approve: true})
	must(err)
	_, err = b.marketing.WarmupFlash(ctx, &marketing.ByIdReq{Id: id})
	must(err)
	time.Sleep(max(0, time.Until(start)) + 100*time.Millisecond)
	tokens := make([]*marketing.FlashToken, n)
	qualify := func(ctx context.Context, i int) error {
		// 合成测试人口：独立设备，模拟真实用户群共享测试网络；正常资格风控全部启用。
		v, err := b.marketing.IssueFlashToken(ctx, &marketing.FlashTokenReq{ActivitySkuId: id, UserId: firstBuyer + int64(i), AddressId: firstAddress + int64(i), DeviceId: fmt.Sprintf("synthetic-device-%d", i), Ip: fmt.Sprintf("198.18.%d.%d", i/500, (i/5)%100+1)})
		if err == nil {
			tokens[i] = v
		}
		return err
	}
	burst("flash_qualification", n, func(ctx context.Context, i int) string { return code(qualify(ctx, i)) })
	if failed := bounded(n, 24, func(ctx context.Context, i int) error {
		if tokens[i] != nil && tokens[i].GetExpiresAtMs() > time.Now().Add(5*time.Second).UnixMilli() {
			return nil
		}
		return qualify(ctx, i)
	}); failed != 0 {
		log.Fatalf("资格准备剩余 %d 个失败", failed)
	}
	for _, token := range tokens {
		if token.GetExpiresAtMs() < time.Now().Add(3*time.Second).UnixMilli() {
			log.Fatal("资格已经临期，不能进行有效压测")
		}
	}
	began := time.Now()
	burst("flash_reserve", n, func(ctx context.Context, i int) string {
		v, err := b.marketing.ReserveFlash(ctx, &marketing.FlashReserveReq{ActivitySkuId: id, UserId: firstBuyer + int64(i), Token: tokens[i].GetToken(), Qty: 1})
		if err != nil {
			return code(err)
		}
		return v.GetStatus()
	})
	held, err := b.redis.HLen(ctx, fmt.Sprintf("vc:fs:{%d}:records", id)).Result()
	must(err)
	expected := int64(total) - int64(total/100)
	if held > expected {
		log.Fatal("Redis 活动预扣超额")
	}
	var created, queued, failed int64
	var reserved, sold int64
	deadline := time.Now().Add(150 * time.Second)
	for {
		must(b.db.QueryRow(`SELECT COUNT(CASE WHEN status='created' THEN 1 END),COUNT(CASE WHEN status='queued' THEN 1 END),COUNT(CASE WHEN status='failed' THEN 1 END) FROM marketing_db.flash_reservation WHERE act_sku_id=?`, id).Scan(&created, &queued, &failed))
		must(b.db.QueryRow("SELECT reserved,sold FROM inventory_db.flash_stock WHERE act_sku_id=?", id).Scan(&reserved, &sold))
		emit(map[string]any{"case": "flash_progress", "activity_id": id, "elapsed_ms": time.Since(began).Milliseconds(), "accepted": held, "expected": expected, "created": created, "queued": queued, "failed": failed, "reserved": reserved, "sold": sold})
		if created+failed >= held || time.Now().After(deadline) {
			break
		}
		time.Sleep(time.Second)
	}
	emit(map[string]any{"case": "flash_check", "activity_id": id, "accepted": held, "expected": expected, "created": created, "failed": failed, "reserved": reserved, "sold": sold, "elapsed_ms": time.Since(began).Milliseconds()})
	if reserved+sold > expected {
		log.Fatal("数据库活动库存超额")
	}
	rows, err := b.db.Query("SELECT trade_no FROM marketing_db.flash_reservation WHERE act_sku_id=? AND status='created'", id)
	must(err)
	var trades []string
	for rows.Next() {
		var t string
		must(rows.Scan(&t))
		trades = append(trades, t)
	}
	must(rows.Err())
	must(rows.Close())
	closeErrors := bounded(len(trades), 24, func(ctx context.Context, i int) error {
		_, err := b.order.CloseTrade(ctx, &order.TradeRefReq{TradeNo: trades[i]})
		return err
	})
	emit(map[string]any{"case": "flash_close", "activity_id": id, "close_errors": closeErrors})
}

// 清理此前合成活动晚到的建单，始终通过正常关单接口。
func (b *bench) cleanupFlash() {
	rows, err := b.db.Query(`SELECT r.trade_no FROM marketing_db.flash_reservation r
JOIN marketing_db.flash_activity_sku a ON a.id=r.act_sku_id
WHERE a.shop_id=? AND a.sku_id IN (?,?) AND r.user_id>=? AND r.user_id<? AND r.status='created'`,
		syntheticShop, firstSKU+21, firstSKU+22, firstBuyer, firstBuyer+1000)
	must(err)
	var trades []string
	for rows.Next() {
		var trade string
		must(rows.Scan(&trade))
		trades = append(trades, trade)
	}
	must(rows.Err())
	must(rows.Close())
	fail := bounded(len(trades), 12, func(ctx context.Context, i int) error {
		_, err := b.order.CloseTrade(ctx, &order.TradeRefReq{TradeNo: trades[i]})
		return err
	})
	emit(map[string]any{"case": "recover_flash_cleanup", "orders": len(trades), "close_errors": fail})
	if fail != 0 {
		log.Fatal("有合成秒杀订单尚未关单")
	}
}

// 压测完全结束后，核对合成结算 SKU 对应的真实交易终态，回收未成单的孤立预占。
// 正在处理或已支付的交易始终跳过；业务运行期间由库存到期扫描负责。
func (b *bench) cleanupOrphans() {
	rows, err := b.db.Query(`SELECT r.trade_no,r.sku_id,r.quantity FROM inventory_db.stock_reservation r
JOIN inventory_db.sku_stock s ON s.sku_id=r.sku_id
WHERE s.shop_id=? AND r.sku_id>=? AND r.sku_id<? AND r.act_sku_id=0 AND r.status=1 AND r.trade_no LIKE 'T%'`,
		syntheticShop, firstSKU+1500, firstSKU+2500)
	must(err)
	var reqs []*inventory.ReserveReq
	for rows.Next() {
		var trade string
		item := new(inventory.ReserveItem)
		must(rows.Scan(&trade, &item.SkuId, &item.Quantity))
		reqs = append(reqs, &inventory.ReserveReq{TradeNo: trade, Items: []*inventory.ReserveItem{item}})
	}
	must(rows.Err())
	must(rows.Close())
	released, retained := 0, 0
	for _, req := range reqs {
		gene, err := idgen.ParseGene(req.TradeNo)
		must(err)
		var state string
		err = b.db.QueryRow(fmt.Sprintf("SELECT status FROM order_db_0.trade_%02d WHERE trade_no=?", gene), req.TradeNo).Scan(&state)
		if err != nil && err != sql.ErrNoRows {
			must(err)
		}
		if err == nil && state != "closed" {
			retained++
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		_, err = b.inventory.Release(ctx, req)
		cancel()
		must(err)
		released++
	}
	emit(map[string]any{"case": "recover_orphan_stock", "released": released, "retained": retained})
}

func main() {
	duration := flag.Duration("duration", time.Minute, "持续下单负载时长")
	which := flag.String("case", "", "seed, stock-hot, stock-spread, checkout, checkout-retry, flash, cleanup-stock, cleanup-orders, cleanup-flash, cleanup-orphans")
	run := flag.String("run", "", "仅用于清理指定合成压测批次")
	n := flag.Int("n", 500, "500 或 1000")
	flag.Parse()
	if *n != 500 && *n != 1000 {
		log.Fatal("只支持 500 或 1000 并发")
	}
	b := open()
	emit(map[string]any{"case": "start", "run": b.run, "scenario": *which, "concurrency": *n})
	defer b.db.Close()
	defer b.redis.Close()
	switch *which {
	case "seed":
		b.seed()
	case "stock-hot":
		b.inventoryBurst(*n, true)
	case "stock-spread":
		b.inventoryBurst(*n, false)
	case "cleanup-stock":
		b.cleanupStock(*run, "recovery_stock")
	case "cleanup-orders":
		b.cleanupOrders()
	case "cleanup-flash":
		b.cleanupFlash()
	case "cleanup-orphans":
		b.cleanupOrphans()
	case "checkout":
		b.checkoutBurst(*n, false)
	case "close-soak":
		if cleanup := b.closeSoak(*run); cleanup.remaining != 0 || cleanup.matched == 0 {
			log.Fatalf("本轮收尾未通过，匹配 %d 笔交易，残留 %d 笔", cleanup.matched, cleanup.remaining)
		}
	case "checkout-soak":
		b.soak(*n, *duration)
	case "checkout-retry":
		b.checkoutBurst(*n, true)
	case "flash":
		b.flashBurst(*n)
	default:
		log.Fatal("无效压测场景")
	}
}
