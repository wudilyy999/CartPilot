// Package service 实现 order 服务（docs/platform/08 §2.4-2.6）：
// 下单 = 幂等校验 → 库存预占 → 本地事务落单；支付/关单/确认收货为条件状态迁移，全部幂等。
package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"time"

	"golang.org/x/sync/semaphore"

	"github.com/Zesadv7/voyacart-agent/api/gen/aftersale"
	inventory "github.com/Zesadv7/voyacart-agent/api/gen/inventory"
	"github.com/Zesadv7/voyacart-agent/api/gen/logistics"
	marketing "github.com/Zesadv7/voyacart-agent/api/gen/marketing"
	"github.com/Zesadv7/voyacart-agent/api/gen/merchant"
	order "github.com/Zesadv7/voyacart-agent/api/gen/order"
	"github.com/Zesadv7/voyacart-agent/api/gen/payment"
	"github.com/Zesadv7/voyacart-agent/api/gen/product"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/idgen"
	"github.com/Zesadv7/voyacart-agent/pkg/mq"
	"github.com/Zesadv7/voyacart-agent/pkg/outbox"
	"github.com/Zesadv7/voyacart-agent/pkg/sharding"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
)

const (
	statusPending = "pending_payment"
	statusPaid    = "paid"
	statusClosed  = "closed"
	statusShipped = "shipped"
	statusDone    = "completed"
)

const payWindow = 30 * time.Minute

// Inventory 是库存预占/释放的依赖（由 Kitex 客户端实现）。
type Inventory interface {
	Reserve(ctx context.Context, req *inventory.ReserveReq) (*inventory.ReserveResult_, error)
	Release(ctx context.Context, req *inventory.ReserveReq) (*inventory.ChangeResult_, error)
}

// FenceTradeClose 在 payment 提交关单栅栏，或返回先完成的支付。
type FenceTradeClose func(context.Context, *payment.ByNoReq) (*payment.TradeCloseResult_, error)

type Service struct {
	ReadRouter        *sharding.Router
	crossService      *semaphore.Weighted
	checkoutWork      *semaphore.Weighted
	prepareWaiters    *semaphore.Weighted
	LimitPrepareQueue bool // 启动时设置，限制试算进入共享准入队列的数量。
	router            *sharding.Router
	ids               *idgen.Generator
	stock             Inventory
	fence             FenceTradeClose
	events            *outbox.Writer
	// Checkout 结算会话与锁券依赖，由 cmd 注入。
	Checkout *Checkout

	LatestShipmentAftersales func(context.Context, *aftersale.LatestByItemsReq) (*aftersale.AftersaleList, error)
	CreateLogisticsShipment  func(context.Context, *logistics.CreateShipmentReq) (*logistics.Shipment, error)
	ReceiverStaffAccess      func(context.Context, *merchant.StaffShopReq) (*merchant.StaffAccess, error)
}

func New(router *sharding.Router, ids *idgen.Generator, stock Inventory, fence FenceTradeClose) *Service {
	capacity := router.ByShard(0).DB.Stats().MaxOpenConnections
	for _, shard := range router.All() {
		capacity = min(capacity, shard.DB.Stats().MaxOpenConnections)
	}
	workLimit := int64(max(1, min(64, capacity*4)))
	return &Service{router: router, ReadRouter: router, ids: ids, stock: stock, fence: fence, events: outbox.NewWriter(ids, "order"),
		crossService:   semaphore.NewWeighted(int64(max(1, capacity/2))),
		checkoutWork:   semaphore.NewWeighted(workLimit),
		prepareWaiters: semaphore.NewWeighted(workLimit)}
}

func (s *Service) tradeNo(id int64, gene int) string { return idgen.BizNo('T', id, gene) }
func (s *Service) orderNo(id int64, gene int) string { return idgen.BizNo('O', id, gene) }
func (s *Service) itemID(id int64) string            { return fmt.Sprint(id) }

// flashRef 秒杀预约建单：预约号即幂等键，交易号由预约固定，库存从活动池预占，支付期限取活动配置。
type flashRef struct {
	reservationID string
	tradeNo       string
	actSku        int64
	window        time.Duration
}

// CreateTrade 幂等创建交易单：同一 (buyer, idempotency_key) 只创建一次。
func (s *Service) CreateTrade(ctx context.Context, req *order.CreateTradeReq) (*order.TradeResult_, error) {
	return s.createTrade(ctx, req, nil)
}

func (s *Service) createTrade(ctx context.Context, req *order.CreateTradeReq, flash *flashRef) (*order.TradeResult_, error) {
	if len(req.GetShops()) == 0 || req.GetIdempotencyKey() == "" || req.GetBuyerId() <= 0 || len(req.GetReceiver()) == 0 {
		return nil, errs.Invalid("订单参数不正确")
	}
	for _, shop := range req.GetShops() {
		if len(shop.GetCouponProductIds()) > 0 && shop.CouponTemplateId == nil {
			return nil, errs.InvalidField("coupon_product_ids", "指定商品范围须与店铺券一同提供")
		}
		if len(shop.GetItems()) == 0 {
			return nil, errs.Invalid("店铺没有商品")
		}
		for _, it := range shop.GetItems() {
			amount := it.GetPriceCents() * int64(it.GetQuantity())
			if it.GetQuantity() <= 0 || it.GetPriceCents() < 0 || it.GetShopDiscountCents() < 0 || it.GetPlatformDiscountCents() < 0 ||
				it.GetShopDiscountCents()+it.GetPlatformDiscountCents() > amount {
				return nil, errs.InvalidField("items", "数量、价格与优惠不合法")
			}
		}
	}
	templates, couponIDs, err := couponLocks(req)
	if err != nil {
		return nil, err
	}
	if len(templates) > 0 && s.Checkout == nil {
		return nil, errs.Degraded("coupon_lock")
	}
	buyer := req.GetBuyerId()
	shard := s.router.ByBuyer(buyer)
	db, tradeTable, orderTable, itemTable, logTable := shard.DB,
		shard.Table("trade"), shard.Table("shop_order"), shard.Table("order_item"), shard.Table("order_status_log")

	// 1. 幂等：先查已有交易单。
	existing, err := s.findByRequest(ctx, db, tradeTable, buyer, req.GetIdempotencyKey())
	if err != nil {
		return nil, err
	}
	if existing != nil {
		return existing, nil
	}
	// 指定商品券的建单输入须与最新商品事实一致，避免直接调用建单 RPC 时伪造 SPU、店铺或金额。
	var scopedSKUs []int64
	for _, shop := range req.GetShops() {
		if len(shop.GetCouponProductIds()) > 0 {
			for _, item := range shop.GetItems() {
				scopedSKUs = append(scopedSKUs, item.GetSkuId())
			}
		}
	}
	if len(scopedSKUs) > 0 {
		snapshots, err := s.Checkout.Products.GetSkus(ctx, &product.GetSkusReq{SkuIds: scopedSKUs})
		if err != nil {
			return nil, err
		}
		facts := map[int64]*product.SkuSnapshot{}
		for _, snap := range snapshots.GetItems() {
			facts[snap.GetSkuId()] = snap
		}
		for _, shop := range req.GetShops() {
			if len(shop.GetCouponProductIds()) == 0 {
				continue
			}
			for _, item := range shop.GetItems() {
				fact := facts[item.GetSkuId()]
				if fact == nil || fact.GetShopId() != shop.GetShopId() || fact.GetSpuId() != item.GetSpuId() || fact.GetPriceCents() != item.GetPriceCents() {
					return nil, errs.Business("PRICE_CHANGED", "优惠适用商品或金额已变化，请重新结算")
				}
			}
		}
	}
	// 2. 单号（秒杀单用预约固定的交易号，其余新生成）并预占库存（按 trade_no 幂等）。
	var tradeNo string
	window := payWindow
	if flash != nil {
		tradeNo, window = flash.tradeNo, flash.window
	} else {
		tradeID, err := s.ids.Next()
		if err != nil {
			return nil, err
		}
		tradeNo = s.tradeNo(tradeID, idgen.Gene(buyer))
	}
	reserve := &inventory.ReserveReq{TradeNo: tradeNo, ExpiresAtMs: time.Now().Add(window + 5*time.Minute).UnixMilli()}
	qtyBySku := map[int64]int32{}
	for _, shop := range req.GetShops() {
		for _, it := range shop.GetItems() {
			qtyBySku[it.GetSkuId()] += it.GetQuantity()
		}
	}
	reserveItems := make([]*inventory.ReserveItem, 0, len(qtyBySku))
	for sku, qty := range qtyBySku {
		item := &inventory.ReserveItem{SkuId: sku, Quantity: qty}
		if flash != nil {
			item.ActSkuId = &flash.actSku
		}
		reserveItems = append(reserveItems, item)
	}
	reserve.Items = reserveItems
	res, err := s.stock.Reserve(ctx, reserve)
	if err != nil {
		if e, ok := errs.As(err); ok {
			return nil, e
		}
		// 传输层/超时：预占可能已提交，客户端可用同一幂等键重试。普通单的交易号只属于这次请求（重试会换新号），
		// 立即按交易号释放（库存对没有预占的交易号释放即成功）；秒杀单的交易号由预约固定，保留给重投命中。
		if flash == nil {
			if undoErr := s.undo(ctx, tradeNo, reserveItems, false); undoErr != nil {
				return nil, errors.Join(errs.OutcomeUnknown, undoErr)
			}
		}
		return nil, errs.OutcomeUnknown
	}
	if !res.GetOk() {
		// ID 在 JSON 中一律为字符串（docs/platform/03）。
		skuIDs := make([]string, 0, len(res.GetInsufficientSkuIds()))
		for _, id := range res.GetInsufficientSkuIds() {
			skuIDs = append(skuIDs, strconv.FormatInt(id, 10))
		}
		return nil, errs.Business("INVENTORY_INSUFFICIENT", "部分商品库存不足").With("sku_ids", skuIDs)
	}
	// 3. 按 trade_no 锁券。失败时退回本次预占与可能已锁的券；同一请求号已被并发请求建单则返回那一单。
	if len(templates) > 0 {
		lock := &marketing.LockReq{UserId: buyer, TradeNo: tradeNo, TemplateIds: templates, CouponIds: couponIDs}
		for _, shop := range req.GetShops() {
			if shop.CouponTemplateId == nil {
				continue
			}
			detail := &marketing.LockShop{ShopId: shop.GetShopId(), CouponId: shop.GetCouponId(), ProductIds: shop.GetCouponProductIds()}
			for _, item := range shop.GetItems() {
				detail.Items = append(detail.Items, &marketing.QuoteItem{SpuId: item.GetSpuId(), AmountCents: item.GetPriceCents() * int64(item.GetQuantity()), ShopDiscountCents: item.ShopDiscountCents})
			}
			lock.Shops = append(lock.Shops, detail)
		}
		if _, err := s.Checkout.Coupons.Lock(ctx, lock); err != nil {
			if undoErr := s.undo(ctx, tradeNo, reserveItems, true); undoErr != nil {
				return nil, errors.Join(err, undoErr)
			}
			// 调用方可能已超时：查询脱离调用方取消。
			findCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			if winner, findErr := s.findByRequest(findCtx, db, tradeTable, buyer, req.GetIdempotencyKey()); findErr != nil || winner != nil {
				return winner, findErr
			}
			return nil, fmt.Errorf("order: 锁券: %w", err)
		}
	}
	// 4. 本地事务落单。只有确认本交易单没有落库才释放预占，否则已建的订单会失去库存。
	writeCtx, finishWrite := checkoutStage(ctx, "trade.write")
	created, err := s.writeTrade(writeCtx, db, tradeNo, tradeTable, orderTable, itemTable, logTable, req, flash)
	finishWrite(err)
	if err == nil && created.GetTrade().GetTradeNo() == tradeNo {
		return created, nil
	}
	if err != nil {
		// 提交结果可能未知（连接在 COMMIT 时断开）：加锁读会等待在途事务结束，读到的才是最终结果。
		// 落单失败常因调用方超时（ctx 已取消）：复查脱离调用方取消，另给 5 秒，确认没有落单才能及时退回预占与锁券。
		checkCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		var found string
		findErr := db.QueryRowContext(checkCtx, fmt.Sprintf(`SELECT trade_no FROM %s WHERE trade_no=? FOR SHARE`, tradeTable), tradeNo).Scan(&found)
		if findErr == nil {
			return s.findByRequest(checkCtx, db, tradeTable, buyer, req.GetIdempotencyKey())
		}
		if !errors.Is(findErr, sql.ErrNoRows) {
			// 查不清是否落库：不释放，由库存过期兜底反查订单（不存在才释放）。
			return nil, fmt.Errorf("%w: 落单失败 %v，复查失败 %v", errs.OutcomeUnknown, err, findErr)
		}
	}
	// 秒杀单的预占属于预约（交易号固定）：落单出错但结局未定时保留预占，消息重投沿用同一交易号直接命中；
	// 只有预约已判定失败才退回。始终没有建单的预占由库存过期兜底反查订单后释放。
	if flash != nil && !errors.Is(err, errFlashDecided) {
		return nil, err
	}
	// 落单失败或同一幂等键已被并发请求建单：本次预占与锁券没有订单使用，退回。
	if undoErr := s.undo(ctx, tradeNo, reserveItems, len(templates) > 0); undoErr != nil {
		return nil, errors.Join(err, undoErr)
	}
	if err != nil {
		return nil, err
	}
	return created, nil
}

func (s *Service) findByRequest(ctx context.Context, db *sql.DB, tradeTable string, buyer int64, key string) (*order.TradeResult_, error) {
	var tradeNo string
	var payCents int64
	var deadline time.Time
	err := db.QueryRowContext(ctx, fmt.Sprintf(`SELECT trade_no, pay_cents, pay_deadline FROM %s WHERE buyer_id=? AND idempotency_key=?`, tradeTable), buyer, key).
		Scan(&tradeNo, &payCents, &deadline)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("order: 查询幂等键: %w", err)
	}
	shard, err := s.shardByNo(tradeNo)
	if err != nil {
		return nil, err
	}
	orders, err := tradeOrders(ctx, db, shard, tradeNo)
	if err != nil {
		return nil, err
	}
	trade := &order.CreatedTrade{TradeNo: tradeNo, PayCents: payCents, PayDeadlineMs: deadline.UnixMilli(), Orders: orders}
	for _, o := range orders {
		trade.OrderNos = append(trade.OrderNos, o.OrderNo)
	}
	return &order.TradeResult_{Created: true, Trade: trade}, nil
}

// tradeOrders 交易单下的全部店铺单，按单号升序；q 为连接池或所在事务。
func tradeOrders(ctx context.Context, q store.Querier, shard sharding.Shard, tradeNo string) ([]*order.TradeOrder, error) {
	rows, err := q.QueryContext(ctx, shard.SQL(`SELECT order_no, shop_id, shop_name, pay_cents FROM {shop_order} WHERE trade_no=? ORDER BY order_no`, "shop_order"), tradeNo)
	if err != nil {
		return nil, fmt.Errorf("order: 查询店铺单: %w", err)
	}
	defer rows.Close()
	var out []*order.TradeOrder
	for rows.Next() {
		var o order.TradeOrder
		if err := rows.Scan(&o.OrderNo, &o.ShopId, &o.ShopName, &o.PayCents); err != nil {
			return nil, err
		}
		out = append(out, &o)
	}
	return out, rows.Err()
}

func (s *Service) writeTrade(ctx context.Context, db *sql.DB, tradeNo, tradeTable, orderTable, itemTable, logTable string, req *order.CreateTradeReq, flash *flashRef) (*order.TradeResult_, error) {
	gene := idgen.Gene(req.GetBuyerId())
	now := time.Now().UTC()
	window, stockSource := payWindow, "normal"
	if flash != nil {
		window, stockSource = flash.window, "flash"
	}
	deadline := now.Add(window)
	var total, payTotal, shipping, discount int64
	var orderNos []string
	var orders []*order.TradeOrder
	var trade *order.CreatedTrade
	discountTable := s.router.ByBuyer(req.GetBuyerId()).Table("order_discount")
	err := store.Tx(ctx, db, func(tx *sql.Tx) error {
		if flash != nil {
			// 预约的结局（建单或失败）只能定一次：与失败路径争同一条登记（键为预约号），先提交者生效。
			_, err := tx.ExecContext(ctx, `INSERT INTO consumed_message (consumer_group, message_key, consumed_at) VALUES ('cg_order', ?, UTC_TIMESTAMP(3))`, flash.reservationID)
			if store.IsDuplicate(err) {
				return errFlashDecided
			}
			if err != nil {
				return fmt.Errorf("order: 登记秒杀预约 %s: %w", flash.reservationID, err)
			}
		}
		for _, shop := range req.GetShops() {
			var itemCents, shopDiscount, subsidy, commission int64
			for _, it := range shop.GetItems() {
				amount := it.GetPriceCents() * int64(it.GetQuantity())
				itemCents += amount
				shopDiscount += it.GetShopDiscountCents()
				subsidy += it.GetPlatformDiscountCents()
				// 佣金基数 = 商家应得（行金额 − 店铺券），平台券由平台补贴给商家，不减佣金基数；四舍五入到分。
				commission += ((amount-it.GetShopDiscountCents())*int64(it.GetCommissionRateBp()) + 5000) / 10000
			}
			pay := itemCents - shopDiscount - subsidy + shop.GetShippingCents()
			total += itemCents
			payTotal += pay
			shipping += shop.GetShippingCents()
			discount += shopDiscount + subsidy
			id, err := s.ids.Next()
			if err != nil {
				return err
			}
			orderNo := s.orderNo(id, gene)
			orderNos = append(orderNos, orderNo)
			orders = append(orders, &order.TradeOrder{OrderNo: orderNo, ShopId: shop.GetShopId(), ShopName: shop.GetShopName(), PayCents: pay})
			_, err = tx.ExecContext(ctx, fmt.Sprintf(`INSERT INTO %s
(order_no, trade_no, buyer_id, shop_id, shop_name, status, item_cents, discount_cents, platform_subsidy_cents, shipping_cents, pay_cents, commission_cents, receiver, remark, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, orderTable),
				orderNo, tradeNo, req.GetBuyerId(), shop.GetShopId(), shop.GetShopName(), statusPending, itemCents, shopDiscount, subsidy,
				shop.GetShippingCents(), pay, commission, req.GetReceiver(), shop.GetRemark(), now)
			if err != nil {
				return fmt.Errorf("order: 写店铺单: %w", err)
			}
			for _, it := range shop.GetItems() {
				itemID, err := s.ids.Next()
				if err != nil {
					return err
				}
				alloc := it.GetShopDiscountCents() + it.GetPlatformDiscountCents()
				_, err = tx.ExecContext(ctx, fmt.Sprintf(`INSERT INTO %s
(id, order_no, buyer_id, sku_id, spu_id, title, spec, image, price_cents, quantity, discount_alloc_cents, pay_cents, commission_rate_bp, stock_source)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, itemTable),
					s.itemID(itemID), orderNo, req.GetBuyerId(), it.GetSkuId(), it.GetSpuId(), it.GetTitle(),
					it.GetSpec(), it.GetImage(), it.GetPriceCents(), it.GetQuantity(), alloc,
					it.GetPriceCents()*int64(it.GetQuantity())-alloc, it.GetCommissionRateBp(), stockSource)
				if err != nil {
					return fmt.Errorf("order: 写订单行: %w", err)
				}
			}
			for _, d := range []struct {
				kind     string
				template int64
				amount   int64
			}{{"shop_coupon", shop.GetCouponTemplateId(), shopDiscount}, {"platform_coupon", req.GetPlatformCouponTemplateId(), subsidy}} {
				if d.amount == 0 {
					continue
				}
				discountID, err := s.ids.Next()
				if err != nil {
					return err
				}
				if _, err := tx.ExecContext(ctx, fmt.Sprintf(`INSERT INTO %s (id, order_no, kind, template_id, amount_cents) VALUES (?, ?, ?, ?, ?)`, discountTable),
					discountID, orderNo, d.kind, d.template, d.amount); err != nil {
					return fmt.Errorf("order: 写优惠明细: %w", err)
				}
			}
			logID, err := s.ids.Next()
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, fmt.Sprintf(`INSERT INTO %s (id, order_no, from_status, to_status, actor, created_at) VALUES (?, ?, '', ?, 'buyer', ?)`, logTable),
				s.itemID(logID), orderNo, statusPending, now); err != nil {
				return fmt.Errorf("order: 写状态日志: %w", err)
			}
		}
		source := req.GetSource()
		if source == "" {
			source = "cart"
		}
		_, err := tx.ExecContext(ctx, fmt.Sprintf(`INSERT INTO %s
(trade_no, buyer_id, status, total_cents, discount_cents, shipping_cents, pay_cents, pay_deadline, idempotency_key, checkout_session_id, source, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, tradeTable),
			tradeNo, req.GetBuyerId(), statusPending, total, discount, shipping, payTotal, deadline,
			req.GetIdempotencyKey(), req.CheckoutSessionId, source, now)
		if err != nil {
			if store.IsDuplicate(err) {
				// 同一请求号或同一结算会话已被并发请求建单，由外层重查。
				return errIdemRace
			}
			return fmt.Errorf("order: 写交易单: %w", err)
		}
		// order.created：分区键 trade_no，同事务产出。
		if _, err := s.events.Add(ctx, tx, outbox.Event{
			Topic: "vc_order", Tag: "created", Type: "order.created", ShardingKey: tradeNo,
			Data: map[string]any{"trade_no": tradeNo, "buyer_id": fmt.Sprint(req.GetBuyerId()), "pay_cents": payTotal},
		}); err != nil {
			return err
		}
		// 到支付截止时间未支付延迟关单（定时消息，无分区键）。
		if _, err := s.events.Add(ctx, tx, outbox.Event{
			Topic: "vc_order_delay", Tag: "close_timeout", Type: "order.close_timeout",
			DeliverAt: deadline,
			Data:      map[string]any{"trade_no": tradeNo},
		}); err != nil {
			return err
		}
		if flash != nil {
			// 建单结果与订单同事务告知营销，预约转为已建单。
			if _, err := s.events.Add(ctx, tx, outbox.Event{
				Topic: "vc_flash", Tag: "created", Type: "flashsale.created",
				Data: map[string]string{"reservation_id": flash.reservationID, "trade_no": tradeNo},
			}); err != nil {
				return err
			}
		}
		trade = &order.CreatedTrade{TradeNo: tradeNo, OrderNos: orderNos, PayCents: payTotal, PayDeadlineMs: deadline.UnixMilli(), Orders: orders}
		return nil
	})
	if errors.Is(err, errIdemRace) || errors.Is(err, errFlashDecided) {
		winner, findErr := s.findByRequest(ctx, db, tradeTable, req.GetBuyerId(), req.GetIdempotencyKey())
		if findErr != nil || winner != nil {
			return winner, findErr
		}
		if errors.Is(err, errFlashDecided) {
			return nil, err
		}
		// 请求号不同但结算会话相同：这次结算已经由另一个请求成单。
		return nil, errCheckoutSubmitted
	}
	if err != nil {
		return nil, err
	}
	return &order.TradeResult_{Created: true, Trade: trade}, nil
}

var errIdemRace = errors.New("order: 幂等键并发冲突")

// errFlashDecided 秒杀预约已有结局（另一次投递已建单或已判定失败）。
var errFlashDecided = errors.New("order: 秒杀预约已处理")

// errCheckoutSubmitted 同一结算会话已由另一个请求号成单。
var errCheckoutSubmitted = errs.New(409, "CHECKOUT_SUBMITTED", "这次结算已经提交过订单，请到订单列表查看")

// undo 退回未成单交易的预占与锁券（均按 trade_no 幂等）；失败由库存与券的过期回收反查订单兜底。
func (s *Service) undo(parent context.Context, tradeNo string, items []*inventory.ReserveItem, coupons bool) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), 10*time.Second)
	defer cancel()
	_, err := s.stock.Release(ctx, &inventory.ReserveReq{TradeNo: tradeNo, Items: items})
	if coupons {
		_, unlockErr := s.Checkout.Coupons.Unlock(ctx, &marketing.ByTradeReq{TradeNo: tradeNo})
		err = errors.Join(err, unlockErr)
	}
	return err
}

// findTrade 按单号定位分片并读取交易单状态。
func (s *Service) shardByNo(no string) (sharding.Shard, error) {
	return s.router.ByNo(no)
}

func (s *Service) GetByRequest(ctx context.Context, req *order.ByRequestReq) (*order.TradeResult_, error) {
	shard := s.router.ByBuyer(req.GetBuyerId())
	return s.findByRequest(ctx, shard.DB, shard.Table("trade"), req.GetBuyerId(), req.GetIdempotencyKey())
}

// markPaid 消费 payment.succeeded：交易单与全部店铺单 pending_payment → paid，并记下付款的支付单号。
// 同一支付单重复到达幂等确认；另一笔支付单再次到账（重复扣款）或关单后到账转死信，等待退款核对。
func (s *Service) markPaid(ctx context.Context, tradeNo, paymentNo string, paidAmount int64, paidAt time.Time) error {
	shard, err := s.shardByNo(tradeNo)
	if err != nil {
		return errs.Invalid("交易单号不合法")
	}
	tradeTable, orderTable, logTable := shard.Table("trade"), shard.Table("shop_order"), shard.Table("order_status_log")
	return store.Tx(ctx, shard.DB, func(tx *sql.Tx) error {
		var status, paidBy string
		var amount, buyer int64
		if err := tx.QueryRowContext(ctx, fmt.Sprintf(`SELECT status, pay_cents, buyer_id, paid_payment_no FROM %s WHERE trade_no=? FOR UPDATE`, tradeTable), tradeNo).
			Scan(&status, &amount, &buyer, &paidBy); errors.Is(err, sql.ErrNoRows) {
			return errs.NotFound
		} else if err != nil {
			return fmt.Errorf("order: 查询交易单: %w", err)
		}
		if amount != paidAmount {
			return fmt.Errorf("%w: 支付金额与交易单不一致", mq.ErrPermanent)
		}
		switch {
		case status == statusPending:
		case paidBy == paymentNo:
			return nil // 同一支付单的重复消息
		case status == statusClosed:
			return fmt.Errorf("%w: 交易已关闭但已到账，需要退款核对", mq.ErrPermanent)
		default:
			return fmt.Errorf("%w: 交易已由 %s 付款，%s 重复扣款，需要退款核对", mq.ErrPermanent, paidBy, paymentNo)
		}
		paidAt = paidAt.UTC()
		if _, err := tx.ExecContext(ctx, fmt.Sprintf(`UPDATE %s SET status=?, paid_payment_no=? WHERE trade_no=? AND status=?`, tradeTable), statusPaid, paymentNo, tradeNo, statusPending); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, fmt.Sprintf(`SELECT order_no, shop_id FROM %s WHERE trade_no=? AND status=? ORDER BY order_no`, orderTable), tradeNo, statusPending)
		if err != nil {
			return err
		}
		nos := []string{}
		paidOrders := []map[string]string{}
		for rows.Next() {
			var no string
			var shopID int64
			if err := rows.Scan(&no, &shopID); err != nil {
				rows.Close()
				return err
			}
			nos = append(nos, no)
			paidOrders = append(paidOrders, map[string]string{"order_no": no, "shop_id": fmt.Sprint(shopID)})
		}
		if err := rows.Close(); err != nil {
			return err
		}
		for _, no := range nos {
			if _, err := tx.ExecContext(ctx, fmt.Sprintf(`UPDATE %s SET status=?, paid_at=? WHERE order_no=? AND status=?`, orderTable), statusPaid, paidAt, no, statusPending); err != nil {
				return err
			}
			logID, err := s.ids.Next()
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, fmt.Sprintf(`INSERT INTO %s (id, order_no, from_status, to_status, actor, created_at) VALUES (?, ?, ?, ?, 'payment', ?)`, logTable),
				s.itemID(logID), no, statusPending, statusPaid, paidAt); err != nil {
				return err
			}
		}
		_, err = s.events.Add(ctx, tx, outbox.Event{
			Topic: "vc_order", Tag: "paid", Type: "order.paid", ShardingKey: tradeNo,
			Data: map[string]any{"trade_no": tradeNo, "buyer_id": fmt.Sprint(buyer), "pay_cents": amount, "payment_no": paymentNo, "orders": paidOrders},
		})
		return err
	})
}

// CloseTrade 消费超时关单：交易单与店铺单 pending_payment → closed。
func (s *Service) CloseTrade(ctx context.Context, req *order.TradeRefReq) (*order.EmptyResult_, error) {
	_, err := s.closeTrade(ctx, req, false, "system", "超时未支付")
	if err != nil {
		return nil, err
	}
	return &order.EmptyResult_{Ok: true}, nil
}

// closeTrade 关闭待付款交易；reason 写入店铺单与状态记录供买家查看（超时未支付 / 买家取消：原因）。
func (s *Service) closeTrade(ctx context.Context, req *order.TradeRefReq, expiredOnly bool, actor, reason string) (bool, error) {
	shard, err := s.shardByNo(req.GetTradeNo())
	if err != nil {
		return false, errs.Invalid("交易单号不合法")
	}
	tradeTable, orderTable, logTable := shard.Table("trade"), shard.Table("shop_order"), shard.Table("order_status_log")
	var items []*inventory.ReserveItem
	var paid *payment.PaymentView
	var closed bool
	err = store.Tx(ctx, shard.DB, func(tx *sql.Tx) error {
		var status string
		var deadline, now time.Time
		if err := tx.QueryRowContext(ctx, fmt.Sprintf(`SELECT status, pay_deadline, UTC_TIMESTAMP(3) FROM %s WHERE trade_no=? FOR UPDATE`, tradeTable), req.GetTradeNo()).Scan(&status, &deadline, &now); errors.Is(err, sql.ErrNoRows) {
			return errs.NotFound
		} else if err != nil {
			return fmt.Errorf("order: 查询交易单: %w", err)
		}
		if status != statusPending {
			// 买家取消时支付回调可能先拿到行锁：已付款等状态必须如实返回冲突，不能报“取消成功”；已关闭视为同一结果。
			if actor == "buyer" && status != statusClosed {
				return errs.Conflict(status)
			}
			return nil
		}
		if expiredOnly && now.Before(deadline) {
			return fmt.Errorf("order: 尚未到付款截止时间")
		}
		// order 的行锁先确认仍可关单；payment 在自己的事务中裁决支付与关单。
		result, err := s.fence(ctx, &payment.ByNoReq{No: req.GetTradeNo()})
		if err != nil {
			return errors.Join(errs.OutcomeUnknown, fmt.Errorf("order: 确认交易可关单: %w", err))
		}
		if result == nil {
			return fmt.Errorf("order: 支付关单确认缺少响应")
		}
		if paid = result.GetPaidPayment(); paid != nil {
			return nil
		}
		rows, err := tx.QueryContext(ctx, fmt.Sprintf(`SELECT i.sku_id, SUM(i.quantity) FROM %s o
JOIN %s i ON i.order_no=o.order_no WHERE o.trade_no=? AND o.status=? GROUP BY i.sku_id`,
			orderTable, shard.Table("order_item")), req.GetTradeNo(), statusPending)
		if err != nil {
			return err
		}
		for rows.Next() {
			var sku int64
			var qty int32
			if err := rows.Scan(&sku, &qty); err != nil {
				rows.Close()
				return err
			}
			items = append(items, &inventory.ReserveItem{SkuId: sku, Quantity: qty})
		}
		if err := rows.Close(); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, fmt.Sprintf(`UPDATE %s SET status=? WHERE trade_no=? AND status=?`, tradeTable), statusClosed, req.GetTradeNo(), statusPending); err != nil {
			return err
		}
		// 交易单待付款时，其下店铺单都待付款，逐张记关单。
		orders, err := tradeOrders(ctx, tx, shard, req.GetTradeNo())
		if err != nil {
			return err
		}
		for _, o := range orders {
			logID, err := s.ids.Next()
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, fmt.Sprintf(`INSERT INTO %s (id, order_no, from_status, to_status, actor, reason, created_at) VALUES (?, ?, ?, ?, ?, ?, UTC_TIMESTAMP(3))`, logTable),
				s.itemID(logID), o.GetOrderNo(), statusPending, statusClosed, actor, reason); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, fmt.Sprintf(`UPDATE %s SET status=?, closed_at=UTC_TIMESTAMP(3), close_reason=? WHERE trade_no=? AND status=?`, orderTable), statusClosed, reason, req.GetTradeNo(), statusPending); err != nil {
			return err
		}
		_, err = s.events.Add(ctx, tx, outbox.Event{
			Topic: "vc_order", Tag: "closed", Type: "order.closed", ShardingKey: req.GetTradeNo(),
			Data: map[string]any{"trade_no": req.GetTradeNo()},
		})
		closed = err == nil
		return err
	})
	if err != nil {
		return false, err
	}
	if paid != nil {
		// 先释放 order 行锁，再复用支付事件的入账路径；原事件晚到时按支付单号幂等。
		if paid.GetPaidAtMs() <= 0 {
			return false, fmt.Errorf("order: 支付服务未返回成功时间")
		}
		if err := s.markPaid(ctx, req.GetTradeNo(), paid.GetPaymentNo(), paid.GetAmountCents(), time.UnixMilli(paid.GetPaidAtMs())); err != nil {
			return false, err
		}
		if actor == "buyer" {
			return false, errs.Conflict(statusPaid)
		}
	}
	// 事务提交后释放库存（失败由预占 TTL 兜底）。
	if len(items) > 0 {
		relCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		if _, err := s.stock.Release(relCtx, &inventory.ReserveReq{TradeNo: req.GetTradeNo(), Items: items}); err != nil {
			return closed, err
		}
	}
	return closed, nil
}

// CloseOverdue 是关单兜底（docs/platform/08 §2.5）：延迟消息丢失或消费失败时，
// 逐片分页扫描超过付款截止 2 分钟仍待付款的交易。返回实际关单数；单笔失败不影响其他交易，汇总后返回。
func (s *Service) CloseOverdue(ctx context.Context, pageSize int) (int, error) {
	closed := 0
	var failed []error
	cutoff := time.Now().UTC().Add(-2 * time.Minute)
	type candidate struct {
		no       string
		deadline time.Time
	}
	for _, shard := range s.router.All() {
		cursor := candidate{deadline: time.Unix(0, 0).UTC()}
		for {
			rows, err := shard.DB.QueryContext(ctx, fmt.Sprintf(`SELECT trade_no, pay_deadline FROM %s
WHERE status=? AND pay_deadline < ? AND (pay_deadline > ? OR (pay_deadline = ? AND trade_no > ?))
ORDER BY pay_deadline, trade_no LIMIT ?`, shard.Table("trade")), statusPending, cutoff, cursor.deadline, cursor.deadline, cursor.no, pageSize)
			if err != nil {
				return closed, errors.Join(append(failed, fmt.Errorf("order: 扫描超时交易 %s: %w", shard.Table("trade"), err))...)
			}
			var page []candidate
			for rows.Next() {
				var c candidate
				if err := rows.Scan(&c.no, &c.deadline); err != nil {
					rows.Close()
					return closed, errors.Join(append(failed, err)...)
				}
				page = append(page, c)
			}
			if err := errors.Join(rows.Err(), rows.Close()); err != nil {
				return closed, errors.Join(append(failed, err)...)
			}
			for _, c := range page {
				didClose, err := s.closeTrade(ctx, &order.TradeRefReq{TradeNo: c.no}, true, "system", "超时未支付")
				if didClose {
					closed++
				}
				if err != nil {
					failed = append(failed, fmt.Errorf("%s: %w", c.no, err))
				}
			}
			if len(page) < pageSize || len(page) == 0 {
				break
			}
			// 本轮越过失败的旧单，让后面的单继续；下轮从头重试。
			cursor = page[len(page)-1]
		}
	}
	return closed, errors.Join(failed...)
}

// transOrder 对单张店铺单做条件状态迁移，记录状态日志。
func (s *Service) transOrder(ctx context.Context, orderNo string, buyer int64, from, to string, setClause string, actor string, eventTag string) (*order.EmptyResult_, error) {
	shard := s.router.ByBuyer(buyer)
	orderTable := shard.Table("shop_order")
	err := store.Tx(ctx, shard.DB, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, fmt.Sprintf(`UPDATE %s SET status=? %s WHERE order_no=? AND buyer_id=? AND status=?`, orderTable, setClause),
			to, orderNo, buyer, from)
		if err != nil {
			return fmt.Errorf("order: 状态迁移: %w", err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			var cur string
			if err := tx.QueryRowContext(ctx, fmt.Sprintf(`SELECT status FROM %s WHERE order_no=? AND buyer_id=?`, orderTable), orderNo, buyer).Scan(&cur); errors.Is(err, sql.ErrNoRows) {
				return errs.NotFound
			} else if err != nil {
				return err
			}
			if cur == to {
				return nil // 幂等
			}
			return errs.Conflict(cur)
		}
		return s.recordOrderTransition(ctx, tx, shard, orderNo, buyer, from, to, actor, eventTag)
	})
	if err != nil {
		return nil, err
	}
	return &order.EmptyResult_{Ok: true}, nil
}

// recordOrderTransition 与状态更新同事务，手动和自动确认使用同一事件格式。
func (s *Service) recordOrderTransition(ctx context.Context, tx *sql.Tx, shard sharding.Shard, orderNo string, buyer int64, from, to, actor, eventTag string) error {
	orderTable, logTable := shard.Table("shop_order"), shard.Table("order_status_log")
	logID, err := s.ids.Next()
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, fmt.Sprintf(`INSERT INTO %s (id, order_no, from_status, to_status, actor, created_at) VALUES (?, ?, ?, ?, ?, UTC_TIMESTAMP(3))`, logTable),
		s.itemID(logID), orderNo, from, to, actor); err != nil {
		return err
	}
	var tradeNo string
	var shopID, payCents, subsidy, commission, shipping int64
	if err := tx.QueryRowContext(ctx, fmt.Sprintf(`SELECT trade_no, shop_id, pay_cents, platform_subsidy_cents, commission_cents, shipping_cents FROM %s WHERE order_no=?`, orderTable), orderNo).
		Scan(&tradeNo, &shopID, &payCents, &subsidy, &commission, &shipping); err != nil {
		return err
	}
	// 完成事件带下单时的补贴、佣金与运费快照，结算按 08 §6.1 直接记账，不回查订单。
	_, err = s.events.Add(ctx, tx, outbox.Event{
		Topic: "vc_order", Tag: eventTag, Type: "order." + eventTag, ShardingKey: tradeNo,
		Data: map[string]any{"order_no": orderNo, "trade_no": tradeNo, "buyer_id": fmt.Sprint(buyer), "shop_id": fmt.Sprint(shopID),
			"pay_cents": payCents, "platform_subsidy_cents": subsidy, "commission_cents": commission, "shipping_cents": shipping},
	})
	return err
}

func (s *Service) CancelOrder(ctx context.Context, req *order.OrderRef) (*order.EmptyResult_, error) {
	return s.CancelByBuyer(ctx, &order.CancelReq{BuyerId: req.GetBuyerId(), OrderNo: req.GetOrderNo()})
}

// CancelByBuyer B-ORD-03：仅待付款可取消，按交易单整体关单；与超时关单、支付成功并发时由条件更新决定唯一结果。
func (s *Service) CancelByBuyer(ctx context.Context, req *order.CancelReq) (*order.EmptyResult_, error) {
	reason := "买家取消"
	if r := []rune(req.GetReason()); len(r) > 0 {
		reason += "：" + string(r[:min(len(r), 50)])
	}
	shard := s.router.ByBuyer(req.GetBuyerId())
	var tradeNo, tradeStatus string
	query := fmt.Sprintf(`SELECT o.trade_no, t.status FROM %s o JOIN %s t ON t.trade_no=o.trade_no WHERE o.order_no=? AND o.buyer_id=?`,
		shard.Table("shop_order"), shard.Table("trade"))
	err := shard.DB.QueryRowContext(ctx, query, req.GetOrderNo(), req.GetBuyerId()).Scan(&tradeNo, &tradeStatus)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errs.NotFound
	}
	if err != nil {
		return nil, fmt.Errorf("order: 查询订单: %w", err)
	}
	if tradeStatus != statusPending {
		return nil, errs.Conflict(tradeStatus)
	}
	_, err = s.closeTrade(ctx, &order.TradeRefReq{TradeNo: tradeNo}, false, "buyer", reason)
	if err != nil {
		return nil, err
	}
	return &order.EmptyResult_{Ok: true}, nil
}

func (s *Service) ShipOrder(ctx context.Context, req *order.OrderRef) (*order.EmptyResult_, error) {
	return s.transOrder(ctx, req.GetOrderNo(), req.GetBuyerId(), statusPaid, statusShipped, ", shipped_at=UTC_TIMESTAMP(3)", "merchant", "shipped")
}

func (s *Service) ConfirmReceipt(ctx context.Context, req *order.OrderRef) (*order.EmptyResult_, error) {
	return s.transOrder(ctx, req.GetOrderNo(), req.GetBuyerId(), statusShipped, statusDone,
		", completed_at=UTC_TIMESTAMP(3), auto_confirm_at=NULL", "buyer", "completed")
}

// QueryTradeState 供 inventory 的过期预占兜底反向查询：paid / closed / pending。
// 交易单不存在返回 NotFound（映射为 HTTP 404 → inventory 视为 closed）。
func (s *Service) QueryTradeState(ctx context.Context, tradeNo string) (string, error) {
	shard, err := s.shardByNo(tradeNo)
	if err != nil {
		return "", errs.Invalid("交易单号不合法")
	}
	var status string
	err = shard.DB.QueryRowContext(ctx, fmt.Sprintf(`SELECT status FROM %s WHERE trade_no=?`, shard.Table("trade")), tradeNo).Scan(&status)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errs.NotFound
	}
	if err != nil {
		return "", fmt.Errorf("order: 查询交易状态: %w", err)
	}
	switch status {
	case statusPaid:
		return "paid", nil
	case statusClosed:
		return "closed", nil
	default:
		return "pending", nil
	}
}
