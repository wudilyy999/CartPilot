// 复用 go_burst 的合成买家、地址和商店。收尾模式只取消控制器从主库核实的订单。
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net"
	"os"
	"sync"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/order"
	"github.com/Zesadv7/voyacart-agent/api/gen/order/orderservice"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/rpc"
)

type entry struct {
	Buyer   int64  `json:"buyer"`
	Trade   string `json:"trade"`
	Order   string `json:"order"`
	Key     string `json:"key"`
	Code    string `json:"code"`
	StartUS int64  `json:"start_us"`
	EndUS   int64  `json:"end_us"`
}

func result(err error) string {
	if err == nil {
		return "ok"
	}
	if e, ok := errs.As(err); ok {
		return e.Code
	}
	return "rpc_error"
}

func newClient() (orderservice.Client, error) {
	addr, err := net.ResolveTCPAddr("tcp", "order:8892")
	if err != nil {
		return nil, err
	}
	return orderservice.NewClient("order", rpc.ClientOptions(addr.String(), 10*time.Second)...)
}

func cancel(client orderservice.Client, row *entry, reason string) {
	out, err := client.CancelByBuyer(context.Background(), &order.CancelReq{BuyerId: row.Buyer, OrderNo: row.Order, Reason: &reason})
	row.Code = result(err)
	if err == nil && !out.GetOk() {
		row.Code = "cancel_not_ok"
	}
}

// 使用单独的进程与原因，收尾不会创建订单，也不会进入首次输入的计时。
func cleanup(run string) error {
	var rows []entry
	if err := json.NewDecoder(os.Stdin).Decode(&rows); err != nil {
		return err
	}
	if run == "" || len(rows) < 1 || len(rows) > 1000 {
		return fmt.Errorf("无效的收尾范围")
	}
	for _, row := range rows {
		i := row.Buyer - 9700000
		if i < 0 || i >= 1000 || row.Key != fmt.Sprintf("%s-%d", run, i) || row.Trade == "" || row.Order == "" {
			return fmt.Errorf("收尾订单与本轮买家或请求键不符")
		}
	}
	client, err := newClient()
	if err != nil {
		return err
	}
	jobs := make(chan int)
	var workers sync.WaitGroup
	for range min(len(rows), 8) {
		workers.Go(func() {
			for i := range jobs {
				row := &rows[i]
				placed, err := client.GetByRequest(context.Background(), &order.ByRequestReq{BuyerId: row.Buyer, IdempotencyKey: row.Key})
				if err != nil {
					row.Code = result(err)
					continue
				}
				if placed == nil || placed.Trade == nil || placed.Trade.TradeNo != row.Trade || len(placed.Trade.Orders) != 1 {
					row.Code = "unexpected_trade"
					continue
				}
				shopOrder := placed.Trade.Orders[0]
				if shopOrder.ShopId != 920010 || shopOrder.OrderNo != row.Order {
					row.Code = "unexpected_order"
					continue
				}
				cancel(client, row, "收尾-"+run)
			}
		})
	}
	for i := range rows {
		jobs <- i
	}
	close(jobs)
	workers.Wait()
	return json.NewEncoder(os.Stdout).Encode(map[string]any{"stage": "cleanup_rpc", "rows": rows})
}

func experiment(n int, run string) error {
	if n < 1 || n > 1000 || run == "" {
		return fmt.Errorf("需要轮次和 1–1000 个买家")
	}
	client, err := newClient()
	if err != nil {
		return err
	}
	rows := make([]entry, n)
	jobs := make(chan int)
	var workers sync.WaitGroup
	for range min(n, 8) {
		workers.Go(func() {
			for i := range jobs {
				row := &rows[i]
				row.Buyer = 9700000 + int64(i)
				row.Key = fmt.Sprintf("%s-%d", run, i)
				ctx := context.Background()
				v, err := client.CreateCheckout(ctx, &order.CreateCheckoutReq{BuyerId: row.Buyer, Source: "buy_now",
					Items: []*order.CheckoutItem{{SkuId: 9601500 + int64(i), Quantity: 1}}, AddressId: new(9800000 + int64(i))})
				if err != nil {
					row.Code = result(err)
					continue
				}
				placed, err := client.PlaceOrder(ctx, &order.PlaceOrderReq{BuyerId: row.Buyer, SessionId: v.GetId(), Version: v.GetVersion(), IdempotencyKey: row.Key})
				row.Code = result(err)
				if err != nil {
					continue
				}
				trade := placed.GetTrade()
				if !placed.GetCreated() || trade == nil || len(trade.GetOrders()) != 1 || trade.GetOrders()[0].ShopId != 920010 || len(trade.GetOrderNos()) != 1 {
					row.Code = "unexpected_trade"
					continue
				}
				row.Trade, row.Order = trade.TradeNo, trade.OrderNos[0]
			}
		})
	}
	for i := range n {
		jobs <- i
	}
	close(jobs)
	workers.Wait()
	enc := json.NewEncoder(os.Stdout)
	if err := enc.Encode(map[string]any{"stage": "prepared", "rows": rows}); err != nil {
		return err
	}
	var command string
	if _, err := fmt.Fscan(os.Stdin, &command); err != nil || command != "start" {
		return fmt.Errorf("未收到本轮启动信号")
	}
	var ready, done sync.WaitGroup
	ready.Add(n)
	gate := make(chan struct{})
	var start time.Time
	for i := range rows {
		done.Go(func() {
			ready.Done()
			<-gate
			row := &rows[i]
			row.StartUS = time.Since(start).Microseconds()
			cancel(client, row, run)
			row.EndUS = time.Since(start).Microseconds()
		})
	}
	ready.Wait()
	start = time.Now()
	close(gate)
	done.Wait()
	var last int64
	for _, row := range rows {
		last = max(last, row.EndUS)
	}
	return enc.Encode(map[string]any{"stage": "input_end", "start_us": start.UnixMicro(), "end_us": start.UnixMicro() + last, "rows": rows})
}

func main() {
	n := flag.Int("n", 1000, "并发独立买家数")
	run := flag.String("run", "", "唯一验收轮次")
	recoverOrders := flag.Bool("recover", false, "仅按标准输入的已核实订单调用买家取消 RPC")
	flag.Parse()
	var err error
	if *recoverOrders {
		err = cleanup(*run)
	} else {
		err = experiment(*n, *run)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
