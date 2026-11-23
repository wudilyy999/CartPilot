package main

import (
	"context"
	"database/sql"
	_ "embed"
	"fmt"
	"log"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/order"
)

type checkoutObservation struct {
	buyer          int64
	prepare, place sample
	request        *order.PlaceOrderReq
	trade          string
}

func summarizeStage(name string, rows []sample, elapsed time.Duration) {
	if len(rows) == 0 {
		log.Fatalf("%s 缺少请求样本", name)
	}
	codes := map[string]int{}
	times := make([]float64, len(rows))
	for i, r := range rows {
		codes[r.Code]++
		times[i] = r.MS
	}
	slices.Sort(times)
	percentile := func(p int) float64 { return times[(len(times)*p+99)/100-1] }
	emit(map[string]any{"case": name, "requests": len(rows), "seconds": elapsed.Seconds(), "rps": float64(len(rows)) / elapsed.Seconds(), "p50_ms": percentile(50), "p95_ms": percentile(95), "p99_ms": percentile(99), "codes": codes})
}

// 维持固定数量的买家循环结算、下单。到时停止受理新一轮，等在途请求结束再逐笔查主库。
func (b *bench) soak(n int, duration time.Duration) {
	if duration < time.Second || duration > 10*time.Minute {
		log.Fatal("持续负载时长范围为 1 秒至 10 分钟")
	}
	byWorker := make([][]checkoutObservation, n)
	var ready, done sync.WaitGroup
	ready.Add(n)
	start := make(chan struct{})
	var until time.Time
	for i := range n {
		done.Go(func() {
			uid := firstBuyer + int64(i)
			ready.Done()
			<-start
			for seq := 0; time.Now().Before(until); seq++ {
				o := checkoutObservation{buyer: uid}
				began := time.Now()
				ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				view, err := b.order.CreateCheckout(ctx, &order.CreateCheckoutReq{BuyerId: uid, Source: "buy_now",
					Items: []*order.CheckoutItem{{SkuId: firstSKU + 1500 + int64(i), Quantity: 1}}, AddressId: new(firstAddress + int64(i))})
				cancel()
				o.prepare = sample{MS: float64(time.Since(began).Microseconds()) / 1000, Code: code(err)}
				if err == nil {
					o.request = &order.PlaceOrderReq{BuyerId: uid, SessionId: view.GetId(), Version: view.GetVersion(), IdempotencyKey: fmt.Sprintf("%s-%d-%d", b.run, i, seq)}
					ctx, stop := context.WithTimeout(context.Background(), 3*time.Second)
					began = time.Now()
					result, err := b.order.PlaceOrder(ctx, o.request)
					stop()
					o.place = sample{MS: float64(time.Since(began).Microseconds()) / 1000, Code: code(err)}
					if err == nil {
						o.trade = result.GetTrade().GetTradeNo()
						if o.trade == "" {
							log.Fatal("成功响应缺少交易号")
						}
					}
				}
				byWorker[i] = append(byWorker[i], o)
			}
		})
	}
	ready.Wait()
	began := time.Now()
	until = began.Add(duration)
	close(start)
	done.Wait()
	elapsed := time.Since(began)
	var prep, place []sample
	var placed []*checkoutObservation
	for _, rows := range byWorker {
		for i := range rows {
			o := &rows[i]
			prep = append(prep, o.prepare)
			if o.request != nil {
				place = append(place, o.place)
				placed = append(placed, o)
			}
		}
	}
	summarizeStage("sustained_prepare", prep, elapsed)
	summarizeStage("sustained_order", place, elapsed)
	type audit struct {
		Key      string   `json:"key"`
		Initial  sample   `json:"initial"`
		Primary  string   `json:"primary_trade,omitempty"`
		Attempts []string `json:"retry_results,omitempty"`
	}
	ledger := make([]audit, len(placed))
	recovered := make([]bool, len(placed))
	failures := bounded(len(placed), 16, func(ctx context.Context, i int) error {
		o := placed[i]
		q := fmt.Sprintf("SELECT trade_no FROM order_db_0.trade_%02d WHERE buyer_id=? AND idempotency_key=?", o.buyer%64)
		record := &ledger[i]
		record.Key = o.request.IdempotencyKey
		record.Initial = o.place
		var actual string
		for attempt := 0; ; attempt++ {
			err := b.db.QueryRowContext(ctx, q, o.buyer, o.request.IdempotencyKey).Scan(&actual)
			if err == nil {
				break
			}
			if err != sql.ErrNoRows || o.trade != "" || attempt == 3 {
				return err
			}
			result, err := b.order.PlaceOrder(ctx, o.request)
			record.Attempts = append(record.Attempts, code(err))
			if err == nil {
				if result.GetTrade().GetTradeNo() == "" {
					return fmt.Errorf("同键重试成功但缺少交易号")
				}
				o.trade = result.GetTrade().GetTradeNo()
			}
		}
		recovered[i] = len(record.Attempts) > 0
		record.Primary = actual
		if o.trade != "" && actual != o.trade {
			return fmt.Errorf("交易号与主库不一致")
		}
		o.trade = actual
		return nil
	})
	emit(map[string]any{"case": "sustained_request_audit", "run": b.run, "requests": ledger})
	recoveredCount := 0
	for _, ok := range recovered {
		if ok {
			recoveredCount++
		}
	}
	cleanup := b.closeSoak(b.run)
	emit(map[string]any{"case": "sustained_audit", "run": b.run, "concurrency": n, "target_seconds": duration.Seconds(), "placed_requests": len(placed), "same_key_recovered": recoveredCount, "audit_failures": failures, "close_failures": cleanup.initialFailures, "residual_trades": cleanup.remaining, "matched_trades": cleanup.matched})
	if failures != 0 || cleanup.remaining != 0 || cleanup.matched == 0 {
		log.Fatal("存在未核清合成订单或库存")
	}
}

//go:embed soak_audit.sql
var soakAuditSQL string

type stockAudit struct {
	Trade            string `json:"trade_no"`
	State            string `json:"trade_status"`
	SKU              int64  `json:"sku_id"`
	Expected         int    `json:"ordered"`
	Quantity         int    `json:"reserved_quantity"`
	Status           int    `json:"reservation_status"`
	ReserveAvailable int    `json:"reserve_available"`
	ReserveReserved  int    `json:"reserve_reserved"`
	ReserveSold      int    `json:"reserve_sold"`
	Available        int    `json:"release_available"`
	Reserved         int    `json:"release_reserved"`
	Sold             int    `json:"release_sold"`
}

func (r stockAudit) released() bool {
	return r.State == "closed" && r.Expected > 0 && r.Quantity == r.Expected && r.Status == 3 &&
		r.ReserveAvailable == -r.Expected && r.ReserveReserved == r.Expected && r.ReserveSold == 0 &&
		r.Available == r.Expected && r.Reserved == -r.Expected && r.Sold == 0
}

func (b *bench) soakStock(run string) ([]stockAudit, error) {
	var result []stockAudit
	for shard := range 64 {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		q := strings.ReplaceAll(soakAuditSQL, "{shard}", fmt.Sprintf("%02d", shard))
		rows, err := b.db.QueryContext(ctx, q, firstBuyer, firstBuyer+1000, run+"-%")
		if err != nil {
			cancel()
			return nil, err
		}
		for rows.Next() {
			var r stockAudit
			if err := rows.Scan(&r.Trade, &r.State, &r.SKU, &r.Expected, &r.Quantity, &r.Status, &r.ReserveAvailable, &r.ReserveReserved, &r.ReserveSold, &r.Available, &r.Reserved, &r.Sold); err != nil {
				rows.Close()
				cancel()
				return nil, err
			}
			result = append(result, r)
		}
		err = rows.Err()
		rows.Close()
		cancel()
		if err != nil {
			return nil, err
		}
	}
	return result, nil
}

type soakCleanup struct {
	initialFailures int
	matched         int
	remaining       int
}

func (b *bench) closeSoak(run string) soakCleanup {
	if !regexp.MustCompile(`^B[0-9a-f]{12,20}$`).MatchString(run) {
		log.Fatal("无效的持续压测轮次")
	}
	return reconcileSoak(run, func() []stockAudit {
		rows, err := b.soakStock(run)
		must(err)
		return rows
	}, func(ctx context.Context, trade string) error {
		_, err := b.order.CloseTrade(ctx, &order.TradeRefReq{TradeNo: trade})
		return err
	}, emit, time.Second)
}

// 每次按同一轮次重查。已关单的库存等待消费端修复；只对仍待付款的交易重试关单。
func reconcileSoak(run string, read func() []stockAudit, closeTrade func(context.Context, string) error, report func(any), delay time.Duration) soakCleanup {
	var result soakCleanup
	for attempt := 0; ; attempt++ {
		rows := read()
		pending := map[string]bool{}
		trades := map[string]bool{}
		unresolved := map[string]bool{}
		residual := []stockAudit{}
		for _, row := range rows {
			trades[row.Trade] = true
			if !row.released() {
				unresolved[row.Trade] = true
				residual = append(residual, row)
			}
			if row.State == "pending_payment" {
				pending[row.Trade] = true
			}
		}
		report(map[string]any{"case": "sustained_cleanup_audit", "run": run, "attempt": attempt, "pending": len(pending)})
		if len(residual) == 0 || attempt == 3 {
			report(map[string]any{"case": "sustained_cleanup_residual", "run": run, "trades": len(trades), "checked_skus": len(rows), "residual": residual})
			result.matched, result.remaining = len(trades), len(unresolved)
			return result
		}
		keys := make([]string, 0, len(pending))
		for no := range pending {
			keys = append(keys, no)
		}
		slices.Sort(keys)
		type outcome struct {
			Trade string `json:"trade_no"`
			Code  string `json:"code"`
		}
		results := make([]outcome, len(keys))
		failures := bounded(len(keys), 6, func(ctx context.Context, i int) error {
			err := closeTrade(ctx, keys[i])
			results[i] = outcome{keys[i], code(err)}
			return err
		})
		stage := "sustained_close_retry"
		if attempt == 0 {
			stage = "sustained_close_initial"
			result.initialFailures = failures
		}
		report(map[string]any{"case": stage, "run": run, "attempt": attempt + 1, "failures": failures, "results": results, "unresolved_trades": len(unresolved)})
		time.Sleep(delay)
	}
}
